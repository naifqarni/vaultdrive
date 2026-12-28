package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestCalendarHeldInvites(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, tenant_id) VALUES('u1','u1','','','',0,0,'t1')`,
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, tenant_id) VALUES('u2','u2','','','',0,0,'t2')`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a1','u1','ann@x.org',1)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('b1','u2','bob@x.org',1)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if err := AddCalendar(ctx, q, "c1", "u1", 0, 1); err != nil {
		t.Fatal(err)
	}
	if tenant, err := CalendarOwnerTenant(ctx, q, "c1", 64); err != nil || tenant != "" {
		t.Fatalf("no owner member: %q %v", tenant, err)
	}
	if _, err := CalendarMemberEmail(ctx, q, "c1", "u1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no member: %v", err)
	}
	if err := AddCalendarMember(ctx, q, CalendarMember{ID: "m1", CalendarID: "c1", UserID: "u1", AddressID: "a1", Email: "ann@x.org", Permissions: 127}, 1); err != nil {
		t.Fatal(err)
	}
	if tenant, err := CalendarOwnerTenant(ctx, q, "c1", 64); err != nil || tenant != "t1" {
		t.Fatalf("owner tenant: %q %v", tenant, err)
	}
	if email, err := CalendarMemberEmail(ctx, q, "c1", "u1"); err != nil || email != "ann@x.org" {
		t.Fatalf("member email: %q %v", email, err)
	}
	if email, err := AddressEmail(ctx, q, "b1"); err != nil || email != "bob@x.org" {
		t.Fatalf("address: %q %v", email, err)
	}
	if _, err := AddressEmail(ctx, q, "zz"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown address: %v", err)
	}
	if err := AddAttendee(ctx, q, "s1", 0, "tok", 0, sql.NullString{}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		shared, tok string
		ok          bool
	}{{"s1", "tok", true}, {"s1", "other", false}, {"s2", "tok", false}} {
		if ok, err := HasAttendeeToken(ctx, q, c.shared, c.tok); err != nil || ok != c.ok {
			t.Fatalf("token %s in %s: %v %v", c.tok, c.shared, ok, err)
		}
	}
	// Holding.
	if ok, err := HeldInviteExists(ctx, q, "s1", "u2"); err != nil || ok {
		t.Fatalf("none held: %v %v", ok, err)
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	for i, h := range []HeldInvite{
		{ID: "h1", SharedEventID: "s1", InviteeUserID: "u2", AddressID: "b1", SenderID: "u1", KeyPacket: "k1", Created: 2, Expires: 100},
		{ID: "h2", SharedEventID: "s2", InviteeUserID: "u2", AddressID: "b1", SenderID: "u1", KeyPacket: "k2", Created: 1, Expires: 10},
		{ID: "h3", SharedEventID: "s3", InviteeUserID: "u1", AddressID: "a1", SenderID: "u2", KeyPacket: "k3", Created: 3, Expires: 100},
	} {
		if err := AddHeldInvite(gone, q, &h); err != nil {
			t.Fatal(i, err)
		}
	}
	if ok, err := HeldInviteExists(ctx, q, "s1", "u2"); err != nil || !ok {
		t.Fatalf("held: %v %v", ok, err)
	}
	if fi, bs, p, err := HeldInviteCounts(ctx, q, "u2", "u1", 50); err != nil || fi != 1 || bs != 1 || p != 1 {
		t.Fatalf("counts at 50: %d %d %d %v", fi, bs, p, err)
	}
	if fi, bs, p, err := HeldInviteCounts(ctx, q, "u2", "u1", 5); err != nil || fi != 2 || bs != 2 || p != 2 {
		t.Fatalf("counts at 5: %d %d %d %v", fi, bs, p, err)
	}
	if err := RefreshHeldInvite(ctx, q, "s1", "u2", "b1", "k9", "u1", 200); err != nil {
		t.Fatal(err)
	}
	if err := SetSharedOrganizer(ctx, q, "s1", "e1", "c1"); err != nil {
		t.Fatal(err)
	}
	list, err := UserHeldInvites(ctx, q, "u2")
	if err != nil || len(list) != 2 || list[0].ID != "h2" || list[0].OrganizerEventID != "" {
		t.Fatalf("held for u2: %+v %v", list, err)
	}
	if h := list[1]; h.KeyPacket != "k9" || h.Expires != 200 || h.OrganizerEventID != "e1" || h.OrganizerCalendarID != "c1" || h.SharedEventID != "s1" {
		t.Fatalf("refreshed: %+v", h)
	}
	if err := PruneHeldInvites(ctx, q, 10); err != nil {
		t.Fatal(err)
	}
	if list, _ := UserHeldInvites(ctx, q, "u2"); len(list) != 1 || list[0].ID != "h1" {
		t.Fatalf("after prune: %+v", list)
	}
	if err := DeleteUserHeldInvites(ctx, q, "u2"); err != nil {
		t.Fatal(err)
	}
	if list, _ := UserHeldInvites(ctx, q, "u2"); len(list) != 0 {
		t.Fatalf("after delete: %+v", list)
	}
	if list, _ := UserHeldInvites(ctx, q, "u1"); len(list) != 1 {
		t.Fatalf("another user's: %+v", list)
	}
}
