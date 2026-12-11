package server_test

import (
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// An organization's administrator may not point single sign-on at a
// private or local address, which would have the server make requests
// into its own network. The provider the operator set may be anywhere.
func TestOrganizationSSOPrivateIssuer(t *testing.T) {
	idp, other := newFakeIdP(t), newFakeIdP(t) // both on 127.0.0.1
	c, st, _, admin := newAdminServer(t, server.Config{SignupQuota: 1 << 20})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@acme.test", Password: []byte("correct horse"), MaxSpace: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	alice := c.as("", "")
	if status, res := alice.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	alice.ok("PUT", "/core/v4/organizations/name", J{"Name": "Acme"})
	acme := admin.ok("GET", "/api/organizations", nil)["Organizations"].([]any)[0].(J)["ID"].(string)
	admin.ok("PUT", "/api/organizations/"+acme+"/sso", J{"Domain": "acme.test", "Issuer": idp.URL, "ClientID": "vaultdrive", "ClientSecret": "idp-secret"})
	orgSet := func() (issuer string, set int) {
		t.Helper()
		if err := st.DB.QueryRow(`SELECT issuer, org_set FROM sso_providers WHERE org_id=?`, acme).Scan(&issuer, &set); err != nil {
			t.Fatal(err)
		}
		return
	}

	alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse")) // the provider is a password change

	// The operator's provider, on this machine, keeps working, and the
	// administrator may change its other settings.
	alice.ok("PUT", "/core/v4/organizations/sso", J{"Issuer": idp.URL, "ClientID": "vaultdrive", "Required": true})
	if issuer, set := orgSet(); issuer != idp.URL || set != 0 {
		t.Fatalf("after a change that keeps the operator's issuer: %s %d", issuer, set)
	}

	// Another issuer at a local address is refused, and nothing changes.
	alice.refused("PUT", "/core/v4/organizations/sso", J{"Issuer": other.URL, "ClientID": "drive", "ClientSecret": "s"}, 422, 2011)
	alice.refused("PUT", "/core/v4/organizations/sso", J{"Issuer": "http://localhost:1", "ClientID": "drive", "ClientSecret": "s"}, 422, 2011)
	if issuer, set := orgSet(); issuer != idp.URL || set != 0 {
		t.Fatalf("after a refused change: %s %d", issuer, set)
	}

	// A provider the administrator set is reached at public addresses only
	// at sign-in too, not just when it is saved.
	if _, err := st.DB.Exec(`UPDATE sso_providers SET org_set=1 WHERE org_id=?`, acme); err != nil {
		t.Fatal(err)
	}
	alice.refused("PUT", "/core/v4/organizations/sso", J{"Issuer": idp.URL, "ClientID": "vaultdrive"}, 422, 2011)

	// When the operator sets the provider again, it is the operator's.
	admin.ok("PUT", "/api/organizations/"+acme+"/sso", J{"Domain": "acme.test", "Issuer": idp.URL, "ClientID": "vaultdrive", "ClientSecret": "idp-secret"})
	if _, set := orgSet(); set != 0 {
		t.Fatal("the operator's provider still counts as the administrator's")
	}
	alice.ok("PUT", "/core/v4/organizations/sso", J{"Issuer": idp.URL, "ClientID": "vaultdrive"})
}
