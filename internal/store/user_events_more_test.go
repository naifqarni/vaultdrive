package store

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func TestUserEventsAndSnapshots(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0), ('u2','u2','','','',0,0), ('u3','u3','','','',0,0)`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified) VALUES('v1','u1','s0',1,0,0)`,
		`INSERT INTO links(id, volume_id, parent_id, type, state, name, node_key, node_passphrase, node_passphrase_sig, created, modified)
			VALUES('root','v1',NULL,1,1,'r','k','p','s',1,1), ('f','v1','root',1,1,'f','k','p','s',1,1)`,
		`INSERT INTO shares(id, volume_id, link_id, type, creator, address_id, address_key_id, key, passphrase, passphrase_sig, created)
			VALUES('s0','v1','root',1,'a@x','a1','k1','k','p','s',0), ('s1','v1','f',2,'a@x','a1','k1','k','p','s',0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO members(id, share_id, user_id, address_id, email, inviter_email, permissions, key_packet, key_packet_sig, session_key_sig, created)
		VALUES('m0','s0','u1','a1','e','i',22,'k','k','k',0), ('m1','s1','u2','a1','e','i',6,'k','k','k',0), ('m2','s1','u3','a1','e','i',22,'k','k','k',0)`); err != nil {
		t.Fatal(err)
	}
	if id, err := NewestUserEventOf(ctx, q, "u1"); err != nil || id != 0 {
		t.Fatalf("no events = %d, %v", id, err)
	}
	if ev, err := UserEventsAfter(ctx, q, "u1", 0, 10); err != nil || ev == nil || len(ev) != 0 {
		t.Fatalf("no events = %#v, %v", ev, err)
	}
	if _, err := GetUserSnapshot(ctx, q, "u1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no snapshot: %v", err)
	}

	members := func(sel ShareSelect) []string {
		t.Helper()
		got, err := MembersOfShares(ctx, q, sel)
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(got)
		return got
	}
	for _, c := range []struct {
		sel  ShareSelect
		want []string
	}{
		{ShareSelect{}, []string{}}, // never every share
		{ShareSelect{VolumeID: "v1"}, []string{"u1", "u2", "u3"}},
		{ShareSelect{VolumeID: "v1", NotRoot: true}, []string{"u2", "u3"}},
		{ShareSelect{VolumeID: "v1", LinkID: "root", NotRoot: true}, []string{}},
		{ShareSelect{ShareID: "s1", Permissions: 22}, []string{"u3"}},
		{ShareSelect{ShareID: "s1", MemberID: "m1"}, []string{"u2"}},
		{ShareSelect{ShareID: "s0", MemberID: "m1"}, []string{}},
	} {
		if got := members(c.sel); !slices.Equal(got, c.want) {
			t.Errorf("%+v = %v, want %v", c.sel, got, c.want)
		}
	}
	if inv, err := InviteesOfShares(ctx, q, ShareSelect{VolumeID: "v1"}); err != nil || inv == nil || len(inv) != 0 {
		t.Fatalf("no invitees = %#v, %v", inv, err)
	}

	// Writes go through even when the request has ended.
	gone, cancel := context.WithCancel(ctx)
	cancel()
	for _, k := range []int{3, 4, 5} {
		if err := AddUserEvent(gone, q, "u1", k, "t", 1); err != nil {
			t.Fatal(err)
		}
	}
	ev, err := UserEventsAfter(ctx, q, "u1", 0, 2)
	if err != nil || len(ev) != 2 || ev[0].Kind != 3 || ev[1].Kind != 4 || ev[0].Target != "t" {
		t.Fatalf("events = %#v, %v", ev, err)
	}
	if id, err := NewestUserEventOf(ctx, q, "u1"); err != nil || id <= ev[1].ID {
		t.Fatalf("newest = %d, %v", id, err)
	}
	if id, _ := NewestUserEventOf(ctx, q, "u2"); id != 0 {
		t.Fatalf("another user's newest = %d", id)
	}
	a := UserSnapshot{User: "h", Settings: "s", Addresses: "{}"}
	if err := AddUserSnapshot(gone, q, "u1", a); err != nil {
		t.Fatal(err)
	}
	b := UserSnapshot{User: "h2", Settings: "s2", Addresses: `{"x":"y"}`}
	if err := SetUserSnapshot(gone, q, "u1", b); err != nil {
		t.Fatal(err)
	}
	if got, err := GetUserSnapshot(ctx, q, "u1"); err != nil || got != b {
		t.Fatalf("snapshot = %#v, %v", got, err)
	}
}
