package server_test

import (
	"encoding/base64"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// orgVolumeBody is the request a client sends to make a shared drive.
func orgVolumeBody(c *client, name string, maxSpace int64) J {
	addr := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)
	return J{
		"AddressID": addr["ID"], "AddressKeyID": addr["Keys"].([]any)[0].(J)["ID"],
		"ShareKey": "org-share-key", "SharePassphrase": "org-share-pass", "SharePassphraseSignature": "org-share-sig",
		"FolderName": "org-root", "FolderKey": "org-root-key", "FolderPassphrase": "org-root-pass",
		"FolderPassphraseSignature": "org-root-sig", "FolderHashKey": "org-root-hk",
		"VolumeName": name, "MaxSpace": maxSpace,
	}
}

// joinDrive invites a user to a share by email and accepts for them.
func joinDrive(from *client, fromEmail, shareID string, to *client, toEmail string, perms int) {
	from.t.Helper()
	inv := from.ok("POST", "/drive/v2/shares/"+shareID+"/invitations", J{"Invitation": J{"InviterEmail": fromEmail, "InviteeEmail": toEmail,
		"Permissions": perms, "KeyPacket": base64.StdEncoding.EncodeToString([]byte("kp-" + toEmail)), "KeyPacketSignature": "kps"}})["Invitation"].(J)
	to.ok("POST", "/drive/v2/shares/invitations/"+inv["InvitationID"].(string)+"/accept", J{"SessionKeySignature": "sks"})
}

func orgVolumeNames(c *client, path string) map[string]J {
	c.t.Helper()
	out := map[string]J{}
	for _, v := range c.ok("GET", path, nil)["Volumes"].([]any) {
		out[v.(J)["Name"].(string)] = v.(J)
	}
	return out
}

// newOrgWithMembers is alice, the administrator of an organization, with
// bob (another administrator) and carol (a member) in it, and mallory who
// administers an organization of her own.
func newOrgWithMembers(t *testing.T) (alice, bob, carol, mallory *client, st *store.Store, orgID string) {
	t.Helper()
	alice, bob, carol, mallory, st, orgID, _ = newOrgWithMembersServer(t)
	return
}

// newOrgWithMembersServer is newOrgWithMembers with the server.
func newOrgWithMembersServer(t *testing.T) (alice, bob, carol, mallory *client, st *store.Store, orgID string, srv *server.Server) {
	t.Helper()
	alice, st, srv = newServerWith(t, server.Config{})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	if status, res := alice.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	alice.ok("GET", "/core/v4/organizations", nil)
	if err := st.SystemQ("test").QueryRow(`SELECT org_id FROM org_members WHERE user_id=(SELECT id FROM users WHERE name='alice')`).Scan(&orgID); err != nil {
		t.Fatal(err)
	}
	join := func(name string, role int) *client {
		id, err := account.Create(st, account.Params{Name: name, Email: name + "@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 20})
		if err != nil {
			t.Fatal(err)
		}
		if role != 0 {
			if _, err := st.SystemQ("test").Exec(`INSERT INTO org_members(id,org_id,user_id,role,private,created) VALUES(?,?,?,?,1,1)`, "m-"+name, orgID, id, role); err != nil {
				t.Fatal(err)
			}
		}
		c := alice.as("", "")
		if status, res := c.login(name, "correct horse"); status != 200 {
			t.Fatalf("login %s: %v", name, res)
		}
		return c
	}
	return alice, join("bob", 2), join("carol", 1), join("mallory", 0), st, orgID, srv
}

// An administrator makes a shared drive for the organization. It is not
// anyone's own volume, has its own storage allowance out of the
// organization's pool, and is listed to the people who can open it.
func TestOrganizationSharedDrive(t *testing.T) {
	alice, bob, carol, mallory, st, orgID := newOrgWithMembers(t)
	personal, myRoot := alice.bootstrap()

	// Only administrators, with a name and an allowance that fits the pool.
	body := orgVolumeBody(alice, "Projects", 2000)
	alice.as("", "").refused("POST", "/drive/organization/volumes", body, 401, 401)
	carol.refused("POST", "/drive/organization/volumes", orgVolumeBody(carol, "Projects", 2000), 403, 2011)
	alice.refused("POST", "/drive/organization/volumes", merge(body, J{"VolumeName": "  "}), 422, 2001)
	alice.refused("POST", "/drive/organization/volumes", merge(body, J{"MaxSpace": 0}), 422, 2001)
	alice.refused("POST", "/drive/organization/volumes", merge(body, J{"FolderKey": ""}), 422, 2001)
	alice.refused("POST", "/drive/organization/volumes", merge(body, J{"MaxSpace": int64(1) << 60}), 422, 2011)
	alice.refused("POST", "/drive/organization/volumes", merge(body, J{"OrganizationID": "another-organization"}), 422, 2501)
	alice.refused("POST", "/drive/organization/volumes", merge(body, J{"AddressID": bob.primaryAddressID()}), 422, 2001)

	vol := alice.ok("POST", "/drive/organization/volumes", merge(body, J{"OrganizationID": orgID}))["Volume"].(J)
	drive, share := vol["VolumeID"].(string), vol["Share"].(J)["ShareID"].(string)
	root := vol["Share"].(J)["LinkID"].(string)
	if vol["Type"].(float64) != 3 || vol["MaxSpace"].(float64) != 2000 || vol["UsedSpace"].(float64) != 0 || vol["State"].(float64) != 1 {
		t.Fatalf("shared drive: %v", vol)
	}
	alice.refused("POST", "/drive/organization/volumes", body, 422, 2500) // the name is taken

	// It is not the administrator's own volume.
	if v := alice.ok("GET", "/drive/volumes", nil)["Volumes"].([]any); len(v) != 1 || v[0].(J)["VolumeID"] != personal {
		t.Fatalf("own volumes: %v", v)
	}
	if my := alice.ok("GET", "/drive/v2/shares/my-files", nil); my["Volume"].(J)["VolumeID"] != personal {
		t.Fatalf("my files: %v", my)
	}
	for _, s := range alice.ok("GET", "/drive/shares?ShowAll=1", nil)["Shares"].([]any) {
		if s.(J)["ShareID"] == share {
			t.Fatal("the shared drive is listed among the administrator's own shares")
		}
	}
	// Making it did not use up the one personal volume either way.
	alice.refused("POST", "/drive/volumes", J{"AddressID": body["AddressID"], "ShareKey": "k", "SharePassphrase": "p", "SharePassphraseSignature": "s",
		"FolderName": "n", "FolderKey": "k", "FolderPassphrase": "p", "FolderPassphraseSignature": "s", "FolderHashKey": "h"}, 422, 2500)
	bobDrive := bob.ok("POST", "/drive/organization/volumes", orgVolumeBody(bob, "Ops", 1000))["Volume"].(J)
	bob.bootstrap() // a shared drive does not stand in for "My files"

	// Who sees it: the holder, and every administrator by name.
	if got := orgVolumeNames(alice, "/drive/organization/volumes"); len(got) != 1 || got["Projects"]["ShareID"] != share || got["Projects"]["VolumeID"] != drive ||
		got["Projects"]["LinkID"] != root || got["Projects"]["Holder"] != true {
		t.Fatalf("holder's shared drives: %v", got)
	}
	// The holder is the drive's administrator. Clients read that from a
	// membership on the root folder; without one they take the drive for a
	// synced computer, which is read-only. Their own "My files" has none.
	holderRoot := alice.ok("POST", "/drive/v2/volumes/"+drive+"/links", J{"LinkIDs": []string{root}})["Links"].([]any)[0].(J)
	if m, _ := holderRoot["Membership"].(J); m == nil || m["ShareID"] != share || m["Permissions"].(float64) != 22 ||
		m["SharePassphrase"] != "org-share-pass" || m["ShareKey"] != "org-share-key" || m["AddressID"] != body["AddressID"] {
		t.Fatalf("holder's membership on the drive's root: %v", holderRoot["Membership"])
	}
	if holderRoot["Sharing"] == nil {
		t.Fatalf("drive root has no sharing block: %v", holderRoot)
	}
	if own := alice.ok("POST", "/drive/v2/volumes/"+personal+"/links", J{"LinkIDs": []string{myRoot}})["Links"].([]any)[0].(J); own["Membership"] != nil {
		t.Fatalf("own root folder got a membership: %v", own["Membership"])
	}
	if got := orgVolumeNames(bob, "/drive/organization/volumes"); len(got) != 1 || got["Ops"] == nil {
		t.Fatalf("bob's shared drives: %v", got)
	}
	if got := orgVolumeNames(bob, "/drive/organization/volumes/admin"); len(got) != 2 || got["Projects"]["VolumeID"] != drive || got["Projects"]["ShareID"] != nil {
		t.Fatalf("administrator's list: %v", got)
	}
	if got := orgVolumeNames(carol, "/drive/organization/volumes"); len(got) != 0 {
		t.Fatalf("carol's shared drives before joining: %v", got)
	}
	carol.refused("GET", "/drive/organization/volumes/admin", nil, 403, 2011)
	carol.refused("GET", "/drive/volumes/"+drive, nil, 422, 2501)
	bob.refused("GET", "/drive/volumes/"+drive, nil, 422, 2501) // an administrator who is not a member cannot open it
	for _, path := range []string{"/drive/organization/volumes", "/drive/organization/volumes/admin"} {
		if got := orgVolumeNames(mallory, path); len(got) != 0 {
			t.Fatalf("another organization sees %s: %v", path, got)
		}
	}
	mallory.refused("GET", "/drive/volumes/"+drive, nil, 422, 2501)
	mallory.refused("POST", "/drive/v2/shares/"+share+"/invitations", J{"Invitation": J{"InviterEmail": "mallory@example.test",
		"InviteeEmail": "mallory@example.test", "Permissions": 22, "KeyPacket": "a3A=", "KeyPacketSignature": "kps"}}, 422, 2501)

	// People join it as members of its main share.
	joinDrive(alice, "alice@example.test", share, carol, "carol@example.test", 6)
	got := orgVolumeNames(carol, "/drive/organization/volumes")
	if len(got) != 1 || got["Projects"]["ShareID"] != share || got["Projects"]["LinkID"] != root || got["Projects"]["Holder"] != false {
		t.Fatalf("carol's shared drives: %v", got)
	}
	if sh := carol.ok("GET", "/drive/shares/"+share, nil); sh["VolumeID"] != drive || sh["VolumeType"].(float64) != 3 || sh["AddressID"] != carol.primaryAddressID() {
		t.Fatalf("the share as carol sees it: %v", sh)
	}
	folder := carol.folder(drive, root, "plans")
	if kids := alice.children(drive, root); len(kids) != 1 || kids[0] != folder {
		t.Fatalf("the drive's root as alice sees it: %v", kids)
	}

	// Its bytes count against its own allowance, not the holder's storage.
	fileID, _, _ := alice.smallFile(drive, root, "report")
	if used := alice.ok("GET", "/drive/volumes/"+drive, nil)["Volume"].(J)["UsedSpace"].(float64); used != 1600 {
		t.Fatalf("shared drive used space: %v", used)
	}
	if used := alice.ok("GET", "/core/v4/users", nil)["User"].(J)["UsedSpace"].(float64); used != 0 {
		t.Fatalf("holder's own used space: %v", used)
	}
	if v := alice.ok("GET", "/drive/volumes/"+personal, nil)["Volume"].(J); v["UsedSpace"].(float64) != 0 || v["MaxSpace"].(float64) != 1<<30 {
		t.Fatalf("personal volume: %v", v)
	}
	alice.refused("POST", "/drive/volumes/"+drive+"/links/"+fileID+"/copy", J{"TargetVolumeID": drive, "TargetParentLinkID": root,
		"Name": "enc:report2", "Hash": "hash:report2", "NodePassphrase": "p", "NameSignatureEmail": "alice@example.test"}, 422, 200002)
	if used := alice.ok("GET", "/core/v4/organizations", nil)["Organization"].(J)["UsedSpace"].(float64); used != 1600 {
		t.Fatalf("organization used space: %v", used)
	}

	// A holder who leaves hands the drive to an administrator who is a
	// member of it; without one, the holder cannot be removed.
	ops, opsShare := bobDrive["VolumeID"].(string), bobDrive["Share"].(J)["ShareID"].(string)
	joinDrive(alice, "alice@example.test", share, bob, "bob@example.test", 22)
	joinDrive(bob, "bob@example.test", opsShare, carol, "carol@example.test", 22)
	var bobID string
	st.SystemQ("test").QueryRow(`SELECT id FROM users WHERE name='bob'`).Scan(&bobID)
	alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
	alice.refused("DELETE", "/core/v4/members/m-bob", nil, 422, 2011)
	if got := orgVolumeNames(bob, "/drive/organization/volumes"); len(got) != 2 {
		t.Fatalf("a refused removal changed bob's drives: %v", got)
	}
	joinDrive(bob, "bob@example.test", opsShare, alice, "alice@example.test", 22)
	alice.ok("DELETE", "/core/v4/members/m-bob", nil)
	got = orgVolumeNames(alice, "/drive/organization/volumes")
	if len(got) != 2 || got["Ops"]["ShareID"] != opsShare {
		t.Fatalf("alice's shared drives after bob left: %v", got)
	}
	sh := alice.ok("GET", "/drive/shares/"+opsShare, nil)
	if sh["AddressID"] != alice.primaryAddressID() || sh["Type"].(float64) != 1 || sh["Memberships"].([]any)[0].(J)["AddressID"] != alice.primaryAddressID() {
		t.Fatalf("the handed-over share: %v", sh)
	}
	if v := alice.ok("GET", "/drive/volumes/"+ops, nil)["Volume"].(J); v["Type"].(float64) != 3 {
		t.Fatalf("the handed-over drive: %v", v)
	}
	alice.folder(ops, bobDrive["Share"].(J)["LinkID"].(string), "runbooks")
	var left int
	st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM members m JOIN shares s ON s.id=m.share_id JOIN volumes v ON v.id=s.volume_id
		WHERE v.org_id=? AND m.user_id=?`, orgID, bobID).Scan(&left)
	if left != 0 {
		t.Fatalf("bob is still a member of %d shared drives", left)
	}
	bob.refused("GET", "/drive/volumes/"+ops, nil, 401, 401) // his account is closed
	var holder, tenant string
	st.SystemQ("test").QueryRow(`SELECT u.name, v.tenant_id FROM volumes v JOIN users u ON u.id=v.user_id WHERE v.id=?`, ops).Scan(&holder, &tenant)
	if holder != "alice" || tenant != orgID {
		t.Fatalf("the handed-over drive is held by %q in %q", holder, tenant)
	}
	// Carol is still a member of both drives.
	if got := orgVolumeNames(carol, "/drive/organization/volumes"); len(got) != 2 {
		t.Fatalf("carol's shared drives after bob left: %v", got)
	}
}

// With plans off there are no organizations: nothing is listed and nothing
// can be made.
func TestOrganizationSharedDriveNeedsPlans(t *testing.T) {
	alice, _ := newAliceWith(t, server.Config{Plan: server.PlanFree})
	alice.bootstrap()
	alice.refused("POST", "/drive/organization/volumes", orgVolumeBody(alice, "Projects", 2000), 422, 2011)
	for _, path := range []string{"/drive/organization/volumes", "/drive/organization/volumes/admin"} {
		if got := alice.ok("GET", path, nil)["Volumes"].([]any); len(got) != 0 {
			t.Fatalf("%s: %v", path, got)
		}
	}
}

// The managers of a shared drive rename and delete it. Renaming changes the
// listed name and, when the client sends one, the root folder's encrypted
// name. Deleting it ends every member's access, removes its contents and
// gives its allowance back to the organization.
func TestOrganizationSharedDriveRenameAndDelete(t *testing.T) {
	alice, bob, carol, mallory, st, orgID := newOrgWithMembers(t)
	alice.bootstrap()
	vol := alice.ok("POST", "/drive/organization/volumes", orgVolumeBody(alice, "Projects", 2000))["Volume"].(J)
	drive, share := vol["VolumeID"].(string), vol["Share"].(J)["ShareID"].(string)
	root := vol["Share"].(J)["LinkID"].(string)
	alice.ok("POST", "/drive/organization/volumes", orgVolumeBody(alice, "Ops", 1000))
	joinDrive(alice, "alice@example.test", share, carol, "carol@example.test", 6)
	joinDrive(alice, "alice@example.test", share, bob, "bob@example.test", 22)
	path := "/drive/organization/volumes/" + drive

	// Who may: an administrator of the organization who manages the drive.
	rename := J{"VolumeName": "Plans", "Name": "enc:plans", "NameSignatureEmail": "alice@example.test"}
	alice.as("", "").refused("PUT", path, rename, 401, 401)
	carol.refused("PUT", path, rename, 403, 2011)   // a member, but not an administrator
	mallory.refused("PUT", path, rename, 422, 2501) // another organization's administrator
	alice.refused("PUT", "/drive/organization/volumes/nope", rename, 422, 2501)
	alice.refused("PUT", path, J{"VolumeName": "  "}, 422, 2001)
	alice.refused("PUT", path, J{"VolumeName": "Plans", "Name": ""}, 422, 2001)
	alice.refused("PUT", path, J{"VolumeName": "Ops"}, 422, 2500)

	v := alice.ok("PUT", path, rename)["Volume"].(J)
	if v["VolumeID"] != drive {
		t.Fatalf("renamed drive: %v", v)
	}
	if got := orgVolumeNames(carol, "/drive/organization/volumes"); got["Plans"] == nil || got["Projects"] != nil {
		t.Fatalf("carol's drives after the rename: %v", got)
	}
	l := alice.ok("POST", "/drive/v2/volumes/"+drive+"/links", J{"LinkIDs": []string{root}})["Links"].([]any)[0].(J)["Link"].(J)
	if l["Name"] != "enc:plans" {
		t.Fatalf("root folder after the rename: %v", l)
	}
	// Bob manages it as a member with full rights; the name only is fine.
	bob.ok("PUT", path, J{"VolumeName": "Plans 2026"})
	if got := orgVolumeNames(alice, "/drive/organization/volumes"); got["Plans 2026"] == nil {
		t.Fatalf("alice's drives after bob's rename: %v", got)
	}
	var acts int
	st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM activity WHERE volume_id=? AND action='rename'`, drive).Scan(&acts)
	if acts != 1 {
		t.Fatalf("rename activities: %d", acts)
	}
	// The members' activity shows what happens in the drive.
	alice.folder(drive, root, "minutes")
	found := map[string]bool{}
	for _, a := range carol.ok("GET", "/drive/v2/activity", nil)["Activities"].([]any) {
		if a := a.(J); a["VolumeID"] == drive && a["VolumeType"].(float64) == 3 {
			found[a["Action"].(string)] = true
		}
	}
	if !found["rename"] || !found["folder.create"] {
		t.Fatalf("carol's activity in the drive: %v", found)
	}

	// Deleting it.
	alice.smallFile(drive, root, "report")
	carol.folder(drive, root, "notes")
	carol.refused("DELETE", path, nil, 403, 2011)
	mallory.refused("DELETE", path, nil, 422, 2501)
	alice.ok("DELETE", path, nil)
	alice.refused("DELETE", path, nil, 422, 2501)
	alice.refused("PUT", path, J{"VolumeName": "Back"}, 422, 2501)
	for _, c := range []*client{alice, bob, carol} {
		if got := orgVolumeNames(c, "/drive/organization/volumes"); got["Plans 2026"] != nil {
			t.Fatalf("a deleted drive is still listed: %v", got)
		}
		c.refused("GET", "/drive/volumes/"+drive, nil, 422, 2501)
		c.refused("GET", "/drive/shares/"+share, nil, 422, 2501)
	}
	// Its history goes with it, also the invitations addressed to people.
	for _, c := range []*client{alice, bob, carol} {
		for _, a := range c.ok("GET", "/drive/v2/activity", nil)["Activities"].([]any) {
			if a.(J)["VolumeID"] == drive {
				t.Fatalf("activity of a deleted drive: %v", a)
			}
		}
	}
	if got := orgVolumeNames(alice, "/drive/organization/volumes/admin"); len(got) != 1 || got["Ops"] == nil {
		t.Fatalf("administrator's list after the delete: %v", got)
	}
	var links, members, blocks int
	st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM links WHERE volume_id=?`, drive).Scan(&links)
	st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM members WHERE share_id=?`, share).Scan(&members)
	st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM blocks WHERE revision_id=''`).Scan(&blocks)
	if links != 0 || members != 0 || blocks != 0 {
		t.Fatalf("left behind: %d links, %d members, %d blocks", links, members, blocks)
	}
	var allowance int64
	st.SystemQ("test").QueryRow(`SELECT COALESCE(SUM(max_space),0) FROM volumes WHERE org_id=? AND state=1`, orgID).Scan(&allowance)
	if allowance != 1000 {
		t.Fatalf("allowance still taken by the organization's drives: %d", allowance)
	}
	// Its name is free again.
	alice.ok("POST", "/drive/organization/volumes", orgVolumeBody(alice, "Plans 2026", 2000))

	// A deleted drive does not keep its holder in the organization: there
	// is nothing left to hand over.
	bobs := bob.ok("POST", "/drive/organization/volumes", orgVolumeBody(bob, "Bob's", 1000))["Volume"].(J)
	bob.ok("DELETE", "/drive/organization/volumes/"+bobs["VolumeID"].(string), nil)
	alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
	alice.ok("DELETE", "/core/v4/members/m-bob", nil)
}

// An administrator who is made a member hands over the shared drives they
// hold, as one who leaves does, and keeps their place in the others.
func TestOrganizationSharedDriveDemotedHolder(t *testing.T) {
	alice, bob, carol, _, st, _ := newOrgWithMembers(t)
	projects := alice.ok("POST", "/drive/organization/volumes", orgVolumeBody(alice, "Projects", 1000))["Volume"].(J)
	ops := bob.ok("POST", "/drive/organization/volumes", orgVolumeBody(bob, "Ops", 1000))["Volume"].(J)
	opsShare := ops["Share"].(J)["ShareID"].(string)
	joinDrive(alice, "alice@example.test", projects["Share"].(J)["ShareID"].(string), bob, "bob@example.test", 6)
	joinDrive(bob, "bob@example.test", opsShare, carol, "carol@example.test", 22)
	holder := func() string {
		t.Helper()
		var name string
		st.SystemQ("test").QueryRow(`SELECT u.name FROM volumes v JOIN users u ON u.id=v.user_id WHERE v.id=?`, ops["VolumeID"]).Scan(&name)
		return name
	}
	alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))

	// No other administrator is a member of Ops: bob stays an administrator.
	alice.refused("PUT", "/core/v4/members/m-bob/role", J{"Role": 1}, 422, 2011)
	if h := holder(); h != "bob" {
		t.Fatalf("a refused demotion moved the drive to %q", h)
	}
	joinDrive(bob, "bob@example.test", opsShare, alice, "alice@example.test", 22)
	alice.ok("PUT", "/core/v4/members/m-bob/role", J{"Role": 1})
	if h := holder(); h != "alice" {
		t.Fatalf("after the demotion Ops is held by %q", h)
	}
	if got := orgVolumeNames(alice, "/drive/organization/volumes"); got["Ops"] == nil || got["Ops"]["Holder"] != true {
		t.Fatalf("alice's shared drives: %v", got)
	}
	// Bob is still a member of Projects; carol is still a member of Ops.
	if got := orgVolumeNames(bob, "/drive/organization/volumes"); len(got) != 1 || got["Projects"] == nil {
		t.Fatalf("bob's shared drives after the demotion: %v", got)
	}
	if got := orgVolumeNames(carol, "/drive/organization/volumes"); len(got) != 1 || got["Ops"] == nil {
		t.Fatalf("carol's shared drives after the demotion: %v", got)
	}
}
