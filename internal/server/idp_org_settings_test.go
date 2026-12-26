package server_test

import (
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// An organization's administrators see their single sign-on and keep the
// provider's details. Which email domain signs in stays with the operator.
func TestOrganizationSSOSettings(t *testing.T) {
	idp, other := newFakeIdP(t), newFakeIdP(t)
	// The fake providers are on this machine, where an administrator may
	// set one only with OIDCAllowPrivate (TestOrganizationSSOPrivateIssuer).
	c, st, _, admin := newAdminServer(t, server.Config{SignupQuota: 1 << 20, OIDCAllowPrivate: true})
	signIn := func(name string) *client {
		if _, err := account.Create(st, account.Params{Name: name, Email: name + "@acme.test", Password: []byte("correct horse"), MaxSpace: 1 << 20}); err != nil {
			t.Fatal(err)
		}
		u := c.as("", "")
		if status, res := u.login(name, "correct horse"); status != 200 {
			t.Fatalf("login %s: %v", name, res)
		}
		return u
	}
	alice, carol, mallory := signIn("alice"), signIn("carol"), signIn("mallory")
	alice.ok("PUT", "/core/v4/organizations/name", J{"Name": "Acme"})
	mallory.ok("PUT", "/core/v4/organizations/name", J{"Name": "Rival"})
	var acme, rival string
	for _, o := range admin.ok("GET", "/api/organizations", nil)["Organizations"].([]any) {
		if o.(J)["Name"] == "Acme" {
			acme = o.(J)["ID"].(string)
		} else {
			rival = o.(J)["ID"].(string)
		}
	}
	if _, err := st.SystemQ("test").Exec(`INSERT INTO org_members(id,org_id,user_id,role,private,created) VALUES('m-carol',?,(SELECT id FROM users WHERE name='carol'),1,1,1)`, acme); err != nil {
		t.Fatal(err)
	}

	// Administrators only.
	change := J{"Issuer": other.URL, "ClientID": "drive", "ClientSecret": "new-secret"}
	alice.as("", "").refused("GET", "/core/v4/organizations/sso", nil, 401, 401)
	alice.as("", "").refused("PUT", "/core/v4/organizations/sso", change, 401, 401)
	carol.refused("GET", "/core/v4/organizations/sso", nil, 403, 2011)
	carol.refused("PUT", "/core/v4/organizations/sso", change, 403, 2011)

	// Before the operator gave the organization a domain: nothing to see,
	// and nothing an administrator can set.
	if got := alice.ok("GET", "/core/v4/organizations/sso", nil); got["SSO"] != nil || got["Ready"] != false || got["CallbackPath"] != "/api/auth/sso/callback" {
		t.Fatalf("before: %v", got)
	}
	alice.refused("PUT", "/core/v4/organizations/sso", change, 422, 2011)

	admin.ok("PUT", "/api/organizations/"+acme+"/sso", J{"Domain": "acme.test", "Issuer": idp.URL, "ClientID": "vaultdrive", "ClientSecret": "idp-secret"})
	got := alice.ok("GET", "/core/v4/organizations/sso", nil)
	if sso, _ := got["SSO"].(J); sso == nil || sso["Domain"] != "acme.test" || sso["Issuer"] != idp.URL || sso["ClientID"] != "vaultdrive" ||
		sso["Enabled"] != true || sso["Members"].(float64) != 0 || sso["ClientSecret"] != nil {
		t.Fatalf("status: %v", got)
	}
	// The other organization sees nothing of it and cannot change it.
	if got := mallory.ok("GET", "/core/v4/organizations/sso", nil); got["SSO"] != nil {
		t.Fatalf("another organization's administrator sees: %v", got)
	}
	mallory.refused("PUT", "/core/v4/organizations/sso", change, 422, 2011)

	// Whoever runs the provider can sign in as the organization's members,
	// so changing it asks for the administrator's password.
	alice.refused("PUT", "/core/v4/organizations/sso", change, 403, 9101)
	alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))

	// What is refused.
	alice.refused("PUT", "/core/v4/organizations/sso", merge(change, J{"Issuer": "http://idp.example.com"}), 422, 2001)
	alice.refused("PUT", "/core/v4/organizations/sso", merge(change, J{"Issuer": other.URL + "/nowhere"}), 422, 2001)
	alice.refused("PUT", "/core/v4/organizations/sso", merge(change, J{"ClientID": " "}), 422, 2001)

	// The stored secret is never sent to another issuer: a new issuer
	// needs its own.
	alice.refused("PUT", "/core/v4/organizations/sso", merge(change, J{"ClientSecret": ""}), 422, 2001)

	// A change: the domain in the request is ignored, an empty secret keeps
	// the stored one for the same issuer, and leaving Enabled out keeps it
	// as it was.
	set := alice.ok("PUT", "/core/v4/organizations/sso", merge(change, J{"Domain": "rival.test", "Issuer": idp.URL, "ClientSecret": ""}))
	if sso := set["SSO"].(J); sso["Domain"] != "acme.test" || sso["Issuer"] != idp.URL || sso["ClientID"] != "drive" || sso["Enabled"] != true {
		t.Fatalf("after the change: %v", set)
	}
	var secret string
	var providers int
	st.SystemQ("test").QueryRow(`SELECT client_secret FROM sso_providers WHERE org_id=?`, acme).Scan(&secret)
	st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM sso_providers`).Scan(&providers)
	if !store.IsSealed(secret) {
		t.Fatalf("client secret stored in clear: %q", secret)
	}
	if secret, _ = st.OpenString(store.SealSSOClientSecret, acme, secret); secret != "idp-secret" || providers != 1 {
		t.Fatalf("stored secret %q, %d providers", secret, providers)
	}
	alice.ok("PUT", "/core/v4/organizations/sso", change)
	st.SystemQ("test").QueryRow(`SELECT client_secret FROM sso_providers WHERE org_id=?`, acme).Scan(&secret)
	if secret, _ = st.OpenString(store.SealSSOClientSecret, acme, secret); secret != "new-secret" {
		t.Fatalf("stored secret %q", secret)
	}

	// Switching it off sends addresses on the domain back to passwords.
	anon := alice.as("", "")
	anon.ok("POST", "/auth/v4/info", J{"Username": "bob@acme.test", "Intent": "SSO"})
	off := alice.ok("PUT", "/core/v4/organizations/sso", merge(change, J{"Enabled": false}))
	if off["SSO"].(J)["Enabled"] != false {
		t.Fatalf("switched off: %v", off)
	}
	anon.refused("POST", "/auth/v4/info", J{"Username": "bob@acme.test", "Intent": "SSO"}, 422, 8100)

	// The change is in the organization's audit log, and the operator sees
	// the same state.
	var logged int
	st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM audit_events WHERE tenant_id=? AND action='organization.sso_change'`, acme).Scan(&logged)
	if logged != 3 {
		t.Fatalf("%d audit rows", logged)
	}
	if got := admin.ok("GET", "/api/organizations/"+acme+"/sso", nil)["SSO"].(J); got["Issuer"] != other.URL || got["Enabled"] != false {
		t.Fatalf("operator's view: %v", got)
	}
	if got := admin.ok("GET", "/api/organizations/"+rival+"/sso", nil); got["SSO"] != nil {
		t.Fatalf("the other organization got a provider: %v", got)
	}
	admin.want(404, "GET", "/api/organizations/nope/sso", nil)
}
