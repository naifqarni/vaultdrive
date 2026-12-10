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

// An invitee opens the invitation's Share.Passphrase with their own key: the
// server puts the invitation's key packet (the passphrase session key
// encrypted to the invitee) in front of the passphrase's data packet.
func TestInvitationPassphraseOpensWithInviteeKey(t *testing.T) {
	ring := func(name string) *crypto.KeyRing {
		key, err := crypto.GenerateKey(name, name+"@example.test", "x25519", 0)
		if err != nil {
			t.Fatal(err)
		}
		r, err := crypto.NewKeyRing(key)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	owner, invitee := ring("owner"), ring("invitee")
	enc, err := owner.Encrypt(crypto.NewPlainMessageFromString("share passphrase"), nil)
	if err != nil {
		t.Fatal(err)
	}
	armored, _ := enc.GetArmored()
	split, _ := enc.SplitMessage()
	sk, err := owner.DecryptSessionKey(split.GetBinaryKeyPacket())
	if err != nil {
		t.Fatal(err)
	}
	pkesk, err := invitee.EncryptSessionKey(sk)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := invitee.Decrypt(enc, nil, 0); err == nil {
		t.Fatal("the stored passphrase should not open with the invitee key")
	}
	msg, err := crypto.NewPGPMessageFromArmored(withKeyPacket(armored, base64.StdEncoding.EncodeToString(pkesk)))
	if err != nil {
		t.Fatal(err)
	}
	plain, err := invitee.Decrypt(msg, nil, 0)
	if err != nil || plain.GetString() != "share passphrase" {
		t.Fatalf("invitee decrypt: %v", err)
	}
}

// Membership signatures are served armored whether the client sent them
// armored or as base64 binary.
func TestArmoredSignature(t *testing.T) {
	key, err := crypto.GenerateKey("signer", "signer@example.test", "x25519", 0)
	if err != nil {
		t.Fatal(err)
	}
	ring, err := crypto.NewKeyRing(key)
	if err != nil {
		t.Fatal(err)
	}
	data := crypto.NewPlainMessageFromString("key packet")
	sig, err := ring.SignDetached(data)
	if err != nil {
		t.Fatal(err)
	}
	armored := armoredSignature(base64.StdEncoding.EncodeToString(sig.GetBinary()))
	parsed, err := crypto.NewPGPSignatureFromArmored(armored)
	if err != nil {
		t.Fatalf("not armored: %v", err)
	}
	if err := ring.VerifyDetached(data, parsed, 0); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if armoredSignature(armored) != armored || armoredSignature("") != "" || armoredSignature("sks") != "sks" {
		t.Fatal("armored, empty and non-base64 values should pass through")
	}
}

// A member loads a share (GET drive/shares/{id}) and finds the passphrase
// open both with their own key, through the key packet of their membership,
// and with the shared folder's node key, as it was made: Proton's apps open
// it with the node key to manage the share (an editor allowed to manage
// access), and failed with "Failed to fetch sharing info" when the server
// replaced the node key's packet with the member's.
func TestMemberSharePassphraseOpensWithNodeKey(t *testing.T) {
	ring := func(name string) *crypto.KeyRing {
		key, err := crypto.GenerateKey(name, name+"@example.test", "x25519", 0)
		if err != nil {
			t.Fatal(err)
		}
		r, err := crypto.NewKeyRing(key)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	node, owner, member := ring("node"), ring("owner"), ring("member")
	both, err := node.Copy()
	if err != nil {
		t.Fatal(err)
	}
	ownerKey, _ := owner.GetKey(0)
	if err := both.AddKey(ownerKey); err != nil {
		t.Fatal(err)
	}
	enc, err := both.Encrypt(crypto.NewPlainMessageFromString("share passphrase"), nil)
	if err != nil {
		t.Fatal(err)
	}
	armored, _ := enc.GetArmored()
	split, _ := enc.SplitMessage()
	sk, err := node.DecryptSessionKey(split.GetBinaryKeyPacket())
	if err != nil {
		t.Fatal(err)
	}
	pkesk, err := member.EncryptSessionKey(sk)
	if err != nil {
		t.Fatal(err)
	}
	msg, err := crypto.NewPGPMessageFromArmored(withExtraKeyPacket(armored, base64.StdEncoding.EncodeToString(pkesk)))
	if err != nil {
		t.Fatal(err)
	}
	for name, r := range map[string]*crypto.KeyRing{"member": member, "node": node, "owner": owner} {
		plain, err := r.Decrypt(msg, nil, 0)
		if err != nil || plain.GetString() != "share passphrase" {
			t.Fatalf("decrypt with the %s key: %v", name, err)
		}
	}
	if got := withExtraKeyPacket("sp", "kp"); got != "sp" {
		t.Fatalf("non-OpenPGP values should pass through, got %q", got)
	}
}
