package server_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// GET/PUT/DELETE /drive/v2/chat/recovery: each user's chat recovery key,
// encrypted to their own key, kept as is and only for them.
func TestChatRecovery(t *testing.T) {
	alice, bob := twoUsers(t)
	const path = "/drive/v2/chat/recovery"
	blob := "-----BEGIN PGP MESSAGE-----\n\nwcBMA0x...\n-----END PGP MESSAGE-----\n"

	if r := alice.ok("GET", path, nil); r["Recovery"] != nil {
		t.Fatalf("fresh user: %v", r)
	}
	saved := alice.ok("PUT", path, J{"KeyID": "Kq9xN2", "Blob": blob})["Recovery"].(J)
	if saved["KeyID"] != "Kq9xN2" || saved["Blob"] != blob || saved["UpdateTime"].(float64) <= 0 {
		t.Fatalf("saved: %v", saved)
	}
	got := alice.ok("GET", path, nil)["Recovery"].(J)
	if got["KeyID"] != "Kq9xN2" || got["Blob"] != blob {
		t.Fatalf("read back: %v", got)
	}
	// Replacing it keeps one row.
	alice.ok("PUT", path, J{"KeyID": "new", "Blob": blob})
	if got := alice.ok("GET", path, nil)["Recovery"].(J); got["KeyID"] != "new" {
		t.Fatalf("replaced: %v", got)
	}
	// Someone else's is their own.
	if r := bob.ok("GET", path, nil); r["Recovery"] != nil {
		t.Fatalf("bob sees: %v", r)
	}

	for name, body := range map[string]J{
		"no key ID":     {"Blob": blob},
		"long key ID":   {"KeyID": strings.Repeat("k", 256), "Blob": blob},
		"newline in ID": {"KeyID": "a\nb", "Blob": blob},
		"bare key":      {"KeyID": "k", "Blob": "EsTc LW2K PGiF"},
		"too big":       {"KeyID": "k", "Blob": "-----BEGIN PGP MESSAGE-----\n" + strings.Repeat("A", 17<<10)},
	} {
		if status, _ := alice.call("PUT", path, body); status != 422 {
			t.Errorf("%s: status %d, want 422", name, status)
		}
	}

	alice.ok("DELETE", path, nil)
	if r := alice.ok("GET", path, nil); r["Recovery"] != nil {
		t.Fatalf("after delete: %v", r)
	}
	if status, _ := (&client{t: t, base: alice.base}).call("GET", path, nil); status != 401 {
		t.Fatalf("signed out: %d", status)
	}
}

// POST /drive/v2/chat/session: a one-minute JWT that signs the Drive user in
// to Chat, signed with the configured secret, subject the Matrix localpart.
func TestChatSession(t *testing.T) {
	const secret = "chat-test-secret"
	c, st := newServerCfg(t, server.Config{ChatSecret: secret})
	for _, name := range []string{"Naif", "ann@acme.test"} {
		if _, err := account.Create(st, account.Params{Name: name, Email: strings.ToLower(strings.Split(name, "@")[0]) + "@example.test", Password: []byte("password " + name), MaxSpace: 1 << 20}); err != nil {
			t.Fatal(err)
		}
	}
	naif := &client{t: t, base: c.base}
	if status, res := naif.login("Naif", "password Naif"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	r := naif.ok("POST", "/drive/v2/chat/session", nil)
	if r["Localpart"] != "naif" || r["DisplayName"] == "" || r["ExpiresIn"].(float64) != 60 {
		t.Fatalf("session: %v", r)
	}
	parts := strings.Split(r["Token"].(string), ".")
	if len(parts) != 3 {
		t.Fatalf("token: %v", r["Token"])
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(parts[0] + "." + parts[1]))
	if base64.RawURLEncoding.EncodeToString(mac.Sum(nil)) != parts[2] {
		t.Fatal("token not signed with the chat secret")
	}
	raw, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var claims struct {
		Sub, Iss, Aud, Name string
		Exp, Iat            int64
	}
	if err := json.Unmarshal(raw, &claims); err != nil {
		t.Fatal(err)
	}
	if claims.Sub != "naif" || claims.Iss != "vaultdrive" || claims.Aud != "vaultdrive-chat" || claims.Exp-claims.Iat != 60 || claims.Name != r["DisplayName"] {
		t.Fatalf("claims: %+v", claims)
	}

	ann := &client{t: t, base: c.base}
	if status, res := ann.login("ann@acme.test", "password ann@acme.test"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	if r := ann.ok("POST", "/drive/v2/chat/session", nil); r["Localpart"] != "ann=40acme.test" {
		t.Fatalf("email name: %v", r)
	}

	if status, _ := (&client{t: t, base: c.base}).call("POST", "/drive/v2/chat/session", nil); status != 401 {
		t.Fatalf("signed out: %d", status)
	}
	// Without a secret, chat sign-in is off.
	alice, _ := twoUsers(t)
	if status, _ := alice.call("POST", "/drive/v2/chat/session", nil); status != 404 {
		t.Fatalf("no secret: %d", status)
	}
}

// A chat token is the chat account it names. A Drive account gets one only
// for the chat account that is its own: never the chat server's admin bot,
// never a name another account came under first, and never another
// person's through Unicode case folding.
func TestChatSessionOnlyForOwnChatAccount(t *testing.T) {
	c, st := newServerCfg(t, server.Config{ChatSecret: "s"})
	mk := func(name string) {
		t.Helper()
		if _, err := account.Create(st, account.Params{Name: name, Email: name, Password: []byte("password1"), MaxSpace: 1 << 20}); err != nil {
			t.Fatal(name, err)
		}
	}
	signIn := func(name string) *client {
		t.Helper()
		cl := &client{t: t, base: c.base}
		if status, res := cl.login(name, "password1"); status != 200 {
			t.Fatalf("login %s: %v", name, res)
		}
		return cl
	}
	const session = "/drive/v2/chat/session"

	// The bot: an account that signed up with an email address picks the
	// bot's name as its user name.
	mk("mallory@evil.test")
	mallory := signIn("mallory@evil.test")
	if r := mallory.ok("POST", session, nil); r["Localpart"] != "mallory=40evil.test" {
		t.Fatalf("mallory: %v", r)
	}
	mallory.ok("PUT", "/core/v4/settings/username", J{"Username": "VaultDrive"})
	if status, res := mallory.call("POST", session, nil); status != 409 || res["Token"] != nil {
		t.Fatalf("the bot's name: %d %v", status, res)
	}

	// Unicode: the Kelvin sign lower-cases to k, but this name is not
	// "bjork@acme.test", and does not get that chat account. (SQLite holds
	// the two to be different login names; Postgres, the same.)
	mk("frank@acme.test")
	mk("bjor\u212A@acme.test")
	if r := signIn("frank@acme.test").ok("POST", session, nil); r["Localpart"] != "frank=40acme.test" {
		t.Fatalf("frank: %v", r)
	}
	if r := signIn("bjor\u212A@acme.test").ok("POST", session, nil); r["Localpart"] != "bjor=e2=84=aa=40acme.test" {
		t.Fatalf("the Kelvin sign: %v", r)
	}

	// A freed login name: Olga's chat account stays hers after her account
	// is renamed, and whoever gets the name next is not let into it.
	mk("olga@acme.test")
	olga := signIn("olga@acme.test")
	olga.ok("POST", session, nil)
	if _, err := st.DB.Exec(`UPDATE users SET name='olga-left' WHERE name='olga@acme.test'`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`UPDATE users SET name='olga@acme.test' WHERE name='VaultDrive'`); err != nil {
		t.Fatal(err)
	}
	if status, res := mallory.call("POST", session, nil); status != 409 || res["Token"] != nil {
		t.Fatalf("a freed name: %d %v", status, res)
	}
	// Olga herself is not locked out: under her new name she has a new chat account.
	if r := olga.ok("POST", session, nil); r["Localpart"] != "olga-left" {
		t.Fatalf("olga, renamed: %v", r)
	}
}

// With the chat server's admin API set up, the bot is whoever the chat
// server says it is, whatever it is called; and when the chat server does
// not answer, nobody gets a token that might be the bot's.
func TestChatSessionNeverForTheBot(t *testing.T) {
	up := true
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !up {
			w.WriteHeader(503)
			return
		}
		if r.URL.Path == "/_matrix/client/v3/account/whoami" {
			json.NewEncoder(w).Encode(map[string]any{"user_id": "@drivebot:chat.test"})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{})
	}))
	defer hs.Close()
	c, st := newServerCfg(t, server.Config{ChatSecret: "s", ChatAdminURL: hs.URL, ChatAdminToken: "bot-token", ChatServerName: "chat.test"})
	for _, n := range []string{"DriveBot", "dana"} {
		if _, err := account.Create(st, account.Params{Name: n, Email: n + "@example.test", Password: []byte("password1"), MaxSpace: 1 << 20}); err != nil {
			t.Fatal(err)
		}
	}
	bot, dana := &client{t: t, base: c.base}, &client{t: t, base: c.base}
	bot.login("DriveBot", "password1")
	dana.login("dana", "password1")

	up = false
	if status, res := dana.call("POST", "/drive/v2/chat/session", nil); status != 502 || res["Token"] != nil {
		t.Fatalf("chat server down: %d %v", status, res)
	}
	up = true
	if status, res := bot.call("POST", "/drive/v2/chat/session", nil); status != 409 || res["Token"] != nil {
		t.Fatalf("the bot's name: %d %v", status, res)
	}
	if r := dana.ok("POST", "/drive/v2/chat/session", nil); r["Localpart"] != "dana" {
		t.Fatalf("dana: %v", r)
	}
}
