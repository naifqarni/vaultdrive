package server_test

import "testing"

// An editor of a shared folder may trash items, but permanently deleting
// what is in the trash is the owner's call (trash/delete_multiple is
// owner-only). The legacy share route that removes a folder's non-active
// children must not let an editor destroy items the owner trashed.
func TestLegacyDeleteChildrenKeepsOwnerTrash(t *testing.T) {
	alice, bob := twoUsers(t)
	v, root := alice.bootstrap()
	bob.bootstrap()
	shared := alice.folder(v, root, "shared")
	f, _, _ := alice.smallFile(v, shared, "precious")
	shareID := alice.newShare(v, shared)
	joinDrive(alice, "alice@example.test", shareID, bob, "bob@example.test", 6)
	alice.ok("POST", "/drive/v2/volumes/"+v+"/trash_multiple", J{"LinkIDs": []string{f}})

	res := bob.ok("POST", "/drive/shares/"+shareID+"/folders/"+shared+"/delete_multiple", J{"LinkIDs": []string{f}})
	if resp := res["Responses"].([]any)[0].(J)["Response"].(J); code(resp) == 1000 {
		t.Fatalf("editor permanently deleted the owner's trashed file: %v", res)
	}
	// Still in the owner's trash, and restorable.
	alice.ok("PUT", "/drive/v2/volumes/"+v+"/trash/restore_multiple", J{"LinkIDs": []string{f}})
	if got := alice.links(v, f); len(got) != 1 {
		t.Fatalf("trashed file gone: %v", got)
	}

	// The editor's own unfinished upload can still be removed this way.
	draft, _, _ := bob.draftFile(v, shared, "draft")
	res = bob.ok("POST", "/drive/shares/"+shareID+"/folders/"+shared+"/delete_multiple", J{"LinkIDs": []string{draft}})
	assertAllOK(t, "delete draft", res)
	// And the owner may still delete her trash through it.
	alice.ok("POST", "/drive/v2/volumes/"+v+"/trash_multiple", J{"LinkIDs": []string{f}})
	res = alice.ok("POST", "/drive/shares/"+shareID+"/folders/"+shared+"/delete_multiple", J{"LinkIDs": []string{f}})
	assertAllOK(t, "owner delete", res)
}

// Trashing a folder above a shared folder puts the shared folder in the
// trash with it: members lose access until it is restored, as when the
// shared folder itself is trashed (security review item 13).
func TestTrashedAncestorHidesShareFromMembers(t *testing.T) {
	alice, bob := twoUsers(t)
	v, root := alice.bootstrap()
	bob.bootstrap()
	outer := alice.folder(v, root, "outer")
	shared := alice.folder(v, outer, "shared")
	alice.smallFile(v, shared, "inside")
	alice.shareWith(v, shared, bob, "bob@example.test", 4)
	children := "/drive/v2/volumes/" + v + "/folders/" + shared + "/children"
	bob.ok("GET", children, nil)
	alice.ok("POST", "/drive/v2/volumes/"+v+"/trash_multiple", J{"LinkIDs": []string{outer}})
	if status, res := bob.call("GET", children, nil); status != 422 {
		t.Fatalf("member listed a share inside a trashed folder: %d %v", status, res)
	}
	alice.ok("PUT", "/drive/v2/volumes/"+v+"/trash/restore_multiple", J{"LinkIDs": []string{outer}})
	bob.ok("GET", children, nil)
}

// Announced sizes are checked against the quota without overflowing: a
// size near the int64 limit, alone or summed over blocks, must not wrap
// around to a negative number that fits.
func TestAnnouncedSizesDoNotOverflowQuota(t *testing.T) {
	alice, _ := twoUsers(t)
	v, root := alice.bootstrap()
	huge := int64(1<<63 - 1)
	status, res := alice.call("POST", "/drive/v2/volumes/"+v+"/files", J{"ParentLinkID": root, "Name": "enc:big", "Hash": "hash:big",
		"MIMEType": "text/plain", "NodeKey": "k", "NodePassphrase": "p", "NodePassphraseSignature": "s",
		"ContentKeyPacket": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", "IntendedUploadSize": huge})
	if status != 422 || code(res) != 200002 {
		t.Fatalf("draft with an overflowing size: %d %v", status, res)
	}
	f, rev, _ := alice.draftFile(v, root, "f")
	status, res = alice.call("POST", "/drive/blocks", J{"VolumeID": v, "LinkID": f, "RevisionID": rev,
		"BlockList": []J{{"Index": 1, "Size": int64(1 << 62)}, {"Index": 2, "Size": int64(1 << 62)}}})
	if status == 200 {
		t.Fatalf("upload URLs for blocks that cannot fit: %v", res)
	}
}
