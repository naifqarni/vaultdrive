package store

import (
	"context"
	"errors"
	"testing"
)

func TestCalendarSharing(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, tenant_id) VALUES('u1','u1','','','',0,0,'t1')`,
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, tenant_id) VALUES('u2','u2','','','',0,0,'t2')`,
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, tenant_id, guest_of) VALUES('u3','u3','','','',0,0,'t2','t2')`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a1','u1','ann@x.org',1)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('b1','u2','bob@x.org',1)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('g1','u3','guy@x.org',1)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	const owner, lost, pending, accepted = 64, 2, 0, 1
	for _, c := range []string{"c1", "c2"} {
		if err := AddCalendar(ctx, q, c, "u1", 0, 1); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, _, err := CalendarOwnerLook(ctx, q, "c1", owner); !errors.Is(err, ErrNotFound) {
		t.Fatalf("look of no member: %v", err)
	}
	for _, m := range []CalendarMember{
		{ID: "m1", CalendarID: "c1", UserID: "u1", AddressID: "a1", Email: "ann@x.org", Permissions: 127, Name: "Team", Description: "d", Color: "#fff"},
		{ID: "m2", CalendarID: "c1", UserID: "u2", AddressID: "b1", Email: "bob@x.org", Permissions: 3, Name: "Mine"},
		{ID: "m3", CalendarID: "c1", UserID: "u3", AddressID: "g1", Email: "guy@x.org", Permissions: 3},
	} {
		if err := AddCalendarMember(ctx, q, m, 1); err != nil {
			t.Fatal(err)
		}
	}
	if n, d, c, err := CalendarOwnerLook(ctx, q, "c1", owner); err != nil || n != "Team" || d != "d" || c != "#fff" {
		t.Fatalf("look: %q %q %q %v", n, d, c, err)
	}
	if m, err := CalendarMemberAtAddress(ctx, q, "c1", "b1"); err != nil || m.ID != "m2" {
		t.Fatalf("at address: %+v %v", m, err)
	}
	if _, err := CalendarMemberAtAddress(ctx, q, "c2", "b1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("at address of another calendar: %v", err)
	}
	// Passphrases.
	if err := AddCalendarPassphrase(ctx, q, "p1", "c1", 1, 1); err != nil {
		t.Fatal(err)
	}
	if ok, err := CalendarPassphraseExists(ctx, q, "p1"); err != nil || !ok {
		t.Fatalf("exists: %v %v", ok, err)
	}
	if ok, err := CalendarPassphraseExists(ctx, q, "p9"); err != nil || ok {
		t.Fatalf("exists p9: %v %v", ok, err)
	}
	if _, _, err := CurrentMemberPassphrase(ctx, q, "c1", "m1", 2); !errors.Is(err, ErrNotFound) {
		t.Fatalf("not set up: %v", err)
	}
	if err := AddCalendarKey(ctx, q, CalendarKey{ID: "k1", CalendarID: "c1", PassphraseID: "p1", PrivateKey: "k", Flags: 3}, 1); err != nil {
		t.Fatal(err)
	}
	if err := AddMemberPassphrase(ctx, q, "p1", "m1", "armored-1", "sig"); err != nil {
		t.Fatal(err)
	}
	if id, a, err := CurrentMemberPassphrase(ctx, q, "c1", "m1", 2); err != nil || id != "p1" || a != "armored-1" {
		t.Fatalf("current: %q %q %v", id, a, err)
	}
	if _, _, err := CurrentMemberPassphrase(ctx, q, "c1", "m2", 2); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another member's copy: %v", err)
	}
	// Invitations.
	gone, cancel := context.WithCancel(ctx)
	cancel()
	inv := func(id, cal, user, addr string, status int, exp int64) *CalendarInvitation {
		return &CalendarInvitation{ID: id, CalendarID: cal, InviterMemberID: "m1", InviterAddressID: "a1", InviterEmail: "ann@x.org",
			InviteeEmail: addr + "@x.org", InviteeUserID: user, InviteeAddressID: addr, Permissions: 3, PassphraseID: "p1",
			Passphrase: "pp", Signature: "s", Status: status, CreateTime: exp - 100, ExpirationTime: exp}
	}
	for _, v := range []*CalendarInvitation{
		inv("i1", "c1", "u2", "b1", pending, 200), inv("i2", "c1", "u2", "b1", pending, 50), inv("i3", "c2", "u2", "b1", accepted, 300),
	} {
		if err := AddCalendarInvitation(gone, q, v); err != nil {
			t.Fatal(err)
		}
	}
	got, err := GetCalendarInvitation(ctx, q, "c1", "i1")
	if err != nil || got.CalendarName != "Team" || got.CalendarColor != "#fff" || got.InviteeAddressID != "b1" || got.ExpirationTime != 200 {
		t.Fatalf("get: %+v %v", got, err)
	}
	if _, err := GetCalendarInvitation(ctx, q, "c2", "i1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("invitation of another calendar: %v", err)
	}
	ids := func(list []*CalendarInvitation, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		s := ""
		for _, v := range list {
			s += v.ID + " "
		}
		return s
	}
	for name, c := range map[string]struct {
		got, want string
	}{
		"passphrase": {ids(PassphraseInvitations(ctx, q, "p1")), "i2 i1 i3 "},
		"user":       {ids(UserInvitations(ctx, q, "u2", pending)), "i2 i1 "},
		"calendar":   {ids(CalendarInvitations(ctx, q, "c2")), "i3 "},
		"address":    {ids(AddressInvitations(ctx, q, "c1", "b1", "u2", pending)), "i2 i1 "},
		"not theirs": {ids(AddressInvitations(ctx, q, "c1", "b1", "u1", pending)), ""},
	} {
		if c.got != c.want {
			t.Fatalf("%s: %q, want %q", name, c.got, c.want)
		}
	}
	// Seats: m2 and m3 (not owners), and i1 (pending, not expired at 100).
	if n, err := CalendarSeatsTaken(ctx, q, "c1", owner, pending, 100); err != nil || n != 3 {
		t.Fatalf("seats: %d %v", n, err)
	}
	if n, err := UserCalendarAccess(ctx, q, "c1", "u2", lost, pending, 100); err != nil || n != 2 {
		t.Fatalf("access: %d %v", n, err)
	}
	if err := SetCalendarMemberFlags(ctx, q, "m2", lost); err != nil {
		t.Fatal(err)
	}
	if n, err := UserCalendarAccess(ctx, q, "c1", "u2", lost, pending, 300); err != nil || n != 0 {
		t.Fatalf("access after loss and expiry: %d %v", n, err)
	}
	if err := SetInvitationPermissions(ctx, q, "i1", 7); err != nil {
		t.Fatal(err)
	}
	if err := SetInvitationStatus(ctx, q, "i2", 2); err != nil {
		t.Fatal(err)
	}
	if v, _ := GetCalendarInvitation(ctx, q, "c1", "i1"); v.Permissions != 7 {
		t.Fatalf("permissions: %+v", v)
	}
	if v, _ := GetCalendarInvitation(ctx, q, "c1", "i2"); v.Status != 2 {
		t.Fatalf("status: %+v", v)
	}
	if err := DeleteCalendarInvitation(ctx, q, "c2", "i1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete through another calendar: %v", err)
	}
	if err := DeleteCalendarInvitation(ctx, q, "c1", "i1"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteAddressInvitations(ctx, q, "c1", "b1"); err != nil {
		t.Fatal(err)
	}
	if got := ids(CalendarInvitations(ctx, q, "c1")); got != "" {
		t.Fatalf("after address delete: %q", got)
	}
	if err := SetCalendarMemberPermissions(gone, q, "m2", 5); err != nil {
		t.Fatal(err)
	}
	if m, _ := CalendarMemberIn(ctx, q, "c1", "m2"); m.Permissions != 5 {
		t.Fatalf("member permissions: %+v", m)
	}
	// Across organizations: t2's non-guest members and pending invitations
	// of t1's calendars.
	if err := AddCalendarInvitation(ctx, q, inv("i4", "c1", "u2", "b1", pending, 900)); err != nil {
		t.Fatal(err)
	}
	if err := AddCalendarInvitation(ctx, q, inv("i5", "c1", "u3", "g1", pending, 900)); err != nil {
		t.Fatal(err)
	}
	across, err := CalendarMembersAcross(ctx, q, "t1", "t2", owner)
	if err != nil || len(across) != 1 || across[0].ID != "m2" {
		t.Fatalf("across: %+v %v", across, err)
	}
	if list, err := CalendarMembersAcross(ctx, q, "t2", "t1", owner); err != nil || len(list) != 0 {
		t.Fatalf("across, the other way: %+v %v", list, err)
	}
	if n, err := DeleteInvitationsAcross(ctx, q, "t1", "t2", owner, pending); err != nil || n != 1 {
		t.Fatalf("invitations across: %d %v", n, err)
	}
	if got := ids(CalendarInvitations(ctx, q, "c1")); got != "i5 " {
		t.Fatalf("the guest's invitation stays: %q", got)
	}
	// Removing a member.
	if err := AddMemberPassphrase(ctx, q, "p1", "m2", "armored-2", "sig"); err != nil {
		t.Fatal(err)
	}
	if err := AddCalendarSettings(ctx, q, "s2", "m2", "c1", "[]", "[]"); err != nil {
		t.Fatal(err)
	}
	if err := AddCalendarInvitation(ctx, q, inv("i6", "c1", "u2", "b1", accepted, 900)); err != nil {
		t.Fatal(err)
	}
	if err := DeleteSharedCalendarMember(ctx, q, across[0], accepted); err != nil {
		t.Fatal(err)
	}
	if _, err := CalendarMemberIn(ctx, q, "c1", "m2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("member left: %v", err)
	}
	if _, _, err := MemberPassphrase(ctx, q, "p1", "m2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("passphrase copy left: %v", err)
	}
	if _, err := GetCalendarSettings(ctx, q, "m2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("settings left: %v", err)
	}
	if got := ids(CalendarInvitations(ctx, q, "c1")); got != "i5 " {
		t.Fatalf("accepted invitation left: %q", got)
	}
	if err := DeleteCalendarInvitations(ctx, q, "c1"); err != nil {
		t.Fatal(err)
	}
	if got := ids(CalendarInvitations(ctx, q, "c1")); got != "" {
		t.Fatalf("after delete all: %q", got)
	}
}
