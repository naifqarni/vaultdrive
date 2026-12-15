package server_test

import "testing"

// The invitee's Shared with me list and its "pending invitation" count
// reload on DriveShareRefresh. They must get one whenever an invitation
// waiting for them goes away, not only when one arrives: the owner withdraws
// it, the owner stops sharing the item, or the invitee answers it on another
// device.
func TestInvitationGoneRefreshesInvitee(t *testing.T) {
	alice, bob := twoUsers(t)
	v, root := alice.bootstrap()
	bob.bootstrap()
	cur := bob.ok("GET", "/core/v4/events/latest", nil)["EventID"].(string)
	expectRefresh := func(what string) {
		t.Helper()
		page, next := bob.coreEvents("v5", cur)
		if !shareRefresh(page) {
			t.Fatalf("no DriveShareRefresh for the invitee after %s: %v", what, page)
		}
		cur = next
	}

	s1 := alice.newShare(v, alice.folder(v, root, "withdrawn"))
	inv := alice.invite(s1, "bob@example.test", 4)
	expectRefresh("the invitation")
	alice.ok("DELETE", "/drive/v2/shares/"+s1+"/invitations/"+inv, nil)
	expectRefresh("the owner withdrew the invitation")

	s2 := alice.newShare(v, alice.folder(v, root, "unshared"))
	alice.invite(s2, "bob@example.test", 4)
	expectRefresh("the second invitation")
	alice.ok("DELETE", "/drive/shares/"+s2+"?Force=1", nil)
	expectRefresh("the owner stopped sharing")

	s3 := alice.newShare(v, alice.folder(v, root, "rejected"))
	inv = alice.invite(s3, "bob@example.test", 4)
	expectRefresh("the third invitation")
	bob.ok("POST", "/drive/v2/shares/invitations/"+inv+"/reject", nil)
	expectRefresh("rejecting")
}
