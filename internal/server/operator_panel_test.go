package server_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ProtonMail/go-srp"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/srpmod"
	"github.com/naifqarni/vaultdrive/internal/store"
)

const adminToken = "test-admin-token-0123456789abcdef"

// adminClient talks to the admin panel's API like its page does: with the
// session cookie and the anti-forgery header.
type adminClient struct {
	t    *testing.T
	base string
	hc   *http.Client
	// bearer, when set, is sent instead of relying on the cookie.
	bearer string
	// noHeader leaves out the X-Vaultdrive-Admin header.
	noHeader bool
	// name and secret are the operator signed in last, for confirm.
	name, secret string
}

// confirm is the body of an action that asks the operator to confirm who
// they are: their password and a code. The code of the current step was
// spent at sign-in, so the operator's last used step is moved back first.
func (a *adminClient) confirm(st *store.Store, extra J) J {
	a.t.Helper()
	if _, err := st.DB.Exec(`UPDATE operators SET totp_last_step=0 WHERE name=?`, a.name); err != nil {
		a.t.Fatal(err)
	}
	body := J{"Password": operatorPassword, "Code": totpAt(a.t, a.secret, totpStep())}
	for k, v := range extra {
		body[k] = v
	}
	return body
}

func newAdmin(t *testing.T, srv *server.Server) *adminClient {
	h, err := srv.AdminHandler(adminToken)
	if err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewServer(h)
	t.Cleanup(hs.Close)
	jar, _ := cookiejar.New(nil)
	return &adminClient{t: t, base: hs.URL, hc: &http.Client{Jar: jar}}
}

func (a *adminClient) call(method, path string, body any) (int, J) {
	a.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, a.base+path, rd)
	req.Header.Set("Content-Type", "application/json")
	if !a.noHeader {
		req.Header.Set("X-Vaultdrive-Admin", "1")
	}
	if a.bearer != "" {
		req.Header.Set("Authorization", "Bearer "+a.bearer)
	}
	resp, err := a.hc.Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	defer resp.Body.Close()
	out := J{}
	json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func (a *adminClient) ok(method, path string, body any) J {
	a.t.Helper()
	status, out := a.call(method, path, body)
	if status != 200 {
		a.t.Fatalf("admin %s %s: %d %v", method, path, status, out)
	}
	return out
}

func (a *adminClient) want(status int, method, path string, body any) J {
	a.t.Helper()
	got, out := a.call(method, path, body)
	if got != status {
		a.t.Fatalf("admin %s %s: want %d, got %d %v", method, path, status, got, out)
	}
	return out
}

const operatorPassword = "operator password 1"

// enroll sets up the pending operator account a setup code is for, as its
// owner does in the panel, and returns the authenticator key and the TOTP
// step whose code it used.
func (a *adminClient) enroll(code string) (secret string, step int64) {
	a.t.Helper()
	res := a.ok("POST", "/api/enroll", J{"SetupCode": code, "Password": operatorPassword})
	secret = res["Secret"].(string)
	if uri, _ := res["URI"].(string); !strings.HasPrefix(uri, "otpauth://totp/") || !strings.Contains(uri, "secret="+secret) {
		a.t.Fatalf("setup address: %q", uri)
	}
	step = totpStep()
	a.ok("POST", "/api/enroll/confirm", J{"SetupCode": code, "Code": totpAt(a.t, secret, step)})
	return secret, step
}

// signIn signs in with name, the test password and the code of step.
func (a *adminClient) signIn(name, secret string, step int64) J {
	a.t.Helper()
	a.name, a.secret = name, secret
	return a.ok("POST", "/api/login", J{"Name": name, "Password": operatorPassword, "Code": totpAt(a.t, secret, step)})
}

// newOperator makes an operator with the command line's AddOperator, sets
// it up and signs a in as it.
func (a *adminClient) newOperator(st *store.Store, name string) string {
	a.t.Helper()
	code, err := server.AddOperator(st, name, "tester")
	if err != nil {
		a.t.Fatal(err)
	}
	secret, step := a.enroll(code)
	a.signIn(name, secret, step+1)
	return secret
}

func TestAdminSignIn(t *testing.T) {
	_, st, srv := newServerWith(t, server.Config{})
	if _, err := srv.AdminHandler("short"); err == nil {
		t.Fatal("a short admin token was accepted")
	}
	a := newAdmin(t, srv)

	// The page itself is public; it asks for a name, password and code.
	resp, err := http.Get(a.base + "/")
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(page), "Operator name") || !strings.Contains(string(page), "authenticator app") {
		t.Fatalf("admin page: %d", resp.StatusCode)
	}
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") {
		t.Fatalf("admin page CSP: %q", csp)
	}
	for name, want := range map[string]string{
		"Cross-Origin-Opener-Policy": "same-origin", "Cross-Origin-Resource-Policy": "same-origin",
		"X-Frame-Options": "DENY", "X-Content-Type-Options": "nosniff", "Referrer-Policy": "no-referrer",
	} {
		if got := resp.Header.Get(name); got != want {
			t.Errorf("admin page %s: %q, want %q", name, got, want)
		}
	}
	if pp := resp.Header.Get("Permissions-Policy"); !strings.Contains(pp, "camera=()") {
		t.Errorf("admin page Permissions-Policy: %q", pp)
	}
	for _, f := range []string{"/app.js", "/app.css", "/ledger-themes.css", "/fonts/ibm-plex-sans-latin-400-normal.woff2", "/fonts/ibm-plex-sans-arabic-arabic-600-normal.woff2", "/fonts/ibm-plex-mono-latin-400-normal.woff2"} {
		if r, err := http.Get(a.base + f); err != nil || r.StatusCode != 200 {
			t.Fatalf("GET %s: %v %v", f, err, r)
		} else {
			r.Body.Close()
		}
	}

	// The fonts folder is not listed.
	if r, err := http.Get(a.base + "/fonts/"); err != nil || r.StatusCode != 404 {
		t.Fatalf("GET /fonts/: %v %v", err, r)
	} else {
		r.Body.Close()
	}
	// The console's themes are the web apps' Ledger themes, byte for byte.
	if mine, err := os.ReadFile("admin/ledger-themes.css"); err != nil {
		t.Fatal(err)
	} else if web, err := os.ReadFile("../../web/ledger/ledger-themes.css"); err == nil && !bytes.Equal(mine, web) {
		t.Fatal("internal/server/admin/ledger-themes.css differs from web/ledger/ledger-themes.css: copy it again")
	}

	// Nothing works before signing in.
	a.want(401, "GET", "/api/overview", nil)
	a.want(401, "GET", "/api/users", nil)
	if s := a.ok("GET", "/api/state", nil); s["SignedIn"] != false || s["Operators"] != false {
		t.Fatalf("state: %v", s)
	}

	code, err := server.AddOperator(st, "Alice", "tester")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := server.AddOperator(st, "alice", "tester"); err == nil {
		t.Fatal("a second operator named alice")
	}
	for _, bad := range []string{"", "-x", "a b", strings.Repeat("a", 65), "a/b"} {
		if _, err := server.AddOperator(st, bad, "tester"); err == nil {
			t.Fatalf("operator name %q accepted", bad)
		}
	}
	// Setting up needs the code, a long enough password, then a code from
	// the app with the key it was given.
	a.want(401, "POST", "/api/enroll", J{"SetupCode": "wrong", "Password": operatorPassword})
	a.want(400, "POST", "/api/enroll", J{"SetupCode": code, "Password": "short"})
	a.want(409, "POST", "/api/enroll/confirm", J{"SetupCode": code, "Code": "123456"})
	res := a.ok("POST", "/api/enroll", J{"SetupCode": code, "Password": operatorPassword})
	if res["Name"] != "alice" {
		t.Fatalf("enroll: %v", res)
	}
	a.want(401, "POST", "/api/enroll/confirm", J{"SetupCode": code, "Code": "000000"})
	secret, step := a.enroll(code)
	// The setup code works once.
	a.want(401, "POST", "/api/enroll", J{"SetupCode": code, "Password": operatorPassword})

	// Signing in needs the anti-forgery header, and name, password and a
	// fresh code together.
	a.noHeader = true
	a.want(403, "POST", "/api/login", J{"Name": "alice", "Password": operatorPassword, "Code": totpAt(t, secret, step+1)})
	a.noHeader = false
	a.want(401, "POST", "/api/login", J{"Name": "alice", "Password": "wrong password!", "Code": totpAt(t, secret, step+1)})
	a.want(401, "POST", "/api/login", J{"Name": "alice", "Password": operatorPassword, "Code": "000000"})
	a.want(401, "POST", "/api/login", J{"Name": "alice", "Password": operatorPassword})
	// The code that finished the setup has been used.
	a.want(401, "POST", "/api/login", J{"Name": "alice", "Password": operatorPassword, "Code": totpAt(t, secret, step)})
	a.want(401, "POST", "/api/login", J{"Name": "nobody", "Password": operatorPassword, "Code": totpAt(t, secret, step+1)})
	// The shared token signs nothing in.
	a.want(401, "POST", "/api/login", J{"Token": adminToken})
	a.signIn("ALICE", secret, step+1)
	if me := a.ok("GET", "/api/me", nil); me["Name"] != "alice" || me["Session"] != true {
		t.Fatalf("me: %v", me)
	}
	a.ok("GET", "/api/overview", nil)
	if s := a.ok("GET", "/api/state", nil); s["SignedIn"] != true || s["Name"] != "alice" || s["Bootstrap"] != false {
		t.Fatalf("state: %v", s)
	}
	// Each code works once, even right after.
	b := newAdmin(t, srv)
	b.want(401, "POST", "/api/login", J{"Name": "alice", "Password": operatorPassword, "Code": totpAt(t, secret, step+1)})

	// A change without the header is refused even with the cookie.
	a.noHeader = true
	a.want(403, "PUT", "/api/signup", J{"Mode": "open"})
	a.ok("GET", "/api/overview", nil)
	a.noHeader = false

	a.ok("POST", "/api/logout", nil)
	a.want(401, "GET", "/api/overview", nil)

	// The old bearer token gets a message that says what to do instead.
	old := &adminClient{t: t, base: a.base, hc: http.DefaultClient, bearer: adminToken}
	if res := old.want(401, "GET", "/api/overview", nil); !strings.Contains(res["Error"].(string), "API token") {
		t.Fatalf("old token: %v", res)
	}

	// Guessing is limited per address: the failures above, then these.
	g := newAdmin(t, srv)
	for range 9 {
		g.call("POST", "/api/login", J{"Name": "alice", "Password": "guess guess guess", "Code": "000000"})
	}
	g.want(429, "POST", "/api/login", J{"Name": "alice", "Password": operatorPassword, "Code": totpAt(t, secret, step+1)})

	// Sign-ins are in the audit log and, with the operator, in the operator log.
	var n int
	if err := st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM audit_events WHERE action='operator.sign_in'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("audited operator sign-ins: %d %v", n, err)
	}
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM operator_audit WHERE action='operator.sign_in' AND operator_name='alice'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("logged operator sign-ins: %d %v", n, err)
	}
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM operator_audit WHERE action='operator.sign_in_failed'`).Scan(&n); err != nil || n < 6 {
		t.Fatalf("logged failed sign-ins: %d %v", n, err)
	}
}

func newAdminServer(t *testing.T, cfg server.Config) (*client, *store.Store, *server.Server, *adminClient) {
	c, st, srv := newServerWith(t, cfg)
	a := newAdmin(t, srv)
	a.newOperator(st, "root")
	return c, st, srv, a
}

func TestAdminUsers(t *testing.T) {
	c, st, _, a := newAdminServer(t, server.Config{})
	for _, u := range []struct{ name, email string }{{"alice", "alice@example.test"}, {"bob", "bob@other.test"}} {
		if _, err := account.Create(st, account.Params{Name: u.name, Email: u.email, Password: []byte("password " + u.name), MaxSpace: 1 << 30}); err != nil {
			t.Fatal(err)
		}
	}
	if status, _ := c.login("alice", "password alice"); status != 200 {
		t.Fatal("alice login")
	}

	o := a.ok("GET", "/api/overview", nil)
	if o["Users"] != float64(2) || o["Sessions"] != float64(1) || o["AllocatedSpace"] != float64(2<<30) || o["SignupMode"] != "closed" {
		t.Fatalf("overview: %v", o)
	}
	list := a.ok("GET", "/api/users", nil)
	if list["Total"] != float64(2) || len(list["Users"].([]any)) != 2 {
		t.Fatalf("users: %v", list)
	}
	found := a.ok("GET", "/api/users?q=OTHER.test", nil)["Users"].([]any)
	if len(found) != 1 || found[0].(J)["Name"] != "bob" || found[0].(J)["Email"] != "bob@other.test" {
		t.Fatalf("search by address: %v", found)
	}
	alice := a.ok("GET", "/api/users?q=alice", nil)["Users"].([]any)[0].(J)
	id := alice["ID"].(string)
	if alice["Sessions"] != float64(1) || alice["MaxSpace"] != float64(1<<30) || alice["Suspended"] != float64(0) {
		t.Fatalf("alice: %v", alice)
	}
	if got := a.ok("GET", "/api/users?q="+id, nil)["Users"].([]any); len(got) != 1 {
		t.Fatalf("search by ID: %v", got)
	}

	// Quota: the user sees the new size.
	a.want(400, "PUT", "/api/users/"+id+"/quota", J{"MaxSpace": -1})
	a.want(404, "PUT", "/api/users/nobody/quota", J{"MaxSpace": 1})
	a.ok("PUT", "/api/users/"+id+"/quota", J{"MaxSpace": 5 << 30})
	if u := c.ok("GET", "/core/v4/users", nil)["User"].(J); u["MaxSpace"] != float64(5<<30) {
		t.Fatalf("quota after change: %v", u["MaxSpace"])
	}

	// Suspension signs the user out and keeps them out; lifting it lets
	// them back in.
	a.ok("POST", "/api/users/"+id+"/suspend", nil)
	if status, _ := c.call("GET", "/core/v4/users", nil); status != 401 {
		t.Fatalf("a suspended user's session still works: %d", status)
	}
	c.uid, c.tok = "", ""
	if status, res := c.login("alice", "password alice"); status != 422 || res["Code"] != float64(10003) {
		t.Fatalf("suspended login: %d %v", status, res)
	}
	if o := a.ok("GET", "/api/overview", nil); o["Suspended"] != float64(1) || o["Sessions"] != float64(0) {
		t.Fatalf("overview after suspension: %v", o)
	}
	a.ok("POST", "/api/users/"+id+"/unsuspend", nil)
	if status, res := c.login("alice", "password alice"); status != 200 {
		t.Fatalf("login after unsuspension: %d %v", status, res)
	}

	// Deletion needs the login name typed, and refuses organization members.
	bob := a.ok("GET", "/api/users?q=bob", nil)["Users"].([]any)[0].(J)["ID"].(string)
	a.want(400, "DELETE", "/api/users/"+bob, nil)
	a.want(400, "DELETE", "/api/users/"+bob+"?confirm=alice", nil)
	a.ok("DELETE", "/api/users/"+bob+"?confirm=bob", nil)
	a.want(404, "DELETE", "/api/users/"+bob+"?confirm=bob", nil)
	if list := a.ok("GET", "/api/users", nil); list["Total"] != float64(1) {
		t.Fatalf("users after delete: %v", list)
	}

	// Alice's own organization (every account that used the apps has one)
	// is not listed. Once she shares it, she cannot be deleted; alone in it
	// again, she is deleted with it.
	var orgID string
	if err := st.SystemQ("test").QueryRow(`SELECT org_id FROM org_members WHERE user_id=?`, id).Scan(&orgID); err != nil {
		t.Fatalf("alice's own organization: %v", err)
	}
	if o := a.ok("GET", "/api/organizations", nil); o["Total"] != float64(0) {
		t.Fatalf("a personal organization is listed: %v", o)
	}
	carol, err := account.Create(st, account.Params{Name: "carol", Email: "carol@example.test", Password: []byte("password carol"), MaxSpace: 1 << 30})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SystemQ("test").Exec(`INSERT INTO org_members(id,org_id,user_id,role,private,created) VALUES('m-carol',?,?,1,1,1)`, orgID, carol); err != nil {
		t.Fatal(err)
	}
	if o := a.ok("GET", "/api/organizations", nil); o["Total"] != float64(1) {
		t.Fatalf("a shared organization is not listed: %v", o)
	}
	a.want(409, "DELETE", "/api/users/"+id+"?confirm=alice", nil)
	if _, err := st.SystemQ("test").Exec(`DELETE FROM org_members WHERE id='m-carol'`); err != nil {
		t.Fatal(err)
	}
	a.ok("DELETE", "/api/users/"+id+"?confirm=alice", nil)
	var orgs int
	if err := st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM organizations WHERE id=?`, orgID).Scan(&orgs); err != nil || orgs != 0 {
		t.Fatalf("alice's organization outlived her: %d %v", orgs, err)
	}

	// Every change is in the audit log under the user's tenant.
	var n int
	if err := st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM audit_events WHERE actor_user='operator' AND action IN
		('operator.user_quota','operator.user_suspend','operator.user_unsuspend','operator.user_delete')`).Scan(&n); err != nil || n != 5 {
		t.Fatalf("audit events: %d %v", n, err)
	}
}

func TestAdminOrganizations(t *testing.T) {
	_, st, _, a := newAdminServer(t, server.Config{})
	for _, name := range []string{"owner", "member"} {
		if _, err := account.Create(st, account.Params{Name: name, Email: name + "@acme.test", Password: []byte("password"), MaxSpace: 2 << 30}); err != nil {
			t.Fatal(err)
		}
	}
	ids := map[string]string{}
	for _, name := range []string{"owner", "member"} {
		var id string
		st.SystemQ("test").QueryRow(`SELECT id FROM users WHERE name=?`, name).Scan(&id)
		ids[name] = id
	}
	for _, q := range []string{
		`INSERT INTO organizations(id,name,created) VALUES('org1','Acme',100)`,
		`INSERT INTO org_members(id,org_id,user_id,role,private,owner,created) VALUES('m1','org1','` + ids["owner"] + `',2,0,1,100)`,
		`INSERT INTO org_members(id,org_id,user_id,role,private,owner,created) VALUES('m2','org1','` + ids["member"] + `',1,0,0,100)`,
		`INSERT INTO org_members(id,org_id,user_id,role,private,state,invite_email,created) VALUES('m3','org1',NULL,1,1,2,'new@acme.test',100)`,
	} {
		if _, err := st.SystemQ("test").Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	res := a.ok("GET", "/api/organizations", nil)
	orgs := res["Organizations"].([]any)
	if res["Total"] != float64(1) || len(orgs) != 1 {
		t.Fatalf("organizations: %v", res)
	}
	o := orgs[0].(J)
	if o["Name"] != "Acme" || o["Members"] != float64(2) || o["Invited"] != float64(1) || o["Owner"] != "owner@acme.test" ||
		o["AllocatedSpace"] != float64(4<<30) {
		t.Fatalf("organization: %v", o)
	}
	if got := a.ok("GET", "/api/organizations?q=acm", nil)["Organizations"].([]any); len(got) != 1 {
		t.Fatalf("search: %v", got)
	}
	if got := a.ok("GET", "/api/organizations?q=nothing", nil)["Organizations"].([]any); len(got) != 0 {
		t.Fatalf("search miss: %v", got)
	}
	// An organization's users, by its ID.
	if got := a.ok("GET", "/api/users?q=org1", nil)["Users"].([]any); len(got) != 2 || got[0].(J)["Organization"] != "Acme" {
		t.Fatalf("organization users: %v", got)
	}
	if ov := a.ok("GET", "/api/overview", nil); ov["Organizations"] != float64(1) {
		t.Fatalf("overview: %v", ov)
	}

	// Limits: the server's defaults until the operator sets the organization's own.
	if o["MaxSpace"] != float64(10<<40) || o["MaxMembers"] != float64(100) || o["CustomLimits"].(J)["MaxSpace"] != false {
		t.Fatalf("default limits: %v", o)
	}
	a.ok("PUT", "/api/organizations/org1/limits", J{"MaxSpace": 6 << 30, "MaxMembers": 3})
	o = a.ok("GET", "/api/organizations", nil)["Organizations"].([]any)[0].(J)
	if o["MaxSpace"] != float64(6<<30) || o["MaxMembers"] != float64(3) || o["CustomLimits"].(J)["MaxMembers"] != true {
		t.Fatalf("own limits: %v", o)
	}
	// Not below what the organization already uses: 4 GiB shared out, 3 users and invitations.
	a.want(http.StatusConflict, "PUT", "/api/organizations/org1/limits", J{"MaxSpace": 3 << 30, "MaxMembers": 3})
	a.want(http.StatusConflict, "PUT", "/api/organizations/org1/limits", J{"MaxSpace": 6 << 30, "MaxMembers": 2})
	a.want(http.StatusBadRequest, "PUT", "/api/organizations/org1/limits", J{"MaxSpace": -1})
	a.want(http.StatusNotFound, "PUT", "/api/organizations/nope/limits", J{"MaxSpace": 1 << 30})
	// The operator's quota change comes out of the organization's pool too:
	// 2 GiB is with the other user, so 4 GiB fits and 5 GiB does not.
	a.ok("PUT", "/api/users/"+ids["member"]+"/quota", J{"MaxSpace": 4 << 30})
	a.want(http.StatusConflict, "PUT", "/api/users/"+ids["member"]+"/quota", J{"MaxSpace": 5 << 30})
	// Zero goes back to the defaults.
	a.ok("PUT", "/api/organizations/org1/limits", J{})
	a.ok("PUT", "/api/users/"+ids["member"]+"/quota", J{"MaxSpace": 5 << 30})
	var n int
	st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM audit_events WHERE action='operator.org_limits' AND tenant_id='org1'`).Scan(&n)
	if n != 2 {
		t.Fatalf("audit rows for limits: %d", n)
	}
}

func TestAdminSignupModes(t *testing.T) {
	c, _, _, a := newAdminServer(t, server.Config{AllowSignup: true, Domain: "drive.test"})
	guest := c.ok("POST", "/auth/v4/sessions", nil)
	g := c.as(guest["UID"].(string), guest["AccessToken"].(string))

	// The command-line setting is the default.
	if m := a.ok("GET", "/api/signup", nil); m["Mode"] != "open" || len(m["Invites"].([]any)) != 0 {
		t.Fatalf("signup: %v", m)
	}
	g.ok("GET", "/core/v4/users/available?Name=bob", nil)

	a.want(400, "PUT", "/api/signup", J{"Mode": "sometimes"})
	a.ok("PUT", "/api/signup", J{"Mode": "closed"})
	g.refused("GET", "/core/v4/users/available?Name=bob", nil, 422, 12087)
	g.refused("GET", "/core/v4/users/availableExternal?Name=carol@mail.test", nil, 422, 12087)
	g.refused("POST", "/core/v4/users/external", J{"Email": "carol@mail.test", "Type": 1, "Auth": verifierFor(t, c, "pw")}, 422, 12087)

	// Invite only: one address, and a whole domain.
	a.ok("PUT", "/api/signup", J{"Mode": "invite"})
	a.want(400, "POST", "/api/signup/invites", J{"Pattern": "not an address"})
	a.want(400, "POST", "/api/signup/invites", J{"Pattern": "@nodot"})
	if p := a.ok("POST", "/api/signup/invites", J{"Pattern": " Carol@Mail.test "}); p["Pattern"] != "carol@mail.test" {
		t.Fatalf("invite: %v", p)
	}
	a.ok("POST", "/api/signup/invites", J{"Pattern": "@acme.test"})
	a.ok("POST", "/api/signup/invites", J{"Pattern": "bob@drive.test"})
	a.ok("POST", "/api/signup/invites", J{"Pattern": "@acme.test"}) // again: no change
	if m := a.ok("GET", "/api/signup", nil); m["Mode"] != "invite" || len(m["Invites"].([]any)) != 3 {
		t.Fatalf("signup: %v", m)
	}

	g.refused("GET", "/core/v4/users/availableExternal?Name=dave@mail.test", nil, 422, 12087)
	g.ok("GET", "/core/v4/users/availableExternal?Name=carol@mail.test", nil)
	g.ok("GET", "/core/v4/users/availableExternal?Name=anyone@ACME.test", nil)
	g.refused("GET", "/core/v4/users/available?Name=eve", nil, 422, 12087)
	g.ok("GET", "/core/v4/users/available?Name=bob", nil)

	// An address invitation is used up by the account it lets in; a
	// domain invitation stays.
	g.ok("POST", "/core/v4/users/external", J{"Email": "carol@mail.test", "Type": 1, "Auth": verifierFor(t, c, "pw")})
	guest2 := c.ok("POST", "/auth/v4/sessions", nil)
	h := c.as(guest2["UID"].(string), guest2["AccessToken"].(string))
	h.ok("POST", "/core/v4/users/external", J{"Email": "one@acme.test", "Type": 1, "Auth": verifierFor(t, c, "pw")})
	guest3 := c.ok("POST", "/auth/v4/sessions", nil)
	k := c.as(guest3["UID"].(string), guest3["AccessToken"].(string))
	k.ok("POST", "/core/v4/users", J{"Username": "bob", "Type": 1, "Auth": verifierFor(t, c, "pw")})
	left := a.ok("GET", "/api/signup", nil)["Invites"].([]any)
	if len(left) != 1 || left[0].(J)["Pattern"] != "@acme.test" {
		t.Fatalf("invitations left: %v", left)
	}

	a.want(404, "DELETE", "/api/signup/invites/"+url.PathEscape("nobody@x.test"), nil)
	a.ok("DELETE", "/api/signup/invites/"+url.PathEscape("@acme.test"), nil)
	guest4 := c.ok("POST", "/auth/v4/sessions", nil)
	m := c.as(guest4["UID"].(string), guest4["AccessToken"].(string))
	m.refused("GET", "/core/v4/users/availableExternal?Name=two@acme.test", nil, 422, 12087)
	if o := a.ok("GET", "/api/overview", nil); o["SignupMode"] != "invite" || o["Invites"] != float64(0) || o["Users"] != float64(3) {
		t.Fatalf("overview: %v", o)
	}
}

// TestAdminSuspendedPublicLinks: a suspended account's public links stop
// working, and work again when it is unsuspended.
func TestAdminSuspendedPublicLinks(t *testing.T) {
	alice, st, _, a := newAdminServer(t, server.Config{})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	if status, res := alice.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	v, root := alice.bootstrap()
	shared := alice.folder(v, root, "public")
	addr := alice.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"]
	shareID := alice.ok("POST", "/drive/volumes/"+v+"/shares", J{"AddressID": addr, "RootLinkID": shared, "ShareKey": "sk",
		"SharePassphrase": "sp", "SharePassphraseSignature": "sps", "PassphraseKeyPacket": "pkp", "NameKeyPacket": "nkp",
		"Name": "New Share"})["Share"].(J)["ID"].(string)
	const password = "abcdefghijkl"
	salt := make([]byte, 10)
	rand.Read(salt)
	vauth, err := srp.NewAuthForVerifier([]byte(password), srpmod.Signed, salt)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := vauth.GenerateVerifier(2048)
	if err != nil {
		t.Fatal(err)
	}
	token := alice.ok("POST", "/drive/shares/"+shareID+"/urls", J{"CreatorEmail": "alice@example.test", "Permissions": 4, "Flags": 2,
		"UrlPasswordSalt": base64.StdEncoding.EncodeToString(salt), "SharePasswordSalt": "c2FsdA==",
		"SRPVerifier": base64.StdEncoding.EncodeToString(verifier), "SRPModulusID": srpmod.ID,
		"SharePassphraseKeyPacket": "kp", "Password": "encrypted-password"})["ShareURL"].(J)["Token"].(string)

	id := a.ok("GET", "/api/users?q=alice", nil)["Users"].([]any)[0].(J)["ID"].(string)
	a.ok("POST", "/api/users/"+id+"/suspend", nil)
	anon := &client{t: t, base: alice.base}
	if status, _ := anon.call("GET", "/drive/urls/"+token+"/info", nil); status == 200 {
		t.Fatal("a suspended account's public link still opens")
	}
	a.ok("POST", "/api/users/"+id+"/unsuspend", nil)
	if status, res := publicLogin(anon, token, password); status != 200 {
		t.Fatalf("public link after unsuspension: %d %v", status, res)
	}
}

func TestAdminAuditLog(t *testing.T) {
	c, st, _, a := newAdminServer(t, server.Config{})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	if status, res := c.login("alice", "correct horse"); status != 200 {
		t.Fatalf("sign-in: %d %v", status, res)
	}
	var id string
	st.SystemQ("test").QueryRow(`SELECT id FROM users WHERE name='alice'`).Scan(&id)
	a.ok("PUT", "/api/users/"+id+"/quota", J{"MaxSpace": 2 << 30})

	res := a.ok("GET", "/api/audit", nil)
	evs := res["Events"].([]any)
	if res["Total"] != float64(3) || len(evs) != 3 {
		t.Fatalf("audit log: %v", res)
	}
	// Newest first: the operator's quota change, alice's sign-in, then the
	// operator's own sign-in to the panel.
	if e := evs[0].(J); e["Action"] != "operator.user_quota" || e["ActorID"] != "operator" || e["Target"] != "user="+id+",max_space=2147483648" {
		t.Fatalf("operator event: %v", e)
	}
	if e := evs[1].(J); e["Actor"] != "alice" || e["ActorID"] != id || e["Time"].(float64) == 0 {
		t.Fatalf("sign-in event: %v", e)
	}
	if e := evs[2].(J); e["Action"] != "operator.sign_in" || e["TenantID"] != "operator" {
		t.Fatalf("panel sign-in event: %v", e)
	}
	for q, want := range map[string]int{"alice": 1, id: 2, "operator.": 2, "OPERATOR.user": 1, "nothing": 0, "%": 0} {
		if got := a.ok("GET", "/api/audit?q="+url.QueryEscape(q), nil)["Events"].([]any); len(got) != want {
			t.Fatalf("search %q: %d events, want %d", q, len(got), want)
		}
	}
}

func TestLogRetention(t *testing.T) {
	now := time.Unix(2_000_000_000, 0)
	_, st, srv := newServerWith(t, server.Config{Now: func() time.Time { return now }, ActivityRetention: 24 * time.Hour})
	old, recent := now.Add(-366*24*time.Hour).Unix(), now.Add(-2*time.Hour).Unix()
	for _, at := range []int64{old, old, recent} {
		if _, err := st.SystemQ("test").Exec(`INSERT INTO audit_events(tenant_id,time,action) VALUES('t',?,'x')`, at); err != nil {
			t.Fatal(err)
		}
	}
	for _, at := range []int64{now.Add(-25 * time.Hour).Unix(), recent} {
		if _, err := st.SystemQ("test").Exec(`INSERT INTO activity(volume_id,link_id,action,created) VALUES('v','l','rename',?)`, at); err != nil {
			t.Fatal(err)
		}
	}
	audit, activity, err := srv.PruneLogs(context.Background())
	if err != nil || audit != 2 || activity != 1 {
		t.Fatalf("pruned %d audit, %d activity: %v", audit, activity, err)
	}
	var n int
	st.SystemQ("test").QueryRow(`SELECT (SELECT COUNT(*) FROM audit_events) + (SELECT COUNT(*) FROM activity)`).Scan(&n)
	if n != 2 {
		t.Fatalf("rows left: %d", n)
	}
}

func TestAdminOrganizationSuspendAndDelete(t *testing.T) {
	c, st, _, a := newAdminServer(t, server.Config{})
	ids := map[string]string{}
	for _, name := range []string{"owner", "member", "outsider"} {
		if _, err := account.Create(st, account.Params{Name: name, Email: name + "@acme.test", Password: []byte("password"), MaxSpace: 1 << 30}); err != nil {
			t.Fatal(err)
		}
		var id string
		st.SystemQ("test").QueryRow(`SELECT id FROM users WHERE name=?`, name).Scan(&id)
		ids[name] = id
	}
	for _, q := range []string{
		`INSERT INTO organizations(id,name,created) VALUES('org1','Acme',100)`,
		`INSERT INTO org_members(id,org_id,user_id,role,private,owner,created) VALUES('m1','org1','` + ids["owner"] + `',2,0,1,100)`,
		`INSERT INTO org_members(id,org_id,user_id,role,private,owner,created) VALUES('m2','org1','` + ids["member"] + `',1,0,0,100)`,
		`INSERT INTO org_members(id,org_id,user_id,role,private,state,invite_email,created) VALUES('m3','org1',NULL,1,1,2,'new@acme.test',100)`,
	} {
		if _, err := st.SystemQ("test").Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if status, res := c.login("member", "password"); status != 200 {
		t.Fatalf("sign-in: %d %v", status, res)
	}
	count := func(q string, args ...any) (n int) {
		t.Helper()
		if err := st.SystemQ("test").QueryRow(q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// Suspend: every account of the organization, and only those.
	a.ok("POST", "/api/organizations/org1/suspend", nil)
	if n := count(`SELECT COUNT(*) FROM users WHERE suspended<>0`); n != 2 {
		t.Fatalf("suspended accounts: %d", n)
	}
	if n := count(`SELECT COUNT(*) FROM sessions WHERE user_id=?`, ids["member"]); n != 0 {
		t.Fatalf("sessions left after suspending: %d", n)
	}
	if status, res := c.login("member", "password"); status == 200 {
		t.Fatalf("a suspended organization's user signed in: %v", res)
	}
	if status, res := c.login("outsider", "password"); status != 200 {
		t.Fatalf("an account outside the organization: %d %v", status, res)
	}
	if o := a.ok("GET", "/api/organizations", nil)["Organizations"].([]any)[0].(J); o["Suspended"] != true || o["SuspendedMembers"] != float64(2) {
		t.Fatalf("organization: %v", o)
	}
	a.ok("POST", "/api/organizations/org1/unsuspend", nil)
	if status, res := c.login("member", "password"); status != 200 {
		t.Fatalf("after unsuspending: %d %v", status, res)
	}
	a.want(http.StatusNotFound, "POST", "/api/organizations/nope/suspend", nil)

	// Delete: the name must be confirmed; then the organization, its
	// accounts and its invitation are gone, and nobody else's.
	a.want(http.StatusBadRequest, "DELETE", "/api/organizations/org1?confirm=acm", nil)
	a.ok("DELETE", "/api/organizations/org1?confirm=Acme", nil)
	if n := count(`SELECT (SELECT COUNT(*) FROM organizations WHERE id='org1') + (SELECT COUNT(*) FROM org_members WHERE org_id='org1')
		+ (SELECT COUNT(*) FROM users WHERE name IN ('owner','member')) + (SELECT COUNT(*) FROM sessions WHERE user_id IN (?,?))`, ids["owner"], ids["member"]); n != 0 {
		t.Fatalf("rows left after deleting the organization: %d", n)
	}
	if n := count(`SELECT COUNT(*) FROM users WHERE name='outsider'`); n != 1 {
		t.Fatal("deleting an organization deleted an account outside it")
	}
	a.want(http.StatusNotFound, "DELETE", "/api/organizations/org1?confirm=Acme", nil)
	if n := count(`SELECT COUNT(*) FROM audit_events WHERE action IN ('operator.org_suspend','operator.org_unsuspend','operator.org_delete')`); n != 3 {
		t.Fatalf("audit rows: %d", n)
	}
}
