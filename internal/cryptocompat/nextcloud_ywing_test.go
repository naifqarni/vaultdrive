package cryptocompat

import (
	"bytes"
	"crypto/ecdh"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/sha512"
	"encoding/hex"
	"math/big"
	"testing"

	"crypto/sha3"
	"github.com/cloudflare/circl/kem/mlkem/mlkem1024"
)

// The Nextcloud end-to-end encryption app's frozen Y-Wing golden vector
// (src/services/ywing.spec.ts, "conformance with the frozen Y-Wing golden
// vector"), rebuilt here from the same inputs.
//
// Y-Wing is not the construction the cnsa profile uses: OpenPGP's composite
// KEM (draft-ietf-openpgp-nist-bp-comp, algorithm 38) combines with SHA3-256
// and wraps with AES key wrap, Y-Wing with HKDF-SHA-512, so no vector can be
// shared between the two. What they share is the primitives: ML-KEM-1024 from
// a 64-byte seed and P-521 ECDH taking the X coordinate. The Nextcloud app
// computes them with noble (JavaScript); the server's OpenPGP library with
// CIRCL's mlkem1024 and Go's crypto/ecdh (third_party/go-crypto,
// internal/ecc/p521kem.go). Reproducing Nextcloud's bytes here shows the two
// agree on both.
func TestNextcloudYWingGoldenVector(t *testing.T) {
	seed := make([]byte, 32)
	for i := range seed {
		seed[i] = byte(i + 1)
	}
	msg := bytes.Repeat([]byte{0x42}, 32)
	eskSeed := bytes.Repeat([]byte{0x24}, 80)
	const (
		publicKeySha3  = "2e019672254cf9228361d4286d7d70c4f072bd41285a6d00c82044692e536711"
		cipherTextSha3 = "4511fe232794254fc7af3f94d1da8916c76f8f5ee0d5557c73d72c4b72ce0bfe"
		sharedSecret   = "b84745b0f7eb11c80e6188d5ec70e62993ddaefda59277b288753e3410d39610"
	)

	order := elliptic.P521().Params().N
	// deriveScalar: 1 + (wide mod (n-1)), 66 bytes big-endian.
	deriveScalar := func(wide []byte) *ecdh.PrivateKey {
		k := new(big.Int).SetBytes(wide)
		k.Mod(k, new(big.Int).Sub(order, big.NewInt(1)))
		k.Add(k, big.NewInt(1))
		priv, err := ecdh.P521().NewPrivateKey(k.FillBytes(make([]byte, 66)))
		if err != nil {
			t.Fatal(err)
		}
		return priv
	}
	sha3sum := func(b []byte) string {
		h := sha3.Sum256(b)
		return hex.EncodeToString(h[:])
	}

	expanded, err := hkdf.Key(sha512.New, seed, nil, "ywing/v1:seed-expand", 144)
	if err != nil {
		t.Fatal(err)
	}
	mlkemPub, mlkemPriv := mlkem1024.NewKeyFromSeed(expanded[:64])
	staticKey := deriveScalar(expanded[64:])
	mlkemPubBytes, _ := mlkemPub.MarshalBinary()
	staticPoint := staticKey.PublicKey().Bytes()
	if got := sha3sum(append(append([]byte{}, mlkemPubBytes...), staticPoint...)); got != publicKeySha3 {
		t.Fatalf("public key: got sha3 %s, want %s", got, publicKeySha3)
	}

	mlkemCT, ssMlkem := make([]byte, mlkem1024.CiphertextSize), make([]byte, mlkem1024.SharedKeySize)
	mlkemPub.EncapsulateTo(mlkemCT, ssMlkem, msg)
	ephemeral := deriveScalar(eskSeed)
	ecdhCT := ephemeral.PublicKey().Bytes()
	ssEcdh, err := ephemeral.ECDH(staticKey.PublicKey())
	if err != nil {
		t.Fatal(err)
	}
	if got := sha3sum(append(append([]byte{}, mlkemCT...), ecdhCT...)); got != cipherTextSha3 {
		t.Fatalf("ciphertext: got sha3 %s, want %s", got, cipherTextSha3)
	}

	combine := func(ssMlkem, ssEcdhX []byte) string {
		ikm := append(append([]byte{}, ssEcdhX...), ssMlkem...)
		info := append(append(append(append([]byte{}, mlkemCT...), ecdhCT...), staticPoint...), "ywing/v1:mlkem1024+p521+hkdf-sha-512"...)
		prk, err := hkdf.Extract(sha512.New, ikm, nil)
		if err != nil {
			t.Fatal(err)
		}
		out, err := hkdf.Expand(sha512.New, prk, string(info), 32)
		if err != nil {
			t.Fatal(err)
		}
		return hex.EncodeToString(out)
	}
	if got := combine(ssMlkem, ssEcdh); got != sharedSecret {
		t.Fatalf("encapsulated secret: got %s, want %s", got, sharedSecret)
	}

	// Decapsulation side, as the recipient: ML-KEM with the secret key from
	// the seed, ECDH with the static scalar.
	ssMlkem2 := make([]byte, mlkem1024.SharedKeySize)
	mlkemPriv.DecapsulateTo(ssMlkem2, mlkemCT)
	eph, err := ecdh.P521().NewPublicKey(ecdhCT)
	if err != nil {
		t.Fatal(err)
	}
	ssEcdh2, err := staticKey.ECDH(eph)
	if err != nil {
		t.Fatal(err)
	}
	if got := combine(ssMlkem2, ssEcdh2); got != sharedSecret {
		t.Fatalf("decapsulated secret: got %s, want %s", got, sharedSecret)
	}
}
