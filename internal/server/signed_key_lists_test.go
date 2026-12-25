package server_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ProtonMail/gopenpgp/v2/crypto"
	pgp3 "github.com/ProtonMail/gopenpgp/v3/crypto"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// sklEntry is one key of a signed key list built by a test.
type sklEntry struct {
	Armored string // the key, public or private (locked is fine)
	Primary int
	Flags   int
}

// signedKeyListOf builds a signed key list the way Proton's web client does
// (getSignedKeyList): the entries as JSON, signed as text by signers in the
// key-list signature context.
func signedKeyListOf(t *testing.T, entries []sklEntry, signers ...*pgp3.Key) J {
	t.Helper()
	type item struct {
		Primary            int
		Flags              int
		Fingerprint        string
		SHA256Fingerprints []string
	}
	items := []item{}
	for _, e := range entries {
		k, err := pgp3.NewKeyFromArmored(e.Armored)
		if err != nil {
			t.Fatal(err)
		}
		items = append(items, item{e.Primary, e.Flags, k.GetFingerprint(), k.GetSHA256Fingerprints()})
	}
	data, _ := json.Marshal(items)
	return J{"Data": string(data), "Signature": sklSignature(t, string(data), signers...)}
}

func sklSignature(t *testing.T, data string, signers ...*pgp3.Key) string {
	t.Helper()
	kr, err := pgp3.NewKeyRing(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range signers {
		if err := kr.AddKey(k); err != nil {
			t.Fatal(err)
		}
	}
	signer, err := pgp3.PGP().Sign().SigningKeys(kr).Utf8().Detached().
		SigningContext(pgp3.NewSigningContext("key-transparency.key-list", false)).New()
	if err != nil {
		t.Fatal(err)
	}
	sig, err := signer.Sign([]byte(data), pgp3.Armor)
	if err != nil {
		t.Fatal(err)
	}
	return string(sig)
}

// v3Key turns an unlocked gopenpgp v2 key into a v3 one, for signing.
func v3Key(t *testing.T, k *crypto.Key) *pgp3.Key {
	t.Helper()
	arm, err := k.Armor()
	if err != nil {
		t.Fatal(err)
	}
	k3, err := pgp3.NewKeyFromArmored(arm)
	if err != nil {
		t.Fatal(err)
	}
	return k3
}

// unlockedAddressKeys unlocks every key of an address with the user key, as
// a client does after sign-in, by key ID.
func unlockedAddressKeys(t *testing.T, c *client, userKR *crypto.KeyRing, addrID string) map[string]*crypto.Key {
	t.Helper()
	out := map[string]*crypto.Key{}
	addr := c.ok("GET", "/core/v4/addresses/"+addrID, nil)["Address"].(J)
	for _, k := range addr["Keys"].([]any) {
		kj := k.(J)
		token := decryptToken(t, kj["Token"].(string), userKR)
		locked, err := crypto.NewKeyFromArmored(kj["PrivateKey"].(string))
		if err != nil {
			t.Fatal(err)
		}
		unlocked, err := locked.Unlock([]byte(token))
		if err != nil {
			t.Fatal(err)
		}
		out[kj["ID"].(string)] = unlocked
	}
	return out
}

// TestSignedKeyLists covers the signed key lists: kept with the key changes
// that carry them, checked against the address's keys and its primary key's
// signature, and served with the address, its public keys and its history.
func TestSignedKeyLists(t *testing.T) {
	c, st := newAlice(t)
	const email = "alice@example.test"
	userKey, err := c.unlockUserKey("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	userKR, _ := crypto.NewKeyRing(userKey)
	addr := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)
	addrID := addr["ID"].(string)
	if addr["SignedKeyList"] != nil {
		t.Fatalf("an address without a list: %v", addr["SignedKeyList"])
	}
	firstKey := addr["Keys"].([]any)[0].(J)
	firstID, firstPub := firstKey["ID"].(string), firstKey["PublicKey"].(string)
	first := v3Key(t, unlockedAddressKeys(t, c, userKR, addrID)[firstID])

	// The client publishes the first list for an address that has none.
	one := []sklEntry{{firstPub, 1, 3}}
	skl1 := signedKeyListOf(t, one, first)
	got := c.ok("POST", "/core/v4/keys/signedkeylists", J{"AddressID": addrID, "SignedKeyList": skl1})["SignedKeyList"].(J)
	if got["Revision"] != 1.0 || got["Data"] != skl1["Data"] || got["Signature"] != skl1["Signature"] || got["MinEpochID"] != nil {
		t.Fatalf("published list: %v", got)
	}
	// Sending it again adds no revision.
	if r := c.ok("POST", "/core/v4/keys/signedkeylists", J{"AddressID": addrID, "SignedKeyList": skl1})["SignedKeyList"].(J); r["Revision"] != 1.0 {
		t.Fatalf("republished list: %v", r)
	}
	// It is served with the address, the public keys and the legacy route.
	served := c.ok("GET", "/core/v4/addresses/"+addrID, nil)["Address"].(J)["SignedKeyList"].(J)
	if served["Data"] != skl1["Data"] || served["Revision"] != 1.0 {
		t.Fatalf("address list: %v", served)
	}
	if l := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["SignedKeyList"].(J); l["Revision"] != 1.0 {
		t.Fatalf("addresses list: %v", l)
	}
	if l := c.ok("GET", "/core/v4/keys/all?Email="+email, nil)["Address"].(J)["SignedKeyList"].(J); l["Data"] != skl1["Data"] {
		t.Fatalf("public keys list: %v", l)
	}
	if l := c.ok("GET", "/core/v4/keys?Email="+email, nil)["SignedKeyList"].(J); l["Data"] != skl1["Data"] {
		t.Fatalf("legacy public keys list: %v", l)
	}

	// Lists that do not describe the address's keys, or that its primary key
	// did not sign, are refused.
	other, err := crypto.GenerateKey(email, email, "x25519", 0)
	if err != nil {
		t.Fatal(err)
	}
	otherArm, _ := other.GetArmoredPublicKey()
	other3 := v3Key(t, other)
	post := func(l J) {
		c.refused("POST", "/core/v4/keys/signedkeylists", J{"AddressID": addrID, "SignedKeyList": l}, 422, 2000)
	}
	post(signedKeyListOf(t, one, other3))                                           // signed by a stranger
	post(signedKeyListOf(t, []sklEntry{{otherArm, 1, 3}}, other3))                  // a key not on the address
	post(signedKeyListOf(t, []sklEntry{{firstPub, 0, 3}}, first))                   // primary flag wrong
	post(signedKeyListOf(t, []sklEntry{{firstPub, 1, 3}, {firstPub, 1, 3}}, first)) // a key twice
	post(signedKeyListOf(t, []sklEntry{{firstPub, 1, 16}}, first))                  // unknown flags
	post(signedKeyListOf(t, nil, first))                                            // no keys
	post(J{"Data": skl1["Data"], "Signature": "not a signature"})
	post(J{"Data": skl1["Data"], "Signature": signedKeyListOf(t, []sklEntry{{firstPub, 1, 2}}, first)["Signature"]}) // signature over other data
	data := strings.Replace(skl1["Data"].(string), `"Flags"`, `"Extra":1,"Flags"`, 1)
	post(J{"Data": data, "Signature": sklSignature(t, data, first)}) // a field the clients do not write
	// A second spelling of a field, which a case-sensitive client would read
	// instead of the one the server checks.
	otherFP := signedKeyListOf(t, []sklEntry{{otherArm, 1, 3}}, other3)["Data"].(string)
	var otherItems []J
	json.Unmarshal([]byte(otherFP), &otherItems)
	data = strings.Replace(skl1["Data"].(string), `"Flags"`, `"fingerprint":"`+otherItems[0]["Fingerprint"].(string)+`","Flags"`, 1)
	post(J{"Data": data, "Signature": sklSignature(t, data, first)})
	data = strings.Replace(skl1["Data"].(string), `"Flags":3`, `"Flags":3,"Flags":3`, 1)
	post(J{"Data": data, "Signature": sklSignature(t, data, first)})
	post(J{"Data": "{}", "Signature": sklSignature(t, "{}", first)})
	// Without the key-list context the signature is not one.
	noContext, _ := pgp3.PGP().Sign().SigningKey(first).Utf8().Detached().New()
	sig, _ := noContext.Sign([]byte(skl1["Data"].(string)), pgp3.Armor)
	post(J{"Data": skl1["Data"], "Signature": string(sig)})
	c.refused("POST", "/core/v4/keys/signedkeylists", J{"AddressID": addrID}, 422, 2000)
	c.refused("POST", "/core/v4/keys/signedkeylists", J{"AddressID": "nope", "SignedKeyList": skl1}, 422, 2501)

	// A second key: the list that comes with it must list both keys.
	second, err := crypto.GenerateKey(email, email, "x25519", 0)
	if err != nil {
		t.Fatal(err)
	}
	secondPub, _ := second.GetArmoredPublicKey()
	arm, token, tsig := tokenFor(t, userKR, second)
	newKey := func(l any) J {
		return merge(J{"AddressID": addrID, "PrivateKey": arm, "Token": token, "Signature": tsig, "Primary": 0, "SignedKeyList": l}, c.proof("correct horse"))
	}
	c.refused("POST", "/core/v4/keys/address", newKey(nil), 422, 2000)  // the address has a list now
	c.refused("POST", "/core/v4/keys/address", newKey(J{}), 422, 2000)  // an empty one is none
	c.refused("POST", "/core/v4/keys/address", newKey(skl1), 422, 2000) // the old list
	if n := len(c.ok("GET", "/core/v4/addresses/"+addrID, nil)["Address"].(J)["Keys"].([]any)); n != 1 {
		t.Fatalf("a refused list left the key in place: %d keys", n)
	}
	two := []sklEntry{{firstPub, 1, 3}, {secondPub, 0, 3}}
	skl2 := signedKeyListOf(t, two, first)
	secondID := c.ok("POST", "/core/v4/keys/address", newKey(skl2))["Key"].(J)["ID"].(string)

	// Marking the second key inactive takes it out of the list.
	keys := []J{{"AddressKeyID": firstID, "Active": 1}, {"AddressKeyID": secondID, "Active": 0}}
	c.refused("PUT", "/core/v4/keys/address/active", J{"AddressID": addrID, "Keys": keys, "SignedKeyList": skl2}, 422, 2000)
	if active, _ := addressKeyState(t, c, secondID); active != 1 {
		t.Fatal("a refused list left the key inactive")
	}
	skl3 := signedKeyListOf(t, one, first)
	c.ok("PUT", "/core/v4/keys/address/active", J{"AddressID": addrID, "Keys": keys, "SignedKeyList": skl3})

	// History: every revision after the one asked for, oldest first.
	hist := c.ok("GET", "/core/v4/keys/signedkeylists?Identifier="+email+"&AfterRevision=1", nil)["SignedKeyLists"].([]any)
	if len(hist) != 2 || hist[0].(J)["Revision"] != 2.0 || hist[1].(J)["Data"] != skl3["Data"] {
		t.Fatalf("history: %v", hist)
	}
	if all := c.ok("GET", "/core/v4/keys/signedkeylists?Identifier="+strings.ToUpper(email), nil)["SignedKeyLists"].([]any); len(all) != 3 {
		t.Fatalf("full history: %d lists", len(all))
	}
	c.refused("GET", "/core/v4/keys/signedkeylists?Identifier="+email+"&AfterRevision=x", nil, 422, 2001)
	c.refused("GET", "/core/v4/keys/signedkeylists?Identifier=nobody@example.test", nil, 422, 33102)
	if l := c.ok("GET", "/core/v4/keys/signedkeylist?Identifier="+email+"&Revision=2", nil)["SignedKeyList"].(J); l["Data"] != skl2["Data"] {
		t.Fatalf("revision 2: %v", l)
	}
	c.refused("GET", "/core/v4/keys/signedkeylist?Identifier="+email+"&Revision=9", nil, 422, 2501)
	// The same route without the core/v4 prefix, as key transparency's
	// self-audit in the web apps calls it.
	if l := c.ok("GET", "/keys/signedkeylist?Identifier="+email+"&Revision=2", nil)["SignedKeyList"].(J); l["Data"] != skl2["Data"] {
		t.Fatalf("unprefixed revision 2: %v", l)
	}
	c.refused("GET", "/keys/signedkeylist?Identifier="+email+"&Revision=9", nil, 422, 2501)
	c.refused("GET", "/core/v4/keys/signedkeylist?Identifier="+email+"&Revision=0", nil, 422, 2001)

	// Re-signing: only the latest revision, only by the primary key, over
	// the data already stored.
	resign := sklSignature(t, skl3["Data"].(string), first)
	c.refused("PUT", "/core/v4/keys/signedkeylists/signature", J{"AddressID": addrID, "Revision": 2, "Signature": resign}, 422, 2501)
	c.refused("PUT", "/core/v4/keys/signedkeylists/signature", J{"AddressID": addrID, "Revision": 3, "Signature": sklSignature(t, skl3["Data"].(string), other3)}, 422, 2000)
	c.refused("PUT", "/core/v4/keys/signedkeylists/signature", J{"AddressID": "nope", "Revision": 3, "Signature": resign}, 422, 2501)
	c.ok("PUT", "/core/v4/keys/signedkeylists/signature", J{"AddressID": addrID, "Revision": 3, "Signature": resign})
	if l := c.ok("GET", "/core/v4/addresses/"+addrID, nil)["Address"].(J)["SignedKeyList"].(J); l["Signature"] != resign || l["Revision"] != 3.0 {
		t.Fatalf("re-signed list: %v", l)
	}

	c.refused("PUT", "/core/v4/keys/signedkeylists/signature", J{"AddressID": addrID, "Revision": 3, "Signature": resign}, 422, 2000) // the same signature again

	// Reactivation and migration carry the new list too. An old list, whose
	// keys match again, is a replay.
	arm, token, tsig = tokenFor(t, userKR, second)
	c.refused("PUT", "/core/v4/keys/address/"+secondID, J{"PrivateKey": arm, "Token": token, "Signature": tsig, "SignedKeyList": skl3}, 422, 2000)
	c.refused("PUT", "/core/v4/keys/address/"+secondID, J{"PrivateKey": arm, "Token": token, "Signature": tsig, "SignedKeyList": skl2}, 422, 2000)
	if active, _ := addressKeyState(t, c, secondID); active != 0 {
		t.Fatal("a refused list left the key reactivated")
	}
	skl4 := signedKeyListOf(t, two, first)
	c.ok("PUT", "/core/v4/keys/address/"+secondID, J{"PrivateKey": arm, "Token": token, "Signature": tsig, "SignedKeyList": skl4})
	arm, token, tsig = tokenFor(t, userKR, second)
	// Replacing a token that exists needs the password (account_keys.go).
	c.ok("PUT", "/core/v4/users/unlock", c.proof("correct horse"))
	c.refused("POST", "/core/v4/keys/migrate", J{
		"AddressKeys":    []J{{"ID": secondID, "PrivateKey": arm, "Token": token, "Signature": tsig}},
		"SignedKeyLists": J{addrID: skl3},
	}, 422, 2000)
	c.ok("POST", "/core/v4/keys/migrate", J{
		"AddressKeys":    []J{{"ID": secondID, "PrivateKey": arm, "Token": token, "Signature": tsig}},
		"SignedKeyLists": J{addrID: signedKeyListOf(t, two, first)},
	})
	if l := c.ok("GET", "/core/v4/addresses/"+addrID, nil)["Address"].(J)["SignedKeyList"].(J); l["Revision"] != 5.0 {
		t.Fatalf("revision after migration: %v", l["Revision"])
	}
	// Migration changes no public key: with a list on file, none is needed.
	arm, token, tsig = tokenFor(t, userKR, second)
	c.ok("POST", "/core/v4/keys/migrate", J{"AddressKeys": []J{{"ID": secondID, "PrivateKey": arm, "Token": token, "Signature": tsig}}})

	// A new primary key signs the list it becomes primary in.
	third, err := crypto.GenerateKey(email, email, "x25519", 0)
	if err != nil {
		t.Fatal(err)
	}
	thirdPub, _ := third.GetArmoredPublicKey()
	arm, token, tsig = tokenFor(t, userKR, third)
	three := []sklEntry{{thirdPub, 1, 3}, {firstPub, 0, 3}, {secondPub, 0, 3}}
	addThird := func(l J) J {
		return merge(J{"AddressID": addrID, "PrivateKey": arm, "Token": token, "Signature": tsig, "Primary": 1, "SignedKeyList": l}, c.proof("correct horse"))
	}
	c.refused("POST", "/core/v4/keys/address", addThird(signedKeyListOf(t, three, first)), 422, 2000) // the old primary no longer is
	c.ok("POST", "/core/v4/keys/address", addThird(signedKeyListOf(t, three, v3Key(t, third))))

	// Someone else's address: their list is readable where their keys are,
	// and only they can publish one.
	if _, err := account.Create(st, account.Params{Name: "bob", Email: "bob@example.test", Password: []byte("bob password"), MaxSpace: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	bob := &client{t: t, base: c.base}
	if status, res := bob.login("bob", "bob password"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	bobAddr := bob.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"].(string)
	c.refused("POST", "/core/v4/keys/signedkeylists", J{"AddressID": bobAddr, "SignedKeyList": skl1}, 422, 2501)
	c.refused("PUT", "/core/v4/keys/signedkeylists/signature", J{"AddressID": bobAddr, "Revision": 1, "Signature": resign}, 422, 2501)
	if l := bob.ok("GET", "/core/v4/keys/signedkeylists?Identifier="+email+"&AfterRevision=0", nil)["SignedKeyLists"].([]any); len(l) != 6 {
		t.Fatalf("lists another user reads: %d", len(l))
	}
}

// addressKeyWithSKL is addressKey with the list a client sends with an
// address's first key: that key alone, signed by itself.
func addressKeyWithSKL(t *testing.T, userKR *crypto.KeyRing, addressID, email string) J {
	t.Helper()
	k, err := crypto.GenerateKey(email, email, "x25519", 0)
	if err != nil {
		t.Fatal(err)
	}
	arm, token, sig := tokenFor(t, userKR, k)
	pub, _ := k.GetArmoredPublicKey()
	return J{"AddressID": addressID, "PrivateKey": arm, "Token": token, "Signature": sig, "Primary": 1,
		"SignedKeyList": signedKeyListOf(t, []sklEntry{{pub, 1, 3}}, v3Key(t, k))}
}

// TestSignedKeyListAtSetup covers the list that comes with an account's
// first address key, at key setup.
func TestSignedKeyListAtSetup(t *testing.T) {
	c, _ := newServerCfg(t, server.Config{AllowSignup: true, Domain: "drive.test"})
	guest := c.ok("POST", "/auth/v4/sessions", nil)
	g := c.as(guest["UID"].(string), guest["AccessToken"].(string))
	g.ok("POST", "/core/v4/users", J{"Username": "dana", "Type": 1, "Auth": verifierFor(t, c, "dana password")})
	if status, res := c.login("dana", "dana password"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	addrID := c.ok("POST", "/core/v4/addresses/setup", J{"Domain": "drive.test"})["Address"].(J)["ID"].(string)
	keys, userKR := clientKeys(t, "dana password", addrID, "dana@drive.test")

	// A list that does not match the key refuses the whole setup.
	bad := addressKeyWithSKL(t, userKR, addrID, "dana@drive.test")
	good := addressKeyWithSKL(t, userKR, addrID, "dana@drive.test")
	bad["SignedKeyList"] = good["SignedKeyList"]
	keys["AddressKeys"] = []J{bad}
	c.refused("POST", "/core/v4/keys/setup", keys, 422, 2000)
	if n := len(c.ok("GET", "/core/v4/users", nil)["User"].(J)["Keys"].([]any)); n != 0 {
		t.Fatalf("a refused setup left %d user keys", n)
	}
	keys["AddressKeys"] = []J{good}
	c.ok("POST", "/core/v4/keys/setup", keys)
	l := c.ok("GET", "/core/v4/addresses/"+addrID, nil)["Address"].(J)["SignedKeyList"].(J)
	if l["Revision"] != 1.0 || l["Data"] != good["SignedKeyList"].(J)["Data"] {
		t.Fatalf("list after setup: %v", l)
	}
}
