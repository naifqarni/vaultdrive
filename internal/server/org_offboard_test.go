package server_test

import (
	"testing"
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
