package cryptocompat

import (
	"bytes"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"testing"

	"github.com/ProtonMail/gopenpgp/v3/crypto"
)

// The helpers below play the role of a client: they hold private keys and
// decrypt. The server never does any of this; the tests do it to prove that
// material produced by Proton's client is fully understood, and that the
// server-side checks in this package agree with it.

func unlockKey(t *testing.T, armored, passphrase string) *crypto.Key {
	t.Helper()
	key, err := crypto.NewPrivateKeyFromArmored(armored, []byte(passphrase))
	if err != nil {
		t.Fatalf("unlock key: %v", err)
	}
	return key
}

func publicOf(t *testing.T, key *crypto.Key) string {
	t.Helper()
	armored, err := key.GetArmoredPublicKey()
	if err != nil {
		t.Fatalf("export public key: %v", err)
	}
	return armored
}

// decryptSigned decrypts an armored message and requires a valid embedded
// signature from signer.
func decryptSigned(t *testing.T, armored string, decryptionKey, signer *crypto.Key) []byte {
	t.Helper()
	handle, err := crypto.PGP().Decryption().DecryptionKey(decryptionKey).VerificationKey(signer).New()
	if err != nil {
		t.Fatal(err)
	}
	result, err := handle.Decrypt([]byte(armored), crypto.Armor)
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if err := result.SignatureError(); err != nil {
		t.Fatalf("embedded signature: %v", err)
	}
	return result.Bytes()
}

// decryptDetached decrypts an armored message and requires a valid plain
// (unencrypted) armored detached signature from signer.
func decryptDetached(t *testing.T, armored, armoredSignature string, decryptionKey, signer *crypto.Key) []byte {
	t.Helper()
	handle, err := crypto.PGP().Decryption().
		DecryptionKey(decryptionKey).VerificationKey(signer).PlainDetachedSignature().New()
	if err != nil {
		t.Fatal(err)
	}
	result, err := handle.DecryptDetached([]byte(armored), []byte(armoredSignature), crypto.Armor)
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if err := result.SignatureError(); err != nil {
		t.Fatalf("detached signature: %v", err)
	}
	return result.Bytes()
}

// openNodeKey decrypts a share or node key the way DriveCrypto.decryptKey
// does: passphrase encrypted to the parent key with a detached signature,
// then the passphrase unlocks the key.
func openNodeKey(t *testing.T, k vectorKey, parent, signer *crypto.Key) *crypto.Key {
	t.Helper()
	if _, err := ValidateLockedPrivateKey(k.ArmoredKey); err != nil {
		t.Fatalf("server would reject key: %v", err)
	}
	if _, err := ValidateArmoredMessage(k.ArmoredPassphrase); err != nil {
		t.Fatalf("server would reject passphrase: %v", err)
	}
	if err := ValidateArmoredSignature(k.ArmoredPassphraseSignature); err != nil {
		t.Fatalf("server would reject passphrase signature: %v", err)
	}
	passphrase := decryptDetached(t, k.ArmoredPassphrase, k.ArmoredPassphraseSignature, parent, signer)
	if string(passphrase) != k.Passphrase {
		t.Fatal("passphrase differs from the client's")
	}
	// Passphrases are 32 random bytes, base64 encoded.
	if raw, err := base64.StdEncoding.DecodeString(string(passphrase)); err != nil || len(raw) != 32 {
		t.Fatalf("passphrase is not base64 of 32 bytes")
	}
	return unlockKey(t, k.ArmoredKey, string(passphrase))
}

// openAccount unlocks the user key with the bcrypt key password and the
// address key with its token, as the client does after login.
func openAccount(t *testing.T, account vectorAccount) (userKey, addressKey *crypto.Key) {
	t.Helper()
	keyPassword, err := ComputeKeyPassword([]byte(account.Password), account.KeySalt)
	if err != nil {
		t.Fatal(err)
	}
	if keyPassword != account.KeyPassword {
		t.Fatal("key password differs from the client's")
	}
	for _, armored := range []string{account.UserKey.ArmoredPrivateKey, account.AddressKey.ArmoredPrivateKey} {
		if _, err := ValidateLockedPrivateKey(armored); err != nil {
			t.Fatalf("server would reject account key: %v", err)
		}
	}
	userKey = unlockKey(t, account.UserKey.ArmoredPrivateKey, keyPassword)

	if _, err := ValidateArmoredMessage(account.AddressKey.ArmoredToken); err != nil {
		t.Fatalf("server would reject token: %v", err)
	}
	if err := ValidateArmoredSignature(account.AddressKey.ArmoredTokenSignature); err != nil {
		t.Fatalf("server would reject token signature: %v", err)
	}
	token := decryptDetached(t, account.AddressKey.ArmoredToken, account.AddressKey.ArmoredTokenSignature, userKey, userKey)
	if string(token) != account.AddressKey.Token {
		t.Fatal("address key token differs from the client's")
	}
	addressKey = unlockKey(t, account.AddressKey.ArmoredPrivateKey, string(token))
	return userKey, addressKey
}

func checkFolder(t *testing.T, folder vectorFolder, parent, addressKey *crypto.Key, parentHashKey []byte) (*crypto.Key, []byte) {
	t.Helper()
	nodeKey := openNodeKey(t, folder.vectorKey, parent, addressKey)

	if _, err := ValidateArmoredMessage(folder.ArmoredName); err != nil {
		t.Fatalf("server would reject name: %v", err)
	}
	if name := decryptSigned(t, folder.ArmoredName, parent, addressKey); string(name) != folder.Name {
		t.Fatalf("name is %q, want %q", name, folder.Name)
	}

	// The hash key is encrypted to, and signed by, the folder's own node key.
	hashKey := decryptSigned(t, folder.ArmoredHashKey, nodeKey, nodeKey)
	if !bytes.Equal(hashKey, mustB64(t, folder.HashKey)) {
		t.Fatal("hash key differs from the client's")
	}

	if parentHashKey != nil {
		if got := NameHash(parentHashKey, folder.Name); got != folder.NameHash {
			t.Fatalf("name hash %s, client computed %s", got, folder.NameHash)
		}
		if err := ValidateNameHash(folder.NameHash); err != nil {
			t.Fatal(err)
		}
	}
	if folder.ArmoredExtendedAttributes != "" {
		xattr := decryptSigned(t, folder.ArmoredExtendedAttributes, nodeKey, addressKey)
		if string(xattr) != folder.ExtendedAttributes {
			t.Fatal("extended attributes differ from the client's")
		}
	}
	return nodeKey, hashKey
}

func checkFile(t *testing.T, file vectorFile, parent, addressKey *crypto.Key, parentHashKey []byte) {
	t.Helper()
	addressPublic := publicOf(t, addressKey)
	nodeKey := openNodeKey(t, file.vectorKey, parent, addressKey)

	if name := decryptSigned(t, file.ArmoredName, parent, addressKey); string(name) != file.Name {
		t.Fatalf("name is %q, want %q", name, file.Name)
	}
	if got := NameHash(parentHashKey, file.Name); got != file.NameHash {
		t.Fatalf("name hash %s, client computed %s", got, file.NameHash)
	}

	// Content key packet: a PKESK for the node key holding the session key,
	// with a detached signature by the node key over the raw session key.
	packetInfo, err := ValidateKeyPacket(file.ContentKeyPacket)
	if err != nil {
		t.Fatalf("server would reject content key packet: %v", err)
	}
	handle, err := crypto.PGP().Decryption().DecryptionKey(nodeKey).New()
	if err != nil {
		t.Fatal(err)
	}
	sessionKey, err := handle.DecryptSessionKey(mustB64(t, file.ContentKeyPacket))
	if err != nil {
		t.Fatalf("content session key: %v", err)
	}
	if !bytes.Equal(sessionKey.Key, mustB64(t, file.ContentSessionKey.Data)) {
		t.Fatal("content session key differs from the client's")
	}
	if len(sessionKey.Key) != 32 {
		t.Fatalf("content session key is %d bytes, want 32 (AES-256)", len(sessionKey.Key))
	}
	if err := VerifyDetached([]string{publicOf(t, nodeKey)}, sessionKey.Key, []byte(file.ArmoredContentKeyPacketSignature), true, ""); err != nil {
		t.Fatalf("content key packet signature: %v", err)
	}

	// Verification code: last 32 bytes of the content key packet.
	code, err := VerificationCodeFromContentKeyPacket(mustB64(t, file.ContentKeyPacket))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(code, mustB64(t, file.VerificationCode)) {
		t.Fatal("verification code differs from the client's")
	}

	blockHandle, err := crypto.PGP().Decryption().SessionKey(sessionKey).New()
	if err != nil {
		t.Fatal(err)
	}
	thumbHandle, err := crypto.PGP().Decryption().SessionKey(sessionKey).VerificationKey(addressKey).New()
	if err != nil {
		t.Fatal(err)
	}

	var blocks []Block
	var content []byte
	for _, block := range file.Blocks {
		encrypted := mustB64(t, block.Encrypted)

		// What the server does on upload.
		blockInfo, err := ValidateEncryptedBlock(encrypted)
		if err != nil {
			t.Fatalf("block %d: server would reject: %v", block.Index, err)
		}
		if blockInfo.AEAD != file.EnableAEAD || packetInfo.AEAD {
			t.Fatalf("block %d: AEAD=%v, file created with enableAead=%v", block.Index, blockInfo.AEAD, file.EnableAEAD)
		}
		hash := BlockHash(encrypted)
		if base64.StdEncoding.EncodeToString(hash) != block.SHA256 {
			t.Fatalf("block %d: hash differs from the client's", block.Index)
		}
		if err := CheckVerificationToken(code, block.VerificationToken, encrypted); err != nil {
			t.Fatalf("block %d: %v", block.Index, err)
		}
		corrupted := append([]byte(nil), encrypted...)
		corrupted[7] ^= 0x01
		if err := CheckVerificationToken(code, block.VerificationToken, corrupted); !errors.Is(err, ErrVerificationToken) {
			t.Fatalf("block %d: corrupted block passed token check (%v)", block.Index, err)
		}
		if _, err := ValidateArmoredMessage(block.ArmoredEncSignature); err != nil {
			t.Fatalf("block %d: server would reject EncSignature: %v", block.Index, err)
		}
		blocks = append(blocks, Block{Index: block.Index, Hash: hash})

		// What a client does on download.
		result, err := blockHandle.Decrypt(encrypted, crypto.Bytes)
		if err != nil {
			t.Fatalf("block %d: decrypt: %v", block.Index, err)
		}
		plaintext := result.Bytes()
		if !bytes.Equal(plaintext, mustB64(t, block.Plaintext)) {
			t.Fatalf("block %d: plaintext differs", block.Index)
		}
		content = append(content, plaintext...)

		// EncSignature: the block's detached signature, itself encrypted to
		// the node key with the content session key.
		sigHandle, err := crypto.PGP().Decryption().DecryptionKey(nodeKey).New()
		if err != nil {
			t.Fatal(err)
		}
		signature, err := sigHandle.Decrypt([]byte(block.ArmoredEncSignature), crypto.Armor)
		if err != nil {
			t.Fatalf("block %d: decrypt EncSignature: %v", block.Index, err)
		}
		if err := VerifyDetached([]string{addressPublic}, plaintext, signature.Bytes(), false, ""); err != nil {
			t.Fatalf("block %d: block signature: %v", block.Index, err)
		}
	}

	var thumbnails []Thumbnail
	for _, thumbnail := range file.Thumbnails {
		encrypted := mustB64(t, thumbnail.Encrypted)
		if _, err := ValidateEncryptedBlock(encrypted); err != nil {
			t.Fatalf("thumbnail %d: server would reject: %v", thumbnail.Type, err)
		}
		hash := BlockHash(encrypted)
		if base64.StdEncoding.EncodeToString(hash) != thumbnail.SHA256 {
			t.Fatalf("thumbnail %d: hash differs from the client's", thumbnail.Type)
		}
		thumbnails = append(thumbnails, Thumbnail{Type: thumbnail.Type, Hash: hash})

		// Thumbnails carry an embedded signature by the content signing key.
		result, err := thumbHandle.Decrypt(encrypted, crypto.Bytes)
		if err != nil {
			t.Fatalf("thumbnail %d: decrypt: %v", thumbnail.Type, err)
		}
		if err := result.SignatureError(); err != nil {
			t.Fatalf("thumbnail %d: signature: %v", thumbnail.Type, err)
		}
		if !bytes.Equal(result.Bytes(), mustB64(t, thumbnail.Plaintext)) {
			t.Fatalf("thumbnail %d: plaintext differs", thumbnail.Type)
		}
	}

	// Manifest, built by the server from the hashes it computed, must be what
	// the client signed.
	manifest, err := Manifest(thumbnails, blocks)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(manifest, mustB64(t, file.Manifest)) {
		t.Fatal("manifest differs from the client's")
	}
	if err := ValidateArmoredSignature(file.ArmoredManifestSignature); err != nil {
		t.Fatalf("server would reject manifest signature: %v", err)
	}
	if err := VerifyManifestSignature([]string{addressPublic}, manifest, file.ArmoredManifestSignature); err != nil {
		t.Fatalf("manifest signature: %v", err)
	}
	if len(blocks) > 0 {
		// Swapping two hashes, or dropping a block, must break the signature.
		wrong := append([]byte(nil), manifest...)
		wrong[0] ^= 0x01
		if err := VerifyManifestSignature([]string{addressPublic}, wrong, file.ArmoredManifestSignature); !errors.Is(err, ErrSignature) {
			t.Fatalf("altered manifest verified (%v)", err)
		}
	}

	sum := sha1.Sum(content)
	if hex.EncodeToString(sum[:]) != file.ContentSHA1 {
		t.Fatal("content SHA-1 differs from the client's")
	}
	xattr := decryptSigned(t, file.ArmoredExtendedAttributes, nodeKey, addressKey)
	if string(xattr) != file.ExtendedAttributes {
		t.Fatal("extended attributes differ from the client's")
	}
}

func checkDrive(t *testing.T, account vectorAccount, drive vectorDrive) {
	t.Helper()
	_, addressKey := openAccount(t, account)

	shareKey := openNodeKey(t, drive.Share, addressKey, addressKey)
	rootKey, rootHashKey := checkFolder(t, drive.Root, shareKey, addressKey, nil)
	folderKey, folderHashKey := checkFolder(t, drive.Folder, rootKey, addressKey, rootHashKey)

	if len(drive.Files) != 3 {
		t.Fatalf("expected 3 files in vectors, got %d", len(drive.Files))
	}
	for _, file := range drive.Files {
		t.Run(file.Name, func(t *testing.T) {
			checkFile(t, file, folderKey, addressKey, folderHashKey)
		})
	}

	// Rename keeps the parent, so the new name is encrypted with the old
	// name's session key and the hash uses the same parent hash key.
	if name := decryptSigned(t, drive.Rename.ArmoredName, rootKey, addressKey); string(name) != drive.Rename.NewName {
		t.Fatalf("renamed to %q, want %q", name, drive.Rename.NewName)
	}
	sessionKeyOf := func(armored string) []byte {
		handle, err := crypto.PGP().Decryption().DecryptionKey(rootKey).New()
		if err != nil {
			t.Fatal(err)
		}
		message, err := Dearmor(armored, ArmorMessage)
		if err != nil {
			t.Fatal(err)
		}
		sessionKey, err := handle.DecryptSessionKey(message)
		if err != nil {
			t.Fatal(err)
		}
		return sessionKey.Key
	}
	if !bytes.Equal(sessionKeyOf(drive.Rename.ArmoredName), sessionKeyOf(drive.Folder.ArmoredName)) {
		t.Fatal("rename did not reuse the name session key")
	}
	if got := NameHash(rootHashKey, drive.Rename.NewName); got != drive.Rename.NameHash {
		t.Fatal("rename hash differs from the client's")
	}
}

// TestDriveKeyHierarchy walks account → share → root → folder → files using
// material created by Proton's Drive SDK.
func TestDriveKeyHierarchy(t *testing.T) {
	vectors := loadVectors(t)
	checkDrive(t, vectors.Accounts.Alice, vectors.Drive)
}

func TestFileFlavours(t *testing.T) {
	files := loadVectors(t).Drive.Files
	aead, legacy, empty := files[0], files[1], files[2]

	// New files: v6 PKESK content key packet and SEIPD v2 (AES-256-GCM) blocks.
	if info, _ := ValidateEncryptedBlock(mustB64(t, aead.Blocks[0].Encrypted)); !info.AEAD {
		t.Error("AEAD file block is not SEIPD v2")
	}
	if aead.ContentSessionKey.AEADAlgorithm == nil || *aead.ContentSessionKey.AEADAlgorithm != "gcm" {
		t.Error("AEAD file does not use GCM")
	}
	if outline, _ := Outline(mustB64(t, aead.ContentKeyPacket)); outline[0].Version != 6 {
		t.Errorf("AEAD content key packet is PKESK v%d, want v6", outline[0].Version)
	}
	// Files from older clients: v3 PKESK and SEIPD v1 (CFB + MDC).
	if info, _ := ValidateEncryptedBlock(mustB64(t, legacy.Blocks[0].Encrypted)); info.AEAD {
		t.Error("legacy file block is SEIPD v2")
	}
	if outline, _ := Outline(mustB64(t, legacy.ContentKeyPacket)); outline[0].Version != 3 {
		t.Errorf("legacy content key packet is PKESK v%d, want v3", outline[0].Version)
	}
	// An empty file has no blocks and an empty manifest, which is still signed.
	if len(empty.Blocks) != 0 || empty.Manifest != "" {
		t.Error("empty file should have no blocks and an empty manifest")
	}
	// Metadata never uses AEAD, even under an AEAD node key.
	for _, armored := range []string{aead.ArmoredName, aead.ArmoredPassphrase, aead.ArmoredExtendedAttributes} {
		info, err := ValidateArmoredMessage(armored)
		if err != nil {
			t.Fatal(err)
		}
		if info.AEAD {
			t.Error("metadata message uses SEIPD v2")
		}
	}
}

func TestManifestOrdering(t *testing.T) {
	file := loadVectors(t).Drive.Files[0]
	var thumbnails []Thumbnail
	for _, thumbnail := range file.Thumbnails {
		thumbnails = append(thumbnails, Thumbnail{Type: thumbnail.Type, Hash: mustB64(t, thumbnail.SHA256)})
	}
	var blocks []Block
	for i := len(file.Blocks) - 1; i >= 0; i-- { // deliberately reversed
		blocks = append(blocks, Block{Index: file.Blocks[i].Index, Hash: mustB64(t, file.Blocks[i].SHA256)})
	}
	if thumbnails[0].Type < thumbnails[1].Type {
		t.Fatal("vector thumbnails are expected to be listed out of order")
	}
	manifest, err := Manifest(thumbnails, blocks)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(manifest, mustB64(t, file.Manifest)) {
		t.Fatal("manifest must not depend on input order")
	}
	// Thumbnail type 1 comes first, then type 2, then blocks 1 and 2.
	want := append(append(append(append([]byte(nil),
		mustB64(t, file.Thumbnails[1].SHA256)...),
		mustB64(t, file.Thumbnails[0].SHA256)...),
		mustB64(t, file.Blocks[0].SHA256)...),
		mustB64(t, file.Blocks[1].SHA256)...)
	if !bytes.Equal(manifest, want) {
		t.Fatal("manifest layout is not thumbnails by type then blocks by index")
	}

	if _, err := Manifest(nil, []Block{{Index: 2, Hash: make([]byte, 32)}}); err == nil {
		t.Error("gap in block indexes accepted")
	}
	if _, err := Manifest([]Thumbnail{{Type: 1, Hash: make([]byte, 32)}, {Type: 1, Hash: make([]byte, 32)}}, nil); err == nil {
		t.Error("duplicate thumbnail type accepted")
	}
	if _, err := Manifest(nil, []Block{{Index: 1, Hash: make([]byte, 20)}}); err == nil {
		t.Error("short hash accepted")
	}
	if empty, err := Manifest(nil, nil); err != nil || len(empty) != 0 {
		t.Error("empty manifest should be zero bytes")
	}
}

func TestVerificationTokenShortBlock(t *testing.T) {
	code := bytes.Repeat([]byte{0xAA}, VerificationCodeLength)
	token, err := VerificationToken(code, []byte{0xFF, 0x0F})
	if err != nil {
		t.Fatal(err)
	}
	// Bytes past the end of the block are XORed with zero.
	want := append([]byte{0x55, 0xA5}, bytes.Repeat([]byte{0xAA}, 30)...)
	if !bytes.Equal(token, want) {
		t.Fatalf("token %x, want %x", token, want)
	}
	if _, err := VerificationToken(code[:31], nil); err == nil {
		t.Error("short verification code accepted")
	}
	if _, err := VerificationCodeFromContentKeyPacket(make([]byte, 31)); err == nil {
		t.Error("short content key packet accepted")
	}
}

func TestNameHash(t *testing.T) {
	// RFC 4231 test case 2 for HMAC-SHA256.
	got := NameHash([]byte("Jefe"), "what do ya want for nothing?")
	if got != "5bdcc146bf60754e6a042426089575c75a003f089d2739839dec58b964ec3843" {
		t.Fatalf("HMAC-SHA256 mismatch: %s", got)
	}
	if err := ValidateNameHash(got); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", got[:63], got + "0", "Z" + got[1:], "5BDC" + got[4:]} {
		if err := ValidateNameHash(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
