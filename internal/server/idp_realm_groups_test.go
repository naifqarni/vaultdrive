package server_test

import (
	"sort"
	"strings"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/keycloak"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// The realm's groups set the Drive roles of the administrators the realm
// makes, and its team group's subgroups are read-only teams that hold
// exactly the organization's members in them.
func TestRealmGroupsAndRoles(t *testing.T) {
	kc := newFakeKeycloak(t)
	c, st, _, admin := newAdminServer(t, server.Config{SignupQuota: 1 << 20, PublicURL: "https://drive.vault.test", Keycloak: kc.client()})
	created := admin.ok("POST", "/api/organizations", J{"Name": "Acme", "AdminEmail": "dana@acme.test", "Invite": false})
	orgID := created["ID"].(string)
	path := "/api/organizations/" + orgID + "/realm"

	theirs := &fakeRealm{rep: J{"realm": "Customer-Realm"}, clients: map[string]J{"mgmt": {"id": "mgmt", "clientId": "realm-management"}},
		secrets: map[string]string{}, users: map[string]*fakeKCUser{}, groups: map[string][]string{
			"drive-admins":                 {"kc-carol"},
			"drive-user-admins":            {"kc-bob"},
			"drive-security":               {"kc-bob", "kc-dave"},
			"drive-teams":                  nil,
			"drive-teams~Sales":            {"kc-bob", "kc-erin", "kc-frank"},
			"drive-teams~Ops":              {"kc-carol"},
			"drive-teams~\nEvil":           {"kc-bob"},
			"drive-teams~Pay\u202emoc.exe": {"kc-bob"},
			"drive-teams~\u200b":           {"kc-bob"},
			"drive-teams~Unverified":       {"kc-gina"},
		}}
	for _, u := range []struct{ id, email string }{{"kc-bob", "bob@gmail.test"}, {"kc-carol", "carol@gmail.test"},
		{"kc-dave", "dave@gmail.test"}, {"kc-erin", "erin@gmail.test"}, {"kc-frank", "frank@gmail.test"}} {
		theirs.users[u.id] = &fakeKCUser{User: keycloak.User{ID: u.id, Username: u.email, Email: u.email, Enabled: true, EmailVerified: true}}
		theirs.order = append(theirs.order, u.id)
	}
	theirs.users["kc-frank"].Enabled = false
	theirs.users["kc-gina"] = &fakeKCUser{User: keycloak.User{ID: "kc-gina", Username: "gina", Email: "gina@gmail.test", Enabled: true}}
	theirs.order = append(theirs.order, "kc-gina")
	kc.mu.Lock()
	kc.realms["Customer-Realm"] = theirs
	kc.mu.Unlock()
	admin.ok("POST", path+"/attach", J{"Realm": "Customer-Realm", "RealmDomains": "gmail.test", "AdminGroup": "drive-admins"})
	admin.want(400, "PUT", path, J{"TeamGroup": "a/b"})
	admin.want(400, "PUT", path, J{"UserAdminGroup": "x\ny"})
	info := admin.ok("PUT", path, J{"UserAdminGroup": "drive-user-admins", "SecurityAdminGroup": "drive-security", "TeamGroup": "drive-teams"})["Realm"].(J)
	if info["UserAdminGroup"] != "drive-user-admins" || info["SecurityAdminGroup"] != "drive-security" || info["TeamGroup"] != "drive-teams" {
		t.Fatalf("status: %v", info)
	}

	bob := addSSOMember(t, c, st, orgID, "bob@gmail.test", "kc-bob")
	carol := addSSOMember(t, c, st, orgID, "carol@gmail.test", "kc-carol")
	dave := addSSOMember(t, c, st, orgID, "dave@gmail.test", "kc-dave")
	addSSOMember(t, c, st, orgID, "frank@gmail.test", "kc-frank")
	addSSOMember(t, c, st, orgID, "gina@gmail.test", "kc-gina") // her realm address is not verified
	// Erin is in the realm but not in the organization.

	type state struct {
		role, key int
		roles     string
	}
	of := func(email string) state {
		t.Helper()
		var s state
		var id string
		if err := st.SystemQ("test").QueryRow(`SELECT m.id, m.role, m.org_key_state FROM org_members m JOIN users u ON u.id=m.user_id WHERE u.name=?`, email).
			Scan(&id, &s.role, &s.key); err != nil {
			t.Fatal(err)
		}
		s.roles = strings.Join(column(t, st, `SELECT role_id FROM org_role_assignments WHERE member_id=? ORDER BY role_id`, id), " ")
		return s
	}
	memberID := func(email string) string {
		t.Helper()
		var id string
		if err := st.SystemQ("test").QueryRow(`SELECT m.id FROM org_members m JOIN users u ON u.id=m.user_id WHERE u.name=?`, email).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	sync := admin.ok("POST", path+"/sync", nil)
	if sync["Promoted"] != float64(3) || sync["TeamsChanged"] != float64(3) {
		t.Fatalf("first sync: %v", sync)
	}
	for email, want := range map[string]state{
		"carol@gmail.test": {2, 2, "predefined-owner"},
		"bob@gmail.test":   {2, 2, "predefined-security-admin predefined-user-admin"},
		"dave@gmail.test":  {2, 0, "predefined-security-admin"}, // needs no organization key
		"frank@gmail.test": {1, 0, ""},                          // disabled in the realm
	} {
		if got := of(email); got != want {
			t.Fatalf("%s: %+v, want %+v", email, got, want)
		}
	}
	// A Security Admin made by the realm works as one.
	dave.ok("GET", "/core/v4/organizations/sharing-policy", nil)
	if again := admin.ok("POST", path+"/sync", nil); again["Promoted"] != float64(0) || again["RolesChanged"] != float64(0) || again["TeamsChanged"] != float64(0) {
		t.Fatalf("a quiet sync changed something: %v", again)
	}

	// Their roles are the realm's: Drive does not change them, even for
	// an Owner who holds the key.
	if _, err := st.SystemQ("test").Exec(`UPDATE org_members SET org_key_state=1 WHERE id=?`, memberID("carol@gmail.test")); err != nil {
		t.Fatal(err)
	}
	carol.refused("PUT", "/permissions/v1/members/"+memberID("bob@gmail.test")+"/roles", J{"Add": []string{"predefined-owner"}}, 422, 2011)

	// A realm-made Owner cannot mark themselves as holding the key, nor
	// touch who approves devices.
	if _, err := st.SystemQ("test").Exec(`UPDATE org_members SET org_key_state=2 WHERE id=?`, memberID("carol@gmail.test")); err != nil {
		t.Fatal(err)
	}
	carol.refused("PUT", "/core/v4/organizations/keys/activate", J{"TokenKeyPacket": "Z2FyYmFnZQ==", "Signature": "x"}, 422, 2011)
	if got := of("carol@gmail.test"); got.key != 2 {
		t.Fatalf("carol activated a key nobody gave her: %+v", got)
	}
	carol.refused("PUT", "/core/v4/organizations/device-approval", J{"AdminApproval": 0}, 403, 2011)
	if _, err := st.SystemQ("test").Exec(`UPDATE org_members SET org_key_state=1 WHERE id=?`, memberID("carol@gmail.test")); err != nil {
		t.Fatal(err)
	}
	carol.refused("PUT", "/core/v4/organizations/device-approval", J{"AdminApproval": 1}, 403, 2011)

	// Bob leaves the user admins but stays a security admin. Had he been
	// given the organization key, it goes: Security Admin does not use it.
	if _, err := st.SystemQ("test").Exec(`UPDATE org_members SET org_key_state=1, org_key_token='token' WHERE id=?`, memberID("bob@gmail.test")); err != nil {
		t.Fatal(err)
	}
	kc.mu.Lock()
	theirs.groups["drive-user-admins"] = nil
	theirs.groups["drive-security"] = []string{"kc-bob"}
	kc.mu.Unlock()
	admin.want(502, "POST", path+"/sync", nil) // the emptied group must answer so twice
	if got := of("dave@gmail.test"); got.role != 2 {
		t.Fatal("roles changed on one empty answer")
	}
	if got := admin.ok("POST", path+"/sync", nil); got["RolesChanged"] != float64(1) || got["Demoted"] != float64(1) {
		t.Fatalf("sync after the group changes: %v", got)
	}
	var token *string
	st.SystemQ("test").QueryRow(`SELECT org_key_token FROM org_members WHERE id=?`, memberID("bob@gmail.test")).Scan(&token)
	if got := of("bob@gmail.test"); got != (state{2, 0, "predefined-security-admin"}) || token != nil {
		t.Fatalf("bob as a security admin only: %+v, token %v", got, token)
	}
	if got := of("dave@gmail.test"); got != (state{1, 0, ""}) {
		t.Fatalf("dave after leaving: %+v", got)
	}

	// Teams: one per subgroup with a usable name, holding only active
	// members of the organization.
	type team struct{ id, owner, name, members string }
	teams := func() map[string]team {
		t.Helper()
		rows, err := st.SystemQ("test").Query(`SELECT id, user_id, name FROM labels WHERE realm_group<>'' ORDER BY name`)
		if err != nil {
			t.Fatal(err)
		}
		var list []team
		for rows.Next() {
			var tm team
			if err := rows.Scan(&tm.id, &tm.owner, &tm.name); err != nil {
				t.Fatal(err)
			}
			list = append(list, tm)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
		out := map[string]team{}
		for _, tm := range list {
			tm.members = strings.Join(column(t, st, `SELECT email FROM contact_group_members WHERE label_id=? ORDER BY email`, tm.id), " ")
			out[tm.name] = tm
		}
		return out
	}
	got := teams()
	if len(got) != 3 || got["Sales"].members != "bob@gmail.test" || got["Ops"].members != "carol@gmail.test" || got["Unverified"].members != "" ||
		got["Sales"].owner != created["AdminUserID"] {
		t.Fatalf("teams: %+v", got)
	}
	sales := got["Sales"].id
	// Bob sees Sales, with only its members: not the owner, who holds it.
	names := func(c *client) []string {
		var out []string
		for _, l := range c.ok("GET", "/core/v4/labels?Type=2", nil)["Labels"].([]any) {
			out = append(out, l.(J)["Name"].(string))
		}
		sort.Strings(out)
		return out
	}
	if n := names(bob); strings.Join(n, ",") != "Acme,Sales" { // Acme: the whole organization
		t.Fatalf("bob's groups: %v", n)
	}
	res := bob.ok("GET", "/contacts/v4/contacts/emails?LabelID="+sales, nil)
	for _, e := range res["ContactEmails"].([]any) {
		if m := e.(J)["Email"].(string); m != "bob@gmail.test" {
			t.Fatalf("someone outside the realm group is in the team: %s", m)
		}
	}
	// Read-only for everyone, administrators included.
	bob.refused("PUT", "/core/v4/labels/"+sales, J{"Name": "Mine", "Color": "#000000"}, 422, 2011)
	ops := got["Ops"].id
	carol.refused("DELETE", "/core/v4/labels/"+ops, nil, 422, 2011)
	carol.refused("PUT", "/contacts/v4/contacts/emails/label", J{"LabelID": ops, "ContactEmailIDs": []string{"x"}}, 422, 2011)

	// Renamed, emptied and removed in the realm.
	kc.mu.Lock()
	theirs.groups["drive-teams~Sales"] = []string{"kc-carol"}
	delete(theirs.groups, "drive-teams~Ops")
	kc.mu.Unlock()
	admin.ok("POST", path+"/sync", nil)
	if got := teams(); len(got) != 2 || got["Sales"].members != "carol@gmail.test" || got["Sales"].id != sales {
		t.Fatalf("teams after the realm changed: %+v", got)
	}
	if n := names(bob); strings.Join(n, ",") != "Acme" {
		t.Fatalf("bob still sees %v", n)
	}

	// Every subgroup gone at once: acted on only when two syncs say so.
	kc.mu.Lock()
	saved := map[string][]string{}
	for k, v := range theirs.groups {
		if strings.HasPrefix(k, "drive-teams~") {
			saved[k] = v
			delete(theirs.groups, k)
		}
	}
	kc.mu.Unlock()
	admin.want(502, "POST", path+"/sync", nil)
	if got := teams(); len(got) != 2 {
		t.Fatalf("one empty answer removed teams: %+v", got)
	}
	kc.mu.Lock()
	for k, v := range saved {
		theirs.groups[k] = v
	}
	kc.mu.Unlock()
	admin.ok("POST", path+"/sync", nil)

	// A missing team group changes no team, and roles still sync.
	admin.ok("PUT", path, J{"TeamGroup": "gone"})
	admin.want(502, "POST", path+"/sync", nil)
	if got := teams(); len(got) != 2 {
		t.Fatalf("a missing group changed teams: %+v", got)
	}
	// No team group: the teams stay, as ordinary teams of the owner.
	admin.ok("PUT", path, J{"TeamGroup": ""})
	admin.ok("POST", path+"/sync", nil)
	var plain int
	st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM labels WHERE id=? AND realm_group='' AND team=1`, sales).Scan(&plain)
	if plain != 1 {
		t.Fatal("the team did not become an ordinary team")
	}

	// No role group left: the realm's administrators are the web app's now.
	admin.ok("PUT", path, J{"AdminGroup": "", "UserAdminGroup": "", "SecurityAdminGroup": ""})
	var byIdP int
	st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM org_members WHERE org_id=? AND admin_by_idp=1`, orgID).Scan(&byIdP)
	if byIdP != 0 {
		t.Fatal("administrators are still the realm's")
	}

	found := map[string]bool{}
	for _, e := range admin.ok("GET", "/api/audit", nil)["Events"].([]any) {
		found[e.(J)["Action"].(string)] = true
	}
	for _, want := range []string{"operator.org_realm_team_group", "operator.org_realm_user_admin_group", "sso.member_roles_changed",
		"sso.team_synced", "sso.team_removed"} {
		if !found[want] {
			t.Fatalf("%s is not in the audit log", want)
		}
	}
}

// An organization can stop administrators from letting members' new
// devices in; only an Owner holding the organization key turns it back on.
func TestAdminDeviceApprovalSwitch(t *testing.T) {
	alice, st := newSSOAlice(t)
	if got := alice.ok("GET", "/core/v4/organizations/device-approval", nil); got["AdminApproval"] != float64(1) {
		t.Fatalf("default: %v", got)
	}
	browser := anotherSession(t, st, alice)
	dev := browser.ok("POST", "/auth/v4/devices", J{"Name": "Edge", "ActivationToken": "pgp-message", "ConfirmationCodeVersion": 1})["AuthDevice"].(J)
	id := dev["ID"].(string)
	browser.ok("PUT", "/auth/v4/devices/"+id+"/admin", nil)

	alice.refused("PUT", "/core/v4/organizations/device-approval", J{"AdminApproval": 2}, 422, 2001)
	if got := alice.ok("PUT", "/core/v4/organizations/device-approval", J{"AdminApproval": 0}); got["AdminApproval"] != float64(0) {
		t.Fatalf("off: %v", got)
	}
	// The waiting request goes back to the member, and cannot be made again.
	if p := alice.ok("GET", "/core/v4/members/devices/pending", nil)["MemberAuthDevices"].([]any); len(p) != 0 {
		t.Fatalf("pending while off: %v", p)
	}
	if s := deviceStates(t, browser)[id]; s != 2 {
		t.Fatalf("device state after turning off: %v", s)
	}
	browser.refused("PUT", "/auth/v4/devices/"+id+"/admin", nil, 422, 2011)
	memberID := alice.ok("GET", "/core/v4/members/me", nil)["Member"].(J)["ID"].(string)
	user := alice.ok("GET", "/core/v4/users", nil)["User"].(J)
	keyID := user["Keys"].([]any)[0].(J)["ID"].(string)
	unlocked, err := alice.unlockUserKey("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	relocked, _ := unlocked.Lock([]byte("new passphrase"))
	arm, _ := relocked.Armor()
	alice.refused("POST", "/core/v4/members/"+memberID+"/devices/reset",
		J{"AuthDeviceID": id, "EncryptedSecret": "admin-ciphertext", "UserKeys": []J{{"ID": keyID, "PrivateKey": arm}}}, 422, 2011)

	// Without the organization key, an Owner cannot turn it back on.
	if _, err := st.SystemQ("test").Exec(`UPDATE org_members SET org_key_state=2 WHERE id=?`, memberID); err != nil {
		t.Fatal(err)
	}
	alice.refused("PUT", "/core/v4/organizations/device-approval", J{"AdminApproval": 1}, 403, 2011)
	if _, err := st.SystemQ("test").Exec(`UPDATE org_members SET org_key_state=1 WHERE id=?`, memberID); err != nil {
		t.Fatal(err)
	}
	alice.ok("PUT", "/core/v4/organizations/device-approval", J{"AdminApproval": 1})
	browser.ok("PUT", "/auth/v4/devices/"+id+"/admin", nil)

	// Approving re-locks the member's own keys; it never swaps in others.
	_, other := lockedKey(t, "mallory@example.test", []byte("passphrase"))
	alice.refused("POST", "/core/v4/members/"+memberID+"/devices/reset",
		J{"AuthDeviceID": id, "EncryptedSecret": "admin-ciphertext", "UserKeys": []J{{"ID": keyID, "PrivateKey": other}}}, 422, 2001)
	alice.ok("POST", "/core/v4/members/"+memberID+"/devices/reset",
		J{"AuthDeviceID": id, "EncryptedSecret": "admin-ciphertext", "UserKeys": []J{{"ID": keyID, "PrivateKey": arm}}})
}

// column reads one text column of a query's rows.
func column(t *testing.T, st *store.Store, q string, args ...any) []string {
	t.Helper()
	rows, err := st.SystemQ("test").Query(q, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}
