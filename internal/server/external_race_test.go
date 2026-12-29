package server_test

import (
	"sync"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
)

// Two invitations of the same person at once, spelled differently: one is
// refused, so the share does not hold the person twice.
func TestExternalInvitationsAtOnce(t *testing.T) {
	alice, st := newServer(t)
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("password alice"), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	alice.login("alice", "password alice")
	v, root := alice.bootstrap()
	shared := alice.folder(v, root, "shared")
	addr := alice.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"]
	shareID := alice.ok("POST", "/drive/volumes/"+v+"/shares", J{"AddressID": addr, "RootLinkID": shared, "ShareKey": "sk",
		"SharePassphrase": "sp", "SharePassphraseSignature": "sps", "PassphraseKeyPacket": "pkp", "NameKeyPacket": "nkp",
		"Name": "New Share"})["Share"].(J)["ID"].(string)
	ep := "/drive/v2/shares/" + shareID + "/external-invitations"
	for round, emails := range [][2]string{{"dave@example.test", "DAVE@example.test"}, {"erin@example.test", "erin@example.test"}} {
		statuses := make([]int, 2)
		var wg sync.WaitGroup
		for i, email := range emails {
			wg.Add(1)
			go func() {
				defer wg.Done()
				statuses[i], _ = alice.call("POST", ep, J{"ExternalInvitation": J{"InviterAddressID": addr, "InviteeEmail": email,
					"Permissions": 4, "ExternalInvitationSignature": "sig"}})
			}()
		}
		wg.Wait()
		if statuses[0]+statuses[1] != 200+422 || statuses[0] != 200 && statuses[1] != 200 {
			t.Fatalf("round %d: statuses %v, want one 200 and one 422", round, statuses)
		}
	}
	if got := alice.ok("GET", ep, nil)["ExternalInvitations"].([]any); len(got) != 2 {
		t.Fatalf("%d invitations, want 2", len(got))
	}
}
