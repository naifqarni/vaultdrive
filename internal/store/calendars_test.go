package store

import (
	"context"
	"errors"
	"testing"
)

func TestCalendars(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0)`,
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u2','u2','','','',0,0)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a1','u1','ann@x.org',1)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a2','u1','a2@x.org',2)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('b1','u2','bob@x.org',1)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if err := AddCalendar(gone, q, "c1", "u1", 0, 10); err != nil {
		t.Fatalf("add after cancel: %v", err)
	}
	if err := AddCalendar(ctx, q, "c2", "u1", 1, 20); err != nil {
		t.Fatal(err)
	}
	owner := CalendarMember{ID: "m1", CalendarID: "c1", UserID: "u1", AddressID: "a1", Email: "ann@x.org", Permissions: 127, Name: "Mine", Priority: 1, Flags: 8}
	if err := AddCalendarMember(ctx, q, owner, 1); err != nil {
		t.Fatal(err)
	}
	guest := CalendarMember{ID: "m2", CalendarID: "c1", UserID: "u2", AddressID: "b1", Email: "bob@x.org", Permissions: 32, Flags: 16}
	if err := AddCalendarMember(ctx, q, guest, 2); err != nil {
		t.Fatal(err)
	}
	if err := AddCalendarMember(ctx, q, CalendarMember{ID: "m3", CalendarID: "c1", UserID: "u1", AddressID: "a2", Email: "a2@x.org", Permissions: 32}, 3); err != nil {
		t.Fatal(err)
	}
	if m, err := UserCalendarMember(ctx, q, "c1", "u1"); err != nil || *m != owner {
		t.Fatalf("most rights first: %+v %v", m, err)
	}
	if _, err := UserCalendarMember(ctx, q, "c2", "u2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no member: %v", err)
	}
	if _, err := CalendarMemberIn(ctx, q, "c2", "m1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("member of another calendar: %v", err)
	}
	if list, err := CalendarMembers(ctx, q, "c1"); err != nil || len(list) != 3 || list[0].ID != "m1" {
		t.Fatalf("members: %+v %v", list, err)
	}
	if list, err := CalendarMembersFlagged(ctx, q, "u2", 1, 16); err != nil || len(list) != 1 || list[0].ID != "m2" {
		t.Fatalf("flagged: %+v %v", list, err)
	}
	if n, err := CountUserCalendarMembers(ctx, q, "c1", "u1"); err != nil || n != 2 {
		t.Fatalf("count: %d %v", n, err)
	}
	if p, err := NextCalendarPriority(ctx, q, "u1"); err != nil || p != 2 {
		t.Fatalf("priority: %d %v", p, err)
	}
	if typ, email, err := CalendarHead(ctx, q, "c1", 1); err != nil || typ != 0 || email != "ann@x.org" {
		t.Fatalf("head: %d %q %v", typ, email, err)
	}
	if _, _, err := CalendarHead(ctx, q, "none", 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("head of none: %v", err)
	}
	if ids, err := UserCalendarIDs(ctx, q, "u1"); err != nil || len(ids) != 1 || ids[0] != "c1" {
		t.Fatalf("user calendars: %v %v", ids, err)
	}
	if n, err := CountOwnedCalendars(ctx, q, "u1"); err != nil || n != 2 {
		t.Fatalf("owned: %d %v", n, err)
	}
	if ok, err := OwnsPersonalCalendar(ctx, q, "u1", "c2"); err != nil || ok {
		t.Fatalf("a subscription is not personal: %v %v", ok, err)
	}
	if id, err := OldestPersonalCalendar(ctx, q, "u1"); err != nil || id != "c1" {
		t.Fatalf("oldest: %q %v", id, err)
	}
	if _, err := OldestPersonalCalendar(ctx, q, "u2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("oldest of none: %v", err)
	}
	if e, err := UserAddressEmail(ctx, q, "u1", "a1"); err != nil || e != "ann@x.org" {
		t.Fatalf("address: %q %v", e, err)
	}
	if _, err := UserAddressEmail(ctx, q, "u2", "a1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another user's address: %v", err)
	}
	owner.Name, owner.Color = "Work", "#123456"
	if err := UpdateCalendarMemberLook(ctx, q, &owner); err != nil {
		t.Fatal(err)
	}
	if err := SetAllCalendarMemberFlags(ctx, q, "c1", 1); err != nil {
		t.Fatal(err)
	}
	if err := SetCalendarMemberFlags(ctx, q, "m2", 16); err != nil {
		t.Fatal(err)
	}
	if m, err := GetCalendarMember(ctx, q, "m1"); err != nil || m.Name != "Work" || m.Flags != 1 {
		t.Fatalf("after update: %+v %v", m, err)
	}
	// User settings.
	if raw, err := CalendarUserSettings(ctx, q, "u1"); err != nil || raw.Valid {
		t.Fatalf("no settings: %+v %v", raw, err)
	}
	for _, v := range []string{`{"A":1}`, `{"A":2}`} {
		if err := PutCalendarUserSettings(ctx, q, "u1", v); err != nil {
			t.Fatal(err)
		}
	}
	if raw, err := CalendarUserSettings(ctx, q, "u1"); err != nil || raw.String != `{"A":2}` {
		t.Fatalf("settings: %+v %v", raw, err)
	}
	// Member settings.
	if _, err := GetCalendarSettings(ctx, q, "m1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no member settings: %v", err)
	}
	if err := AddCalendarSettings(ctx, q, "s1", "m1", "c1", "[1]", "[2]"); err != nil {
		t.Fatal(err)
	}
	busy, part := 0, "[3]"
	if err := UpdateCalendarSettings(ctx, q, "s1", CalendarSettingsChange{PartDay: &part, MakesUserBusy: &busy}); err != nil {
		t.Fatal(err)
	}
	if s, err := GetCalendarSettings(ctx, q, "m1"); err != nil || s.PartDay != "[3]" || s.FullDay != "[2]" || s.MakesUserBusy != 0 || s.EventDuration == 0 {
		t.Fatalf("member settings: %+v %v", s, err)
	}
	if !(CalendarSettingsChange{}).Empty() || (CalendarSettingsChange{PartDay: &part}).Empty() {
		t.Fatal("Empty")
	}
	// Keys and passphrases.
	if err := AddCalendarPassphrase(ctx, q, "p1", "c1", 0, 1); err != nil {
		t.Fatal(err)
	}
	if err := AddCalendarPassphrase(ctx, q, "p2", "c1", 1, 2); err != nil {
		t.Fatal(err)
	}
	if err := AddMemberPassphrase(ctx, q, "p2", "m1", "armored", "sig"); err != nil {
		t.Fatal(err)
	}
	if a, s, err := MemberPassphrase(ctx, q, "p2", "m1"); err != nil || a != "armored" || s != "sig" {
		t.Fatalf("member passphrase: %q %q %v", a, s, err)
	}
	if _, _, err := MemberPassphrase(ctx, q, "p2", "m2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no copy: %v", err)
	}
	if list, err := CalendarPassphrases(ctx, q, "c1"); err != nil || len(list) != 2 || list[0].ID != "p2" {
		t.Fatalf("passphrases: %+v %v", list, err)
	}
	if id, err := LatestCalendarPassphrase(ctx, q, "c1", 1); err != nil || id != "p2" {
		t.Fatalf("latest: %q %v", id, err)
	}
	if err := AddCalendarKey(ctx, q, CalendarKey{ID: "k1", CalendarID: "c1", PassphraseID: "p1", PrivateKey: "old", Flags: 0}, 1); err != nil {
		t.Fatal(err)
	}
	if err := AddCalendarKey(ctx, q, CalendarKey{ID: "k2", CalendarID: "c1", PassphraseID: "p2", PrivateKey: "new", Flags: 3}, 2); err != nil {
		t.Fatal(err)
	}
	if keys, err := CalendarKeys(ctx, q, "c1"); err != nil || len(keys) != 2 || keys[0].ID != "k2" {
		t.Fatalf("keys: %+v %v", keys, err)
	}
	if _, err := GetCalendarKey(ctx, q, "c2", "k1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("key of another calendar: %v", err)
	}
	if err := ReplaceCalendarKey(ctx, q, "k1", "relocked", "p2", 1); err != nil {
		t.Fatal(err)
	}
	if k, err := GetCalendarKey(ctx, q, "c1", "k1"); err != nil || k.PrivateKey != "relocked" || k.PassphraseID != "p2" || k.Flags != 1 {
		t.Fatalf("replaced: %+v %v", k, err)
	}
	if n, err := CountCalendarKeysFlagged(ctx, q, "c1", 0); err != nil || n != 0 {
		t.Fatalf("inactive: %d %v", n, err)
	}
	if ids, err := CalendarKeyIDsNotFlagged(ctx, q, "c1", 0); err != nil || len(ids) != 2 {
		t.Fatalf("active keys: %v %v", ids, err)
	}
	if err := DeactivateCalendar(ctx, q, "c1"); err != nil {
		t.Fatal(err)
	}
	if n, err := CountCalendarKeysFlagged(ctx, q, "c1", 0); err != nil || n != 2 {
		t.Fatalf("after deactivate: %d %v", n, err)
	}
	if _, err := LatestCalendarPassphrase(ctx, q, "c1", 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no active passphrase: %v", err)
	}
	if err := AddCalendarModelEvent(gone, q, "c1", 2, "k1", 1, "", 5); err != nil {
		t.Fatalf("model event after cancel: %v", err)
	}
	// Deleting.
	if err := DeleteCalendarMemberRows(ctx, q, "m3"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteUserCalendarMemberRows(ctx, q, "u1"); err != nil {
		t.Fatal(err)
	}
	if _, err := GetCalendarSettings(ctx, q, "m1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("settings left: %v", err)
	}
	if ids, err := OwnedCalendarIDs(ctx, q, "u1"); err != nil || len(ids) != 2 {
		t.Fatalf("owned IDs: %v %v", ids, err)
	}
	if err := DeleteCalendarRows(ctx, q, "c1"); err != nil {
		t.Fatal(err)
	}
	if n, err := CountCalendarKeys(ctx, q, "c1"); err != nil || n != 0 {
		t.Fatalf("keys left: %d %v", n, err)
	}
	if users, err := CalendarUserIDs(ctx, q, "c1"); err != nil || len(users) != 0 {
		t.Fatalf("members left: %v %v", users, err)
	}
}
