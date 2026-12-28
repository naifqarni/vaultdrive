package store

import (
	"context"
	"database/sql"
	"testing"
)

func TestCalendarBusy(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0)`,
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u2','u2','','','',0,0)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a1','u1','ann@x.org',1)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('b1','u2','bob@x.org',1)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	for _, c := range []string{"c1", "c2"} {
		if err := AddCalendar(ctx, q, c, "u1", 0, 1); err != nil {
			t.Fatal(err)
		}
	}
	for _, m := range []CalendarMember{
		{ID: "m1", CalendarID: "c1", UserID: "u1", AddressID: "a1", Email: "ann@x.org", Permissions: 127},
		{ID: "m2", CalendarID: "c1", UserID: "u2", AddressID: "b1", Email: "bob@x.org", Permissions: 1},
		{ID: "m3", CalendarID: "c2", UserID: "u1", AddressID: "a1", Email: "ann@x.org", Permissions: 127},
	} {
		if err := AddCalendarMember(ctx, q, m, 1); err != nil {
			t.Fatal(err)
		}
	}
	add := func(id, uid string, start, end int64, rid sql.NullInt64, rrule string) {
		t.Helper()
		e := &CalendarEvent{ID: id, CalendarID: "c1", SharedEventID: "s-" + id, UID: uid, Author: "ann@x.org",
			StartTime: start, EndTime: end, RecurrenceID: rid, RRule: sql.NullString{String: rrule, Valid: rrule != ""},
			CalendarCards: "[]", SharedCards: "[]", AttendeesCards: "[]", Notifications: sql.NullString{String: "[1]", Valid: true}}
		if err := AddCalendarEvent(ctx, q, e); err != nil {
			t.Fatal(err)
		}
	}
	none := sql.NullInt64{}
	add("e1", "u-1", 100, 200, none, "")
	add("e2", "u-2", 10, 20, none, "")
	add("e3", "u-3", 10, 20, none, "FREQ=DAILY")
	add("e4", "u-3", 500, 600, sql.NullInt64{Int64: 150, Valid: true}, "")
	ids := func(list []BusyEvent, err error) string {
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
	// e2 ended before the window; e3 repeats forever; e4 replaces an
	// occurrence in it.
	if got := ids(CalendarEventsInWindow(ctx, q, "c1", 100, 300)); got != "e3 e1 e4 " {
		t.Fatalf("window: %q", got)
	}
	list, err := CalendarEventsWithUIDs(ctx, q, "c1", []string{"u-3", "u-9"})
	if got := ids(list, err); got != "e3 e4 " {
		t.Fatalf("uids: %q", got)
	}
	if list[0].Event.RRule != "FREQ=DAILY" || list[1].Event.RecurrenceID == nil || *list[1].Event.RecurrenceID != 150 {
		t.Fatalf("scan: %+v", list)
	}
	if list, err := CalendarEventsWithUIDs(ctx, q, "c2", []string{"u-3"}); err != nil || len(list) != 0 {
		t.Fatalf("another calendar: %v %v", list, err)
	}
	if list, err := CalendarEventsWithUIDs(ctx, q, "c1", nil); err != nil || len(list) != 0 {
		t.Fatalf("no uids: %v %v", list, err)
	}
	// Busy calendars: personal, owned, marked busy.
	if err := AddCalendarSettings(ctx, q, "s1", "m1", "c1", "[p]", "[f]"); err != nil {
		t.Fatal(err)
	}
	if err := AddCalendarSettings(ctx, q, "s3", "m3", "c2", "[]", "[]"); err != nil {
		t.Fatal(err)
	}
	free := 0
	if err := UpdateCalendarSettings(ctx, q, "s3", CalendarSettingsChange{MakesUserBusy: &free}); err != nil {
		t.Fatal(err)
	}
	if list, err := BusyCalendars(ctx, q, "u1"); err != nil || len(list) != 1 || list[0] != "c1" {
		t.Fatalf("busy: %v %v", list, err)
	}
	if list, err := BusyCalendars(ctx, q, "u2"); err != nil || len(list) != 0 {
		t.Fatalf("busy of a member who doesn't own it: %v %v", list, err)
	}
	if p, f, ok, err := MemberDefaultNotifications(ctx, q, "m1"); err != nil || !ok || p != "[p]" || f != "[f]" {
		t.Fatalf("defaults: %q %q %v %v", p, f, ok, err)
	}
	if _, _, ok, err := MemberDefaultNotifications(ctx, q, "m2"); err != nil || ok {
		t.Fatalf("no settings: %v %v", ok, err)
	}
	// Alarm members: by permission, or one.
	ms, err := AlarmMembers(ctx, q, "c1", 16, "")
	if err != nil || len(ms) != 1 || ms[0].ID != "m1" || ms[0].PartDay.String != "[p]" {
		t.Fatalf("alarm members: %+v %v", ms, err)
	}
	if ms, err := AlarmMembers(ctx, q, "c1", 1, "m2"); err != nil || len(ms) != 1 || ms[0].PartDay.Valid || ms[0].UserSettings.Valid {
		t.Fatalf("one alarm member: %+v %v", ms, err)
	}
	if ms, err := AlarmMembers(ctx, q, "c1", 1, "m3"); err != nil || len(ms) != 0 {
		t.Fatalf("member of another calendar: %+v %v", ms, err)
	}
	if err := PutPersonalPart(ctx, q, "e1", "m2", "c1", PersonalPart{Notifications: sql.NullString{String: "[9]", Valid: true}}); err != nil {
		t.Fatal(err)
	}
	ids2 := []string{"e2", "e1"}
	for i := 0; i < 250; i++ {
		ids2 = append(ids2, "x")
	}
	own, err := PersonalNotificationsByMember(ctx, q, ids2)
	if err != nil || len(own) != 1 || own["m2"]["e1"].String != "[9]" {
		t.Fatalf("personal: %+v %v", own, err)
	}
}
