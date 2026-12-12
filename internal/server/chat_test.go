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

const (
	chatPath = "/drive/v2/chat/recovery"
	chatBlob = "-----BEGIN PGP MESSAGE-----\n\nwcBMA0x...\n-----END PGP MESSAGE-----\n"
)

// GET/PUT/DELETE /drive/v2/chat/recovery: each user's chat recovery key,
// encrypted to their own key, kept as is and only for them.
func TestChatRecovery(t *testing.T) {
	alice, bob := twoUsers(t)
	path, blob := chatPath, chatBlob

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
	// The same key, encrypted anew, replaces the message.
	reBlob := strings.Replace(blob, "wcBMA0x", "wcBMA0y", 1)
	alice.ok("PUT", path, J{"KeyID": "Kq9xN2", "Blob": reBlob})
	if got := alice.ok("GET", path, nil)["Recovery"].(J); got["Blob"] != reBlob {
		t.Fatalf("re-encrypted: %v", got)
	}
	// Someone else's is their own.
	if r := bob.ok("GET", path, nil); r["Recovery"] != nil {
		t.Fatalf("bob sees: %v", r)
	}

	for name, body := range map[string]J{
		"no key ID":       {"Blob": blob},
		"long key ID":     {"KeyID": strings.Repeat("k", 256), "Blob": blob},
		"newline in ID":   {"KeyID": "a\nb", "Blob": blob},
		"bare key":        {"KeyID": "k", "Blob": "EsTc LW2K PGiF"},
		"too big":         {"KeyID": "k", "Blob": "-----BEGIN PGP MESSAGE-----\n" + strings.Repeat("A", 17<<10)},
		"newline replace": {"KeyID": "k", "Blob": blob, "ReplaceKeyID": "a\nb"},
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

// A kept key is never replaced by another one by accident: a browser that
// read an error as "no key yet" and made a new one would otherwise cut the
// person off from every message encrypted before. Another key goes in only
// when the client names the key kept now.
func TestChatRecoveryNoSilentReplace(t *testing.T) {
	alice, _ := twoUsers(t)
	alice.ok("PUT", chatPath, J{"KeyID": "first", "Blob": chatBlob})

	if status, res := alice.call("PUT", chatPath, J{"KeyID": "second", "Blob": chatBlob}); status != 409 || res["Code"] != 2500.0 {
		t.Fatalf("replace without naming the kept key: %d %v", status, res)
	}
	if status, _ := alice.call("PUT", chatPath, J{"KeyID": "second", "Blob": chatBlob, "ReplaceKeyID": "stale"}); status != 409 {
		t.Fatalf("replace naming a key that isn't kept: %d", status)
	}
	if got := alice.ok("GET", chatPath, nil)["Recovery"].(J); got["KeyID"] != "first" {
		t.Fatalf("kept key changed: %v", got)
	}
	alice.ok("PUT", chatPath, J{"KeyID": "second", "Blob": chatBlob, "ReplaceKeyID": "first"})
	if got := alice.ok("GET", chatPath, nil)["Recovery"].(J); got["KeyID"] != "second" {
		t.Fatalf("deliberate replace: %v", got)
	}
}

// An organization admin who signs in as a member whose keys the
// organization manages ("access account") can unlock that member's keys,
// so the member's chat recovery key must stay out of reach of that session
// and of every session forked from it, or the admin could read their chats.
// The same sessions get no chat sign-in token (POST /drive/v2/chat/session),
// or the admin could sign in to chat as the member and be sent new keys.
func TestChatRecoveryNotForAdminSessions(t *testing.T) {
	alice, bob := orgWithManagedMember(t)
	bob.ok("PUT", chatPath, J{"KeyID": "bobs", "Blob": chatBlob})

	sess := alice.ok("POST", "/core/v4/members/"+bob.memberID+"/auth", J{})
	asBob := alice.as(sess["UID"].(string), sess["AccessToken"].(string))
	if u := asBob.ok("GET", "/core/v4/users", nil)["User"].(J); u["ID"] != bob.userID {
		t.Fatalf("admin session is not bob's: %v", u)
	}
	refusedAll := func(name string, c *client) {
		t.Helper()
		for _, req := range []struct {
			method string
			body   any
		}{
			{"GET", nil},
			{"PUT", J{"KeyID": "admins", "Blob": chatBlob, "ReplaceKeyID": "bobs"}},
			{"DELETE", nil},
		} {
			if status, res := c.call(req.method, chatPath, req.body); status != 403 || res["Code"] != 2011.0 {
				t.Errorf("%s: %s: %d %v, want 403", name, req.method, status, res)
			}
		}
		if status, res := c.call("POST", "/drive/v2/chat/session", nil); status != 403 || res["Code"] != 2011.0 {
			t.Errorf("%s: chat session: %d %v, want 403", name, status, res)
		}
	}
	refusedAll("admin as member", asBob)

	// Forks of the admin's session, tied to it or independent, and a fork
	// of a fork, are the admin's too.
	anon := alice.as("", "")
	fork := func(parent *client, independent int) *client {
		t.Helper()
		sel := parent.ok("POST", "/auth/v4/sessions/forks", J{"Payload": "", "ChildClientID": "web-drive", "Independent": independent})["Selector"].(string)
		pulled := anon.ok("GET", "/auth/v4/sessions/forks/"+sel, nil)
		return alice.as(pulled["UID"].(string), pulled["AccessToken"].(string))
	}
	child := fork(asBob, 0)
	refusedAll("fork of the admin's session", child)
	loose := fork(asBob, 1)
	refusedAll("independent fork of the admin's session", loose)
	refusedAll("fork of a fork", fork(loose, 1))

	// The device flow (a code typed into another device) carries it too.
	start := anon.ok("GET", "/auth/v4/sessions/forks", nil)
	asBob.ok("POST", "/auth/v4/sessions/forks", J{"Payload": "", "ChildClientID": "cli", "Independent": 1, "UserCode": start["UserCode"]})
	pulled := anon.ok("GET", "/auth/v4/sessions/forks/"+start["Selector"].(string), nil)
	refusedAll("device fork of the admin's session", alice.as(pulled["UID"].(string), pulled["AccessToken"].(string)))

	// Bob's own sessions, and his own forks, still reach it, unchanged.
	if got := bob.ok("GET", chatPath, nil)["Recovery"].(J); got["KeyID"] != "bobs" {
		t.Fatalf("bob's key after the admin's tries: %v", got)
	}
	if got := fork(bob.client, 1).ok("GET", chatPath, nil)["Recovery"].(J); got["KeyID"] != "bobs" {
		t.Fatalf("bob's own fork: %v", got)
	}
	if tok, _ := bob.ok("POST", "/drive/v2/chat/session", nil)["Token"].(string); tok == "" {
		t.Fatal("bob's own session got no chat token")
	}
}

// GET /drive/v2/chat/config: Drive frames chat only from the configured
// origin; nothing is derived from the host Drive is reached at.
func TestChatConfig(t *testing.T) {
	alice, _ := newAliceWith(t, server.Config{})
	if got := alice.ok("GET", "/drive/v2/chat/config", nil); got["ChatURL"] != nil {
		t.Fatalf("no chat configured: %v", got)
	}
	// A custom domain in the Host header changes nothing.
	alice.host = "files.customer.example"
	if got := alice.ok("GET", "/drive/v2/chat/config", nil); got["ChatURL"] != nil {
		t.Fatalf("custom domain: %v", got)
	}

	alice, _ = newAliceWith(t, server.Config{ChatURL: "https://Chat.Example.com/"})
	alice.host = "files.customer.example"
	if got := alice.ok("GET", "/drive/v2/chat/config", nil); got["ChatURL"] != "https://chat.example.com" {
		t.Fatalf("configured chat: %v", got)
	}
	if status, _ := (&client{t: t, base: alice.base}).call("GET", "/drive/v2/chat/config", nil); status != 401 {
		t.Fatalf("signed out: %d", status)
	}
}

func TestChatOrigin(t *testing.T) {
	for raw, want := range map[string]string{
		"":                              "",
		"https://chat.example.com":      "https://chat.example.com",
		"https://chat.example.com/":     "https://chat.example.com",
		"https://CHAT.example.com:8443": "https://chat.example.com:8443",
		"http://localhost:8081":         "http://localhost:8081",
		"http://127.0.0.1:8081":         "http://127.0.0.1:8081",
	} {
		if got, err := server.ChatOrigin(raw); err != nil || got != want {
			t.Errorf("%q: %q %v, want %q", raw, got, err, want)
		}
	}
	for _, raw := range []string{
		"chat.example.com",
		"http://chat.example.com",
		"https://chat.example.com/element",
		"https://chat.example.com?x=1",
		"https://chat.example.com#x",
		"https://user@chat.example.com",
		"javascript:alert(1)",
		"https://",
		"*",
	} {
		if got, err := server.ChatOrigin(raw); err == nil {
			t.Errorf("%q accepted as %q", raw, got)
		}
	}
}

type orgMember struct {
	*client
	memberID, userID string
}

// orgWithManagedMember is alice, an organization admin, and bob, a user she
// made whose keys the organization manages, signed in with his password.
func orgWithManagedMember(t *testing.T) (alice *client, bob orgMember) {
	t.Helper()
	alice = newOrgAdmin(t, server.Config{ChatSecret: "chat-test-secret"})
	alice.ok("PUT", "/core/v4/organizations/name", J{"Name": "Team"})
	dom := alice.ok("GET", "/domains", nil)["Domains"].([]any)[0].(J)["DomainName"].(string)
	m := alice.ok("POST", "/core/v4/members", J{"Name": "Bob", "Private": 0, "MaxSpace": 1 << 20, "Auth": verifierFor(t, alice, "bob password")})["Member"].(J)
	alice.ok("POST", "/core/v4/members/"+m["ID"].(string)+"/addresses", J{"Local": "bob", "Domain": dom})
	bob = orgMember{client: alice.as("", ""), memberID: m["ID"].(string)}
	if status, res := bob.login("bob@"+dom, "bob password"); status != 200 {
		t.Fatalf("bob login: %d %v", status, res)
	}
	bob.userID = bob.ok("GET", "/core/v4/users", nil)["User"].(J)["ID"].(string)
	return alice, bob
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
