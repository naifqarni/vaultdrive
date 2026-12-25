package server_test

import (
	"testing"

	"github.com/naifqarni/vaultdrive/internal/server"
)

// An organization can delete a member whose account it made after they
// used Calendar: their calendars and calendar memberships name the
// addresses the closed account loses. Their own calendars go, as when an
// account is deleted; they are taken out of colleagues' calendars, which
// stay.
func TestDeleteMemberWithCalendars(t *testing.T) {
	alice, bob, carol, _, st, _ := newOrgWithMembers(t)

	// carol's calendar, shared with alice; bob's, shared with carol.
	own, _ := carol.newCalendar("Carol's")
	carol.ok("POST", "/calendar/v1/"+own+"/members", shareCalendarBody(carol.firstAddressID(), 96, "alice@example.test"))
	alice.ok("PUT", "/calendar/v1/"+own+"/invitations/"+alice.firstAddressID()+"/accept", J{"Signature": "sig"})
	team, _ := bob.newCalendar("Team")
	bob.ok("POST", "/calendar/v1/"+team+"/members", shareCalendarBody(bob.firstAddressID(), 96, "carol@example.test"))
	carol.ok("PUT", "/calendar/v1/"+team+"/invitations/"+carol.firstAddressID()+"/accept", J{"Signature": "sig"})
	// And an invitation she has not answered yet.
	later, _ := bob.newCalendar("Later")
	bob.ok("POST", "/calendar/v1/"+later+"/members", shareCalendarBody(bob.firstAddressID(), 96, "carol@example.test"))

	alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
	alice.ok("DELETE", "/core/v4/members/m-carol", nil)

	db := st.SystemQ("test")
	var left int
	db.QueryRow(`SELECT (SELECT COUNT(*) FROM calendars WHERE id=?) + (SELECT COUNT(*) FROM calendar_members
		WHERE user_id=(SELECT id FROM users WHERE name='deleted-'||id AND closed_org<>''))
		+ (SELECT COUNT(*) FROM calendar_invitations WHERE invitee_user_id=(SELECT id FROM users WHERE name='deleted-'||id AND closed_org<>''))`, own).Scan(&left)
	if left != 0 {
		t.Fatalf("calendar rows of the closed account left: %d", left)
	}
	if _, ok := alice.calendarIDs()[own]; ok {
		t.Fatal("the closed account's calendar is still listed to a colleague")
	}
	if m := listOf(bob.ok("GET", "/calendar/v1/"+team+"/members/all", nil), "Members"); len(m) != 1 {
		t.Fatalf("members of a colleague's calendar after the deletion: %v", m)
	}
}

// F1: when an organization deletes a member whose account it made, the
// account stays on the server, closed. The public links on its own drive
// and calendars end with it, in the organization's audit log: they must not
// go on serving the organization's files outside its policy, and they open
// for nobody even when the organization's public link policy is on.
func TestDeletedMemberPublicLinksEnd(t *testing.T) {
	alice, _, carol, _, st, _ := newOrgWithMembers(t)
	anon := alice.as("", "")

	v, root := carol.bootstrap()
	folder := carol.folder(v, root, "public")
	_, urlID, token := newPublicURL(t, carol, v, folder, "abcdefghijkl")
	cal := carol.newKeyedCalendar("Team")
	body, cacheKey, _ := cal.linkPayload(t, false)
	calURL := carol.ok("POST", "/calendar/v1/"+cal.ID+"/urls", body)["CalendarUrl"].(J)["CalendarUrlID"].(string)

	if status, res := publicLogin(anon, token, "abcdefghijkl"); status != 200 {
		t.Fatalf("public link before: %d %v", status, res)
	}
	if code, _ := feed(t, alice.base, calURL, cacheKey, ""); code != 200 {
		t.Fatalf("calendar link before: %d", code)
	}

	alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
	alice.ok("DELETE", "/core/v4/members/m-carol", nil)

	if status, _ := anon.call("GET", "/drive/urls/"+token+"/info", nil); status == 200 {
		t.Fatal("a deleted member's public link still opens")
	}
	if code, _ := feed(t, alice.base, calURL, cacheKey, ""); code != 404 {
		t.Fatalf("a deleted member's calendar link: %d", code)
	}
	var n int
	st.SystemQ("test").QueryRow(`SELECT (SELECT COUNT(*) FROM share_urls WHERE id=?) + (SELECT COUNT(*) FROM calendar_urls WHERE id=?)`, urlID, calURL).Scan(&n)
	if n != 0 {
		t.Fatalf("links left after deletion: %d", n)
	}
	// In the organization's log, not the closed account's.
	if got := orgEventsOf(alice, "drive.public_link_stop"); len(got) != 1 {
		t.Fatalf("drive link removals in the organization's log: %v", got)
	}
	if got := orgEventsOf(alice, "calendar.public_link_stop"); len(got) != 1 {
		t.Fatalf("calendar link removals in the organization's log: %v", got)
	}
}

// F1, defence in depth: a link whose holder's account is closed does not
// open, even if it was left behind, and its policy is the organization's
// that closed it.
func TestClosedAccountLinksRefused(t *testing.T) {
	alice, _, carol, _, st, orgID := newOrgWithMembers(t)
	anon := alice.as("", "")

	v, root := carol.bootstrap()
	folder := carol.folder(v, root, "public")
	_, _, token := newPublicURL(t, carol, v, folder, "abcdefghijkl")
	cal := carol.newKeyedCalendar("Team")
	body, cacheKey, _ := cal.linkPayload(t, false)
	calURL := carol.ok("POST", "/calendar/v1/"+cal.ID+"/urls", body)["CalendarUrl"].(J)["CalendarUrlID"].(string)

	// Closed as deleteMember closes it, but with the links left in place.
	db := st.SystemQ("test")
	for _, q := range []string{
		`UPDATE users SET name='deleted-'||id, closed_org=? WHERE name='carol'`,
		`DELETE FROM org_members WHERE id='m-carol' AND org_id=?`,
	} {
		if _, err := db.Exec(q, orgID); err != nil {
			t.Fatal(err)
		}
	}
	if status, _ := anon.call("GET", "/drive/urls/"+token+"/info", nil); status == 200 {
		t.Fatal("a closed account's public link still opens")
	}
	if code, _ := feed(t, alice.base, calURL, cacheKey, ""); code != 404 {
		t.Fatalf("a closed account's calendar link: %d", code)
	}
}

// ORG-8: a member an administrator disables has their public links closed
// while they are disabled: the links on their own drive and calendars, and
// those they made on a colleague's folder or a shared drive. Links others
// made are not touched. Enabled again, every link opens again.
func TestDisabledMemberPublicLinksClosed(t *testing.T) {
	alice, carol, _, _, _ := newAcme(t, server.Config{})
	v, folder, shared, _ := shareFolderWith(t, alice, carol, "carol@example.test", 22)
	vol := alice.ok("POST", "/drive/organization/volumes", orgVolumeBody(alice, "Projects", 2000))["Volume"].(J)
	driveShare := vol["Share"].(J)["ShareID"].(string)
	joinDrive(alice, "alice@example.test", driveShare, carol, "carol@example.test", 22)
	my := carol.ok("GET", "/drive/v2/shares/my-files", nil)
	mine, mineRoot := my["Volume"].(J)["VolumeID"].(string), my["Link"].(J)["Link"].(J)["LinkID"].(string)
	own := carol.newShare(mine, carol.folder(mine, mineRoot, "mine"))
	token := func(shareID, creator string, by *client) string {
		t.Helper()
		status, res := publicLinkAs(by, shareID, creator)
		if status != 200 {
			t.Fatalf("public link on %s: %d %v", shareID, status, res)
		}
		return res["ShareURL"].(J)["Token"].(string)
	}
	carols := []string{token(shared, "carol@example.test", carol), token(driveShare, "carol@example.test", carol),
		token(own, "carol@example.test", carol)}
	alices := token(alice.newShare(v, alice.folder(v, folder, "alice's")), "alice@example.test", alice)
	cal := carol.newKeyedCalendar("Team")
	body, cacheKey, _ := cal.linkPayload(t, false)
	calURL := carol.ok("POST", "/calendar/v1/"+cal.ID+"/urls", body)["CalendarUrl"].(J)["CalendarUrlID"].(string)

	anon := alice.as("", "")
	open := func(want bool) {
		t.Helper()
		for i, tok := range carols {
			if status, _ := anon.call("GET", "/drive/urls/"+tok+"/info", nil); (status == 200) != want {
				t.Fatalf("carol's link %d: %d, want open=%v", i, status, want)
			}
		}
		if code, _ := feed(t, alice.base, calURL, cacheKey, ""); (code == 200) != want {
			t.Fatalf("carol's calendar link: %d, want open=%v", code, want)
		}
		anon.ok("GET", "/drive/urls/"+alices+"/info", nil)
	}
	open(true)
	alice.ok("PUT", "/core/v4/members/m-carol/disable", nil)
	open(false)
	alice.ok("PUT", "/core/v4/members/m-carol/enable", nil)
	open(true)
}
