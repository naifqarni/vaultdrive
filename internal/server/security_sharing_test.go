package server_test

import (
	"encoding/base64"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
)

// An editor who manages access only because the owner lets editors share
// cannot raise their own role, hand out administrator rights, act on the
// administrators the owner chose, or stop the owner's share. When the
// owner turns the setting off, they are an editor again.
func TestLentAdminCannotEscalate(t *testing.T) {
	alice, bob, carol, mallory, _, _ := newOrgWithMembers(t)
	v, root := alice.bootstrap()
	bob.bootstrap()
	carol.bootstrap()
	mallory.bootstrap()
	shareID := alice.newShare(v, alice.folder(v, root, "team"))
	sp := "/drive/v2/shares/" + shareID
	bob.ok("POST", "/drive/v2/shares/invitations/"+alice.invite(shareID, "bob@example.test", 6)+"/accept", J{"SessionKeySignature": "sks"})
	carol.ok("POST", "/drive/v2/shares/invitations/"+alice.invite(shareID, "carol@example.test", 22)+"/accept", J{"SessionKeySignature": "sks"})
	alice.ok("PUT", "/drive/shares/"+shareID+"/editors-can-share", J{"Value": true})

	memberID := func(email string) string {
		for _, m := range alice.ok("GET", sp+"/members", nil)["Members"].([]any) {
			if m.(J)["Email"] == email {
				return m.(J)["MemberID"].(string)
			}
		}
		t.Fatalf("no member %s", email)
		return ""
	}
	storedPerms := func(email string) float64 {
		alice.ok("PUT", "/drive/shares/"+shareID+"/editors-can-share", J{"Value": false})
		defer alice.ok("PUT", "/drive/shares/"+shareID+"/editors-can-share", J{"Value": true})
		for _, m := range alice.ok("GET", sp+"/members", nil)["Members"].([]any) {
			if m.(J)["Email"] == email {
				return m.(J)["Permissions"].(float64)
			}
		}
		return 0
	}
	bobID, carolID := memberID("bob@example.test"), memberID("carol@example.test")

	status, res := bob.call("PUT", sp+"/members/"+bobID, J{"Permissions": 22})
	expectAPIError(t, "editor makes self admin", status, res, 422, 2011)
	if got := storedPerms("bob@example.test"); got != 6 {
		t.Fatalf("bob's stored role: %v, want 6", got)
	}
	status, res = bob.call("PUT", sp+"/members/"+carolID, J{"Permissions": 4})
	expectAPIError(t, "editor demotes the owner's admin", status, res, 422, 2011)
	status, res = bob.call("DELETE", sp+"/members/"+carolID, nil)
	expectAPIError(t, "editor removes the owner's admin", status, res, 422, 2011)
	status, res = bob.call("POST", sp+"/invitations", J{"Invitation": J{"InviterEmail": "bob@example.test", "InviteeEmail": "mallory@example.test",
		"Permissions": 22, "KeyPacket": base64.StdEncoding.EncodeToString([]byte("kp")), "KeyPacketSignature": "kps"}})
	expectAPIError(t, "editor invites an admin", status, res, 422, 2011)
	status, res = bob.call("DELETE", "/drive/shares/"+shareID+"?Force=1", nil)
	expectAPIError(t, "editor stops the owner's share", status, res, 422, 2011)

	// What the setting does lend still works: inviting an editor.
	inv := bob.ok("POST", sp+"/invitations", J{"Invitation": J{"InviterEmail": "bob@example.test", "InviteeEmail": "mallory@example.test",
		"Permissions": 6, "KeyPacket": base64.StdEncoding.EncodeToString([]byte("kp")), "KeyPacketSignature": "kps"}})["Invitation"].(J)["InvitationID"].(string)
	status, res = bob.call("PUT", sp+"/invitations/"+inv, J{"Permissions": 22})
	expectAPIError(t, "editor raises an invitation to admin", status, res, 422, 2011)

	// The owner's administrator keeps full rights.
	carol.ok("PUT", sp+"/members/"+bobID, J{"Permissions": 4})
	if got := storedPerms("bob@example.test"); got != 4 {
		t.Fatalf("bob after carol's change: %v, want 4", got)
	}
}

// A signed-in user who has not opened a link gets its keys only within the
// link's access limit, and only so many links at a time.
func TestTokenInfoLimits(t *testing.T) {
	alice, bob, _, _, _, _ := newOrgWithMembers(t)
	v, root := alice.bootstrap()
	bob.bootstrap()
	shareID := alice.newShare(v, alice.folder(v, root, "team"))
	token, urlID := alice.publicURL(shareID, "link password", 0)
	bob.ok("GET", "/drive/urls/"+token, nil)
	alice.ok("PUT", "/drive/shares/"+shareID+"/urls/"+urlID, J{"MaxAccesses": 1})
	// Opening it once uses the one access.
	if status, res := publicLogin(&client{t: t, base: alice.base}, token, "link password"); status != 200 {
		t.Fatalf("open the link: %d %v", status, res)
	}
	bob.refused("GET", "/drive/urls/"+token, nil, 422, 2501)
	alice.ok("GET", "/drive/urls/"+token, nil) // the owner still can
}

// One address gets only so many invitation emails, however they are set
// off, and the duplicate check ignores letter case.
func TestInviteMailLimits(t *testing.T) {
	alice, _, _, _, _, _ := newOrgWithMembers(t)
	v, root := alice.bootstrap()
	shareID := alice.newShare(v, alice.folder(v, root, "team"))
	addr := alice.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"]
	ep := "/drive/v2/shares/" + shareID + "/external-invitations"
	ext := func(email string) J {
		return J{"ExternalInvitation": J{"InviterAddressID": addr, "InviteeEmail": email, "Permissions": 4, "ExternalInvitationSignature": "sig"},
			"EmailDetails": J{"Message": "hi"}}
	}
	id := alice.ok("POST", ep, ext("zed@outside.test"))["ExternalInvitation"].(J)["ExternalInvitationID"].(string)
	if status, _ := alice.call("POST", ep, ext("Zed@Outside.test")); status != 422 {
		t.Fatal("the same person was invited twice by changing letter case")
	}
	for i := 0; i < 8; i++ { // 2 so far, 10 in all
		alice.ok("POST", ep+"/"+id+"/sendemail", nil)
	}
	alice.refused("POST", ep+"/"+id+"/sendemail", nil, 422, 2028)
}

// A visitor with a write link permanently deletes only what their own
// session created, not the owner's trash.
func TestPublicEditorCannotPurgeOwnersTrash(t *testing.T) {
	alice, _, _, _, _, _ := newOrgWithMembers(t)
	v, root := alice.bootstrap()
	shared := alice.folder(v, root, "team")
	old := alice.folder(v, shared, "old")
	shareID := alice.newShare(v, shared)
	token, urlID := alice.publicURL(shareID, "link password", 0)
	alice.ok("PUT", "/drive/shares/"+shareID+"/urls/"+urlID, J{"Permissions": 6})
	alice.ok("POST", "/drive/v2/volumes/"+v+"/trash_multiple", J{"LinkIDs": []string{old}})

	anon := &client{t: t, base: alice.base}
	if status, res := publicLogin(anon, token, "link password"); status != 200 {
		t.Fatalf("open the link: %d %v", status, res)
	}
	r := anon.ok("POST", "/drive/urls/"+token+"/folders/"+shared+"/delete_multiple", J{"Links": []J{{"LinkID": old}}})["Responses"].([]any)
	if code := r[0].(J)["Response"].(J)["Code"].(float64); code == 1000 {
		t.Fatal("a visitor permanently deleted the owner's trashed folder")
	}
}

// Roles narrow what an administrator may do: a User Admin manages plain
// members, but cannot hand out roles, make admins, act on the Owner or
// change the organization's own settings.
func TestUserAdminRoleIsEnforced(t *testing.T) {
	alice, bob, carol, _, st, orgID := newOrgWithMembers(t)
	var aliceID string
	if err := st.DB.QueryRow(`SELECT id FROM org_members WHERE org_id=? AND user_id=(SELECT id FROM users WHERE name='alice')`, orgID).Scan(&aliceID); err != nil {
		t.Fatal(err)
	}
	// Before: bob, an admin with no stored role, holds Owner implicitly.
	bob.ok("GET", "/core/v4/organizations/sharing-policy", nil)

	alice.ok("PUT", "/permissions/v1/members/m-bob/roles", J{"Add": []string{"predefined-user-admin"}, "Remove": []string{"predefined-owner"}})
	if res := bob.ok("GET", "/permissions/v1/me", nil); len(res["Roles"].([]any)) != 1 {
		t.Fatalf("bob's roles: %v", res)
	}
	// What a User Admin does.
	bob.ok("PUT", "/core/v4/members/m-carol/name", J{"Name": "Carol C"})
	bob.ok("GET", "/core/v4/members/m-carol/addresses", nil)
	// What only an Owner does.
	bob.refused("PUT", "/permissions/v1/members/m-bob/roles", J{"Add": []string{"predefined-owner"}}, 403, 2011)
	bob.refused("PUT", "/permissions/v1/members/m-carol/roles", J{"Add": []string{"predefined-owner"}}, 403, 2011)
	bob.refused("PUT", "/core/v4/members/m-carol/role", J{"Role": 2}, 403, 2011)
	bob.refused("PUT", "/core/v4/members/"+aliceID+"/disable", nil, 403, 2011)
	bob.refused("PUT", "/core/v4/organizations/sharing-policy", J{"ExternalSharing": 0}, 403, 2011)
	bob.refused("PUT", "/core/v4/organizations/settings", J{"ShowName": true}, 403, 2011)
	bob.refused("GET", "/core/v4/organizations/scim", nil, 403, 2011)
	bob.refused("GET", "/account/organization/events/organization", nil, 403, 2011)
	// A plain member is no administrator, whatever role they hold.
	carol.refused("GET", "/core/v4/organizations/sharing-policy", nil, 403, 2011)
	// The Owner still does all of it.
	alice.ok("GET", "/core/v4/organizations/scim", nil)
	alice.ok("GET", "/account/organization/events/organization", nil)
}

// Each administrator role opens its own routes and not the other's. A
// Security Admin who is not an administrator opens none of them, and a
// User Admin does not act on the devices of an Owner or another admin.
func TestAdminRoleRoutes(t *testing.T) {
	alice, bob, carol, _, st, orgID := newOrgWithMembers(t)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := st.DB.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	// dave is a second administrator.
	daveID, err := account.Create(st, account.Params{Name: "dave", Email: "dave@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO org_members(id,org_id,user_id,role,private,created) VALUES('m-dave',?,?,2,1,1)`, orgID, daveID)
	dave := alice.as("", "")
	if status, res := dave.login("dave", "correct horse"); status != 200 {
		t.Fatalf("login dave: %v", res)
	}
	var aliceID string
	if err := st.DB.QueryRow(`SELECT id FROM org_members WHERE org_id=? AND user_id=(SELECT id FROM users WHERE name='alice')`, orgID).Scan(&aliceID); err != nil {
		t.Fatal(err)
	}

	// bob: User Admin. dave: Security Admin alone, stored directly (removing
	// Owner through the API demotes an admin left with no role that needs
	// the organization key). carol: a plain member holding Security Admin.
	alice.ok("PUT", "/permissions/v1/members/m-bob/roles", J{"Add": []string{"predefined-user-admin"}, "Remove": []string{"predefined-owner"}})
	exec(`INSERT INTO org_role_assignments(member_id, role_id, created) VALUES('m-dave','predefined-security-admin',1)`)
	alice.ok("PUT", "/permissions/v1/members/m-carol/roles", J{"Add": []string{"predefined-security-admin"}})
	for _, c := range []struct {
		who  *client
		role string
	}{{bob, "User Admin"}, {dave, "Security Admin"}, {carol, "Security Admin"}} {
		roles := c.who.ok("GET", "/permissions/v1/me", nil)["Roles"].([]any)
		if len(roles) != 1 || roles[0].(J)["Name"] != c.role {
			t.Fatalf("roles: %v, want %s", roles, c.role)
		}
	}

	// A device each of carol, alice and dave waits for an administrator.
	for _, name := range []string{"carol", "alice", "dave"} {
		exec(`INSERT INTO auth_devices(id,user_id,state,name,token_hash,activation_token,created,last_activity)
			VALUES(?,(SELECT id FROM users WHERE name=?),3,'Phone','hash','pgp-message',1,1)`, "dev-"+name, name)
	}

	const userAdmin, securityAdmin = "user", "security"
	routes := []struct {
		role, method, path string
		body               any
		want               int // the status when the role is allowed
	}{
		{userAdmin, "GET", "/core/v4/organizations/guests", nil, 200},
		{userAdmin, "DELETE", "/core/v4/organizations/guests/nobody", nil, 422}, // let in, then not found
		{userAdmin, "GET", "/core/v4/members/devices/dev-carol", nil, 200},
		{userAdmin, "PUT", "/core/v4/members/m-carol/devices/dev-carol/reject", nil, 200},
		{userAdmin, "GET", "/core/v4/members/search/summary", nil, 200},
		{userAdmin, "GET", "/permissions/v1/roles", nil, 200},
		{userAdmin, "GET", "/permissions/v1/roles/details", nil, 200},
		{userAdmin, "GET", "/permissions/v1/catalog", nil, 200},
		{userAdmin, "POST", "/permissions/v1/members/roles", J{"MemberIDs": []string{"m-carol"}}, 200},
		{securityAdmin, "PUT", "/core/v4/organizations/settings/admin-optional-for-password-change", J{"AdminOptionalForPasswordChange": true}, 200},
		{securityAdmin, "POST", "/core/v4/organizations/2fa/remind", nil, 422}, // let in; no mail server here
		{securityAdmin, "POST", "/core/v4/organizations/members/without-recovery/remind", nil, 422},
		{securityAdmin, "PUT", "/core/v4/organizations/settings/logauth", J{"LogAuth": 1}, 200},
		{securityAdmin, "GET", "/account/organization/events/organization", nil, 200},
		{securityAdmin, "GET", "/account/organization/events/organization/event-types", nil, 200},
		{securityAdmin, "GET", "/account/organization/events/auth?Emails[]=carol@example.test", nil, 200},
		{securityAdmin, "GET", "/account/organization/events/export/organization", nil, 200},
		{securityAdmin, "GET", "/core/v4/organizations/sharing-policy", nil, 200},
		{securityAdmin, "PUT", "/core/v4/organizations/sharing-policy", J{"ExternalSharing": 0}, 200},
		{securityAdmin, "GET", "/drive/v2/organization/watermark", nil, 200},
		{securityAdmin, "PUT", "/drive/v2/organization/watermark", J{"Policy": wmPolicy(nil)}, 200},
	}
	for _, r := range routes {
		allowed, other := bob, dave
		if r.role == securityAdmin {
			allowed, other = dave, bob
		}
		// The refusals first, so a route that changes something runs once.
		other.refused(r.method, r.path, r.body, 403, 2011)
		carol.refused(r.method, r.path, r.body, 403, 2011)
		if status, res := allowed.call(r.method, r.path, r.body); status != r.want {
			t.Errorf("%s %s as %s admin: %d %v, want %d", r.method, r.path, r.role, status, res, r.want)
		}
	}

	// Routes that show an administrator more than a member, rather than
	// refusing, show the extra only to a role that grants it, as the
	// routes above do: here reading users, and managing them for shares
	// whose holder is gone.
	exec(`UPDATE organizations SET admin_device_approval=1 WHERE id=?`, orgID)
	list := func(c *client, path, key string) []any {
		t.Helper()
		return c.ok("GET", path, nil)[key].([]any)
	}
	if p := list(bob, "/core/v4/members/devices/pending", "MemberAuthDevices"); len(p) == 0 {
		t.Fatalf("pending devices for a User Admin: %v", p)
	}
	if p := list(dave, "/core/v4/members/devices/pending", "MemberAuthDevices"); len(p) != 0 {
		t.Fatalf("pending devices for a Security Admin: %v", p)
	}
	if m := list(bob, "/core/v4/members", "Members"); len(m) < 4 {
		t.Fatalf("members for a User Admin: %v", m)
	}
	if m := list(dave, "/core/v4/members", "Members"); len(m) != 1 || m[0].(J)["ID"] != "m-dave" {
		t.Fatalf("members for a Security Admin: %v", m)
	}
	bob.ok("GET", "/core/v4/members/m-carol", nil)
	dave.ok("GET", "/core/v4/members/m-dave", nil)
	dave.refused("GET", "/core/v4/members/m-carol", nil, 422, 2501)
	alice.ok("GET", "/drive/v2/organization/orphaned-shares", nil)
	dave.refused("GET", "/drive/v2/organization/orphaned-shares", nil, 403, 2011)

	// A User Admin manages plain members only: not the Owner's devices, nor
	// another administrator's.
	_, arm := lockedKey(t, "alice@example.test", []byte("pass"))
	reset := J{"AuthDeviceID": "dev-alice", "EncryptedSecret": "admin-ciphertext", "UserKeys": []J{{"ID": "k", "PrivateKey": arm}}}
	bob.refused("GET", "/core/v4/members/devices/dev-alice", nil, 403, 2011)
	bob.refused("PUT", "/core/v4/members/"+aliceID+"/devices/dev-alice/reject", nil, 403, 2011)
	bob.refused("POST", "/core/v4/members/"+aliceID+"/devices/reset", reset, 403, 2011)
	bob.refused("GET", "/core/v4/members/devices/dev-dave", nil, 403, 2011)
	bob.refused("PUT", "/core/v4/members/m-dave/devices/dev-dave/reject", nil, 403, 2011)
	// The Owner still does.
	alice.ok("GET", "/core/v4/members/devices/dev-dave", nil)
	alice.ok("PUT", "/core/v4/members/"+aliceID+"/devices/dev-alice/reject", nil)
}
