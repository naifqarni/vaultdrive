package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestCalendarAttendees(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0)`,
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u2','u2','','','',0,0)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a1','u1','Ann@X.org',1)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a2','u1','ann2@x.org',2)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('b1','u2','bob@x.org',1)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	for i, c := range []struct {
		id, owner string
		typ       int
	}{{"c1", "u1", 0}, {"b1c", "u2", 0}, {"b2c", "u2", 0}, {"bh", "u2", 1}} {
		if err := AddCalendar(ctx, q, c.id, c.owner, c.typ, int64(i)); err != nil {
			t.Fatal(err)
		}
	}
	for _, m := range []CalendarMember{
		{ID: "m1", CalendarID: "c1", UserID: "u1", AddressID: "a1", Email: "ann@x.org", Permissions: 127},
		{ID: "mb1", CalendarID: "b1c", UserID: "u2", AddressID: "b1", Email: "bob@x.org", Permissions: 127},
		{ID: "mb2", CalendarID: "b2c", UserID: "u2", AddressID: "b1", Email: "bob@x.org", Permissions: 127},
		{ID: "mbc", CalendarID: "c1", UserID: "u2", AddressID: "b1", Email: "bob@x.org", Permissions: 1},
	} {
		if err := AddCalendarMember(ctx, q, m, 1); err != nil {
			t.Fatal(err)
		}
	}
	// Addresses.
	if id, err := UserIDByEmail(ctx, q, "ann@x.ORG"); err != nil || id != "u1" {
		t.Fatalf("by email: %q %v", id, err)
	}
	if _, err := UserIDByEmail(ctx, q, "nobody@x.org"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown email: %v", err)
	}
	if list, err := UserEmails(ctx, q, "u1"); err != nil || len(list) != 2 {
		t.Fatalf("emails: %v %v", list, err)
	}
	// Attendees.
	gone, cancel := context.WithCancel(ctx)
	cancel()
	for i, tok := range []string{"t2", "t1", "t3"} {
		if err := AddAttendee(gone, q, "s1", i, tok, 0, sql.NullString{}); err != nil {
			t.Fatal(err)
		}
	}
	list, err := SharedAttendees(ctx, q, "s1", 1, 5)
	if err != nil || len(list) != 2 || list[0].Token != "t1" || list[1].Token != "t3" {
		t.Fatalf("attendees: %+v %v", list, err)
	}
	if other, _ := SharedAttendees(ctx, q, "s2", 0, 5); len(other) != 0 {
		t.Fatalf("another event's attendees: %+v", other)
	}
	a := list[0]
	if _, err := GetSharedAttendee(ctx, q, "s2", a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("attendee of another event: %v", err)
	}
	c := sql.NullString{String: `{"Message":"m","Type":0}`, Valid: true}
	if err := SetAttendeeAnswer(ctx, q, a.ID, 3, 50, c); err != nil {
		t.Fatal(err)
	}
	if got, err := GetSharedAttendee(ctx, q, "s1", a.ID); err != nil || got.Status != 3 || got.UpdateTime.Int64 != 50 || got.Comment != c {
		t.Fatalf("answer: %+v %v", got, err)
	}
	if err := UpdateAttendee(ctx, q, a.ID, 9, 1, sql.NullInt64{}, sql.NullString{}); err != nil {
		t.Fatal(err)
	}
	if got, _ := GetSharedAttendee(ctx, q, "s1", a.ID); got.Status != 1 || got.UpdateTime.Valid || got.Comment.Valid {
		t.Fatalf("update: %+v", got)
	}
	if err := DeleteAttendee(ctx, q, a.ID); err != nil {
		t.Fatal(err)
	}
	if l, _ := SharedAttendees(ctx, q, "s1", 0, 5); len(l) != 2 || l[1].Token != "t3" {
		t.Fatalf("after delete: %+v", l)
	}
	// The organizer's copy and invitation copies.
	if _, _, err := SharedOrganizer(ctx, q, "s1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no organizer yet: %v", err)
	}
	ev := func(id, cal, uid string, rid sql.NullInt64, organizer, invite, personal int, created int64) *CalendarEvent {
		return &CalendarEvent{ID: id, CalendarID: cal, SharedEventID: "s1", UID: uid, Author: "ann@x.org", Permissions: 1,
			IsOrganizer: organizer, IsPersonalSingleEdit: personal, RecurrenceID: rid, StartTime: 1, EndTime: 2,
			CalendarCards: "[]", SharedCards: "[]", AttendeesCards: "[]", CreateTime: created, ModifyTime: created}
	}
	none := sql.NullInt64{}
	if err := AddCalendarEvent(ctx, q, ev("org", "c1", "u-1", none, 1, 0, 0, 1)); err != nil {
		t.Fatal(err)
	}
	if err := SetSharedOrganizer(ctx, q, "s1", "org", "c1"); err != nil {
		t.Fatal(err)
	}
	if e, c, err := SharedOrganizer(ctx, q, "s1"); err != nil || e != "org" || c != "c1" {
		t.Fatalf("organizer: %q %q %v", e, c, err)
	}
	if has, err := OwnsEventCopy(ctx, q, "s1", "u-1", none, "u2"); err != nil || has {
		t.Fatalf("bob has no copy yet (c1 is Ann's): %v %v", has, err)
	}
	if id, err := PersonalCalendarWithSeries(ctx, q, "u2", "u-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no series yet: %q %v", id, err)
	}
	if id, err := OwnsPersonalCalendarID(ctx, q, "u2", "bh"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("holidays calendar is not personal: %q %v", id, err)
	}
	if id, err := OwnsPersonalCalendarID(ctx, q, "u2", "c1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another's calendar: %q %v", id, err)
	}
	if id, err := OwnsPersonalCalendarID(ctx, q, "u2", "b2c"); err != nil || id != "b2c" {
		t.Fatalf("own calendar: %q %v", id, err)
	}
	inv := ev("inv", "b2c", "u-1", none, 0, 1, 0, 2)
	inv.AddressKeyPacket, inv.AddressID = sql.NullString{String: "akp", Valid: true}, sql.NullString{String: "b1", Valid: true}
	if err := AddInviteCopy(gone, q, inv); err != nil {
		t.Fatal(err)
	}
	if got, _ := GetCalendarEvent(ctx, q, "b2c", "inv"); got.IsProtonProtonInvite != 1 || got.IsOrganizer != 0 || got.AddressKeyPacket.String != "akp" || got.CalendarKeyPacket.Valid {
		t.Fatalf("invite copy: %+v", got)
	}
	if has, _ := OwnsEventCopy(ctx, q, "x", "u-1", none, "u2"); !has {
		t.Fatal("copy by UID not found")
	}
	if has, _ := OwnsEventCopy(ctx, q, "x", "u-1", sql.NullInt64{Int64: 5, Valid: true}, "u2"); has {
		t.Fatal("an occurrence matched the series")
	}
	if id, err := PersonalCalendarWithSeries(ctx, q, "u2", "u-1"); err != nil || id != "b2c" {
		t.Fatalf("series calendar: %q %v", id, err)
	}
	if err := AddCalendarEvent(ctx, q, ev("edit", "b2c", "u-1", sql.NullInt64{Int64: 5, Valid: true}, 0, 0, 1, 3)); err != nil {
		t.Fatal(err)
	}
	ids := func(list []*CalendarEvent, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		s := ""
		for _, e := range list {
			s += e.ID + " "
		}
		return s
	}
	if got := ids(InviteCopies(ctx, q, "s1", "org", "")); got != "edit inv " {
		t.Fatalf("copies: %q", got)
	}
	if got := ids(InviteCopies(ctx, q, "s1", "org", "u1")); got != "" {
		t.Fatalf("copies in Ann's calendars: %q", got)
	}
	if got := ids(PersonalSingleEdits(ctx, q, "b2c", "u-1", "inv")); got != "edit " {
		t.Fatalf("edits: %q", got)
	}
	if got := ids(SharedEventCopies(ctx, q, "s1")); got != "edit inv org " {
		t.Fatalf("all copies: %q", got)
	}
	if s, err := SeriesEvent(ctx, q, "b2c", "u-1"); err != nil || s.ID != "inv" {
		t.Fatalf("series: %+v %v", s, err)
	}
	if _, err := SeriesEvent(ctx, q, "b1c", "u-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no series: %v", err)
	}
	upd := &CalendarEvent{ID: "inv", UID: "u-1b", Author: "x", Permissions: 3, StartTime: 7, EndTime: 8, SharedCards: "[s]", AttendeesCards: "[a]", ModifyTime: 9}
	if err := UpdateInviteCopy(ctx, q, upd); err != nil {
		t.Fatal(err)
	}
	if got, _ := GetCalendarEvent(ctx, q, "b2c", "inv"); got.UID != "u-1b" || got.SharedCards != "[s]" || got.AddressKeyPacket.String != "akp" || got.CalendarCards != "[]" {
		t.Fatalf("updated copy: %+v", got)
	}
	if err := UpgradeInviteKeys(ctx, q, "inv", "skp", sql.NullString{String: "ckp", Valid: true}, 10); err != nil {
		t.Fatal(err)
	}
	if got, _ := GetCalendarEvent(ctx, q, "b2c", "inv"); got.SharedKeyPacket.String != "skp" || got.CalendarKeyPacket.String != "ckp" || got.AddressKeyPacket.Valid || got.AddressID.Valid {
		t.Fatalf("upgraded: %+v", got)
	}
	if err := SetEventCalendarPart(ctx, q, "inv", "[c]", "[1]", 11); err != nil {
		t.Fatal(err)
	}
	if err := TouchCalendarEvent(ctx, q, "org", 12); err != nil {
		t.Fatal(err)
	}
	if got, _ := GetCalendarEvent(ctx, q, "b2c", "inv"); got.CalendarCards != "[c]" || got.Exdates != "[1]" || got.ModifyTime != 11 {
		t.Fatalf("calendar part: %+v", got)
	}
	// A move: the organizer (u1) has a write member in c1 only.
	if m, err := MovedOrganizerCopy(ctx, q, "s1", "org", 1, "u1", 16); err != nil || m != nil {
		t.Fatalf("no moved copy: %+v %v", m, err)
	}
	if err := AddCalendarEvent(ctx, q, ev("org2", "c1", "u-1", none, 1, 0, 0, 4)); err != nil {
		t.Fatal(err)
	}
	if m, err := MovedOrganizerCopy(ctx, q, "s1", "org", 1, "u1", 16); err != nil || m == nil || m.ID != "org2" {
		t.Fatalf("moved copy: %+v %v", m, err)
	}
	if m, err := MovedOrganizerCopy(ctx, q, "s1", "org", 1, "u2", 16); err != nil || m != nil {
		t.Fatalf("a reader's copy: %+v %v", m, err)
	}
	if err := MoveSharedOrganizer(ctx, q, "s1", "org2", "c1"); err != nil {
		t.Fatal(err)
	}
	if got := ids(OrganizedEvents(ctx, q, "c1")); got != "org2 " {
		t.Fatalf("organized: %q", got)
	}
	// By UID, across the user's calendars.
	typ, rid := int64(0), int64(5)
	if got := ids(UserEventsByUID(ctx, q, "u2", "u-1", 1, nil, nil, 10, 0)); got != "edit org org2 " {
		t.Fatalf("by uid: %q", got)
	}
	if got := ids(UserEventsByUID(ctx, q, "u2", "u-1", 16, &typ, nil, 10, 0)); got != "edit " {
		t.Fatalf("by uid, writable: %q", got)
	}
	if got := ids(UserEventsByUID(ctx, q, "u2", "u-1", 1, nil, &rid, 10, 0)); got != "edit " {
		t.Fatalf("by uid and occurrence: %q", got)
	}
	if got := ids(UserEventsByUID(ctx, q, "u2", "u-1", 1, nil, nil, 1, 1)); got != "org " {
		t.Fatalf("by uid, page: %q", got)
	}
	// Cancelling.
	if _, err := q.ExecContext(ctx, `INSERT INTO calendar_held_invites(id,shared_event_id,invitee_user_id,invitee_address_id,sender_user_id,address_key_packet,expires,created)
		VALUES('h1','s1','u2','b1','u1','k',9999999999,0), ('h2','s1','u1','a1','u1','k',9999999999,0)`); err != nil {
		t.Fatal(err)
	}
	if err := DeleteHeldInvite(ctx, q, "s1", "u2"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM calendar_held_invites`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("held after delete: %d %v", n, err)
	}
	if err := DeleteSharedEvent(ctx, q, "s1"); err != nil {
		t.Fatal(err)
	}
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM calendar_held_invites`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("held after cancel: %d %v", n, err)
	}
	if _, _, err := SharedOrganizer(ctx, q, "s1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("organizer after cancel: %v", err)
	}
	if l, _ := SharedAttendees(ctx, q, "s1", 0, 5); len(l) != 0 {
		t.Fatalf("attendees after cancel: %+v", l)
	}
	if err := SetSharedOrganizer(ctx, q, "s9", "org", "c1"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteOrganizedEvents(ctx, q, "c1"); err != nil {
		t.Fatal(err)
	}
	if got := ids(OrganizedEvents(ctx, q, "c1")); got != "" {
		t.Fatalf("organized after delete: %q", got)
	}
	if err := AddAttendee(ctx, q, "s9", 0, "t", 0, sql.NullString{}); err != nil {
		t.Fatal(err)
	}
	if err := DeleteSharedAttendees(ctx, q, "s9"); err != nil {
		t.Fatal(err)
	}
	if l, _ := SharedAttendees(ctx, q, "s9", 0, 5); len(l) != 0 {
		t.Fatalf("attendees left: %+v", l)
	}
}
