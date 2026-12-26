package server_test

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

const twoFactorGraceSeconds = 14 * 24 * 3600

// passGrace moves an organization's two-factor requirement, and the joining
// time of its members, a month into the past, so that the grace period is
// over for everyone in it.
func passGrace(t *testing.T, st *store.Store, orgID string) {
	t.Helper()
	var raw string
	if err := st.DB.QueryRow(`SELECT settings FROM organizations WHERE id=?`, orgID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	settings := map[string]any{}
	json.Unmarshal([]byte(raw), &settings)
	month := int64(30 * 24 * 3600)
	settings["_TwoFactorRequiredSince"] = time.Now().Unix() - month
	out, _ := json.Marshal(settings)
	if _, err := st.DB.Exec(`UPDATE organizations SET settings=? WHERE id=?`, string(out), orgID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`UPDATE org_members SET created=created-? WHERE org_id=?`, month, orgID); err != nil {
		t.Fatal(err)
	}
}

// signedIn creates an account and signs it in.
func signedIn(t *testing.T, base *client, st *store.Store, name, email string) *client {
	t.Helper()
	if _, err := account.Create(st, account.Params{Name: name, Email: email, Password: []byte("correct horse"), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	c := base.as("", "")
	if status, res := c.login(name, "correct horse"); status != 200 {
		t.Fatalf("login %s: %v", name, res)
	}
	return c
}

// joinOrg has admin invite the account of c by email and c accept.
func inviteIntoOrg(t *testing.T, admin, c *client, email string) {
	t.Helper()
	id := admin.ok("POST", "/core/v4/members/invitations", J{"Email": email, "MaxSpace": 16 << 20})["Member"].(J)["ID"].(string)
	c.ok("POST", "/core/v4/users/invitations/"+id+"/accept", nil)
}

func fullAccess(t *testing.T, who string, c *client) {
	t.Helper()
	if st, res := c.call("GET", "/drive/volumes", nil); st != 200 {
		t.Fatalf("%s cannot reach their files: %d %v", who, st, res)
	}
	if s := c.ok("GET", "/auth/v4/scopes", nil); !hasScope(s, "full") {
		t.Fatalf("%s's scopes: %v", who, s)
	}
}

func enrollOnly(t *testing.T, who string, c *client) {
	t.Helper()
	st, res := c.call("GET", "/drive/volumes", nil)
	if st != 403 || res["Code"] != 9101.0 || res["Error"] == "" {
		t.Fatalf("%s reaches their files without a second factor: %d %v", who, st, res)
	}
	// The web apps send them to their two-factor settings on seeing this.
	if d, _ := res["Details"].(J); d["TwoFactorSetup"] != 1.0 {
		t.Fatalf("%s's refusal doesn't say to set up two-factor: %v", who, res)
	}
	if s := c.ok("GET", "/auth/v4/scopes", nil); !hasScope(s, "twofactor_setup") || len(scopesOf(s)) != 1 {
		t.Fatalf("%s's scopes: %v", who, s)
	}
}

// An organization requires two-factor authentication: after the grace
// period, its members without a second factor can only set one up, however
// they signed in, and another organization on the server is unaffected.
func TestOrganizationTwoFactorRequirementEnforced(t *testing.T) {
	alice, st, _, _ := newAdminServer(t, server.Config{SignupQuota: 1 << 20})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@acme.test", Password: []byte("correct horse"), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	if status, _ := alice.login("alice", "correct horse"); status != 200 {
		t.Fatal("alice login")
	}
	giveOrgKey(t, alice, "correct horse", "Acme")
	carol := signedIn(t, alice, st, "carol", "carol@acme.test")
	bob := signedIn(t, alice, st, "bob", "bob@acme.test")
	inviteIntoOrg(t, alice, carol, "carol@acme.test")
	inviteIntoOrg(t, alice, bob, "bob@acme.test")

	// Rival is another organization, with an administrator and a member,
	// and no requirement.
	dave := signedIn(t, alice, st, "dave", "dave@rival.test")
	giveOrgKey(t, dave, "correct horse", "Rival")
	erin := signedIn(t, alice, st, "erin", "erin@rival.test")
	inviteIntoOrg(t, dave, erin, "erin@rival.test")

	var acme, rival string
	st.DB.QueryRow(`SELECT org_id FROM org_members WHERE user_id=(SELECT id FROM users WHERE name='alice')`).Scan(&acme)
	st.DB.QueryRow(`SELECT org_id FROM org_members WHERE user_id=(SELECT id FROM users WHERE name='dave')`).Scan(&rival)
	if acme == "" || rival == "" || acme == rival {
		t.Fatalf("organizations: %q %q", acme, rival)
	}

	// Required for everyone: the grace period starts.
	o := alice.ok("PUT", "/core/v4/organizations/require2fa", J{"Require": 2})["Organization"].(J)
	if g, _ := o["TwoFactorGracePeriod"].(float64); o["TwoFactorRequired"] != 2.0 || g < twoFactorGraceSeconds-60 || g > twoFactorGraceSeconds {
		t.Fatalf("requirement: %v", o)
	}
	m := carol.ok("GET", "/core/v4/members/me", nil)["Member"].(J)
	if at, _ := m["TwoFactorRequiredTime"].(float64); at < float64(time.Now().Unix()+twoFactorGraceSeconds-60) || m["2faStatus"] != 0.0 {
		t.Fatalf("carol's requirement: %v", m)
	}
	if o := dave.ok("GET", "/core/v4/organizations", nil)["Organization"].(J); o["TwoFactorRequired"] != 0.0 || o["TwoFactorGracePeriod"] != nil {
		t.Fatalf("Rival: %v", o)
	}

	// During the grace period nothing changes.
	fullAccess(t, "carol in the grace period", carol)
	again := alice.as("", "")
	if _, res := again.login("carol", "correct horse"); !hasScope(res, "full") {
		t.Fatalf("carol's sign-in in the grace period: %v", res)
	}

	// After it, sessions signed in earlier are enroll-only too.
	passGrace(t, st, acme)
	enrollOnly(t, "carol, signed in before", carol)
	enrollOnly(t, "bob, signed in before", bob)
	enrollOnly(t, "alice, the administrator", alice)
	carol.refused("GET", "/core/v4/members", nil, 403, 9101)
	carol.refused("GET", "/core/v4/organizations/keys", nil, 403, 9101)
	carol.refused("PUT", "/core/v4/settings/locale", J{"Locale": "en_US"}, 403, 9101)
	alice.refused("DELETE", "/core/v4/organizations/require2fa", nil, 403, 9101)
	// What setting up a factor needs is still there.
	carol.ok("GET", "/core/v4/users", nil)
	carol.ok("GET", "/core/v4/settings", nil)
	carol.ok("GET", "/core/v4/organizations", nil)
	carol.ok("GET", "/core/v4/members/me", nil)
	carol.ok("PUT", "/auth/v4/sessions/local/key", J{"Key": "browser-key"})
	// The web apps prove the password with an unlock before setting up.
	carol.ok("PUT", "/core/v4/users/unlock", carol.proof("correct horse"))
	var n int
	if st.DB.QueryRow(`SELECT COUNT(*) FROM session_scope_2fa WHERE uid=?`, carol.uid).Scan(&n); n != 0 {
		t.Fatalf("an enroll-only unlock granted the factor scope: %d", n)
	}

	// A new password sign-in says so, and so does a refresh.
	fresh := alice.as("", "")
	_, login := fresh.login("bob", "correct horse")
	if !hasScope(login, "twofactor_setup") || hasScope(login, "full") || login["2FA"].(J)["Enabled"] != 0.0 {
		t.Fatalf("bob's sign-in after the grace period: %v", login)
	}
	enrollOnly(t, "bob, signed in after", fresh)
	if r := fresh.ok("POST", "/auth/refresh", J{"UID": fresh.uid, "RefreshToken": login["RefreshToken"]}); !hasScope(r, "twofactor_setup") || hasScope(r, "full") {
		t.Fatalf("bob's refresh: %v", r)
	} else {
		fresh.tok = r["AccessToken"].(string)
	}

	// A session forked from it, for another app, is no way around it.
	sel := fresh.ok("POST", "/auth/v4/sessions/forks", J{"Payload": "blob", "ChildClientID": "web-drive", "Independent": 0})["Selector"].(string)
	child := fresh.ok("GET", "/auth/v4/sessions/forks/"+sel, nil)
	enrollOnly(t, "bob's forked session", fresh.as(child["UID"].(string), child["AccessToken"].(string)))

	// Carol sets up an authenticator app from her enroll-only session,
	// which is then a full one; her next sign-in asks for the code.
	step := totpStep()
	secret, codes := enableTOTP(t, carol, step)
	fullAccess(t, "carol with an authenticator app", carol)
	if m := alice.as(carol.uid, carol.tok).ok("GET", "/core/v4/members/me", nil)["Member"].(J); m["2faStatus"] != 1.0 {
		t.Fatalf("carol's 2FA status: %v", m)
	}
	later := alice.as("", "")
	if _, res := later.login("carol", "correct horse"); !hasScope(res, "twofactor") {
		t.Fatalf("carol's sign-in with 2FA: %v", res)
	}
	later.ok("POST", "/auth/v4/2fa", J{"TwoFactorCode": totpAt(t, secret, step+1)})
	fullAccess(t, "carol after her code", later)

	// Removing the factor again makes her enroll-only again.
	carol.ok("PUT", "/core/v4/settings/2fa/totp", merge(carol.proof("correct horse"), J{"TwoFactorCode": codes[0]}))
	enrollOnly(t, "carol without her factor", carol)

	// Rival is untouched, administrator and member alike, signed in
	// before or after.
	fullAccess(t, "dave in Rival", dave)
	fullAccess(t, "erin in Rival", erin)
	rivalLogin := alice.as("", "")
	if _, res := rivalLogin.login("erin", "correct horse"); !hasScope(res, "full") {
		t.Fatalf("erin's sign-in: %v", res)
	}
	fullAccess(t, "erin signed in again", rivalLogin)

	// Someone who joins Acme now has a grace period of their own.
	frank := signedIn(t, alice, st, "frank", "frank@acme.test")
	adminStep := totpStep()
	enableTOTP(t, alice, adminStep)
	fullAccess(t, "alice with an authenticator app", alice)
	alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
	inviteIntoOrg(t, alice, frank, "frank@acme.test")
	fullAccess(t, "frank, who just joined", frank)

	// Required for administrators only: members are free again.
	alice.ok("PUT", "/core/v4/organizations/require2fa", J{"Require": 1})
	passGrace(t, st, acme)
	fullAccess(t, "bob under the administrators' requirement", bob)
	fullAccess(t, "alice under the administrators' requirement", alice)
	alice.ok("DELETE", "/core/v4/organizations/require2fa", nil)
	fullAccess(t, "carol without a requirement", carol)
}

// With no grace period, the requirement applies at once.
func TestOrganizationTwoFactorRequirementNoGrace(t *testing.T) {
	alice, st, _ := newServerWith(t, server.Config{TwoFactorGrace: -1})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@acme.test", Password: []byte("correct horse"), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	alice.login("alice", "correct horse")
	giveOrgKey(t, alice, "correct horse", "Acme")
	bob := signedIn(t, alice, st, "bob", "bob@acme.test")
	inviteIntoOrg(t, alice, bob, "bob@acme.test")
	step := totpStep()
	enableTOTP(t, alice, step)
	if o := alice.ok("PUT", "/core/v4/organizations/require2fa", J{"Require": 2})["Organization"].(J); o["TwoFactorGracePeriod"] != 0.0 {
		t.Fatalf("requirement without grace: %v", o)
	}
	fullAccess(t, "alice, who has a factor", alice)
	enrollOnly(t, "bob", bob)
}

// Members who sign in through their organization's identity provider are
// left to the provider's own multi-factor sign-in.
func TestOrganizationTwoFactorRequirementSSO(t *testing.T) {
	idp := newFakeIdP(t)
	alice, st, _, admin := newAdminServer(t, server.Config{SignupQuota: 1 << 20})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@acme.test", Password: []byte("correct horse"), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	alice.login("alice", "correct horse")
	giveOrgKey(t, alice, "correct horse", "Acme")
	var acme string
	st.DB.QueryRow(`SELECT org_id FROM org_members WHERE user_id=(SELECT id FROM users WHERE name='alice')`).Scan(&acme)
	admin.ok("PUT", "/api/organizations/"+acme+"/sso", J{"Domain": "acme.test", "Issuer": idp.URL, "ClientID": "vaultdrive", "ClientSecret": "idp-secret"})

	step := totpStep()
	enableTOTP(t, alice, step)
	alice.ok("PUT", "/core/v4/organizations/require2fa", J{"Require": 2})
	passGrace(t, st, acme)

	anon := alice.as("", "")
	_, loc := idp.signInAt(t, alice.base, ssoChallenge(t, anon, "bob@acme.test"), J{"email": "bob@acme.test", "email_verified": true, "name": "Bob"}, nil)
	frag, _ := url.ParseQuery(loc.Fragment)
	sess := anon.ok("POST", "/core/v4/auth", J{"SSOResponseToken": frag.Get("token")})
	if hasScope(sess, "twofactor_setup") {
		t.Fatalf("SSO sign-in: %v", sess)
	}
	passGrace(t, st, acme) // bob joined just now
	bob := anon.as(sess["UID"].(string), sess["AccessToken"].(string))
	if st, res := bob.call("GET", "/core/v4/users", nil); st != 200 {
		t.Fatalf("SSO member: %d %v", st, res)
	}
	if s := bob.ok("GET", "/auth/v4/scopes", nil); hasScope(s, "twofactor_setup") {
		t.Fatalf("SSO member's scopes: %v", s)
	}
}

// With TwoFactorLockout, members past their grace period with no factor are
// locked out, until an administrator or the operator gives them a new grace
// period. Another organization is unaffected.
func TestOrganizationTwoFactorLockout(t *testing.T) {
	alice, st, _, _ := newAdminServer(t, server.Config{SignupQuota: 1 << 20})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@acme.test", Password: []byte("correct horse"), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	alice.login("alice", "correct horse")
	giveOrgKey(t, alice, "correct horse", "Acme")
	bob := signedIn(t, alice, st, "bob", "bob@acme.test")
	carol := signedIn(t, alice, st, "carol", "carol@acme.test")
	inviteIntoOrg(t, alice, bob, "bob@acme.test")
	inviteIntoOrg(t, alice, carol, "carol@acme.test")
	dave := signedIn(t, alice, st, "dave", "dave@rival.test")
	giveOrgKey(t, dave, "correct horse", "Rival")
	var acme string
	st.DB.QueryRow(`SELECT org_id FROM org_members WHERE user_id=(SELECT id FROM users WHERE name='alice')`).Scan(&acme)

	// Off by default; an administrator without a factor cannot switch it on.
	if s := alice.ok("GET", "/core/v4/organizations/settings", nil); s["TwoFactorLockout"] != false {
		t.Fatalf("settings: %v", s)
	}
	alice.refused("PUT", "/core/v4/organizations/settings", J{"TwoFactorLockout": true}, 422, 2011)
	step := totpStep()
	enableTOTP(t, alice, step)
	alice.ok("PUT", "/core/v4/organizations/require2fa", J{"Require": 2})
	if s := alice.ok("PUT", "/core/v4/organizations/settings", J{"TwoFactorLockout": true}); s["TwoFactorLockout"] != true {
		t.Fatalf("settings: %v", s)
	}

	// During the grace period nothing changes.
	fullAccess(t, "bob in the grace period", bob)

	passGrace(t, st, acme)
	fullAccess(t, "alice, who has a factor", alice)
	// Bob's session can only sign out, and his password no longer signs
	// him in.
	if st, res := bob.call("GET", "/core/v4/users", nil); st != 403 || res["Code"] != 9101.0 {
		t.Fatalf("locked-out session: %d %v", st, res)
	}
	bob.refused("POST", "/core/v4/settings/2fa/totp", J{}, 403, 9101)
	if s := bob.ok("GET", "/auth/v4/scopes", nil); !hasScope(s, "twofactor_locked") || len(scopesOf(s)) != 1 {
		t.Fatalf("locked-out scopes: %v", s)
	}
	fresh := alice.as("", "")
	if status, res := fresh.login("bob", "correct horse"); status != 422 || res["Code"] != 2011.0 || res["UID"] != nil {
		t.Fatalf("locked-out sign-in: %d %v", status, res)
	}

	// Alice gives Bob a new grace period: he signs in and has full access,
	// and Carol, whom she did not, is still locked out.
	var bobMember string
	st.DB.QueryRow(`SELECT id FROM org_members WHERE user_id=(SELECT id FROM users WHERE name='bob')`).Scan(&bobMember)
	dave.refused("PUT", "/core/v4/members/"+bobMember+"/2fa-grace", nil, 422, 2501)
	m := alice.ok("PUT", "/core/v4/members/"+bobMember+"/2fa-grace", nil)["Member"].(J)
	if at, _ := m["TwoFactorRequiredTime"].(float64); at < float64(time.Now().Unix()+twoFactorGraceSeconds-60) {
		t.Fatalf("bob's new deadline: %v", m)
	}
	fullAccess(t, "bob in his new grace period", bob)
	if status, res := fresh.login("bob", "correct horse"); status != 200 || !hasScope(res, "full") {
		t.Fatalf("bob's sign-in in his new grace period: %d %v", status, res)
	}
	if status, _ := alice.as("", "").login("carol", "correct horse"); status != 422 {
		t.Fatal("carol signs in while locked out")
	}

	// The operator can do the same.
	if err := server.GrantTwoFactorGrace(st, "carol"); err != nil {
		t.Fatal(err)
	}
	fullAccess(t, "carol after the operator's grace", carol)
	if err := server.GrantTwoFactorGrace(st, "nobody"); err == nil {
		t.Fatal("grace for nobody")
	}

	// Switching lock-out off makes the setup-only behaviour apply again.
	passGrace(t, st, acme)
	if _, err := st.DB.Exec(`UPDATE org_members SET two_factor_grace_from=0 WHERE org_id=?`, acme); err != nil {
		t.Fatal(err)
	}
	if status, _ := alice.as("", "").login("carol", "correct horse"); status != 422 {
		t.Fatal("carol signs in while locked out again")
	}
	alice.ok("PUT", "/core/v4/organizations/settings", J{"TwoFactorLockout": false})
	enrollOnly(t, "carol without lock-out", carol)

	// Rival never had a requirement.
	fullAccess(t, "dave in Rival", dave)
	if status, res := alice.as("", "").login("dave", "correct horse"); status != 200 || !hasScope(res, "full") {
		t.Fatalf("dave's sign-in: %d %v", status, res)
	}
}

// orgSettingsJSON reads an organization's stored settings.
func orgSettingsJSON(t *testing.T, st *store.Store, orgID string) map[string]any {
	t.Helper()
	var raw string
	if err := st.DB.QueryRow(`SELECT settings FROM organizations WHERE id=?`, orgID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	settings := map[string]any{}
	json.Unmarshal([]byte(raw), &settings)
	return settings
}

// requiredSince is when an organization's running grace period started.
func requiredSince(t *testing.T, st *store.Store, orgID string) int64 {
	t.Helper()
	since, _ := orgSettingsJSON(t, st, orgID)["_TwoFactorRequiredSince"].(float64)
	return int64(since)
}

// moveSince moves the start of an organization's running grace period
// back by seconds, and its members' joining times with it.
func moveSince(t *testing.T, st *store.Store, orgID string, seconds int64) {
	t.Helper()
	settings := orgSettingsJSON(t, st, orgID)
	settings["_TwoFactorRequiredSince"] = int64(settings["_TwoFactorRequiredSince"].(float64)) - seconds
	out, _ := json.Marshal(settings)
	if _, err := st.DB.Exec(`UPDATE organizations SET settings=? WHERE id=?`, string(out), orgID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`UPDATE org_members SET created=created-? WHERE org_id=?`, seconds, orgID); err != nil {
		t.Fatal(err)
	}
}

// acmeWith makes the organization Acme of alice, with an authenticator app
// on alice's account when withFactor, and bob in it.
func acmeWith(t *testing.T, cfg server.Config, withFactor bool) (alice, bob *client, st *store.Store, acme string) {
	t.Helper()
	cfg.SignupQuota = 1 << 20
	alice, st, _ = newServerWith(t, cfg)
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@acme.test", Password: []byte("correct horse"), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	if status, _ := alice.login("alice", "correct horse"); status != 200 {
		t.Fatal("alice login")
	}
	giveOrgKey(t, alice, "correct horse", "Acme")
	bob = signedIn(t, alice, st, "bob", "bob@acme.test")
	inviteIntoOrg(t, alice, bob, "bob@acme.test")
	if withFactor {
		enableTOTP(t, alice, totpStep())
		alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
	}
	st.DB.QueryRow(`SELECT org_id FROM org_members WHERE user_id=(SELECT id FROM users WHERE name='alice')`).Scan(&acme)
	if acme == "" {
		t.Fatal("no organization")
	}
	return alice, bob, st, acme
}

func gracePeriodLeft(t *testing.T, o J) float64 {
	t.Helper()
	g, ok := o["TwoFactorGracePeriod"].(float64)
	if !ok {
		t.Fatalf("TwoFactorGracePeriod: %v", o)
	}
	return g
}

// Turning the requirement on, or widening it to everyone, starts a new
// grace period; narrowing it to the administrators or sending the same
// requirement again keeps the running one.
func TestOrganizationTwoFactorGraceRestart(t *testing.T) {
	alice, bob, st, acme := acmeWith(t, server.Config{}, true)
	day := int64(24 * 3600)

	alice.ok("PUT", "/core/v4/organizations/require2fa", J{"Require": 1})
	if since := requiredSince(t, st, acme); since < time.Now().Unix()-60 {
		t.Fatalf("new requirement since %d", since)
	}
	moveSince(t, st, acme, 10*day)
	ten := requiredSince(t, st, acme)

	// The same requirement again keeps it.
	o := alice.ok("PUT", "/core/v4/organizations/require2fa", J{"Require": 1})["Organization"].(J)
	if since := requiredSince(t, st, acme); since != ten {
		t.Fatalf("re-sent requirement moved the grace period: %d, was %d", since, ten)
	}
	if g := gracePeriodLeft(t, o); g > float64(4*day) || g < float64(4*day-60) {
		t.Fatalf("grace left after 10 of 14 days: %v", g)
	}

	// Widening to everyone starts a new one.
	o = alice.ok("PUT", "/core/v4/organizations/require2fa", J{"Require": 2})["Organization"].(J)
	if since := requiredSince(t, st, acme); since < time.Now().Unix()-60 {
		t.Fatalf("widened requirement kept the old grace period: %d", since)
	}
	if g := gracePeriodLeft(t, o); g < twoFactorGraceSeconds-60 {
		t.Fatalf("grace left after widening: %v", g)
	}

	// Narrowing keeps it, and so does sending it again.
	moveSince(t, st, acme, 20*day)
	twenty := requiredSince(t, st, acme)
	enrollOnly(t, "bob after the grace period", bob)
	alice.ok("PUT", "/core/v4/organizations/require2fa", J{"Require": 2})
	enrollOnly(t, "bob after the requirement is sent again", bob)
	alice.ok("PUT", "/core/v4/organizations/require2fa", J{"Require": 1})
	if since := requiredSince(t, st, acme); since != twenty {
		t.Fatalf("narrowed requirement moved the grace period: %d, was %d", since, twenty)
	}
	fullAccess(t, "bob under the administrators' requirement", bob)

	// Off and on again is a new requirement.
	alice.ok("DELETE", "/core/v4/organizations/require2fa", nil)
	alice.ok("PUT", "/core/v4/organizations/require2fa", J{"Require": 1})
	if since := requiredSince(t, st, acme); since < time.Now().Unix()-60 {
		t.Fatalf("requirement switched on again kept the old grace period: %d", since)
	}
}

// An organization can set its own grace period, in place of the server's.
func TestOrganizationTwoFactorGracePeriodDays(t *testing.T) {
	alice, bob, st, acme := acmeWith(t, server.Config{}, true)
	day := int64(24 * 3600)

	for _, bad := range []any{-2, 91, "seven"} {
		if status, res := alice.call("PUT", "/core/v4/organizations/require2fa", J{"Require": 2, "GracePeriodDays": bad}); status != 422 {
			t.Fatalf("GracePeriodDays %v: %d %v", bad, status, res)
		}
	}
	alice.refused("PUT", "/core/v4/organizations/require2fa", J{"Require": 2, "GracePeriodDays": 91}, 422, 2001)
	if o := alice.ok("GET", "/core/v4/organizations", nil)["Organization"].(J); o["TwoFactorRequired"] != 0.0 {
		t.Fatalf("refused requirement was stored: %v", o)
	}

	o := alice.ok("PUT", "/core/v4/organizations/require2fa", J{"Require": 2, "GracePeriodDays": 3})["Organization"].(J)
	if g := gracePeriodLeft(t, o); g > float64(3*day) || g < float64(3*day-60) {
		t.Fatalf("grace left of 3 days: %v", g)
	}
	m := bob.ok("GET", "/core/v4/members/me", nil)["Member"].(J)
	if at, _ := m["TwoFactorRequiredTime"].(float64); at > float64(time.Now().Unix()+3*day) || at < float64(time.Now().Unix()+3*day-60) {
		t.Fatalf("bob's deadline with 3 days: %v", m)
	}
	fullAccess(t, "bob in his 3 days", bob)

	// Leaving it out keeps it, and the grace period keeps running.
	moveSince(t, st, acme, 4*day)
	alice.ok("PUT", "/core/v4/organizations/require2fa", J{"Require": 2})
	if d := orgSettingsJSON(t, st, acme)["_TwoFactorGraceDays"]; d != 3.0 {
		t.Fatalf("grace days after a PUT without them: %v", d)
	}
	enrollOnly(t, "bob after 4 of 3 days", bob)

	// A longer one lets him back in, from the same start.
	o = alice.ok("PUT", "/core/v4/organizations/require2fa", J{"Require": 2, "GracePeriodDays": 30})["Organization"].(J)
	if g := gracePeriodLeft(t, o); g > float64(26*day) || g < float64(26*day-60) {
		t.Fatalf("grace left of 30 days after 4: %v", g)
	}
	fullAccess(t, "bob in 30 days", bob)

	// The Security page reads the organization's own and the server's.
	set := alice.ok("GET", "/core/v4/organizations/settings", nil)
	if set["TwoFactorGraceDays"] != 30.0 || set["ServerTwoFactorGraceDays"] != 14.0 {
		t.Fatalf("grace days in settings: %v %v", set["TwoFactorGraceDays"], set["ServerTwoFactorGraceDays"])
	}
	if set["VDResetByCodeAvailable"] != false {
		t.Fatalf("reset by code without a mailer: %v", set["VDResetByCodeAvailable"])
	}
	// -1 goes back to the server's, from the same start.
	o = alice.ok("PUT", "/core/v4/organizations/require2fa", J{"Require": 2, "GracePeriodDays": -1})["Organization"].(J)
	if g := gracePeriodLeft(t, o); g > twoFactorGraceSeconds-float64(4*day) || g < twoFactorGraceSeconds-float64(4*day)-60 {
		t.Fatalf("grace left with the server's after 4 days: %v", g)
	}
	if set := alice.ok("GET", "/core/v4/organizations/settings", nil); set["TwoFactorGraceDays"] != -1.0 {
		t.Fatalf("grace days after -1: %v", set["TwoFactorGraceDays"])
	}
	alice.ok("PUT", "/core/v4/organizations/require2fa", J{"Require": 2, "GracePeriodDays": 30})

	// None at all: an administrator's new grace period for a member is
	// still a day.
	alice.ok("PUT", "/core/v4/organizations/require2fa", J{"Require": 2, "GracePeriodDays": 0})
	enrollOnly(t, "bob without a grace period", bob)
	var bobMember string
	st.DB.QueryRow(`SELECT id FROM org_members WHERE user_id=(SELECT id FROM users WHERE name='bob')`).Scan(&bobMember)
	m = alice.ok("PUT", "/core/v4/members/"+bobMember+"/2fa-grace", nil)["Member"].(J)
	if at, _ := m["TwoFactorRequiredTime"].(float64); at > float64(time.Now().Unix()+day) || at < float64(time.Now().Unix()+day-60) {
		t.Fatalf("bob's new deadline without a grace period: %v", m)
	}
	fullAccess(t, "bob in his new day", bob)

	// Switching the requirement off forgets it: the server's applies again.
	alice.ok("DELETE", "/core/v4/organizations/require2fa", nil)
	if s := orgSettingsJSON(t, st, acme); s["_TwoFactorGraceDays"] != nil || s["_TwoFactorRequiredSince"] != nil {
		t.Fatalf("settings after switching it off: %v", s)
	}
	o = alice.ok("PUT", "/core/v4/organizations/require2fa", J{"Require": 2})["Organization"].(J)
	if g := gracePeriodLeft(t, o); g < twoFactorGraceSeconds-60 || g > twoFactorGraceSeconds {
		t.Fatalf("grace left with the server's: %v", g)
	}
}

// An organization's grace period also overrides a server that has none.
func TestOrganizationTwoFactorGracePeriodDaysOverridesServer(t *testing.T) {
	alice, bob, _, _ := acmeWith(t, server.Config{TwoFactorGrace: -1}, true)
	o := alice.ok("PUT", "/core/v4/organizations/require2fa", J{"Require": 2, "GracePeriodDays": 5})["Organization"].(J)
	if g := gracePeriodLeft(t, o); g < float64(5*24*3600-60) {
		t.Fatalf("grace left of 5 days: %v", g)
	}
	fullAccess(t, "bob in 5 days", bob)
}

// An administrator with no second factor cannot set a requirement that
// would be enforced on them at once.
func TestOrganizationTwoFactorSelfLockout(t *testing.T) {
	alice, bob, st, acme := acmeWith(t, server.Config{}, false)
	for _, req := range []int{1, 2} {
		alice.refused("PUT", "/core/v4/organizations/require2fa", J{"Require": req, "GracePeriodDays": 0}, 422, 2011)
	}
	if o := alice.ok("GET", "/core/v4/organizations", nil)["Organization"].(J); o["TwoFactorRequired"] != 0.0 {
		t.Fatalf("refused requirement was stored: %v", o)
	}
	fullAccess(t, "alice after the refusal", alice)

	// A grace period is fine, but shortening it past its start is not.
	alice.ok("PUT", "/core/v4/organizations/require2fa", J{"Require": 2, "GracePeriodDays": 14})
	moveSince(t, st, acme, 10*24*3600)
	alice.refused("PUT", "/core/v4/organizations/require2fa", J{"Require": 2, "GracePeriodDays": 7}, 422, 2011)
	if d := orgSettingsJSON(t, st, acme)["_TwoFactorGraceDays"]; d != 14.0 {
		t.Fatalf("grace days after the refusal: %v", d)
	}
	fullAccess(t, "alice in her grace period", alice)

	// Once she has a factor she can.
	enableTOTP(t, alice, totpStep())
	alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
	alice.ok("PUT", "/core/v4/organizations/require2fa", J{"Require": 2, "GracePeriodDays": 0})
	fullAccess(t, "alice with a factor", alice)
	enrollOnly(t, "bob", bob)
}

// On a server with no grace period, the same holds for the server's.
func TestOrganizationTwoFactorSelfLockoutNoServerGrace(t *testing.T) {
	alice, _, _, _ := acmeWith(t, server.Config{TwoFactorGrace: -1}, false)
	alice.refused("PUT", "/core/v4/organizations/require2fa", J{"Require": 2}, 422, 2011)
	alice.ok("PUT", "/core/v4/organizations/require2fa", J{"Require": 2, "GracePeriodDays": 1})
	fullAccess(t, "alice in her day", alice)
}

// A request refused under the requirement is written to the
// organization's audit log, once an hour for each account.
func TestOrganizationTwoFactorRefusalAudited(t *testing.T) {
	var shift time.Duration
	// The clock moves past the default idle timeout of organizations'
	// sessions (org_sessions.go), which this test is not about.
	alice, bob, st, acme := acmeWith(t, server.Config{Now: func() time.Time { return time.Now().Add(shift) },
		OrgSessionMaxAge: -1, OrgSessionIdleTimeout: -1, OrgAdminMaxAge: -1, OrgAdminIdleTimeout: -1}, true)
	alice.ok("PUT", "/core/v4/organizations/require2fa", J{"Require": 2})
	passGrace(t, st, acme)
	refusals := func() int {
		t.Helper()
		var n int
		if err := st.DB.QueryRow(`SELECT COUNT(*) FROM audit_events WHERE action='auth.2fa_required_refused' AND tenant_id=?
			AND actor_user=(SELECT id FROM users WHERE name='bob')`, acme).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// What he may still do is not a refusal.
	bob.ok("GET", "/core/v4/users", nil)
	if n := refusals(); n != 0 {
		t.Fatalf("refusals after an allowed request: %d", n)
	}
	enrollOnly(t, "bob", bob)
	if n := refusals(); n != 1 {
		t.Fatalf("refusals after one refused request: %d", n)
	}
	bob.refused("GET", "/drive/volumes", nil, 403, 9101)
	bob.refused("PUT", "/core/v4/settings/locale", J{"Locale": "en_US"}, 403, 9101)
	if n := refusals(); n != 1 {
		t.Fatalf("refusals after more within the hour: %d", n)
	}
	shift = time.Hour + time.Minute
	bob.refused("GET", "/drive/volumes", nil, 403, 9101)
	if n := refusals(); n != 2 {
		t.Fatalf("refusals an hour later: %d", n)
	}

	// The administrators see it by name.
	ev := alice.ok("GET", "/account/organization/events/organization", nil)
	if b, _ := json.Marshal(ev); !strings.Contains(string(b), "Refused: two-factor authentication required") {
		t.Fatalf("organization events: %s", b)
	}
}
