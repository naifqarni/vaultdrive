package server_test

import (
	"testing"

	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/account"
)

func primaryKeyID(t *testing.T, c *client) string {
	t.Helper()
	for _, k := range c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["Keys"].([]any) {
		if k.(J)["Primary"].(float64) == 1 {
			return k.(J)["ID"].(string)
		}
	}
	t.Fatal("no primary key")
	return ""
}

// TestAddressKeyActions covers the key actions on Settings > Encryption and
// keys: make a key primary, mark it obsolete or compromised, and delete it.
func TestAddressKeyActions(t *testing.T) {
	c, st := newAlice(t)
	const email = "alice@example.test"
	userKey, err := c.unlockUserKey("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	userKR, _ := crypto.NewKeyRing(userKey)
	addrID := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"].(string)
	firstID := primaryKeyID(t, c)
	// The address's keys, to sign the lists each change carries: list
	// describes the keys after the change (ids, with primary and flags),
	// signed by the primary key, as the web client does.
	private := unlockedAddressKeys(t, c, userKR, addrID)
	public := map[string]string{}
	for id, k := range private {
		public[id], _ = k.GetArmoredPublicKey()
	}
	list := func(primary string, flags map[string]int, ids ...string) J {
		var entries []sklEntry
		for _, id := range ids {
			f, ok := flags[id]
			if !ok {
				f = 3
			}
			p := 0
			if id == primary {
				p = 1
			}
			entries = append(entries, sklEntry{public[id], p, f})
		}
		return signedKeyListOf(t, entries, v3Key(t, private[primary]))
	}
	newKey := func(ids ...string) string {
		k, err := crypto.GenerateKey(email, email, "x25519", 0)
		if err != nil {
			t.Fatal(err)
		}
		arm, token, sig := tokenFor(t, userKR, k)
		pub, _ := k.GetArmoredPublicKey()
		public["new"], private["new"] = pub, k
		id := c.ok("POST", "/core/v4/keys/address", merge(J{
			"AddressID": addrID, "PrivateKey": arm, "Token": token, "Signature": sig, "Primary": 0,
			"SignedKeyList": list(firstID, nil, append(ids, "new")...),
		}, c.proof("correct horse")))["Key"].(J)["ID"].(string)
		public[id], private[id] = pub, k
		delete(public, "new")
		delete(private, "new")
		return id
	}
	secondID := newKey(firstID)
	both := []string{firstID, secondID}

	// Make the new key primary, then the first one again.
	// A list that still names the old primary key is refused.
	c.refused("PUT", "/core/v4/keys/"+secondID+"/primary", J{"Primary": 1, "SignedKeyList": list(firstID, nil, both...)}, 422, 2000)
	c.ok("PUT", "/core/v4/keys/"+secondID+"/primary", J{"Primary": 1, "SignedKeyList": list(secondID, nil, both...)})
	if got := primaryKeyID(t, c); got != secondID {
		t.Fatalf("primary is %s, want %s", got, secondID)
	}
	c.ok("PUT", "/core/v4/keys/"+secondID+"/primary", J{"Primary": 1, "SignedKeyList": list(secondID, nil, both...)})
	c.ok("PUT", "/core/v4/keys/"+firstID+"/primary", J{"Primary": 1, "SignedKeyList": list(firstID, nil, both...)})
	if got := primaryKeyID(t, c); got != firstID {
		t.Fatalf("primary is %s, want %s", got, firstID)
	}
	c.refused("PUT", "/core/v4/keys/"+secondID+"/primary", J{"Primary": 0, "SignedKeyList": list(firstID, nil, both...)}, 422, 2001)
	c.refused("PUT", "/core/v4/keys/"+secondID+"/primary", J{"Primary": 1}, 422, 2000)
	c.refused("PUT", "/core/v4/keys/nope/primary", J{"Primary": 1, "SignedKeyList": list(firstID, nil, firstID)}, 422, 2501)

	// Obsolete: others stop encrypting to it; it can't become primary.
	// The list must carry the marks the key gets.
	c.refused("PUT", "/core/v4/keys/"+secondID+"/flags", J{"Flags": 1, "SignedKeyList": list(firstID, nil, both...)}, 422, 2000)
	c.refused("PUT", "/core/v4/keys/"+secondID+"/flags", J{"Flags": 3, "SignedKeyList": list(firstID, map[string]int{secondID: 0}, both...)}, 422, 2000)
	c.ok("PUT", "/core/v4/keys/"+secondID+"/flags", J{"Flags": 1, "SignedKeyList": list(firstID, map[string]int{secondID: 1}, both...)})
	if _, flags := addressKeyState(t, c, secondID); flags != 1 {
		t.Fatalf("obsolete key flags %v", flags)
	}
	var pub []float64
	for _, k := range c.ok("GET", "/core/v4/keys/all?Email="+email, nil)["Address"].(J)["Keys"].([]any) {
		pub = append(pub, k.(J)["Flags"].(float64))
	}
	if len(pub) != 2 || pub[0] != 3 || pub[1] != 1 {
		t.Fatalf("public key flags: %v", pub)
	}
	c.refused("PUT", "/core/v4/keys/"+secondID+"/primary", J{"Primary": 1, "SignedKeyList": list(secondID, map[string]int{secondID: 1}, both...)}, 422, 2000)
	// Compromised (a compromised key is obsolete too), then cleared.
	c.ok("PUT", "/core/v4/keys/"+secondID+"/flags", J{"Flags": 2, "SignedKeyList": list(firstID, map[string]int{secondID: 0}, both...)})
	if _, flags := addressKeyState(t, c, secondID); flags != 0 {
		t.Fatalf("compromised key flags %v", flags)
	}
	c.ok("PUT", "/core/v4/keys/"+secondID+"/flags", J{"Flags": 3, "SignedKeyList": list(firstID, nil, both...)})
	if _, flags := addressKeyState(t, c, secondID); flags != 3 {
		t.Fatalf("cleared key flags %v", flags)
	}
	// The primary key keeps its flags; bad values are refused.
	c.refused("PUT", "/core/v4/keys/"+firstID+"/flags", J{"Flags": 1, "SignedKeyList": list(firstID, map[string]int{firstID: 1}, both...)}, 422, 2000)
	c.ok("PUT", "/core/v4/keys/"+firstID+"/flags", J{"Flags": 3, "SignedKeyList": list(firstID, nil, both...)})
	c.refused("PUT", "/core/v4/keys/"+secondID+"/flags", J{"Flags": 16, "SignedKeyList": list(firstID, nil, both...)}, 422, 2001)
	c.refused("PUT", "/core/v4/keys/"+secondID+"/flags", J{"SignedKeyList": list(firstID, nil, both...)}, 422, 2001)
	c.refused("PUT", "/core/v4/keys/"+secondID+"/flags", J{"Flags": 3}, 422, 2000)

	// Delete: never the primary key, nor one a saved link is locked with.
	c.refused("POST", "/core/v4/keys/address/"+firstID+"/delete", J{"SignedKeyList": list(secondID, nil, secondID)}, 422, 2000)
	if _, err := st.SystemQ("test").Exec(`INSERT INTO bookmarks(user_id, share_url_id, address_id, address_key_id, created, modified)
		SELECT user_id, 'url1', id, ?, 0, 0 FROM addresses WHERE id=?`, secondID, addrID); err != nil {
		t.Fatal(err)
	}
	c.refused("POST", "/core/v4/keys/address/"+secondID+"/delete", J{"SignedKeyList": list(firstID, nil, firstID)}, 422, 2000)
	if _, err := st.SystemQ("test").Exec(`DELETE FROM bookmarks WHERE share_url_id='url1'`); err != nil {
		t.Fatal(err)
	}
	// Deleting an active key needs the list without it.
	c.refused("POST", "/core/v4/keys/address/"+secondID+"/delete", J{"SignedKeyList": nil}, 422, 2000)
	c.ok("POST", "/core/v4/keys/address/"+secondID+"/delete", J{"SignedKeyList": list(firstID, nil, firstID)})
	keys := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["Keys"].([]any)
	if len(keys) != 1 || keys[0].(J)["ID"] != firstID {
		t.Fatalf("keys after delete: %v", keys)
	}
	c.refused("POST", "/core/v4/keys/address/"+secondID+"/delete", J{"SignedKeyList": list(firstID, nil, firstID)}, 422, 2501)

	// Someone else's keys are out of reach.
	thirdID := newKey(firstID)
	if _, err := account.Create(st, account.Params{Name: "bob", Email: "bob@example.test", Password: []byte("bob password"), MaxSpace: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	bob := c.as("", "")
	if status, res := bob.login("bob", "bob password"); status != 200 {
		t.Fatalf("bob login: %d %v", status, res)
	}
	bob.refused("PUT", "/core/v4/keys/"+thirdID+"/primary", J{"Primary": 1, "SignedKeyList": list(firstID, nil, firstID, thirdID)}, 422, 2501)
	bob.refused("PUT", "/core/v4/keys/"+thirdID+"/flags", J{"Flags": 1, "SignedKeyList": list(firstID, nil, firstID)}, 422, 2501)
	bob.refused("POST", "/core/v4/keys/address/"+thirdID+"/delete", J{"SignedKeyList": list(firstID, nil, firstID)}, 422, 2501)
}
