package server_test

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/ProtonMail/go-srp"
	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// newServerCfg is newServer with a custom configuration.
func newServerCfg(t *testing.T, cfg server.Config) (*client, *store.Store) {
	dir := t.TempDir()
	st := openTestStore(t, dir)
	cfg.DataDir = dir
	srv, err := server.New(testConfig(t, cfg), st)
	if err != nil {
		t.Fatal(err)
	}
	if path := os.Getenv("VAULTDRIVE_RECORD_ROUTES"); path != "" {
		srv.OnSuccess = func(pattern string) {
			recordMu.Lock()
			defer recordMu.Unlock()
			f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
			if err == nil {
				f.WriteString(pattern + "\n")
				f.Close()
			}
		}
	}
	hs := httptest.NewServer(srv)
	t.Cleanup(hs.Close)
	return &client{t: t, base: hs.URL}, st
}

// refused checks that a call fails with the given HTTP status and API code.
func (c *client) refused(method, path string, body any, status int, code float64) {
	c.t.Helper()
	if st, res := c.call(method, path, body); st != status || res["Code"] != code {
		c.t.Fatalf("%s %s: want %d with code %v, got %d %v", method, path, status, code, st, res)
	}
}

func (c *client) as(uid, tok string) *client {
	return &client{t: c.t, base: c.base, uid: uid, tok: tok}
}

// verifierFor makes the Auth object a client sends at sign-up.
func verifierFor(t *testing.T, c *client, password string) J {
	t.Helper()
	mod := c.ok("GET", "/core/v4/auth/modulus", nil)
	salt := make([]byte, 10)
	rand.Read(salt)
	auth, err := srp.NewAuthForVerifier([]byte(password), mod["Modulus"].(string), salt)
	if err != nil {
		t.Fatal(err)
	}
	v, err := auth.GenerateVerifier(2048)
	if err != nil {
		t.Fatal(err)
	}
	return J{"Version": 4, "ModulusID": mod["ModulusID"], "Salt": base64.StdEncoding.EncodeToString(salt), "Verifier": base64.StdEncoding.EncodeToString(v)}
}

// proof answers a re-authentication challenge for the signed-in user.
func (c *client) proof(password string) J {
	c.t.Helper()
	info := c.ok("POST", "/auth/v4/info", J{"Intent": "Proton"})
	auth, err := srp.NewAuth(4, "", []byte(password), info["Salt"].(string), info["Modulus"].(string), info["ServerEphemeral"].(string))
	if err != nil {
		c.t.Fatal(err)
	}
	p, err := auth.GenerateProofs(2048)
	if err != nil {
		c.t.Fatal(err)
	}
	return J{
		"SRPSession":      info["SRPSession"],
		"ClientEphemeral": base64.StdEncoding.EncodeToString(p.ClientEphemeral),
		"ClientProof":     base64.StdEncoding.EncodeToString(p.ClientProof),
	}
}

func merge(a, b J) J {
	out := J{}
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}

func lockedKey(t *testing.T, email string, pass []byte) (*crypto.Key, string) {
	t.Helper()
	k, err := crypto.GenerateKey(email, email, "x25519", 0)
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
	return k, arm
}

// clientKeys generates what a client uploads to /core/v4/keys/setup.
func clientKeys(t *testing.T, password, addressID, email string) (J, *crypto.KeyRing) {
	t.Helper()
	salt := make([]byte, 16)
	rand.Read(salt)
	pass, err := account.KeyPassphrase([]byte(password), salt)
	if err != nil {
		t.Fatal(err)
	}
	userKey, userArm := lockedKey(t, email, pass)
	userKR, _ := crypto.NewKeyRing(userKey)
	return J{
		"PrimaryKey": userArm, "KeySalt": base64.StdEncoding.EncodeToString(salt),
		"AddressKeys": []J{addressKey(t, userKR, addressID, email, 1)},
	}, userKR
}

func addressKey(t *testing.T, userKR *crypto.KeyRing, addressID, email string, primary int) J {
	t.Helper()
	raw := make([]byte, 32)
	rand.Read(raw)
	token := []byte(hex.EncodeToString(raw))
	_, arm := lockedKey(t, email, token)
	enc, _ := userKR.Encrypt(crypto.NewPlainMessage(token), nil)
	encArm, _ := enc.GetArmored()
	sig, _ := userKR.SignDetached(crypto.NewPlainMessage(token))
	sigArm, _ := sig.GetArmored()
	return J{"AddressID": addressID, "PrivateKey": arm, "Token": encArm, "Signature": sigArm, "Primary": primary, "SignedKeyList": J{}}
}

// unlockUserKey unlocks the user key the way a client does after login.
func (c *client) unlockUserKey(password string) (*crypto.Key, error) {
	c.t.Helper()
	salts := c.ok("GET", "/core/v4/keys/salts", nil)["KeySalts"].([]any)
	salt, _ := base64.StdEncoding.DecodeString(salts[0].(J)["KeySalt"].(string))
	pass, err := account.KeyPassphrase([]byte(password), salt)
	if err != nil {
		return nil, err
	}
	user := c.ok("GET", "/core/v4/users", nil)["User"].(J)
	k, err := crypto.NewKeyFromArmored(user["Keys"].([]any)[0].(J)["PrivateKey"].(string))
	if err != nil {
		return nil, err
	}
	return k.Unlock(pass)
}

func TestSignupAndPasswordChange(t *testing.T) {
	c, _ := newServerCfg(t, server.Config{AllowSignup: true, Domain: "drive.test"})

	// Sign-up starts on a session without a user.
	guest := c.ok("POST", "/auth/v4/sessions", nil)
	g := c.as(guest["UID"].(string), guest["AccessToken"].(string))
	if status, _ := g.call("GET", "/core/v4/users", nil); status != 401 {
		t.Fatal("a guest session reached a user route")
	}
	refreshed := c.ok("POST", "/auth/v4/refresh", J{"UID": guest["UID"], "RefreshToken": guest["RefreshToken"]})
	if refreshed["UID"] != guest["UID"] {
		t.Fatal("guest refresh")
	}
	if d := g.ok("GET", "/core/v4/domains/available", nil)["Domains"].([]any); d[0] != "drive.test" {
		t.Fatalf("domains: %v", d)
	}
	g.ok("GET", "/core/v4/users/available?Name=bob", nil)
	g.ok("GET", "/core/v4/users/available?Name=bob@drive.test&ParseDomain=1", nil)
	g.ok("POST", "/core/v4/validate/email", J{"Email": "bob@elsewhere.test"})
	g.ok("POST", "/core/v4/validate/phone", J{"Phone": "+10000000000"})
	g.ok("GET", "/auth/v4/password-policies", nil)
	g.refused("POST", "/core/v4/users", J{"Username": "bob", "Type": 1, "Auth": J{"Version": 4, "ModulusID": "other"}}, 422, 2001)

	user := g.ok("POST", "/core/v4/users", J{"Username": "bob", "Type": 1, "Auth": verifierFor(t, c, "first password")})["User"].(J)
	if user["Name"] != "bob" || len(user["Keys"].([]any)) != 0 {
		t.Fatalf("new user: %v", user)
	}
	g.refused("GET", "/core/v4/users/available?Name=BOB", nil, 409, 12106)
	g.refused("POST", "/core/v4/users", J{"Username": "Bob", "Type": 1, "Auth": verifierFor(t, c, "x")}, 409, 12106)
	// Another spelling of bob (key transparency's canonical form) is taken
	// too, before bob has an address and after.
	g.refused("GET", "/core/v4/users/available?Name=b.o-b", nil, 409, 12106)
	g.refused("POST", "/core/v4/users", J{"Username": "b_ob", "Type": 1, "Auth": verifierFor(t, c, "x")}, 409, 12106)

	if status, res := c.login("bob", "first password"); status != 200 {
		t.Fatalf("login after sign-up: %v", res)
	}
	addr := c.ok("POST", "/core/v4/addresses/setup", J{"Domain": "drive.test", "DisplayName": "Bob"})["Address"].(J)
	if addr["Email"] != "bob@drive.test" {
		t.Fatalf("address: %v", addr)
	}
	c.refused("POST", "/core/v4/addresses/setup", J{"Domain": "drive.test"}, 422, 2500)
	keys, userKR := clientKeys(t, "first password", addr["ID"].(string), "bob@drive.test")
	c.ok("POST", "/core/v4/keys/setup", keys)
	c.refused("POST", "/core/v4/keys/setup", keys, 422, 2500)
	if _, err := c.unlockUserKey("first password"); err != nil {
		t.Fatalf("unlock after setup: %v", err)
	}
	if got := c.ok("GET", "/core/v4/addresses/"+addr["ID"].(string), nil)["Address"].(J); got["HasKeys"] != float64(1) {
		t.Fatalf("address keys: %v", got)
	}

	// A second address key becomes primary; the public key lookup follows.
	// Unlike the first key, it needs the password.
	second := addressKey(t, userKR, addr["ID"].(string), "bob@drive.test", 1)
	c.refused("POST", "/core/v4/keys/address", second, 403, 9101)
	key := c.ok("POST", "/core/v4/keys/address", merge(second, c.proof("first password")))["Key"].(J)
	if key["Primary"] != float64(1) {
		t.Fatalf("new address key: %v", key)
	}
	if ks := c.ok("GET", "/core/v4/keys?Email=bob@drive.test", nil)["Keys"].([]any); len(ks) != 2 {
		t.Fatalf("public keys: %v", ks)
	}
	c.ok("GET", "/core/v4/keys/signedkeylists?Identifier=bob@drive.test", nil)
	c.ok("PUT", "/core/v4/addresses/order", J{"AddressIDs": []string{addr["ID"].(string)}})
	c.refused("PUT", "/core/v4/addresses/order", J{"AddressIDs": []string{}}, 422, 2000)

	// Password change: relock the user key and replace the verifier in one
	// step, proven with the current password.
	userID := c.ok("GET", "/core/v4/users", nil)["User"].(J)["Keys"].([]any)[0].(J)["ID"].(string)
	newSalt := make([]byte, 16)
	rand.Read(newSalt)
	newPass, _ := account.KeyPassphrase([]byte("second password"), newSalt)
	unlocked, _ := c.unlockUserKey("first password")
	relocked, _ := unlocked.Lock(newPass)
	relockedArm, _ := relocked.Armor()
	change := J{
		"KeySalt": base64.StdEncoding.EncodeToString(newSalt), "UserKeys": []J{{"ID": userID, "PrivateKey": relockedArm}},
		"Auth": verifierFor(t, c, "second password"),
	}
	c.refused("PUT", "/core/v4/keys/private", change, 403, 9101)
	c.refused("PUT", "/core/v4/keys/private", merge(change, c.proof("wrong password")), 422, 8002)
	c.refused("PUT", "/core/v4/keys/private", merge(merge(change, c.proof("first password")), J{"UserKeys": []J{}}), 422, 2000)
	if res := c.ok("PUT", "/core/v4/keys/private", merge(change, c.proof("first password"))); res["ServerProof"] == "" {
		t.Fatal("no server proof")
	}
	if status, _ := c.login("bob", "first password"); status == 200 {
		t.Fatal("old password still works")
	}
	if status, _ := c.login("bob", "second password"); status != 200 {
		t.Fatal("new password does not work")
	}
	if _, err := c.unlockUserKey("second password"); err != nil {
		t.Fatalf("unlock with the new password: %v", err)
	}

	// The unlock scope lets a change go through without an inline proof.
	if s := c.ok("GET", "/auth/v4/scopes", nil)["Scopes"].([]any); len(s) != 5 {
		t.Fatalf("scopes before unlock: %v", s)
	}
	c.ok("PUT", "/core/v4/users/unlock", c.proof("second password"))
	if s := c.ok("GET", "/core/v4/auth/scopes", nil)["Scopes"].([]any); len(s) != 7 {
		t.Fatalf("scopes after unlock: %v", s)
	}
	c.ok("PUT", "/core/v4/settings/password", J{"Auth": verifierFor(t, c, "third password")})
	c.ok("PUT", "/core/v4/users/lock", nil)
	c.refused("PUT", "/core/v4/settings/password", J{"Auth": verifierFor(t, c, "x")}, 403, 9101)
	c.ok("PUT", "/core/v4/users/password", c.proof("third password"))
	if status, _ := c.login("bob", "third password"); status != 200 {
		t.Fatal("login after a login-password change")
	}
}

func TestExternalSignup(t *testing.T) {
	c, _ := newServerCfg(t, server.Config{AllowSignup: true})
	c.ok("GET", "/core/v4/users/availableExternal?Name=carol@mail.test", nil)
	user := c.ok("POST", "/core/v4/users/external", J{"Email": "carol@mail.test", "Type": 1, "Auth": verifierFor(t, c, "carol password")})["User"].(J)
	if user["Email"] != "carol@mail.test" {
		t.Fatalf("external user: %v", user)
	}
	c.refused("GET", "/core/v4/users/availableExternal?Name=CAROL@mail.test", nil, 409, 12107)
	if status, _ := c.login("carol@mail.test", "carol password"); status != 200 {
		t.Fatal("external login")
	}
	addr := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)
	keys, _ := clientKeys(t, "carol password", addr["ID"].(string), "carol@mail.test")
	c.ok("POST", "/core/v4/keys/setup", keys)
	c.ok("PUT", "/core/v4/settings/username", J{"Username": "carol"})
	c.refused("PUT", "/core/v4/settings/username", J{"Username": "carol2"}, 422, 2011)
	if status, _ := c.login("carol", "carol password"); status != 200 {
		t.Fatal("login with the new username")
	}
}

func TestSignupDisabled(t *testing.T) {
	c, _ := newServer(t)
	c.refused("POST", "/core/v4/users", J{"Username": "eve", "Auth": verifierFor(t, c, "eve password")}, 422, 12087)
	c.refused("POST", "/core/v4/users/external", J{"Email": "eve@x.test", "Auth": verifierFor(t, c, "eve password")}, 422, 12087)
}

func newAlice(t *testing.T) (*client, *store.Store) {
	t.Helper()
	return newAliceWith(t, server.Config{})
}

// newAliceWith is newAlice on a server with a custom configuration.
func newAliceWith(t *testing.T, cfg server.Config) (*client, *store.Store) {
	t.Helper()
	c, st, _ := newServerWith(t, cfg)
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	if status, res := c.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	return c, st
}

func TestSessionForks(t *testing.T) {
	parent, _ := newAlice(t)

	// Web flow: the signed-in app pushes, the child pulls once.
	sel := parent.ok("POST", "/auth/v4/sessions/forks", J{"Payload": "encrypted-blob", "ChildClientID": "web-drive", "Independent": 0})["Selector"].(string)
	anon := parent.as("", "")
	pulled := anon.ok("GET", "/auth/v4/sessions/forks/"+sel, nil)
	if pulled["Payload"] != "encrypted-blob" || pulled["UserID"] == "" || pulled["RefreshToken"] == "" {
		t.Fatalf("pull: %v", pulled)
	}
	anon.refused("GET", "/auth/v4/sessions/forks/"+sel, nil, 422, 2501)
	child := parent.as(pulled["UID"].(string), pulled["AccessToken"].(string))
	child.ok("GET", "/core/v4/users", nil)

	// An independent fork outlives its parent; a dependent one does not.
	sel2 := parent.ok("POST", "/auth/v4/sessions/forks", J{"Payload": "", "ChildClientID": "cli", "Independent": 1})["Selector"].(string)
	p2 := anon.ok("GET", "/auth/v4/sessions/forks/"+sel2, nil)
	indep := parent.as(p2["UID"].(string), p2["AccessToken"].(string))
	parent.ok("DELETE", "/auth/v4", nil)
	if status, _ := child.call("GET", "/core/v4/users", nil); status != 401 {
		t.Fatal("dependent fork survived its parent's logout")
	}
	indep.ok("GET", "/core/v4/users", nil)

	// Device flow: the child gets a code, the user enters it in a signed-in app.
	start := anon.ok("GET", "/auth/v4/sessions/forks", nil)
	code := start["UserCode"].(string)
	anon.refused("GET", "/auth/v4/sessions/forks/"+start["Selector"].(string), nil, 422, 9300)
	indep.ok("GET", "/auth/v4/sessions/forks/code/"+code, nil)
	indep.refused("GET", "/auth/v4/sessions/forks/code/NOTACODE", nil, 422, 2501)
	pushed := indep.ok("POST", "/auth/v4/sessions/forks", J{"Payload": "p", "ChildClientID": "cli", "Independent": 0, "UserCode": code[:4] + "-" + code[4:]})
	if pushed["Selector"] != start["Selector"] {
		t.Fatalf("device push: %v", pushed)
	}
	indep.refused("POST", "/auth/v4/sessions/forks", J{"UserCode": code}, 422, 2501)
	dev := anon.ok("GET", "/auth/v4/sessions/forks/"+start["Selector"].(string), nil)

	// A pushed fork can be cancelled before it is pulled.
	sel3 := indep.ok("POST", "/auth/v4/sessions/forks", J{"Payload": "", "ChildClientID": "cli", "Independent": 0})["Selector"].(string)
	indep.ok("DELETE", "/auth/v4/sessions/forks/"+sel3, nil)
	anon.refused("GET", "/auth/v4/sessions/forks/"+sel3, nil, 422, 2501)
	indep.refused("DELETE", "/auth/v4/sessions/forks/"+sel3, nil, 422, 2501)
	indep.ok("GET", "/auth/v4/modulus", nil)
	parent.as(dev["UID"].(string), dev["AccessToken"].(string)).ok("GET", "/core/v4/users", nil)
}

// browser is a client that keeps cookies, like the web app.
type browser struct {
	t    *testing.T
	base string
	hc   *http.Client
	uid  string
}

func (b *browser) call(method, path string, body any, headers map[string]string) (int, J) {
	b.t.Helper()
	var rd io.Reader
	if body != nil {
		buf, _ := json.Marshal(body)
		rd = bytes.NewReader(buf)
	}
	req, _ := http.NewRequest(method, b.base+"/api"+path, rd)
	req.Header.Set("Content-Type", "application/json")
	if b.uid != "" {
		req.Header.Set("x-pm-uid", b.uid)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := b.hc.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	defer resp.Body.Close()
	out := J{}
	json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestCookieSessions(t *testing.T) {
	c, st := newServer(t)
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	status, res := c.login("alice", "correct horse")
	if status != 200 {
		t.Fatal(res)
	}
	jar, _ := cookiejar.New(nil)

	// The web client first moves the guest session it signs in over into
	// cookies. That session reaches no account data.
	guest := c.ok("POST", "/auth/v4/sessions", J{})
	guestJar, _ := cookiejar.New(nil)
	g := &browser{t: t, base: c.base, hc: &http.Client{Jar: guestJar}, uid: guest["UID"].(string)}
	if status, out := g.call("POST", "/auth/v4/cookies", J{"UID": guest["UID"], "RefreshToken": "wrong", "State": "g"},
		map[string]string{"Authorization": "Bearer " + guest["AccessToken"].(string)}); status != 422 {
		t.Fatalf("guest cookies with a wrong refresh token: %d %v", status, out)
	}
	if status, out := g.call("POST", "/auth/v4/cookies", J{"UID": guest["UID"], "RefreshToken": guest["RefreshToken"], "State": "g"},
		map[string]string{"Authorization": "Bearer wrong"}); status != 401 {
		t.Fatalf("guest cookies with a wrong access token: %d %v", status, out)
	}
	if status, out := g.call("POST", "/auth/v4/cookies", J{"UID": guest["UID"], "RefreshToken": guest["RefreshToken"], "State": "g"},
		map[string]string{"Authorization": "Bearer " + guest["AccessToken"].(string)}); status != 200 || out["UID"] != guest["UID"] {
		t.Fatalf("guest cookies: %d %v", status, out)
	}
	if status, _ := g.call("GET", "/core/v4/users", nil, nil); status != 401 {
		t.Fatal("a guest cookie session reached account data")
	}

	// Signing in over the guest cookie session turns that same session (same
	// UID, new cookies) into the signed-in one, as the web client expects.
	_, ginfo := g.call("POST", "/auth/v4/info", J{"Username": "alice"}, nil)
	sa, err := srp.NewAuth(int(ginfo["Version"].(float64)), "alice", []byte("correct horse"), ginfo["Salt"].(string), ginfo["Modulus"].(string), ginfo["ServerEphemeral"].(string))
	if err != nil {
		t.Fatal(err)
	}
	gproofs, err := sa.GenerateProofs(2048)
	if err != nil {
		t.Fatal(err)
	}
	status, out := g.call("POST", "/core/v4/auth", J{
		"Username": "alice", "SRPSession": ginfo["SRPSession"], "PersistentCookies": 0,
		"ClientEphemeral": base64.StdEncoding.EncodeToString(gproofs.ClientEphemeral),
		"ClientProof":     base64.StdEncoding.EncodeToString(gproofs.ClientProof),
	}, nil)
	if status != 200 || out["UID"] != guest["UID"] {
		t.Fatalf("login over the guest session: %d %v", status, out)
	}
	if status, out := g.call("GET", "/core/v4/users", nil, nil); status != 200 {
		t.Fatalf("users after login over the guest session: %d %v", status, out)
	}
	if status, _ := g.call("POST", "/auth/refresh", J{}, nil); status != 200 {
		t.Fatal("cookie refresh of the upgraded session")
	}
	if status, _ := g.call("GET", "/core/v4/users", nil, nil); status != 200 {
		t.Fatal("users after refreshing the upgraded session")
	}
	if status, _ := g.call("DELETE", "/core/v4/auth", nil, nil); status != 200 {
		t.Fatal("logout of the upgraded session")
	}

	b := &browser{t: t, base: c.base, hc: &http.Client{Jar: jar}, uid: c.uid}

	// Hand the token session over to cookies.
	status, out = b.call("POST", "/auth/v4/cookies", J{"UID": c.uid, "RefreshToken": res["RefreshToken"], "State": "s1", "Persistent": 1},
		map[string]string{"Authorization": "Bearer " + c.tok})
	if status != 200 || out["State"] != "s1" || out["UID"] != c.uid {
		t.Fatalf("cookies: %d %v", status, out)
	}
	if _, err := st.SystemQ("test").Exec(`UPDATE sessions SET rotated_at=rotated_at-3600 WHERE uid=?`, c.uid); err != nil {
		t.Fatal(err)
	}
	if status, _ := c.call("GET", "/core/v4/users", nil); status != 401 {
		t.Fatal("the bearer token still works after the switch to cookies")
	}
	if status, out := b.call("GET", "/core/v4/users", nil, nil); status != 200 {
		t.Fatalf("cookie auth: %d %v", status, out)
	}
	status, out = b.call("GET", "/auth/v4/sessions/local", nil, nil)
	if sess := out["Sessions"].([]any); status != 200 || len(sess) != 1 || sess[0].(J)["Username"] != "alice" {
		t.Fatalf("local sessions: %d %v", status, out)
	}
	if status, _ := b.call("GET", "/auth/v4/sessions/local/key", nil, nil); status != 422 {
		t.Fatal("local key before it was set")
	}
	b.call("PUT", "/auth/v4/sessions/local/key", J{"Key": "client-key"}, nil)
	if _, out := b.call("GET", "/auth/v4/sessions/local/key", nil, nil); out["ClientKey"] != "client-key" {
		t.Fatalf("local key: %v", out)
	}

	// Refresh with the refresh cookie only.
	if status, out := b.call("POST", "/auth/refresh", J{}, nil); status != 200 || out["UID"] != c.uid || out["AccessToken"] != nil {
		t.Fatalf("cookie refresh: %d %v", status, out)
	}
	if status, _ := b.call("GET", "/core/v4/users", nil, nil); status != 200 {
		t.Fatal("cookie auth after refresh")
	}

	// A second login in the same browser gets the next local ID.
	b2 := &browser{t: t, base: c.base, hc: b.hc}
	info := c.as("", "").ok("POST", "/auth/v4/info", J{"Username": "alice"})
	auth, _ := srp.NewAuth(4, "alice", []byte("correct horse"), info["Salt"].(string), info["Modulus"].(string), info["ServerEphemeral"].(string))
	proofs, _ := auth.GenerateProofs(2048)
	status, l2 := b2.call("POST", "/auth/v4", J{"Username": "alice", "SRPSession": info["SRPSession"], "PersistentCookies": 0,
		"ClientEphemeral": base64.StdEncoding.EncodeToString(proofs.ClientEphemeral),
		"ClientProof":     base64.StdEncoding.EncodeToString(proofs.ClientProof)}, nil)
	if status != 200 || l2["LocalID"] != float64(1) {
		t.Fatalf("second login: %d %v", status, l2)
	}
	other := c.as(l2["UID"].(string), l2["AccessToken"].(string))
	if s := other.ok("GET", "/auth/v4/sessions", nil)["Sessions"].([]any); len(s) != 2 {
		t.Fatalf("sessions: %v", s)
	}

	// Revoking one session, then all others.
	third := newLogin(t, c)
	// Oldest first, as Proton's API lists them: the web client reverses the
	// list, and its first Revoke button must be the newest session's.
	if _, err := st.DB.Exec(`UPDATE sessions SET created=created+60 WHERE uid=?`, third.uid); err != nil {
		t.Fatal(err)
	}
	if s := other.ok("GET", "/auth/v4/sessions", nil)["Sessions"].([]any); len(s) != 3 || s[2].(J)["UID"] != third.uid {
		t.Fatalf("sessions are not oldest first: %v", s)
	}
	other.ok("DELETE", "/auth/v4/sessions/"+third.uid, nil)
	if status, _ := third.call("GET", "/core/v4/users", nil); status != 401 {
		t.Fatal("revoked session still works")
	}
	other.refused("DELETE", "/auth/v4/sessions/nope", nil, 422, 2501)
	other.ok("DELETE", "/auth/v4/sessions", nil)
	if status, _ := b.call("GET", "/core/v4/users", nil, nil); status != 401 {
		t.Fatal("cookie session survived revoke-others")
	}
	other.ok("GET", "/core/v4/users", nil)
}

func newLogin(t *testing.T, c *client) *client {
	t.Helper()
	n := c.as("", "")
	if status, res := n.login("alice", "correct horse"); status != 200 {
		t.Fatal(res)
	}
	return n
}

func TestUserSettings(t *testing.T) {
	c, st := newAlice(t)
	numbers := map[string]string{
		"telemetry": "Telemetry", "crashreports": "CrashReports", "density": "Density", "weekstart": "WeekStart",
		"dateformat": "DateFormat", "timeformat": "TimeFormat", "earlyaccess": "EarlyAccess", "logauth": "LogAuth",
		"hide-side-panel": "HideSidePanel", "ai-assistant-flags": "AIAssistantFlags", "devicerecovery": "DeviceRecovery",
	}
	for path, field := range numbers {
		got := c.ok("PUT", "/core/v4/settings/"+path, J{field: 1})["UserSettings"].(J)
		if got[field] != float64(1) {
			t.Fatalf("%s: %v", path, got[field])
		}
		c.expectErr("PUT", "/core/v4/settings/"+path, J{field: "x"}, 2001)
	}
	c.ok("PUT", "/core/v4/settings/locale", J{"Locale": "fr_FR"})
	c.ok("PUT", "/core/v4/settings/invoicetext", J{"InvoiceText": "ACME"})
	c.ok("PUT", "/core/v4/settings/theme", J{"Mode": 1, "LightTheme": 2, "DarkTheme": 3})
	c.ok("PUT", "/core/v4/settings/welcome", nil)
	c.ok("PUT", "/core/v4/settings/flags", J{"Welcomed": 1})
	c.ok("PATCH", "/core/v4/settings/news", J{"Product": true})
	set := c.ok("GET", "/core/v4/settings", nil)["UserSettings"].(J)
	if set["Locale"] != "fr_FR" || set["Welcome"] != float64(1) || set["WelcomeFlag"] != float64(1) || set["Flags"].(J)["Welcomed"] != float64(1) ||
		set["Theme"].(J)["DarkTheme"] != float64(3) || set["Telemetry"] != float64(1) {
		t.Fatalf("settings: %v", set)
	}
	// The Security page reads OrganizationPolicy.Enforced and fails without it.
	if p, ok := set["OrganizationPolicy"].(J); !ok || p["Enforced"] != float64(0) {
		t.Fatalf("OrganizationPolicy: %v", set["OrganizationPolicy"])
	}
	if b, ok := set["BreachAlerts"].(J); !ok || b["Eligible"] != float64(0) {
		t.Fatalf("BreachAlerts: %v", set["BreachAlerts"])
	}

	// The recovery email needs the password.
	c.refused("PUT", "/core/v4/settings/email", J{"Email": "alice@recovery.test"}, 403, 9101)
	got := c.ok("PUT", "/core/v4/settings/email", merge(J{"Email": "alice@recovery.test"}, c.proof("correct horse")))
	if got["UserSettings"].(J)["Email"].(J)["Value"] != "alice@recovery.test" {
		t.Fatalf("email: %v", got)
	}
	c.ok("PUT", "/core/v4/settings/email/notify", J{"Notify": 1})
	// No password reset by email: "Allow recovery by email" can only be off.
	c.refused("PUT", "/core/v4/settings/email/reset", J{"Reset": 1}, 422, 2011)
	got = c.ok("PUT", "/core/v4/settings/email/reset", J{"Reset": 0})
	if r := got["UserSettings"].(J)["Email"].(J)["Reset"]; r != float64(0) {
		t.Fatalf("reset: %v", r)
	}
	c.expectErr("PUT", "/core/v4/settings/email/reset", J{"Reset": 7}, 2001)
	// A Reset of 1 stored by an older version is reported as 0.
	if _, err := st.DB.Exec(`UPDATE user_settings SET data=? WHERE user_id=(SELECT id FROM users WHERE name='alice')`,
		`{"Email":{"Value":"alice@recovery.test","Status":0,"Notify":1,"Reset":1},"Phone":{"Value":null,"Reset":1}}`); err != nil {
		t.Fatal(err)
	}
	set = c.ok("GET", "/core/v4/settings", nil)["UserSettings"].(J)
	if set["Email"].(J)["Reset"] != float64(0) || set["Phone"].(J)["Reset"] != float64(0) {
		t.Fatalf("stored reset: %v %v", set["Email"], set["Phone"])
	}
}

func TestAccountMisc(t *testing.T) {
	c, _ := newAlice(t)
	c.ok("GET", "/core/v4/features", nil)
	if f := c.ok("GET", "/core/v4/features/SomeFlag", nil)["Feature"].(J); f["Code"] != "SomeFlag" || f["Value"] != false {
		t.Fatalf("feature: %v", f)
	}
	c.ok("PUT", "/core/v4/features/SomeFlag/value", J{"Value": true})
	// Only the kill switches of what the server cannot offer (Sheets, Calendar
	// booking pages), recently-accessed reporting (for Recent) and the
	// post-quantum keys opt-in (keys_pqc.go) and the Users page's "Disable
	// user" are on.
	tg := c.ok("GET", "/feature/v2/frontend", nil)["toggles"].([]any)
	if len(tg) != 5 {
		t.Fatalf("toggles: %v", tg)
	}
	for i, name := range []string{"DocsSheetsDisabled", "DriveWebRecentlyAccessed", "CryptoPostQuantumOptIn", "CalendarBookingsDisabled", "AccountSettingsUserDisableFE"} {
		if g := tg[i].(J); g["name"] != name || g["enabled"] != true {
			t.Fatalf("toggle: %v", g)
		}
	}
	c.ok("GET", "/core/v4/pushes/active", nil)
	c.ok("GET", "/auth/v4/devices", nil)
	c.ok("POST", "/core/v4/reports/bug", J{"Title": "t"})
	c.ok("POST", "/reports/bug", J{"Title": "t"})
	c.ok("POST", "/data/v1/metrics", J{})
	c.ok("POST", "/data/v1/stats/multiple", J{"EventInfo": []any{}})
	c.ok("POST", "/auth/v4/sessions/payload", J{"Payload": J{}})
}

// The Docs web client sets its cookies through the older path of the same call.
func TestLegacyCookiesPath(t *testing.T) {
	c, _ := newServer(t)
	guest := c.ok("POST", "/auth/v4/sessions", J{})
	jar, _ := cookiejar.New(nil)
	g := &browser{t: t, base: c.base, hc: &http.Client{Jar: jar}, uid: guest["UID"].(string)}
	if status, out := g.call("POST", "/core/v4/auth/cookies", J{"UID": guest["UID"], "RefreshToken": guest["RefreshToken"], "State": "d"},
		map[string]string{"Authorization": "Bearer " + guest["AccessToken"].(string)}); status != 200 || out["UID"] != guest["UID"] {
		t.Fatalf("cookies on the legacy path: %d %v", status, out)
	}
}

// The iOS Drive app decodes GET /core/v4/settings into PMEventsManager's
// UserSettings, where every field but Theme is required: a null or missing
// one fails the request and the app signs the user out.
func TestUserSettingsAppleFields(t *testing.T) {
	c, _ := newAlice(t)
	set := c.ok("GET", "/core/v4/settings", nil)["UserSettings"].(J)
	for _, k := range []string{"Password", "2FA", "News", "Locale", "LogAuth", "InvoiceText", "Density",
		"ThemeType", "WeekStart", "DateFormat", "TimeFormat", "Welcome", "WelcomeFlag", "EarlyAccess",
		"Flags", "Referral", "Telemetry", "CrashReports", "PasswordMode", "DeviceRecovery", "TOTP"} {
		if set[k] == nil {
			t.Errorf("UserSettings.%s missing or null", k)
		}
	}
	if r, ok := set["Referral"].(J); !ok || r["Link"] != "" || r["Eligible"] != false {
		t.Errorf("Referral: %v", set["Referral"])
	}
	tf := set["2FA"].(J)
	for _, k := range []string{"Enabled", "Allowed", "U2FKeys", "RegisteredKeys"} {
		if tf[k] == nil {
			t.Errorf("UserSettings.2FA.%s missing or null", k)
		}
	}
	if set["PasswordMode"] != 1.0 || set["TOTP"] != 0.0 {
		t.Errorf("PasswordMode %v, TOTP %v", set["PasswordMode"], set["TOTP"])
	}
}

// New accounts get Sunday as the first day of the week and 24-hour times (the Ledger design), and
// can change both.
func TestUserSettingsWeekAndTimeDefaults(t *testing.T) {
	c, _ := newAlice(t)
	set := c.ok("GET", "/core/v4/settings", nil)["UserSettings"].(J)
	if set["WeekStart"] != 7.0 || set["TimeFormat"] != 1.0 {
		t.Fatalf("WeekStart %v, TimeFormat %v; want 7 (Sunday) and 1 (24-hour)", set["WeekStart"], set["TimeFormat"])
	}
	c.ok("PUT", "/core/v4/settings/weekstart", J{"WeekStart": 1})
	c.ok("PUT", "/core/v4/settings/timeformat", J{"TimeFormat": 2})
	set = c.ok("GET", "/core/v4/settings", nil)["UserSettings"].(J)
	if set["WeekStart"] != 1.0 || set["TimeFormat"] != 2.0 {
		t.Fatalf("after changing: WeekStart %v, TimeFormat %v", set["WeekStart"], set["TimeFormat"])
	}
}

// A sign-up mode the server doesn't know counts as closed, even where the
// configuration would open sign-up.
func TestSignupUnknownModeIsClosed(t *testing.T) {
	c, st, _ := newServerWith(t, server.Config{AllowSignup: true})
	for _, v := range []string{"", "bogus"} {
		if _, err := st.SystemQ("test").Exec(`INSERT INTO operator_settings(k,v) VALUES('signup_mode',?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, v); err != nil {
			t.Fatal(err)
		}
		c.refused("POST", "/core/v4/users", J{"Username": "eve", "Auth": verifierFor(t, c, "eve password")}, 422, 12087)
	}
}
