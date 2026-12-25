package server_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// fakeNextcloud answers the few Nextcloud routes the relay uses, under a web
// root, as a Nextcloud served at https://host/cloud would.
type fakeNextcloud struct {
	mu       sync.Mutex
	hosts    []string
	polls    int
	deleted  bool
	requests []string
}

const ncUser, ncAppPassword = "alice-nc", "app-pass-1"

func (f *fakeNextcloud) handler(t *testing.T) http.Handler {
	authed := func(r *http.Request) bool {
		u, p, ok := r.BasicAuth()
		return ok && u == "alice@example.test" && p == ncAppPassword
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.requests = append(f.requests, r.Method+" "+r.URL.RequestURI())
		f.hosts = append(f.hosts, r.Host)
		f.mu.Unlock()
		p := strings.TrimPrefix(r.URL.EscapedPath(), "/cloud")
		switch {
		case r.Method == "GET" && p == "/status.php":
			fmt.Fprint(w, `{"installed":true,"maintenance":false,"versionstring":"34.0.6","productname":"Nextcloud"}`)
		case r.Method == "POST" && p == "/index.php/login/v2":
			fmt.Fprint(w, `{"poll":{"token":"poll-token","endpoint":"http://elsewhere/poll"},"login":"https://nc.test/cloud/login/v2/flow/abc"}`)
		case r.Method == "POST" && p == "/index.php/login/v2/poll":
			r.ParseForm()
			f.mu.Lock()
			f.polls++
			n := f.polls
			f.mu.Unlock()
			if r.PostForm.Get("token") != "poll-token" || n < 2 {
				http.NotFound(w, r)
				return
			}
			fmt.Fprintf(w, `{"server":"https://nc.test/cloud","loginName":"alice@example.test","appPassword":%q}`, ncAppPassword)
		case !authed(r):
			w.WriteHeader(http.StatusUnauthorized)
		case r.Method == "GET" && p == "/ocs/v2.php/cloud/user":
			if r.Header.Get("OCS-APIRequest") != "true" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			fmt.Fprintf(w, `{"ocs":{"meta":{"status":"ok"},"data":{"id":%q,"display-name":"Alice","email":"alice@example.test","quota":{"used":1234}}}}`, ncUser)
		case r.Method == "PROPFIND" && p == "/remote.php/dav/files/alice-nc/":
			if r.Header.Get("Depth") != "1" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusMultiStatus)
			fmt.Fprint(w, `<?xml version="1.0"?>
<d:multistatus xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns">
 <d:response><d:href>/cloud/remote.php/dav/files/alice-nc/</d:href>
  <d:propstat><d:prop><d:resourcetype><d:collection/></d:resourcetype><oc:size>17</oc:size></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>
 <d:response><d:href>/cloud/remote.php/dav/files/alice-nc/Photos%20%26%20more/</d:href>
  <d:propstat><d:prop><d:resourcetype><d:collection/></d:resourcetype><oc:size>5</oc:size><oc:fileid>7</oc:fileid>
   <d:getlastmodified>Tue, 01 Dec 2026 10:00:00 GMT</d:getlastmodified></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat>
  <d:propstat><d:prop><d:getcontentlength/></d:prop><d:status>HTTP/1.1 404 Not Found</d:status></d:propstat></d:response>
 <d:response><d:href>/cloud/remote.php/dav/files/alice-nc/notes%20%C3%A9.txt</d:href>
  <d:propstat><d:prop><d:resourcetype/><d:getcontentlength>12</d:getcontentlength><d:getcontenttype>text/plain</d:getcontenttype>
   <d:getetag>"e1"</d:getetag><oc:fileid>8</oc:fileid><d:getlastmodified>Wed, 02 Dec 2026 10:00:00 GMT</d:getlastmodified></d:prop>
   <d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>
</d:multistatus>`)
		case r.Method == "GET" && p == "/remote.php/dav/files/alice-nc/notes%20%C3%A9.txt":
			body := "hello, world"
			if rg := r.Header.Get("Range"); rg == "bytes=7-" {
				w.Header().Set("Content-Range", "bytes 7-11/12")
				w.WriteHeader(http.StatusPartialContent)
				io.WriteString(w, body[7:])
				return
			}
			w.Header().Set("Content-Length", "12")
			io.WriteString(w, body)
		case r.Method == "GET" && p == "/ocs/v2.php/apps/files_sharing/api/v1/shares":
			fmt.Fprint(w, `{"ocs":{"meta":{"status":"ok"},"data":[
 {"share_type":0,"path":"/Photos & more","item_type":"folder","share_with":"bob","share_with_displayname":"Bob","permissions":31,"expiration":null,"password":null},
 {"share_type":0,"path":"/notes é.txt","item_type":"file","share_with":"carol","share_with_displayname":"Carol","share_with_displayname_unique":"Carol@Example.test","permissions":1},
 {"share_type":3,"path":"/notes é.txt","item_type":"file","share_with":null,"permissions":1,"expiration":"2027-01-31 00:00:00","password":"$2y$10$hash","label":"for the team"},
 {"share_type":1,"path":"/Photos & more","item_type":"folder","share_with":"staff","share_with_displayname":"Staff","permissions":1}
]}}`)
		case r.Method == "DELETE" && p == "/ocs/v2.php/core/apppassword":
			f.mu.Lock()
			f.deleted = true
			f.mu.Unlock()
			fmt.Fprint(w, `{"ocs":{"meta":{"status":"ok"},"data":[]}}`)
		default:
			http.NotFound(w, r)
		}
	})
}

func ncAuth() map[string]string {
	return map[string]string{"X-Nextcloud-Auth": base64.StdEncoding.EncodeToString([]byte("alice@example.test:" + ncAppPassword))}
}

func newNextcloudServer(t *testing.T) (*client, *fakeNextcloud) {
	fake := &fakeNextcloud{}
	nc := httptest.NewServer(fake.handler(t))
	t.Cleanup(nc.Close)
	alice, st := newAliceWith(t, server.Config{NextcloudURL: nc.URL + "/cloud/"})
	if _, err := account.Create(st, account.Params{Name: "bob", Email: "bob@example.test", Password: []byte("password bob"), MaxSpace: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	return alice, fake
}

// The answer to "move from Nextcloud?" and the progress the browser reports.
func TestNextcloudMigrationState(t *testing.T) {
	alice, _ := newNextcloudServer(t)
	m := alice.ok("GET", "/drive/v2/migration/nextcloud", nil)["Migration"].(J)
	if m["Available"] != true || m["Prompt"] != true || m["State"] != "" || !strings.HasSuffix(m["ServerURL"].(string), "/cloud") {
		t.Fatalf("first look: %v", m)
	}

	// "Not now" is not asked again straight away.
	m = alice.ok("PUT", "/drive/v2/migration/nextcloud", J{"State": "later"})["Migration"].(J)
	if m["State"] != "later" || m["Prompt"] != false {
		t.Fatalf("later: %v", m)
	}

	// Starting, with progress; a move that did not finish is offered again.
	m = alice.ok("PUT", "/drive/v2/migration/nextcloud", J{"State": "in_progress", "Folders": 2, "Files": 10, "Bytes": 1000})["Migration"].(J)
	if m["State"] != "in_progress" || m["Prompt"] != true || m["Files"] != float64(10) || m["Started"] == float64(0) {
		t.Fatalf("started: %v", m)
	}
	m = alice.ok("PUT", "/drive/v2/migration/nextcloud", J{"DoneFiles": 4, "DoneBytes": 400, "FailedFiles": 1})["Migration"].(J)
	if m["DoneFiles"] != float64(4) || m["Files"] != float64(10) || m["FailedFiles"] != float64(1) {
		t.Fatalf("progress: %v", m)
	}
	m = alice.ok("PUT", "/drive/v2/migration/nextcloud", J{"State": "done", "DoneFiles": 10, "SharesDone": 2, "SharesSkipped": 1})["Migration"].(J)
	if m["State"] != "done" || m["Prompt"] != false || m["Finished"] == float64(0) || m["SharesDone"] != float64(2) {
		t.Fatalf("done: %v", m)
	}

	for _, bad := range []J{{"State": "maybe"}, {"Files": -1}} {
		if status, res := alice.call("PUT", "/drive/v2/migration/nextcloud", bad); status != 422 {
			t.Fatalf("PUT %v: %d %v", bad, status, res)
		}
	}
}

// Without a default Nextcloud server, people type theirs in on the page,
// but nobody is asked unprompted; a relayed request without an address is
// refused. A move already started is still offered again.
func TestNextcloudMigrationNoDefault(t *testing.T) {
	alice, _ := newAliceWith(t, server.Config{})
	m := alice.ok("GET", "/drive/v2/migration/nextcloud", nil)["Migration"].(J)
	if m["Available"] != true || m["Prompt"] != false || m["ServerURL"] != "" || m["Demo"] != nil {
		t.Fatalf("no default: %v", m)
	}
	alice.ok("PUT", "/drive/v2/migration/nextcloud", J{"State": "in_progress"})
	if m := alice.ok("GET", "/drive/v2/migration/nextcloud", nil)["Migration"].(J); m["Prompt"] != true {
		t.Fatalf("a move under way, no default: %v", m)
	}
	if status, _, res, _ := alice.callJSON("POST", "/drive/v2/migration/nextcloud/connect", J{}, ncAuth()); status != 422 {
		t.Fatalf("connect without an address: %d %v", status, res)
	}
}

// A demo account, when the operator sets one, is on the welcome screen.
func TestNextcloudDemoAccount(t *testing.T) {
	alice, _ := newAliceWith(t, server.Config{NextcloudURL: "https://old.example.test", NextcloudDemoLogin: "demo", NextcloudDemoPassword: "try-me"})
	m := alice.ok("GET", "/drive/v2/migration/nextcloud", nil)["Migration"].(J)
	demo, _ := m["Demo"].(J)
	if demo["Login"] != "demo" || demo["Password"] != "try-me" || m["ServerURL"] != "https://old.example.test" {
		t.Fatalf("demo: %v", m)
	}
}

// An address typed in: https only, public addresses only, and a host the
// operator mapped goes to its upstream under its own name.
func TestNextcloudTypedAddress(t *testing.T) {
	fake := &fakeNextcloud{}
	nc := httptest.NewServer(fake.handler(t))
	t.Cleanup(nc.Close)
	alice, _ := newAliceWith(t, server.Config{NextcloudUpstreams: map[string]string{"cloud.vpn.test": nc.URL}})
	typed := func(addr string) map[string]string {
		h := ncAuth()
		h["X-Nextcloud-Server"] = addr
		return h
	}
	for _, addr := range []string{"http://cloud.vpn.test", "ftp://x", "https://cloud.vpn.test/admin%23", "https://cloud.vpn.test/a%3Fb", "https://cloud.vpn.test/a b", "https://user:pw@cloud.vpn.test", "https://cloud.vpn.test/?x=1", "https://"} {
		if status, _, res, _ := alice.callJSON("POST", "/drive/v2/migration/nextcloud/server", J{}, typed(addr)); status != 422 || res["Code"] != float64(2001) {
			t.Fatalf("address %q: %d %v", addr, status, res)
		}
	}
	// Private, loopback and link-local addresses are refused, whatever the name.
	for _, addr := range []string{"https://127.0.0.1:1", "https://localhost:1", "https://10.0.0.1", "https://169.254.169.254", "https://[::1]:1", "https://100.64.0.1"} {
		if status, _, res, _ := alice.callJSON("POST", "/drive/v2/migration/nextcloud/server", J{}, typed(addr)); status != 422 || res["Code"] != float64(2011) {
			t.Fatalf("private address %q: %d %v", addr, status, res)
		}
	}
	if len(fake.requests) != 0 {
		t.Fatalf("refused addresses reached a server: %v", fake.requests)
	}

	// A mapped host, as pasted from the browser's address bar.
	status, _, res, _ := alice.callJSON("POST", "/drive/v2/migration/nextcloud/server", J{}, typed("Cloud.VPN.test/cloud/index.php/apps/files"))
	srv, _ := res["Server"].(J)
	if status != 200 || srv["URL"] != "https://cloud.vpn.test/cloud" || srv["Version"] != "34.0.6" {
		t.Fatalf("mapped server: %d %v", status, res)
	}
	status, _, res, _ = alice.callJSON("POST", "/drive/v2/migration/nextcloud/connect", J{}, typed("https://cloud.vpn.test/cloud"))
	if status != 200 || res["User"].(J)["ID"] != ncUser {
		t.Fatalf("connect through the mapping: %d %v", status, res)
	}
	for _, h := range fake.hosts {
		if h != "cloud.vpn.test" {
			t.Fatalf("upstream got Host %q, want the public name", h)
		}
	}
}

// Signing in to Nextcloud with Login Flow v2, then listing, downloading,
// reading the shares and deleting the app password, all through the relay.
func TestNextcloudRelay(t *testing.T) {
	alice, fake := newNextcloudServer(t)

	login := alice.ok("POST", "/drive/v2/migration/nextcloud/login", J{})
	if login["LoginURL"] != "https://nc.test/cloud/login/v2/flow/abc" || login["Token"] != "poll-token" {
		t.Fatalf("login: %v", login)
	}
	if res := alice.ok("POST", "/drive/v2/migration/nextcloud/login/poll", J{"Token": "poll-token"}); res["Done"] != false {
		t.Fatalf("first poll: %v", res)
	}
	res := alice.ok("POST", "/drive/v2/migration/nextcloud/login/poll", J{"Token": "poll-token"})
	if res["Done"] != true || res["LoginName"] != "alice@example.test" || res["AppPassword"] != ncAppPassword {
		t.Fatalf("second poll: %v", res)
	}

	// The operator's default (plain http here), pre-filled in the page and
	// sent back as the typed address, is still the trusted default.
	def := alice.ok("GET", "/drive/v2/migration/nextcloud", nil)["Migration"].(J)["ServerURL"].(string)
	if status, _, res, _ := alice.callJSON("POST", "/drive/v2/migration/nextcloud/server", J{}, map[string]string{"X-Nextcloud-Server": def + "/"}); status != 200 {
		t.Fatalf("default sent back as typed (%s): %d %v", def, status, res)
	}

	// No credentials, or wrong ones.
	if status, res := alice.call("POST", "/drive/v2/migration/nextcloud/connect", J{}); status != 422 {
		t.Fatalf("connect without credentials: %d %v", status, res)
	}
	wrong := map[string]string{"X-Nextcloud-Auth": base64.StdEncoding.EncodeToString([]byte("alice@example.test:nope"))}
	if status, _, res, _ := alice.callJSON("POST", "/drive/v2/migration/nextcloud/connect", J{}, wrong); status != 422 || res["Code"] != float64(8002) {
		t.Fatalf("connect with a wrong password: %d %v", status, res)
	}

	status, _, res, _ := alice.callJSON("POST", "/drive/v2/migration/nextcloud/connect", J{}, ncAuth())
	user, _ := res["User"].(J)
	if status != 200 || user["ID"] != ncUser || user["DisplayName"] != "Alice" || user["UsedSpace"] != float64(1234) {
		t.Fatalf("connect: %d %v", status, res)
	}

	status, _, res, _ = alice.callJSON("POST", "/drive/v2/migration/nextcloud/list", J{"User": ncUser, "Path": "/"}, ncAuth())
	if status != 200 {
		t.Fatalf("list: %d %v", status, res)
	}
	items := res["Items"].([]any)
	if len(items) != 2 {
		t.Fatalf("list items: %v", items)
	}
	dir, file := items[0].(J), items[1].(J)
	if dir["Path"] != "/Photos & more" || dir["Name"] != "Photos & more" || dir["IsFolder"] != true || dir["Size"] != float64(5) {
		t.Fatalf("folder: %v", dir)
	}
	if file["Path"] != "/notes é.txt" || file["IsFolder"] != false || file["Size"] != float64(12) || file["ETag"] != "e1" ||
		file["MIMEType"] != "text/plain" || file["ModifyTime"] != float64(1796205600) {
		t.Fatalf("file: %v", file)
	}

	q := "?User=" + ncUser + "&Path=" + "%2Fnotes%20%C3%A9.txt"
	status, hdr, body := alice.callRaw("GET", "/drive/v2/migration/nextcloud/file"+q, nil, ncAuth())
	if status != 200 || string(body) != "hello, world" || hdr.Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("file: %d %q %v", status, body, hdr)
	}
	ranged := ncAuth()
	ranged["Range"] = "bytes=7-"
	status, hdr, body = alice.callRaw("GET", "/drive/v2/migration/nextcloud/file"+q, nil, ranged)
	if status != 206 || string(body) != "world" || hdr.Get("Content-Range") != "bytes 7-11/12" {
		t.Fatalf("ranged file: %d %q %v", status, body, hdr)
	}
	if status, _, _ := alice.callRaw("GET", "/drive/v2/migration/nextcloud/file?User="+ncUser+"&Path=%2Fmissing", nil, ncAuth()); status != 422 {
		t.Fatalf("missing file: %d", status)
	}

	status, _, res, _ = alice.callJSON("POST", "/drive/v2/migration/nextcloud/shares", J{}, ncAuth())
	if status != 200 {
		t.Fatalf("shares: %d %v", status, res)
	}
	shares := res["Shares"].([]any)
	if len(shares) != 4 {
		t.Fatalf("shares: %v", shares)
	}
	toBob, toCarol, link, group := shares[0].(J), shares[1].(J), shares[2].(J), shares[3].(J)
	// Nextcloud gave no address for bob, and his user name is not looked up
	// among this server's accounts: the list comes from a server alice
	// chose, so it would turn any user name into that account's address.
	if toBob["Email"] != "" || toBob["IsFolder"] != true || toBob["Permissions"] != float64(31) || toBob["Path"] != "/Photos & more" {
		t.Fatalf("share with bob (a vaultdrive user of the same name): %v", toBob)
	}
	if toCarol["Email"] != "carol@example.test" {
		t.Fatalf("share with carol (Nextcloud's address): %v", toCarol)
	}
	if link["ShareType"] != float64(3) || link["HasPassword"] != true || link["ExpireTime"] != float64(1801353600) || link["Label"] != "for the team" {
		t.Fatalf("public link: %v", link)
	}
	if group["ShareType"] != float64(1) || group["Email"] != "" {
		t.Fatalf("group share: %v", group)
	}

	status, _, res, _ = alice.callJSON("POST", "/drive/v2/migration/nextcloud/disconnect", J{}, ncAuth())
	if status != 200 || res["Deleted"] != true || !fake.deleted {
		t.Fatalf("disconnect: %d %v", status, res)
	}
}

// The relay reaches the user's own WebDAV folder on the configured server
// and nothing else: no climbing out of it, and no other user named by a path.
func TestNextcloudRelayPaths(t *testing.T) {
	alice, fake := newNextcloudServer(t)
	for _, body := range []J{
		{"User": ncUser, "Path": "/../../ocs"},
		{"User": ncUser, "Path": "relative"},
		{"User": "../admin", "Path": "/"},
		{"User": "a/b", "Path": "/"},
		{"User": "", "Path": "/"},
	} {
		if status, _, res, _ := alice.callJSON("POST", "/drive/v2/migration/nextcloud/list", body, ncAuth()); status != 422 {
			t.Fatalf("list %v: %d %v", body, status, res)
		}
	}
	if status, _, _ := alice.callRaw("GET", "/drive/v2/migration/nextcloud/file?User="+ncUser+"&Path=%2F", nil, ncAuth()); status != 422 {
		t.Fatalf("file of the top folder: %d", status)
	}
	// Not signed in to vaultdrive: nothing reaches Nextcloud.
	anon := &client{t: t, base: alice.base}
	before := len(fake.requests)
	if status, _, _ := anon.callRaw("GET", "/drive/v2/migration/nextcloud/file?User="+ncUser+"&Path=%2Fx", nil, ncAuth()); status != 401 {
		t.Fatalf("anonymous file: %d", status)
	}
	if status, _ := anon.call("POST", "/drive/v2/migration/nextcloud/login", J{}); status != 401 {
		t.Fatalf("anonymous login: %d", status)
	}
	if len(fake.requests) != before {
		t.Fatalf("anonymous requests reached Nextcloud: %v", fake.requests[before:])
	}
}

// The sign-in page address comes from the old drive, which may be any server
// a person was talked into typing in, and the browser opens it: only a web
// address passes, never a script.
func TestNextcloudLoginURLIsAWebAddress(t *testing.T) {
	for login, want := range map[string]int{
		"https://nc.test/login/v2/flow/abc":    200,
		"http://nc.test/login/v2/flow/abc":     200, // this old drive is itself on http
		"javascript:alert(document.domain)":    502,
		"JavaScript:alert(1)//https://nc.test": 502,
		"data:text/html,<script>1</script>":    502,
		"https:nc.test":                        502,
		"//nc.test/login":                      502,
		"":                                     502,
	} {
		nc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/status.php":
				fmt.Fprint(w, `{"installed":true,"maintenance":false,"versionstring":"34.0.6","productname":"Nextcloud"}`)
			case "/index.php/login/v2":
				json.NewEncoder(w).Encode(map[string]any{"poll": map[string]any{"token": "t"}, "login": login})
			default:
				http.NotFound(w, r)
			}
		}))
		alice, _ := newAliceWith(t, server.Config{NextcloudURL: nc.URL})
		status, res := alice.call("POST", "/drive/v2/migration/nextcloud/login", J{})
		if status != want {
			t.Errorf("%q: status %d, want %d (%v)", login, status, want, res)
		}
		nc.Close()
	}
}

// A guest has no drive to move files into: the relay refuses them too, not
// only the page.
func TestNextcloudRelayRefusesGuests(t *testing.T) {
	fake := &fakeNextcloud{}
	nc := httptest.NewServer(fake.handler(t))
	t.Cleanup(nc.Close)
	base, st, _ := newServerWith(t, server.Config{NextcloudURL: nc.URL + "/cloud"})
	alice := newPerson(t, st, base, "alice", "alice@acme.test")
	giveOrgKey(t, alice, "password alice", "Acme")
	gina, _ := makeGuest(t, st, base, "alice", "gina", "gina@outside.test")
	for _, route := range []string{"server", "login", "login/poll", "connect", "list", "shares", "disconnect"} {
		if status, _, res, _ := gina.callJSON("POST", "/drive/v2/migration/nextcloud/"+route, J{"Token": "t", "User": ncUser, "Path": "/"}, ncAuth()); status != 403 {
			t.Errorf("guest %s: %d %v", route, status, res)
		}
	}
	if status, _, _ := gina.callRaw("GET", "/drive/v2/migration/nextcloud/file?User="+ncUser+"&Path=%2Fx", nil, ncAuth()); status != 403 {
		t.Errorf("guest file: %d", status)
	}
	if len(fake.requests) != 0 {
		t.Fatalf("a guest's request reached Nextcloud: %v", fake.requests)
	}
}
