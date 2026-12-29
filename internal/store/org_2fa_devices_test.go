package store

import (
	"context"
	"errors"
	"testing"
)

func TestOrgTwoFactorResetAndDeviceApproval(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO organizations(id, created) VALUES('o1',0)`,
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, tenant_id, sso) VALUES
			('u1','u1','','','',0,0,'o1',1), ('u2','u2','','','',0,0,'o1',0)`,
		`INSERT INTO org_members(id, org_id, user_id, role, private, state, owner, created) VALUES('m1','o1','u1',2,1,1,1,0)`,
		`INSERT INTO session_info(uid, scope_until) VALUES('s1', 42)`,
		`INSERT INTO auth_devices(id, user_id, state, name, token_hash, created, last_activity) VALUES('d1','u1',3,'n','h1',0,0), ('d2','u2',3,'n','h2',0,0), ('d3','u1',1,'n','h3',0,0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if role, owner, err := MemberRoleOwner(ctx, q, "m1", "o1"); err != nil || role != 2 || !owner {
		t.Fatalf("role: %d %v %v", role, owner, err)
	}
	if _, _, err := MemberRoleOwner(ctx, q, "m1", "o2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other org: %v", err)
	}
	if sso, err := UserSignsInBySSO(ctx, q, "u1"); err != nil || !sso {
		t.Fatalf("sso: %v %v", sso, err)
	}
	if _, err := UserSignsInBySSO(ctx, q, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no user: %v", err)
	}
	if until, err := SessionScopeUntil(ctx, q, "s1"); err != nil || until != 42 {
		t.Fatalf("scope: %d %v", until, err)
	}
	if _, err := SessionScopeUntil(ctx, q, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no session: %v", err)
	}
	if on, found, err := AdminDeviceApproval(ctx, q, "o1"); err != nil || !on || !found {
		t.Fatalf("approval default: %v %v %v", on, found, err)
	}
	if _, found, err := AdminDeviceApproval(ctx, q, "nope"); err != nil || found {
		t.Fatalf("no org: %v %v", found, err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := SetAdminDeviceApproval(cctx, q, "o1", false); err != nil {
		t.Fatal(err)
	}
	if on, _, err := AdminDeviceApproval(ctx, q, "o1"); err != nil || on {
		t.Fatalf("approval off: %v %v", on, err)
	}
	if err := ReturnDeviceRequests(cctx, q, "o1", 3, 2); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]int{"d1": 2, "d2": 3, "d3": 1} {
		var state int
		if err := q.QueryRowContext(ctx, `SELECT state FROM auth_devices WHERE id=?`, id).Scan(&state); err != nil || state != want {
			t.Fatalf("%s: state %d (want %d) %v", id, state, want, err)
		}
	}
}
