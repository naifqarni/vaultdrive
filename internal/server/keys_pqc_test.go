package server_test

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"testing"

	"github.com/ProtonMail/gopenpgp/v2/crypto"
	pgp3 "github.com/ProtonMail/gopenpgp/v3/crypto"
	"github.com/ProtonMail/gopenpgp/v3/profile"

	"github.com/naifqarni/vaultdrive/internal/account"
)

var pqc = pgp3.PGPWithProfile(profile.PQC())

// pqKey generates a post-quantum key the way the web client's PQC profile
// does: v6, ML-DSA-65 + Ed25519 primary key, ML-KEM-768 + X25519 subkey.
func pqKey(t *testing.T, email string) *pgp3.Key {
	t.Helper()
	k, err := pqc.KeyGeneration().AddUserId(email, email).New().GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	if k.GetVersion() != 6 {
		t.Fatalf("generated a v%d key", k.GetVersion())
	}
	return k
}

func lockPQ(t *testing.T, k *pgp3.Key, pass []byte) string {
	t.Helper()
	locked, err := pqc.LockKey(k, pass)
	if err != nil {
		t.Fatal(err)
	}
	arm, err := locked.Armor()
	if err != nil {
		t.Fatal(err)
	}
	return arm
}

// pqAddressKey is a v6 address key as the client uploads it: locked with a
// random token that is encrypted to, and signed by, the (v6) user key.
func pqAddressKey(t *testing.T, userKey *pgp3.Key, addressID, email string, primary int) J {
	t.Helper()
	body, _ := pqAddressKeyWith(t, userKey, addressID, email, primary)
	return body
}

// pqAddressKeyWith is pqAddressKey that also returns the unlocked key.
func pqAddressKeyWith(t *testing.T, userKey *pgp3.Key, addressID, email string, primary int) (J, *pgp3.Key) {
	t.Helper()
	raw := make([]byte, 32)
	rand.Read(raw)
	token := []byte(hex.EncodeToString(raw))
	enc, err := pqc.Encryption().Recipient(userKey).New()
	if err != nil {
		t.Fatal(err)
	}
	msg, err := enc.Encrypt(token)
	if err != nil {
		t.Fatal(err)
	}
	encArm, _ := msg.Armor()
	signer, err := pqc.Sign().SigningKey(userKey).Detached().New()
	if err != nil {
		t.Fatal(err)
	}
	sig, err := signer.Sign(token, pgp3.Armor)
	if err != nil {
		t.Fatal(err)
	}
	key := pqKey(t, email)
	return J{"AddressID": addressID, "PrivateKey": lockPQ(t, key, token), "Token": encArm,
		"Signature": string(sig), "Primary": primary, "SignedKeyList": J{}}, key
}

func keyVersionOf(t *testing.T, armored string) int {
	t.Helper()
	k, err := pgp3.NewKeyFromArmored(armored)
	if err != nil {
		t.Fatal(err)
	}
	return k.GetVersion()
}

// TestPostQuantumDefaultUpgrade is the web apps' background upgrade
// (web/pqc/pqcAutoUpgrade.ts): right after a sign-in the account's first v6
// keys are taken without the password, and nothing more is.
func TestPostQuantumDefaultUpgrade(t *testing.T) {
	c, st := newAlice(t)
	const email = "alice@example.test"
	const password = "correct horse"
	salts := c.ok("GET", "/core/v4/keys/salts", nil)["KeySalts"].([]any)
	keySalt, _ := base64.StdEncoding.DecodeString(salts[0].(J)["KeySalt"].(string))
	keyPass, err := account.KeyPassphrase([]byte(password), keySalt)
	if err != nil {
		t.Fatal(err)
	}
	addrID := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"].(string)
	userKey, err := c.unlockUserKey(password)
	if err != nil {
		t.Fatal(err)
	}
	userKR, _ := crypto.NewKeyRing(userKey)
	pqUser := pqKey(t, email)

	// Outside the window (signed in long ago) the password is needed.
	if _, err := st.DB.Exec(`UPDATE session_info SET pq_upgrade_until=0`); err != nil {
		t.Fatal(err)
	}
	c.ok("PUT", "/core/v4/settings/flags", J{"SupportPgpV6Keys": 1})
	c.refused("POST", "/core/v4/keys/user", J{"Primary": 1, "PrivateKey": lockPQ(t, pqUser, keyPass)}, 403, 9101)

	// A sign-in opens it.
	if status, res := c.login("alice", password); status != 200 {
		t.Fatalf("login: %v", res)
	}
	c.ok("POST", "/core/v4/keys/user", J{"Primary": 1, "PrivateKey": lockPQ(t, pqUser, keyPass)})
	c.refused("POST", "/core/v4/keys/user", J{"Primary": 1, "PrivateKey": lockPQ(t, pqKey(t, email), keyPass)}, 403, 9101)
	c.refused("POST", "/core/v4/keys/user", J{"Primary": 1, "PrivateKey": lockedKeyArm(t, email, keyPass)}, 403, 9101)
	c.ok("PUT", "/core/v4/keys/tokens", J{"AddressKeyTokens": []J{}})
	c.ok("POST", "/core/v4/keys/address", pqAddressKey(t, pqUser, addrID, email, 1))
	c.refused("POST", "/core/v4/keys/address", pqAddressKey(t, pqUser, addrID, email, 1), 403, 9101)
	c.refused("POST", "/core/v4/keys/address", addressKey(t, userKR, addrID, email, 1), 403, 9101)
	keys := c.ok("GET", "/core/v4/addresses/"+addrID, nil)["Address"].(J)["Keys"].([]any)
	if len(keys) != 2 || keyVersionOf(t, keys[0].(J)["PublicKey"].(string)) != 6 {
		t.Fatalf("address keys after the upgrade: %v", keys)
	}
}

func lockedKeyArm(t *testing.T, email string, pass []byte) string {
	t.Helper()
	_, arm := lockedKey(t, email, pass)
	return arm
}

// TestPostQuantumOptIn runs the Account app's post-quantum opt-in
// (@proton/account/addressKeys/pqcActions.ts) against the server: the toggle
// and session checks that show it, the flag, a v6 user key, the address key
// tokens re-encrypted to it, and a v6 address key next to the v4 one. The
// account's v4 keys keep working throughout.
func TestPostQuantumOptIn(t *testing.T) {
	c, st := newAlice(t)
	const email = "alice@example.test"
	const password = "correct horse"

	// The opt-in is shown: the toggle is on...
	on := false
	for _, tg := range c.ok("GET", "/feature/v2/frontend", nil)["toggles"].([]any) {
		if tg.(J)["name"] == "CryptoPostQuantumOptIn" && tg.(J)["enabled"] == true {
			on = true
		}
	}
	if !on {
		t.Fatal("CryptoPostQuantumOptIn is not on")
	}
	// ...and sessions say whether their app reads v6 keys.
	session := func() J { return c.ok("GET", "/auth/v4/sessions", nil)["Sessions"].([]any)[0].(J) }
	if v, ok := session()["PgpV6Capable"]; !ok || v != nil {
		t.Fatalf("session without an app version: PgpV6Capable %v (present %v), want null", v, ok)
	}
	setApp := func(v string) {
		if _, err := st.DB.Exec(`UPDATE session_info SET app_version=? WHERE uid=?`, v, c.uid); err != nil {
			t.Fatal(err)
		}
	}
	setApp("ios-drive@1.30.0")
	if v := session()["PgpV6Capable"]; v != false {
		t.Fatalf("iOS session: PgpV6Capable %v, want false", v)
	}

	// The settings page lists e2ee mail forwardings, which pause the keys.
	if f := c.ok("GET", "/mail/v4/forwardings/outgoing?Page=0&PageSize=50", nil); len(f["OutgoingAddressForwardings"].([]any)) != 0 {
		t.Fatalf("outgoing forwardings: %v", f)
	}
	if f := c.ok("GET", "/mail/v4/forwardings/incoming", nil); len(f["IncomingAddressForwardings"].([]any)) != 0 {
		t.Fatalf("incoming forwardings: %v", f)
	}

	userKey, err := c.unlockUserKey(password)
	if err != nil {
		t.Fatal(err)
	}
	userKR, _ := crypto.NewKeyRing(userKey)
	addr := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)
	addrID := addr["ID"].(string)
	v4Key := addr["Keys"].([]any)[0].(J)
	v4KeyID := v4Key["ID"].(string)

	// Before the opt-in no v6 key is taken, so that no app that cannot read
	// one finds one on its account.
	salts := c.ok("GET", "/core/v4/keys/salts", nil)["KeySalts"].([]any)
	keySalt, _ := base64.StdEncoding.DecodeString(salts[0].(J)["KeySalt"].(string))
	keyPass, err := account.KeyPassphrase([]byte(password), keySalt)
	if err != nil {
		t.Fatal(err)
	}
	pqUser := pqKey(t, email)
	pqUserArm := lockPQ(t, pqUser, keyPass)
	c.ok("PUT", "/core/v4/users/password", c.proof(password)) // the client's password prompt
	c.refused("POST", "/core/v4/keys/user", J{"Primary": 1, "PrivateKey": pqUserArm}, 422, 2011)
	c.refused("POST", "/core/v4/keys/address", pqAddressKey(t, pqUser, addrID, email, 1), 422, 2011)

	// Post-quantum keys are the default: an app that cannot read v6 keys
	// is reported, and does not hold the flag back.
	c.refused("PUT", "/core/v4/settings/flags", J{"SupportPgpV6Keys": 2}, 422, 2001)
	setApp("web-account@5.0.999.0")
	if v := session()["PgpV6Capable"]; v != true {
		t.Fatalf("web session: PgpV6Capable %v, want true", v)
	}
	setApp("ios-drive@1.30.0")
	flags := c.ok("PUT", "/core/v4/settings/flags", J{"SupportPgpV6Keys": 1})["UserSettings"].(J)["Flags"].(J)
	if flags["SupportPgpV6Keys"] != float64(1) {
		t.Fatalf("flags: %v", flags)
	}

	// A v6 user key becomes the primary user key; the v4 one stays.
	pqUserID := c.ok("POST", "/core/v4/keys/user", J{"Primary": 1, "PrivateKey": pqUserArm, "PersistPasswordScope": true})["Key"].(J)["ID"].(string)
	userKeys := c.ok("GET", "/core/v4/users", nil)["User"].(J)["Keys"].([]any)
	if len(userKeys) != 2 || userKeys[0].(J)["ID"] != pqUserID || userKeys[0].(J)["Primary"] != float64(1) ||
		userKeys[1].(J)["Primary"] != float64(0) {
		t.Fatalf("user keys after the opt-in: %v", userKeys)
	}
	if v := keyVersionOf(t, userKeys[0].(J)["PrivateKey"].(string)); v != 6 {
		t.Fatalf("primary user key is v%d", v)
	}
	// The key salt list follows; the same key password opens the new key.
	if salts := c.ok("GET", "/core/v4/keys/salts", nil)["KeySalts"].([]any); salts[0].(J)["ID"] != pqUserID {
		t.Fatalf("salts: %v", salts)
	}
	if _, err := pgp3.NewPrivateKeyFromArmored(userKeys[0].(J)["PrivateKey"].(string), keyPass); err != nil {
		t.Fatalf("v6 user key does not open with the key password: %v", err)
	}

	// The address key token is re-encrypted to the v6 user key.
	tokenMsg, _ := crypto.NewPGPMessageFromArmored(v4Key["Token"].(string))
	split, _ := tokenMsg.SplitMessage()
	sk, err := userKR.DecryptSessionKey(split.GetBinaryKeyPacket())
	if err != nil {
		t.Fatal(err)
	}
	oldToken, err := userKR.Decrypt(tokenMsg, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	// The token stays SEIPDv1, so its new key packet is a v3 PKESK, as
	// OpenPGP.js makes for a v1 session key even to a v6 key.
	enc, _ := pgp3.PGP().Encryption().Recipient(pqUser).New()
	kp, err := enc.EncryptSessionKey(pgp3.NewSessionKeyFromToken(sk.Key, sk.Algo))
	if err != nil {
		t.Fatal(err)
	}
	signer, _ := pqc.Sign().SigningKey(pqUser).Detached().New()
	tokSig, _ := signer.Sign(oldToken.GetBinary(), pgp3.Armor)
	tokens := J{"AddressKeyTokens": []J{{"AddressKeyID": v4KeyID, "KeyPacket": base64.StdEncoding.EncodeToString(kp), "Signature": string(tokSig)}}}
	c.refused("PUT", "/core/v4/keys/tokens", J{"AddressKeyTokens": []J{{"AddressKeyID": v4KeyID, "KeyPacket": "AAAA", "Signature": string(tokSig)}}}, 422, 2001)
	c.ok("PUT", "/core/v4/keys/tokens", tokens)
	var newToken string
	for _, k := range c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["Keys"].([]any) {
		if k.(J)["ID"] == v4KeyID {
			newToken = k.(J)["Token"].(string)
			if k.(J)["Signature"] != string(tokSig) {
				t.Fatal("token signature not replaced")
			}
		}
	}
	dec, _ := pqc.Decryption().DecryptionKey(pqUser).New()
	got, err := dec.Decrypt([]byte(newToken), pgp3.Armor)
	if err != nil {
		t.Fatalf("new token does not open with the v6 user key: %v", err)
	}
	if got.String() != oldToken.GetString() {
		t.Fatal("re-encrypted token changed")
	}

	// A v6 address key: each version keeps its own primary key, and the v6
	// one comes first, for the clients and for others looking up the keys.
	pqBody, pqAddrKey := pqAddressKeyWith(t, pqUser, addrID, email, 1)
	pqAddrID := c.ok("POST", "/core/v4/keys/address", pqBody)["Key"].(J)["ID"].(string)
	keys := c.ok("GET", "/core/v4/addresses/"+addrID, nil)["Address"].(J)["Keys"].([]any)

	// Its signed key list lists both primary keys, v4 first, and is signed
	// by both: a v4 and a post-quantum signature in one.
	v4Locked, _ := crypto.NewKeyFromArmored(v4Key["PrivateKey"].(string))
	v4Unlocked, err := v4Locked.Unlock(oldToken.GetBinary())
	if err != nil {
		t.Fatal(err)
	}
	pqPub, _ := pqAddrKey.GetArmoredPublicKey()
	bothKeys := []sklEntry{{v4Key["PublicKey"].(string), 1, 3}, {pqPub, 1, 3}}
	c.ok("POST", "/core/v4/keys/signedkeylists", J{"AddressID": addrID, "SignedKeyList": signedKeyListOf(t, bothKeys, v3Key(t, v4Unlocked), pqAddrKey)})
	// Signed by the post-quantum key alone, the list is not the owner's: a
	// fresh session adds that key without the password.
	c.refused("POST", "/core/v4/keys/signedkeylists", J{"AddressID": addrID, "SignedKeyList": signedKeyListOf(t, []sklEntry{{v4Key["PublicKey"].(string), 1, 7}, {pqPub, 1, 3}}, pqAddrKey)}, 422, 2000)
	c.ok("POST", "/core/v4/keys/signedkeylists", J{"AddressID": addrID, "SignedKeyList": signedKeyListOf(t, []sklEntry{{v4Key["PublicKey"].(string), 1, 7}, {pqPub, 1, 3}}, v3Key(t, v4Unlocked))})
	c.refused("POST", "/core/v4/keys/signedkeylists", J{"AddressID": addrID, "SignedKeyList": signedKeyListOf(t, bothKeys, pqKey(t, email))}, 422, 2000)
	if l := c.ok("GET", "/core/v4/keys/signedkeylists?Identifier="+email, nil)["SignedKeyLists"].([]any); len(l) != 2 {
		t.Fatalf("post-quantum lists: %d", len(l))
	}
	if len(keys) != 2 || keys[0].(J)["ID"] != pqAddrID || keys[1].(J)["ID"] != v4KeyID ||
		keys[0].(J)["Primary"] != float64(1) || keys[1].(J)["Primary"] != float64(1) {
		t.Fatalf("address keys: %v", keys)
	}
	if v := keyVersionOf(t, keys[0].(J)["PublicKey"].(string)); v != 6 {
		t.Fatalf("first address key is v%d", v)
	}
	pub := c.ok("GET", "/core/v4/keys/all?Email="+email, nil)["Address"].(J)["Keys"].([]any)
	if len(pub) != 2 || keyVersionOf(t, pub[0].(J)["PublicKey"].(string)) != 6 || keyVersionOf(t, pub[1].(J)["PublicKey"].(string)) != 4 {
		t.Fatalf("public keys: %v", pub)
	}
	// A further v4 key replaces the v4 primary only.
	v4SecondKey, err := crypto.GenerateKey(email, email, "x25519", 0)
	if err != nil {
		t.Fatal(err)
	}
	v4SecondArm, v4SecondTok, v4SecondSig := tokenFor(t, userKR, v4SecondKey)
	v4SecondPub, _ := v4SecondKey.GetArmoredPublicKey()
	v4Second := J{"AddressID": addrID, "PrivateKey": v4SecondArm, "Token": v4SecondTok, "Signature": v4SecondSig, "Primary": 1,
		"SignedKeyList": signedKeyListOf(t, []sklEntry{{v4Key["PublicKey"].(string), 0, 3}, {v4SecondPub, 1, 3}, {pqPub, 1, 3}}, v3Key(t, v4SecondKey), pqAddrKey)}
	v4SecondID := c.ok("POST", "/core/v4/keys/address", v4Second)["Key"].(J)["ID"].(string)
	primaries := map[string]bool{}
	for _, k := range c.ok("GET", "/core/v4/addresses/"+addrID, nil)["Address"].(J)["Keys"].([]any) {
		if k.(J)["Primary"] == float64(1) {
			primaries[k.(J)["ID"].(string)] = true
		}
	}
	if len(primaries) != 2 || !primaries[pqAddrID] || !primaries[v4SecondID] {
		t.Fatalf("primary keys: %v", primaries)
	}

	// The account cannot opt out while it holds v6 keys.
	c.refused("PUT", "/core/v4/settings/flags", J{"SupportPgpV6Keys": 0}, 422, 2011)
}
