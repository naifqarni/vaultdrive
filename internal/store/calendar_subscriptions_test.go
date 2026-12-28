package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestCalendarSubscriptions(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0)`,
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, suspended) VALUES('u2','u2','','','',0,0,1)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a1','u1','ann@x.org',1)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	for _, c := range []struct{ id, owner string }{{"c1", "u1"}, {"c2", "u1"}, {"c3", "u2"}} {
		if err := AddCalendar(ctx, q, c.id, c.owner, 1, 1); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := GetCalendarSubscription(ctx, q, "c1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("none yet: %v", err)
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	for _, c := range []string{"c1", "c2", "c3"} {
		if err := AddCalendarSubscription(gone, q, c, "https://x.org/"+c+".ics", 7, 5); err != nil {
			t.Fatal(err)
		}
	}
	if s, err := GetCalendarSubscription(ctx, q, "c1"); err != nil || s.URL != "https://x.org/c1.ics" || s.Status != 7 || s.CreateTime != 5 || s.KeyID != "" {
		t.Fatalf("get: %+v %v", s, err)
	}
	// Due: every one is due at 0; the suspended owner's is left out.
	due, err := DueSubscriptions(ctx, q, 0, 10)
	if err != nil || len(due) != 2 {
		t.Fatalf("due: %+v %v", due, err)
	}
	if ok, err := ClaimSubscription(ctx, q, "c1", 0, 100); err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	if ok, err := ClaimSubscription(ctx, q, "c1", 0, 200); err != nil || ok {
		t.Fatalf("claimed twice: %v %v", ok, err)
	}
	if due, _ := DueSubscriptions(ctx, q, 0, 10); len(due) != 1 || due[0].CalendarID != "c2" {
		t.Fatalf("due after claim: %+v", due)
	}
	if err := SetSubscriptionFailed(ctx, q, "c2", 3, 50); err != nil {
		t.Fatal(err)
	}
	if err := SetSubscriptionSynced(ctx, q, "c1", 0, 60, 70, "k1"); err != nil {
		t.Fatal(err)
	}
	if s, _ := GetCalendarSubscription(ctx, q, "c1"); s.Status != 0 || s.LastUpdateTime != 60 || s.KeyID != "k1" {
		t.Fatalf("synced: %+v", s)
	}
	if due, _ := DueSubscriptions(ctx, q, 60, 10); len(due) != 1 || due[0].CalendarID != "c2" || due[0].NextSync != 50 {
		t.Fatalf("due at 60: %+v", due)
	}
	// Keys and owner.
	if _, _, err := LatestPrimaryCalendarKey(ctx, q, "c1", 2); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no key: %v", err)
	}
	if err := AddCalendarPassphrase(ctx, q, "p1", "c1", 1, 1); err != nil {
		t.Fatal(err)
	}
	for i, k := range []CalendarKey{{ID: "k1", Flags: 3}, {ID: "k2", Flags: 3}, {ID: "k3", Flags: 1}} {
		k.CalendarID, k.PassphraseID, k.PrivateKey = "c1", "p1", "key-"+k.ID
		if err := AddCalendarKey(ctx, q, k, int64(i)); err != nil {
			t.Fatal(err)
		}
	}
	if id, armored, err := LatestPrimaryCalendarKey(ctx, q, "c1", 2); err != nil || id != "k2" || armored != "key-k2" {
		t.Fatalf("primary: %q %q %v", id, armored, err)
	}
	if _, err := CalendarOwnerEmail(ctx, q, "c1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no owner member: %v", err)
	}
	if err := AddCalendarMember(ctx, q, CalendarMember{ID: "m1", CalendarID: "c1", UserID: "u1", AddressID: "a1", Email: "ann@x.org", Permissions: 127}, 1); err != nil {
		t.Fatal(err)
	}
	if email, err := CalendarOwnerEmail(ctx, q, "c1"); err != nil || email != "ann@x.org" {
		t.Fatalf("owner: %q %v", email, err)
	}
	if ok, err := CalendarLinkExists(ctx, q, "l1"); err != nil || ok {
		t.Fatalf("no link: %v %v", ok, err)
	}
	if err := AddCalendarLink(ctx, q, &CalendarLink{ID: "l1", CalendarID: "c1"}); err != nil {
		t.Fatal(err)
	}
	if ok, err := CalendarLinkExists(ctx, q, "l1"); err != nil || !ok {
		t.Fatalf("link: %v %v", ok, err)
	}
	// Items and their events.
	e := &CalendarEvent{ID: "e1", CalendarID: "c1", SharedEventID: "s1", UID: "u", Author: "ann@x.org", Permissions: 1,
		StartTime: 1, EndTime: 2, SharedKeyPacket: sql.NullString{String: "pk", Valid: true}, CalendarCards: "[]", SharedCards: "[]", AttendeesCards: "[]"}
	if err := AddCalendarEvent(ctx, q, e); err != nil {
		t.Fatal(err)
	}
	if err := AddSubscriptionItem(ctx, q, "c1", "item1", SubscriptionItem{EventID: "e1", Hash: "h1"}); err != nil {
		t.Fatal(err)
	}
	if err := SetSubscriptionItemHash(ctx, q, "c1", "item1", "h2"); err != nil {
		t.Fatal(err)
	}
	if err := SetSubscriptionItemHash(ctx, q, "c2", "item1", "h3"); err != nil {
		t.Fatal(err)
	}
	if items, err := SubscriptionItems(ctx, q, "c1"); err != nil || len(items) != 1 || items["item1"] != (SubscriptionItem{"e1", "h2"}) {
		t.Fatalf("items: %+v %v", items, err)
	}
	upd := &CalendarEvent{ID: "e1", CalendarID: "c2", UID: "other", StartTime: 9, EndTime: 10, SharedCards: "[x]", ModifyTime: 9}
	if err := UpdateFeedEvent(ctx, q, upd); err != nil {
		t.Fatal(err)
	}
	if got, _ := GetCalendarEvent(ctx, q, "c1", "e1"); got.UID != "u" {
		t.Fatal("event changed through another calendar")
	}
	upd.CalendarID = "c1"
	if err := UpdateFeedEvent(ctx, q, upd); err != nil {
		t.Fatal(err)
	}
	if got, _ := GetCalendarEvent(ctx, q, "c1", "e1"); got.UID != "other" || got.SharedCards != "[x]" || got.SharedEventID != "s1" || got.Author != "ann@x.org" {
		t.Fatalf("updated: %+v", got)
	}
	if err := DeleteCalendarEventIn(ctx, q, "c2", "e1"); err != nil {
		t.Fatal(err)
	}
	if _, err := GetCalendarEvent(ctx, q, "c1", "e1"); err != nil {
		t.Fatal("deleted through another calendar")
	}
	if err := DeleteCalendarEventIn(ctx, q, "c1", "e1"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteSubscriptionItem(ctx, q, "c1", "item1"); err != nil {
		t.Fatal(err)
	}
	if items, _ := SubscriptionItems(ctx, q, "c1"); len(items) != 0 {
		t.Fatalf("items after delete: %+v", items)
	}
	if err := AddSubscriptionItem(ctx, q, "c2", "i", SubscriptionItem{EventID: "x", Hash: "h"}); err != nil {
		t.Fatal(err)
	}
	if err := DeleteCalendarSubscriptionRows(ctx, q, "c2"); err != nil {
		t.Fatal(err)
	}
	if _, err := GetCalendarSubscription(ctx, q, "c2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after delete: %v", err)
	}
	if items, _ := SubscriptionItems(ctx, q, "c2"); len(items) != 0 {
		t.Fatalf("items left: %+v", items)
	}
}
