package server_test

import (
	"encoding/base64"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
)

// coreEvents fetches one page of core events and returns it with the next cursor.
func (c *client) coreEvents(version, cursor string) (J, string) {
	c.t.Helper()
	res := c.ok("GET", "/core/"+version+"/events/"+cursor, nil)
	if res["More"].(float64) != 0 || res["Refresh"].(float64) != 0 {
		c.t.Fatalf("core events: %v", res)
	}
	return res, res["EventID"].(string)
}

func shareRefresh(res J) bool {
	r, ok := res["DriveShareRefresh"].(J)
	return ok && r["Action"].(float64) == 2
}

// TestCoreEvents checks the account-level event stream (server-behavior 5.11):
// used space and User changes, and share access changes for members.
func TestCoreEvents(t *testing.T) {
	alice, st := newServer(t)
	for _, u := range []string{"alice", "bob", "carol"} {
		if _, err := account.Create(st, account.Params{Name: u, Email: u + "@example.test", Password: []byte("password " + u), MaxSpace: 64 << 20}); err != nil {
			t.Fatal(err)
		}
	}
	status, res := alice.login("alice", "password alice")
	if status != 200 {
		t.Fatalf("login: %v", res)
	}
	latest := alice.ok("GET", "/core/v4/events/latest", nil)["EventID"].(string)
	if res["EventID"] != latest {
		t.Fatalf("login EventID %v, latest %v", res["EventID"], latest)
	}
	v, root := alice.bootstrap()

	// Nothing happened: the cursor stays and no payload is attached.
	page, cur := alice.coreEvents("v5", latest)
	if cur != latest || page["User"] != nil || shareRefresh(page) {
		t.Fatalf("empty core events: %v", page)
	}

	// An upload changes used space; every version of the route reports it once.
	alice.smallFile(v, root, "a.txt")
	used := alice.ok("GET", "/core/v4/users", nil)["User"].(J)["UsedSpace"].(float64)
	if used == 0 {
		t.Fatal("no used space after upload")
	}
	for _, ver := range []string{"v4", "v5"} {
		page, next := alice.coreEvents(ver, cur)
		if next == cur || page["UsedSpace"].(float64) != used || page["UsedDriveSpace"].(float64) != used ||
			page["User"].(J)["UsedSpace"].(float64) != used || page["ProductUsedSpace"].(J)["Drive"].(float64) != used {
			t.Fatalf("%s core events after upload: %v", ver, page)
		}
	}
	// v6 names the user instead (core_events_v6_test.go covers the layout).
	if page, next := alice.coreEvents("v6", cur); next == cur || page["User"] != nil || page["UsedSpace"].(float64) != used ||
		len(page["Users"].([]any)) != 1 {
		t.Fatalf("v6 core events after upload: %v", page)
	}
	// Every version names the newest event the same way.
	for _, ver := range []string{"v4", "v5", "v6"} {
		if id := alice.ok("GET", "/core/"+ver+"/events/latest", nil)["EventID"]; id == "" || id == nil {
			t.Fatalf("%s latest event: %v", ver, id)
		}
	}
	page, cur2 := alice.coreEvents("v5", cur)
	if page2, cur3 := alice.coreEvents("v5", cur2); cur3 != cur2 || page2["User"] != nil {
		t.Fatalf("core events repeated: %v", page2)
	}
	_ = page

	// A cursor the server never issued asks the client to reload everything.
	for _, bad := range []string{"999999999", "nope"} {
		r := alice.ok("GET", "/core/v5/events/"+bad, nil)
		if r["Refresh"].(float64) != 255 || r["EventID"] == "" {
			t.Fatalf("bad cursor %q: %v", bad, r)
		}
	}

	// Share access changes reach the member's stream.
	bob := &client{t: t, base: alice.base}
	if status, res := bob.login("bob", "password bob"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	bobCur := bob.ok("GET", "/core/v4/events/latest", nil)["EventID"].(string)
	expectRefresh := func(what string) {
		t.Helper()
		page, next := bob.coreEvents("v5", bobCur)
		if !shareRefresh(page) {
			t.Fatalf("no DriveShareRefresh after %s: %v", what, page)
		}
		bobCur = next
		if page, _ := bob.coreEvents("v5", bobCur); shareRefresh(page) {
			t.Fatalf("DriveShareRefresh repeated after %s", what)
		}
	}
	addr := alice.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"]
	shared := alice.folder(v, root, "shared")
	shareID := alice.ok("POST", "/drive/volumes/"+v+"/shares", J{"AddressID": addr, "RootLinkID": shared, "ShareKey": "sk",
		"SharePassphrase": "sp", "SharePassphraseSignature": "sps", "PassphraseKeyPacket": "pkp", "NameKeyPacket": "nkp", "Name": "s"})["Share"].(J)["ID"].(string)
	sp := "/drive/v2/shares/" + shareID
	inviteAccept := func() {
		inv := alice.ok("POST", sp+"/invitations", J{"Invitation": J{"InviterEmail": "alice@example.test", "InviteeEmail": "bob@example.test",
			"Permissions": 4, "KeyPacket": base64.StdEncoding.EncodeToString([]byte("kp")), "KeyPacketSignature": "kps"}})["Invitation"].(J)
		expectRefresh("invitation")
		bob.ok("POST", "/drive/v2/shares/invitations/"+inv["InvitationID"].(string)+"/accept", J{"SessionKeySignature": "sks"})
		expectRefresh("accepting")
	}
	inviteAccept()
	memberID := alice.ok("GET", sp+"/members", nil)["Members"].([]any)[0].(J)["MemberID"].(string)
	alice.ok("PUT", sp+"/members/"+memberID, J{"Permissions": 6})
	expectRefresh("permission change")
	alice.ok("DELETE", sp+"/members/"+memberID, nil)
	expectRefresh("removal")
	inviteAccept()
	alice.ok("DELETE", "/drive/shares/"+shareID+"?Force=1", nil)
	expectRefresh("unsharing")

	// Alice's own stream carries no share refresh for shares she owns.
	if page, _ := alice.coreEvents("v5", cur2); shareRefresh(page) {
		t.Fatalf("owner got DriveShareRefresh: %v", page)
	}
}

// TestLegacyEventsContextShare checks that legacy volume events name the
// share the caller sees each link through, and the legacy share event route
// (server-behavior 5.8).
func TestLegacyEventsContextShare(t *testing.T) {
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
	mainShare := alice.ok("GET", "/drive/volumes/"+v, nil)["Volume"].(J)["Share"].(J)["ShareID"].(string)
	addr := alice.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"]
	shared := alice.folder(v, root, "shared")
	shareID := alice.ok("POST", "/drive/volumes/"+v+"/shares", J{"AddressID": addr, "RootLinkID": shared, "ShareKey": "sk",
		"SharePassphrase": "sp", "SharePassphraseSignature": "sps", "PassphraseKeyPacket": "pkp", "NameKeyPacket": "nkp", "Name": "s"})["Share"].(J)["ID"].(string)
	inv := alice.ok("POST", "/drive/v2/shares/"+shareID+"/invitations", J{"Invitation": J{"InviterEmail": "alice@example.test", "InviteeEmail": "bob@example.test",
		"Permissions": 4, "KeyPacket": base64.StdEncoding.EncodeToString([]byte("kp")), "KeyPacketSignature": "kps"}})["Invitation"].(J)
	bob := &client{t: t, base: alice.base}
	if status, res := bob.login("bob", "password bob"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	bob.ok("POST", "/drive/v2/shares/invitations/"+inv["InvitationID"].(string)+"/accept", J{"SessionKeySignature": "sks"})

	volCur := alice.ok("GET", "/drive/volumes/"+v+"/events/latest", nil)["EventID"].(string)
	bobVolCur := bob.ok("GET", "/drive/volumes/"+v+"/events/latest", nil)["EventID"].(string)
	shareCur := bob.ok("GET", "/drive/shares/"+shareID+"/events/latest", nil)["EventID"].(string)
	inside := alice.folder(v, shared, "inside")
	outside := alice.folder(v, root, "outside")

	contexts := func(res J) map[string]any {
		out := map[string]any{}
		for _, e := range res["Events"].([]any) {
			e := e.(J)
			out[e["Link"].(J)["LinkID"].(string)] = e["ContextShareID"]
		}
		return out
	}
	// The owner sees everything through the main share.
	if got := contexts(alice.ok("GET", "/drive/volumes/"+v+"/events/"+volCur, nil)); got[inside] != mainShare || got[outside] != mainShare {
		t.Fatalf("owner contexts: %v", got)
	}
	// The member sees only the shared part, through their own share.
	if got := contexts(bob.ok("GET", "/drive/volumes/"+v+"/events/"+bobVolCur, nil)); len(got) != 1 || got[inside] != shareID {
		t.Fatalf("member contexts: %v", got)
	}
	// The share route returns the events inside the share, in its context.
	res := bob.ok("GET", "/drive/shares/"+shareID+"/events/"+shareCur, nil)
	if got := contexts(res); len(got) != 1 || got[inside] != shareID || res["More"].(float64) != 0 {
		t.Fatalf("share events: %v", res)
	}
	if got := contexts(alice.ok("GET", "/drive/shares/"+mainShare+"/events/"+volCur, nil)); got[inside] != mainShare || got[outside] != mainShare {
		t.Fatalf("owner share events: %v", got)
	}
	// Someone without access to the share cannot read its events.
	carol := &client{t: t, base: alice.base}
	if status, res := carol.login("carol", "password carol"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	if status, _ := carol.call("GET", "/drive/shares/"+shareID+"/events/latest", nil); status != 422 {
		t.Fatal("carol read the share's latest event")
	}
	if status, _ := carol.call("GET", "/drive/shares/"+shareID+"/events/"+shareCur, nil); status != 422 {
		t.Fatal("carol read the share's events")
	}
}

// TestConvertibleExternalInvitationsEvents checks that v2 volume events list
// the shared links whose external invitee has signed up (server-behavior
// 11.5 and 5.7), only to people who can manage the share, until converted.
func TestConvertibleExternalInvitationsEvents(t *testing.T) {
	alice, st := newServer(t)
	for _, u := range []string{"alice", "bob"} {
		if _, err := account.Create(st, account.Params{Name: u, Email: u + "@example.test", Password: []byte("password " + u), MaxSpace: 64 << 20}); err != nil {
			t.Fatal(err)
		}
	}
	if status, res := alice.login("alice", "password alice"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	v, root := alice.bootstrap()
	shared := alice.folder(v, root, "shared")
	addr := alice.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"]
	shareID := alice.ok("POST", "/drive/volumes/"+v+"/shares", J{"AddressID": addr, "RootLinkID": shared, "ShareKey": "sk",
		"SharePassphrase": "sp", "SharePassphraseSignature": "sps", "PassphraseKeyPacket": "pkp", "NameKeyPacket": "nkp", "Name": "s"})["Share"].(J)["ID"].(string)
	sp := "/drive/v2/shares/" + shareID
	ext := alice.ok("POST", sp+"/external-invitations", J{"ExternalInvitation": J{"InviterAddressID": addr, "InviteeEmail": "dave@example.test",
		"Permissions": 4, "ExternalInvitationSignature": "sig"}, "EmailDetails": J{"Message": "hi"}})["ExternalInvitation"].(J)["ExternalInvitationID"].(string)
	inv := alice.ok("POST", sp+"/invitations", J{"Invitation": J{"InviterEmail": "alice@example.test", "InviteeEmail": "bob@example.test",
		"Permissions": 4, "KeyPacket": base64.StdEncoding.EncodeToString([]byte("kp")), "KeyPacketSignature": "kps"}})["Invitation"].(J)
	bob := &client{t: t, base: alice.base}
	if status, res := bob.login("bob", "password bob"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	bob.ok("POST", "/drive/v2/shares/invitations/"+inv["InvitationID"].(string)+"/accept", J{"SessionKeySignature": "sks"})

	cursor := alice.ok("GET", "/drive/volumes/"+v+"/events/latest", nil)["EventID"].(string)
	convertible := func(c *client, cur string) []any {
		t.Helper()
		return c.ok("GET", "/drive/v2/volumes/"+v+"/events/"+cur, nil)["ConvertibleExternalInvitations"].([]any)
	}
	if got := convertible(alice, cursor); len(got) != 0 {
		t.Fatalf("convertible before sign-up: %v", got)
	}
	if _, err := account.Create(st, account.Params{Name: "dave", Email: "dave@example.test", Password: []byte("password dave"), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	if got := convertible(alice, cursor); len(got) != 1 || got[0].(J)["LinkID"] != shared {
		t.Fatalf("convertible after sign-up: %v", got)
	}
	// Also on a Refresh answer, and not for a viewer who cannot convert it.
	if got := convertible(alice, "999999"); len(got) != 1 {
		t.Fatalf("convertible on refresh: %v", got)
	}
	bobCur := bob.ok("GET", "/drive/volumes/"+v+"/events/latest", nil)["EventID"].(string)
	if got := convertible(bob, bobCur); len(got) != 0 {
		t.Fatalf("viewer told about convertible invitations: %v", got)
	}
	// Converting it clears the announcement.
	alice.ok("POST", sp+"/invitations", J{"Invitation": J{"InviterEmail": "alice@example.test", "InviteeEmail": "dave@example.test",
		"Permissions": 4, "KeyPacket": "a3A=", "KeyPacketSignature": "kps", "ExternalInvitationID": ext}})
	if got := convertible(alice, cursor); len(got) != 0 {
		t.Fatalf("convertible after conversion: %v", got)
	}
}
