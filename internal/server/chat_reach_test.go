package server_test

import (
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// POST /chat/v1/reach: the chat server asks whether one chat account
// may invite another. Only people Drive lets share with each other may: the
// same organization, a linked one, or two people in no real organization.
func TestChatReach(t *testing.T) {
	const secret = "chat-test-secret"
	c, st := newServerCfg(t, server.Config{ChatSecret: secret, ChatServerName: "chat.test"})
	ids := map[string]string{}
	for _, n := range []string{"alice", "bob", "carol", "dave", "erin", "frank", "Gina@acme.test", "heidi"} {
		id, err := account.Create(st, account.Params{Name: n, Email: n + "@example.test", Password: []byte("password " + n), MaxSpace: 1 << 20})
		if err != nil {
			t.Fatal(err)
		}
		ids[n] = id
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := st.DB.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	// Acme: Alice, Bob, Gina, and Frank who is suspended. Initech: Carol.
	// Globex, linked with Acme: Heidi. Dave and Erin are on their own.
	for _, o := range []string{"acme", "initech", "globex"} {
		exec(`INSERT INTO organizations(id,name,created,private_key) VALUES(?,?,1,'key')`, "org-"+o, o)
	}
	for n, o := range map[string]string{"alice": "acme", "bob": "acme", "frank": "acme", "Gina@acme.test": "acme", "carol": "initech", "heidi": "globex"} {
		exec(`INSERT INTO org_members(id,org_id,user_id,role,private,state,owner,created) VALUES(?,?,?,1,1,1,0,1)`, "m-"+n, "org-"+o, ids[n])
		exec(`UPDATE users SET tenant_id=? WHERE id=?`, "org-"+o, ids[n])
	}
	exec(`UPDATE users SET suspended=1 WHERE id=?`, ids["frank"])
	exec(`INSERT INTO org_links(id,org_a,org_b,state,created) VALUES('l1','org-acme','org-globex',2,1)`)

	auth := map[string]string{"Authorization": "Bearer " + server.ChatReachToken(secret)}
	id := func(local string) string { return "@" + local + ":chat.test" }
	chat := &client{t: t, base: c.base}
	allowed := func(from, to string) bool {
		t.Helper()
		status, _, res, raw := chat.callJSON("POST", "/chat/v1/reach", J{"From": from, "To": to}, auth)
		if status != 200 {
			t.Fatalf("%s -> %s: %d %s", from, to, status, raw)
		}
		ok, isBool := res["Allowed"].(bool)
		if !isBool {
			t.Fatalf("%s -> %s: %s", from, to, raw)
		}
		return ok
	}
	for _, tc := range []struct {
		from, to string
		want     bool
		why      string
	}{
		{id("alice"), id("bob"), true, "the same organization"},
		{id("bob"), id("alice"), true, "the same organization, the other way"},
		{id("alice"), id("gina=40acme.test"), true, "a colleague whose name is an address"},
		{id("alice"), id("alice"), true, "oneself"},
		{id("alice"), id("heidi"), true, "a linked organization"},
		{id("heidi"), id("bob"), true, "a linked organization, the other way"},
		{id("dave"), id("erin"), true, "two people in no organization"},
		{id("alice"), id("carol"), false, "another organization"},
		{id("carol"), id("alice"), false, "another organization, the other way"},
		{id("carol"), id("heidi"), false, "an organization linked to someone else's"},
		{id("alice"), id("dave"), false, "from an organization to someone outside"},
		{id("dave"), id("alice"), false, "from outside into an organization"},
		{id("alice"), id("frank"), false, "a suspended colleague"},
		{id("frank"), id("alice"), false, "from a suspended account"},
		{id("alice"), id("nobody"), false, "nobody on Drive"},
		{id("alice"), id("vaultdrive"), false, "the chat server's own account is not a person"},
		{id("alice"), "@bob:elsewhere.test", false, "another chat server"},
		{id("alice"), id("gina@acme.test"), false, "not the chat account Drive signs her in to"},
		{id("alice"), id("bob="), false, "a broken chat ID"},
		{id("alice"), "bob", false, "not a chat ID"},
	} {
		if got := allowed(tc.from, tc.to); got != tc.want {
			t.Errorf("%s -> %s (%s): allowed %v, want %v", tc.from, tc.to, tc.why, got, tc.want)
		}
	}
	// The organizations' sharing policies hold in chat as for a Drive
	// invitation: "internal only" on either side keeps linked organizations
	// apart, both ways.
	for _, o := range []string{"org-acme", "org-globex"} {
		exec(`UPDATE organizations SET external_sharing=2 WHERE id=?`, o)
		if allowed(id("alice"), id("heidi")) || allowed(id("heidi"), id("alice")) {
			t.Errorf("%s is internal only, and its people reach a linked organization in chat", o)
		}
		if !allowed(id("alice"), id("bob")) {
			t.Errorf("%s internal only: colleagues no longer reach each other", o)
		}
		exec(`UPDATE organizations SET external_sharing=0 WHERE id=?`, o)
	}
	if !allowed(id("alice"), id("heidi")) {
		t.Error("linked organizations, policies back: not reachable")
	}

	// A member their organization disabled reaches nobody and is reached by nobody.
	exec(`UPDATE org_members SET state=0 WHERE user_id=?`, ids["bob"])
	if allowed(id("alice"), id("bob")) || allowed(id("bob"), id("alice")) {
		t.Error("a disabled member is reachable in chat")
	}
	exec(`UPDATE org_members SET state=1 WHERE user_id=?`, ids["bob"])

	// A guest of Acme is only what was shared with them: not reachable in chat.
	exec(`UPDATE users SET guest_of='org-acme', tenant_id='org-acme' WHERE id=?`, ids["erin"])
	if allowed(id("alice"), id("erin")) || allowed(id("erin"), id("alice")) {
		t.Error("a guest is reachable in chat")
	}

	// Only the chat server may ask: not a stranger, not a signed-in person,
	// not the secret itself.
	body := J{"From": id("alice"), "To": id("bob")}
	for name, h := range map[string]map[string]string{
		"no token":         nil,
		"a wrong token":    {"Authorization": "Bearer " + server.ChatReachToken("another secret")},
		"the chat secret":  {"Authorization": "Bearer " + secret},
		"not a bearer one": {"Authorization": server.ChatReachToken(secret)},
	} {
		if status, _, _, raw := chat.callJSON("POST", "/chat/v1/reach", body, h); status != 401 {
			t.Errorf("%s: %d %s, want 401", name, status, raw)
		}
	}
	alice := &client{t: t, base: c.base}
	if status, res := alice.login("alice", "password alice"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	if status, _ := alice.call("POST", "/chat/v1/reach", body); status != 401 {
		t.Errorf("a signed-in person: %d, want 401", status)
	}
	for name, b := range map[string]J{"nothing": {}, "no To": {"From": id("alice")}} {
		if status, _, _, raw := chat.callJSON("POST", "/chat/v1/reach", b, auth); status != 422 {
			t.Errorf("%s: %d %s, want 422", name, status, raw)
		}
	}

	// Without chat set up there is nothing to ask.
	off, _ := newServerCfg(t, server.Config{})
	if status, _, _, _ := (&client{t: t, base: off.base}).callJSON("POST", "/chat/v1/reach", body, auth); status != 404 {
		t.Errorf("chat off: %d, want 404", status)
	}
}
