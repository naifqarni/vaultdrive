package cryptocompat

import (
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/ProtonMail/bcrypt"
	"github.com/ProtonMail/go-srp"
	"github.com/ProtonMail/gopenpgp/v3/crypto"
)

const (
	// SRPBitLength is the size of the SRP group. Every SRP value on the wire
	// (modulus, verifier, ephemerals, proofs) is 256 bytes, little endian,
	// standard base64.
	SRPBitLength = 2048
	// SRPByteLength is SRPBitLength in bytes.
	SRPByteLength = SRPBitLength / 8
	// SRPVersion is the auth version current clients create verifiers with.
	// Version 3 uses the same password hash; versions 0 to 2 are legacy
	// username-salted schemes a new server never needs to issue.
	SRPVersion = 4
	// SRPSaltLength is the size of the random SRP salt clients generate.
	SRPSaltLength = 10
	// KeySaltLength is the size of a key salt (GET core/v4/keys/salts).
	KeySaltLength = 16
)

// ModulusKeyFingerprint is the fingerprint of Proton's SRP modulus signing
// key, the public key compiled into every client (see docs/crypto.md).
const ModulusKeyFingerprint = "248097092b458509c508dac0350585c4e9518f26"

// VerifySignedModulus checks a cleartext-signed modulus against Proton's SRP
// modulus key, exactly as clients do, and returns the raw little-endian
// modulus bytes.
func VerifySignedModulus(signedModulus string) ([]byte, error) {
	key, err := crypto.NewKeyFromArmored(srp.GetModulusKey())
	if err != nil {
		return nil, fmt.Errorf("cryptocompat: modulus key: %w", err)
	}
	verifier, err := crypto.PGP().Verify().VerificationKey(key).New()
	if err != nil {
		return nil, fmt.Errorf("cryptocompat: modulus verifier: %w", err)
	}
	result, err := verifier.VerifyCleartext([]byte(signedModulus))
	if err != nil {
		return nil, fmt.Errorf("cryptocompat: modulus is not a cleartext message: %w", err)
	}
	if err := result.SignatureError(); err != nil {
		return nil, fmt.Errorf("cryptocompat: modulus signature: %w", err)
	}
	modulus, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(result.Cleartext())))
	if err != nil {
		return nil, fmt.Errorf("cryptocompat: modulus encoding: %w", err)
	}
	if len(modulus) != SRPByteLength {
		return nil, fmt.Errorf("cryptocompat: modulus is %d bytes, want %d", len(modulus), SRPByteLength)
	}
	return modulus, nil
}

// ValidateSRPVerifier checks the fields a client sends when it sets a password
// (account creation, password change, public link creation): a base64 salt of
// SRPSaltLength bytes and a base64 verifier of SRPByteLength bytes. It returns
// the decoded verifier.
func ValidateSRPVerifier(version int, saltB64, verifierB64 string) ([]byte, error) {
	if version != SRPVersion && version != 3 {
		return nil, fmt.Errorf("cryptocompat: unsupported SRP version %d", version)
	}
	salt, err := base64.StdEncoding.DecodeString(saltB64)
	if err != nil {
		return nil, fmt.Errorf("cryptocompat: SRP salt encoding: %w", err)
	}
	if len(salt) != SRPSaltLength {
		return nil, fmt.Errorf("cryptocompat: SRP salt is %d bytes, want %d", len(salt), SRPSaltLength)
	}
	verifier, err := base64.StdEncoding.DecodeString(verifierB64)
	if err != nil {
		return nil, fmt.Errorf("cryptocompat: SRP verifier encoding: %w", err)
	}
	if len(verifier) != SRPByteLength {
		return nil, fmt.Errorf("cryptocompat: SRP verifier is %d bytes, want %d", len(verifier), SRPByteLength)
	}
	return verifier, nil
}

// SRPChallenge is the server side of one login attempt. Create it when the
// client calls POST core/v4/auth/info, keep it (keyed by SRPSession) until the
// client calls POST core/v4/auth, and use it once.
type SRPChallenge struct {
	server *srp.Server
	// ServerEphemeral is B, base64, for the auth/info response.
	ServerEphemeral string
}

// NewSRPChallenge starts a login attempt for a stored verifier.
func NewSRPChallenge(signedModulus string, verifier []byte) (*SRPChallenge, error) {
	modulus, err := VerifySignedModulus(signedModulus)
	if err != nil {
		return nil, err
	}
	server, err := srp.NewServer(modulus, verifier, SRPBitLength)
	if err != nil {
		return nil, fmt.Errorf("cryptocompat: SRP server: %w", err)
	}
	return newChallenge(server)
}

// NewSRPChallengeWithSecret is NewSRPChallenge with a caller-chosen server
// secret b (little endian). It exists so recorded handshakes can be replayed
// in tests; production code must use NewSRPChallenge.
func NewSRPChallengeWithSecret(signedModulus string, verifier, secret []byte) (*SRPChallenge, error) {
	modulus, err := VerifySignedModulus(signedModulus)
	if err != nil {
		return nil, err
	}
	server, err := srp.NewServerWithSecret(modulus, verifier, secret, SRPBitLength)
	if err != nil {
		return nil, fmt.Errorf("cryptocompat: SRP server: %w", err)
	}
	return newChallenge(server)
}

func newChallenge(server *srp.Server) (*SRPChallenge, error) {
	ephemeral, err := server.GenerateChallenge()
	if err != nil {
		return nil, fmt.Errorf("cryptocompat: SRP challenge: %w", err)
	}
	return &SRPChallenge{
		server:          server,
		ServerEphemeral: base64.StdEncoding.EncodeToString(ephemeral),
	}, nil
}

// ErrSRPProof means the client proof did not match: wrong password.
var ErrSRPProof = errors.New("cryptocompat: SRP client proof is invalid")

// Verify checks ClientEphemeral and ClientProof from POST core/v4/auth and
// returns the base64 ServerProof to send back. Clients compare ServerProof
// with their own expected value and fail the login if it differs.
func (c *SRPChallenge) Verify(clientEphemeralB64, clientProofB64 string) (string, error) {
	clientEphemeral, err := base64.StdEncoding.DecodeString(clientEphemeralB64)
	if err != nil {
		return "", fmt.Errorf("cryptocompat: client ephemeral encoding: %w", err)
	}
	clientProof, err := base64.StdEncoding.DecodeString(clientProofB64)
	if err != nil {
		return "", fmt.Errorf("cryptocompat: client proof encoding: %w", err)
	}
	if len(clientEphemeral) != SRPByteLength || len(clientProof) != SRPByteLength {
		return "", fmt.Errorf("cryptocompat: client ephemeral and proof must be %d bytes", SRPByteLength)
	}
	serverProof, err := c.server.VerifyProofs(clientEphemeral, clientProof)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrSRPProof, err)
	}
	return base64.StdEncoding.EncodeToString(serverProof), nil
}

// ComputeSRPVerifier derives the verifier a client would send for a password.
// The server never needs this in production (it never sees passwords); it is
// here for tests and for seeding accounts from an admin tool.
func ComputeSRPVerifier(signedModulus string, password, salt []byte) ([]byte, error) {
	auth, err := srp.NewAuthForVerifier(password, signedModulus, salt)
	if err != nil {
		return nil, fmt.Errorf("cryptocompat: SRP auth: %w", err)
	}
	return auth.GenerateVerifier(SRPBitLength)
}

// ComputeKeyPassword derives the passphrase that locks a user key from the
// login password and a 16-byte key salt: bcrypt ($2y$, cost 10) with the salt,
// keeping only the 31 character hash and dropping the 29 character prefix.
// Clients do this locally; the server only stores and returns the salt. The
// same derivation protects public link share keys.
func ComputeKeyPassword(password []byte, saltB64 string) (string, error) {
	salt, err := base64.StdEncoding.DecodeString(saltB64)
	if err != nil {
		return "", fmt.Errorf("cryptocompat: key salt encoding: %w", err)
	}
	if len(salt) != KeySaltLength {
		return "", fmt.Errorf("cryptocompat: key salt is %d bytes, want %d", len(salt), KeySaltLength)
	}
	if len(password) == 0 {
		return "", errors.New("cryptocompat: empty password")
	}
	encodedSalt := base64.NewEncoding("./ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789").
		WithPadding(base64.NoPadding).EncodeToString(salt)
	hashed, err := bcrypt.HashBytes(password, []byte("$2y$10$"+encodedSalt))
	if err != nil {
		return "", fmt.Errorf("cryptocompat: bcrypt: %w", err)
	}
	if len(hashed) != 60 {
		return "", fmt.Errorf("cryptocompat: unexpected bcrypt output length %d", len(hashed))
	}
	return string(hashed[29:]), nil
}

// constantTimeEqual compares two byte slices without leaking where they differ.
func constantTimeEqual(a, b []byte) bool {
	return subtle.ConstantTimeCompare(a, b) == 1
}
