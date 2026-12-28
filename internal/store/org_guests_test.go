package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestOrgGuests(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO organizations(id, created) VALUES('o1',0)`,
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, tenant_id) VALUES('u1','alice','s','v','',0,0,'o1')`,
		`INSERT INTO addresses(id, user_id, email, ord, unvouched) VALUES('a1','u1','Alice@x',1,1)`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified, tenant_id) VALUES('v1','u1','s1',1,0,0,'o1')`,
		`INSERT INTO shares(id, volume_id, type, link_id, creator, address_id, address_key_id, key, passphrase, passphrase_sig, created) VALUES
			('s1','v1',1,'l','c','a','k','k','p','p',0)`,
		`INSERT INTO external_invitations(id, share_id, inviter_email, invitee_email, permissions, signature, created) VALUES('e1','s1','i','bob@y',4,'s',5)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if g, err := GuestHost(ctx, q, "nobody"); err != nil || g != "" {
		t.Fatalf("no user: %q %v", g, err)
	}
	if tn, err := TenantsInvitingEmail(ctx, q, "BOB@y"); err != nil || len(tn) != 1 || tn[0] != "o1" {
		t.Fatalf("inviting: %v %v", tn, err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	g := NewGuest{ID: "g1", Login: "guest:o1:bob@y", DisplayName: "bob", OrgID: "o1", Salt: []byte("gs"), Verifier: []byte("gv"), Created: 7}
	if err := CreateGuest(cctx, q, g, "ga1"); err != nil {
		t.Fatal(err)
	}
	if h, err := GuestHost(ctx, q, "g1"); err != nil || h != "o1" {
		t.Fatalf("host: %q %v", h, err)
	}
	if ok, err := OwnsAddress(ctx, q, "g1", "BOB@y"); err != nil || !ok {
		t.Fatalf("guest owns its address as named: %v %v", ok, err)
	}
	if ok, _ := OwnsAddress(ctx, q, "u1", "bob@y"); ok {
		t.Fatal("someone else's address")
	}
	if u, a, err := AddressByExactEmail(ctx, q, "guest:o1:bob@y"); err != nil || u != "g1" || a != "ga1" {
		t.Fatalf("exact: %s %s %v", u, a, err)
	}
	if _, _, err := AddressByExactEmail(ctx, q, "guest:o2:bob@y"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another organization's guest: %v", err)
	}
	if u, _, unv, err := AddressByEmail(ctx, q, "alice@X"); err != nil || u != "u1" || !unv {
		t.Fatalf("by email: %s %v %v", u, unv, err)
	}
	if ok, err := IsOrgGuest(ctx, q, "g1", "o1"); err != nil || !ok {
		t.Fatalf("guest of o1: %v %v", ok, err)
	}
	if ok, _ := IsOrgGuest(ctx, q, "u1", "o1"); ok {
		t.Fatal("u1 is no guest")
	}
	if ids, err := GuestsWithEmail(ctx, q, "Bob@y"); err != nil || len(ids) != 1 || ids[0] != "g1" {
		t.Fatalf("guests with email: %v %v", ids, err)
	}
	l, err := LoginByNameOrEmail(ctx, q, "Alice@x")
	if err != nil || l.ID != "u1" || string(l.Salt) != "s" || string(l.Verifier) != "v" {
		t.Fatalf("login by email: %+v %v", l, err)
	}
	if _, err := LoginByNameOrEmail(ctx, q, "nobody"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("no login: %v", err)
	}
	if l, err := LoginGuestByEmail(ctx, q, "g1", "BOB@y"); err != nil || l.ID != "g1" {
		t.Fatalf("guest login: %+v %v", l, err)
	}
	if _, err := LoginGuestByEmail(ctx, q, "u1", "alice@x"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("not a guest: %v", err)
	}
	if l, err := LoginByName(ctx, q, "guest:o1:bob@y"); err != nil || l.ID != "g1" {
		t.Fatalf("by name: %+v %v", l, err)
	}
	if l, err := LoginByID(ctx, q, "g1"); err != nil || string(l.Verifier) != "gv" {
		t.Fatalf("by id: %+v %v", l, err)
	}
	gs, err := OrgGuests(ctx, q, "o1")
	if err != nil || len(gs) != 1 || gs[0].ID != "g1" || gs[0].Keys != 0 {
		t.Fatalf("guests: %+v %v", gs, err)
	}
	if u, err := GuestLoginUser(ctx, q, "nope"); err != nil || u != "" {
		t.Fatalf("no session: %q %v", u, err)
	}
	if err := SetGuestLoginUser(cctx, q, "nope", "g1"); err != nil {
		t.Fatal(err)
	}
	if ok, err := GuestInvitation(ctx, q, "i", "s1"); err != nil || ok {
		t.Fatalf("invitation: %v %v", ok, err)
	}
	if ok, err := GuestMember(ctx, q, "m", "s1"); err != nil || ok {
		t.Fatalf("member: %v %v", ok, err)
	}
}
