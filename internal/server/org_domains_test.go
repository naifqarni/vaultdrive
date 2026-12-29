package server_test

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ProtonMail/go-srp"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// fakeDNS answers the custom-domain DNS check.
type fakeDNS struct {
	mu    sync.Mutex
	addrs map[string][]string
	cname map[string]string
}

func (f *fakeDNS) LookupHost(_ context.Context, host string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if a, ok := f.addrs[host]; ok {
		return a, nil
	}
	if c, ok := f.cname[host]; ok {
		if a, ok := f.addrs[c]; ok {
			return a, nil
		}
	}
	return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
}

func (f *fakeDNS) LookupCNAME(_ context.Context, host string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c, ok := f.cname[host]; ok {
		return c + ".", nil
	}
	if _, ok := f.addrs[host]; ok {
		return host + ".", nil
	}
	return "", &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
}

func (f *fakeDNS) set(host string, addrs ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.addrs[host] = addrs
}

// onHost is c sending its requests with another Host header.
func onHost(c *client, host string) *client {
	h := *c
	h.host = host
	return &h
}

// rawGet sends a GET and returns the status and body.
func rawGet(t *testing.T, u string, header map[string]string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", u, nil)
	for k, v := range header {
		if k == "Host" {
			req.Host = v
			continue
		}
		req.Header.Set(k, v)
	}
	ssoBrowserSend(req, "")
	res, err := noRedirect.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	ssoBrowserSaw(req, res)
	b, _ := io.ReadAll(res.Body)
	if loc := res.Header.Get("Location"); loc != "" {
		return res.StatusCode, loc
	}
	return res.StatusCode, string(b)
}

// orgDomainSetup is a server at drive.vault.test with two organizations,
// Acme (alice) and Rival (mallory), and a fake DNS.
type orgDomainSetup struct {
	c              *client
	admin          *adminClient
	dns            *fakeDNS
	certs          *fakeCerts
	mails          fakeMailer
	alice, mallory *client
	acme, rival    string // organization IDs
	st             *store.Store
	srv            *server.Server
}

func newOrgDomainSetup(t *testing.T) *orgDomainSetup {
	t.Helper()
	dns := &fakeDNS{addrs: map[string][]string{"drive.vault.test": {"203.0.113.5", "2001:db8::5"}}, cname: map[string]string{}}
	mails := make(fakeMailer, 8)
	certs := &fakeCerts{noCert: map[string]bool{}}
	c, st, srv, admin := newAdminServer(t, server.Config{PublicURL: "https://drive.vault.test", Resolver: dns, Mailer: mails, SignupQuota: 1 << 20, CertCheck: certs.check})
	s := &orgDomainSetup{certs: certs, c: c, admin: admin, dns: dns, mails: mails, alice: c, mallory: c.as("", ""), st: st, srv: srv}
	for _, u := range []struct {
		c                *client
		name, email, org string
	}{{s.alice, "alice", "alice@acme.test", "Acme"}, {s.mallory, "mallory", "mallory@rival.test", "Rival"}} {
		if _, err := account.Create(st, account.Params{Name: u.name, Email: u.email, Password: []byte("correct horse"), MaxSpace: 64 << 20}); err != nil {
			t.Fatal(err)
		}
		if status, _ := u.c.login(u.name, "correct horse"); status != 200 {
			t.Fatalf("login %s", u.name)
		}
		giveOrgKey(t, u.c, "correct horse", u.org)
	}
	for _, o := range admin.ok("GET", "/api/organizations", nil)["Organizations"].([]any) {
		switch o.(J)["Name"] {
		case "Acme":
			s.acme = o.(J)["ID"].(string)
		case "Rival":
			s.rival = o.(J)["ID"].(string)
		}
	}
	if s.acme == "" || s.rival == "" {
		t.Fatal("organizations not found")
	}
	return s
}

// fakeCerts answers the certificate check: every host has a certificate
// until 2027 except those in noCert.
type fakeCerts struct {
	mu     sync.Mutex
	noCert map[string]bool
	asked  []string
}

func (f *fakeCerts) check(_ context.Context, host string) (time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, host)
	if f.noCert[host] {
		return time.Time{}, errors.New("it does not answer over HTTPS")
	}
	return time.Date(2027, 3, 11, 0, 0, 0, 0, time.UTC), nil
}

func (s *orgDomainSetup) domainPath(org string) string {
	return "/api/organizations/" + org + "/domain"
}

// loginOn signs name in on host, and returns the status of POST auth.
func loginOn(c *client, host, name string) (int, J) {
	return onHost(c.as("", ""), host).login(name, "correct horse")
}

func TestOrgDomainAdminAPI(t *testing.T) {
	s := newOrgDomainSetup(t)
	a, acme := s.admin, s.domainPath(s.acme)

	a.want(404, "GET", "/api/organizations/nope/domain", nil)
	a.want(404, "PUT", "/api/organizations/nope/domain", J{"Domain": "nope.test"})
	if got := a.ok("GET", acme, nil); got["Domain"] != nil || got["Target"] != "drive.vault.test" {
		t.Fatalf("before: %v", got)
	}
	a.want(404, "POST", acme+"/check", nil)
	a.want(404, "DELETE", acme, nil)
	for _, bad := range []string{"", "https://acme.test", "acme", "acme..test", "-acme.test", "acme.test/x", "10.0.0.1", "ac me.test", "*.acme.test"} {
		a.want(400, "PUT", acme, J{"Domain": bad})
	}
	// The server's own hosts and domain are not an organization's.
	for _, own := range []string{"drive.vault.test", "vault.test", "account.vault.test", "docs-rts.vault.test"} {
		a.want(400, "PUT", acme, J{"Domain": own})
	}
	// Without the anti-forgery header nothing changes.
	a.noHeader = true
	a.want(403, "PUT", acme, J{"Domain": "acme.test"})
	a.noHeader = false

	got := a.ok("PUT", acme, J{"Domain": " Acme.Test. "})["Domain"].(J)
	if got["Domain"] != "acme.test" || got["Verified"] != false || got["SignInURL"] != "https://account.acme.test/" ||
		got["SSOCallbackURL"] != "https://account.acme.test/api/auth/sso/callback" || len(got["Hosts"].([]any)) != 11 ||
		got["Ours"] != false || got["Certificate"] != nil || got["DriveURL"] != "https://drive.acme.test/" {
		t.Fatalf("set: %v", got)
	}
	// One organization per domain, and no domain inside another's.
	for _, taken := range []string{"acme.test", "eu.acme.test"} {
		a.want(409, "PUT", s.domainPath(s.rival), J{"Domain": taken})
	}
	// A subdomain of the server's own domain is fine.
	a.ok("PUT", s.domainPath(s.rival), J{"Domain": "rival.vault.test"})

	// The DNS check: nothing there yet.
	got = a.ok("POST", acme+"/check", nil)["Domain"].(J)
	if got["Verified"] != false || !strings.Contains(got["CheckError"].(string), "drive.acme.test does not resolve") || got["CheckTime"] == float64(0) {
		t.Fatalf("check without records: %v", got)
	}
	// Somewhere else.
	s.dns.set("drive.acme.test", "198.51.100.7")
	got = a.ok("POST", acme+"/check", nil)["Domain"].(J)
	if got["Verified"] != false || !strings.Contains(got["CheckError"].(string), "points at 198.51.100.7") {
		t.Fatalf("check with a wrong address: %v", got)
	}
	// drive as a CNAME to the server, account with its addresses.
	delete(s.dns.addrs, "drive.acme.test")
	s.dns.cname["drive.acme.test"] = "drive.vault.test"
	s.dns.set("account.acme.test", "203.0.113.5", "::ffff:203.0.113.5")
	got = a.ok("POST", acme+"/check", nil)["Domain"].(J)
	if got["Verified"] != true || got["CheckError"] != "" {
		t.Fatalf("check: %v", got)
	}
	// Verified: every host's certificate is checked.
	cert := a.ok("GET", acme, nil)["Domain"].(J)["Certificate"].(J)
	if cert["State"] != "valid" || cert["Expires"] != float64(time.Date(2027, 3, 11, 0, 0, 0, 0, time.UTC).Unix()) || len(cert["Missing"].([]any)) != 0 {
		t.Fatalf("certificate: %v", cert)
	}
	s.certs.mu.Lock()
	s.certs.noCert["docs-editor.acme.test"], s.certs.asked = true, nil
	s.certs.mu.Unlock()
	cert = a.ok("GET", acme, nil)["Domain"].(J)["Certificate"].(J)
	if cert["State"] != "missing" || fmt.Sprint(cert["Missing"]) != "[docs-editor.acme.test]" ||
		!strings.Contains(fmt.Sprint(cert["Problems"]), "docs-editor.acme.test: it does not answer over HTTPS") || len(s.certs.asked) != 11 {
		t.Fatalf("a missing certificate: %v %v", cert, s.certs.asked)
	}
	// The panel can skip the check.
	if got := a.ok("GET", acme+"?certificate=0", nil)["Domain"].(J); got["Certificate"] != nil {
		t.Fatalf("without the check: %v", got)
	}
	// The list the certificate script reads.
	list := a.ok("GET", "/api/domains", nil)["Domains"].([]any)
	if len(list) != 2 || list[0].(J)["Domain"] != "acme.test" || list[0].(J)["Verified"] != true || list[0].(J)["Organization"] != "Acme" ||
		len(list[0].(J)["Hosts"].([]any)) != 11 || list[1].(J)["Domain"] != "rival.vault.test" || list[1].(J)["Verified"] != false {
		t.Fatalf("domains: %v", list)
	}
	if got := a.ok("GET", s.domainPath(s.rival), nil); got["Domain"].(J)["Ours"] != true || got["CustomerParent"] != "vault.test" {
		t.Fatalf("a subdomain of ours: %v", got)
	}
	// Setting the same domain again keeps the check; another starts over.
	if got = a.ok("PUT", acme, J{"Domain": "acme.test"})["Domain"].(J); got["Verified"] != true {
		t.Fatalf("same domain again: %v", got)
	}
	if got = a.ok("PUT", acme, J{"Domain": "acme2.test"})["Domain"].(J); got["Verified"] != false || got["CheckTime"] != float64(0) {
		t.Fatalf("new domain: %v", got)
	}
	a.ok("DELETE", acme, nil)
	if got := a.ok("GET", acme, nil); got["Domain"] != nil {
		t.Fatalf("after delete: %v", got)
	}

	// Every change is in the operator's audit log.
	events := a.ok("GET", "/api/audit?q=operator.org_domain", nil)
	if n := len(events["Events"].([]any)); n < 6 {
		t.Fatalf("audited domain changes: %d %v", n, events)
	}

}

func TestOrgDomainCheckNeedsPublicURL(t *testing.T) {
	dns := &fakeDNS{addrs: map[string][]string{}, cname: map[string]string{}}
	c, st, _, a := newAdminServer(t, server.Config{Resolver: dns})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@acme.test", Password: []byte("correct horse"), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	if status, _ := c.login("alice", "correct horse"); status != 200 {
		t.Fatal("login")
	}
	c.ok("PUT", "/core/v4/organizations/name", J{"Name": "Acme"})
	id := a.ok("GET", "/api/organizations", nil)["Organizations"].([]any)[0].(J)["ID"].(string)
	a.ok("PUT", "/api/organizations/"+id+"/domain", J{"Domain": "acme.test"})
	got := a.ok("POST", "/api/organizations/"+id+"/domain/check", nil)["Domain"].(J)
	if got["Verified"] != false || !strings.Contains(got["CheckError"].(string), "public URL") {
		t.Fatalf("check without a public URL: %v", got)
	}
}

// verify gives org the domain and makes its DNS check pass.
func (s *orgDomainSetup) verify(t *testing.T, org, domain string) {
	t.Helper()
	s.dns.set("drive."+domain, "203.0.113.5")
	s.dns.set("account."+domain, "203.0.113.5")
	s.admin.ok("PUT", s.domainPath(org), J{"Domain": domain})
	if got := s.admin.ok("POST", s.domainPath(org)+"/check", nil)["Domain"].(J); got["Verified"] != true {
		t.Fatalf("check %s: %v", domain, got)
	}
}

func TestOrgDomainSignIn(t *testing.T) {
	s := newOrgDomainSetup(t)

	// An unverified domain changes nothing.
	s.admin.ok("PUT", s.domainPath(s.acme), J{"Domain": "acme.test"})
	if status, _ := loginOn(s.c, "drive.acme.test", "mallory"); status != 200 {
		t.Fatal("an unverified domain restricted sign-in")
	}

	s.verify(t, s.acme, "acme.test")
	// Acme's people sign in on its hosts, and on the main host.
	for _, host := range []string{"account.acme.test", "drive.acme.test", "ACCOUNT.Acme.Test:8443", "acme.test", "drive.vault.test", ""} {
		if status, res := loginOn(s.c, host, "alice@acme.test"); status != 200 {
			t.Fatalf("alice on %q: %d %v", host, status, res)
		}
	}
	// Anyone else on Acme's hosts is told what an unknown name is told.
	for _, host := range []string{"account.acme.test", "drive.acme.test", "Docs-RTS.acme.test.", "acme.test:443"} {
		anon := onHost(s.c.as("", ""), host)
		info := anon.ok("POST", "/core/v4/auth/info", J{"Username": "mallory", "Intent": "Proton"})
		unknown := anon.ok("POST", "/core/v4/auth/info", J{"Username": "nobody-here", "Intent": "Proton"})
		if info["Modulus"] == nil || info["Salt"] == nil || unknown["Modulus"] == nil {
			t.Fatalf("info for mallory on %s: %v", host, info)
		}
		if status, res := loginOn(s.c, host, "mallory"); status != 422 || res["Code"] != float64(8002) {
			t.Fatalf("mallory on %s: %d %v", host, status, res)
		}
	}
	// Hosts that are not one of Acme's apps are not Acme's.
	for _, host := range []string{"evil.acme.test", "drive.eu.acme.test", "drive.vault.test", "notacme.test"} {
		if status, res := loginOn(s.c, host, "mallory"); status != 200 {
			t.Fatalf("mallory on %s: %d %v", host, status, res)
		}
	}

	// A password proof made for the main host does not sign in on Acme's.
	main := s.c.as("", "")
	info := main.ok("POST", "/core/v4/auth/info", J{"Username": "mallory", "Intent": "Proton"})
	auth, err := srp.NewAuth(4, "mallory", []byte("correct horse"), info["Salt"].(string), info["Modulus"].(string), info["ServerEphemeral"].(string))
	if err != nil {
		t.Fatal(err)
	}
	proofs, _ := auth.GenerateProofs(2048)
	onHost(main, "drive.acme.test").refused("POST", "/core/v4/auth", J{"Username": "mallory", "SRPSession": info["SRPSession"],
		"ClientEphemeral": base64.StdEncoding.EncodeToString(proofs.ClientEphemeral), "ClientProof": base64.StdEncoding.EncodeToString(proofs.ClientProof)}, 422, 8002)

	// Once Rival has a domain of its own, its people sign in there; on
	// Acme's hosts they are still told what an unknown name is told, which
	// says nothing about where their account is (docs/isolation.md).
	s.verify(t, s.rival, "rival.vault.test")
	for _, c := range []struct{ host, name string }{{"account.acme.test", "mallory@rival.test"}, {"drive.rival.vault.test", "alice"}} {
		anon := onHost(s.c.as("", ""), c.host)
		status, res := anon.call("POST", "/core/v4/auth/info", J{"Username": c.name, "Intent": "Proton"})
		if status != 200 || res["Details"] != nil || res["Modulus"] == nil {
			t.Fatalf("%s on %s: %d %v", c.name, c.host, status, res)
		}
		if status, _ := loginOn(s.c, c.host, c.name); status == 200 {
			t.Fatalf("%s signed in on %s", c.name, c.host)
		}
	}
	if status, res := loginOn(s.c, "drive.rival.vault.test", "mallory"); status != 200 {
		t.Fatalf("mallory on her own host: %d %v", status, res)
	}

	// The session cookies a web app gets on Acme's host are that host's own.
	if status, _ := loginOn(s.c, "account.acme.test", "alice"); status != 200 {
		t.Fatal("alice")
	}
	alice := s.c.as("", "")
	login := onHost(alice, "account.acme.test")
	_, out := login.login("alice", "correct horse")
	req, _ := http.NewRequest("POST", s.c.base+"/api/auth/v4/cookies", strings.NewReader(fmt.Sprintf(`{"UID":%q,"RefreshToken":%q,"State":"s","Persistent":0}`, login.uid, out["RefreshToken"])))
	req.Host = "account.acme.test"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-pm-uid", login.uid)
	req.Header.Set("Authorization", "Bearer "+login.tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	cookies := resp.Header.Values("Set-Cookie")
	if resp.StatusCode != 200 || len(cookies) == 0 {
		t.Fatalf("cookies: %d %v", resp.StatusCode, cookies)
	}
	for _, ck := range cookies {
		if strings.Contains(strings.ToLower(ck), "domain=") {
			t.Fatalf("a session cookie is not host-only: %s", ck)
		}
	}

	// Removing the domain lifts the restriction at once.
	s.admin.ok("DELETE", s.domainPath(s.acme), nil)
	if status, _ := loginOn(s.c, "drive.acme.test", "mallory"); status != 200 {
		t.Fatal("a removed domain still restricts sign-in")
	}
}

// On an organization's host, any name typed goes to its identity provider,
// except accounts with a password; the page's button goes there without one.
func TestOrgDomainSingleSignOn(t *testing.T) {
	idp := newFakeIdP(t)
	s := newOrgDomainSetup(t)
	s.verify(t, s.acme, "acme.test")
	s.admin.ok("PUT", "/api/organizations/"+s.acme+"/sso", J{"Domain": "acme.test", "Issuer": idp.URL, "ClientID": "vaultdrive", "ClientSecret": "idp-secret"})
	main, acmeHost, rivalHost := s.c.as("", ""), onHost(s.c.as("", ""), "account.acme.test"), onHost(s.c.as("", ""), "account.rival.test")

	// Any name on Acme's host; only Acme's addresses elsewhere.
	if res := acmeHost.ok("POST", "/auth/v4/info", J{"Username": "bob", "Intent": "Auto"}); res["SSOChallengeToken"] == nil {
		t.Fatalf("a bare name on Acme's host: %v", res)
	}
	if res := acmeHost.ok("POST", "/auth/v4/info", J{"Username": "bob@gmail.test", "Intent": "SSO"}); res["SSOChallengeToken"] == nil {
		t.Fatalf("another domain's address on Acme's host: %v", res)
	}
	if res := main.ok("POST", "/auth/v4/info", J{"Username": "bob", "Intent": "Auto"}); res["Modulus"] == nil {
		t.Fatalf("a bare name on the main host: %v", res)
	}
	// Proton's own intent and password accounts keep the password.
	if res := acmeHost.ok("POST", "/auth/v4/info", J{"Username": "bob", "Intent": "Proton"}); res["Modulus"] == nil {
		t.Fatalf("intent Proton: %v", res)
	}
	for _, name := range []string{"alice", "alice@acme.test"} {
		if res := acmeHost.ok("POST", "/auth/v4/info", J{"Username": name, "Intent": "Auto"}); res["Modulus"] == nil {
			t.Fatalf("%s keeps her password: %v", name, res)
		}
	}
	// Acme's provider is never offered on another organization's host.
	s.verify(t, s.rival, "rival.test")
	rivalHost.refused("POST", "/auth/v4/info", J{"Username": "bob@acme.test", "Intent": "SSO"}, 422, 8100)

	// Bob signs in through Acme's provider on Acme's host, and comes back there.
	signIn := func() string {
		t.Helper()
		challenge := acmeHost.ok("POST", "/auth/v4/info", J{"Username": "bob", "Intent": "Auto"})["SSOChallengeToken"].(string)
		status, loc := rawGet(t, s.c.base+"/api/auth/sso/"+challenge, map[string]string{"Host": "account.acme.test"})
		u, _ := url.Parse(loc)
		q := u.Query()
		if status != 302 || q.Get("redirect_uri") != "https://account.acme.test/api/auth/sso/callback" || q.Get("login_hint") != "bob" {
			t.Fatalf("start: %d %v", status, loc)
		}
		code := string(randomToken())
		idp.mu.Lock()
		idp.codes[code] = idpGrant{challenge: q.Get("code_challenge"), nonce: q.Get("nonce"), redirect: q.Get("redirect_uri"),
			claims: J{"email": "bob@acme.test", "email_verified": true, "name": "Bob"}}
		idp.mu.Unlock()
		status, loc = rawGet(t, s.c.base+"/api/auth/sso/callback?code="+url.QueryEscape(code)+"&state="+url.QueryEscape(q.Get("state")),
			map[string]string{"Host": "account.acme.test"})
		if status != 302 || !strings.HasPrefix(loc, "https://account.acme.test/sso/login#") {
			t.Fatalf("callback: %d %v", status, loc)
		}
		u, _ = url.Parse(loc)
		frag, _ := url.ParseQuery(u.Fragment)
		return frag.Get("token")
	}
	// Its answer is not taken on another organization's host.
	rivalHost.refused("POST", "/core/v4/auth", J{"SSOResponseToken": signIn()}, 422, 8002)
	sess := acmeHost.ok("POST", "/core/v4/auth", J{"SSOResponseToken": signIn()})
	bob := acmeHost.as(sess["UID"].(string), sess["AccessToken"].(string))
	if u := bob.ok("GET", "/core/v4/users", nil)["User"].(J); u["Email"] != "bob@acme.test" {
		t.Fatalf("bob: %v", u)
	}

	// With its own address, Acme's email domain no longer sends anyone to
	// its provider on the main host: it may be a public one, like gmail.com.
	if res := main.ok("POST", "/auth/v4/info", J{"Username": "carl@acme.test", "Intent": "Auto"}); res["SSOChallengeToken"] != nil {
		t.Fatalf("Acme's domain on the main host: %v", res)
	}

	// Acme's sign-in page shows a "Sign in with single sign-on" button
	// (?check=1); pressed, it goes to its provider without an address, and
	// the answer comes back to this tab as a redirect sign-in. Nothing goes
	// there on its own: the sign-in page itself is a static page.
	for host, want := range map[string]string{"account.acme.test": `{"Required":false,"SSO":true}`, "account.vault.test": `{"Required":false,"SSO":false}`, "account.rival.test": `{"Required":false,"SSO":false}`} {
		if status, body := rawGet(t, s.c.base+"/api/auth/sso/org?check=1", map[string]string{"Host": host}); status != 200 || strings.TrimSpace(body) != want {
			t.Errorf("check on %s: %d %s", host, status, body)
		}
	}
	// Where the organization requires it, the button is the page's main action.
	if _, err := s.st.DB.Exec(`UPDATE sso_providers SET required=1 WHERE org_id=?`, s.acme); err != nil {
		t.Fatal(err)
	}
	if _, body := rawGet(t, s.c.base+"/api/auth/sso/org?check=1", map[string]string{"Host": "account.acme.test"}); strings.TrimSpace(body) != `{"Required":true,"SSO":true}` {
		t.Errorf("check with single sign-on required: %s", body)
	}
	// And the sign-in answers do not tell Acme's members apart, nor another
	// organization's accounts: a member with a password, by name or by
	// address, gets what a name nobody has gets. Only the owner is asked for
	// a password.
	if _, err := account.Create(s.st, account.Params{Name: "carol", Email: "carol@acme.test", Password: []byte("correct horse"), MaxSpace: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.st.SystemQ("test").Exec(`INSERT INTO org_members(id,org_id,user_id,role,private,created) VALUES('m-carol',?,(SELECT id FROM users WHERE name='carol'),1,1,1)`, s.acme); err != nil {
		t.Fatal(err)
	}
	for i, state := range []int{0, 2} { // disabled and invited members too
		name := []string{"dis", "inv"}[i]
		if _, err := account.Create(s.st, account.Params{Name: name, Email: name + "@acme.test", Password: []byte("correct horse"), MaxSpace: 1 << 20}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.st.SystemQ("test").Exec(`INSERT INTO org_members(id,org_id,user_id,role,private,created,state) VALUES(?,?,(SELECT id FROM users WHERE name=?),1,1,1,?)`, "m-"+name, s.acme, name, state); err != nil {
			t.Fatal(err)
		}
	}
	for _, intent := range []string{"Auto", "SSO"} {
		for _, name := range []string{"carol", "carol@acme.test", "dis", "dis@acme.test", "inv", "inv@acme.test", "nobody", "nobody@acme.test", "mallory", "mallory@rival.test", "nobody@rival.test"} {
			if res := acmeHost.ok("POST", "/auth/v4/info", J{"Username": name, "Intent": intent}); res["SSOChallengeToken"] == nil || len(res) != 2 {
				t.Errorf("%s (%s) with single sign-on required: %v", name, intent, res)
			}
		}
	}
	if res := acmeHost.ok("POST", "/auth/v4/info", J{"Username": "alice", "Intent": "Auto"}); res["Modulus"] == nil {
		t.Errorf("the owner with single sign-on required: %v", res)
	}
	if _, err := s.st.DB.Exec(`UPDATE sso_providers SET required=0 WHERE org_id=?`, s.acme); err != nil {
		t.Fatal(err)
	}
	// No company sign-in: the "Sign-in failed" page, without a way back on
	// the server's main address (there is no organization page to go to).
	if status, body := rawGet(t, s.c.base+"/api/auth/sso/org", map[string]string{"Host": "account.vault.test"}); status != 404 || strings.Contains(body, "Back to sign-in") {
		t.Errorf("company sign-in on the main host: %d %s", status, body)
	}
	if status, body := rawGet(t, s.c.base+"/api/auth/sso/org", map[string]string{"Host": "account.rival.test"}); status != 404 ||
		!strings.Contains(body, `<a href="https://account.rival.test/login">Back to sign-in</a>`) {
		t.Errorf("company sign-in on an organization without one: %d %s", status, body)
	}
	status, loc := rawGet(t, s.c.base+"/api/auth/sso/org", map[string]string{"Host": "account.acme.test"})
	u, _ := url.Parse(loc)
	q := u.Query()
	if status != 302 || !strings.HasPrefix(loc, idp.URL) || q.Get("redirect_uri") != "https://account.acme.test/api/auth/sso/callback" || q.Has("login_hint") {
		t.Fatalf("company sign-in start: %d %v", status, loc)
	}
	code := string(randomToken())
	idp.mu.Lock()
	idp.codes[code] = idpGrant{challenge: q.Get("code_challenge"), nonce: q.Get("nonce"), redirect: q.Get("redirect_uri"),
		claims: J{"email": "dora@acme.test", "email_verified": true, "name": "Dora"}}
	idp.mu.Unlock()
	status, loc = rawGet(t, s.c.base+"/api/auth/sso/callback?code="+url.QueryEscape(code)+"&state="+url.QueryEscape(q.Get("state")),
		map[string]string{"Host": "account.acme.test"})
	if status != 302 || !strings.HasPrefix(loc, "https://account.acme.test/sso/login?flow=redirect#token=") || strings.Contains(loc, "uid=") {
		t.Fatalf("company sign-in callback: %d %v", status, loc)
	}
	u, _ = url.Parse(loc)
	frag, _ := url.ParseQuery(u.Fragment)
	sess = acmeHost.ok("POST", "/core/v4/auth", J{"SSOResponseToken": frag.Get("token")})
	dora := acmeHost.as(sess["UID"].(string), sess["AccessToken"].(string))
	if u := dora.ok("GET", "/core/v4/users", nil)["User"].(J); u["Email"] != "dora@acme.test" {
		t.Fatalf("dora: %v", u)
	}
}

// Caddy's on-demand TLS question.
func TestOrgDomainTLSAsk(t *testing.T) {
	s := newOrgDomainSetup(t)
	s.verify(t, s.acme, "acme.test")
	s.admin.ok("PUT", s.domainPath(s.rival), J{"Domain": "rival.test"}) // not verified
	ask := func(host string, header map[string]string) int {
		t.Helper()
		status, _ := rawGet(t, s.c.base+"/internal/tls/ask?domain="+url.QueryEscape(host), header)
		return status
	}
	for host, want := range map[string]int{
		"acme.test": 200, "drive.acme.test": 200, "ACCOUNT.ACME.TEST": 200, "docs-rts.acme.test": 200, "docs-editor.acme.test": 200,
		"office.acme.test": 200,
		"drive.vault.test": 200, "account.vault.test": 200,
		"evil.acme.test": 404, "drive.eu.acme.test": 404, "drive.rival.test": 404, "rival.test": 404, "vault.test": 404,
		"example.com": 404, "": 404,
	} {
		if got := ask(host, nil); got != want {
			t.Errorf("ask %q: %d, want %d", host, got, want)
		}
	}
	// Only the proxy itself asks: not through it, not under /api.
	if got := ask("drive.acme.test", map[string]string{"X-Forwarded-For": "198.51.100.9"}); got != 404 {
		t.Errorf("ask through a proxy: %d", got)
	}
	if status, _ := rawGet(t, s.c.base+"/api/internal/tls/ask?domain=drive.acme.test", nil); status != 404 {
		t.Errorf("ask under /api: %d", status)
	}
}

// Links in mail follow the host the action was taken on.
func TestOrgDomainMailLinks(t *testing.T) {
	s := newOrgDomainSetup(t)
	s.verify(t, s.acme, "acme.vault.test")
	invite := func(c *client, email string) sentMail {
		t.Helper()
		c.ok("POST", "/core/v4/members", J{"Name": "Ali", "MaxSpace": 1 << 20, "MaxVPN": 0, "MaxAI": 0, "TemporaryPassword": false,
			"Invitation": J{"Email": email, "Data": `{"Address":"` + email + `","Revision":1}`, "Signature": "sig", "PrivateIntent": false}})
		return s.mails.next(t)
	}
	// The invitee joins Acme, so their link is Acme's whichever host the
	// administrator used: the main one (before Acme's own address is used,
	// which closes the main one to Acme, org_home.go), then Acme's.
	if m := invite(s.alice, "bo@company.example"); !strings.Contains(m.body, "https://account.acme.vault.test/join#token=") {
		t.Fatalf("invitation from the main host: %s", m.body)
	}
	if m := invite(onHost(s.alice, "drive.acme.vault.test"), "ali@company.example"); !strings.Contains(m.body, "https://account.acme.vault.test/join#token=") {
		t.Fatalf("invitation from Acme's host: %s", m.body)
	}
	// A customer's own domain from before is not checked again once
	// verified, so links with tokens do not go there.
	s.admin.ok("DELETE", s.domainPath(s.acme), nil)
	s.verify(t, s.acme, "acme.test")
	if m := invite(onHost(s.alice, "drive.acme.test"), "cy@company.example"); !strings.Contains(m.body, "https://account.vault.test/join#token=") {
		t.Fatalf("invitation with a customer's own domain: %s", m.body)
	}
}

// Every kind of email with a link points at the address of the
// organization the recipient's account belongs to, and at the server's own
// for people outside one, whichever host the sender used.
func TestOrgDomainEveryMailLink(t *testing.T) {
	s := newOrgDomainSetup(t)
	s.verify(t, s.acme, "acme.vault.test")
	expect := func(what string, m sentMail, want string) {
		t.Helper()
		if !strings.Contains(m.body, want) {
			t.Errorf("%s: want a link starting %s in\n%s", what, want, m.body)
		}
		for _, l := range strings.Fields(m.body) {
			if strings.HasPrefix(l, "https://") && !strings.HasPrefix(l, want[:strings.Index(want[len("https://"):], "/")+len("https://")]) {
				t.Errorf("%s: another link host: %s", what, l)
			}
		}
	}
	alice := s.alice
	// People with personal accounts, outside any organization.
	carol := newPerson(t, s.st, s.c, "carol", "carol@mail.test")
	newPerson(t, s.st, s.c, "erin", "erin@mail.test")

	// Sharing a drive item with someone who has an account, and inviting
	// someone who has none yet to sign up.
	cv, croot := carol.bootstrap()
	cshare := carol.newShare(cv, carol.folder(cv, croot, "shared"))
	carol.ok("POST", "/drive/v2/shares/"+cshare+"/invitations", J{"Invitation": J{"InviterEmail": "carol@mail.test", "InviteeEmail": "erin@mail.test",
		"Permissions": 4, "KeyPacket": "a3A=", "KeyPacketSignature": "kps"}})
	expect("share invitation", s.mails.next(t), "https://drive.vault.test/shared-with-me")
	v, root := alice.bootstrap()
	shareID := alice.newShare(v, alice.folder(v, root, "shared"))
	addr := alice.firstAddressID()
	alice.ok("POST", "/drive/v2/shares/"+shareID+"/external-invitations", J{"ExternalInvitation": J{"InviterAddressID": addr,
		"InviteeEmail": "dave@mail.test", "Permissions": 4, "ExternalInvitationSignature": "sig"}, "EmailDetails": J{"ItemName": "Plans"}})
	expect("invitation to sign up", s.mails.next(t), "https://account.vault.test/drive/signup?email=")

	// Sharing a calendar.
	calID, _ := carol.newCalendar("Team")
	carol.ok("POST", "/calendar/v1/"+calID+"/members", shareCalendarBody(carol.firstAddressID(), 96, "erin@mail.test"))
	expect("calendar share", s.mails.next(t), "https://calendar.vault.test/share?CalendarID=")

	// Inviting a member, from the main host and from Acme's (which, once
	// used, closes the main one to Acme's accounts, org_home.go).
	for i, c := range []*client{alice, onHost(alice, "drive.acme.vault.test")} {
		email := fmt.Sprintf("ali%d@company.example", i)
		c.ok("POST", "/core/v4/members", J{"Name": "Ali", "MaxSpace": 1 << 20, "MaxVPN": 0, "MaxAI": 0, "TemporaryPassword": false,
			"Invitation": J{"Email": email, "Data": `{"Address":"` + email + `","Revision":1}`, "Signature": "sig", "PrivateIntent": false}})
		expect("member invitation", s.mails.next(t), "https://account.acme.vault.test/join#token=")
	}

	// Reminders to the organization's members.
	sent := onHost(alice, "drive.acme.vault.test").ok("POST", "/core/v4/organizations/2fa/remind", nil)["Sent"].(float64)
	if sent < 1 {
		t.Fatal("no reminder sent")
	}
	for range int(sent) {
		expect("two-factor reminder", s.mails.next(t), "https://account.acme.vault.test")
	}

	// An activity digest to a member of Acme, and to someone outside.
	for who, want := range map[string]string{"alice": "https://drive.acme.vault.test/activity", "carol": "https://drive.vault.test/activity"} {
		var id string
		if err := s.st.DB.QueryRow(`SELECT id FROM users WHERE name=?`, who).Scan(&id); err != nil {
			t.Fatal(err)
		}
		body, err := s.srv.ActivityEmailBody(id)
		if err != nil {
			t.Fatal(err)
		}
		expect("activity email to "+who, sentMail{body: body}, want)
	}

	// The SSO callback the organization gives its identity provider.
	if got := onHost(alice, "drive.acme.vault.test").ok("GET", "/core/v4/organizations/sso", nil)["CallbackURL"]; got != "https://account.acme.vault.test/api/auth/sso/callback" {
		t.Errorf("SSO callback: %v", got)
	}

	// The operator makes an organization with its address under ours: the
	// address is checked at once, and the invitation uses it.
	s.dns.set("drive.beta.vault.test", "203.0.113.5", "2001:db8::5")
	for _, h := range []string{"account", "calendar", "docs", "docs-editor", "docs-rts", "office", "drive-api", "account-api", "calendar-api", "docs-api"} {
		s.dns.set(h+".beta.vault.test", "203.0.113.5", "2001:db8::5")
	}
	org := s.admin.ok("POST", "/api/organizations", J{"Name": "Beta", "AdminEmail": "boss@beta.example", "Domain": "beta.vault.test"})
	if org["Domain"] != "beta.vault.test" || org["DomainVerified"] != true {
		t.Fatalf("new organization's address: %v", org)
	}
	s.mails.none(t) // sent by the operator, once the address works
	s.admin.ok("POST", "/api/organizations/"+org["ID"].(string)+"/invite", nil)
	expect("first administrator's invitation", s.mails.next(t), "https://account.beta.vault.test/join#token=")
	s.admin.ok("POST", "/api/organizations/"+org["ID"].(string)+"/invite", nil)
	expect("invitation sent again", s.mails.next(t), "https://account.beta.vault.test/join#token=")
	// An address another organization uses is refused before anything is made.
	s.admin.want(409, "POST", "/api/organizations", J{"Name": "Gamma", "AdminEmail": "g@gamma.example", "Domain": "acme.vault.test"})
}

// A session is refused on another organization's host on every request,
// not only when signing in.
func TestOrgDomainSessionStaysHome(t *testing.T) {
	s := newOrgDomainSetup(t)
	s.verify(t, s.acme, "acme.test")
	onHost(s.alice, "drive.acme.test").ok("GET", "/core/v4/users", nil)
	s.mallory.ok("GET", "/core/v4/users", nil)
	onHost(s.mallory, "drive.acme.test").refused("GET", "/core/v4/users", nil, 401, 401)
}
