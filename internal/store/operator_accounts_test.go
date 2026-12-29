package store

import (
	"context"
	"errors"
	"testing"
)

func TestOperatorAccounts(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES
			('u1','alice','','','',100,1), ('u2','bob','','','',200,2), ('u3','solo','','','',50,3)`,
		`INSERT INTO organizations(id, name, created) VALUES('o1','Acme',0), ('o3','',0)`,
		`INSERT INTO org_members(id, org_id, user_id, role, state, private, created) VALUES
			('m1','o1','u1',2,1,1,0), ('m2','o1','u2',1,0,1,0), ('m3','o3','u3',2,1,1,0)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a1','u1','alice@x.test',1)`,
		`INSERT INTO sessions(uid, user_id, access_hash, refresh_hash, access_expires, created) VALUES('s1','u1','a','r',1,9), ('s2','u2','a','r',1,1)`,
		`INSERT INTO session_info(uid) VALUES('s1')`,
		`INSERT INTO signup_invites(pattern, created) VALUES('*@x.test',0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	ov, err := GetOperatorOverview(ctx, q)
	if err != nil || ov.Users != 3 || ov.Organizations != 1 || ov.Sessions != 2 || ov.AllocatedSpace != 350 || ov.Invites != 1 {
		t.Fatalf("overview: %+v %v", ov, err)
	}
	users, total, err := OperatorUsers(ctx, q, "", "", 2, 0)
	if err != nil || total != 3 || len(users) != 2 || users[0].ID != "u3" {
		t.Fatalf("page: %+v %d %v", users, total, err)
	}
	if users[0].OrgID != "" {
		t.Fatalf("a personal organization is not shown: %+v", users[0])
	}
	users, total, err = OperatorUsers(ctx, q, "ALICE@X", "%alice@x%", 10, 0)
	if err != nil || total != 1 || users[0].ID != "u1" || users[0].Email != "alice@x.test" || users[0].OrgID != "o1" || users[0].Role != 2 ||
		users[0].Sessions != 1 || users[0].LastSignIn != 9 {
		t.Fatalf("by address: %+v %d %v", users, total, err)
	}
	if users, total, _ := OperatorUsers(ctx, q, "o1", "%o1%", 10, 0); total != 2 || len(users) != 2 {
		t.Fatalf("by organization ID: %+v %d", users, total)
	}
	if n, tn, err := UserNameAndTenant(ctx, q, "u2"); err != nil || n != "bob" || tn != "o1" {
		t.Fatalf("name and tenant: %q %q %v", n, tn, err)
	}
	if _, _, err := UserNameAndTenant(ctx, q, "u9"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no user: %v", err)
	}
	if o, m, ok, err := SharedOrgMembership(ctx, q, "u1"); err != nil || !ok || o != "o1" || m != "m1" {
		t.Fatalf("shared: %q %q %v %v", o, m, ok, err)
	}
	if _, _, ok, err := SharedOrgMembership(ctx, q, "u3"); err != nil || ok {
		t.Fatalf("on its own: %v %v", ok, err)
	}
	if s, m, err := SignInStanding(ctx, q, "u2", 1); err != nil || s != 0 || m != 0 {
		t.Fatalf("disabled member: %d %d %v", s, m, err)
	}
	if err := SuspendUser(ctx, q, "u1", 77); err != nil {
		t.Fatal(err)
	}
	if err := SuspendUser(ctx, q, "u1", 88); err != nil {
		t.Fatal(err)
	}
	if s, _, _ := SignInStanding(ctx, q, "u1", 1); s != 77 {
		t.Fatalf("suspended once: %d", s)
	}
	if err := DeleteUserSessions(ctx, q, "u1"); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := q.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM sessions WHERE user_id='u1') + (SELECT COUNT(*) FROM session_info WHERE uid='s1')`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("sessions left: %d %v", left, err)
	}
	if err := SetOrgSuspended(ctx, q, "o1", true); err != nil {
		t.Fatal(err)
	}
	if on, _ := OrgSuspended(ctx, q, "o1"); !on {
		t.Fatal("o1 suspended")
	}
	if on, err := OrgSuspended(ctx, q, "o9"); err != nil || on {
		t.Fatalf("no organization: %v %v", on, err)
	}
	if ids, _ := OrgAccountIDs(ctx, q, "o1"); len(ids) != 2 {
		t.Fatalf("accounts: %v", ids)
	}
	if _, err := q.ExecContext(ctx, `UPDATE users SET suspended=5, scim_suspended=5 WHERE id='u2'`); err != nil {
		t.Fatal(err)
	}
	if err := UnsuspendOrgAccounts(ctx, q, "o1"); err != nil {
		t.Fatal(err)
	}
	if s, _, _ := SignInStanding(ctx, q, "u1", 1); s != 0 {
		t.Fatalf("u1 unsuspended: %d", s)
	}
	if s, _, _ := SignInStanding(ctx, q, "u2", 1); s != 5 {
		t.Fatalf("u2 stays, deactivated by its sign-in service: %d", s)
	}
	if err := UnsuspendUser(ctx, q, "u2"); err != nil {
		t.Fatal(err)
	}
	if s, _, _ := SignInStanding(ctx, q, "u2", 1); s != 0 {
		t.Fatalf("u2 unsuspended by the operator: %d", s)
	}
	if n, err := OrgNameByID(ctx, q, "o1"); err != nil || n != "Acme" {
		t.Fatalf("org name: %q %v", n, err)
	}
	if _, err := OrgNameByID(ctx, q, "o9"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no org: %v", err)
	}
	for _, a := range []string{"operator.user_suspend", "share.create"} {
		if _, err := q.ExecContext(ctx, `INSERT INTO audit_events(tenant_id,time,actor_user,actor_session,action,target,client_ip,request_id,seq,prev_hash,hash)
			VALUES('o1',1,'u1','',?,'','','',0,'','')`, a); err != nil {
			t.Fatal(err)
		}
	}
	if ev, total, err := OperatorAuditEvents(ctx, q, "operator.", "operator.%", "%operator.%", 10, 0); err != nil || total != 1 || ev[0].Action != "operator.user_suspend" || ev[0].Org != "Acme" || ev[0].ActorName != "alice" {
		t.Fatalf("by action: %+v %d %v", ev, total, err)
	}
	if ev, total, _ := OperatorAuditEvents(ctx, q, "", "", "", 10, 0); total != 2 || ev[0].Action != "share.create" {
		t.Fatalf("all, newest first: %+v %d", ev, total)
	}
}
