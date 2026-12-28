package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestCalendarLinksAndHolidays(t *testing.T) {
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
	if typ, err := CalendarType(ctx, q, "c1"); err != nil || typ != 0 {
		t.Fatalf("type: %d %v", typ, err)
	}
	if _, err := CalendarType(ctx, q, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("type of none: %v", err)
	}
	if err := AddCalendarMember(ctx, q, CalendarMember{ID: "m2", CalendarID: "c1", UserID: "u2", AddressID: "b1", Email: "bob@x.org", Permissions: 127, Name: "Bob's"}, 1); err != nil {
		t.Fatal(err)
	}
	if name, err := CalendarOwnerName(ctx, q, "c1"); err != nil || name != "" {
		t.Fatalf("no owner member: %q %v", name, err)
	}
	if err := AddCalendarMember(ctx, q, CalendarMember{ID: "m1", CalendarID: "c1", UserID: "u1", AddressID: "a1", Email: "ann@x.org", Permissions: 127, Name: "Ann's"}, 1); err != nil {
		t.Fatal(err)
	}
	if name, err := CalendarOwnerName(ctx, q, "c1"); err != nil || name != "Ann's" {
		t.Fatalf("owner name: %q %v", name, err)
	}
	// Passphrases and keys.
	for _, p := range []struct {
		id    string
		flags int
	}{{"p1", 1}, {"p2", 0}} {
		if err := AddCalendarPassphrase(ctx, q, p.id, "c1", p.flags, 1); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		id, pass string
		ok       bool
	}{{"p1", "c1", true}, {"p2", "c1", false}, {"p1", "c2", false}} {
		if ok, err := CalendarPassphraseFlagged(ctx, q, c.pass, c.id, 1); err != nil || ok != c.ok {
			t.Fatalf("flagged %s in %s: %v %v", c.id, c.pass, ok, err)
		}
	}
	for i, k := range []CalendarKey{{ID: "k1", PassphraseID: "p1", PrivateKey: "old", Flags: 1}, {ID: "k2", PassphraseID: "p1", PrivateKey: "primary", Flags: 3}, {ID: "k3", PassphraseID: "p2", PrivateKey: "other", Flags: 3}} {
		k.CalendarID = "c1"
		if err := AddCalendarKey(ctx, q, k, int64(i)); err != nil {
			t.Fatal(err)
		}
	}
	if keys, err := CalendarPrivateKeys(ctx, q, "c1", "p1"); err != nil || len(keys) != 2 || keys[0] != "primary" {
		t.Fatalf("keys: %v %v", keys, err)
	}
	if keys, err := CalendarPrivateKeys(ctx, q, "c2", "p1"); err != nil || len(keys) != 0 {
		t.Fatalf("keys of another calendar: %v %v", keys, err)
	}
	// Links.
	gone, cancel := context.WithCancel(ctx)
	cancel()
	for i, id := range []string{"l1", "l2"} {
		u := &CalendarLink{ID: id, CalendarID: "c1", AccessLevel: i, Salt: "s", Hash: "h", EncCacheKey: "k", CreateTime: int64(10 - i),
			PassphraseID: sql.NullString{String: "p1", Valid: i == 1}}
		if err := AddCalendarLink(gone, q, u); err != nil {
			t.Fatal(err)
		}
	}
	if list, err := CalendarLinks(ctx, q, "c1"); err != nil || len(list) != 2 || list[0].ID != "l2" || list[0].PassphraseID.String != "p1" {
		t.Fatalf("links: %+v %v", list, err)
	}
	if n, err := CountCalendarLinks(ctx, q, "c1"); err != nil || n != 2 {
		t.Fatalf("count: %d %v", n, err)
	}
	if _, err := GetCalendarLink(ctx, q, "c2", "l1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("link of another calendar: %v", err)
	}
	if id, err := CalendarLinkCalendar(ctx, q, "l1"); err != nil || id != "c1" {
		t.Fatalf("link calendar: %q %v", id, err)
	}
	if _, err := CalendarLinkCalendar(ctx, q, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown link: %v", err)
	}
	purpose := sql.NullString{String: "p", Valid: true}
	if err := SetCalendarLinkPurpose(ctx, q, "c2", "l1", purpose); err != nil {
		t.Fatal(err)
	}
	if u, _ := GetCalendarLink(ctx, q, "c1", "l1"); u.EncPurpose.Valid {
		t.Fatal("purpose set through another calendar")
	}
	if err := SetCalendarLinkPurpose(ctx, q, "c1", "l1", purpose); err != nil {
		t.Fatal(err)
	}
	if u, _ := GetCalendarLink(ctx, q, "c1", "l1"); u.EncPurpose != purpose {
		t.Fatalf("purpose: %+v", u.EncPurpose)
	}
	if err := DeleteCalendarLink(ctx, q, "c2", "l1"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteCalendarLink(ctx, q, "c1", "l1"); err != nil {
		t.Fatal(err)
	}
	if n, _ := CountCalendarLinks(ctx, q, "c1"); n != 1 {
		t.Fatalf("after delete: %d", n)
	}
	if err := DeleteCalendarLinks(ctx, q, "c1"); err != nil {
		t.Fatal(err)
	}
	if n, _ := CountCalendarLinks(ctx, q, "c1"); n != 0 {
		t.Fatalf("after delete all: %d", n)
	}
	// Holidays.
	o := HolidayOffer{Entry: "SA-ar", CalendarID: "h1", Passphrase: "pp", SessionKey: "sk"}
	if err := AddHolidayOffer(ctx, q, "u1", o, 1); err != nil {
		t.Fatal(err)
	}
	if offers, err := HolidayOffers(ctx, q, "u1"); err != nil || len(offers) != 1 || offers["SA-ar"] != o {
		t.Fatalf("offers: %+v %v", offers, err)
	}
	if offers, err := HolidayOffers(ctx, q, "u2"); err != nil || len(offers) != 0 {
		t.Fatalf("another user's offers: %+v %v", offers, err)
	}
	if got, err := HolidayOfferFor(ctx, q, "u1", "h1"); err != nil || got != o {
		t.Fatalf("offer: %+v %v", got, err)
	}
	if _, err := HolidayOfferFor(ctx, q, "u2", "h1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("offer made to another user: %v", err)
	}
	if err := AddCalendar(ctx, q, "h1", "u1", 2, 1); err != nil {
		t.Fatal(err)
	}
	if err := AddCalendarSubscription(ctx, q, "h1", "holiday:SA-ar", 0, 1); err != nil {
		t.Fatal(err)
	}
	if subs, err := OwnedSubscriptionURLs(ctx, q, "u1", 2); err != nil || len(subs) != 1 || subs["h1"] != "holiday:SA-ar" {
		t.Fatalf("subscriptions: %v %v", subs, err)
	}
	if subs, err := OwnedSubscriptionURLs(ctx, q, "u1", 0); err != nil || len(subs) != 0 {
		t.Fatalf("subscriptions of another type: %v %v", subs, err)
	}
	for _, c := range []struct {
		user string
		ok   bool
	}{{"u1", true}, {"u2", false}} {
		if ok, err := OwnsSubscriptionTo(ctx, q, c.user, "holiday:SA-ar"); err != nil || ok != c.ok {
			t.Fatalf("owns subscription %s: %v %v", c.user, ok, err)
		}
	}
	if err := DeleteHolidayOffer(ctx, q, "u2", "h1"); err != nil {
		t.Fatal(err)
	}
	if _, err := HolidayOfferFor(ctx, q, "u1", "h1"); err != nil {
		t.Fatal("deleted through another user")
	}
	if err := DeleteHolidayOffer(ctx, q, "u1", "h1"); err != nil {
		t.Fatal(err)
	}
	if _, err := HolidayOfferFor(ctx, q, "u1", "h1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after delete: %v", err)
	}
	if err := AddCalendarMember(ctx, q, CalendarMember{ID: "hm", CalendarID: "h1", UserID: "u1", AddressID: "a1", Email: "ann@x.org", Permissions: 127}, 1); err != nil {
		t.Fatal(err)
	}
	if err := AddQuietCalendarSettings(ctx, q, "hs", "hm", "h1", "[]", "[x]"); err != nil {
		t.Fatal(err)
	}
	if s, err := GetCalendarSettings(ctx, q, "hm"); err != nil || s.MakesUserBusy != 0 || s.FullDay != "[x]" {
		t.Fatalf("quiet settings: %+v %v", s, err)
	}
}
