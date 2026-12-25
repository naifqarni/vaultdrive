package server_test

import (
	"crypto/rand"
	"encoding/base64"
	"testing"

	pgp3 "github.com/ProtonMail/gopenpgp/v3/crypto"

	"github.com/naifqarni/vaultdrive/internal/account"
)

// A user key added after the recovery phrase was saved (the post-quantum
// key the web apps add after sign-in) is not in the phrase's key copies, so
// the phrase can no longer reset the account: the reset must name every
// user key. The phrase is then outdated (MnemonicStatus 2), as on Proton:
// the apps say so and offer a new phrase, forgot-password stops offering it,
// and a new phrase covering every key makes it current again.
func TestRecoveryPhraseOutdatedByNewUserKey(t *testing.T) {
	c, _ := newAlice(t)
	const email = "alice@example.test"
	phrase := setPhrase(t, c, "/core/v4/settings/mnemonic", c.proof("correct horse"))
	status := func() any { return c.ok("GET", "/core/v4/users", nil)["User"].(J)["MnemonicStatus"] }
	if s := status(); s != 3.0 {
		t.Fatalf("status after setting the phrase: %v", s)
	}

	// The post-quantum key, in the sign-in window, as pqcAutoUpgrade adds it.
	salts := c.ok("GET", "/core/v4/keys/salts", nil)["KeySalts"].([]any)
	keySalt, _ := base64.StdEncoding.DecodeString(salts[0].(J)["KeySalt"].(string))
	keyPass, err := account.KeyPassphrase([]byte("correct horse"), keySalt)
	if err != nil {
		t.Fatal(err)
	}
	c.ok("PUT", "/core/v4/settings/flags", J{"SupportPgpV6Keys": 1})
	if st, res := c.login("alice", "correct horse"); st != 200 {
		t.Fatalf("login: %v", res)
	}
	c.ok("POST", "/core/v4/keys/user", J{"Primary": 1, "PrivateKey": lockPQ(t, pqKey(t, email), keyPass)})

	if s := status(); s != 2.0 {
		t.Fatalf("status after a new user key: %v, want 2 (outdated)", s)
	}
	// The old key copies stay: an outdated phrase still reactivates old keys.
	if k := c.ok("GET", "/core/v4/settings/mnemonic", nil)["MnemonicUserKeys"].([]any); len(k) != 1 {
		t.Fatalf("phrase key copies: %v", k)
	}
	// Forgot password no longer offers a phrase that cannot reset, and the
	// phrase does not sign in.
	anon := c.as("", "")
	anon.refused("GET", "/core/v4/users/reset?Username=alice", nil, 422, 2029)
	info := anon.ok("POST", "/auth/v4/mnemonic/info", J{"Username": "alice"})
	anon.refused("POST", "/auth/v4/mnemonic", merge(srpAnswer(t, info, "alice", phrase), J{"Username": "alice", "PersistentCookies": 0}), 422, 8002)

	// A new phrase over every user key (the apps' "Generate new phrase",
	// which calls reactivate for an outdated phrase) makes it current.
	c.ok("PUT", "/core/v4/users/unlock", c.proofWith("correct horse"))
	newPhrase := setPhraseAllKeys(t, c, "correct horse")
	if s := status(); s != 3.0 {
		t.Fatalf("status after a new phrase: %v", s)
	}
	// And it resets the account with every key.
	info = anon.ok("POST", "/auth/v4/mnemonic/info", J{"Username": "alice"})
	res := anon.ok("POST", "/auth/v4/mnemonic", merge(srpAnswer(t, info, "alice", newPhrase), J{"Username": "alice", "PersistentCookies": 0}))
	m := c.as(res["UID"].(string), res["AccessToken"].(string))
	reset := m.ok("GET", "/core/v4/settings/mnemonic/reset", nil)
	var keys []J
	var unlockedKeys []*pgp3.Key
	for _, x := range reset["MnemonicUserKeys"].([]any) {
		mk := x.(J)
		raw, _ := base64.StdEncoding.DecodeString(mk["Salt"].(string))
		pass, _ := account.KeyPassphrase([]byte(newPhrase), raw)
		unlockedKeys = append(unlockedKeys, unlockAny(t, mk["PrivateKey"].(string), pass))
		keys = append(keys, J{"ID": mk["ID"]})
	}
	if len(keys) != 2 {
		t.Fatalf("phrase key copies after the new phrase: %d", len(keys))
	}
	newSalt := make([]byte, 16)
	salt := base64.StdEncoding.EncodeToString(newSalt)
	pass, _ := account.KeyPassphrase([]byte("new horse"), newSalt)
	for i, k := range keys {
		k["PrivateKey"] = relockArmored(t, unlockedKeys[i], pass)
	}
	m.ok("POST", "/core/v4/settings/mnemonic/reset", J{"UserKeys": keys, "KeysSalt": salt, "Auth": verifierFor(t, c, "new horse")})
}

// setPhraseAllKeys saves a new recovery phrase over every user key.
func setPhraseAllKeys(t *testing.T, c *client, password string) string {
	t.Helper()
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	phrase := base64.StdEncoding.EncodeToString(b)
	raw := make([]byte, 16)
	rand.Read(raw)
	phrasePass, _ := account.KeyPassphrase([]byte(phrase), raw)
	salts := c.ok("GET", "/core/v4/keys/salts", nil)["KeySalts"].([]any)
	keySalt, _ := base64.StdEncoding.DecodeString(salts[0].(J)["KeySalt"].(string))
	keyPass, _ := account.KeyPassphrase([]byte(password), keySalt)
	var mk []J
	for _, x := range c.ok("GET", "/core/v4/users", nil)["User"].(J)["Keys"].([]any) {
		k := x.(J)
		unlocked := unlockAny(t, k["PrivateKey"].(string), keyPass)
		mk = append(mk, J{"ID": k["ID"], "PrivateKey": relockArmored(t, unlocked, phrasePass)})
	}
	c.ok("PUT", "/core/v4/settings/mnemonic/reactivate", J{
		"MnemonicUserKeys": mk,
		"MnemonicSalt":     base64.StdEncoding.EncodeToString(raw),
		"MnemonicAuth":     verifierFor(t, c, phrase),
	})
	return phrase
}

// unlockAny unlocks a v4 or v6 armored key.
func unlockAny(t *testing.T, armored string, pass []byte) *pgp3.Key {
	t.Helper()
	k, err := pgp3.NewKeyFromArmored(armored)
	if err != nil {
		t.Fatal(err)
	}
	u, err := k.Unlock(pass)
	if err != nil {
		t.Fatal("key does not unlock:", err)
	}
	return u
}

// relockArmored locks a key with a passphrase, as a client does.
func relockArmored(t *testing.T, k *pgp3.Key, pass []byte) string {
	t.Helper()
	if k.GetVersion() == 6 {
		return lockPQ(t, k, pass)
	}
	locked, err := pgp3.PGP().LockKey(k, pass)
	if err != nil {
		t.Fatal(err)
	}
	arm, err := locked.Armor()
	if err != nil {
		t.Fatal(err)
	}
	return arm
}

// With a second factor, the locked scope plus the factor given at sign-in
// (what reactivate accepts) sets a phrase only while none is set or it is
// outdated: a working or switched-off phrase is replaced only with the
// password and a fresh second factor, so a session taken over right after
// sign-in cannot swap in its own phrase and reset the password with it.
func TestRecoveryPhraseReactivateNeedsUnsetOrOutdated(t *testing.T) {
	c, st := newAlice(t)
	step := totpStep()
	secret := c.ok("GET", "/core/v4/settings/2fa/totp/secret", nil)["Secret"].(string)
	c.ok("POST", "/core/v4/settings/2fa/totp", merge(c.proof("correct horse"), J{"TOTPConfirmation": totpAt(t, secret, step)}))
	signIn := func(code int64) *client {
		l := c.as("", "")
		if st, res := l.login("alice", "correct horse"); st != 200 {
			t.Fatalf("login: %v", res)
		}
		l.ok("POST", "/auth/v4/2fa", J{"TwoFactorCode": totpAt(t, secret, code)})
		// The locked scope: the password, no second factor.
		l.ok("PUT", "/core/v4/users/unlock", l.proofWith("correct horse"))
		return l
	}

	// Not set yet: the locked scope and the sign-in factor are enough.
	l := signIn(step + 1)
	setPhrase2(t, l, "correct horse")
	status := func() any { return l.ok("GET", "/core/v4/users", nil)["User"].(J)["MnemonicStatus"] }
	if s := status(); s != 3.0 {
		t.Fatalf("status: %v", s)
	}
	// Set: refused without the password.
	l.refused("PUT", "/core/v4/settings/mnemonic/reactivate", phraseBody(t, l, "correct horse"), 403, 9101)

	// Switched off (straight in the database: the disable route wants a
	// fresh code, and the window has none left): refused too.
	if _, err := st.DB.Exec(`UPDATE mnemonics SET status=0`); err != nil {
		t.Fatal(err)
	}
	l.refused("PUT", "/core/v4/settings/mnemonic/reactivate", phraseBody(t, l, "correct horse"), 403, 9101)

	// Outdated (a key added since): the locked scope is enough again.
	if _, err := st.DB.Exec(`UPDATE mnemonics SET status=2`); err != nil {
		t.Fatal(err)
	}
	setPhrase2(t, l, "correct horse")
	if s := status(); s != 3.0 {
		t.Fatalf("status after replacing an outdated phrase: %v", s)
	}
}
