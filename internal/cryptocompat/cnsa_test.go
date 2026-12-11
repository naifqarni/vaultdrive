package cryptocompat

import (
	"bytes"
	stdcrypto "crypto"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"

	pgp "github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"github.com/ProtonMail/go-crypto/openpgp/packet"
	"github.com/ProtonMail/gopenpgp/v3/crypto"
)

// The CNSA 2.0 profile (docs/crypto-cnsa.md): ML-KEM-1024 + ECDH P-521 (38) and
// ML-DSA-87 + ECDSA P-521 (42) from draft-ietf-openpgp-nist-bp-comp. The vectors in
// testdata/nist-bp-comp are the draft's own (github.com/openpgp-pqc/draft-ietf-openpgp-nist-bp-comp,
// commit 1fd59104, made with Sequoia), so passing them checks our go-crypto additions
// (third_party/go-crypto) against an independent implementation.

func readVector(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/nist-bp-comp/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestCNSADraftVectors(t *testing.T) {
	pub, err := InspectKey(readVector(t, "pubkey-primary42-sub38.asc"))
	if err != nil {
		t.Fatal(err)
	}
	if pub.Version != 6 || pub.PrimaryAlgorithm != AlgoMLDSA87P521 || !pub.IsCNSA() || !pub.PostQuantum || !pub.PostQuantumSignatures {
		t.Fatalf("public key: %+v", pub)
	}
	if len(pub.Fingerprint) != 64 {
		t.Errorf("fingerprint %q", pub.Fingerprint)
	}

	secret, err := crypto.NewKeyFromArmored(readVector(t, "seckey-primary42-sub38.asc"))
	if err != nil {
		t.Fatal(err)
	}
	ring, err := crypto.NewKeyRing(secret)
	if err != nil {
		t.Fatal(err)
	}
	pubKey, err := crypto.NewKeyFromArmored(readVector(t, "pubkey-primary42-sub38.asc"))
	if err != nil {
		t.Fatal(err)
	}
	pubRing, _ := crypto.NewKeyRing(pubKey)

	msg := readVector(t, "encrypted-alg38_signed-alg42.asc")
	info, err := ValidateArmoredMessage(msg)
	if err != nil || !info.PostQuantum || !info.AEAD {
		t.Fatalf("message: %+v %v", info, err)
	}
	dec, err := crypto.PGP().Decryption().DecryptionKeys(ring).VerificationKeys(pubRing).New()
	if err != nil {
		t.Fatal(err)
	}
	res, err := dec.Decrypt([]byte(msg), crypto.Armor)
	if err != nil {
		t.Fatalf("decrypt the draft's message: %v", err)
	}
	want := readVector(t, "Testing.txt")
	if string(res.Bytes()) != want {
		t.Fatalf("plaintext %q, want %q", res.Bytes(), want)
	}
	if err := res.SignatureError(); err != nil {
		t.Fatalf("embedded ML-DSA-87+ECDSA-P-521 signature: %v", err)
	}

	// The session key matches the draft's metadata.
	var meta struct{ SessionKey string }
	if err := json.Unmarshal([]byte(readVector(t, "metadata-alg42.json")), &meta); err != nil {
		t.Fatal(err)
	}
	sk, err := dec.DecryptSessionKey(mustBinary(t, msg))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(hex.EncodeToString(sk.Key), meta.SessionKey) {
		t.Errorf("session key %x, want %s", sk.Key, meta.SessionKey)
	}

	// The detached signature (SHA3-512) over the same text, as the server checks one.
	sig := readVector(t, "detached-alg42.asc")
	if err := ValidateArmoredSignature(sig); err != nil {
		t.Fatal(err)
	}
	if err := VerifyDetached([]string{readVector(t, "pubkey-primary42-sub38.asc")}, []byte(want), []byte(sig), true, ""); err != nil {
		t.Fatalf("detached signature: %v", err)
	}
	if err := VerifyDetached([]string{readVector(t, "pubkey-primary42-sub38.asc")}, []byte("Testing!\n"), []byte(sig), true, ""); err == nil {
		t.Fatal("a signature over other data verified")
	}
}

func mustBinary(t *testing.T, armored string) []byte {
	t.Helper()
	data, err := Dearmor(armored, ArmorMessage)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// TestCNSAGoRoundTrip makes a CNSA key in Go, signs, encrypts, locks it, and reads it all back.
func TestCNSAGoRoundTrip(t *testing.T) {
	cfg := &packet.Config{V6Keys: true, Algorithm: packet.PubKeyAlgoMldsa87P521, DefaultHash: 0}
	entity, err := pgp.NewEntity("cnsa", "", "cnsa@example.test", cfg)
	if err != nil {
		t.Fatal(err)
	}
	if entity.PrimaryKey.PubKeyAlgo != packet.PubKeyAlgoMldsa87P521 || entity.Subkeys[0].PublicKey.PubKeyAlgo != packet.PubKeyAlgoMlkem1024P521 {
		t.Fatalf("algorithms %d / %d", entity.PrimaryKey.PubKeyAlgo, entity.Subkeys[0].PublicKey.PubKeyAlgo)
	}
	var pubBuf bytes.Buffer
	w, _ := armor.Encode(&pubBuf, ArmorPublicKey, nil)
	if err := entity.Serialize(w); err != nil {
		t.Fatal(err)
	}
	w.Close()
	info, err := InspectKey(pubBuf.String())
	if err != nil || !info.IsCNSA() {
		t.Fatalf("%+v %v", info, err)
	}

	// Lock it the way clients store keys; the server only takes locked keys.
	if err := entity.EncryptPrivateKeys([]byte("passphrase"), nil); err != nil {
		t.Fatal(err)
	}
	var secBuf bytes.Buffer
	w, _ = armor.Encode(&secBuf, ArmorPrivateKey, nil)
	if err := entity.SerializePrivateWithoutSigning(w, nil); err != nil {
		t.Fatal(err)
	}
	w.Close()
	if info, err := ValidateLockedPrivateKey(secBuf.String()); err != nil || !info.IsCNSA() {
		t.Fatalf("locked key: %+v %v", info, err)
	}

	key, err := crypto.NewKeyFromArmored(secBuf.String())
	if err != nil {
		t.Fatal(err)
	}
	unlocked, err := key.Unlock([]byte("passphrase"))
	if err != nil {
		t.Fatal(err)
	}
	ring, _ := crypto.NewKeyRing(unlocked)
	enc, _ := crypto.PGP().Encryption().Recipients(ring).SigningKeys(ring).New()
	ct, err := enc.Encrypt([]byte("hello"))
	if err != nil {
		t.Fatal(err)
	}
	armored, _ := ct.ArmorBytes()
	if info, err := ValidateArmoredMessage(string(armored)); err != nil || !info.PostQuantum {
		t.Fatalf("%+v %v", info, err)
	}
	dec, _ := crypto.PGP().Decryption().DecryptionKeys(ring).VerificationKeys(ring).New()
	res, err := dec.Decrypt(armored, crypto.Armor)
	if err != nil || string(res.Bytes()) != "hello" || res.SignatureError() != nil {
		t.Fatalf("round trip: %v %v", err, res.SignatureError())
	}

	signer, _ := crypto.PGP().Sign().SigningKeys(ring).Detached().New()
	sig, err := signer.Sign([]byte("manifest"), crypto.Armor)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyManifestSignature([]string{pubBuf.String()}, []byte("manifest"), string(sig)); err != nil {
		t.Fatal(err)
	}
}

// TestCNSARejectsShortDigest: a composite ML-DSA + ECDSA signature needs a digest of at least
// 384 bits (draft-ietf-openpgp-nist-bp-comp, minimum digest size). Go refuses to make one over
// SHA-256 rather than silently producing a signature other implementations must reject.
func TestCNSARejectsShortDigest(t *testing.T) {
	entity, err := pgp.NewEntity("cnsa", "", "cnsa@example.test", &packet.Config{V6Keys: true, Algorithm: packet.PubKeyAlgoMldsa87P521})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err = pgp.DetachSign(&out, entity, strings.NewReader("data"), &packet.Config{DefaultHash: stdcrypto.SHA256, Rand: rand.Reader})
	if err == nil {
		// go-crypto may pick a stronger hash than asked; then it must be at least SHA-384.
		sig, perr := packet.Read(&out)
		if perr != nil {
			t.Fatal(perr)
		}
		if h := sig.(*packet.Signature).Hash; h.Size() < 48 {
			t.Fatalf("signed with a %d-byte digest", h.Size())
		}
	}
}
