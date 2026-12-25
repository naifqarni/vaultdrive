package server_test

import (
	"testing"

	"github.com/ProtonMail/gopenpgp/v2/crypto"
)

// POST /core/v4/keys/migrate replaces the token that unlocks an address
// key. Every address key on this server already has one, and the server
// cannot tell whether a new token opens: a stolen session without the
// password could overwrite it with junk and lock the owner out of the
// address key, and with it out of everything shared with the address. So
// replacing an existing token needs the password, as PUT
// /core/v4/keys/tokens does, and a token must at least be an OpenPGP
// message.
func TestKeyMigrationCannotDestroyTokensWithoutPassword(t *testing.T) {
	c, _ := newAlice(t)
	userKey, err := c.unlockUserKey("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	userKR, _ := crypto.NewKeyRing(userKey)
	addr := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)
	addrID := addr["ID"].(string)
	kj := addr["Keys"].([]any)[0].(J)
	keyID, pub, storedKey, storedToken := kj["ID"].(string), kj["PublicKey"].(string), kj["PrivateKey"].(string), kj["Token"].(string)
	primary := v3Key(t, unlockedAddressKeys(t, c, userKR, addrID)[keyID])
	// The owner publishes a signed key list, as clients do with their keys.
	c.ok("POST", "/core/v4/keys/signedkeylists", J{"AddressID": addrID,
		"SignedKeyList": signedKeyListOf(t, []sklEntry{{pub, 1, 3}}, primary)})

	// A session without the password scope, sending the stored locked key
	// under a token encrypted to a key of its own.
	junkKey, _ := crypto.GenerateKey("x", "x@example.test", "x25519", 0)
	junkKR, _ := crypto.NewKeyRing(junkKey)
	enc, _ := junkKR.Encrypt(crypto.NewPlainMessageFromString("junk"), nil)
	junkToken, _ := enc.GetArmored()
	s, _ := junkKR.SignDetached(crypto.NewPlainMessageFromString("junk"))
	junkSig, _ := s.GetArmored()
	c.refused("POST", "/core/v4/keys/migrate", J{"AddressKeys": []J{{"ID": keyID, "PrivateKey": storedKey, "Token": junkToken, "Signature": junkSig}}}, 403, 9101)
	if got := c.ok("GET", "/core/v4/addresses/"+addrID, nil)["Address"].(J)["Keys"].([]any)[0].(J)["Token"]; got != storedToken {
		t.Fatal("the address key's token was replaced without the password")
	}
	// A token that is no OpenPGP message is refused even with the password.
	c.refused("POST", "/core/v4/keys/migrate", merge(J{"AddressKeys": []J{{"ID": keyID, "PrivateKey": storedKey, "Token": "junk", "Signature": junkSig}}},
		c.proof("correct horse")), 422, 2001)

	// With the password, a real re-encryption goes through.
	locked, _ := crypto.NewKeyFromArmored(storedKey)
	unlocked, err := locked.Unlock([]byte(decryptToken(t, storedToken, userKR)))
	if err != nil {
		t.Fatal(err)
	}
	arm, token, sig := tokenFor(t, userKR, unlocked)
	c.ok("POST", "/core/v4/keys/migrate", merge(J{"AddressKeys": []J{{"ID": keyID, "PrivateKey": arm, "Token": token, "Signature": sig}}},
		c.proof("correct horse")))
}
