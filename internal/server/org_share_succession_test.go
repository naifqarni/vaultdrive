package server_test

import (
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// addOrgMember adds a signed-in account to the organization with a role
// (1 member, 2 administrator).
func addOrgMember(t *testing.T, alice *client, st *store.Store, orgID, name string, role int) *client {
	t.Helper()
	id, err := account.Create(st, account.Params{Name: name, Email: name + "@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SystemQ("test").Exec(`INSERT INTO org_members(id,org_id,user_id,role,private,created) VALUES(?,?,?,?,1,1)`, "m-"+name, orgID, id, role); err != nil {
		t.Fatal(err)
	}
	c := alice.as("", "")
	if status, res := c.login(name, "correct horse"); status != 200 {
		t.Fatalf("login %s: %v", name, res)
	}
	return c
}

// orphaned lists the shares the administrator is asked to hand over, by share.
func orphaned(c *client) map[string]J {
	c.t.Helper()
	out := map[string]J{}
	for _, s := range c.ok("GET", "/drive/v2/organization/orphaned-shares", nil)["Shares"].([]any) {
		out[s.(J)["ShareID"].(string)] = s.(J)
	}
	return out
}

func candidates(t *testing.T, s J) []string {
	t.Helper()
	var out []string
	for _, c := range s["Candidates"].([]any) {
		out = append(out, c.(J)["Email"].(string)+"="+c.(J)["MemberID"].(string))
	}
	return out
}

func memberIDOf(t *testing.T, st *store.Store, shareID, email string) string {
	t.Helper()
	var id string
	if err := st.SystemQ("test").QueryRow(`SELECT id FROM members WHERE share_id=? AND email=?`, shareID, email).Scan(&id); err != nil {
		t.Fatalf("member %s of %s: %v", email, shareID, err)
	}
	return id
}

func storedPerms(t *testing.T, st *store.Store, memberID string) int {
	t.Helper()
	var p int
	if err := st.SystemQ("test").QueryRow(`SELECT permissions FROM members WHERE id=?`, memberID).Scan(&p); err != nil {
		t.Fatal(err)
	}
	return p
}

// newCarolShare makes carol share a folder of her own drive with the
// members given, each with a role, in order.
func newCarolShare(t *testing.T, carol *client, st *store.Store, v, root, name string, with ...any) string {
	t.Helper()
	folder := carol.folder(v, root, name)
	addr := carol.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"]
	share := carol.ok("POST", "/drive/volumes/"+v+"/shares", J{"AddressID": addr, "RootLinkID": folder, "ShareKey": "sk", "SharePassphrase": "sp",
		"SharePassphraseSignature": "sps", "PassphraseKeyPacket": "pkp", "NameKeyPacket": "nkp", "Name": "New Share"})["Share"].(J)["ID"].(string)
	for i := 0; i < len(with); i += 3 {
		joinDrive(carol, "carol@example.test", share, with[i].(*client), with[i+1].(string), with[i+2].(int))
		// Joined in this order, a second apart.
		if _, err := st.SystemQ("test").Exec(`UPDATE members SET created=? WHERE share_id=? AND email=?`, 1000+i, share, with[i+1]); err != nil {
			t.Fatal(err)
		}
	}
	return share
}

// A member's own share: nothing happens while its owner is only disabled,
// since a person's own drive is not the organization's. Once the
// organization closed the account, an administrator may name another
// remaining editor after confirming their password, never themselves, and
// the remaining editor with the highest rank may take it over for
// themselves. Viewers never become managers.
func TestShareSuccessionAfterOwnerRemoved(t *testing.T) {
	alice, bob, carol, mallory, st, orgID := newOrgWithMembers(t)
	dave := addOrgMember(t, alice, st, orgID, "dave", 1)
	erin := addOrgMember(t, alice, st, orgID, "erin", 1)
	frank := addOrgMember(t, alice, st, orgID, "frank", 1)

	v, root := carol.bootstrap()
	shareA := newCarolShare(t, carol, st, v, root, "plans", erin, "erin@example.test", 4, dave, "dave@example.test", 6,
		frank, "frank@example.test", 6, alice, "alice@example.test", 6)
	shareB := newCarolShare(t, carol, st, v, root, "budget", erin, "erin@example.test", 4, dave, "dave@example.test", 6,
		frank, "frank@example.test", 6)
	shareC := newCarolShare(t, carol, st, v, root, "later", dave, "dave@example.test", 6)
	m := func(share, who string) string { return memberIDOf(t, st, share, who+"@example.test") }
	succ := func(share, member string) string {
		return "/drive/v2/shares/" + share + "/members/" + member + "/succession"
	}

	// While the owner is active, there is nothing to hand over.
	if got := orphaned(alice); len(got) != 0 {
		t.Fatalf("orphaned shares with every owner active: %v", got)
	}
	alice.refused("POST", succ(shareA, m(shareA, "dave")), nil, 422, 2501)
	dave.refused("POST", succ(shareA, m(shareA, "dave")), nil, 422, 2501)
	// Only administrators list; outsiders learn nothing.
	dave.refused("GET", "/drive/v2/organization/orphaned-shares", nil, 403, 2011)
	mallory.refused("POST", succ(shareA, m(shareA, "dave")), nil, 422, 2501)
	alice.as("", "").refused("POST", succ(shareA, m(shareA, "dave")), nil, 401, 401)

	// Disabling the owner hands nothing over: their own drive is theirs.
	alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
	alice.ok("PUT", "/core/v4/members/m-carol/disable", nil)
	if got := orphaned(alice); len(got) != 0 {
		t.Fatalf("a disabled member's own shares are listed: %v", got)
	}
	alice.refused("POST", succ(shareA, m(shareA, "dave")), nil, 422, 2501)
	dave.refused("POST", succ(shareA, m(shareA, "dave")), nil, 422, 2501)
	if _, err := st.SystemQ("test").Exec(`UPDATE users SET suspended=1 WHERE name='carol'`); err != nil {
		t.Fatal(err)
	}
	if got := orphaned(alice); len(got) != 0 {
		t.Fatalf("a suspended member's own shares are listed: %v", got)
	}
	if _, err := st.SystemQ("test").Exec(`UPDATE users SET suspended=0 WHERE name='carol'`); err != nil {
		t.Fatal(err)
	}

	// Removed, the account closed by the organization: its shares are
	// listed, with the editors who could take over, highest rank first.
	alice.ok("PUT", "/core/v4/members/m-carol/enable", nil)
	alice.ok("DELETE", "/core/v4/members/m-carol", nil)
	got := orphaned(alice)
	if s := got[shareA]; s == nil || s["Kind"] != "share" || s["HolderState"] != "removed" || s["HolderEmail"] != "carol@example.test" ||
		len(candidates(t, s)) != 2 || candidates(t, s)[0] != "dave@example.test="+m(shareA, "dave") ||
		candidates(t, s)[1] != "frank@example.test="+m(shareA, "frank") {
		t.Fatalf("orphaned shares once carol was removed: %v", got)
	}
	// Another administrator is offered alice too; nobody is offered themselves.
	if got := orphaned(bob); got[shareA] == nil || got[shareB] == nil || len(candidates(t, got[shareA])) != 3 {
		t.Fatalf("another administrator's list: %v", got)
	}
	if got := orphaned(mallory); len(got) != 0 {
		t.Fatalf("another organization's list: %v", got)
	}

	// Share A: an administrator names an editor.
	erin.refused("POST", succ(shareA, m(shareA, "erin")), nil, 422, 2501)   // a viewer is not asked
	alice.refused("POST", succ(shareA, m(shareA, "erin")), nil, 422, 2011)  // a viewer, even by an administrator
	frank.refused("POST", succ(shareA, m(shareA, "frank")), nil, 403, 2011) // not the first
	dave.refused("POST", succ(shareA, m(shareA, "frank")), nil, 403, 2011)  // only for themselves
	dave.refused("POST", succ(shareA, "not-a-member"), nil, 422, 2011)
	mallory.refused("POST", succ(shareA, m(shareA, "dave")), nil, 422, 2501)
	alice.refused("POST", succ(shareA, m(shareA, "alice")), nil, 403, 2011) // never for themselves
	// Not even on their own turn, which they could bring about by
	// disabling the editors ranked above them.
	alice.ok("PUT", "/core/v4/members/m-dave/disable", nil)
	alice.ok("PUT", "/core/v4/members/m-frank/disable", nil)
	alice.refused("POST", succ(shareA, m(shareA, "alice")), alice.proof("correct horse"), 403, 2011)
	// Nor when her roles do not let her act as an administrator here: she
	// is still one, and still never names herself.
	aliceRole := func(q string) {
		t.Helper()
		if _, err := st.SystemQ("test").Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	aliceRole(`INSERT INTO org_role_assignments(member_id, role_id, created)
		SELECT id, 'predefined-security-admin', 1 FROM org_members WHERE user_id=(SELECT id FROM users WHERE name='alice')`)
	alice.refused("POST", succ(shareA, m(shareA, "alice")), alice.proof("correct horse"), 403, 2011)
	alice.refused("GET", "/drive/v2/organization/orphaned-shares", nil, 403, 2011)
	aliceRole(`DELETE FROM org_role_assignments WHERE role_id='predefined-security-admin'`)
	alice.ok("PUT", "/core/v4/members/m-dave/enable", nil)
	alice.ok("PUT", "/core/v4/members/m-frank/enable", nil)
	for _, who := range []**client{&dave, &frank} { // disabling ended their sessions
		name := map[**client]string{&dave: "dave", &frank: "frank"}[who]
		*who = alice.as("", "")
		if status, res := (*who).login(name, "correct horse"); status != 200 {
			t.Fatalf("login %s: %v", name, res)
		}
	}
	bob.refused("POST", succ(shareA, m(shareA, "frank")), nil, 403, 9101) // the password first
	if res := bob.ok("POST", succ(shareA, m(shareA, "frank")), bob.proof("correct horse")); res["Permissions"].(float64) != 22 {
		t.Fatalf("succession: %v", res)
	}
	if storedPerms(t, st, m(shareA, "frank")) != 22 || storedPerms(t, st, m(shareA, "dave")) != 6 || storedPerms(t, st, m(shareA, "erin")) != 4 {
		t.Fatal("succession changed the wrong permissions")
	}
	dave.refused("POST", succ(shareA, m(shareA, "dave")), nil, 422, 2011) // it has a manager now
	if members := frank.ok("GET", "/drive/v2/shares/"+shareA+"/members", nil)["Members"].([]any); len(members) != 4 {
		t.Fatalf("members as the new manager sees them: %v", members)
	}

	// Share B: the highest-ranked editor takes it over.
	dave.refused("GET", "/drive/v2/shares/"+shareB+"/members", nil, 422, 2011)
	dave.ok("POST", succ(shareB, m(shareB, "dave")), nil)
	if storedPerms(t, st, m(shareB, "dave")) != 22 || storedPerms(t, st, m(shareB, "frank")) != 6 {
		t.Fatal("self succession changed the wrong permissions")
	}
	dave.ok("PUT", "/drive/v2/shares/"+shareB+"/members/"+m(shareB, "erin"), J{"Permissions": 6})
	frank.refused("POST", succ(shareB, m(shareB, "frank")), nil, 422, 2011)
	if got := orphaned(alice); len(got) != 1 || got[shareC] == nil {
		t.Fatalf("orphaned shares after succession: %v", got)
	}

	// A closed account that somehow opened again is nobody's to take over.
	var carolID string
	if err := st.SystemQ("test").QueryRow(`SELECT id FROM users WHERE name COLLATE "C" ILIKE 'deleted-%' AND closed_org=?`, orgID).Scan(&carolID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SystemQ("test").Exec(`UPDATE users SET name='carol2' WHERE id=?`, carolID); err != nil {
		t.Fatal(err)
	}
	if got := orphaned(alice); got[shareC] != nil {
		t.Fatalf("a reopened account's shares are listed: %v", got)
	}
	dave.refused("POST", succ(shareC, m(shareC, "dave")), nil, 422, 2501)
	if _, err := st.SystemQ("test").Exec(`UPDATE users SET name='deleted-'||id WHERE id=?`, carolID); err != nil {
		t.Fatal(err)
	}
	// Closing it also took its recovery phrase, the way back in.
	var phrases int
	st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM mnemonics WHERE user_id=?`, carolID).Scan(&phrases)
	if phrases != 0 {
		t.Fatal("a closed account kept its recovery phrase")
	}

	// Each succession is in the organization's audit log, with the heir,
	// their previous role and how the holder stood.
	var n int
	if err := st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM audit_events WHERE tenant_id=? AND action='drive.share_succession'
		AND (target COLLATE "C" ILIKE ? OR target COLLATE "C" ILIKE ?) AND target COLLATE "C" ILIKE '%from=6,%' AND target COLLATE "C" ILIKE '%holderState=removed'`,
		orgID, "shareID="+shareA+",%", "shareID="+shareB+",%").Scan(&n); err != nil || n != 2 {
		t.Fatalf("audit events: %d %v", n, err)
	}
}

// A shared drive whose holder is suspended: an administrator of the
// organization names a remaining editor as its manager, but cannot make
// themselves one without being a member, since the server has no key to
// give them.
func TestShareSuccessionOfSuspendedDriveHolder(t *testing.T) {
	alice, bob, carol, mallory, st, orgID := newOrgWithMembers(t)
	dave := addOrgMember(t, alice, st, orgID, "dave", 1)
	vol := bob.ok("POST", "/drive/organization/volumes", orgVolumeBody(bob, "Ops", 1000))["Volume"].(J)
	share := vol["Share"].(J)["ShareID"].(string)
	joinDrive(bob, "bob@example.test", share, carol, "carol@example.test", 6)
	joinDrive(bob, "bob@example.test", share, dave, "dave@example.test", 4)
	carolM, daveM := memberIDOf(t, st, share, "carol@example.test"), memberIDOf(t, st, share, "dave@example.test")
	succ := func(m string) string { return "/drive/v2/shares/" + share + "/members/" + m + "/succession" }

	if _, err := st.SystemQ("test").Exec(`UPDATE users SET suspended=1 WHERE name='bob'`); err != nil {
		t.Fatal(err)
	}
	got := orphaned(alice)
	if s := got[share]; s == nil || s["Kind"] != "drive" || s["DriveName"] != "Ops" || s["HolderState"] != "suspended" ||
		s["HolderEmail"] != "bob@example.test" || len(candidates(t, s)) != 1 || candidates(t, s)[0] != "carol@example.test="+carolM {
		t.Fatalf("orphaned shares with bob suspended: %v", got)
	}
	if got := orphaned(mallory); len(got) != 0 {
		t.Fatalf("another organization's list: %v", got)
	}
	carol.refused("POST", succ(carolM), nil, 403, 2011) // a suspension may be lifted
	mallory.refused("POST", succ(carolM), nil, 422, 2501)
	alice.refused("POST", succ("m-alice"), nil, 422, 2011) // not a member: no key to give
	alice.refused("POST", succ(daveM), nil, 422, 2011)     // a viewer
	dave.refused("POST", succ(daveM), nil, 422, 2501)
	alice.ok("POST", succ(carolM), alice.proof("correct horse"))
	if storedPerms(t, st, carolM) != 22 || storedPerms(t, st, daveM) != 4 {
		t.Fatal("succession changed the wrong permissions")
	}
	if got := orphaned(alice); len(got) != 0 {
		t.Fatalf("orphaned shares after succession: %v", got)
	}
	// The Shared drives page offers the new manager the drive's Share
	// button, which needs Manager; renaming and deleting stay the holder's.
	if d := orgVolumeNames(carol, "/drive/organization/volumes")["Ops"]; d == nil || d["Manager"] != true || d["Holder"] != false {
		t.Fatalf("the new manager's shared drives: %v", d)
	}
	if d := orgVolumeNames(dave, "/drive/organization/volumes")["Ops"]; d == nil || d["Manager"] != false {
		t.Fatalf("a viewer's shared drives: %v", d)
	}
	// Manager only shows the button: the server still refuses a viewer
	// who shares the drive, and lets the new manager.
	invite := func(c *client, from string) (int, J) {
		return c.call("POST", "/drive/v2/shares/"+share+"/invitations", J{"Invitation": J{"InviterEmail": from,
			"InviteeEmail": "alice@example.test", "Permissions": 4, "KeyPacket": "a3A=", "KeyPacketSignature": "kps"}})
	}
	if status, res := invite(dave, "dave@example.test"); status == 200 {
		t.Fatalf("a viewer shared the drive: %v", res)
	}
	if status, res := invite(carol, "carol@example.test"); status != 200 {
		t.Fatalf("the new manager could not share the drive: %d %v", status, res)
	}

	// A suspended manager does not count: the drive is listed again, with
	// nobody left who could take over.
	if _, err := st.SystemQ("test").Exec(`UPDATE users SET suspended=1 WHERE name='carol'`); err != nil {
		t.Fatal(err)
	}
	if s := orphaned(alice)[share]; s == nil || len(candidates(t, s)) != 0 {
		t.Fatalf("orphaned drive with its manager suspended: %v", s)
	}
	alice.refused("POST", succ(carolM), nil, 422, 2011) // suspended people cannot succeed
}

// A colleague who takes over a folder shared by a member the organization
// removed still opens it, as Drive does from Shared with me, although the
// closed account has no address left to name its owner by.
func TestClosedAccountShareStillOpens(t *testing.T) {
	alice, _, carol, _, st, orgID := newOrgWithMembers(t)
	dave := addOrgMember(t, alice, st, orgID, "dave", 1)
	v, root := carol.bootstrap()
	withDave := newCarolShare(t, carol, st, v, root, "handover", dave, "dave@example.test", 6)

	alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
	alice.ok("DELETE", "/core/v4/members/m-carol", nil)
	if s := orphaned(alice)[withDave]; s == nil || len(candidates(t, s)) != 1 {
		t.Fatalf("the closed account's share is not offered for succession: %v", s)
	}
	dave.ok("POST", "/drive/v2/shares/"+withDave+"/members/"+memberIDOf(t, st, withDave, "dave@example.test")+"/succession", nil)
	folder := dave.ok("GET", "/drive/shares/"+withDave, nil)["LinkID"].(string)
	links := dave.ok("POST", "/drive/v2/volumes/"+v+"/links", J{"LinkIDs": []string{folder}})["Links"].([]any)
	if len(links) != 1 {
		t.Fatalf("links of the closed account's folder: %v", links)
	}
	dave.ok("GET", "/drive/v2/sharedwithme", nil)
}
