package store

import (
	"context"
	"errors"
	"testing"
)

func TestOrgNetworks(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO organizations(id, created) VALUES('o1',0)`,
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, tenant_id) VALUES('u1','alice','','','',0,0,'o1'), ('u2','bob','','','',0,0,'o1')`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a1','u1','a1@x',2), ('a0','u1','a0@x',1), ('b1','u2','b@x',1)`,
		`INSERT INTO org_members(id, org_id, user_id, role, private, state, owner, created) VALUES('m1','o1','u1',2,1,1,0,0), ('m2','o1','u2',1,1,1,0,0)`,
		`INSERT INTO sessions(uid, user_id, access_hash, refresh_hash, access_expires, created) VALUES('s1','u1','a','r',0,0), ('s2','u2','a2','r2',0,0)`,
		`INSERT INTO session_info(uid, parent_uid) VALUES('s2','s1')`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if _, found, err := GetNetworkPolicy(ctx, q, "o1"); err != nil || found {
		t.Fatalf("none yet: %v %v", found, err)
	}
	if err := DisableNetworkPolicy(ctx, q, "o1", 1, "op"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("disable without a list: %v", err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := PutNetworkPolicy(cctx, q, "o1", 1, 0, `[{"CIDR":"10.0.0.0/8"}]`, 5, "u1"); err != nil {
		t.Fatal(err)
	}
	if err := PutNetworkPolicy(cctx, q, "o1", 1, 1, `[{"CIDR":"10.0.0.0/8"}]`, 6, "u1"); err != nil {
		t.Fatal(err)
	}
	p, found, err := GetNetworkPolicy(ctx, q, "o1")
	if err != nil || !found || p.Enabled != 1 || p.IncludeGuests != 1 || p.Updated != 6 {
		t.Fatalf("policy: %+v %v %v", p, found, err)
	}
	if err := DisableNetworkPolicy(cctx, q, "o1", 7, "op"); err != nil {
		t.Fatal(err)
	}
	if err := DisableNetworkPolicy(cctx, q, "o1", 8, "op"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("off twice: %v", err)
	}
	if u, tn, err := SessionAccount(ctx, q, "s1"); err != nil || u != "u1" || tn != "o1" {
		t.Fatalf("session account: %s %s %v", u, tn, err)
	}
	if _, _, err := SessionAccount(ctx, q, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no session: %v", err)
	}
	if u, err := SessionUser(ctx, q, "nope"); err != nil || u != "" {
		t.Fatalf("no session user: %q %v", u, err)
	}
	if u, err := ParentSessionUser(ctx, q, "s2"); err != nil || u != "u1" {
		t.Fatalf("parent: %q %v", u, err)
	}
	if u, err := ParentSessionUser(ctx, q, "s1"); err != nil || u != "" {
		t.Fatalf("no parent: %q %v", u, err)
	}
	if e, err := OrgAdminEmails(ctx, q, "o1", 2, 1); err != nil || len(e) != 1 || e[0] != "a0@x" {
		t.Fatalf("admins: %v %v", e, err)
	}
	u, o, m, err := MemberByUserName(ctx, q, "bob")
	if err != nil || u != "u2" || o != "o1" || m != "m2" {
		t.Fatalf("by name: %s %s %s %v", u, o, m, err)
	}
	if _, _, _, err := MemberByUserName(ctx, q, "nobody"); err == nil {
		t.Fatal("no member")
	}
	if err := StartTwoFactorGrace(cctx, q, "m2", 99); err != nil {
		t.Fatal(err)
	}
	var g int64
	if err := q.QueryRowContext(ctx, `SELECT two_factor_grace_from FROM org_members WHERE id='m2'`).Scan(&g); err != nil || g != 99 {
		t.Fatalf("grace: %d %v", g, err)
	}
}
