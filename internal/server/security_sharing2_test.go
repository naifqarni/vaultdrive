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
