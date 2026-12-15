package server_test

import "testing"

// The owner sends the address of a folder as their own browser shows it
// (/{owner's share}/folder/{link}) to someone they shared it with. The web
// app first loads that share (GET drive/shares/{id}); only on 2011 ("not
// allowed") does it ask user-link-access where the person reaches the item,
// and then opens it through their own share or accepts their pending
// invitation. With 2501 it says "We cannot retrieve this item" and goes
// back to My files. Someone with no share at all in that volume still gets
// 2501.
func TestOwnersShareIsNotAllowedForMembers(t *testing.T) {
	alice, bob := twoUsers(t)
	v, root := alice.bootstrap()
	bob.bootstrap()
	mainShare := alice.ok("GET", "/drive/volumes/"+v, nil)["Volume"].(J)["Share"].(J)["ShareID"].(string)
	folder := alice.folder(v, root, "s")

	// No share with bob yet: the share stays unknown to him.
	status, res := bob.call("GET", "/drive/shares/"+mainShare, nil)
	expectAPIError(t, "a stranger's share", status, res, 422, 2501)

	shareID := alice.newShare(v, folder)
	inv := alice.invite(shareID, "bob@example.test", 4)
	status, res = bob.call("GET", "/drive/shares/"+mainShare, nil)
	expectAPIError(t, "the owner's share, with an invitation pending", status, res, 422, 2011)
	if got := bob.ok("GET", "/drive/v2/user-link-access?ShareID="+mainShare+"&LinkID="+folder, nil)["Invitations"].([]any); len(got) != 1 {
		t.Fatalf("user-link-access with an invitation pending: %v", got)
	}

	bob.ok("POST", "/drive/v2/shares/invitations/"+inv+"/accept", J{"SessionKeySignature": "sks"})
	status, res = bob.call("GET", "/drive/shares/"+mainShare, nil)
	expectAPIError(t, "the owner's share, as a member", status, res, 422, 2011)
	if got := bob.ok("GET", "/drive/v2/user-link-access?ShareID="+mainShare+"&LinkID="+folder, nil)["ContextShare"].(J); got["ShareID"] != shareID {
		t.Fatalf("user-link-access as a member: %v", got)
	}
}
