package server_test

import (
	"testing"
	"time"
)

// The server holds members to the organization's two-factor requirement
// once the grace period is over: they keep their account settings, to set
// a second factor up, and lose Drive and the organization's console.
func TestOrganizationTwoFactorEnforced(t *testing.T) {
	alice, bob, carol, mallory, st, orgID := newOrgWithMembers(t)
	give2FA := func(name string) {
		t.Helper()
		if _, err := st.DB.Exec(`INSERT INTO totp(user_id, secret) SELECT id, 'JBSWY3DPEHPK3PXP' FROM users WHERE name=?`, name); err != nil {
			t.Fatal(err)
		}
	}

	// Bad grace periods, and enforcing at once without a second factor of
	// one's own, are refused.
	alice.refused("PUT", "/core/v4/organizations/require2fa", J{"Require": 2, "GracePeriodDays": 91}, 422, 2001)
	alice.refused("PUT", "/core/v4/organizations/require2fa", J{"Require": 2, "GracePeriodDays": -1}, 422, 2001)
	alice.refused("PUT", "/core/v4/organizations/require2fa", J{"Require": 2, "GracePeriodDays": 0}, 422, 2011)

	// With the default grace period, nothing is enforced yet.
	o := alice.ok("PUT", "/core/v4/organizations/require2fa", J{"Require": 2})["Organization"].(J)
	enforce, _ := o["TwoFactorEnforceTime"].(float64)
	if d := time.Until(time.Unix(int64(enforce), 0)); d < 13*24*time.Hour || d > 15*24*time.Hour {
		t.Fatalf("enforce time %v is not about 14 days away", d)
	}
	carol.ok("GET", "/drive/volumes", nil)

	// Enforced at once.
	give2FA("alice")
	alice.ok("DELETE", "/core/v4/organizations/require2fa", nil)
	alice.ok("PUT", "/core/v4/organizations/require2fa", J{"Require": 2, "GracePeriodDays": 0})
	carol.refused("GET", "/drive/volumes", nil, 403, 2011)
	bob.refused("GET", "/drive/volumes", nil, 403, 2011)
	bob.refused("PUT", "/core/v4/organizations/require2fa", J{"Require": 1}, 403, 2011)
	bob.refused("GET", "/account/organization/events/organization", nil, 403, 2011)
	// Their account settings still work, to set a second factor up.
	carol.ok("GET", "/core/v4/users", nil)
	carol.ok("GET", "/core/v4/settings", nil)
	carol.ok("GET", "/core/v4/settings/2fa/totp/secret", nil)
	// Members with a second factor, and other organizations, carry on.
	alice.ok("GET", "/drive/volumes", nil)
	mallory.ok("GET", "/drive/volumes", nil)

	// Administrators only: carol carries on, bob does not until he sets
	// up a second factor.
	alice.ok("PUT", "/core/v4/organizations/require2fa", J{"Require": 1})
	carol.ok("GET", "/drive/volumes", nil)
	bob.refused("GET", "/drive/volumes", nil, 403, 2011)
	give2FA("bob")
	bob.ok("GET", "/drive/volumes", nil)

	// An account that signs in through the identity provider is left to it.
	alice.ok("PUT", "/core/v4/organizations/require2fa", J{"Require": 2, "GracePeriodDays": 0})
	carol.refused("GET", "/drive/volumes", nil, 403, 2011)
	if _, err := st.DB.Exec(`UPDATE users SET sso=1 WHERE name='carol'`); err != nil {
		t.Fatal(err)
	}
	carol.ok("GET", "/drive/volumes", nil)

	// Refusals are audited, once per account per hour.
	var n int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM audit_events WHERE tenant_id=? AND action='auth.2fa_required_refused'`, orgID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 2 { // carol and bob
		t.Fatalf("refusals audited: %d, want 2", n)
	}

	// Turning the requirement off ends it.
	if _, err := st.DB.Exec(`UPDATE users SET sso=0 WHERE name='carol'`); err != nil {
		t.Fatal(err)
	}
	alice.ok("DELETE", "/core/v4/organizations/require2fa", nil)
	carol.ok("GET", "/drive/volumes", nil)
}
