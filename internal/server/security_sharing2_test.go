package server_test

import (
	"encoding/base64"
	"testing"
)

// A visitor of an editable public link can add versions, but cannot erase
// the owner's version history: only unfinished revisions can be deleted
// through the link.
func TestPublicEditorCannotDeleteOwnersRevisions(t *testing.T) {
	alice, v, root := setup(t)
	shared := alice.folder(v, root, "public")
	fileID, rev1, _ := alice.smallFile(v, shared, "report")
	// A second version makes rev1 an older (obsolete) revision.
	vp := "/drive/v2/volumes/" + v
	rev2 := alice.ok("POST", vp+"/files/"+fileID+"/revisions", J{"CurrentRevisionID": rev1})["Revision"].(J)["ID"].(string)
	ver := alice.ok("GET", vp+"/links/"+fileID+"/revisions/"+rev2+"/verification", nil)
	code, _ := base64.StdEncoding.DecodeString(ver["VerificationCode"].(string))
	alice.uploadRevisionBlocks(v, fileID, rev2, code, [][]byte{randBytes(2000)})
	alice.commitRevision(v, fileID, rev2)
	shareID := alice.newShare(v, shared)
	token, urlID := alice.publicURL(shareID, "link password", 0)
	alice.ok("PUT", "/drive/shares/"+shareID+"/urls/"+urlID, J{"Permissions": 6})

	anon := &client{t: t, base: alice.base}
	if status, res := publicLogin(anon, token, "link password"); status != 200 {
		t.Fatalf("open the link: %d %v", status, res)
	}
	up := "/drive/unauth/v2/volumes/" + v
	if status, res := anon.call("DELETE", up+"/files/"+fileID+"/revisions/"+rev1, nil); status == 200 {
		t.Fatalf("a visitor deleted the owner's older revision: %v", res)
	}
	revs := alice.ok("GET", "/drive/v2/volumes/"+v+"/files/"+fileID+"/revisions", nil)["Revisions"].([]any)
	if len(revs) != 2 {
		t.Fatalf("revisions after the visitor's delete: %d, want 2 (active %s)", len(revs), rev2)
	}
}

// A visitor of an editable public link removes only their own unfinished
// uploads, not the owner's.
func TestPublicEditorCannotDeleteOwnersDrafts(t *testing.T) {
	alice, v, root := setup(t)
	shared := alice.folder(v, root, "public")
	draft, _, _ := alice.draftFile(v, shared, "in-progress")
	shareID := alice.newShare(v, shared)
	token, urlID := alice.publicURL(shareID, "link password", 0)
	alice.ok("PUT", "/drive/shares/"+shareID+"/urls/"+urlID, J{"Permissions": 6})

	anon := &client{t: t, base: alice.base}
	if status, res := publicLogin(anon, token, "link password"); status != 200 {
		t.Fatalf("open the link: %d %v", status, res)
	}
	r := anon.ok("POST", "/drive/unauth/v2/volumes/"+v+"/delete_multiple", J{"LinkIDs": []string{draft}})
	if failedResponses(r) != 1 {
		t.Fatalf("a visitor deleted the owner's unfinished upload: %v", r)
	}
}

// An editor who manages access only because the owner lets editors share
// cannot turn off or replace the watermark the owner set on the share.
func TestLentAdminCannotChangeWatermark(t *testing.T) {
	alice, bob, _, _, _, _ := newOrgWithMembers(t)
	v, root := alice.bootstrap()
	bob.bootstrap()
	shareID := alice.newShare(v, alice.folder(v, root, "team"))
	bob.ok("POST", "/drive/v2/shares/invitations/"+alice.invite(shareID, "bob@example.test", 6)+"/accept", J{"SessionKeySignature": "sks"})
	alice.ok("PUT", "/drive/shares/"+shareID+"/editors-can-share", J{"Value": true})
	wm := "/drive/v2/shares/" + shareID + "/watermark"
	p := alice.ok("GET", wm, nil)["Policy"].(J)
	p["Enabled"] = true
	alice.ok("PUT", wm, J{"Mode": "custom", "Policy": p})

	status, res := bob.call("PUT", wm, J{"Mode": "off"})
	expectAPIError(t, "lent admin turns the watermark off", status, res, 422, 2011)
	if mode := alice.ok("GET", wm, nil)["Mode"]; mode != "custom" {
		t.Fatalf("watermark mode after the editor's change: %v", mode)
	}
}

// Saving a link does not hand out its keys past the limits that
// GET /drive/urls/{token} applies: the bookmark list carries the same keys.
func TestBookmarkRespectsTokenKeyLimits(t *testing.T) {
	alice, bob, _, _, _, _ := newOrgWithMembers(t)
	v, root := alice.bootstrap()
	bob.bootstrap()
	shareID := alice.newShare(v, alice.folder(v, root, "team"))
	token, urlID := alice.publicURL(shareID, "link password", 0)
	alice.ok("PUT", "/drive/shares/"+shareID+"/urls/"+urlID, J{"MaxAccesses": 1})
	if status, res := publicLogin(&client{t: t, base: alice.base}, token, "link password"); status != 200 {
		t.Fatalf("open the link: %d %v", status, res)
	}
	bob.refused("GET", "/drive/urls/"+token, nil, 422, 2501)
	addr := bob.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)
	keyID := addr["Keys"].([]any)[0].(J)["ID"]
	bob.call("POST", "/drive/v2/urls/"+token+"/bookmark", J{"BookmarkShareURL": J{"AddressID": addr["ID"], "AddressKeyID": keyID}})
	if bms := bob.ok("GET", "/drive/v2/shared-bookmarks", nil)["Bookmarks"].([]any); len(bms) != 0 {
		t.Fatalf("the bookmark list handed out the keys of a link past its access limit: %v", bms)
	}
}

// Trashing the folder that holds a shared folder cuts its members and its
// public link off, as trashing the shared folder itself does, until it is
// restored.
func TestTrashedParentCutsShareAccess(t *testing.T) {
	alice, bob := twoUsers(t)
	v, root := alice.bootstrap()
	bob.bootstrap()
	projects := alice.folder(v, root, "projects")
	team := alice.folder(v, projects, "team")
	inner := alice.folder(v, team, "inner")
	shareID := alice.newShare(v, team)
	bob.ok("POST", "/drive/v2/shares/invitations/"+alice.invite(shareID, "bob@example.test", 4)+"/accept", J{"SessionKeySignature": "sks"})
	token, _ := alice.publicURL(shareID, "link password", 0)
	anon := &client{t: t, base: alice.base}
	if status, res := publicLogin(anon, token, "link password"); status != 200 {
		t.Fatalf("open the link: %d %v", status, res)
	}
	vp := "/drive/v2/volumes/" + v
	bob.ok("GET", vp+"/folders/"+inner+"/children", nil)
	anon.ok("GET", "/drive/unauth/v2/volumes/"+v+"/folders/"+inner+"/children", nil)

	alice.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{projects}})
	if status, res := bob.call("GET", vp+"/folders/"+inner+"/children", nil); status == 200 {
		t.Fatalf("a member still lists a shared folder whose parent is in the trash: %v", res)
	}
	if got := bob.ok("GET", "/drive/v2/sharedwithme", nil)["Links"].([]any); len(got) != 0 {
		t.Fatalf("shared with me lists an item in the trash: %v", got)
	}
	if status, res := anon.call("GET", "/drive/unauth/v2/volumes/"+v+"/folders/"+inner+"/children", nil); status == 200 {
		t.Fatalf("a link session still lists a folder whose parent is in the trash: %v", res)
	}
	if status, res := (&client{t: t, base: alice.base}).call("GET", "/drive/urls/"+token+"/info", nil); status == 200 {
		t.Fatalf("a link in a trashed folder still opens: %v", res)
	}

	alice.ok("PUT", vp+"/trash/restore_multiple", J{"LinkIDs": []string{projects}})
	bob.ok("GET", vp+"/folders/"+inner+"/children", nil)
	anon.ok("GET", "/drive/unauth/v2/volumes/"+v+"/folders/"+inner+"/children", nil)
}

// Nor can a visitor cancel someone else's upload of a new version: a draft
// revision can be deleted through the link only by the link session that
// started it.
func TestPublicEditorDeletesOnlyOwnDraftRevisions(t *testing.T) {
	alice, v, root := setup(t)
	shared := alice.folder(v, root, "public")
	ownersFile, ownersRev, _ := alice.smallFile(v, shared, "owner's")
	visitorsFile, visitorsRev, _ := alice.smallFile(v, shared, "visitor's")
	vp := "/drive/v2/volumes/" + v
	ownersDraft := alice.ok("POST", vp+"/files/"+ownersFile+"/revisions", J{"CurrentRevisionID": ownersRev})["Revision"].(J)["ID"].(string)
	shareID := alice.newShare(v, shared)
	token, urlID := alice.publicURL(shareID, "link password", 0)
	alice.ok("PUT", "/drive/shares/"+shareID+"/urls/"+urlID, J{"Permissions": 6})

	anon := &client{t: t, base: alice.base}
	if status, res := publicLogin(anon, token, "link password"); status != 200 {
		t.Fatalf("open the link: %d %v", status, res)
	}
	other := &client{t: t, base: alice.base}
	if status, res := publicLogin(other, token, "link password"); status != 200 {
		t.Fatalf("open the link: %d %v", status, res)
	}
	up := "/drive/unauth/v2/volumes/" + v
	if status, res := anon.call("DELETE", up+"/files/"+ownersFile+"/revisions/"+ownersDraft, nil); status == 200 {
		t.Fatalf("a visitor deleted the owner's upload of a new version: %v", res)
	}
	draft := anon.ok("POST", up+"/files/"+visitorsFile+"/revisions", J{"CurrentRevisionID": visitorsRev})["Revision"].(J)["ID"].(string)
	if status, res := other.call("DELETE", up+"/files/"+visitorsFile+"/revisions/"+draft, nil); status == 200 {
		t.Fatalf("a visitor deleted another visitor's upload: %v", res)
	}
	anon.ok("DELETE", up+"/files/"+visitorsFile+"/revisions/"+draft, nil)
	alice.ok("DELETE", vp+"/files/"+ownersFile+"/revisions/"+ownersDraft, nil)
}
