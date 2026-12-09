package server_test

import (
	"encoding/base64"
	"testing"

	"github.com/naifqarni/endtoenddrive/internal/account"
)

// TestSharing has alice share a folder with bob, then checks what bob can
// see and do with viewer and editor rights, and that removal cuts access.
func TestSharing(t *testing.T) {
	alice, st := newServer(t)
	for _, u := range []string{"alice", "bob", "carol"} {
		if _, err := account.Create(st, account.Params{Name: u, Email: u + "@example.test", Password: []byte("password " + u), MaxSpace: 64 << 20}); err != nil {
			t.Fatal(err)
		}
	}
	if status, res := alice.login("alice", "password alice"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	v, root := alice.bootstrap()
	vp := "/drive/v2/volumes/" + v
	shared := alice.folder(v, root, "shared")
	inner := alice.folder(v, shared, "inner")
	private := alice.folder(v, root, "private")
	addr := alice.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"]

	bob := &client{t: t, base: alice.base}
	if status, res := bob.login("bob", "password bob"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	carol := &client{t: t, base: alice.base}
	if status, res := carol.login("carol", "password carol"); status != 200 {
		t.Fatalf("login: %v", res)
	}

	// Before sharing, bob cannot see anything in alice's volume.
	if status, _ := bob.call("POST", vp+"/links", J{"LinkIDs": []string{shared}}); status != 422 {
		t.Fatal("bob can read alice's volume before anything was shared")
	}

	newShare := J{"AddressID": addr, "RootLinkID": shared, "ShareKey": "sk", "SharePassphrase": "sp", "SharePassphraseSignature": "sps",
		"PassphraseKeyPacket": "pkp", "NameKeyPacket": "nkp", "Name": "New Share"}
	if status, _ := bob.call("POST", "/drive/volumes/"+v+"/shares", newShare); status != 422 {
		t.Fatal("bob could share alice's folder")
	}
	shareID := alice.ok("POST", "/drive/volumes/"+v+"/shares", newShare)["Share"].(J)["ID"].(string)
	if status, _ := alice.call("POST", "/drive/volumes/"+v+"/shares", newShare); status != 422 {
		t.Fatal("a second share on the same folder was created")
	}
	byMe := alice.ok("GET", vp+"/shares", nil)["Links"].([]any)
	if len(byMe) != 1 || byMe[0].(J)["LinkID"] != shared {
		t.Fatalf("shared by me: %v", byMe)
	}
	if l := alice.links(v, shared)[0].(J); l["Sharing"].(J)["ShareID"] != shareID {
		t.Fatalf("link sharing info: %v", l["Sharing"])
	}

	invite := func(email string, perms int) J {
		return J{"Invitation": J{"InviterEmail": "alice@example.test", "InviteeEmail": email, "Permissions": perms,
			"KeyPacket": base64.StdEncoding.EncodeToString([]byte("kp-" + email)), "KeyPacketSignature": "kps"},
			"EmailDetails": J{"Message": "hi", "ItemName": "x"}}
	}
	sp := "/drive/v2/shares/" + shareID
	if status, _ := alice.call("POST", sp+"/invitations", invite("nobody@example.test", 4)); status != 422 {
		t.Fatal("invited an unknown user")
	}
	inv := alice.ok("POST", sp+"/invitations", invite("bob@example.test", 4))["Invitation"].(J)
	invID := inv["InvitationID"].(string)
	if status, _ := alice.call("POST", sp+"/invitations", invite("bob@example.test", 4)); status != 422 {
		t.Fatal("invited the same user twice")
	}
	if got := alice.ok("GET", sp+"/invitations", nil)["Invitations"].([]any); len(got) != 1 {
		t.Fatalf("share invitations: %v", got)
	}
	alice.ok("PUT", sp+"/invitations/"+invID, J{"Permissions": 4})
	alice.ok("POST", sp+"/invitations/"+invID+"/sendemail", nil)
	alice.ok("GET", sp+"/external-invitations", nil)

	// Bob sees the invitation and its details, then accepts.
	mine := bob.ok("GET", "/drive/v2/shares/invitations?ShareTargetTypes[]=1", nil)["Invitations"].([]any)
	if len(mine) != 1 || mine[0].(J)["InvitationID"] != invID || mine[0].(J)["ShareTargetType"].(float64) != 1 {
		t.Fatalf("bob's invitations: %v", mine)
	}
	if status, _ := carol.call("GET", "/drive/v2/shares/invitations/"+invID, nil); status == 200 {
		t.Fatal("carol can read bob's invitation")
	}
	det := bob.ok("GET", "/drive/v2/shares/invitations/"+invID, nil)
	if det["Share"].(J)["ShareKey"] != "sk" || det["Link"].(J)["LinkID"] != shared {
		t.Fatalf("invitation details: %v", det)
	}
	if la := bob.ok("GET", "/drive/v2/user-link-access?VolumeID="+v+"&LinkID="+shared, nil); len(la["Invitations"].([]any)) != 1 || la["ContextShare"] != nil {
		t.Fatalf("link access before accepting: %v", la)
	}
	bob.ok("POST", "/drive/v2/shares/invitations/"+invID+"/accept", J{"SessionKeySignature": "sks"})

	withMe := bob.ok("GET", "/drive/v2/sharedwithme", nil)["Links"].([]any)
	if len(withMe) != 1 || withMe[0].(J)["LinkID"] != shared || withMe[0].(J)["ShareID"] != shareID {
		t.Fatalf("shared with me: %v", withMe)
	}
	sh := bob.ok("GET", "/drive/shares/"+shareID, nil)
	if sh["PermissionsMask"].(float64) != 4 || len(sh["Memberships"].([]any)) != 1 || sh["Memberships"].([]any)[0].(J)["KeyPacket"] == nil {
		t.Fatalf("share as member: %v", sh)
	}
	if la := bob.ok("GET", "/drive/v2/user-link-access?VolumeID="+v+"&LinkID="+inner, nil); la["ContextShare"].(J)["ShareID"] != shareID {
		t.Fatalf("link access after accepting: %v", la)
	}

	// As a viewer bob can read the shared tree but not the rest, and not change it.
	ls := bob.links(v, shared, inner, private, root)
	if len(ls) != 2 {
		t.Fatalf("bob sees %d links, want 2", len(ls))
	}
	top := ls[0].(J)
	if top["Link"].(J)["ParentLinkID"] != nil || top["Membership"].(J)["ShareKey"] != "sk" || top["Membership"].(J)["Permissions"].(float64) != 4 {
		t.Fatalf("shared root as seen by bob: %v", top)
	}
	if got := bob.children(v, shared); len(got) != 1 || got[0] != inner {
		t.Fatalf("bob's children: %v", got)
	}
	if status, _ := bob.call("GET", vp+"/folders/"+root+"/children", nil); status != 422 {
		t.Fatal("bob can list alice's root")
	}
	mk := J{"ParentLinkID": shared, "NodeKey": "k", "NodeHashKey": "hk", "NodePassphrase": "p", "NodePassphraseSignature": "s", "Name": "n", "Hash": "h:bob"}
	if status, res := bob.call("POST", vp+"/folders", mk); status != 422 || res["Code"].(float64) != 2011 {
		t.Fatalf("viewer created a folder: %d %v", status, res)
	}
	if status, _ := bob.call("GET", "/drive/volumes/"+v+"/trash", nil); status != 422 {
		t.Fatal("bob can list alice's trash")
	}

	// Editor rights let bob add and trash items inside the share, but not remove the share root.
	members := alice.ok("GET", sp+"/members", nil)["Members"].([]any)
	if len(members) != 1 || members[0].(J)["Email"] != "bob@example.test" || members[0].(J)["SessionKeySignature"] != "sks" {
		t.Fatalf("members: %v", members)
	}
	memberID := members[0].(J)["MemberID"].(string)
	alice.ok("PUT", sp+"/members/"+memberID, J{"Permissions": 6})
	made := bob.ok("POST", vp+"/folders", mk)["Folder"].(J)["ID"].(string)
	bob.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{made}})
	res := bob.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{shared}})
	if res["Responses"].([]any)[0].(J)["Response"].(J)["Code"].(float64) == 1000 {
		t.Fatal("bob trashed the shared folder itself")
	}
	if status, _ := bob.call("PUT", vp+"/links/"+inner+"/move", J{"ParentLinkID": private, "NodePassphrase": "p", "Name": "n", "Hash": "h", "OriginalHash": "hash:inner"}); status != 422 {
		t.Fatal("bob moved an item out of the share")
	}
	if status, _ := bob.call("POST", sp+"/invitations", invite("carol@example.test", 4)); status != 422 {
		t.Fatal("an editor invited someone")
	}

	// Bob's event feed only carries changes inside the share.
	ev := bob.ok("GET", vp+"/events/0", nil)["Events"].([]any)
	for _, e := range ev {
		if id := e.(J)["Link"].(J)["LinkID"]; id == private || id == root {
			t.Fatalf("bob received an event for %v", id)
		}
	}
	if len(ev) == 0 {
		t.Fatal("bob received no events")
	}

	// Rejecting and removing.
	inv2 := alice.ok("POST", sp+"/invitations", invite("carol@example.test", 4))["Invitation"].(J)["InvitationID"].(string)
	carol.ok("POST", "/drive/v2/shares/invitations/"+inv2+"/reject", nil)
	inv3 := alice.ok("POST", sp+"/invitations", invite("carol@example.test", 4))["Invitation"].(J)["InvitationID"].(string)
	alice.ok("DELETE", sp+"/invitations/"+inv3, nil)
	if len(carol.ok("GET", "/drive/v2/shares/invitations", nil)["Invitations"].([]any)) != 0 {
		t.Fatal("carol still has invitations")
	}
	if status, _ := alice.call("DELETE", "/drive/shares/"+shareID, nil); status != 422 {
		t.Fatal("deleted a share with members without Force")
	}
	alice.ok("PUT", "/drive/shares/"+shareID+"/editors-can-share", J{"Value": true})
	alice.ok("DELETE", sp+"/members/"+memberID, nil)
	if status, _ := bob.call("POST", vp+"/links", J{"LinkIDs": []string{shared}}); status != 422 || len(bob.ok("GET", "/drive/v2/sharedwithme", nil)["Links"].([]any)) != 0 {
		t.Fatal("bob kept access after removal")
	}
	alice.ok("DELETE", "/drive/shares/"+shareID+"?Force=0", nil)
	if l := alice.links(v, shared)[0].(J); l["Sharing"] != nil {
		t.Fatalf("share still listed on the link: %v", l["Sharing"])
	}
}
