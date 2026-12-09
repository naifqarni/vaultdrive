package server_test

import (
	"crypto/rand"
	"encoding/base64"
	"testing"

	"github.com/ProtonMail/go-srp"
	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/srpmod"
)

// pgpPair encrypts text to the parent key and returns the armored message
// plus its session key encrypted to the share key (what clients send as
// PassphraseKeyPacket / NameKeyPacket when they share a link).
func pgpPair(t *testing.T, parent, share *crypto.KeyRing, text string) (armored, shareKeyPacket string) {
	t.Helper()
	enc, err := parent.Encrypt(crypto.NewPlainMessageFromString(text), nil)
	if err != nil {
		t.Fatal(err)
	}
	split, err := enc.SplitMessage()
	if err != nil {
		t.Fatal(err)
	}
	sk, err := parent.DecryptSessionKey(split.GetBinaryKeyPacket())
	if err != nil {
		t.Fatal(err)
	}
	kp, err := share.EncryptSessionKey(sk)
	if err != nil {
		t.Fatal(err)
	}
	if armored, err = enc.GetArmored(); err != nil {
		t.Fatal(err)
	}
	return armored, base64.StdEncoding.EncodeToString(kp)
}

func keyRing(t *testing.T, name string) *crypto.KeyRing {
	t.Helper()
	k, err := crypto.GenerateKey(name, name+"@example.test", "x25519", 0)
	if err != nil {
		t.Fatal(err)
	}
	r, err := crypto.NewKeyRing(k)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func openWith(t *testing.T, ring *crypto.KeyRing, armored any) string {
	t.Helper()
	msg, err := crypto.NewPGPMessageFromArmored(armored.(string))
	if err != nil {
		t.Fatal(err)
	}
	plain, err := ring.Decrypt(msg, nil, 0)
	if err != nil {
		return ""
	}
	return plain.GetString()
}

// TestShareRootUsesShareKeyPackets: the root of a public link has no parent
// for the visitor, so its passphrase and name must open with the share key.
// The owner, who still sees the parent, gets them as stored.
func TestShareRootUsesShareKeyPackets(t *testing.T) {
	alice, v, root := setup(t)
	parentKey, shareKey := keyRing(t, "parent"), keyRing(t, "share")
	pass, passKP := pgpPair(t, parentKey, shareKey, "node passphrase")
	name, nameKP := pgpPair(t, parentKey, shareKey, "report.txt")

	shared := alice.ok("POST", "/drive/v2/volumes/"+v+"/folders", J{
		"ParentLinkID": root, "NodeKey": "k", "NodeHashKey": "hk", "NodePassphrase": pass, "NodePassphraseSignature": "s",
		"SignatureEmail": "alice@example.test", "Name": name, "Hash": "hash:shared",
	})["Folder"].(J)["ID"].(string)
	addr := alice.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"]
	shareID := alice.ok("POST", "/drive/volumes/"+v+"/shares", J{"AddressID": addr, "RootLinkID": shared, "ShareKey": "sk",
		"SharePassphrase": "sp", "SharePassphraseSignature": "sps", "PassphraseKeyPacket": passKP, "NameKeyPacket": nameKP,
		"Name": "New Share"})["Share"].(J)["ID"].(string)

	const password = "abcdefghijkl"
	salt := make([]byte, 10)
	rand.Read(salt)
	vauth, err := srp.NewAuthForVerifier([]byte(password), srpmod.Signed, salt)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := vauth.GenerateVerifier(2048)
	if err != nil {
		t.Fatal(err)
	}
	token := alice.ok("POST", "/drive/shares/"+shareID+"/urls", J{"CreatorEmail": "alice@example.test", "Permissions": 4,
		"Flags": 2, "MaxAccesses": 0, "UrlPasswordSalt": base64.StdEncoding.EncodeToString(salt), "SharePasswordSalt": "c2FsdA==",
		"SRPVerifier": base64.StdEncoding.EncodeToString(verifier), "SRPModulusID": srpmod.ID,
		"SharePassphraseKeyPacket": "kp", "Password": "encrypted-password", "ExpirationDuration": 0,
	})["ShareURL"].(J)["Token"].(string)

	owner := alice.links(v, shared)[0].(J)["Link"].(J)
	if owner["NodePassphrase"] != pass || owner["Name"] != name {
		t.Fatal("the owner should get the passphrase and name as stored")
	}

	anon := &client{t: t, base: alice.base}
	if status, res := publicLogin(anon, token, password); status != 200 {
		t.Fatalf("public auth: %d %v", status, res)
	}
	pub := anon.ok("POST", "/drive/unauth/v2/volumes/"+v+"/links", J{"LinkIDs": []string{shared}})["Links"].([]any)[0].(J)["Link"].(J)
	if got := openWith(t, shareKey, pub["NodePassphrase"]); got != "node passphrase" {
		t.Fatalf("visitor passphrase does not open with the share key: %q", got)
	}
	if got := openWith(t, shareKey, pub["Name"]); got != "report.txt" {
		t.Fatalf("visitor name does not open with the share key: %q", got)
	}
}
