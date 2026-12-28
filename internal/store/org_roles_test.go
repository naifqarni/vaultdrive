package store

import (
	"context"
	"errors"
	"testing"
)

func TestOrgRoles(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO organizations(id, created) VALUES('o1',3)`,
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0)`,
		`INSERT INTO org_members(id, org_id, user_id, role, private, state, owner, created, org_key_state, org_key_token, admin_by_idp) VALUES
			('m1','o1','u1',2,1,1,0,9,1,'tok',1), ('m2','o1',NULL,1,1,1,0,10,0,NULL,0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if c, err := OrgCreated(ctx, q, "o1"); err != nil || c != 3 {
		t.Fatalf("created: %d %v", c, err)
	}
	if _, err := OrgCreated(ctx, q, "nope"); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("missing org: %v", err)
	}
	m, err := GetMemberRoleInfo(ctx, q, "m1")
	if err != nil || m.Role != 2 || m.KeyState != 1 || m.Created != 9 || m.UserID.String != "u1" || !m.AdminByIdP {
		t.Fatalf("member: %+v %v", m, err)
	}
	if _, err := GetMemberRoleInfo(ctx, q, "nope"); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("missing member: %v", err)
	}
	if ids, err := JoinedOrgMembers(ctx, q, "o1"); err != nil || len(ids) != 1 || ids[0] != "m1" {
		t.Fatalf("joined: %v %v", ids, err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := AssignRole(cctx, q, "m1", "owner", 5); err != nil {
		t.Fatal(err)
	}
	if err := AssignRole(cctx, q, "m1", "owner", 6); err != nil { // held already: kept as it was
		t.Fatal(err)
	}
	if err := AssignRole(cctx, q, "m1", "billing", 7); err != nil {
		t.Fatal(err)
	}
	r, err := StoredRoles(ctx, q, "m1")
	if err != nil || len(r) != 2 || r["owner"] != 5 || r["billing"] != 7 {
		t.Fatalf("roles: %v %v", r, err)
	}
	if err := UnassignRole(cctx, q, "m1", "billing"); err != nil {
		t.Fatal(err)
	}
	if err := DemoteToMember(cctx, q, "m1"); err != nil {
		t.Fatal(err)
	}
	m, _ = GetMemberRoleInfo(ctx, q, "m1")
	var tok *string
	if err := q.QueryRowContext(ctx, `SELECT org_key_token FROM org_members WHERE id='m1'`).Scan(&tok); err != nil || tok != nil || m.Role != 1 || m.KeyState != 0 {
		t.Fatalf("demoted: %+v %v %v", m, tok, err)
	}
	if r, _ := StoredRoles(ctx, q, "m1"); len(r) != 1 {
		t.Fatalf("roles after: %v", r)
	}
}
