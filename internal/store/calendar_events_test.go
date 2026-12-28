package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestCalendarEvents(t *testing.T) {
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
	if err := AddCalendarMember(ctx, q, CalendarMember{ID: "m1", CalendarID: "c1", UserID: "u1", AddressID: "a1", Email: "ann@x.org", Permissions: 127}, 1); err != nil {
		t.Fatal(err)
	}
	if err := AddCalendarMember(ctx, q, CalendarMember{ID: "m2", CalendarID: "c1", UserID: "u2", AddressID: "b1", Email: "bob@x.org", Permissions: 32}, 2); err != nil {
		t.Fatal(err)
	}
	key := sql.NullString{String: "k", Valid: true}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	add := func(c context.Context, id, uid string, start, end int64, full int, rid sql.NullInt64, rrule sql.NullString) {
		t.Helper()
		e := &CalendarEvent{ID: id, CalendarID: "c1", SharedEventID: "s-" + id, UID: uid, Author: "ann@x.org", Permissions: 1,
			StartTime: start, EndTime: end, FullDay: full, RecurrenceID: rid, RRule: rrule, SharedKeyPacket: key,
			CalendarCards: "[]", SharedCards: `["shared"]`, AttendeesCards: "[]", CreateTime: start, ModifyTime: start}
		if err := AddCalendarEvent(c, q, e); err != nil {
			t.Fatal(err)
		}
	}
	none := sql.NullInt64{}
	add(gone, "e1", "u-1", 100, 200, 0, none, sql.NullString{})
	add(ctx, "e2", "u-2", 50, 60, 0, none, sql.NullString{String: "FREQ=DAILY", Valid: true})
	add(ctx, "e3", "u-2", 300, 400, 0, sql.NullInt64{Int64: 150, Valid: true}, sql.NullString{})
	add(ctx, "e4", "u-4", 100, 200, 1, none, sql.NullString{})
	if e, err := GetCalendarEvent(ctx, q, "c1", "e1"); err != nil || e.UID != "u-1" || e.SharedKeyPacket != key {
		t.Fatalf("get: %+v %v", e, err)
	}
	if _, err := GetCalendarEvent(ctx, q, "c2", "e1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("event of another calendar: %v", err)
	}
	ids := func(list []*CalendarEvent, err error) []string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, e := range list {
			out = append(out, e.ID)
		}
		return out
	}
	check := func(name string, got []string, want ...string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s: %v, want %v", name, got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("%s: %v, want %v", name, got, want)
			}
		}
	}
	check("inside", ids(CalendarEventsPage(ctx, q, "c1", EventQuery{Window: &EventWindow{Start: 100, End: 200}}, 10, 0)), "e1", "e3")
	check("before", ids(CalendarEventsPage(ctx, q, "c1", EventQuery{Window: &EventWindow{Start: 150, Before: true}}, 10, 0)), "e2", "e1")
	check("full day", ids(CalendarEventsPage(ctx, q, "c1", EventQuery{Window: &EventWindow{FullDay: 1, Start: 0, End: 1000}}, 10, 0)), "e4")
	rid := int64(150)
	check("uid", ids(CalendarEventsPage(ctx, q, "c1", EventQuery{UID: "u-2"}, 10, 0)), "e2", "e3")
	check("occurrence", ids(CalendarEventsPage(ctx, q, "c1", EventQuery{UID: "u-2", RecurrenceID: &rid}, 10, 0)), "e3")
	check("from ID", ids(CalendarEventsPage(ctx, q, "c1", EventQuery{BeginID: "e3"}, 1, 1)), "e4")
	if n, err := CountCalendarEvents(ctx, q, "c1"); err != nil || n != 4 {
		t.Fatalf("count: %d %v", n, err)
	}
	if list, err := CalendarEventIDsAfter(ctx, q, "c1", "e1", 2); err != nil || len(list) != 2 || list[0] != "e2" {
		t.Fatalf("after: %v %v", list, err)
	}
	if id, err := CalendarEventByUID(ctx, q, "c1", "u-2", sql.NullInt64{Int64: 150, Valid: true}); err != nil || id != "e3" {
		t.Fatalf("by uid: %q %v", id, err)
	}
	if id, err := CalendarEventByUID(ctx, q, "c1", "u-9", none); err != nil || id != "" {
		t.Fatalf("by unknown uid: %q %v", id, err)
	}
	// Linking needs write rights (any bit of perm) in the event's calendar.
	if c, err := LinkableSharedCards(ctx, q, "s-e1", "u1", 16, ""); err != nil || c != `["shared"]` {
		t.Fatalf("linkable: %q %v", c, err)
	}
	if _, err := LinkableSharedCards(ctx, q, "s-e1", "u2", 16, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a reader may not link: %v", err)
	}
	if _, err := LinkableSharedCards(ctx, q, "s-e1", "u1", 16, "c2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("not in that calendar: %v", err)
	}
	e, _ := GetCalendarEvent(ctx, q, "c1", "e1")
	e.UID, e.Color, e.ModifyTime = "u-1b", sql.NullString{String: "#fff", Valid: true}, 999
	if err := UpdateCalendarEvent(gone, q, e); err != nil {
		t.Fatalf("update after cancel: %v", err)
	}
	if got, err := GetCalendarEvent(ctx, q, "c1", "e1"); err != nil || got.UID != "u-1b" || got.Color.String != "#fff" || got.CreateTime != 100 {
		t.Fatalf("after update: %+v %v", got, err)
	}
	// Personal parts.
	if _, err := GetPersonalPart(ctx, q, "e1", "m2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no part: %v", err)
	}
	for _, n := range []string{"[1]", "[2]"} {
		if err := PutPersonalPart(ctx, q, "e1", "m2", "c1", PersonalPart{Notifications: sql.NullString{String: n, Valid: true}}); err != nil {
			t.Fatal(err)
		}
	}
	if parts, err := UserPersonalParts(ctx, q, "u2", []string{"e1", "e2"}); err != nil || len(parts) != 1 || parts["e1"].Notifications.String != "[2]" {
		t.Fatalf("parts: %+v %v", parts, err)
	}
	if parts, err := UserPersonalParts(ctx, q, "u1", []string{"e1"}); err != nil || len(parts) != 0 {
		t.Fatalf("another member's parts: %+v %v", parts, err)
	}
	if err := DeletePersonalParts(ctx, q, "users", "x"); err == nil {
		t.Fatal("unknown column accepted")
	}
	if err := DeletePersonalParts(ctx, q, "member_id", "m2"); err != nil {
		t.Fatal(err)
	}
	// The calendar's loop.
	for i, m := range []string{"", "m1", "m2"} {
		if err := AddCalendarModelEvent(ctx, q, "c1", 1, "e1", 2, m, int64(i)); err != nil {
			t.Fatal(err)
		}
	}
	latest, err := LatestCalendarModelEvent(ctx, q, "c1")
	if err != nil || latest == 0 {
		t.Fatalf("latest: %d %v", latest, err)
	}
	if n, err := NewestCalendarModelEvent(ctx, q); err != nil || n != latest {
		t.Fatalf("newest: %d %v", n, err)
	}
	if list, err := CalendarModelEntries(ctx, q, "c1", 0, []string{"m1"}, 10); err != nil || len(list) != 2 || list[1].MemberID != "m1" {
		t.Fatalf("entries: %+v %v", list, err)
	}
	if err := AddCalendarSettings(ctx, q, "s1", "m1", "c1", "[]", "[]"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"s1", "m1"} {
		if s, err := CalendarSettingsOf(ctx, q, "c1", id); err != nil || s.ID != "s1" || s.MemberID != "m1" {
			t.Fatalf("settings by %s: %+v %v", id, s, err)
		}
	}
	if _, err := CalendarSettingsOf(ctx, q, "c2", "s1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("settings of another calendar: %v", err)
	}
	if ok, err := HasCalendarMember(ctx, q, "m2", "u2"); err != nil || !ok {
		t.Fatalf("has member: %v %v", ok, err)
	}
	if ok, err := HasCalendarMember(ctx, q, "m2", "u1"); err != nil || ok {
		t.Fatalf("another user's member: %v %v", ok, err)
	}
	// Savepoints.
	if err := Savepoint(ctx, q, "x; DROP TABLE users"); err == nil {
		t.Fatal("bad savepoint name accepted")
	}
	err = st.TxContext(ctx, func(tx *sql.Tx) error {
		if err := Savepoint(ctx, tx, "sp"); err != nil {
			return err
		}
		if err := DeleteCalendarEvent(ctx, tx, "e4"); err != nil {
			return err
		}
		if err := RollbackToSavepoint(ctx, tx, "sp"); err != nil {
			return err
		}
		if err := Savepoint(ctx, tx, "sp"); err != nil {
			return err
		}
		if err := DeleteCalendarEvent(ctx, tx, "e2"); err != nil {
			return err
		}
		return ReleaseSavepoint(ctx, tx, "sp")
	})
	if err != nil {
		t.Fatal(err)
	}
	check("after savepoints", ids(CalendarEventsPage(ctx, q, "c1", EventQuery{}, 10, 0)), "e1", "e3", "e4")
	// Account events.
	if _, err := q.ExecContext(ctx, `INSERT INTO user_events(user_id, kind, target, created) VALUES('u1', 10, '1:c1', 0), ('u1', 4, '', 0), ('u2', 10, '1:c1', 0)`); err != nil {
		t.Fatal(err)
	}
	if list, err := UserEventsOfKinds(ctx, q, "u1", 0, []int{10, 11}, 10); err != nil || len(list) != 1 || list[0].Target != "1:c1" {
		t.Fatalf("user events: %+v %v", list, err)
	}
	if n, err := NewestUserEvent(ctx, q); err != nil || n == 0 {
		t.Fatalf("newest user event: %d %v", n, err)
	}
}
