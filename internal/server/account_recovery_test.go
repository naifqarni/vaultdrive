package server_test

import (
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"net/http/cookiejar"
	"testing"
	"time"

	"github.com/ProtonMail/go-srp"
	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// relock locks an unlocked user key with a password and a fresh key salt,
// the way a client does for a new password or a recovery phrase.
func relock(t *testing.T, k *crypto.Key, password string) (armored, salt string) {
	t.Helper()
	raw := make([]byte, 16)
	rand.Read(raw)
	pass, err := account.KeyPassphrase([]byte(password), raw)
	if err != nil {
		t.Fatal(err)
	}
	locked, err := k.Lock(pass)
	if err != nil {
		t.Fatal(err)
	}
	arm, err := locked.Armor()
	if err != nil {
		t.Fatal(err)
	}
	return arm, base64.StdEncoding.EncodeToString(raw)
}

func (c *client) userKeyID() string {
	c.t.Helper()
	return c.ok("GET", "/core/v4/users", nil)["User"].(J)["Keys"].([]any)[0].(J)["ID"].(string)
}

// srpAnswer answers an SRP challenge for a user and password.
func srpAnswer(t *testing.T, info J, user, password string) J {
	t.Helper()
	auth, err := srp.NewAuth(4, user, []byte(password), info["Salt"].(string), info["Modulus"].(string), info["ServerEphemeral"].(string))
	if err != nil {
		t.Fatal(err)
	}
	p, err := auth.GenerateProofs(2048)
	if err != nil {
		t.Fatal(err)
	}
	return J{
		"SRPSession":      info["SRPSession"],
		"ClientEphemeral": base64.StdEncoding.EncodeToString(p.ClientEphemeral),
		"ClientProof":     base64.StdEncoding.EncodeToString(p.ClientProof),
	}
}

// setPhrase gives alice a recovery phrase and returns the secret a client
// derives from it.
func setPhrase(t *testing.T, c *client, path string, body J) string {
	t.Helper()
	b := make([]byte, 32)
	rand.Read(b)
	phrase := base64.StdEncoding.EncodeToString(b)
	k, err := c.unlockUserKey("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	arm, salt := relock(t, k, phrase)
	c.ok("PUT", path, merge(body, J{
		"MnemonicUserKeys": []J{{"ID": c.userKeyID(), "PrivateKey": arm}},
		"MnemonicSalt":     salt,
		"MnemonicAuth":     verifierFor(t, c, phrase),
	}))
	return phrase
}

func TestRecoveryPhrase(t *testing.T) {
	c, _ := newAlice(t)
	if s := c.ok("GET", "/core/v4/users", nil)["User"].(J)["MnemonicStatus"]; s != 1.0 {
		t.Fatalf("status before: %v", s)
	}
	anon := c.as("", "")
	anon.refused("GET", "/core/v4/users/reset?Username=alice", nil, 422, 2029)

	c.refused("PUT", "/core/v4/settings/mnemonic", J{"MnemonicUserKeys": []J{}, "MnemonicSalt": base64.StdEncoding.EncodeToString(make([]byte, 16)), "MnemonicAuth": verifierFor(t, c, "x")}, 403, 9101)
	phrase := setPhrase(t, c, "/core/v4/settings/mnemonic", c.proof("correct horse"))
	if s := c.ok("GET", "/core/v4/users", nil)["User"].(J)["MnemonicStatus"]; s != 3.0 {
		t.Fatalf("status after: %v", s)
	}
	if k := c.ok("GET", "/core/v4/settings/mnemonic", nil)["MnemonicUserKeys"].([]any); len(k) != 1 || k[0].(J)["Salt"] == "" {
		t.Fatalf("mnemonic keys: %v", k)
	}
	if m := anon.ok("GET", "/core/v4/users/reset?Username=alice", nil)["Methods"].([]any); len(m) != 1 || m[0] != "mnemonic" {
		t.Fatalf("methods: %v", m)
	}

	// The phrase challenge cannot be used for a password sign-in.
	info := anon.ok("POST", "/auth/v4/mnemonic/info", J{"Username": "alice"})
	anon.refused("POST", "/core/v4/auth", merge(srpAnswer(t, info, "alice", phrase), J{"Username": "alice"}), 422, 8002)
	info = anon.ok("POST", "/auth/v4/mnemonic/info", J{"Username": "alice"})
	anon.refused("POST", "/auth/v4/mnemonic", merge(srpAnswer(t, info, "alice", "wrong phrase"), J{"Username": "alice"}), 422, 8002)
	// Unknown users get a challenge too.
	anon.ok("POST", "/auth/v4/mnemonic/info", J{"Username": "nobody"})

	// Forgot password: sign in with the phrase, take the key copies, set a
	// new password.
	info = anon.ok("POST", "/auth/v4/mnemonic/info", J{"Username": "alice"})
	res := anon.ok("POST", "/auth/v4/mnemonic", merge(srpAnswer(t, info, "alice", phrase), J{"Username": "alice", "PersistentCookies": 0}))
	if !hasScope(res, "mnemonic") || hasScope(res, "drive") {
		t.Fatalf("phrase sign-in: %v", res)
	}
	m := c.as(res["UID"].(string), res["AccessToken"].(string))
	m.refused("GET", "/core/v4/addresses", nil, 403, 9101)
	reset := m.ok("GET", "/core/v4/settings/mnemonic/reset", nil)
	mk := reset["MnemonicUserKeys"].([]any)[0].(J)
	if reset["MnemonicStatus"] != 3.0 {
		t.Fatalf("reset info: %v", reset)
	}
	saltRaw, _ := base64.StdEncoding.DecodeString(mk["Salt"].(string))
	pass, _ := account.KeyPassphrase([]byte(phrase), saltRaw)
	locked, _ := crypto.NewKeyFromArmored(mk["PrivateKey"].(string))
	unlocked, err := locked.Unlock(pass)
	if err != nil {
		t.Fatal("phrase key copy does not unlock:", err)
	}
	arm, salt := relock(t, unlocked, "new horse")
	c.refused("POST", "/core/v4/settings/mnemonic/reset", J{"UserKeys": []J{{"ID": mk["ID"], "PrivateKey": arm}}, "KeysSalt": salt, "Auth": verifierFor(t, c, "new horse")}, 403, 9101)
	m.ok("POST", "/core/v4/settings/mnemonic/reset", J{"UserKeys": []J{{"ID": mk["ID"], "PrivateKey": arm}}, "KeysSalt": salt, "Auth": verifierFor(t, c, "new horse")})
	m.ok("GET", "/core/v4/addresses", nil)
	c.refused("GET", "/core/v4/users", nil, 401, 401) // other sessions are signed out
	if status, _ := c.as("", "").login("alice", "correct horse"); status == 200 {
		t.Fatal("old password still works")
	}
	n := c.as("", "")
	if status, res := n.login("alice", "new horse"); status != 200 {
		t.Fatal(res)
	}
	if _, err := n.unlockUserKey("new horse"); err != nil {
		t.Fatal("key does not unlock with the new password:", err)
	}

	// Lost second factor: re-authenticate with the phrase and switch it off.
	step := totpStep()
	enableTOTPWith(t, n, "new horse", step)
	l := c.as("", "")
	l.login("alice", "new horse")
	l.refused("PUT", "/core/v4/settings/2fa", nil, 403, 9101)
	info = l.ok("POST", "/auth/v4/mnemonic/info", nil)
	l.ok("POST", "/auth/v4/mnemonic/reauth", merge(srpAnswer(t, info, "alice", phrase), J{"Username": "alice", "PersistentCookies": false}))
	if e := l.ok("PUT", "/core/v4/settings/2fa", nil)["UserSettings"].(J)["2FA"].(J)["Enabled"]; e != 0.0 {
		t.Fatalf("2FA after phrase re-auth: %v", e)
	}
	// Switching the factors off signed the other sessions out.
	n.refused("GET", "/core/v4/users", nil, 401, 401)
	n = c.as("", "")
	if status, res := n.login("alice", "new horse"); status != 200 {
		t.Fatal(res)
	}

	n.ok("POST", "/core/v4/settings/mnemonic/disable", n.proofWith("new horse"))
	if s := n.ok("GET", "/core/v4/users", nil)["User"].(J)["MnemonicStatus"]; s != 0.0 {
		t.Fatalf("status after disable: %v", s)
	}

	anon.refused("GET", "/core/v4/users/reset?Username=alice", nil, 422, 2029)
}

// The Account app's forgot-password page signs in with the phrase over its
// guest cookie session and keeps that UID for the rest of the reset; a new
// session there left it refreshing a guest session forever.
func TestRecoveryPhraseOverGuestSession(t *testing.T) {
	c, _ := newAlice(t)
	phrase := setPhrase(t, c, "/core/v4/settings/mnemonic", c.proof("correct horse"))
	// Who forgot the password lost the phone too.
	enableTOTPWith(t, c, "correct horse", totpStep())
	guest := c.ok("POST", "/auth/v4/sessions", J{})
	jar, _ := cookiejar.New(nil)
	g := &browser{t: t, base: c.base, hc: &http.Client{Jar: jar}, uid: guest["UID"].(string)}
	if status, out := g.call("POST", "/auth/v4/cookies", J{"UID": guest["UID"], "RefreshToken": guest["RefreshToken"], "State": "g"},
		map[string]string{"Authorization": "Bearer " + guest["AccessToken"].(string)}); status != 200 {
		t.Fatalf("guest cookies: %d %v", status, out)
	}
	_, info := g.call("POST", "/auth/v4/mnemonic/info", J{"Username": "alice"}, nil)
	status, res := g.call("POST", "/auth/v4/mnemonic", merge(srpAnswer(t, info, "alice", phrase), J{"Username": "alice", "PersistentCookies": 0}), nil)
	if status != 200 || res["UID"] != guest["UID"] || !hasScope(res, "mnemonic") {
		t.Fatalf("phrase sign-in over the guest session: %d %v", status, res)
	}
	// The upgraded session has new tokens: whoever knew the guest session's
	// (planted it in the browser, say) does not get the phrase session.
	if status, _ := c.as(guest["UID"].(string), guest["AccessToken"].(string)).call("GET", "/core/v4/settings/mnemonic/reset", nil); status != 401 {
		t.Fatalf("the guest access token reaches the phrase session: %d", status)
	}
	if status, out := g.call("GET", "/core/v4/settings/mnemonic/reset", nil, nil); status != 200 || len(out["MnemonicUserKeys"].([]any)) != 1 {
		t.Fatalf("key copies over the guest cookies: %d %v", status, out)
	}
	if status, _ := g.call("GET", "/core/v4/addresses", nil, nil); status != 403 {
		t.Fatal("the phrase session reached account data before the reset")
	}
	if status, _ := g.call("POST", "/auth/refresh", J{}, nil); status != 200 {
		t.Fatal("cookie refresh of the phrase session")
	}
	_, reset := g.call("GET", "/core/v4/settings/mnemonic/reset", nil, nil)
	mk := reset["MnemonicUserKeys"].([]any)[0].(J)
	saltRaw, _ := base64.StdEncoding.DecodeString(mk["Salt"].(string))
	pass, _ := account.KeyPassphrase([]byte(phrase), saltRaw)
	locked, _ := crypto.NewKeyFromArmored(mk["PrivateKey"].(string))
	unlocked, err := locked.Unlock(pass)
	if err != nil {
		t.Fatal(err)
	}
	arm, salt := relock(t, unlocked, "new horse")
	if status, out := g.call("POST", "/core/v4/settings/mnemonic/reset", J{"UserKeys": []J{{"ID": mk["ID"], "PrivateKey": arm}}, "KeysSalt": salt, "Auth": verifierFor(t, c, "new horse")}, nil); status != 200 {
		t.Fatalf("reset over the guest cookies: %d %v", status, out)
	}
	if status, _ := g.call("GET", "/core/v4/addresses", nil, nil); status != 200 {
		t.Fatal("the session is not a full one after the reset")
	}
	// As the app tells the user: the reset turned two-factor authentication off.
	n := c.as("", "")
	if status, res := n.login("alice", "new horse"); status != 200 || res["TwoFactor"] != 0.0 {
		t.Fatalf("sign-in after the reset: %d %v", status, res)
	}
	if e := n.ok("GET", "/core/v4/settings", nil)["UserSettings"].(J)["2FA"].(J)["Enabled"]; e != 0.0 {
		t.Fatalf("2FA after the phrase reset: %v", e)
	}
}

// proofWith is proof for another password.
func (c *client) proofWith(password string) J {
	c.t.Helper()
	return c.proofFrom(c.ok("POST", "/auth/v4/info", J{"Intent": "Proton"}), password)
}

func enableTOTPWith(t *testing.T, c *client, password string, step int64) {
	t.Helper()
	secret := c.ok("GET", "/core/v4/settings/2fa/totp/secret", nil)["Secret"].(string)
	c.ok("POST", "/core/v4/settings/2fa/totp", merge(c.proofWith(password), J{"TOTPConfirmation": totpAt(t, secret, step)}))
}

func setPhrase2(t *testing.T, c *client, password string) {
	t.Helper()
	c.ok("PUT", "/core/v4/settings/mnemonic/reactivate", phraseBody(t, c, password))
}

// phraseBody is a reactivate body for a new random phrase.
func phraseBody(t *testing.T, c *client, password string) J {
	t.Helper()
	b := make([]byte, 32)
	rand.Read(b)
	phrase := base64.StdEncoding.EncodeToString(b)
	k, err := c.unlockUserKey(password)
	if err != nil {
		t.Fatal(err)
	}
	arm, salt := relock(t, k, phrase)
	return J{
		"MnemonicUserKeys": []J{{"ID": c.userKeyID(), "PrivateKey": arm}},
		"MnemonicSalt":     salt,
		"MnemonicAuth":     verifierFor(t, c, phrase),
	}
}

func TestRecoverySecret(t *testing.T) {
	c, _ := newAlice(t)
	k, err := c.unlockUserKey("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	kr, _ := crypto.NewKeyRing(k)
	b := make([]byte, 32)
	rand.Read(b)
	secret := base64.StdEncoding.EncodeToString(b)
	sig, _ := kr.SignDetached(crypto.NewPlainMessageFromString(secret))
	sigArm, _ := sig.GetArmored()
	other, _ := kr.SignDetached(crypto.NewPlainMessageFromString("something else"))
	otherArm, _ := other.GetArmored()

	c.refused("POST", "/core/v4/settings/recovery/secret", J{"RecoverySecret": secret, "Signature": otherArm}, 422, 200501)
	c.ok("POST", "/core/v4/settings/recovery/secret", J{"RecoverySecret": secret, "Signature": sigArm})
	key := c.ok("GET", "/core/v4/users", nil)["User"].(J)["Keys"].([]any)[0].(J)
	if key["RecoverySecret"] != secret || key["RecoverySecretSignature"] != sigArm {
		t.Fatalf("user key: %v", key)
	}
	c.ok("DELETE", "/core/v4/settings/recovery/secret", nil)
	if key := c.ok("GET", "/core/v4/users", nil)["User"].(J)["Keys"].([]any)[0].(J); key["RecoverySecret"] != nil {
		t.Fatalf("after delete: %v", key)
	}
}

func TestSessionRecoveryGracePeriod(t *testing.T) {
	c, _ := newAlice(t)
	if r := c.ok("GET", "/core/v4/users", nil)["User"].(J)["AccountRecovery"]; r != nil {
		t.Fatalf("recovery before: %v", r)
	}
	c.ok("POST", "/account/v1/recovery/session", nil)
	r := c.ok("GET", "/core/v4/users", nil)["User"].(J)["AccountRecovery"].(J)
	if r["State"] != 1.0 || r["IsCurrentSession"] != true || r["EndTime"].(float64)-r["StartTime"].(float64) != 72*3600 {
		t.Fatalf("recovery: %v", r)
	}
	c.refused("POST", "/account/v1/recovery/session", nil, 422, 2500)
	c.refused("POST", "/account/v1/recovery/session/consume", J{}, 422, 2011)

	// Signing in with the password cancels it.
	newLogin(t, c)
	r = c.ok("GET", "/core/v4/users", nil)["User"].(J)["AccountRecovery"].(J)
	if r["State"] != 2.0 || r["Reason"] != 2.0 {
		t.Fatalf("after password sign-in: %v", r)
	}
	c.ok("POST", "/account/v1/recovery/session", nil)
	c.ok("POST", "/account/v1/recovery/session/abort", c.proof("correct horse"))
	r = c.ok("GET", "/core/v4/users", nil)["User"].(J)["AccountRecovery"].(J)
	if r["State"] != 2.0 || r["Reason"] != 1.0 {
		t.Fatalf("after abort: %v", r)
	}

	// The user can turn it off.
	if v := c.ok("PUT", "/core/v4/settings/sessionaccountrecovery", merge(c.proof("correct horse"), J{"SessionAccountRecovery": 0}))["UserSettings"].(J)["SessionAccountRecovery"]; v != 0.0 {
		t.Fatalf("setting: %v", v)
	}
	c.refused("POST", "/account/v1/recovery/session", nil, 422, 2011)
}

func TestSessionRecoveryReset(t *testing.T) {
	c, st := newServerCfg(t, server.Config{SessionRecoveryDelay: time.Nanosecond})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	c.login("alice", "correct horse")
	other := newLogin(t, c)
	k, err := c.unlockUserKey("correct horse")
	if err != nil {
		t.Fatal(err)
	}

	c.ok("POST", "/account/v1/recovery/session", nil)
	if r := c.ok("GET", "/core/v4/users", nil)["User"].(J)["AccountRecovery"].(J); r["State"] != 3.0 {
		t.Fatalf("after grace: %v", r)
	}
	arm, salt := relock(t, k, "new horse")
	body := J{"UserKeys": []J{{"ID": c.userKeyID(), "PrivateKey": arm}}, "KeySalt": salt, "Auth": verifierFor(t, c, "new horse")}
	other.refused("POST", "/account/v1/recovery/session/consume", body, 422, 2011)
	c.refused("POST", "/account/v1/recovery/session/consume", merge(body, J{"UserKeys": []J{}}), 422, 2000)
	c.ok("POST", "/account/v1/recovery/session/consume", body)
	other.refused("GET", "/core/v4/users", nil, 401, 401)
	if r := c.ok("GET", "/core/v4/users", nil)["User"].(J)["AccountRecovery"]; r != nil {
		t.Fatalf("recovery after reset: %v", r)
	}
	n := c.as("", "")
	if status, res := n.login("alice", "new horse"); status != 200 {
		t.Fatal(res)
	}
	if _, err := n.unlockUserKey("new horse"); err != nil {
		t.Fatal(err)
	}
}
