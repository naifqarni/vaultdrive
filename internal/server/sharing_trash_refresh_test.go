package server_test

import "testing"

// Trashing a shared item takes it out of its members' Shared with me, and
// restoring it brings it back. Their apps only reload that list on
// DriveShareRefresh (they do not follow the owner's volume events), so both
// must send one to the members, or the list keeps an item that no longer
// opens, and misses one that is back.
func TestTrashingSharedItemRefreshesMembers(t *testing.T) {
	alice, bob := twoUsers(t)
	v, root := alice.bootstrap()
	bob.bootstrap()
	folder := alice.folder(v, root, "s")
	shareID := alice.newShare(v, folder)
	inv := alice.invite(shareID, "bob@example.test", 4)
	bob.ok("POST", "/drive/v2/shares/invitations/"+inv+"/accept", J{"SessionKeySignature": "sks"})
	cur := bob.ok("GET", "/core/v4/events/latest", nil)["EventID"].(string)
	expect := func(what string, listed int) {
		t.Helper()
		page, next := bob.coreEvents("v5", cur)
		if !shareRefresh(page) {
			t.Fatalf("no DriveShareRefresh for the member after %s: %v", what, page)
		}
		cur = next
		if got := bob.ok("GET", "/drive/v2/sharedwithme", nil)["Links"].([]any); len(got) != listed {
			t.Fatalf("shared with me after %s: %v", what, got)
		}
	}

	alice.ok("POST", "/drive/v2/volumes/"+v+"/trash_multiple", J{"LinkIDs": []string{folder}})
	expect("the owner trashed the item", 0)
	alice.ok("PUT", "/drive/v2/volumes/"+v+"/trash/restore_multiple", J{"LinkIDs": []string{folder}})
	expect("the owner restored the item", 1)
}
