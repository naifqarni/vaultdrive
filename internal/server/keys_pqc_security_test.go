package server_test

import (
	"encoding/base64"
	"testing"
	"time"

	"github.com/ProtonMail/gopenpgp/v2/crypto"
	pgp3 "github.com/ProtonMail/gopenpgp/v3/crypto"
	"github.com/ProtonMail/gopenpgp/v3/profile"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// aliceKeyPass is the key password of newAlice's account.
func aliceKeyPass(t *testing.T, c *client) []byte {
	t.Helper()
	salts := c.ok("GET", "/core/v4/keys/salts", nil)["KeySalts"].([]any)
	keySalt, _ := base64.StdEncoding.DecodeString(salts[0].(J)["KeySalt"].(string))
	keyPass, err := account.KeyPassphrase([]byte("correct horse"), keySalt)
	if err != nil {
		t.Fatal(err)
	}
	return keyPass
}

// reencryptedToken re-encrypts an address key's token to a user key, the way the
// upgrade's last step does: a new key packet for the same session key and a
// new signature. open is a key ring that opens the token as it is now.
func reencryptedToken(t *testing.T, c *client, open *crypto.KeyRing, to *pgp3.Key, addressKeyID string) J {
	t.Helper()
	var armored string
	for _, a := range c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any) {
		for _, k := range a.(J)["Keys"].([]any) {
			if k.(J)["ID"] == addressKeyID {
				armored = k.(J)["Token"].(string)
			}
		}
	}
	msg, err := crypto.NewPGPMessageFromArmored(armored)
	if err != nil {
		t.Fatal(err)
	}
	split, _ := msg.SplitMessage()
	sk, err := open.DecryptSessionKey(split.GetBinaryKeyPacket())
	if err != nil {
		t.Fatal(err)
	}
	plain, err := open.Decrypt(msg, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	enc, _ := pgp3.PGP().Encryption().Recipient(to).New()
	kp, err := enc.EncryptSessionKey(pgp3.NewSessionKeyFromToken(sk.Key, sk.Algo))
	if err != nil {
		t.Fatal(err)
	}
	signer, _ := pqc.Sign().SigningKey(to).Detached().New()
	sig, _ := signer.Sign(plain.GetBinary(), pgp3.Armor)
	return J{"AddressKeyID": addressKeyID, "KeyPacket": base64.StdEncoding.EncodeToString(kp), "Signature": string(sig)}
}

// TestPostQuantumWindowIsPerSession: the passwordless upgrade window belongs
// to the session that signed in and to its forks. Another session of the
// same account (a stolen one, say) gains nothing when the user signs in.
func TestPostQuantumWindowIsPerSession(t *testing.T) {
	c, st := newAlice(t)
	const email = "alice@example.test"
	keyPass := aliceKeyPass(t, c)
	c.ok("PUT", "/core/v4/settings/flags", J{"SupportPgpV6Keys": 1})
	addrID := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"].(string)

	// An older session, long past its own window.
	old := c.as(c.uid, c.tok)
	if _, err := st.DB.Exec(`UPDATE session_info SET pq_upgrade_until=0`); err != nil {
		t.Fatal(err)
	}
	// The user signs in again, elsewhere.
	if status, res := c.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	if old.uid == c.uid {
		t.Fatal("the second sign-in reused the session")
	}
	pqUser := pqKey(t, email)
	userKey := J{"Primary": 1, "PrivateKey": lockPQ(t, pqUser, keyPass)}
	old.refused("POST", "/core/v4/keys/user", userKey, 403, 9101)
	old.refused("POST", "/core/v4/keys/address", pqAddressKey(t, pqUser, addrID, email, 1), 403, 9101)

	// A fork of the new session (Drive, handed over by the Account app)
	// carries the window; a fork of the old one does not.
	fork := func(parent *client) *client {
		sel := parent.ok("POST", "/auth/v4/sessions/forks", J{"Payload": "", "ChildClientID": "web-drive", "Independent": 0})["Selector"].(string)
		pulled := parent.as("", "").ok("GET", "/auth/v4/sessions/forks/"+sel, nil)
		return parent.as(pulled["UID"].(string), pulled["AccessToken"].(string))
	}
	fork(old).refused("POST", "/core/v4/keys/user", userKey, 403, 9101)
	drive := fork(c)
	drive.ok("POST", "/core/v4/keys/user", userKey)
	old.refused("POST", "/core/v4/keys/address", pqAddressKey(t, pqUser, addrID, email, 1), 403, 9101)
	drive.ok("POST", "/core/v4/keys/address", pqAddressKey(t, pqUser, addrID, email, 1))
}

// TestPostQuantumTokenUpgradeOnce: without the password, the sign-in window
// lets an address key token be re-encrypted to the new primary user key, once.
// It does not let a session replace tokens with key packets for another key,
// or replace a token that is already encrypted to the primary user key.
func TestPostQuantumTokenUpgradeOnce(t *testing.T) {
	c, st := newAlice(t)
	const email = "alice@example.test"
	const password = "correct horse"
	keyPass := aliceKeyPass(t, c)
	userKey, err := c.unlockUserKey(password)
	if err != nil {
		t.Fatal(err)
	}
	userKR, _ := crypto.NewKeyRing(userKey)
	addr := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)
	v4KeyID := addr["Keys"].([]any)[0].(J)["ID"].(string)
	c.ok("PUT", "/core/v4/settings/flags", J{"SupportPgpV6Keys": 1})

	// Before the account has its v6 user key there is nothing to upgrade to.
	stranger := pqKey(t, email)
	c.refused("PUT", "/core/v4/keys/tokens", J{"AddressKeyTokens": []J{reencryptedToken(t, c, userKR, stranger, v4KeyID)}}, 403, 9101)

	pqUser := pqKey(t, email)
	c.ok("POST", "/core/v4/keys/user", J{"Primary": 1, "PrivateKey": lockPQ(t, pqUser, keyPass)})

	// A key packet for a key that is not the primary user key: the address
	// key would be lost to the account (or handed to whoever holds that key).
	c.refused("PUT", "/core/v4/keys/tokens", J{"AddressKeyTokens": []J{reencryptedToken(t, c, userKR, stranger, v4KeyID)}}, 403, 9101)
	// Another account's address key.
	c.refused("PUT", "/core/v4/keys/tokens", J{"AddressKeyTokens": []J{{"AddressKeyID": "nope",
		"KeyPacket": reencryptedToken(t, c, userKR, pqUser, v4KeyID)["KeyPacket"], "Signature": reencryptedToken(t, c, userKR, pqUser, v4KeyID)["Signature"]}}}, 403, 9101)

	// The upgrade's own step passes, once.
	good := reencryptedToken(t, c, userKR, pqUser, v4KeyID)
	before := addr["Keys"].([]any)[0].(J)["Token"].(string)
	// A key named twice would lose the token kept for it.
	c.refused("PUT", "/core/v4/keys/tokens", J{"AddressKeyTokens": []J{good, reencryptedToken(t, c, userKR, pqUser, v4KeyID)}}, 422, 2001)
	c.ok("PUT", "/core/v4/keys/tokens", J{"AddressKeyTokens": []J{good}})
	c.refused("PUT", "/core/v4/keys/tokens", J{"AddressKeyTokens": []J{good}}, 403, 9101)
	// The token it replaced is kept, in case the new key packet does not open.
	var kept string
	if err := st.DB.QueryRow(`SELECT token_before_upgrade FROM address_keys WHERE id=?`, v4KeyID).Scan(&kept); err != nil || kept != before {
		t.Fatalf("token before the upgrade not kept: %v", err)
	}

	// With the password it is the user's call, as before.
	c.ok("PUT", "/core/v4/users/password", c.proof(password))
	c.ok("PUT", "/core/v4/keys/tokens", J{"AddressKeyTokens": []J{good}})
}

// TestCryptoProfileEnforced: a v6 user or address key must be a key of the
// account's crypto profile, with the password too. A key of the other
// profile, or a v6 key without post-quantum algorithms, is refused.
func TestCryptoProfileEnforced(t *testing.T) {
	const email = "alice@example.test"
	const password = "correct horse"
	classicV6 := func(t *testing.T) *pgp3.Key {
		t.Helper()
		k, err := pgp3.PGPWithProfile(profile.RFC9580()).KeyGeneration().AddUserId(email, email).New().GenerateKey()
		if err != nil {
			t.Fatal(err)
		}
		if k.GetVersion() != 6 {
			t.Fatalf("generated a v%d key", k.GetVersion())
		}
		return k
	}
	for _, tc := range []struct {
		profile     string
		good, other func(*testing.T, string) *pgp3.Key
	}{
		{server.CryptoProfileStandard, pqKey, cnsaKey},
		{server.CryptoProfileCNSA, cnsaKey, pqKey},
	} {
		t.Run(tc.profile, func(t *testing.T) {
			c, st := newAliceWith(t, server.Config{CryptoProfile: tc.profile})
			keyPass := aliceKeyPass(t, c)
			addrID := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"].(string)
			c.ok("PUT", "/core/v4/settings/flags", J{"SupportPgpV6Keys": 1})
			c.ok("PUT", "/core/v4/users/password", c.proof(password))

			for name, k := range map[string]*pgp3.Key{"other profile": tc.other(t, email), "no post-quantum algorithm": classicV6(t)} {
				c.refused("POST", "/core/v4/keys/user", J{"Primary": 1, "PrivateKey": lockPQ(t, k, keyPass)}, 422, 2011)
				addrKey := pqAddressKey(t, tc.good(t, email), addrID, email, 1)
				addrKey["PrivateKey"] = lockPQ(t, k, []byte("token"))
				if status, res := c.call("POST", "/core/v4/keys/address", addrKey); status != 422 || res["Code"] != float64(2011) {
					t.Fatalf("address key, %s: %d %v", name, status, res)
				}
			}
			var n int
			if err := st.DB.QueryRow(`SELECT (SELECT COUNT(*) FROM user_keys WHERE key_version=6) + (SELECT COUNT(*) FROM address_keys WHERE key_version=6)`).Scan(&n); err != nil || n != 0 {
				t.Fatalf("v6 keys stored: %d %v", n, err)
			}

			user := tc.good(t, email)
			c.ok("POST", "/core/v4/keys/user", J{"Primary": 1, "PrivateKey": lockPQ(t, user, keyPass)})
			addrKey := pqAddressKey(t, user, addrID, email, 1)
			addrKey["PrivateKey"] = lockPQ(t, tc.good(t, email), []byte("token"))
			c.ok("POST", "/core/v4/keys/address", addrKey)
		})
	}
}

// TestUserKeyVersionFollowsKey: a password change stores every user key
// again under its ID; the server's record of each key's version stays right.
func TestUserKeyVersionFollowsKey(t *testing.T) {
	c, st := newAlice(t)
	const email = "alice@example.test"
	const password = "correct horse"
	keyPass := aliceKeyPass(t, c)
	c.ok("PUT", "/core/v4/settings/flags", J{"SupportPgpV6Keys": 1})
	pqUser := pqKey(t, email)
	c.ok("POST", "/core/v4/keys/user", J{"Primary": 1, "PrivateKey": lockPQ(t, pqUser, keyPass)})

	var keys []J
	for _, k := range c.ok("GET", "/core/v4/users", nil)["User"].(J)["Keys"].([]any) {
		keys = append(keys, J{"ID": k.(J)["ID"], "PrivateKey": k.(J)["PrivateKey"]})
	}
	salt := base64.StdEncoding.EncodeToString(make([]byte, 16))
	body := c.proof(password)
	body["KeySalt"], body["UserKeys"] = salt, keys
	c.ok("PUT", "/core/v4/keys/private", body)
	rows, err := st.DB.Query(`SELECT private_key, key_version FROM user_keys`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var arm string
		var v int
		if err := rows.Scan(&arm, &v); err != nil {
			t.Fatal(err)
		}
		if got := keyVersionOf(t, arm); got != v {
			t.Fatalf("key_version %d for a v%d key", v, got)
		}
		n++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("%d user keys", n)
	}
}

// TestDriveKeysFollowProfile: new share, folder and file keys may not be
// weaker than the caller's crypto profile. Under CNSA only CNSA keys are
// taken; under standard a v6 key must be post-quantum, and v4 keys (other
// clients) still pass.
func TestDriveKeysFollowProfile(t *testing.T) {
	const email = "alice@example.test"
	arm := func(k *pgp3.Key) string { return lockPQ(t, k, []byte("node passphrase")) }
	classic, err := pgp3.PGPWithProfile(profile.RFC9580()).KeyGeneration().AddUserId(email, email).New().GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	_, v4 := lockedKey(t, email, []byte("node passphrase"))
	std, cnsa, classicV6 := arm(pqKey(t, email)), arm(cnsaKey(t, email)), arm(classic)

	volume := func(c *client, key string) (int, J) {
		addr := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)
		return c.call("POST", "/drive/volumes", J{
			"AddressID": addr["ID"], "AddressKeyID": addr["Keys"].([]any)[0].(J)["ID"],
			"ShareKey": key, "SharePassphrase": "share-pass", "SharePassphraseSignature": "share-sig",
			"FolderName": "root-name", "FolderKey": key, "FolderPassphrase": "root-pass",
			"FolderPassphraseSignature": "root-sig", "FolderHashKey": "root-hashkey",
		})
	}
	folder := func(c *client, v, parent, name, key string) (int, J) {
		return c.call("POST", "/drive/v2/volumes/"+v+"/folders", J{
			"ParentLinkID": parent, "NodeKey": key, "NodeHashKey": "hk", "NodePassphrase": "p", "NodePassphraseSignature": "s",
			"SignatureEmail": email, "Name": "enc:" + name, "Hash": "hash:" + name,
		})
	}
	file := func(c *client, v, parent, name, key string) (int, J) {
		body := draftFileBody(parent, name, randBytes(96), "")
		body["NodeKey"] = key
		return c.call("POST", "/drive/v2/volumes/"+v+"/files", body)
	}
	share := func(c *client, v, link, key string) (int, J) {
		return c.call("POST", "/drive/volumes/"+v+"/shares", J{
			"AddressID": c.primaryAddressID(), "RootLinkID": link, "ShareKey": key, "SharePassphrase": "sp",
			"SharePassphraseSignature": "sps", "PassphraseKeyPacket": "pkp", "NameKeyPacket": "nkp",
		})
	}
	want := func(t *testing.T, what string, ok bool, status int, res J) {
		t.Helper()
		if ok && status != 200 {
			t.Fatalf("%s: refused: %d %v", what, status, res)
		}
		if !ok && (status != 422 || res["Code"] != float64(2011)) {
			t.Fatalf("%s: want 422 with code 2011, got %d %v", what, status, res)
		}
	}

	for _, tc := range []struct {
		profile string
		ok      map[string]bool
	}{
		{server.CryptoProfileCNSA, map[string]bool{"cnsa": true}},
		{server.CryptoProfileStandard, map[string]bool{"cnsa": true, "standard": true, "v4": true, "placeholder": true}},
	} {
		t.Run(tc.profile, func(t *testing.T) {
			c, _ := newAliceWith(t, server.Config{CryptoProfile: tc.profile})
			keys := map[string]string{"cnsa": cnsa, "standard": std, "v4": v4, "v6 without post-quantum": classicV6, "placeholder": "k"}
			// The volume: refused with every key the profile does not allow.
			for name, key := range keys {
				if !tc.ok[name] {
					status, res := volume(c, key)
					want(t, "volume, "+name, false, status, res)
				}
			}
			status, res := volume(c, cnsa)
			want(t, "volume", true, status, res)
			v := res["Volume"].(J)["ID"].(string)
			root := c.ok("GET", "/drive/v2/shares/my-files", nil)["Link"].(J)["Link"].(J)["LinkID"].(string)
			var sub string
			for name, key := range keys {
				status, res := folder(c, v, root, "folder "+name, key)
				want(t, "folder, "+name, tc.ok[name], status, res)
				if status == 200 {
					sub = res["Folder"].(J)["ID"].(string)
				}
				status, res = file(c, v, root, "file "+name, key)
				want(t, "file, "+name, tc.ok[name], status, res)
			}
			for name, key := range keys {
				if !tc.ok[name] {
					status, res := share(c, v, sub, key)
					want(t, "share, "+name, false, status, res)
				}
			}
			status, res = share(c, v, sub, cnsa)
			want(t, "share", true, status, res)
		})
	}
}

// TestDriveKeysFollowVolumeProfile: keys that land in a volume of an
// organization on a stronger profile than the caller's must meet that
// profile, so a member of another organization with write access cannot put
// weaker keys into a CNSA organization's volume.
func TestDriveKeysFollowVolumeProfile(t *testing.T) {
	base, st, _ := newServerWith(t, server.Config{})
	alice := newPerson(t, st, base, "alice", "alice@acme.test")
	giveOrgKey(t, alice, "password alice", "Acme")
	bob := newPerson(t, st, base, "bob", "bob@other.test")
	giveOrgKey(t, bob, "password bob", "Other")
	bob.ok("PUT", "/core/v4/crypto/profile", J{"Profile": "cnsa"})
	if p, _ := profileOf(t, alice.ok("GET", "/core/v4/crypto/profile", nil)); p != "standard" {
		t.Fatalf("alice's profile: %s", p)
	}

	v, root := alice.bootstrap()
	folder := func(name, key string) (int, J) {
		return alice.call("POST", "/drive/v2/volumes/"+v+"/folders", J{
			"ParentLinkID": root, "NodeKey": key, "NodeHashKey": "hk", "NodePassphrase": "p", "NodePassphraseSignature": "s",
			"SignatureEmail": "alice@acme.test", "Name": "enc:" + name, "Hash": "hash:" + name,
		})
	}
	if status, res := folder("before", "k"); status != 200 {
		t.Fatalf("folder in her own volume: %d %v", status, res)
	}

	// The volume now belongs to the CNSA organization.
	var bobOrg string
	if err := st.DB.QueryRow(`SELECT org_id FROM org_members WHERE user_id=(SELECT id FROM users WHERE name='bob')`).Scan(&bobOrg); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SystemQ("test").Exec(`UPDATE volumes SET org_id=? WHERE id=?`, bobOrg, v); err != nil {
		t.Fatal(err)
	}
	const email = "alice@acme.test"
	std := lockPQ(t, pqKey(t, email), []byte("node passphrase"))
	cnsa := lockPQ(t, cnsaKey(t, email), []byte("node passphrase"))
	for name, key := range map[string]string{"placeholder": "k", "standard": std} {
		if status, res := folder(name, key); status != 422 || res["Code"] != float64(2011) {
			t.Fatalf("folder with a %s key: %d %v", name, status, res)
		}
		body := draftFileBody(root, "file "+name, randBytes(96), "")
		body["NodeKey"] = key
		alice.refused("POST", "/drive/v2/volumes/"+v+"/files", body, 422, 2011)
		meta := J{"ParentLinkID": root, "Name": "enc:small " + name, "NameHash": "hash:small " + name, "NodeKey": key,
			"NodePassphrase": "p", "NodePassphraseSignature": "s", "MIMEType": "text/plain",
			"ContentKeyPacket": base64.StdEncoding.EncodeToString(randBytes(96)), "ManifestSignature": "ms"}
		if status, res := alice.small("/drive/v2/volumes/"+v+"/files/small", meta, map[string][]byte{"ContentBlock": []byte("x")}); status != 422 || res["Code"] != float64(2011) {
			t.Fatalf("small upload with a %s key: %d %v", name, status, res)
		}
	}
	if status, res := folder("cnsa", cnsa); status != 200 {
		t.Fatalf("folder with a CNSA key: %d %v", status, res)
	}
}

// A password change or reset only locks the user's keys again: another key
// under the ID of an existing one is refused, so no key gets in past the
// checks new keys go through (crypto profile, upgrade window).
func TestPasswordChangeKeepsKeys(t *testing.T) {
	c, _ := newAliceWith(t, server.Config{SessionRecoveryDelay: time.Nanosecond})
	keyID := c.userKeyID()
	k, err := c.unlockUserKey("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	arm, salt := relock(t, k, "new horse")
	other := lockPQ(t, pqKey(t, "alice@example.test"), []byte("any passphrase"))
	change := func(key string) J {
		return merge(J{"KeySalt": salt, "UserKeys": []J{{"ID": keyID, "PrivateKey": key}},
			"Auth": verifierFor(t, c, "new horse")}, c.proof("correct horse"))
	}
	c.refused("PUT", "/core/v4/keys/private", change(other), 422, 2001)
	if _, err := c.unlockUserKey("correct horse"); err != nil {
		t.Fatalf("the key changed although the request was refused: %v", err)
	}

	// The same goes for a reset through account recovery.
	c.ok("POST", "/account/v1/recovery/session", nil)
	reset := func(key string) J {
		return J{"UserKeys": []J{{"ID": keyID, "PrivateKey": key}}, "KeySalt": salt, "Auth": verifierFor(t, c, "new horse")}
	}
	c.refused("POST", "/account/v1/recovery/session/consume", reset(other), 422, 2001)
	c.ok("POST", "/account/v1/recovery/session/consume", reset(arm))
	if _, err := c.unlockUserKey("new horse"); err != nil {
		t.Fatalf("unlock after the reset: %v", err)
	}
}

// A copy keeps the keys of what is copied. Into another volume it is held to
// the profile new keys must meet there; inside one volume it is not.
func TestCopyFollowsVolumeProfile(t *testing.T) {
	base, st, _ := newServerWith(t, server.Config{})
	alice := newPerson(t, st, base, "alice", "alice@acme.test")
	giveOrgKey(t, alice, "password alice", "Acme")
	bob := newPerson(t, st, base, "bob", "bob@other.test")
	giveOrgKey(t, bob, "password bob", "Other")
	bob.ok("PUT", "/core/v4/crypto/profile", J{"Profile": "cnsa"})

	v, root := alice.bootstrap()
	pv, proot := alice.photoVolume()
	const email = "alice@acme.test"
	folder := func(parent, name, key string) string {
		return alice.ok("POST", "/drive/v2/volumes/"+v+"/folders", J{
			"ParentLinkID": parent, "NodeKey": key, "NodeHashKey": "hk", "NodePassphrase": "p", "NodePassphraseSignature": "s",
			"SignatureEmail": email, "Name": "enc:" + name, "Hash": "hash:" + name,
		})["Folder"].(J)["ID"].(string)
	}
	legacy := folder(root, "legacy", "k")
	std := folder(root, "standard", lockPQ(t, pqKey(t, email), []byte("node passphrase")))
	strong := folder(root, "cnsa", lockPQ(t, cnsaKey(t, email), []byte("node passphrase")))
	mixed := folder(root, "mixed", lockPQ(t, cnsaKey(t, email), []byte("node passphrase")))
	folder(mixed, "legacy child", "k")
	copyTo := func(id, volume, parent, name string) (int, J) {
		return alice.call("POST", "/drive/volumes/"+v+"/links/"+id+"/copy", J{"TargetVolumeID": volume, "TargetParentLinkID": parent,
			"Name": "enc:" + name, "Hash": "hash:" + name, "NodePassphrase": "p2"})
	}
	// Both volumes follow the standard profile: anything can be copied.
	if status, res := copyTo(legacy, pv, proot, "legacy 1"); status != 200 {
		t.Fatalf("copy under the standard profile: %d %v", status, res)
	}

	// The target volume now belongs to the CNSA organization.
	var bobOrg string
	if err := st.DB.QueryRow(`SELECT org_id FROM org_members WHERE user_id=(SELECT id FROM users WHERE name='bob')`).Scan(&bobOrg); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SystemQ("test").Exec(`UPDATE volumes SET org_id=? WHERE id=?`, bobOrg, pv); err != nil {
		t.Fatal(err)
	}
	for name, id := range map[string]string{"legacy": legacy, "standard": std, "mixed": mixed} {
		if status, res := copyTo(id, pv, proot, name+" 2"); status != 422 || res["Code"] != float64(2011) {
			t.Fatalf("copy of the %s folder to the CNSA volume: %d %v", name, status, res)
		}
	}
	if status, res := copyTo(strong, pv, proot, "cnsa 2"); status != 200 {
		t.Fatalf("copy of the CNSA folder: %d %v", status, res)
	}
	// Inside her own volume the keys are already there.
	if status, res := copyTo(legacy, v, root, "legacy 3"); status != 200 {
		t.Fatalf("copy inside one volume: %d %v", status, res)
	}
}
