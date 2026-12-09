package cryptocompat

import (
	"bytes"
	"encoding/base64"
	"errors"
	"math/big"
	"strings"
	"testing"

	"github.com/ProtonMail/go-srp"

	"github.com/naifqarni/endtoenddrive/internal/srpmod"
)

func TestSignedModuliVerifyAgainstProtonKey(t *testing.T) {
	vectors := loadVectors(t)
	for _, modulus := range vectors.SRP.SignedModuli {
		raw, err := VerifySignedModulus(modulus.Signed)
		if err != nil {
			t.Errorf("%s: %v", modulus.ID, err)
			continue
		}
		if len(raw) != SRPByteLength {
			t.Errorf("%s: modulus is %d bytes", modulus.ID, len(raw))
		}
	}
	// The modulus the server serves must be the first vector, so the client
	// handshake in the vectors ran against it.
	if vectors.SRP.SignedModuli[0].ID != "srpmod" {
		t.Fatal("first vector modulus should be internal/srpmod")
	}
	served, err := VerifySignedModulus(srpmod.Signed)
	if err != nil {
		t.Fatalf("internal/srpmod modulus: %v", err)
	}
	fromVector, _ := VerifySignedModulus(vectors.SRP.SignedModuli[0].Signed)
	if !bytes.Equal(served, fromVector) {
		t.Fatal("vector modulus differs from internal/srpmod")
	}
}

// TestModulusKeyIsTheSameInEveryClient compares the modulus verification key
// in the web/JS crypto library with the one in go-srp (used by the Android,
// iOS and Windows clients through Proton's Go crypto bindings).
func TestModulusKeyIsTheSameInEveryClient(t *testing.T) {
	vectors := loadVectors(t)
	js, err := InspectKey(vectors.SRP.ModulusKey)
	if err != nil {
		t.Fatal(err)
	}
	goKey, err := InspectKey(srp.GetModulusKey())
	if err != nil {
		t.Fatal(err)
	}
	if js.Fingerprint != goKey.Fingerprint || js.Fingerprint != vectors.SRP.ModulusKeyFingerprint {
		t.Fatalf("modulus keys differ: js %s, go %s", js.Fingerprint, goKey.Fingerprint)
	}
	if goKey.Fingerprint != ModulusKeyFingerprint {
		t.Fatalf("ModulusKeyFingerprint constant is stale: %s", goKey.Fingerprint)
	}
}

// TestServedModulusIsSafePrime checks the group the server uses: a 2048-bit
// safe prime N = 2q + 1, with generator 2 as every client hardcodes.
func TestServedModulusIsSafePrime(t *testing.T) {
	raw, err := VerifySignedModulus(srpmod.Signed)
	if err != nil {
		t.Fatal(err)
	}
	be := make([]byte, len(raw))
	for i := range raw {
		be[len(raw)-1-i] = raw[i] // wire format is little endian
	}
	n := new(big.Int).SetBytes(be)
	if n.BitLen() != SRPBitLength {
		t.Fatalf("modulus is %d bits", n.BitLen())
	}
	q := new(big.Int).Rsh(n, 1)
	if !n.ProbablyPrime(32) || !q.ProbablyPrime(32) {
		t.Fatal("modulus is not a safe prime")
	}
}

func TestTamperedModulusIsRejected(t *testing.T) {
	// Flip one character of the modulus body. This is what a client sees if a
	// server tries to serve a modulus Proton did not sign.
	tampered := strings.Replace(srpmod.Signed, "+88jb48l", "+88jb49l", 1)
	if _, err := VerifySignedModulus(tampered); err == nil {
		t.Fatal("tampered modulus verified")
	}
}

// TestSRPHandshakeAgainstClient replays logins recorded from Proton's client
// (getRandomSrpVerifier and getSrp in @protontech/crypto) through the server
// half the Go server will run.
func TestSRPHandshakeAgainstClient(t *testing.T) {
	vectors := loadVectors(t)
	if len(vectors.SRP.Handshakes) == 0 {
		t.Fatal("no handshakes in vectors")
	}
	for i, h := range vectors.SRP.Handshakes {
		signed := vectors.SRP.SignedModuli[i].Signed
		t.Run(h.Username, func(t *testing.T) {
			if h.Version != SRPVersion {
				t.Fatalf("client produced SRP version %d, want %d", h.Version, SRPVersion)
			}
			verifier, err := ValidateSRPVerifier(h.Version, h.Salt, h.Verifier)
			if err != nil {
				t.Fatalf("verifier rejected: %v", err)
			}

			// The verifier the client sent is the one go-srp derives from the
			// same password and salt.
			derived, err := ComputeSRPVerifier(signed, []byte(h.Password), mustB64(t, h.Salt))
			if err != nil {
				t.Fatalf("derive verifier: %v", err)
			}
			if !bytes.Equal(derived, verifier) {
				t.Fatal("verifier derived in Go differs from the client's")
			}

			challenge, err := NewSRPChallengeWithSecret(signed, verifier, mustB64(t, h.ServerSecret))
			if err != nil {
				t.Fatalf("challenge: %v", err)
			}
			if challenge.ServerEphemeral != h.ServerEphemeral {
				t.Fatal("server ephemeral differs from the one the client was given")
			}
			serverProof, err := challenge.Verify(h.ClientEphemeral, h.ClientProof)
			if err != nil {
				t.Fatalf("client proof rejected: %v", err)
			}
			if serverProof != h.ExpectedServerProof {
				t.Fatal("server proof differs from what the client expects")
			}

			// Same challenge, proofs from a wrong password.
			challenge, err = NewSRPChallengeWithSecret(signed, verifier, mustB64(t, h.ServerSecret))
			if err != nil {
				t.Fatalf("challenge: %v", err)
			}
			_, err = challenge.Verify(h.WrongPassword.ClientEphemeral, h.WrongPassword.ClientProof)
			if !errors.Is(err, ErrSRPProof) {
				t.Fatalf("wrong password: got %v, want ErrSRPProof", err)
			}
		})
	}
}

// TestSRPLiveRoundTrip runs go-srp's client against a fresh random challenge,
// the path production code takes (no fixed server secret).
func TestSRPLiveRoundTrip(t *testing.T) {
	password := []byte("round trip")
	salt := []byte("0123456789")
	verifier, err := ComputeSRPVerifier(srpmod.Signed, password, salt)
	if err != nil {
		t.Fatal(err)
	}
	challenge, err := NewSRPChallenge(srpmod.Signed, verifier)
	if err != nil {
		t.Fatal(err)
	}
	client, err := srp.NewAuth(SRPVersion, "user", password, base64.StdEncoding.EncodeToString(salt), srpmod.Signed, challenge.ServerEphemeral)
	if err != nil {
		t.Fatal(err)
	}
	proofs, err := client.GenerateProofs(SRPBitLength)
	if err != nil {
		t.Fatal(err)
	}
	serverProof, err := challenge.Verify(
		base64.StdEncoding.EncodeToString(proofs.ClientEphemeral),
		base64.StdEncoding.EncodeToString(proofs.ClientProof),
	)
	if err != nil {
		t.Fatal(err)
	}
	if serverProof != base64.StdEncoding.EncodeToString(proofs.ExpectedServerProof) {
		t.Fatal("server proof mismatch")
	}
}

func TestValidateSRPVerifierRejectsBadInput(t *testing.T) {
	h := loadVectors(t).SRP.Handshakes[0]
	cases := map[string]struct {
		version        int
		salt, verifier string
	}{
		"legacy version": {2, h.Salt, h.Verifier},
		"short salt":     {4, "AAAA", h.Verifier},
		"short verifier": {4, h.Salt, "AAAA"},
		"not base64":     {4, h.Salt, "!!!"},
	}
	for name, c := range cases {
		if _, err := ValidateSRPVerifier(c.version, c.salt, c.verifier); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestComputeKeyPasswordMatchesClient(t *testing.T) {
	vectors := loadVectors(t)
	for _, k := range vectors.SRP.KeyPasswords {
		got, err := ComputeKeyPassword([]byte(k.Password), k.Salt)
		if err != nil {
			t.Fatalf("%q: %v", k.Password, err)
		}
		if got != k.KeyPassword {
			t.Errorf("%q: got %q, client computed %q", k.Password, got, k.KeyPassword)
		}
		if len(got) != 31 {
			t.Errorf("key password is %d characters, want 31", len(got))
		}
	}
	if _, err := ComputeKeyPassword([]byte("x"), "AAAA"); err == nil {
		t.Error("short salt accepted")
	}
}
