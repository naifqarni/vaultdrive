package server_test

import "testing"

// The server holds administrators to their roles: a User Admin manages
// people but not security or keys, a Security Admin (who needs no
// organization key, so may be a plain member) manages security and reads
// the audit log, and an administrator with no role keeps Owner.
func TestOrganizationDelegatedRoles(t *testing.T) {
	alice, bob, carol, _, st, _ := newOrgWithMembers(t)
	assign := func(member, role string) {
		t.Helper()
		if _, err := st.DB.Exec(`INSERT INTO org_role_assignments(member_id, role_id, created) VALUES(?,?,1)`, member, role); err != nil {
			t.Fatal(err)
		}
	}

	// A plain member is no administrator at all.
	carol.refused("GET", "/account/organization/events/organization", nil, 403, 2011)
	carol.refused("GET", "/core/v4/organizations/sharing-policy", nil, 403, 2011)

	assign("m-bob", "predefined-user-admin")
	assign("m-carol", "predefined-security-admin")

	// User Admin: people, yes.
	bob.ok("GET", "/permissions/v1/roles", nil)
	bob.ok("GET", "/core/v4/members/m-carol", nil)
	bob.ok("PUT", "/core/v4/members/m-carol/name", J{"Name": "Carol C"})
	// Security, the audit log, keys and roles, no.
	bob.refused("GET", "/account/organization/events/organization", nil, 403, 2011)
	bob.refused("GET", "/core/v4/organizations/sharing-policy", nil, 403, 2011)
	bob.refused("PUT", "/core/v4/organizations/settings/logauth", J{"LogAuth": 1}, 403, 2011)
	bob.refused("GET", "/core/v4/organizations/sso", nil, 403, 2011)
	bob.refused("GET", "/core/v4/organizations/keys/backup", nil, 403, 2011)
	bob.refused("PUT", "/permissions/v1/members/m-bob/roles", J{"Add": []string{"predefined-owner"}}, 403, 2011)
	// Making someone an administrator would make them an Owner.
	bob.refused("PUT", "/core/v4/members/m-carol/role", J{"Role": 2}, 403, 2011)

	// Security Admin: security and the audit log, yes.
	carol.ok("GET", "/account/organization/events/organization", nil)
	carol.ok("GET", "/core/v4/organizations/sharing-policy", nil)
	carol.ok("GET", "/core/v4/organizations/sso", nil)
	carol.ok("PUT", "/core/v4/organizations/settings/logauth", J{"LogAuth": 1})
	// People and keys, no.
	carol.refused("GET", "/permissions/v1/roles", nil, 403, 2011)
	carol.refused("PUT", "/core/v4/members/m-bob/name", J{"Name": "Bob B"}, 403, 2011)
	carol.refused("GET", "/core/v4/organizations/keys/backup", nil, 403, 2011)
	carol.refused("POST", "/core/v4/members", J{"Name": "dave", "Private": 1, "MaxSpace": 1}, 403, 2011)

	// The roles say so to the app.
	me := carol.ok("GET", "/permissions/v1/me", nil)
	perms, _ := me["Permissions"].([]any)
	has := map[string]bool{}
	for _, p := range perms {
		has[p.(string)] = true
	}
	if !has["account.activity_log.read"] || has["account.user.update"] {
		t.Fatalf("Security Admin permissions: %v", perms)
	}

	// An administrator with no stored role keeps every right.
	alice.ok("GET", "/account/organization/events/organization", nil)
	alice.ok("GET", "/core/v4/organizations/sharing-policy", nil)
	alice.refused("GET", "/core/v4/organizations/keys/backup", nil, 422, 2501) // past the role check: no backup key yet
	alice.ok("GET", "/permissions/v1/roles", nil)

	// Taking the role away takes the rights with it.
	if _, err := st.DB.Exec(`DELETE FROM org_role_assignments WHERE member_id='m-carol'`); err != nil {
		t.Fatal(err)
	}
	carol.refused("GET", "/account/organization/events/organization", nil, 403, 2011)
}
