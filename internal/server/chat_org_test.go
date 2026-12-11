package server_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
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
}

func newFakeSynapse(t *testing.T) (*fakeSynapse, *httptest.Server) {
	f := &fakeSynapse{users: map[string]string{}, rooms: map[string]map[string]bool{}, spaces: map[string]bool{}, names: map[string]string{}}
	const bot = "@vaultdrive:chat.test"
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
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
		case strings.HasPrefix(p, "/_synapse/admin/v2/users/"):
			id := strings.TrimPrefix(p, "/_synapse/admin/v2/users/")
			if r.Method == "PUT" {
				f.users[id], _ = body["displayname"].(string)
				w.WriteHeader(201)
				reply(map[string]any{})
			} else if _, ok := f.users[id]; ok {
				reply(map[string]any{"name": id})
			} else {
				w.WriteHeader(404)
				reply(map[string]any{"errcode": "M_NOT_FOUND"})
			}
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
		t.Errorf("chat server called %d times, want 1", calls)
	}
}
