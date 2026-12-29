package store

import (
	"context"
	"errors"
	"testing"
)

func TestOrgMemberInvite(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	for _, s := range []string{
		`INSERT INTO organizations(id, name, created) VALUES('o1','Acme',0)`,
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, sso) VALUES('u9','sso@x.test','','','',0,0,1)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	// Writes go through even when the request has gone away.
	if err := AddSignupUser(cctx, q, SignupUser{ID: "u1", Name: "member-m1", DisplayName: "Ann", Salt: []byte("s"), Verifier: []byte("v"), Created: 1}); err != nil {
		t.Fatal(err)
	}
	if err := AddInvitedMember(cctx, q, InvitedMember{ID: "m1", OrgID: "o1", UserID: "u1", Role: 1, MaxVPN: 2, Created: 1}); err != nil {
		t.Fatal(err)
	}
	var state, owner, private, tmp int
	var vpn int64
	if err := q.QueryRowContext(ctx, `SELECT state, owner, private, temporary_password, max_vpn FROM org_members WHERE id='m1'`).Scan(&state, &owner, &private, &tmp, &vpn); err != nil ||
		state != 1 || owner != 0 || private != 0 || tmp != 0 || vpn != 2 {
		t.Fatalf("member: %d %d %d %d %d %v", state, owner, private, tmp, vpn, err)
	}
	if err := AddInvitedAddress(cctx, q, "a1", "u1", "ann@x.test", true); err != nil {
		t.Fatal(err)
	}
	var unvouched int
	if err := q.QueryRowContext(ctx, `SELECT unvouched FROM addresses WHERE id='a1'`).Scan(&unvouched); err != nil || unvouched != 1 {
		t.Fatalf("unvouched: %d %v", unvouched, err)
	}
	if err := AddInvitationRequest(cctx, q, InvitationRequest{MemberID: "m1", State: 0, AdminEmail: "admin@x.test", InvitationEmail: "ann@x.test", Created: 1}); err != nil {
		t.Fatal(err)
	}
	var dataNull, sigNull bool
	if err := q.QueryRowContext(ctx, `SELECT invitation_data IS NULL, invitation_signature IS NULL FROM org_unprivatizations WHERE member_id='m1'`).Scan(&dataNull, &sigNull); err != nil || !dataNull || !sigNull {
		t.Fatalf("empty data and signature are NULL: %v %v %v", dataNull, sigNull, err)
	}
	if p, found, err := RequestPrivateIntent(ctx, q, "m1"); err != nil || !found || p {
		t.Fatalf("intent: %v %v %v", p, found, err)
	}
	if _, found, err := RequestPrivateIntent(ctx, q, "nobody"); err != nil || found {
		t.Fatalf("no request: %v %v", found, err)
	}

	// Join links.
	if ok, err := HasJoinToken(ctx, q, "m1"); err != nil || ok {
		t.Fatalf("no link yet: %v %v", ok, err)
	}
	if err := HoldJoinToken(cctx, q, "m1", "u1", "held", 100); err != nil {
		t.Fatal(err)
	}
	if err := HoldJoinToken(ctx, q, "m1", "u1", "held2", 100); !IsUniqueViolation(err) {
		t.Fatalf("held twice: %v", err)
	}
	if err := SetJoinToken(cctx, q, "m1", "u1", "h1", 200, 50); err != nil {
		t.Fatal(err)
	}
	if ok, err := HasJoinToken(ctx, q, "m1"); err != nil || !ok {
		t.Fatalf("link: %v %v", ok, err)
	}
	if _, _, err := JoinTokenUser(ctx, q, "held"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("replaced link: %v", err)
	}
	if u, exp, err := JoinTokenUser(ctx, q, "h1"); err != nil || u != "u1" || exp != 200 {
		t.Fatalf("link user: %q %d %v", u, exp, err)
	}
	if m, o, err := JoiningMember(ctx, q, "u1"); err != nil || m != "m1" || o != "o1" {
		t.Fatalf("joining: %q %q %v", m, o, err)
	}
	if _, _, err := JoiningMember(ctx, q, "u9"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("not joining: %v", err)
	}

	// The organization's copy of the key.
	if n, err := StoreOrgKeyCopy(cctx, q, "m1", 2, `["k"]`, "tok"); err != nil || n != 1 {
		t.Fatalf("copy: %d %v", n, err)
	}
	if n, err := StoreOrgKeyCopy(ctx, q, "nobody", 2, `[]`, ""); err != nil || n != 0 {
		t.Fatalf("no request: %d %v", n, err)
	}
	if err := MakeMemberPrivate(cctx, q, "m1"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteJoinTokens(cctx, q, "m1"); err != nil {
		t.Fatal(err)
	}
	if ok, _ := HasJoinToken(ctx, q, "m1"); ok {
		t.Fatal("links ended")
	}
	if err := q.QueryRowContext(ctx, `SELECT private FROM org_members WHERE id='m1'`).Scan(&private); err != nil || private != 1 {
		t.Fatalf("private: %d %v", private, err)
	}

	// A single sign-on member waiting for the copy of their key.
	for _, s := range []string{
		`INSERT INTO org_members(id, org_id, user_id, role, private, created) VALUES('m9','o1','u9',1,0,0)`,
		`INSERT INTO org_unprivatizations(member_id, state, admin_email, invitation_email, private_intent, created) VALUES('m9',0,'','',0,0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	if m, o, err := PendingSSOJoin(ctx, q, "u9", 0); err != nil || m != "m9" || o != "o1" {
		t.Fatalf("sso: %q %q %v", m, o, err)
	}
	if _, _, err := PendingSSOJoin(ctx, q, "u9", 2); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other state: %v", err)
	}
	if _, _, err := PendingSSOJoin(ctx, q, "u1", 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("not sso: %v", err)
	}
}
