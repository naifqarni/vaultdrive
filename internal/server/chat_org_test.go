package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// fakeSynapse keeps just enough of Synapse's client and admin API for the
// organization sync: rooms, members and accounts.
type fakeSynapse struct {
	mu      sync.Mutex
	users   map[string]string          // user ID -> display name
	rooms   map[string]map[string]bool // room ID -> joined members
	spaces  map[string]bool
	names   map[string]string
	created int
	// What the admin API was told about accounts and rooms.
	locked      map[string]bool
	deactivated map[string]bool
	removed     map[string]bool
	down        bool // set by tests: the chat server answers 503
}

func newFakeSynapse(t *testing.T) (*fakeSynapse, *httptest.Server) {
	f := &fakeSynapse{users: map[string]string{}, rooms: map[string]map[string]bool{}, spaces: map[string]bool{}, names: map[string]string{},
		locked: map[string]bool{}, deactivated: map[string]bool{}, removed: map[string]bool{}}
	const bot = "@vaultdrive:chat.test"
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.down {
			w.WriteHeader(503)
			return
		}
		if r.Header.Get("Authorization") != "Bearer bot-token" {
			w.WriteHeader(401)
			return
		}
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		reply := func(v any) { json.NewEncoder(w).Encode(v) }
		p, _ := url.PathUnescape(r.URL.EscapedPath())
		switch {
		case p == "/_matrix/client/v3/account/whoami":
			reply(map[string]any{"user_id": bot})
		case p == "/_matrix/client/v3/createRoom":
			f.created++
			id := "!r" + string(rune('0'+f.created)) + ":chat.test"
			f.rooms[id] = map[string]bool{bot: true}
			f.names[id], _ = body["name"].(string)
			if cc, _ := body["creation_content"].(map[string]any); cc["type"] == "m.space" {
				f.spaces[id] = true
			}
			reply(map[string]any{"room_id": id})
		case strings.HasPrefix(p, "/_matrix/client/v3/rooms/") && strings.Contains(p, "/state/m.space.child/"):
			reply(map[string]any{})
		case strings.HasPrefix(p, "/_matrix/client/v3/rooms/") && strings.HasSuffix(p, "/kick"):
			room := strings.TrimSuffix(strings.TrimPrefix(p, "/_matrix/client/v3/rooms/"), "/kick")
			delete(f.rooms[room], body["user_id"].(string))
			reply(map[string]any{})
		case p == "/_synapse/admin/v2/users" && r.Method == "GET":
			// Every account that is not deactivated, the locked ones too when
			// asked for, two to a page.
			q := r.URL.Query()
			if q.Get("deactivated") != "false" || q.Get("locked") != "true" {
				t.Errorf("fake synapse: accounts listed with %s", r.URL.RawQuery)
			}
			ids := []string{bot}
			for id := range f.users {
				if !f.deactivated[id] {
					ids = append(ids, id)
				}
			}
			sort.Strings(ids)
			from, _ := strconv.Atoi(q.Get("from"))
			out := map[string]any{"total": len(ids)}
			var page []map[string]any
			for i := from; i < len(ids) && i < from+2; i++ {
				page = append(page, map[string]any{"name": ids[i], "admin": ids[i] == bot, "locked": f.locked[ids[i]], "deactivated": false})
			}
			out["users"] = page
			if from+2 < len(ids) {
				out["next_token"] = strconv.Itoa(from + 2)
			}
			reply(out)
		case strings.HasPrefix(p, "/_synapse/admin/v2/users/"):
			id := strings.TrimPrefix(p, "/_synapse/admin/v2/users/")
			if r.Method == "PUT" {
				if name, ok := body["displayname"].(string); ok {
					f.users[id] = name
				}
				if l, ok := body["locked"].(bool); ok {
					f.locked[id] = l
				}
				w.WriteHeader(201)
				reply(map[string]any{})
			} else if _, ok := f.users[id]; ok {
				reply(map[string]any{"name": id})
			} else {
				w.WriteHeader(404)
				reply(map[string]any{"errcode": "M_NOT_FOUND"})
			}
		case strings.HasPrefix(p, "/_synapse/admin/v1/deactivate/"):
			id := strings.TrimPrefix(p, "/_synapse/admin/v1/deactivate/")
			f.deactivated[id] = true
			for _, ms := range f.rooms {
				delete(ms, id)
			}
			reply(map[string]any{"id_server_unbind_result": "success"})
		case r.Method == "DELETE" && strings.HasPrefix(p, "/_synapse/admin/v2/rooms/"):
			room := strings.TrimPrefix(p, "/_synapse/admin/v2/rooms/")
			if body["block"] != true || body["purge"] != true {
				t.Errorf("fake synapse: room %s removed without block and purge: %v", room, body)
			}
			f.removed[room] = true
			delete(f.rooms, room)
			reply(map[string]any{"delete_id": "d1"})
		case strings.HasPrefix(p, "/_synapse/admin/v1/rooms/") && strings.HasSuffix(p, "/members"):
			room := strings.TrimSuffix(strings.TrimPrefix(p, "/_synapse/admin/v1/rooms/"), "/members")
			var ms []string
			for m := range f.rooms[room] {
				ms = append(ms, m)
			}
			reply(map[string]any{"members": ms})
		case strings.HasPrefix(p, "/_synapse/admin/v1/join/"):
			room := strings.TrimPrefix(p, "/_synapse/admin/v1/join/")
			f.rooms[room][body["user_id"].(string)] = true
			reply(map[string]any{"room_id": room})
		default:
			t.Errorf("fake synapse: unexpected %s %s", r.Method, p)
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(hs.Close)
	return f, hs
}

func (f *fakeSynapse) members(room string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var ms []string
	for m := range f.rooms[room] {
		ms = append(ms, m)
	}
	sort.Strings(ms)
	return strings.Join(ms, " ")
}

// Signing in to chat puts the organization on the chat server: its space and
// #general, an account for every enabled member, joined to both, and nobody
// from outside it.
func TestChatOrganizationSync(t *testing.T) {
	f, hs := newFakeSynapse(t)
	c, st := newServerCfg(t, server.Config{ChatSecret: "s", ChatAdminURL: hs.URL, ChatAdminToken: "bot-token", ChatServerName: "chat.test"})
	ids := map[string]string{}
	for _, n := range []string{"alice", "bob", "carol", "dave", "erin"} {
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
	// Acme: Alice, Bob, Carol (disabled), Erin (suspended). Dave is on his own.
	exec(`INSERT INTO organizations(id,name,created) VALUES('org-acme','Acme',1)`)
	for i, m := range []struct {
		name  string
		state int
	}{{"alice", 1}, {"bob", 1}, {"carol", 0}, {"erin", 1}} {
		exec(`INSERT INTO org_members(id,org_id,user_id,role,private,state,owner,created) VALUES(?,?,?,1,1,?,0,?)`,
			"m-"+m.name, "org-acme", ids[m.name], m.state, 100+i)
	}
	exec(`UPDATE users SET suspended=1 WHERE id=?`, ids["erin"])

	alice := &client{t: t, base: c.base}
	if status, res := alice.login("alice", "password alice"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	alice.ok("POST", "/drive/v2/chat/session", nil)
	var space, room string
	for i := 0; i < 100 && room == ""; i++ {
		time.Sleep(20 * time.Millisecond)
		st.DB.QueryRow(`SELECT space_id, room_id FROM chat_orgs WHERE org_id='org-acme' AND synced>0`).Scan(&space, &room)
	}
	if room == "" {
		t.Fatal("the organization was not synced")
	}
	want := "@alice:chat.test @bob:chat.test @vaultdrive:chat.test"
	if got := f.members(space); got != want {
		t.Errorf("space members: %s, want %s", got, want)
	}
	if got := f.members(room); got != want {
		t.Errorf("#general members: %s, want %s", got, want)
	}
	f.mu.Lock()
	if !f.spaces[space] || f.names[space] != "Acme" || f.names[room] != "general" || len(f.users) != 2 {
		t.Errorf("rooms or accounts: spaces %v names %v users %v", f.spaces, f.names, f.users)
	}
	f.mu.Unlock()

	// Bob leaves: the next sync takes him out.
	exec(`UPDATE org_members SET state=0 WHERE user_id=?`, ids["bob"])
	exec(`UPDATE chat_orgs SET synced=0`)
	alice.ok("POST", "/drive/v2/chat/session", nil)
	for i := 0; i < 100 && f.members(room) != "@alice:chat.test @vaultdrive:chat.test"; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if got := f.members(room); got != "@alice:chat.test @vaultdrive:chat.test" {
		t.Errorf("after bob left: %s", got)
	}

	// Contacts can start a chat with Alice's organization (Bob has left: not
	// any more), and with a personal contact who has a Drive account; nobody else.
	if status, _ := alice.call("POST", "/drive/v2/chat/people", J{"Email": "bob@example.test"}); status != 422 {
		t.Errorf("bob after leaving: %d", status)
	}
	exec(`UPDATE org_members SET state=1 WHERE user_id=?`, ids["bob"])
	exec(`INSERT INTO address_settings(address_id,display_name,signature) SELECT id,'Bob, the Builder','' FROM addresses WHERE user_id=?`, ids["bob"])
	if r := alice.ok("POST", "/drive/v2/chat/people", J{"Email": "BOB@example.test"}); r["UserID"] != "@bob:chat.test" || r["Name"] != "Bob, the Builder" {
		t.Errorf("bob: %v", r)
	}
	f.mu.Lock()
	if f.users["@bob:chat.test"] != "Bob, the Builder" {
		t.Errorf("bob's chat name: %q", f.users["@bob:chat.test"])
	}
	f.mu.Unlock()
	for _, email := range []string{"dave@example.test", "alice@example.test", "nobody@example.test", "erin@example.test"} {
		if status, _ := alice.call("POST", "/drive/v2/chat/people", J{"Email": email}); status != 422 {
			t.Errorf("%s: %d, want 422", email, status)
		}
	}
	exec(`INSERT INTO contact_emails(id,contact_id,user_id,name,email,ord) VALUES('ce1','c1',?,'Dave','dave@example.test',0)`, ids["alice"])
	if r := alice.ok("POST", "/drive/v2/chat/people", J{"Email": "dave@example.test"}); r["UserID"] != "@dave:chat.test" {
		t.Errorf("dave as a contact: %v", r)
	}
	f.mu.Lock()
	delete(f.users, "@dave:chat.test")
	f.mu.Unlock()
	// A personal contact reaches no further than a Drive invitation: once
	// Dave belongs to a real organization that is not linked to Alice's, his
	// address in her Contacts finds nobody and makes no chat account.
	var daveTenant string
	if err := st.DB.QueryRow(`SELECT tenant_id FROM users WHERE id=?`, ids["dave"]).Scan(&daveTenant); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO organizations(id,name,created,private_key) VALUES(?,'Initech',1,'key')
		ON CONFLICT(id) DO UPDATE SET private_key='key'`, daveTenant)
	if status, res := alice.call("POST", "/drive/v2/chat/people", J{"Email": "dave@example.test"}); status != 422 || res["Code"] != 2501.0 {
		t.Errorf("dave in another organization: %d %v, want 422", status, res)
	}
	f.mu.Lock()
	if _, ok := f.users["@dave:chat.test"]; ok {
		t.Error("a chat account was made for someone of another organization")
	}
	f.mu.Unlock()
	exec(`UPDATE organizations SET private_key=NULL WHERE id=?`, daveTenant)

	// Dave, in no organization, signs in without any of it.
	dave := &client{t: t, base: c.base}
	if status, res := dave.login("dave", "password dave"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	dave.ok("POST", "/drive/v2/chat/session", nil)
	time.Sleep(100 * time.Millisecond)
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.users["@dave:chat.test"]; ok || f.created != 2 {
		t.Errorf("dave got chat rooms or an account: %v, %d rooms", f.users, f.created)
	}
}

// While the chat server fails, a burst of chat sign-ins tries the
// organization sync once, not once per sign-in: the failure holds the next
// try back for a minute.
func TestChatOrganizationSyncFailureBackoff(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The chat server says who its bot is (chat sign-in needs that),
		// then fails the first step of the sync: making the rooms.
		if r.URL.Path == "/_matrix/client/v3/account/whoami" {
			w.Write([]byte(`{"user_id":"@vaultdrive:chat.test"}`))
			return
		}
		mu.Lock()
		calls++
		mu.Unlock()
		time.Sleep(50 * time.Millisecond)
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(hs.Close)
	c, st := newServerCfg(t, server.Config{ChatSecret: "s", ChatAdminURL: hs.URL, ChatAdminToken: "bot-token", ChatServerName: "chat.test"})
	id, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("password alice"), MaxSpace: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`INSERT INTO organizations(id,name,created) VALUES('org-acme','Acme',1)`,
		`INSERT INTO org_members(id,org_id,user_id,role,private,state,owner,created) VALUES('m-alice','org-acme',?,1,1,1,0,100)`} {
		args := []any{}
		if strings.Contains(q, "?") {
			args = append(args, id)
		}
		if _, err := st.DB.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	alice := &client{t: t, base: c.base}
	if status, res := alice.login("alice", "password alice"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			alice.ok("POST", "/drive/v2/chat/session", nil)
		}()
	}
	wg.Wait()
	time.Sleep(500 * time.Millisecond)
	alice.ok("POST", "/drive/v2/chat/session", nil)
	time.Sleep(200 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if calls != 1 {
		t.Errorf("sync tried %d times, want 1", calls)
	}
}

// People and organizations that leave Drive leave chat too, without waiting
// for anyone to sign in: a suspended or disabled person's chat account is
// locked (and unlocked when they are back), a deleted one's is deactivated,
// a member who left is out of the organization's rooms, and a deleted
// organization's rooms are removed.
func TestChatLeavers(t *testing.T) {
	f, hs := newFakeSynapse(t)
	dir := t.TempDir()
	st := openTestStore(t, dir)
	srv, err := server.New(testConfig(t, server.Config{DataDir: dir, ChatSecret: "s", ChatAdminURL: hs.URL, ChatAdminToken: "bot-token", ChatServerName: "chat.test"}), st)
	if err != nil {
		t.Fatal(err)
	}
	web := httptest.NewServer(srv)
	t.Cleanup(web.Close)
	ids := map[string]string{}
	for _, n := range []string{"alice", "bob", "carol", "dave"} {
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
	exec(`INSERT INTO organizations(id,name,created) VALUES('org-acme','Acme',1)`)
	for i, n := range []string{"alice", "bob", "carol", "dave"} {
		exec(`INSERT INTO org_members(id,org_id,user_id,role,private,state,owner,created) VALUES(?,?,?,1,1,1,0,?)`, "m-"+n, "org-acme", ids[n], 100+i)
	}
	signIn := func(n string) *client {
		t.Helper()
		cl := &client{t: t, base: web.URL}
		if status, res := cl.login(n, "password "+n); status != 200 {
			t.Fatalf("login %s: %v", n, res)
		}
		return cl
	}
	reconcile := func() {
		t.Helper()
		if err := srv.ChatReconcile(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	alice, carol := signIn("alice"), signIn("carol")
	alice.ok("POST", "/drive/v2/chat/session", nil)
	var space, room string
	for i := 0; i < 100 && room == ""; i++ {
		time.Sleep(20 * time.Millisecond)
		st.DB.QueryRow(`SELECT space_id, room_id FROM chat_orgs WHERE org_id='org-acme' AND synced>0`).Scan(&space, &room)
	}
	if room == "" {
		t.Fatal("the organization was not synced")
	}
	everyone := "@alice:chat.test @bob:chat.test @carol:chat.test @dave:chat.test @vaultdrive:chat.test"
	if got := f.members(room); got != everyone {
		t.Fatalf("#general: %s", got)
	}
	// Nothing has changed: nothing is asked of the chat server.
	reconcile()
	f.mu.Lock()
	if len(f.locked)+len(f.deactivated)+len(f.removed) != 0 {
		t.Fatalf("in step, yet: locked %v deactivated %v removed %v", f.locked, f.deactivated, f.removed)
	}
	f.mu.Unlock()

	// Bob is suspended: locked, and out of the rooms. Carol is disabled by
	// the organization: the same, and Drive gives her no chat token.
	exec(`UPDATE users SET suspended=1 WHERE id=?`, ids["bob"])
	exec(`UPDATE org_members SET state=0 WHERE user_id=?`, ids["carol"])
	reconcile()
	f.mu.Lock()
	if !f.locked["@bob:chat.test"] || !f.locked["@carol:chat.test"] || f.locked["@alice:chat.test"] || len(f.deactivated) != 0 {
		t.Errorf("after suspending: locked %v deactivated %v", f.locked, f.deactivated)
	}
	f.mu.Unlock()
	if got := f.members(room); got != "@alice:chat.test @dave:chat.test @vaultdrive:chat.test" {
		t.Errorf("#general after suspending: %s", got)
	}
	if got := f.members(space); got != "@alice:chat.test @dave:chat.test @vaultdrive:chat.test" {
		t.Errorf("space after suspending: %s", got)
	}
	// A disabled member's every request is refused (errMemberDisabled, 422),
	// before the chat route's own check (403).
	if status, res := carol.call("POST", "/drive/v2/chat/session", nil); (status != 403 && status != 422) || res["Token"] != nil {
		t.Errorf("a disabled member's chat token: %d %v", status, res)
	}

	// Back again: unlocked and back in the rooms.
	exec(`UPDATE users SET suspended=0 WHERE id=?`, ids["bob"])
	exec(`UPDATE org_members SET state=1 WHERE user_id=?`, ids["carol"])
	reconcile()
	f.mu.Lock()
	if f.locked["@bob:chat.test"] || f.locked["@carol:chat.test"] {
		t.Errorf("after coming back: locked %v", f.locked)
	}
	f.mu.Unlock()
	if got := f.members(room); got != everyone {
		t.Errorf("#general after coming back: %s", got)
	}
	carol.ok("POST", "/drive/v2/chat/session", nil)

	// Someone who had a chat account before Drive kept chat names, and was
	// suspended meanwhile, is found when the server starts.
	if _, err := st.DB.Exec(`DELETE FROM chat_names WHERE localpart='bob'`); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE users SET suspended=1 WHERE id=?`, ids["bob"])
	srv2, err := server.New(testConfig(t, server.Config{DataDir: dir, ChatSecret: "s", ChatAdminURL: hs.URL, ChatAdminToken: "bot-token", ChatServerName: "chat.test"}), st)
	if err != nil {
		t.Fatal(err)
	}
	if err := srv2.ChatReconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	if !f.locked["@bob:chat.test"] {
		t.Error("bob, suspended with no chat name on record, was not locked")
	}
	f.mu.Unlock()
	exec(`UPDATE users SET suspended=0 WHERE id=?`, ids["bob"])
	reconcile()

	// A login name that only looks deleted is a person like any other.
	if _, err := account.Create(st, account.Params{Name: "deleted-foo", Email: "foo@example.test", Password: []byte("password deleted-foo"), MaxSpace: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	signIn("deleted-foo").ok("POST", "/drive/v2/chat/session", nil)
	reconcile()
	f.mu.Lock()
	if len(f.deactivated) != 0 {
		t.Errorf("deactivated: %v", f.deactivated)
	}
	f.mu.Unlock()

	// Dave's account is deleted: deactivated for good, and a new account
	// with his login name does not get his chat account.
	exec(`DELETE FROM org_members WHERE user_id=?`, ids["dave"])
	exec(`DELETE FROM sessions WHERE user_id=?`, ids["dave"])
	exec(`UPDATE users SET name=? WHERE id=?`, "deleted-"+ids["dave"], ids["dave"])
	reconcile()
	f.mu.Lock()
	if !f.deactivated["@dave:chat.test"] || len(f.deactivated) != 1 {
		t.Errorf("after deleting dave: deactivated %v", f.deactivated)
	}
	f.mu.Unlock()
	if _, err := account.Create(st, account.Params{Name: "dave", Email: "dave2@example.test", Password: []byte("password dave"), MaxSpace: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	if status, res := signIn("dave").call("POST", "/drive/v2/chat/session", nil); status != 409 || res["Token"] != nil {
		t.Errorf("dave's name, reused: %d %v", status, res)
	}

	// A chat server that does not answer changes nothing here; the next run does it.
	exec(`UPDATE users SET suspended=1 WHERE id=?`, ids["bob"])
	f.setDown(true)
	if err := srv.ChatReconcile(context.Background()); err == nil {
		t.Error("chat server down: no error")
	}
	var bobState int
	st.DB.QueryRow(`SELECT state FROM chat_names WHERE localpart='bob'`).Scan(&bobState)
	if bobState != 0 {
		t.Errorf("bob marked locked though the chat server never heard: %d", bobState)
	}
	f.setDown(false)
	reconcile()
	f.mu.Lock()
	if !f.locked["@bob:chat.test"] {
		t.Error("bob not locked once the chat server was back")
	}
	f.mu.Unlock()

	// The organization is deleted: its space and #general are removed.
	exec(`DELETE FROM org_members WHERE org_id='org-acme'`)
	exec(`DELETE FROM chat_orgs WHERE org_id='org-acme'`) // as the foreign key does
	exec(`DELETE FROM organizations WHERE id='org-acme'`)
	reconcile()
	f.mu.Lock()
	if !f.removed[space] || !f.removed[room] || len(f.removed) != 2 {
		t.Errorf("after deleting the organization: removed %v, want %s and %s", f.removed, space, room)
	}
	f.mu.Unlock()
	var left int
	st.DB.QueryRow(`SELECT COUNT(*) FROM chat_org_rooms`).Scan(&left)
	if left != 0 {
		t.Errorf("%d rooms still remembered", left)
	}
}

func (f *fakeSynapse) setDown(down bool) {
	f.mu.Lock()
	f.down = down
	f.mu.Unlock()
}

// A chat account that is nobody's on Drive (someone deleted before chat
// names were kept, or let in some other way) is locked; the chat server's
// admin and Drive people are not. It is unlocked once a Drive account holds
// its name. Where company SSO is on, such accounts are left alone.
func TestChatAccountsWithoutDriveAccount(t *testing.T) {
	for _, sso := range []bool{false, true} {
		f, hs := newFakeSynapse(t)
		dir := t.TempDir()
		st := openTestStore(t, dir)
		srv, err := server.New(testConfig(t, server.Config{DataDir: dir, ChatSecret: "s", ChatAdminURL: hs.URL, ChatAdminToken: "bot-token",
			ChatServerName: "chat.test", ChatCompanySSO: sso}), st)
		if err != nil {
			t.Fatal(err)
		}
		web := httptest.NewServer(srv)
		t.Cleanup(web.Close)
		for _, n := range []string{"alice", "bob", "carol"} {
			if _, err := account.Create(st, account.Params{Name: n, Email: n + "@example.test", Password: []byte("password " + n), MaxSpace: 1 << 20}); err != nil {
				t.Fatal(err)
			}
		}
		f.mu.Lock()
		for _, id := range []string{"@alice:chat.test", "@bob:chat.test", "@carol:chat.test", "@ghost:chat.test", "@old=40acme.test:chat.test"} {
			f.users[id] = id
		}
		f.mu.Unlock()
		if err := srv.ChatReconcile(context.Background()); err != nil {
			t.Fatal(err)
		}
		locked := func() string {
			f.mu.Lock()
			defer f.mu.Unlock()
			var ids []string
			for id, l := range f.locked {
				if l {
					ids = append(ids, id)
				}
			}
			sort.Strings(ids)
			return strings.Join(ids, " ")
		}
		if sso {
			if got := locked(); got != "" {
				t.Errorf("with company SSO: locked %q, want nobody", got)
			}
			continue
		}
		if got, want := locked(), "@ghost:chat.test @old=40acme.test:chat.test"; got != want {
			t.Errorf("locked %q, want %q", got, want)
		}
		// Again changes nothing, and asks the chat server to lock nobody twice.
		if err := srv.ChatReconcile(context.Background()); err != nil {
			t.Fatal(err)
		}
		if got, want := locked(), "@ghost:chat.test @old=40acme.test:chat.test"; got != want {
			t.Errorf("second round: locked %q, want %q", got, want)
		}
		// Ghost gets a Drive account and opens chat: the name is theirs, and
		// the next round lets them in.
		if _, err := account.Create(st, account.Params{Name: "ghost", Email: "ghost@example.test", Password: []byte("password ghost"), MaxSpace: 1 << 20}); err != nil {
			t.Fatal(err)
		}
		ghost := &client{t: t, base: web.URL}
		if status, res := ghost.login("ghost", "password ghost"); status != 200 {
			t.Fatalf("login: %v", res)
		}
		ghost.ok("POST", "/drive/v2/chat/session", nil)
		if err := srv.ChatReconcile(context.Background()); err != nil {
			t.Fatal(err)
		}
		if got, want := locked(), "@old=40acme.test:chat.test"; got != want {
			t.Errorf("after ghost joined Drive: locked %q, want %q", got, want)
		}
		// A suspended Drive person stays locked: that lock is Drive's.
		if _, err := st.DB.Exec(`UPDATE users SET suspended=1 WHERE name='bob'`); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 2; i++ {
			if err := srv.ChatReconcile(context.Background()); err != nil {
				t.Fatal(err)
			}
		}
		if got, want := locked(), "@bob:chat.test @old=40acme.test:chat.test"; got != want {
			t.Errorf("after suspending bob: locked %q, want %q", got, want)
		}
	}
}
