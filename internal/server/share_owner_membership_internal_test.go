package server

import (
	"bytes"
	"encoding/base64"
	"testing"

	"github.com/ProtonMail/gopenpgp/v2/crypto"
)

func TestOwnerMembershipKeyPacket(t *testing.T) {
	key, err := crypto.GenerateKey("alice", "alice@example.test", "x25519", 0)
	if err != nil {
		t.Fatal(err)
	}
	ring, err := crypto.NewKeyRing(key)
	if err != nil {
		t.Fatal(err)
	}
	msg, err := ring.Encrypt(crypto.NewPlainMessage([]byte("share passphrase")), nil)
	if err != nil {
		t.Fatal(err)
	}
	armored, err := msg.GetArmored()
	if err != nil {
		t.Fatal(err)
	}
	split, err := msg.SplitMessage()
	if err != nil {
		t.Fatal(err)
	}
	m := ownerMembership("s", "a", "k", "alice@example.test", armored, 1)
	got, err := base64.StdEncoding.DecodeString(m["KeyPacket"].(string))
	if err != nil || !bytes.Equal(got, split.GetBinaryKeyPacket()) {
		t.Fatalf("key packet %v, want the passphrase's", m["KeyPacket"])
	}
	if m := ownerMembership("s", "a", "k", "alice@example.test", "not armored", 1); m["KeyPacket"] != nil {
		t.Fatalf("key packet of a non-message: %v", m["KeyPacket"])
	}
}
