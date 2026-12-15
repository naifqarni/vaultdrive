package server_test

import (
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// The Account app sizes the storage of a new or edited user from the
// organization's MaxSpace minus its AssignedSpace. AssignedSpace must count
// everything the server counts when it checks the storage left: shared
// drives and invitations not yet accepted too. Otherwise the storage
// slider offers space the server then refuses ("Not enough storage left
// in the organization").
func TestOrganizationAssignedSpaceCountsDrivesAndInvitations(t *testing.T) {
	const gib = int64(1) << 30
	alice, st := newAliceWith(t, server.Config{OrgMaxSpace: 100 * gib})
	alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
	alice.ok("PUT", "/core/v4/organizations/name", J{"Name": "Team"})
	assigned := func() int64 {
		t.Helper()
		return int64(alice.ok("GET", "/core/v4/organizations", nil)["Organization"].(J)["AssignedSpace"].(float64))
	}
	base := assigned()

	// A shared drive takes its storage out of the organization's.
	alice.ok("POST", "/drive/organization/volumes", orgVolumeBody(alice, "Projects", 30*gib))
	if got := assigned(); got != base+30*gib {
		t.Fatalf("AssignedSpace with a 30 GiB shared drive: %d, want %d", got, base+30*gib)
	}

	// So does an invitation to an account on the server, before it is accepted.
	if _, err := account.Create(st, account.Params{Name: "carol", Email: "carol@example.test", Password: []byte("carol password"), MaxSpace: gib}); err != nil {
		t.Fatal(err)
	}
	inv := alice.ok("POST", "/core/v4/members/invitations", J{"Email": "carol@example.test", "MaxSpace": 20 * gib})["Member"].(J)
	if got := assigned(); got != base+50*gib {
		t.Fatalf("AssignedSpace with a 20 GiB invitation: %d, want %d", got, base+50*gib)
	}

	// What the app then offers the invitation at most is what the server takes.
	left := 100*gib - assigned() + 20*gib
	alice.ok("PUT", "/core/v4/members/invitations/"+inv["ID"].(string), J{"MaxSpace": left})
	alice.refused("PUT", "/core/v4/members/invitations/"+inv["ID"].(string), J{"MaxSpace": left + 1}, 422, 2011)
}
