package server_test

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/keycloak"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// A realm the customer already runs in our Keycloak (for their other apps
// too) is attached, not made: only Drive's client is added to it, its
// settings and users are never changed, and removing the sign-in or the
// organization leaves it in place. Its admin group decides who administers
// the organization here.
func TestAttachedRealm(t *testing.T) {
	kc := newFakeKeycloak(t)
	c, st, srv, admin := newAdminServer(t, server.Config{SignupQuota: 1 << 20, PublicURL: "https://drive.vault.test", Keycloak: kc.client()})
	orgID := admin.ok("POST", "/api/organizations", J{"Name": "Acme", "AdminEmail": "dana@acme.test", "Invite": false})["ID"].(string)
	path := "/api/organizations/" + orgID + "/realm"

	theirs := &fakeRealm{rep: J{"realm": "Customer-Realm", "displayName": "Theirs"}, clients: map[string]J{
		"mgmt": {"id": "mgmt", "clientId": "realm-management"}, "chat": {"id": "chat", "clientId": "signal-bridge"}},
		secrets: map[string]string{}, users: map[string]*fakeKCUser{}, groups: map[string][]string{"drive-admins": {"kc-carol"}}}
	for _, u := range []struct{ id, email string }{{"kc-bob", "bob@gmail.test"}, {"kc-carol", "carol@gmail.test"}, {"kc-dave", "dave@gmail.test"}} {
		theirs.users[u.id] = &fakeKCUser{User: keycloak.User{ID: u.id, Username: u.email, Email: u.email, Enabled: true, EmailVerified: true}}
		theirs.order = append(theirs.order, u.id)
	}
	taken := &fakeRealm{rep: J{"realm": "taken"}, clients: map[string]J{"mgmt": {"id": "mgmt", "clientId": "realm-management"},
		"own": {"id": "own", "clientId": "vaultdrive", "redirectUris": []any{"https://theirs.example/cb"}}}, secrets: map[string]string{}, users: map[string]*fakeKCUser{}}
	kc.mu.Lock()
	kc.realms["Customer-Realm"], kc.realms["taken"] = theirs, taken
	kc.mu.Unlock()

	attach := J{"Realm": "Customer-Realm", "RealmDomains": "gmail.test", "AdminGroup": "drive-admins"}
	for name, tc := range map[string]struct {
		status int
		body   J
	}{
		"the master realm":     {400, merge(attach, J{"Realm": "master"})},
		"not a realm name":     {400, merge(attach, J{"Realm": "their realm"})},
		"no domains":           {400, J{"Realm": "Customer-Realm"}},
		"a bad domain":         {400, merge(attach, J{"RealmDomains": "gmail.test evil%.test"})},
		"both kinds of domain": {400, merge(attach, J{"EmailDomain": "acme.test"})},
		"a nested group":       {400, merge(attach, J{"AdminGroup": "staff/admins"})},
		"no such realm":        {400, merge(attach, J{"Realm": "nowhere"})},
		"a client of theirs":   {409, merge(attach, J{"Realm": "taken"})},
	} {
		if status, res := admin.call("POST", path+"/attach", tc.body); status != tc.status {
			t.Fatalf("%s: %d %v", name, status, res)
		}
	}
	if cl := taken.clients["own"]; cl["redirectUris"].([]any)[0] != "https://theirs.example/cb" || len(taken.clients) != 2 {
		t.Fatalf("the customer's own client was changed: %v", taken.clients)
	}

	res := admin.ok("POST", path+"/attach", attach)
	if res["Realm"] != "Customer-Realm" || res["MatchBy"] != "realm" || res["EmailDomain"] != "" || res["AdminGroup"] != "drive-admins" ||
		res["Issuer"] != kc.URL+"/realms/Customer-Realm" || res["RequireSingleSignOn"] != true || res["TemporaryPassword"] != nil {
		t.Fatalf("attached: %v", res)
	}
	var ours J
	for _, cl := range theirs.clients {
		if cl["clientId"] == "vaultdrive" {
			ours = cl
		}
	}
	if ours == nil || len(theirs.clients) != 3 || theirs.rep["displayName"] != "Theirs" || len(theirs.users) != 3 {
		t.Fatalf("the realm after attaching: %+v", theirs)
	}
	info := admin.ok("GET", path, nil)["Realm"].(J)
	if info["Attached"] != true || info["AdminGroup"] != "drive-admins" || info["Name"] != "Customer-Realm" {
		t.Fatalf("status: %v", info)
	}
	sso := admin.ok("GET", "/api/organizations/"+orgID+"/sso", nil)["SSO"].(J)
	if sso["MatchBy"] != "realm" || sso["Domain"] != "" || sso["Required"] != true {
		t.Fatalf("single sign-on: %v", sso)
	}
	admin.want(409, "POST", path+"/attach", attach) // already set up
	other := admin.ok("POST", "/api/organizations", J{"Name": "Other", "AdminEmail": "olga@other.test", "Invite": false})["ID"].(string)
	admin.want(409, "POST", "/api/organizations/"+other+"/realm/attach", merge(attach, J{"Realm": "customer-realm"}))

	// The customer sets two-factor in their own console, not from here.
	admin.want(409, "PUT", path, J{"TwoFactor": true})
	admin.want(400, "PUT", path, J{"AdminGroup": "a/b"})

	// The realm's admin group makes administrators here.
	addSSOMember(t, c, st, orgID, "bob@gmail.test", "kc-bob")
	addSSOMember(t, c, st, orgID, "carol@gmail.test", "kc-carol")
	addSSOMember(t, c, st, orgID, "dave@gmail.test", "kc-dave")
	// Dave was made an administrator in the web app: the group never demotes him.
	if _, err := st.DB.Exec(`UPDATE org_members SET role=2 WHERE user_id=(SELECT id FROM users WHERE name='dave@gmail.test')`); err != nil {
		t.Fatal(err)
	}
	role := func(email string) (role, keyState, byIdP int) {
		t.Helper()
		if err := st.DB.QueryRow(`SELECT m.role, m.org_key_state, m.admin_by_idp FROM org_members m JOIN users u ON u.id=m.user_id WHERE u.name=?`, email).
			Scan(&role, &keyState, &byIdP); err != nil {
			t.Fatal(err)
		}
		return
	}
	if got := admin.ok("POST", path+"/sync", nil); got["Promoted"] != float64(1) || got["Demoted"] != float64(0) || got["Deactivated"] != float64(0) {
		t.Fatalf("first sync: %v", got)
	}
	if r, k, by := role("carol@gmail.test"); r != 2 || k != 2 || by != 1 {
		t.Fatalf("carol after joining the group: role %d, key %d, by the group %d", r, k, by)
	}
	if r, _, _ := role("bob@gmail.test"); r != 1 {
		t.Fatal("bob was promoted")
	}
	if got := admin.ok("GET", path, nil)["Realm"].(J); got["GroupAdmins"] != float64(1) {
		t.Fatalf("status: %v", got)
	}
	admin.ok("POST", path+"/sync", nil) // nothing changes
	if theirs.profile != nil {
		t.Fatal("a sync changed the customer's realm user profile")
	}
	if r, _, _ := role("carol@gmail.test"); r != 2 {
		t.Fatal("carol lost her role on a quiet sync")
	}
	// Carol leaves the group; Dave was never in it.
	kc.mu.Lock()
	theirs.groups["drive-admins"] = nil
	kc.mu.Unlock()
	// An empty group is acted on only when two syncs in a row say so.
	admin.want(502, "POST", path+"/sync", nil)
	if r, _, _ := role("carol@gmail.test"); r != 2 {
		t.Fatal("one empty answer demoted carol")
	}
	if got := admin.ok("POST", path+"/sync", nil); got["Demoted"] != float64(1) {
		t.Fatalf("sync after leaving the group: %v", got)
	}
	if r, k, by := role("carol@gmail.test"); r != 1 || k != 0 || by != 0 {
		t.Fatalf("carol after leaving: role %d, key %d, by the group %d", r, k, by)
	}
	if r, _, _ := role("dave@gmail.test"); r != 2 {
		t.Fatal("an administrator chosen in the web app was demoted")
	}
	// Someone disabled in the realm is not made an administrator.
	kc.mu.Lock()
	theirs.groups["drive-admins"] = []string{"kc-bob"}
	theirs.users["kc-bob"].Enabled = false
	kc.mu.Unlock()
	if got := admin.ok("POST", path+"/sync", nil); got["Promoted"] != float64(0) || got["Deactivated"] != float64(1) {
		t.Fatalf("sync with a disabled group member: %v", got)
	}
	// A group the realm does not have changes no one.
	kc.mu.Lock()
	theirs.users["kc-bob"].Enabled = true
	kc.mu.Unlock()
	admin.ok("PUT", path, J{"AdminGroup": "nope"})
	admin.want(502, "POST", path+"/sync", nil)
	if got := admin.ok("GET", path, nil)["Realm"].(J); !strings.Contains(got["SyncError"].(string), "no group named nope") {
		t.Fatalf("status with a missing group: %v", got)
	}
	if r, _, _ := role("bob@gmail.test"); r != 1 {
		t.Fatal("a missing group changed roles")
	}

	// The realm's users and passwords are the customer's: no reset from here.
	admin.want(409, "POST", path+"/admin", J{"Email": "carol@gmail.test"})
	admin.want(409, "POST", path+"/admin", J{"Email": "it@gmail.test"})
	if len(theirs.users) != 3 || theirs.users["kc-carol"].password != "" {
		t.Fatalf("a realm administrator was reset or added in the customer's realm: %+v", theirs.users)
	}

	found := map[string]bool{}
	for _, e := range admin.ok("GET", "/api/audit", nil)["Events"].([]any) {
		found[e.(J)["Action"].(string)] = true
	}
	for _, want := range []string{"operator.org_realm_attached", "operator.org_realm_admin_group", "sso.member_promoted", "sso.member_demoted"} {
		if !found[want] {
			t.Fatalf("%s is not in the audit log", want)
		}
	}

	// Removing the sign-in takes out Drive's client only, by the ID it had:
	// had the customer replaced it with their own of the same name, theirs
	// would stay.
	kc.mu.Lock()
	for id, cl := range theirs.clients {
		if cl["clientId"] == "vaultdrive" {
			delete(theirs.clients, id)
		}
	}
	theirs.clients["their-own"] = J{"id": "their-own", "clientId": "vaultdrive"}
	kc.mu.Unlock()
	admin.ok("DELETE", path+"?confirm=Customer-Realm", nil)
	kc.mu.Lock()
	_, still := kc.realms["Customer-Realm"]
	_, theirsKept := theirs.clients["their-own"]
	delete(theirs.clients, "their-own")
	clients, users := len(theirs.clients), len(theirs.users)
	kc.mu.Unlock()
	if !still || !theirsKept || clients != 2 || users != 3 {
		t.Fatalf("after removing the sign-in: realm %v, %d clients, %d users", still, clients, users)
	}
	// So does deleting the organization.
	admin.ok("POST", path+"/attach", attach)
	admin.ok("DELETE", "/api/organizations/"+orgID+"?confirm=Acme", nil)
	kc.mu.Lock()
	_, still = kc.realms["Customer-Realm"]
	clients = len(theirs.clients)
	kc.mu.Unlock()
	if !still || clients != 2 {
		t.Fatalf("after deleting the organization: realm %v, %d clients", still, clients)
	}
	var left int
	st.DB.QueryRow(`SELECT COUNT(*) FROM org_realms`).Scan(&left)
	if left != 0 {
		t.Fatal("the organization's realm row is left")
	}
	// And a scheduled deletion, once its grace period ends.
	beta := admin.ok("POST", "/api/organizations", J{"Name": "Beta", "AdminEmail": "erin@beta.test", "Invite": false})["ID"].(string)
	admin.ok("POST", "/api/organizations/"+beta+"/realm/attach", attach)
	if _, err := st.DB.Exec(`UPDATE organizations SET delete_at=1 WHERE id=?`, beta); err != nil {
		t.Fatal(err)
	}
	if n, err := srv.DeleteDueOrganizations(context.Background()); err != nil || n != 1 {
		t.Fatalf("scheduled deletion: %d %v", n, err)
	}
	kc.mu.Lock()
	_, still = kc.realms["Customer-Realm"]
	clients = len(theirs.clients)
	kc.mu.Unlock()
	if !still || clients != 2 {
		t.Fatalf("after a scheduled deletion: realm %v, %d clients", still, clients)
	}
}

// A provider matched by realm signs in on the organization's own web
// address only, any verified address on its listed domains, which other
// organizations may share. Elsewhere those addresses are not sent to it.
func TestSingleSignOnByRealm(t *testing.T) {
	s := newOrgDomainSetup(t)
	idp := newFakeIdP(t)
	s.verify(t, s.acme, "acme.vault.test")
	ssoPath := "/api/organizations/" + s.acme + "/sso"
	provider := J{"MatchBy": "realm", "RealmDomains": "Gmail.test, mail.test", "Issuer": idp.URL, "ClientID": "vaultdrive", "ClientSecret": "idp-secret"}
	for name, body := range map[string]J{
		"an unknown match":     merge(provider, J{"MatchBy": "issuer"}),
		"a domain as well":     merge(provider, J{"Domain": "acme.test"}),
		"no domains":           merge(provider, J{"RealmDomains": ""}),
		"a placeholder domain": merge(provider, J{"MatchBy": "", "Domain": "#realm:x"}),
	} {
		if status, res := s.admin.call("PUT", ssoPath, body); status != 400 {
			t.Fatalf("%s: %d %v", name, status, res)
		}
	}
	sso := s.admin.ok("PUT", ssoPath, provider)["SSO"].(J)
	if sso["MatchBy"] != "realm" || sso["Domain"] != "" {
		t.Fatalf("provider: %v", sso)
	}
	// Another organization cannot take a listed domain by domain, nor list
	// one that is taken by domain.
	rivalPath := "/api/organizations/" + s.rival + "/sso"
	s.admin.want(409, "PUT", rivalPath, J{"Domain": "gmail.test", "Issuer": idp.URL, "ClientID": "vaultdrive", "ClientSecret": "idp-secret"})
	s.admin.ok("PUT", rivalPath, J{"Domain": "rival.test", "Issuer": idp.URL, "ClientID": "vaultdrive", "ClientSecret": "idp-secret"})
	s.admin.want(409, "PUT", ssoPath, merge(provider, J{"RealmDomains": "gmail.test rival.test"}))

	// On the main host, a gmail address is not sent to Acme's provider.
	main := s.c.as("", "")
	main.refused("POST", "/auth/v4/info", J{"Username": "bob@gmail.test", "Intent": "SSO"}, 422, 8100)
	// On Acme's own address it is, and Bob gets his account at Acme.
	onAcme := onHost(s.c.as("", ""), "account.acme.vault.test")
	status, loc := signInPlain(t, idp, s.c.base, ssoChallenge(t, onAcme, "bob@gmail.test"), J{"email": "bob@gmail.test", "email_verified": true}, nil)
	if status != 302 || !strings.Contains(loc.Fragment, "token=") {
		t.Fatalf("bob's first sign-in: %d %v", status, loc)
	}
	var member int
	if err := s.st.DB.QueryRow(`SELECT COUNT(*) FROM org_members m JOIN users u ON u.id=m.user_id WHERE u.name='bob@gmail.test' AND m.org_id=? AND u.sso=1`, s.acme).Scan(&member); err != nil || member != 1 {
		t.Fatalf("bob's account: %d %v", member, err)
	}
	// A shared domain's address is the realm's word only: it stands for
	// Bob's account inside Acme, not for shares and invitations from others.
	var unvouched int
	if err := s.st.DB.QueryRow(`SELECT unvouched FROM addresses WHERE email='bob@gmail.test'`).Scan(&unvouched); err != nil || unvouched != 1 {
		t.Fatalf("bob's address is vouched for: %d %v", unvouched, err)
	}
	// Addresses off the list, or on a domain another organization signs in, are refused.
	for _, email := range []string{"eve@other.test", "mallory2@rival.test"} {
		status, _ := signInPlain(t, idp, s.c.base, ssoChallenge(t, onAcme, email), J{"email": email, "email_verified": true}, nil)
		if status != 403 {
			t.Fatalf("%s: %d", email, status)
		}
	}
	// Nor on a domain under one another organization signs in: a claim on
	// rival.test covers eu.rival.test (org_domain_claims.go), whether the
	// realm lists it before or after the claim was made.
	s.admin.want(409, "PUT", ssoPath, merge(provider, J{"RealmDomains": "gmail.test eu.rival.test"}))
	if _, err := s.st.SystemQ("test").Exec(`UPDATE sso_providers SET realm_domains='gmail.test mail.test eu.rival.test' WHERE org_id=?`, s.acme); err != nil {
		t.Fatal(err)
	}
	if status, _ := signInPlain(t, idp, s.c.base, ssoChallenge(t, onAcme, "ceo@eu.rival.test"), J{"email": "ceo@eu.rival.test", "email_verified": true}, nil); status != 403 {
		t.Fatalf("an address under another organization's domain: %d", status)
	}
	// The domain-matched provider still works as before, on the main host.
	if tok := ssoChallenge(t, main, "rita@rival.test"); tok == "" {
		t.Fatal("rival's provider")
	}
}

// signInPlain is fakeIdP.signInAt on a server whose public URL is https
// while the test talks plain HTTP: the proxy's X-Forwarded-Proto says so.
func signInPlain(t *testing.T, p *fakeIdP, base, challenge string, claims J, tamper func(*idpGrant)) (int, *url.URL) {
	t.Helper()
	get := func(u string) (int, *url.URL) {
		req, _ := http.NewRequest("GET", u, nil)
		req.Header.Set("X-Forwarded-Proto", "http")
		ssoBrowserSend(req, "")
		res, err := noRedirect.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		ssoBrowserSaw(req, res)
		loc, _ := url.Parse(res.Header.Get("Location"))
		return res.StatusCode, loc
	}
	status, loc := get(base + "/api/auth/sso/" + challenge)
	if status != 302 || !strings.HasPrefix(loc.String(), p.URL+"/auth?") {
		t.Fatalf("start: %d %v", status, loc)
	}
	q := loc.Query()
	g := idpGrant{challenge: q.Get("code_challenge"), nonce: q.Get("nonce"), redirect: q.Get("redirect_uri"), claims: claims}
	if tamper != nil {
		tamper(&g)
	}
	code := string(randomToken())
	p.mu.Lock()
	p.codes[code] = g
	p.mu.Unlock()
	return get(base + "/api/auth/sso/callback?code=" + url.QueryEscape(code) + "&state=" + url.QueryEscape(q.Get("state")))
}
