package server_test

import (
	"crypto/rand"
	"encoding/hex"
	"testing"

	"github.com/ProtonMail/gopenpgp/v2/crypto"
)

// tokenFor locks key under a fresh token and returns what a client sends for
// it: the locked key, and the token encrypted and signed by the user key.
func tokenFor(t *testing.T, userKR *crypto.KeyRing, key *crypto.Key) (arm, token, sig string) {
	t.Helper()
	raw := make([]byte, 32)
	rand.Read(raw)
	tok := []byte(hex.EncodeToString(raw))
	locked, err := key.Lock(tok)
	if err != nil {
		t.Fatal(err)
	}
	if arm, err = locked.Armor(); err != nil {
		t.Fatal(err)
	}
	enc, _ := userKR.Encrypt(crypto.NewPlainMessage(tok), nil)
	token, _ = enc.GetArmored()
	s, _ := userKR.SignDetached(crypto.NewPlainMessage(tok))
	sig, _ = s.GetArmored()
	return arm, token, sig
}

func addressKeyState(t *testing.T, c *client, keyID string) (active, flags float64) {
	t.Helper()
	for _, a := range c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any) {
		for _, k := range a.(J)["Keys"].([]any) {
			if k.(J)["ID"] == keyID {
				return k.(J)["Active"].(float64), k.(J)["Flags"].(float64)
			}
		}
	}
	t.Fatalf("key %s not listed", keyID)
	return
}

// TestAddressKeyMaintenance covers the key routes the web client runs after
// sign-in: marking undecryptable keys inactive, reactivating them, migrating
// keys to tokens, the legacy activation route and the password upgrade.
func TestAddressKeyMaintenance(t *testing.T) {
	c, _ := newAlice(t)
	const email = "alice@example.test"
	userKey, err := c.unlockUserKey("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	userKR, _ := crypto.NewKeyRing(userKey)
	addr := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)
	addrID := addr["ID"].(string)
	primaryID := addr["Keys"].([]any)[0].(J)["ID"].(string)
	primaryPub := addr["Keys"].([]any)[0].(J)["PublicKey"].(string)
	primaryKey := v3Key(t, unlockedAddressKeys(t, c, userKR, addrID)[primaryID])

	// A second key on the address.
	second, err := crypto.GenerateKey(email, email, "x25519", 0)
	if err != nil {
		t.Fatal(err)
	}
	secondPub, _ := second.GetArmoredPublicKey()
	// The signed key lists of the address with both keys active, and with
	// only the primary one (signed_key_lists_test.go covers the lists).
	both := func() J { return signedKeyListOf(t, []sklEntry{{primaryPub, 1, 3}, {secondPub, 0, 3}}, primaryKey) }
	skl := signedKeyListOf(t, []sklEntry{{primaryPub, 1, 3}}, primaryKey)
	arm, token, sig := tokenFor(t, userKR, second)
	secondID := c.ok("POST", "/core/v4/keys/address", merge(J{
		"AddressID": addrID, "PrivateKey": arm, "Token": token, "Signature": sig, "Primary": 0,
		"SignedKeyList": both(),
	}, c.proof("correct horse")))["Key"].(J)["ID"].(string)

	// Mark it inactive: others stop encrypting to it, signatures still verify.
	keys := []J{{"AddressKeyID": primaryID, "Active": 1}, {"AddressKeyID": secondID, "Active": 0}}
	c.ok("PUT", "/core/v4/keys/address/active", J{"AddressID": addrID, "Keys": keys, "SignedKeyList": skl})
	if active, flags := addressKeyState(t, c, secondID); active != 0 || flags != 1 {
		t.Fatalf("inactive key: Active %v Flags %v", active, flags)
	}
	if active, flags := addressKeyState(t, c, primaryID); active != 1 || flags != 3 {
		t.Fatalf("primary key: Active %v Flags %v", active, flags)
	}
	var flags []float64
	for _, k := range c.ok("GET", "/core/v4/keys/all?Email="+email, nil)["Address"].(J)["Keys"].([]any) {
		flags = append(flags, k.(J)["Flags"].(float64))
	}
	if len(flags) != 2 || flags[0] != 3 || flags[1] != 1 {
		t.Fatalf("public key flags: %v", flags)
	}

	// The primary key stays active, every key is listed once, and the list is signed.
	c.refused("PUT", "/core/v4/keys/address/active", J{"AddressID": addrID, "SignedKeyList": skl,
		"Keys": []J{{"AddressKeyID": primaryID, "Active": 0}, {"AddressKeyID": secondID, "Active": 1}}}, 422, 2000)
	c.refused("PUT", "/core/v4/keys/address/active", J{"AddressID": addrID, "SignedKeyList": skl,
		"Keys": []J{{"AddressKeyID": primaryID, "Active": 1}}}, 422, 2000)
	c.refused("PUT", "/core/v4/keys/address/active", J{"AddressID": addrID, "SignedKeyList": skl,
		"Keys": []J{{"AddressKeyID": primaryID, "Active": 1}, {"AddressKeyID": primaryID, "Active": 1}}}, 422, 2000)
	c.refused("PUT", "/core/v4/keys/address/active", J{"AddressID": addrID, "Keys": keys}, 422, 2000)
	c.refused("PUT", "/core/v4/keys/address/active", J{"AddressID": "nope", "Keys": keys, "SignedKeyList": skl}, 422, 2501)

	// Reactivate it: the same key under a new token.
	arm, token, sig = tokenFor(t, userKR, second)
	c.ok("PUT", "/core/v4/keys/address/"+secondID, J{"PrivateKey": arm, "Token": token, "Signature": sig, "SignedKeyList": both()})
	skl = both()
	if active, flags := addressKeyState(t, c, secondID); active != 1 || flags != 3 {
		t.Fatalf("reactivated key: Active %v Flags %v", active, flags)
	}
	for _, a := range c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any) {
		for _, k := range a.(J)["Keys"].([]any) {
			if k.(J)["ID"] == secondID && (k.(J)["Token"] != token || k.(J)["PrivateKey"] != arm) {
				t.Fatal("reactivation did not store the new token and key")
			}
		}
	}
	// A different key, a missing token or someone else's key is refused.
	other, err := crypto.GenerateKey(email, email, "x25519", 0)
	if err != nil {
		t.Fatal(err)
	}
	oarm, otoken, osig := tokenFor(t, userKR, other)
	c.refused("PUT", "/core/v4/keys/address/"+secondID, J{"PrivateKey": oarm, "Token": otoken, "Signature": osig, "SignedKeyList": skl}, 422, 2001)
	c.refused("PUT", "/core/v4/keys/address/"+secondID, J{"PrivateKey": arm, "Token": "", "Signature": sig, "SignedKeyList": skl}, 422, 2000)
	c.refused("PUT", "/core/v4/keys/address/nope", J{"PrivateKey": arm, "Token": token, "Signature": sig, "SignedKeyList": skl}, 422, 2501)

	// Migration re-encrypts keys under new tokens, all or nothing. Every key
	// here has a token already, so replacing it needs the password.
	c.refused("POST", "/core/v4/keys/migrate", J{
		"AddressKeys":    []J{{"ID": secondID, "PrivateKey": arm, "Token": token, "Signature": sig}},
		"SignedKeyLists": J{addrID: skl},
	}, 403, 9101)
	c.ok("PUT", "/core/v4/users/unlock", c.proof("correct horse"))
	arm, token, sig = tokenFor(t, userKR, second)
	c.ok("POST", "/core/v4/keys/migrate", J{
		"AddressKeys":    []J{{"ID": secondID, "PrivateKey": arm, "Token": token, "Signature": sig}},
		"SignedKeyLists": J{addrID: skl},
	})
	c.refused("POST", "/core/v4/keys/migrate", J{
		"AddressKeys": []J{
			{"ID": secondID, "PrivateKey": arm, "Token": token, "Signature": sig},
			{"ID": primaryID, "PrivateKey": oarm, "Token": otoken, "Signature": osig},
		},
		"SignedKeyLists": J{addrID: skl},
	}, 422, 2001)
	c.refused("POST", "/core/v4/keys/migrate", J{
		"AddressKeys":    []J{{"ID": secondID, "PrivateKey": arm, "Token": token, "Signature": sig}, {"ID": secondID, "PrivateKey": arm, "Token": token, "Signature": sig}},
		"SignedKeyLists": J{addrID: skl},
	}, 422, 2000)
	// The address has a signed key list, so migration needs no new one.
	c.ok("POST", "/core/v4/keys/migrate", J{
		"AddressKeys": []J{{"ID": secondID, "PrivateKey": arm, "Token": token, "Signature": sig}},
	})
	c.refused("POST", "/core/v4/keys/migrate", J{"AddressKeys": []J{}}, 422, 2000)

	// Legacy (token-less) activation: every key here is token-based.
	c.refused("PUT", "/core/v4/keys/"+secondID+"/activate", J{"PrivateKey": arm, "SignedKeyList": skl}, 422, 2000)
	c.refused("PUT", "/core/v4/keys/nope/activate", J{"PrivateKey": arm, "SignedKeyList": skl}, 422, 2501)
	// The user-key route that shares the pattern still answers.
	userKeyID := c.ok("GET", "/core/v4/users", nil)["User"].(J)["Keys"].([]any)[0].(J)["ID"].(string)
	c.refused("PUT", "/core/v4/keys/user/"+userKeyID, J{"PrivateKey": "k"}, 422, 2000)

	// Password upgrade: every verifier here is already version 4, so it only
	// checks the proof and keeps the password.
	res := c.ok("PUT", "/core/v4/settings/password/upgrade", merge(J{"Auth": verifierFor(t, c, "something else")}, c.proof("correct horse")))
	if res["ServerProof"] == "" || res["ServerProof"] == nil {
		t.Fatalf("upgrade: %v", res)
	}
	c.refused("PUT", "/core/v4/settings/password/upgrade", merge(J{"Auth": verifierFor(t, c, "x")}, c.proof("wrong")), 422, 8002)
	c.refused("PUT", "/core/v4/settings/password/upgrade", merge(J{"Auth": J{"Version": 3}}, c.proof("correct horse")), 422, 2001)
	if status, res := c.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login after upgrade: %v", res)
	}
}
