package server_test

import (
	"encoding/json"
	"net/url"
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
func joinOrg(t *testing.T, admin, c *client, email string) {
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
	joinOrg(t, alice, carol, "carol@acme.test")
	joinOrg(t, alice, bob, "bob@acme.test")

	// Rival is another organization, with an administrator and a member,
	// and no requirement.
	dave := signedIn(t, alice, st, "dave", "dave@rival.test")
	giveOrgKey(t, dave, "correct horse", "Rival")
	erin := signedIn(t, alice, st, "erin", "erin@rival.test")
	joinOrg(t, dave, erin, "erin@rival.test")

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
	joinOrg(t, alice, frank, "frank@acme.test")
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
	joinOrg(t, alice, bob, "bob@acme.test")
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
