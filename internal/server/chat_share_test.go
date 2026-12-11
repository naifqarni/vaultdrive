package server_test

import (
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// Sharing a Drive file in Conversations: the room's chat accounts turn back
// into the Drive people the caller may share with (the confirmation names
// them), and posting the file in a room is audited.
func TestChatShareFromDrive(t *testing.T) {
	_, hs := newFakeSynapse(t)
	c, st := newServerCfg(t, server.Config{ChatSecret: "s", ChatAdminURL: hs.URL, ChatAdminToken: "bot-token", ChatServerName: "chat.test"})
	clients := map[string]*client{}
	for _, n := range []string{"alice", "bob", "carol", "dave", "Erin@Corp.test"} {
		if _, err := account.Create(st, account.Params{Name: n, Email: map[bool]string{true: n, false: n + "@example.test"}[n == "Erin@Corp.test"], Password: []byte("password1"), MaxSpace: 64 << 20}); err != nil {
			t.Fatal(err)
		}
		clients[n] = &client{t: t, base: c.base}
		if status, res := clients[n].login(n, "password1"); status != 200 {
			t.Fatalf("login %s: %v", n, res)
		}
	}
	alice := clients["alice"]
	tenant := func(name string) string {
		var id string
		if err := st.DB.QueryRow(`SELECT tenant_id FROM users WHERE name=?`, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	// Bob, Carol (suspended) and Erin are in Alice's organization; Dave is not.
	for _, n := range []string{"bob", "carol", "Erin@Corp.test"} {
		if _, err := st.DB.Exec(`UPDATE users SET tenant_id=? WHERE name=?`, tenant("alice"), n); err != nil {
			t.Fatal(err)
		}
	}
	st.DB.Exec(`UPDATE users SET suspended=1 WHERE name='carol'`)
	// A real organization (it has keys): its people reach no one outside it.
	if _, err := st.DB.Exec(`INSERT INTO organizations(id,name,created,private_key) VALUES(?,'Acme',1,'key')
		ON CONFLICT(id) DO UPDATE SET private_key='key'`, tenant("alice")); err != nil {
		t.Fatal(err)
	}

	res := alice.ok("POST", "/drive/v2/chat/recipients", J{"UserIDs": []string{
		"@bob:chat.test", "@bob:chat.test", "@alice:chat.test", "@carol:chat.test", "@dave:chat.test",
		"@erin=40corp.test:chat.test", "@bob:elsewhere.test", "@nobody:chat.test", "bob", "@bad=4:chat.test",
	}})
	recips := res["Recipients"].([]any)
	if len(recips) != 2 {
		t.Fatalf("recipients: %v", res)
	}
	if r := recips[0].(J); r["UserID"] != "@bob:chat.test" || r["Email"] != "bob@example.test" || r["Name"] != "bob" {
		t.Errorf("bob: %v", r)
	}
	if r := recips[1].(J); r["UserID"] != "@erin=40corp.test:chat.test" || r["Email"] != "Erin@Corp.test" {
		t.Errorf("erin: %v", r)
	}
	if u := res["Unknown"].([]any); len(u) != 7 {
		t.Errorf("unknown: %v", u)
	}
	if status, _ := alice.call("POST", "/drive/v2/chat/recipients", J{"UserIDs": make([]string, 201)}); status != 400 && status != 422 {
		t.Errorf("too many recipients: %d", status)
	}

	// Posting a file in a room: only one the caller can read, and audited.
	v, root := alice.bootstrap()
	file, _, _ := alice.smallFile(v, root, "plan.txt")
	path := "/drive/v2/chat/shares/" + v + "/" + file
	alice.ok("POST", path, J{"RoomID": "!room:chat.test", "Recipients": 2})
	var n int
	st.DB.QueryRow(`SELECT COUNT(*) FROM audit_events WHERE action='chat.file_share' AND target=?`, "volumeID="+v+",linkID="+file).Scan(&n)
	if n != 1 {
		t.Errorf("audit events: %d", n)
	}
	dave := clients["dave"]
	dave.bootstrap()
	if status, _ := dave.call("POST", path, J{"RoomID": "!room:chat.test", "Recipients": 1}); status != 422 {
		t.Errorf("dave posted alice's file: %d", status)
	}
	if status, _ := alice.call("POST", path, J{"RoomID": "room", "Recipients": 1}); status != 400 && status != 422 {
		t.Errorf("bad room id: %d", status)
	}

	// Without chat set up, the routes are off.
	off, st2 := newServer(t)
	if _, err := account.Create(st2, account.Params{Name: "zed", Email: "zed@example.test", Password: []byte("password1"), MaxSpace: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	off.login("zed", "password1")
	if status, _ := off.call("POST", "/drive/v2/chat/recipients", J{"UserIDs": []string{}}); status != 404 {
		t.Errorf("chat off: %d", status)
	}
	if status, _ := off.call("POST", "/drive/v2/chat/shares/v/l", J{"RoomID": "!r:x", "Recipients": 0}); status != 404 {
		t.Errorf("chat off: %d", status)
	}
}
