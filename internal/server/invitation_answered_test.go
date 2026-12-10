package server_test

import "testing"

// The web client lists invitations, then loads each one. An invitation
// accepted or rejected in between must still load, or the client shows
// "Some invitations could not be loaded".
func TestAnsweredInvitationStillLoads(t *testing.T) {
	alice, bob := twoUsers(t)
	v, root := alice.bootstrap()
	bob.bootstrap()
	shareA := alice.newShare(v, alice.folder(v, root, "a"))
	shareB := alice.newShare(v, alice.folder(v, root, "b"))
	invA := alice.invite(shareA, "bob@example.test", 4)
	invB := alice.invite(shareB, "bob@example.test", 4)

	before := bob.ok("GET", "/drive/v2/shares/invitations/"+invA, nil)
	bob.ok("POST", "/drive/v2/shares/invitations/"+invA+"/accept", J{"SessionKeySignature": "sks"})
	bob.ok("POST", "/drive/v2/shares/invitations/"+invB+"/reject", nil)

	after := bob.ok("GET", "/drive/v2/shares/invitations/"+invA, nil)
	if got := after["Invitation"].(J)["InvitationID"]; got != invA || got != before["Invitation"].(J)["InvitationID"] {
		t.Fatalf("accepted invitation: %v", after)
	}
	bob.ok("GET", "/drive/v2/shares/invitations/"+invB, nil)

	// It is answered all the same: no longer listed, and not accepted twice.
	if list := bob.ok("GET", "/drive/v2/shares/invitations", nil)["Invitations"].([]any); len(list) != 0 {
		t.Fatalf("answered invitations still listed: %v", list)
	}
	if status, _ := bob.call("POST", "/drive/v2/shares/invitations/"+invA+"/accept", J{"SessionKeySignature": "sks"}); status == 200 {
		t.Fatal("accepted twice")
	}
	// Nobody else can load it.
	if status, _ := alice.call("GET", "/drive/v2/shares/invitations/"+invA, nil); status == 200 {
		t.Fatal("inviter loaded the invitee's answered invitation")
	}
}
