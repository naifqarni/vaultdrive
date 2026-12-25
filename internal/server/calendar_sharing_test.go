package server_test

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/server"
)

// shareCalendarBody is what the share dialog sends (addMember): one key
// packet of the passphrase per invitee and the owner's signature.
func shareCalendarBody(addressID string, perms int, emails ...string) J {
	var members []J
	for _, e := range emails {
		members = append(members, J{"Email": e, "PassphraseKeyPacket": base64.StdEncoding.EncodeToString(randBytes(48)), "Permissions": perms})
	}
	return J{"AddressID": addressID, "Signature": "-----BEGIN PGP SIGNATURE-----", "Members": members}
}

func listOf(res J, key string) []any {
	l, _ := res[key].([]any)
	return l
}

// calendarIDs lists the IDs of the caller's calendars.
func (c *client) calendarIDs() map[string]J {
	c.t.Helper()
	out := map[string]J{}
	for _, cal := range listOf(c.ok("GET", "/calendar/v1", nil), "Calendars") {
		out[cal.(J)["ID"].(string)] = cal.(J)
	}
	return out
}

// Sharing a calendar with other accounts (calendar_sharing.go): invite,
// list, change, accept, reject, remove.
func TestCalendarSharing(t *testing.T) {
	base, st, _ := newServerWith(t, server.Config{})
	alice := newPerson(t, st, base, "alice", "alice@example.test")
	bob := newPerson(t, st, base, "bob", "bob@example.test")
	carol := newPerson(t, st, base, "carol", "carol@example.test")
	calID, ownerMember := alice.newCalendar("Team")
	addr := alice.firstAddressID()
	cal := "/calendar/v1/" + calID

	// A fresh calendar: the owner alone, no invitations.
	if m := listOf(alice.ok("GET", cal+"/members/all", nil), "Members"); len(m) != 1 || m[0].(J)["ID"] != ownerMember {
		t.Fatalf("members of a new calendar: %v", m)
	}
	page := alice.ok("GET", cal+"/members?Page=0&PageSize=10", nil)
	if len(listOf(page, "Members")) != 1 || page["Total"] != float64(1) {
		t.Fatalf("members page: %v", page)
	}
	if inv := listOf(alice.ok("GET", cal+"/invitations", nil), "Invitations"); len(inv) != 0 {
		t.Fatalf("invitations of a new calendar: %v", inv)
	}
	if inv := listOf(bob.ok("GET", "/calendar/v1/invitations", nil), "Invitations"); len(inv) != 0 {
		t.Fatalf("bob's invitations: %v", inv)
	}
	bob.refused("GET", cal+"/members/all", nil, 422, 2501)
	bob.refused("GET", cal+"/invitations", nil, 422, 2501)

	// Invite bob.
	alice.refused("POST", cal+"/members", shareCalendarBody(addr, 127, "bob@example.test"), 422, 2001)
	alice.refused("POST", cal+"/members", shareCalendarBody(addr, 96, "nobody@example.test"), 422, 2501)
	alice.refused("POST", cal+"/members", shareCalendarBody(addr, 96, "alice@example.test"), 422, 2500)
	invs := listOf(alice.ok("POST", cal+"/members", shareCalendarBody(addr, 96, "bob@example.test")), "Invitations")
	if len(invs) != 1 {
		t.Fatalf("invitations: %v", invs)
	}
	inv := invs[0].(J)
	invID := inv["CalendarInvitationID"].(string)
	if inv["Status"] != float64(0) || inv["Email"] != "bob@example.test" || inv["Calendar"].(J)["SenderEmail"] != "alice@example.test" ||
		inv["Calendar"].(J)["Name"] != "Team" || inv["ExpirationTime"].(float64) <= inv["CreateTime"].(float64) || inv["PassphraseID"] == "" {
		t.Fatalf("invitation: %v", inv)
	}
	if _, err := crypto.NewPGPMessageFromArmored(inv["Passphrase"].(string)); err != nil {
		t.Fatalf("invitation passphrase: %v", err)
	}
	alice.refused("POST", cal+"/members", shareCalendarBody(addr, 96, "bob@example.test"), 422, 2500)

	if l := listOf(alice.ok("GET", cal+"/invitations", nil), "Invitations"); len(l) != 1 {
		t.Fatalf("calendar invitations: %v", l)
	}
	alice.ok("GET", cal+"/invitations/"+invID, nil)
	bob.ok("GET", cal+"/invitations/"+invID, nil)
	carol.refused("GET", cal+"/invitations/"+invID, nil, 422, 2501)
	alice.refused("PUT", cal+"/invitations/"+invID, J{"Permissions": 1}, 422, 2001)
	if p := alice.ok("PUT", cal+"/invitations/"+invID, J{"Permissions": 112})["Invitation"].(J)["Permissions"]; p != float64(112) {
		t.Fatalf("updated invitation: %v", p)
	}
	mine := listOf(bob.ok("GET", "/calendar/v1/invitations", nil), "Invitations")
	if len(mine) != 1 || mine[0].(J)["CalendarID"] != calID || mine[0].(J)["Permissions"] != float64(112) {
		t.Fatalf("bob's invitations: %v", mine)
	}

	// Bob accepts: the calendar is his, with his own member.
	latest := bob.ok("GET", "/core/v4/events/latest", nil)["EventID"].(string)
	bobAddr := bob.firstAddressID()
	bob.refused("PUT", cal+"/invitations/"+bobAddr+"/accept", J{}, 422, 2001)
	carol.refused("PUT", cal+"/invitations/"+carol.firstAddressID()+"/accept", J{"Signature": "sig"}, 422, 2501)
	member := bob.ok("PUT", cal+"/invitations/"+bobAddr+"/accept", J{"Signature": "bob-signature"})["Member"].(J)
	bobMember := member["ID"].(string)
	shared, ok := bob.calendarIDs()[calID]
	if !ok || shared["Owner"].(J)["Email"] != "alice@example.test" {
		t.Fatalf("bob's calendars: %v", bob.calendarIDs())
	}
	own := listOf(shared, "Members")
	if len(own) != 1 || own[0].(J)["ID"] != bobMember || own[0].(J)["Permissions"] != float64(112) || own[0].(J)["Name"] != "Team" {
		t.Fatalf("bob's member: %v", own)
	}
	ev := bob.ok("GET", "/core/v4/events/"+latest, nil)
	if cs := listOf(ev, "Calendars"); len(cs) != 1 || cs[0].(J)["Action"] != float64(1) || cs[0].(J)["ID"] != calID {
		t.Fatalf("bob's Calendars event: %v", ev)
	}
	if ms := listOf(ev, "CalendarMembers"); len(ms) != 1 || ms[0].(J)["ID"] != bobMember {
		t.Fatalf("bob's CalendarMembers event: %v", ev)
	}
	if n := countRows(t, st, `SELECT COUNT(*) FROM calendar_member_passphrases WHERE member_id=? AND signature='bob-signature'`, bobMember); n != 1 {
		t.Fatalf("bob's passphrase: %d", n)
	}
	if n := countRows(t, st, `SELECT COUNT(*) FROM calendar_settings WHERE member_id=?`, bobMember); n != 1 {
		t.Fatalf("bob's settings: %d", n)
	}
	if m := listOf(alice.ok("GET", cal+"/members/all", nil), "Members"); len(m) != 2 {
		t.Fatalf("members after accepting: %v", m)
	}
	// GET .../members is each member's own members (the apps' queryMembers),
	// for a member who may not list the others too.
	if m := listOf(bob.ok("GET", cal+"/members", nil), "Members"); len(m) != 1 || m[0].(J)["ID"] != bobMember {
		t.Fatalf("bob's own members: %v", m)
	}
	if m := listOf(alice.ok("GET", cal+"/members?Page=0&PageSize=10", nil), "Members"); len(m) != 1 || m[0].(J)["ID"] != ownerMember {
		t.Fatalf("alice's own members: %v", m)
	}
	if st, _ := carol.call("GET", cal+"/members", nil); st != 404 && st != 422 {
		t.Fatalf("carol, not a member, read the members: %d", st)
	}
	if l := listOf(bob.ok("GET", "/calendar/v1/invitations", nil), "Invitations"); len(l) != 0 {
		t.Fatalf("bob's invitations after accepting: %v", l)
	}
	if l := listOf(alice.ok("GET", cal+"/invitations", nil), "Invitations"); len(l) != 1 || l[0].(J)["Status"] != float64(1) {
		t.Fatalf("accepted invitation: %v", l)
	}
	bob.refused("PUT", cal+"/invitations/"+bobAddr+"/accept", J{"Signature": "again"}, 422, 2501)

	// Only administrators invite or change others; a member changes their own view.
	bob.refused("POST", cal+"/members", shareCalendarBody(bobAddr, 96, "carol@example.test"), 422, 2011)
	bob.refused("GET", cal+"/invitations", nil, 422, 2011)
	bob.refused("PUT", cal+"/members/"+ownerMember+"/permission", J{"Permissions": 96}, 422, 2011)
	bob.refused("PUT", cal+"/members/"+ownerMember, J{"Permissions": 96}, 422, 2011)
	bob.refused("DELETE", cal+"/members/"+ownerMember, nil, 422, 2011)
	if m := bob.ok("PUT", cal+"/members/"+bobMember, J{"Color": "#FF0000", "Name": "Alice's team", "Display": 0})["Member"].(J); m["Color"] != "#FF0000" || m["Display"] != float64(0) {
		t.Fatalf("bob's own member: %v", m)
	}
	if m := alice.ok("PUT", cal+"/members/"+bobMember+"/permission", J{"Permissions": 96})["Member"].(J); m["Permissions"] != float64(96) {
		t.Fatalf("permission: %v", m)
	}
	if m := alice.ok("PUT", cal+"/members/"+bobMember, J{"Permissions": 112})["Member"].(J); m["Permissions"] != float64(112) || m["Name"] != "Alice's team" {
		t.Fatalf("member update by the owner: %v", m)
	}
	alice.refused("PUT", cal+"/members/"+bobMember+"/permission", J{"Permissions": 127}, 422, 2001)
	alice.refused("PUT", cal+"/members/"+ownerMember+"/permission", J{"Permissions": 96}, 422, 2011)
	alice.refused("DELETE", cal+"/members/"+ownerMember, nil, 422, 2011)
	if m := alice.ok("PUT", cal+"/members/"+ownerMember, J{"Name": "Team A"})["Member"].(J); m["Name"] != "Team A" || m["Permissions"] != float64(127) {
		t.Fatalf("owner's own member: %v", m)
	}

	// Carol declines; the owner sees it and clears it.
	alice.ok("POST", cal+"/members", shareCalendarBody(addr, 96, "carol@example.test"))
	carolAddr := carol.firstAddressID()
	carol.ok("PUT", cal+"/invitations/"+carolAddr+"/reject", nil)
	carol.refused("PUT", cal+"/invitations/"+carolAddr+"/reject", nil, 422, 2501)
	if l := listOf(carol.ok("GET", "/calendar/v1/invitations", nil), "Invitations"); len(l) != 0 {
		t.Fatalf("carol's invitations after declining: %v", l)
	}
	var declined string
	for _, it := range listOf(alice.ok("GET", cal+"/invitations", nil), "Invitations") {
		if it.(J)["Email"] == "carol@example.test" && it.(J)["Status"] == float64(2) {
			declined = it.(J)["CalendarInvitationID"].(string)
		}
	}
	if declined == "" {
		t.Fatal("the declined invitation is not listed")
	}
	if _, ok := carol.calendarIDs()[calID]; ok {
		t.Fatal("carol has the calendar she declined")
	}
	alice.refused("PUT", cal+"/invitations/"+declined, J{"Permissions": 112}, 422, 2011)
	alice.ok("DELETE", cal+"/invitations/"+declined, nil)
	alice.refused("DELETE", cal+"/invitations/"+declined, nil, 422, 2501)

	// The owner removes bob: the calendar leaves his apps.
	latest = bob.ok("GET", "/core/v4/events/latest", nil)["EventID"].(string)
	alice.ok("DELETE", cal+"/members/"+bobMember, nil)
	if _, ok := bob.calendarIDs()[calID]; ok {
		t.Fatal("bob still has the calendar")
	}
	ev = bob.ok("GET", "/core/v4/events/"+latest, nil)
	if cs := listOf(ev, "Calendars"); len(cs) != 1 || cs[0].(J)["Action"] != float64(0) {
		t.Fatalf("bob's removal event: %v", ev)
	}
	if n := countRows(t, st, `SELECT COUNT(*) FROM calendar_member_passphrases WHERE member_id=?`, bobMember); n != 0 {
		t.Fatalf("the removed member's passphrase is left: %d", n)
	}

	// Invited again, bob leaves on his own.
	alice.ok("POST", cal+"/members", shareCalendarBody(addr, 96, "bob@example.test"))
	bobMember = bob.ok("PUT", cal+"/invitations/"+bobAddr+"/accept", J{"Signature": "s"})["Member"].(J)["ID"].(string)
	bob.ok("DELETE", cal+"/members/"+bobMember, nil)
	if _, ok := bob.calendarIDs()[calID]; ok {
		t.Fatal("bob still has the calendar he left")
	}

	// After a key reset a member that lost access is replaced on accepting.
	alice.ok("POST", cal+"/members", shareCalendarBody(addr, 96, "bob@example.test"))
	bobMember = bob.ok("PUT", cal+"/invitations/"+bobAddr+"/accept", J{"Signature": "s"})["Member"].(J)["ID"].(string)
	if _, err := st.SystemQ("test").Exec(`UPDATE calendar_members SET flags=16 WHERE id=?`, bobMember); err != nil {
		t.Fatal(err)
	}
	alice.ok("POST", cal+"/members", shareCalendarBody(addr, 96, "bob@example.test"))
	again := bob.ok("PUT", cal+"/invitations/"+bobAddr+"/accept", J{"Signature": "s"})["Member"].(J)["ID"].(string)
	if again == bobMember || countRows(t, st, `SELECT COUNT(*) FROM calendar_members WHERE calendar_id=? AND user_id=(SELECT id FROM users WHERE name='bob')`, calID) != 1 {
		t.Fatalf("the member that lost access was not replaced")
	}

	// Deleting the calendar deletes its invitations.
	alice.ok("POST", cal+"/members", shareCalendarBody(addr, 96, "carol@example.test"))
	alice.ok("DELETE", cal, nil)
	if n := countRows(t, st, `SELECT COUNT(*) FROM calendar_invitations`); n != 0 {
		t.Fatalf("invitations left: %d", n)
	}
	if _, ok := bob.calendarIDs()[calID]; ok {
		t.Fatal("bob still has the deleted calendar")
	}
}

// Calendars are shared between organizations only when they are linked,
// as Drive shares are (org_links.go).
func TestCalendarSharingBetweenOrganizations(t *testing.T) {
	base, st, _ := newServerWith(t, server.Config{})
	alice := newPerson(t, st, base, "alice", "alice@acme.test")
	mallory := newPerson(t, st, base, "mallory", "mallory@rival.test")
	giveOrgKey(t, alice, "password alice", "Acme")
	giveOrgKey(t, mallory, "password mallory", "Rival")
	calID, _ := alice.newCalendar("Acme")
	cal := "/calendar/v1/" + calID
	addr := alice.firstAddressID()

	alice.refused("POST", cal+"/members", shareCalendarBody(addr, 96, "mallory@rival.test"), 422, 2501)
	if n := countRows(t, st, `SELECT COUNT(*) FROM calendar_invitations`); n != 0 {
		t.Fatalf("an invitation across organizations was stored: %d", n)
	}

	code := alice.ok("POST", "/core/v4/organizations/links", nil)["LinkCode"].(string)
	mallory.ok("POST", "/core/v4/organizations/links/accept", J{"LinkCode": code})
	alice.ok("POST", cal+"/members", shareCalendarBody(addr, 112, "mallory@rival.test"))
	mallory.ok("PUT", cal+"/invitations/"+mallory.firstAddressID()+"/accept", J{"Signature": "s"})
	if _, ok := mallory.calendarIDs()[calID]; !ok {
		t.Fatal("the linked organization's member does not have the calendar")
	}

	// The organization's sharing policy still applies, to new invitations
	// and to accepting one made before it changed.
	pending, _ := alice.newCalendar("Pending")
	alice.ok("POST", "/calendar/v1/"+pending+"/members", shareCalendarBody(addr, 96, "mallory@rival.test"))
	alice.ok("PUT", "/core/v4/organizations/sharing-policy", J{"ExternalSharing": 2})
	other, _ := alice.newCalendar("Internal")
	alice.refused("POST", "/calendar/v1/"+other+"/members", shareCalendarBody(addr, 96, "mallory@rival.test"), 422, 2011)
	mallory.refused("PUT", "/calendar/v1/"+pending+"/invitations/"+mallory.firstAddressID()+"/accept", J{"Signature": "s"}, 422, 2011)
	alice.ok("PUT", "/core/v4/organizations/sharing-policy", J{"ExternalSharing": 0})

	// Unlinking takes the calendars back, as it does Drive shares: mallory
	// is no longer a member, her pending invitation is gone, and her apps
	// are told. Alice's own membership is untouched.
	latest := mallory.ok("GET", "/core/v4/events/latest", nil)["EventID"].(string)
	links := listOf(alice.ok("GET", "/core/v4/organizations/links", nil), "Links")
	if len(links) != 1 {
		t.Fatalf("links: %v", links)
	}
	alice.ok("DELETE", "/core/v4/organizations/links/"+links[0].(J)["LinkID"].(string), nil)
	if _, ok := mallory.calendarIDs()[calID]; ok {
		t.Fatal("the unlinked organization's member kept the calendar")
	}
	mallory.refused("GET", cal, nil, 422, 2501)
	mallory.refused("GET", cal+"/events?Start=0&End=1&Timezone=UTC&Type=0", nil, 422, 2501)
	if inv := listOf(mallory.ok("GET", "/calendar/v1/invitations", nil), "Invitations"); len(inv) != 0 {
		t.Fatalf("mallory's invitations after the unlink: %v", inv)
	}
	mallory.refused("PUT", "/calendar/v1/"+pending+"/invitations/"+mallory.firstAddressID()+"/accept", J{"Signature": "s"}, 422, 2501)
	if n := countRows(t, st, `SELECT COUNT(*) FROM calendar_members WHERE calendar_id='`+calID+`'`); n != 1 {
		t.Fatalf("members of the calendar after the unlink: %d", n)
	}
	gone := false
	for _, e := range listOf(mallory.ok("GET", "/calendar/v6/events/"+latest, nil), "Calendars") {
		gone = gone || (e.(J)["ID"] == calID && e.(J)["Action"] == float64(0))
	}
	if !gone {
		t.Fatal("mallory's apps were not told that the calendar is gone")
	}
	if _, ok := alice.calendarIDs()[calID]; !ok {
		t.Fatal("alice lost her own calendar")
	}
}

// Sharing a calendar emails an invitee whose address receives mail, with
// the link the Calendar app opens the invitation from; addresses on the
// server's own domain get none.
func TestCalendarShareEmail(t *testing.T) {
	mails := make(fakeMailer, 4)
	base, st, _ := newServerWith(t, server.Config{Mailer: mails, BrandName: "Vault", Domain: "example.test",
		PublicURL: "https://drive.vault.test"})
	alice := newPerson(t, st, base, "alice", "alice@example.test")
	newPerson(t, st, base, "bob", "bob@example.test")
	newPerson(t, st, base, "carol", "carol@mail.test")
	calID, _ := alice.newCalendar("Team plans")
	addr := alice.firstAddressID()

	alice.ok("POST", "/calendar/v1/"+calID+"/members", shareCalendarBody(addr, 96, "bob@example.test"))
	mails.none(t)
	inv := listOf(alice.ok("POST", "/calendar/v1/"+calID+"/members", shareCalendarBody(addr, 96, "carol@mail.test")), "Invitations")[0].(J)
	m := mails.next(t)
	link := "https://calendar.vault.test/share?CalendarID=" + calID + "&InvitationID=" + inv["CalendarInvitationID"].(string)
	if m.to != "carol@mail.test" || m.subject != `alice@example.test shared the calendar "Team plans" with you` ||
		!strings.Contains(m.body, link) || !strings.Contains(m.body, "on Vault") {
		t.Fatalf("share email: %+v (want link %s)", m, link)
	}
}

// Someone who leaves an organization loses the calendars colleagues shared
// with them, and their pending invitations to those, as they lose the
// organization's Drive shares.
func TestLeaverLosesSharedCalendars(t *testing.T) {
	alice, carol, _, st, _ := newAcme(t, server.Config{})
	addr := alice.firstAddressID()
	calID, _ := alice.newCalendar("Team")
	pending, _ := alice.newCalendar("Board")
	own, _ := carol.newCalendar("Carol's own")
	cal := "/calendar/v1/" + calID
	alice.ok("POST", cal+"/members", shareCalendarBody(addr, 112, "carol@example.test"))
	carol.ok("PUT", cal+"/invitations/"+carol.firstAddressID()+"/accept", J{"Signature": "s"})
	alice.ok("POST", "/calendar/v1/"+pending+"/members", shareCalendarBody(addr, 96, "carol@example.test"))
	if _, ok := carol.calendarIDs()[calID]; !ok {
		t.Fatal("carol does not have the shared calendar")
	}
	latest := carol.ok("GET", "/core/v4/events/latest", nil)["EventID"].(string)

	carol.ok("DELETE", "/core/v4/organizations/membership", nil)

	ids := carol.calendarIDs()
	if _, ok := ids[calID]; ok {
		t.Fatal("carol kept a colleague's calendar after leaving")
	}
	if _, ok := ids[own]; !ok {
		t.Fatal("carol lost her own calendar by leaving")
	}
	carol.refused("GET", cal, nil, 422, 2501)
	carol.refused("GET", cal+"/events?Start=0&End=1&Timezone=UTC&Type=0", nil, 422, 2501)
	if inv := listOf(carol.ok("GET", "/calendar/v1/invitations", nil), "Invitations"); len(inv) != 0 {
		t.Fatalf("carol's invitations after leaving: %v", inv)
	}
	carol.refused("PUT", "/calendar/v1/"+pending+"/invitations/"+carol.firstAddressID()+"/accept", J{"Signature": "s"}, 422, 2501)
	gone := false
	for _, e := range listOf(carol.ok("GET", "/calendar/v6/events/"+latest, nil), "Calendars") {
		gone = gone || (e.(J)["ID"] == calID && e.(J)["Action"] == float64(0))
	}
	if !gone {
		t.Fatal("carol's apps were not told that the calendar is gone")
	}
	var members int
	if err := st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM calendar_members WHERE calendar_id=?`, calID).Scan(&members); err != nil || members != 1 {
		t.Fatalf("members of alice's calendar after carol left: %d %v", members, err)
	}
	if _, ok := alice.calendarIDs()[calID]; !ok {
		t.Fatal("alice lost her calendar")
	}
}

// Removing a member the organization made closes their account, also when
// they used Calendar: their memberships of calendars name the addresses that
// go with the account (it used to fail with a foreign key error, so nobody
// who had opened Calendar could be removed). A colleague they shared a
// calendar with keeps it.
func TestRemovingMemberWhoUsedCalendar(t *testing.T) {
	alice, _, carol, _, _, _ := newOrgWithMembers(t)
	calID, _ := carol.newCalendar("Carol's team")
	cal := "/calendar/v1/" + calID
	carol.ok("POST", cal+"/members", shareCalendarBody(carol.firstAddressID(), 112, "alice@example.test"))
	alice.ok("PUT", cal+"/invitations/"+alice.firstAddressID()+"/accept", J{"Signature": "s"})

	alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
	alice.ok("DELETE", "/core/v4/members/m-carol", nil)
	if _, ok := alice.calendarIDs()[calID]; !ok {
		t.Fatal("alice lost the calendar carol had shared with her")
	}
	alice.ok("GET", cal, nil)
}
