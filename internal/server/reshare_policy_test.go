package server_test

import (
	"testing"

	"github.com/naifqarni/vaultdrive/internal/server"
)

// Someone in a linked organization who manages a share cannot take the
// file further outside its owner's organization than that organization's
// sharing policy allows.
func TestResharingFollowsOwnersPolicy(t *testing.T) {
	base, st, _ := newServerWith(t, server.Config{})
	alice := newPerson(t, st, base, "alice", "alice@acme.test")
	mallory := newPerson(t, st, base, "mallory", "mallory@rival.test")
	zed := newPerson(t, st, base, "zed", "zed@third.test")
	giveOrgKey(t, alice, "password alice", "Acme")
	giveOrgKey(t, mallory, "password mallory", "Rival")
	giveOrgKey(t, zed, "password zed", "Third")
	links := "/core/v4/organizations/links"
	link := func(from, to *client) {
		t.Helper()
		code := from.ok("POST", links, nil)["LinkCode"].(string)
		to.ok("POST", links+"/accept", J{"LinkCode": code})
	}
	link(alice, mallory) // Acme and Rival
	link(mallory, zed)   // Rival and Third, not Acme

	// Alice lets Mallory manage a folder.
	share := sharedFolder(alice, "plans")
	inv := alice.ok("POST", "/drive/v2/shares/"+share+"/invitations", inviteBody("alice@acme.test", "mallory@rival.test", 22))["Invitation"].(J)
	mallory.ok("POST", "/drive/v2/shares/invitations/"+inv["InvitationID"].(string)+"/accept", J{"SessionKeySignature": "sks"})
	addr := mallory.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"]
	guest := func(email string) J {
		return J{"ExternalInvitation": J{"InviterAddressID": addr, "InviteeEmail": email, "Permissions": 4, "ExternalInvitationSignature": "sig"}}
	}
	ext := "/drive/v2/shares/" + share + "/external-invitations"
	policy := "/core/v4/organizations/sharing-policy"

	// Acme shares with linked organizations only: Mallory may not pass the
	// file to Third, which Acme is not linked with, nor to a guest.
	alice.ok("PUT", policy, J{"ExternalSharing": 1})
	mallory.refused("POST", "/drive/v2/shares/"+share+"/invitations", inviteBody("mallory@rival.test", "zed@third.test", 4), 422, 2011)
	mallory.refused("POST", ext, guest("gina@outside.test"), 422, 2011)
	// Acme shares with nobody outside: not even Mallory's guests.
	alice.ok("PUT", policy, J{"ExternalSharing": 2})
	mallory.refused("POST", ext, guest("gina@outside.test"), 422, 2011)
	if got := orgEventTypes(alice)["drive.share_outside_refused"]; got != 3 {
		t.Fatalf("%d refusals in Acme's audit log, want 3", got)
	}

	// With Acme's default policy, the guest goes through. Third is still
	// out of reach: Acme is not linked with it, and organizations are
	// isolated unless linked (sharingTenants).
	alice.ok("PUT", policy, J{"ExternalSharing": 0})
	mallory.refused("POST", "/drive/v2/shares/"+share+"/invitations", inviteBody("mallory@rival.test", "zed@third.test", 4), 422, 2011)
	mallory.ok("POST", ext, guest("gina@outside.test"))
}
