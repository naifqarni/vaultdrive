package server

import (
	"encoding/base64"
	"testing"

	"github.com/ProtonMail/gopenpgp/v2/crypto"
)

// A public-link visitor must be able to open Share.SharePassphrase with the
// URL password alone: the server puts the URL's key packet (SKESK) in front of
// the passphrase's data packet.
func TestURLSharePassphraseOpensWithPassword(t *testing.T) {
	key, err := crypto.GenerateKey("owner", "owner@example.test", "x25519", 0)
	if err != nil {
		t.Fatal(err)
	}
	ring, err := crypto.NewKeyRing(key)
	if err != nil {
		t.Fatal(err)
	}
	enc, err := ring.Encrypt(crypto.NewPlainMessageFromString("share passphrase"), nil)
	if err != nil {
		t.Fatal(err)
	}
	armored, err := enc.GetArmored()
	if err != nil {
		t.Fatal(err)
	}
	split, err := enc.SplitMessage()
	if err != nil {
		t.Fatal(err)
	}
	sk, err := ring.DecryptSessionKey(split.GetBinaryKeyPacket())
	if err != nil {
		t.Fatal(err)
	}
	password := []byte("url-password")
	skesk, err := crypto.EncryptSessionKeyWithPassword(sk, password)
	if err != nil {
		t.Fatal(err)
	}

	out := withKeyPacket(armored, base64.StdEncoding.EncodeToString(skesk))
	msg, err := crypto.NewPGPMessageFromArmored(out)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := crypto.DecryptMessageWithPassword(msg, password)
	if err != nil {
		t.Fatalf("decrypt with URL password: %v", err)
	}
	if plain.GetString() != "share passphrase" {
		t.Fatalf("got %q", plain.GetString())
	}

	if got := withKeyPacket("sp", "kp"); got != "sp" {
		t.Fatalf("non-OpenPGP values should pass through, got %q", got)
	}
}
