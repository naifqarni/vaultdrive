package store

import (
	"context"
	"errors"
	"testing"
)

func TestOperatorOrgCreate(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := AddSignupUser(ctx, q, SignupUser{ID: "u1", Name: "Ann@X.test", DisplayName: "Ann", Salt: []byte{}, Verifier: []byte{}}); err != nil {
		t.Fatal(err)
	}
	if err := AddSignupUser(ctx, q, SignupUser{ID: "u2", Name: "bob", DisplayName: "Bob", Salt: []byte{}, Verifier: []byte{}}); err != nil {
		t.Fatal(err)
	}
	if err := AddFirstAddress(ctx, q, "a2", "u2", "Bob@X.test"); err != nil {
		t.Fatal(err)
	}
	for email, want := range map[string]bool{"ann@x.test": true, "bob@x.test": true, "carol@x.test": false} {
		if got, err := LoginOrAddressTakenFold(ctx, q, email); err != nil || got != want {
			t.Fatalf("%s: %v %v", email, got, err)
		}
	}
	// Writes go through even when the request has gone away.
	if err := AddOrganization(cctx, q, "o1", "Acme Corp", 5, 1000, 10); err != nil {
		t.Fatal(err)
	}
	if ok, err := OrgNameTakenFold(ctx, q, "acme corp"); err != nil || !ok {
		t.Fatalf("org name: %v %v", ok, err)
	}
	if ok, err := OrgNameTakenFold(ctx, q, "beta"); err != nil || ok {
		t.Fatalf("free org name: %v %v", ok, err)
	}
	if err := AddOrgOwner(cctx, q, "m1", "o1", "u1", 2, 3, 5); err != nil {
		t.Fatal(err)
	}
	var private, state, owner int
	var vpn int64
	if err := q.QueryRowContext(ctx, `SELECT private, state, owner, max_vpn FROM org_members WHERE id='m1'`).Scan(&private, &state, &owner, &vpn); err != nil ||
		private != 1 || state != 1 || owner != 1 || vpn != 3 {
		t.Fatalf("owner: %d %d %d %d %v", private, state, owner, vpn, err)
	}
	if _, err := PendingAdminInvite(ctx, q, "o1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no invitation yet: %v", err)
	}
	if err := AddOwnerInvitation(cctx, q, "m1", 0, "ann@x.test", 5); err != nil {
		t.Fatal(err)
	}
	if err := HoldJoinToken(ctx, q, "m1", "u1", "held", 99); err != nil {
		t.Fatal(err)
	}
	inv, err := PendingAdminInvite(ctx, q, "o1")
	if err != nil || inv != (AdminInvite{OrgName: "Acme Corp", MemberID: "m1", UserID: "u1", Email: "ann@x.test", SentAt: 0}) {
		t.Fatalf("invitation: %+v %v", inv, err)
	}
	if ok, err := ResendJoinToken(cctx, q, "m1", "h1", 200, 50, 0); err != nil || !ok {
		t.Fatalf("first send: %v %v", ok, err)
	}
	// A second send that read the same state loses.
	if ok, err := ResendJoinToken(ctx, q, "m1", "h2", 200, 51, 0); err != nil || ok {
		t.Fatalf("lost race: %v %v", ok, err)
	}
	if u, exp, err := JoinTokenUser(ctx, q, "h1"); err != nil || u != "u1" || exp != 200 {
		t.Fatalf("link: %q %d %v", u, exp, err)
	}
	if err := SetOrgDomain(ctx, q, "o1", "acme.test", 1); err != nil {
		t.Fatal(err)
	}
	if all, err := AllOrgDomains(ctx, q); err != nil || len(all) != 1 || all[0] != "acme.test" {
		t.Fatalf("domains: %v %v", all, err)
	}
}
