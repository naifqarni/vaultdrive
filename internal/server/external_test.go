package server_test

import (
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
)

// TestExternalInvitations invites someone without an account, lets them sign
// up, and converts the invitation into a normal one.
func TestExternalInvitations(t *testing.T) {
	alice, st := newServer(t)
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("password alice"), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	if status, res := alice.login("alice", "password alice"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	v, root := alice.bootstrap()
	shared := alice.folder(v, root, "shared")
	addr := alice.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"]
	shareID := alice.ok("POST", "/drive/volumes/"+v+"/shares", J{"AddressID": addr, "RootLinkID": shared, "ShareKey": "sk",
		"SharePassphrase": "sp", "SharePassphraseSignature": "sps", "PassphraseKeyPacket": "pkp", "NameKeyPacket": "nkp",
		"Name": "New Share"})["Share"].(J)["ID"].(string)
	ep := "/drive/v2/shares/" + shareID + "/external-invitations"

	ext := func(email string) J {
		return J{"ExternalInvitation": J{"InviterAddressID": addr, "InviteeEmail": email, "Permissions": 4, "ExternalInvitationSignature": "sig"},
			"EmailDetails": J{"Message": "hi"}}
	}
	if status, _ := alice.call("POST", ep, ext("alice@example.test")); status != 422 {
		t.Fatal("an external invitation was sent to someone with an account")
	}
	inv := alice.ok("POST", ep, ext("dave@example.test"))["ExternalInvitation"].(J)
	id := inv["ExternalInvitationID"].(string)
	if inv["State"].(float64) != 1 || inv["InviterEmail"] != "alice@example.test" {
		t.Fatalf("external invitation: %v", inv)
	}
	if status, _ := alice.call("POST", ep, ext("dave@example.test")); status != 422 {
		t.Fatal("the same person was invited twice")
	}
	other := alice.ok("POST", ep, ext("erin@example.test"))["ExternalInvitation"].(J)["ExternalInvitationID"].(string)
	alice.ok("DELETE", ep+"/"+other, nil)
	alice.ok("PUT", ep+"/"+id, J{"Permissions": 6})
	alice.ok("POST", ep+"/"+id+"/sendemail", nil)
	if got := alice.ok("GET", "/drive/v2/shares/external-invitations", nil)["ExternalInvitations"].([]any); len(got) != 0 {
		t.Fatalf("convertible before sign-up: %v", got)
	}
	if status, _ := alice.call("DELETE", "/drive/shares/"+shareID, nil); status != 422 {
		t.Fatal("a share with a pending external invitation was deleted without Force")
	}

	// Dave signs up; the invitation becomes convertible.
	if _, err := account.Create(st, account.Params{Name: "dave", Email: "dave@example.test", Password: []byte("password dave"), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	list := alice.ok("GET", ep, nil)["ExternalInvitations"].([]any)
	if len(list) != 1 || list[0].(J)["State"].(float64) != 2 || list[0].(J)["Permissions"].(float64) != 6 {
		t.Fatalf("external invitations after sign-up: %v", list)
	}
	conv := alice.ok("GET", "/drive/v2/shares/external-invitations", nil)["ExternalInvitations"].([]any)
	if len(conv) != 1 || conv[0].(J)["ShareID"] != shareID || conv[0].(J)["ExternalInvitationID"] != id {
		t.Fatalf("convertible invitations: %v", conv)
	}
	alice.ok("POST", "/drive/v2/shares/"+shareID+"/invitations", J{"Invitation": J{"InviterEmail": "alice@example.test",
		"InviteeEmail": "dave@example.test", "Permissions": 6, "KeyPacket": "a3A=", "KeyPacketSignature": "kps", "ExternalInvitationID": id}})
	if got := alice.ok("GET", ep, nil)["ExternalInvitations"].([]any); len(got) != 0 {
		t.Fatalf("external invitation left after conversion: %v", got)
	}
	if status, _ := alice.call("DELETE", ep+"/"+id, nil); status != 422 {
		t.Fatal("deleting a converted invitation succeeded")
	}
}
