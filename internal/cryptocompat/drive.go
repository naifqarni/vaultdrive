package cryptocompat

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
)

const (
	// BlockSize is the plaintext size of every content block except the last.
	BlockSize = 4 * 1024 * 1024
	// SmallFileLimit is the largest file clients send through the single
	// request small-file endpoint.
	SmallFileLimit = 128 * 1024
	// VerificationCodeLength is the size of the per-revision verification
	// code and of each block verification token.
	VerificationCodeLength = 32
	// HashLength is the size of a block or thumbnail hash (SHA-256).
	HashLength = sha256.Size
	// NameHashLength is the length of a name hash on the wire: HMAC-SHA256
	// as lowercase hex.
	NameHashLength = 2 * sha256.Size
)

// BlockHash is the hash the server stores for an uploaded block or thumbnail
// and returns (base64) when listing a revision: SHA-256 over the encrypted
// bytes exactly as uploaded. Clients no longer send it; the server computes
// it while receiving the upload.
func BlockHash(encrypted []byte) []byte {
	sum := sha256.Sum256(encrypted)
	return sum[:]
}

// NameHash is the lookup hash clients send as Hash/NameHash for a node:
// lowercase hex HMAC-SHA256 of the UTF-8 name, keyed with the parent folder's
// hash key. The server cannot compute it (the hash key is encrypted to the
// folder's node key); this function exists for tests and tooling. The server
// only enforces format and uniqueness within a parent.
func NameHash(parentHashKey []byte, name string) string {
	mac := hmac.New(sha256.New, parentHashKey)
	mac.Write([]byte(name))
	return hex.EncodeToString(mac.Sum(nil))
}

// ValidateNameHash checks that a client-supplied name hash is well formed.
func ValidateNameHash(hash string) error {
	if len(hash) != NameHashLength {
		return fmt.Errorf("cryptocompat: name hash is %d characters, want %d", len(hash), NameHashLength)
	}
	for _, c := range hash {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return errors.New("cryptocompat: name hash must be lowercase hex")
		}
	}
	return nil
}

// Thumbnail identifies one uploaded thumbnail for manifest purposes.
type Thumbnail struct {
	// Type is the thumbnail type: 1 preview, 2 HD preview (photos add more).
	Type int
	// Hash is the SHA-256 of the encrypted thumbnail.
	Hash []byte
}

// Block identifies one uploaded content block for manifest purposes.
type Block struct {
	// Index starts at 1.
	Index int
	// Hash is the SHA-256 of the encrypted block.
	Hash []byte
}

// Manifest builds the byte string a revision's ManifestSignature is made over:
// the hashes of all thumbnails ordered by type, followed by the hashes of all
// content blocks ordered by index, concatenated with no separators.
//
// Downloading clients rebuild the manifest from the hashes the server returns,
// in the order the server returns them (Thumbnails first, then Blocks page by
// page), so the server must list thumbnails by ascending type and blocks by
// ascending index.
func Manifest(thumbnails []Thumbnail, blocks []Block) ([]byte, error) {
	thumbs := append([]Thumbnail(nil), thumbnails...)
	sort.SliceStable(thumbs, func(i, j int) bool { return thumbs[i].Type < thumbs[j].Type })
	ordered := append([]Block(nil), blocks...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Index < ordered[j].Index })

	manifest := make([]byte, 0, HashLength*(len(thumbs)+len(ordered)))
	for i, thumb := range thumbs {
		if len(thumb.Hash) != HashLength {
			return nil, fmt.Errorf("cryptocompat: thumbnail type %d hash is %d bytes", thumb.Type, len(thumb.Hash))
		}
		if i > 0 && thumbs[i-1].Type == thumb.Type {
			return nil, fmt.Errorf("cryptocompat: duplicate thumbnail type %d", thumb.Type)
		}
		manifest = append(manifest, thumb.Hash...)
	}
	for i, block := range ordered {
		if len(block.Hash) != HashLength {
			return nil, fmt.Errorf("cryptocompat: block %d hash is %d bytes", block.Index, len(block.Hash))
		}
		if block.Index != i+1 {
			return nil, fmt.Errorf("cryptocompat: block indexes must run 1..n without gaps, got %d at position %d", block.Index, i+1)
		}
		manifest = append(manifest, block.Hash...)
	}
	return manifest, nil
}

// VerificationCodeFromContentKeyPacket derives a revision's verification code
// from its content key packet: the last 32 bytes.
//
// For the small-file endpoints clients compute the code this way themselves,
// so the server has no choice there. For regular uploads the server returns
// the code from GET .../revisions/{id}/verification and could pick anything,
// but using the same rule keeps both paths consistent and needs no storage.
func VerificationCodeFromContentKeyPacket(contentKeyPacket []byte) ([]byte, error) {
	if len(contentKeyPacket) < VerificationCodeLength {
		return nil, fmt.Errorf("cryptocompat: content key packet is only %d bytes", len(contentKeyPacket))
	}
	code := make([]byte, VerificationCodeLength)
	copy(code, contentKeyPacket[len(contentKeyPacket)-VerificationCodeLength:])
	return code, nil
}

// VerificationToken computes the token a client sends with each block
// (Verifier.Token, or ContentBlockVerificationToken for small files): the
// verification code XORed with the first 32 bytes of the encrypted block,
// treating a short block as zero padded.
func VerificationToken(verificationCode, encryptedBlock []byte) ([]byte, error) {
	if len(verificationCode) != VerificationCodeLength {
		return nil, fmt.Errorf("cryptocompat: verification code is %d bytes, want %d", len(verificationCode), VerificationCodeLength)
	}
	token := make([]byte, VerificationCodeLength)
	for i := range token {
		token[i] = verificationCode[i]
		if i < len(encryptedBlock) {
			token[i] ^= encryptedBlock[i]
		}
	}
	return token, nil
}

// ErrVerificationToken means an uploaded block does not match the token the
// client declared for it.
var ErrVerificationToken = errors.New("cryptocompat: block verification token mismatch")

// CheckVerificationToken validates a base64 token against the encrypted block
// the server actually received. A mismatch means the block was corrupted in
// transit or encrypted for a different revision.
func CheckVerificationToken(verificationCode []byte, tokenB64 string, encryptedBlock []byte) error {
	token, err := base64.StdEncoding.DecodeString(tokenB64)
	if err != nil {
		return fmt.Errorf("cryptocompat: verification token encoding: %w", err)
	}
	want, err := VerificationToken(verificationCode, encryptedBlock)
	if err != nil {
		return err
	}
	if !constantTimeEqual(token, want) {
		return ErrVerificationToken
	}
	return nil
}
