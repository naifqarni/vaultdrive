package cryptocompat

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"github.com/ProtonMail/go-crypto/openpgp/packet"
	"github.com/ProtonMail/gopenpgp/v3/crypto"
)

// OpenPGP packet tags the server cares about.
const (
	tagPKESK     = 1  // public-key encrypted session key
	tagSignature = 2  // signature
	tagSKESK     = 3  // symmetric-key (password) encrypted session key
	tagSecretKey = 5  // secret primary key
	tagPublicKey = 6  // public primary key
	tagSecretSub = 7  // secret subkey
	tagPublicSub = 14 // public subkey
	tagSEIPD     = 18 // symmetrically encrypted, integrity protected data
)

// Public-key algorithm identifiers.
const (
	AlgoRSA            = 1
	AlgoECDH           = 18
	AlgoECDSA          = 19
	AlgoEdDSALegacy    = 22
	AlgoX25519         = 25
	AlgoX448           = 26
	AlgoEd25519        = 27
	AlgoEd448          = 28
	AlgoMLDSA65Ed25519 = 30 // composite post-quantum signatures
	AlgoMLDSA87Ed448   = 31
	AlgoMLKEM768X25519 = 35 // composite post-quantum key encapsulation
	AlgoMLKEM1024X448  = 36
	// The CNSA 2.0 profile (docs/crypto-cnsa.md): the NIST-curve composites of
	// draft-ietf-openpgp-nist-bp-comp, which still carry experimental codepoints.
	AlgoMLKEM1024P521 = 38 // ML-KEM-1024 + ECDH NIST P-521
	AlgoMLDSA87P521   = 42 // ML-DSA-87 + ECDSA NIST P-521
)

// IsPostQuantumKEM reports whether a public-key algorithm is a post-quantum
// key encapsulation.
func IsPostQuantumKEM(algorithm int) bool {
	switch algorithm {
	case AlgoMLKEM768X25519, AlgoMLKEM1024X448, AlgoMLKEM1024P521:
		return true
	}
	return false
}

// IsPostQuantumSignature reports whether a public-key algorithm is a
// post-quantum signature.
func IsPostQuantumSignature(algorithm int) bool {
	switch algorithm {
	case AlgoMLDSA65Ed25519, AlgoMLDSA87Ed448, AlgoMLDSA87P521:
		return true
	}
	return false
}

// IsCNSA reports whether a key uses the CNSA 2.0 profile throughout: an
// ML-DSA-87 + P-521 primary key and only ML-KEM-1024 + P-521 subkeys.
func (k KeyInfo) IsCNSA() bool {
	if k.PrimaryAlgorithm != AlgoMLDSA87P521 || len(k.SubkeyAlgorithms) == 0 {
		return false
	}
	for _, a := range k.SubkeyAlgorithms {
		if a != AlgoMLKEM1024P521 {
			return false
		}
	}
	return true
}

// Signature contexts used for sharing. A signature made with a context is only
// valid when verified with the same context.
const (
	ContextShareInviter            = "drive.share-member.inviter"
	ContextShareMember             = "drive.share-member.member"
	ContextShareExternalInvitation = "drive.share-member.external-invitation"
)

// Armor block types.
const (
	ArmorMessage    = "PGP MESSAGE"
	ArmorSignature  = "PGP SIGNATURE"
	ArmorPublicKey  = "PGP PUBLIC KEY BLOCK"
	ArmorPrivateKey = "PGP PRIVATE KEY BLOCK"
)

// PacketInfo is the outline of one OpenPGP packet: enough to check the shape
// of client uploads without any key.
type PacketInfo struct {
	Tag int
	// Version is the packet version byte, when the packet type has one.
	Version int
	// Algorithm is the public-key algorithm for key, PKESK and signature
	// packets, and 0 otherwise.
	Algorithm int
	// Length is the size of the packet body.
	Length int
}

// Outline lists the packets in binary OpenPGP data.
func Outline(data []byte) ([]PacketInfo, error) {
	reader := packet.NewOpaqueReader(bytes.NewReader(data))
	var packets []PacketInfo
	for {
		opaque, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("cryptocompat: malformed OpenPGP data: %w", err)
		}
		info := PacketInfo{Tag: int(opaque.Tag), Length: len(opaque.Contents)}
		body := opaque.Contents
		if len(body) > 0 {
			switch info.Tag {
			case tagPKESK, tagSKESK, tagSEIPD, tagSignature, tagSecretKey, tagPublicKey, tagSecretSub, tagPublicSub:
				info.Version = int(body[0])
			}
		}
		info.Algorithm = packetAlgorithm(info.Tag, info.Version, body)
		packets = append(packets, info)
	}
	if len(packets) == 0 {
		return nil, errors.New("cryptocompat: no OpenPGP packets")
	}
	return packets, nil
}

func packetAlgorithm(tag, version int, body []byte) int {
	at := func(i int) int {
		if i < len(body) {
			return int(body[i])
		}
		return 0
	}
	switch tag {
	case tagPublicKey, tagPublicSub, tagSecretKey, tagSecretSub:
		// version, 4 bytes creation time, algorithm
		return at(5)
	case tagSignature:
		// version, signature type, algorithm (v4 and v6)
		if version == 4 || version == 6 {
			return at(2)
		}
	case tagPKESK:
		switch version {
		case 3:
			// version, 8 byte key ID, algorithm
			return at(9)
		case 6:
			// version, length-prefixed key version + fingerprint, algorithm
			return at(2 + at(1))
		}
	}
	return 0
}

// Dearmor decodes an armored block and checks its type.
func Dearmor(armored, wantType string) ([]byte, error) {
	block, err := armor.Decode(strings.NewReader(armored))
	if err != nil {
		return nil, fmt.Errorf("cryptocompat: armor: %w", err)
	}
	if block.Type != wantType {
		return nil, fmt.Errorf("cryptocompat: armor type is %q, want %q", block.Type, wantType)
	}
	data, err := io.ReadAll(block.Body)
	if err != nil {
		return nil, fmt.Errorf("cryptocompat: armor body: %w", err)
	}
	return data, nil
}

// MessageInfo summarises an encrypted OpenPGP message.
type MessageInfo struct {
	// PublicKeyRecipients is the number of PKESK packets.
	PublicKeyRecipients int
	// PasswordRecipients is the number of SKESK packets.
	PasswordRecipients int
	// HasData reports whether an encrypted data packet is present.
	HasData bool
	// AEAD reports whether the data packet is SEIPD version 2 (AES-256-GCM in
	// Proton's clients) rather than version 1 (CFB with MDC).
	AEAD bool
	// PostQuantum reports whether any PKESK uses ML-KEM.
	PostQuantum bool
}

func inspectMessage(data []byte) (MessageInfo, error) {
	packets, err := Outline(data)
	if err != nil {
		return MessageInfo{}, err
	}
	var info MessageInfo
	for i, p := range packets {
		switch p.Tag {
		case tagPKESK:
			if info.HasData {
				return info, errors.New("cryptocompat: session key packet after encrypted data")
			}
			if p.Version != 3 && p.Version != 6 {
				return info, fmt.Errorf("cryptocompat: unsupported PKESK version %d", p.Version)
			}
			info.PublicKeyRecipients++
			if IsPostQuantumKEM(p.Algorithm) {
				info.PostQuantum = true
			}
		case tagSKESK:
			if info.HasData {
				return info, errors.New("cryptocompat: session key packet after encrypted data")
			}
			info.PasswordRecipients++
		case tagSEIPD:
			if p.Version != 1 && p.Version != 2 {
				return info, fmt.Errorf("cryptocompat: unsupported encrypted data version %d", p.Version)
			}
			if i != len(packets)-1 {
				return info, errors.New("cryptocompat: data after the encrypted data packet")
			}
			info.HasData = true
			info.AEAD = p.Version == 2
		default:
			return info, fmt.Errorf("cryptocompat: unexpected packet tag %d in encrypted message", p.Tag)
		}
	}
	return info, nil
}

// ValidateArmoredMessage checks a complete armored encrypted message: at least
// one session key packet followed by exactly one integrity-protected data
// packet. This is the shape of node names, passphrases, hash keys, extended
// attributes, address key tokens and encrypted block signatures.
func ValidateArmoredMessage(armored string) (MessageInfo, error) {
	data, err := Dearmor(armored, ArmorMessage)
	if err != nil {
		return MessageInfo{}, err
	}
	info, err := inspectMessage(data)
	if err != nil {
		return info, err
	}
	if !info.HasData {
		return info, errors.New("cryptocompat: message has no encrypted data")
	}
	if info.PublicKeyRecipients+info.PasswordRecipients == 0 {
		return info, errors.New("cryptocompat: message has no session key packet")
	}
	return info, nil
}

// ValidateKeyPacket checks a base64 key packet: one or more PKESK packets and
// nothing else. This is the shape of ContentKeyPacket and of the KeyPacket in
// share invitations and memberships.
func ValidateKeyPacket(keyPacketB64 string) (MessageInfo, error) {
	return validateKeyPackets(keyPacketB64, true)
}

// ValidatePasswordKeyPacket checks a base64 key packet made of SKESK packets
// only: the SharePassphraseKeyPacket of a public link.
func ValidatePasswordKeyPacket(keyPacketB64 string) (MessageInfo, error) {
	return validateKeyPackets(keyPacketB64, false)
}

func validateKeyPackets(keyPacketB64 string, publicKey bool) (MessageInfo, error) {
	data, err := base64.StdEncoding.DecodeString(keyPacketB64)
	if err != nil {
		return MessageInfo{}, fmt.Errorf("cryptocompat: key packet encoding: %w", err)
	}
	info, err := inspectMessage(data)
	if err != nil {
		return info, err
	}
	switch {
	case info.HasData:
		return info, errors.New("cryptocompat: key packet contains encrypted data")
	case publicKey && (info.PublicKeyRecipients == 0 || info.PasswordRecipients != 0):
		return info, errors.New("cryptocompat: key packet must contain only public-key session key packets")
	case !publicKey && (info.PasswordRecipients == 0 || info.PublicKeyRecipients != 0):
		return info, errors.New("cryptocompat: key packet must contain only password session key packets")
	}
	return info, nil
}

// ValidateEncryptedBlock checks an uploaded content block or thumbnail: a
// single integrity-protected data packet and nothing else. Blocks carry no
// session key packet; they are encrypted with the revision's content session
// key, which travels in ContentKeyPacket.
func ValidateEncryptedBlock(data []byte) (MessageInfo, error) {
	info, err := inspectMessage(data)
	if err != nil {
		return info, err
	}
	if !info.HasData || info.PublicKeyRecipients != 0 || info.PasswordRecipients != 0 {
		return info, errors.New("cryptocompat: block must be exactly one encrypted data packet")
	}
	return info, nil
}

// ValidateArmoredSignature checks an armored detached signature: one or more
// signature packets and nothing else. This is the shape of
// NodePassphraseSignature, ContentKeyPacketSignature, ManifestSignature and
// the address key token Signature. A post-quantum signer produces two
// signature packets, which is why more than one is allowed.
func ValidateArmoredSignature(armored string) error {
	data, err := Dearmor(armored, ArmorSignature)
	if err != nil {
		return err
	}
	return validateSignaturePackets(data)
}

// ValidateBinarySignature is ValidateArmoredSignature for the base64 binary
// signatures used by sharing (KeyPacketSignature, SessionKeySignature,
// ExternalInvitationSignature).
func ValidateBinarySignature(signatureB64 string) error {
	data, err := base64.StdEncoding.DecodeString(signatureB64)
	if err != nil {
		return fmt.Errorf("cryptocompat: signature encoding: %w", err)
	}
	return validateSignaturePackets(data)
}

func validateSignaturePackets(data []byte) error {
	packets, err := Outline(data)
	if err != nil {
		return err
	}
	for _, p := range packets {
		if p.Tag != tagSignature {
			return fmt.Errorf("cryptocompat: unexpected packet tag %d in signature", p.Tag)
		}
		if p.Version != 4 && p.Version != 6 {
			return fmt.Errorf("cryptocompat: unsupported signature version %d", p.Version)
		}
	}
	return nil
}

// KeyInfo describes an OpenPGP key as far as the server can see it.
type KeyInfo struct {
	// Version is 4 for the keys Drive creates itself (share and node keys)
	// and 6 for the newer account keys, including post-quantum ones.
	Version int
	// Fingerprint is lowercase hex: 40 characters for v4, 64 for v6.
	Fingerprint string
	// Private reports whether the block holds secret key material.
	Private bool
	// Locked reports whether that secret material is passphrase protected.
	// The server must only ever store locked private keys.
	Locked bool
	// PrimaryAlgorithm and SubkeyAlgorithms are public-key algorithm IDs.
	PrimaryAlgorithm int
	SubkeyAlgorithms []int
	// PostQuantum reports whether the key can receive ML-KEM encrypted
	// session keys, which is what protects data against a future quantum
	// computer.
	PostQuantum bool
	// PostQuantumSignatures reports whether the primary key signs with ML-DSA.
	PostQuantumSignatures bool
}

// InspectKey parses an armored key and reports what it is. It accepts every
// key type Proton's clients accept, including v6 post-quantum keys.
func InspectKey(armored string) (KeyInfo, error) {
	key, err := crypto.NewKeyFromArmored(armored)
	if err != nil {
		return KeyInfo{}, fmt.Errorf("cryptocompat: key: %w", err)
	}
	entity := key.GetEntity()
	info := KeyInfo{
		Version:          key.GetVersion(),
		Fingerprint:      key.GetFingerprint(),
		Private:          key.IsPrivate(),
		PrimaryAlgorithm: int(entity.PrimaryKey.PubKeyAlgo),
	}
	if info.Version != 4 && info.Version != 6 {
		return info, fmt.Errorf("cryptocompat: version %d keys are not supported", info.Version)
	}
	for _, subkey := range entity.Subkeys {
		algorithm := int(subkey.PublicKey.PubKeyAlgo)
		info.SubkeyAlgorithms = append(info.SubkeyAlgorithms, algorithm)
		if IsPostQuantumKEM(algorithm) {
			info.PostQuantum = true
		}
	}
	info.PostQuantumSignatures = IsPostQuantumSignature(info.PrimaryAlgorithm)
	if info.Private {
		locked, err := key.IsLocked()
		if err != nil {
			return info, fmt.Errorf("cryptocompat: key lock state: %w", err)
		}
		info.Locked = locked
	}
	return info, nil
}

// ValidateLockedPrivateKey checks a private key uploaded for storage: it must
// parse, hold secret material, and be fully passphrase protected. Storing an
// unlocked key would give the server access to user data.
func ValidateLockedPrivateKey(armored string) (KeyInfo, error) {
	info, err := InspectKey(armored)
	if err != nil {
		return info, err
	}
	if !info.Private {
		return info, errors.New("cryptocompat: expected a private key")
	}
	if !info.Locked {
		return info, errors.New("cryptocompat: private key is not passphrase protected")
	}
	return info, nil
}

// KeyPacketRecipients returns the key IDs that the public-key session key
// packets in binary OpenPGP data are addressed to, in order; 0 stands for an
// anonymous recipient. Packets after the session key packets (the encrypted
// data of a whole message) are not read.
func KeyPacketRecipients(data []byte) ([]uint64, error) {
	reader := packet.NewOpaqueReader(bytes.NewReader(data))
	var ids []uint64
	for {
		opaque, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("cryptocompat: malformed OpenPGP data: %w", err)
		}
		if int(opaque.Tag) != tagPKESK {
			if int(opaque.Tag) == tagSKESK {
				continue
			}
			break
		}
		parsed, err := opaque.Parse()
		if err != nil {
			return nil, fmt.Errorf("cryptocompat: session key packet: %w", err)
		}
		pkesk, ok := parsed.(*packet.EncryptedKey)
		if !ok {
			return nil, errors.New("cryptocompat: unsupported session key packet")
		}
		ids = append(ids, pkesk.KeyId)
	}
	return ids, nil
}

// KeyIDs returns the OpenPGP key IDs of an armored key: its primary key and
// every subkey.
func KeyIDs(armored string) ([]uint64, error) {
	key, err := crypto.NewKeyFromArmored(armored)
	if err != nil {
		return nil, fmt.Errorf("cryptocompat: key: %w", err)
	}
	entity := key.GetEntity()
	ids := []uint64{entity.PrimaryKey.KeyId}
	for _, subkey := range entity.Subkeys {
		ids = append(ids, subkey.PublicKey.KeyId)
	}
	return ids, nil
}

// ErrSignature means a signature did not verify.
var ErrSignature = errors.New("cryptocompat: signature verification failed")

// VerifyDetached verifies a detached signature over data with armored public
// keys. Pass crypto.Armor or crypto.Bytes semantics through armoredSignature:
// true for an armored signature, false for raw bytes. context is the signature
// context to require, or "" for none.
//
// This is how the server can check, with public keys only, a manifest
// signature against the hashes it computed itself, or a sharing signature.
func VerifyDetached(armoredPublicKeys []string, data, signature []byte, armoredSignature bool, context string) error {
	if len(armoredPublicKeys) == 0 {
		return errors.New("cryptocompat: no verification keys")
	}
	keyRing, err := crypto.NewKeyRing(nil)
	if err != nil {
		return err
	}
	for _, armored := range armoredPublicKeys {
		key, err := crypto.NewKeyFromArmored(armored)
		if err != nil {
			return fmt.Errorf("cryptocompat: verification key: %w", err)
		}
		if key.IsPrivate() {
			if key, err = key.ToPublic(); err != nil {
				return fmt.Errorf("cryptocompat: verification key: %w", err)
			}
		}
		if err := keyRing.AddKey(key); err != nil {
			return fmt.Errorf("cryptocompat: verification key: %w", err)
		}
	}
	builder := crypto.PGP().Verify().VerificationKeys(keyRing)
	if context != "" {
		builder = builder.VerificationContext(crypto.NewVerificationContext(context, true, 0))
	}
	verifier, err := builder.New()
	if err != nil {
		return err
	}
	encoding := crypto.Bytes
	if armoredSignature {
		encoding = crypto.Armor
	}
	result, err := verifier.VerifyDetached(data, signature, encoding)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrSignature, err)
	}
	if err := result.SignatureError(); err != nil {
		return fmt.Errorf("%w: %v", ErrSignature, err)
	}
	return nil
}

// VerifyManifestSignature checks a revision's armored ManifestSignature
// against the manifest the server built from the hashes of the blocks it
// actually stored. The verification keys are the public address keys of the
// SignatureAddress, or the node key for anonymous uploads.
func VerifyManifestSignature(armoredPublicKeys []string, manifest []byte, armoredSignature string) error {
	return VerifyDetached(armoredPublicKeys, manifest, []byte(armoredSignature), true, "")
}

// KeyFingerprints returns the fingerprint of an armored key's primary key,
// in lowercase hex, and the SHA-256 fingerprints of the primary key and every
// subkey, the way Proton's clients list them in a signed key list.
func KeyFingerprints(armored string) (fingerprint string, sha256Fingerprints []string, err error) {
	key, err := crypto.NewKeyFromArmored(armored)
	if err != nil {
		return "", nil, fmt.Errorf("cryptocompat: key: %w", err)
	}
	return key.GetFingerprint(), key.GetSHA256Fingerprints(), nil
}
