package store

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"testing"
)

func TestOrgSessions(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO organizations(id, created) VALUES('o1',0)`,
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, tenant_id) VALUES('ad','ad','','','',0,0,'o1'), ('mb','mb','','','',0,0,'o1')`,
		`INSERT INTO org_members(id, org_id, user_id, role, private, state, owner, created) VALUES('m1','o1','ad',2,1,1,0,0), ('m2','o1','mb',1,0,1,0,0)`,
		`INSERT INTO sessions(uid, user_id, access_hash, refresh_hash, access_expires, created, last_seen, rotated_at) VALUES
			('a1','ad','h1','r1',0,1,0,0), ('x1','mb','h2','r2',0,2,0,0), ('x2','mb','h3','r3',0,3,0,0), ('x3','mb','h4','r4',0,4,0,0), ('own','mb','h5','r5',0,5,0,0)`,
		`INSERT INTO session_info(uid, parent_uid, by_admin, admin_user_id) VALUES('a1',NULL,0,''), ('x1','a1',1,''), ('x2',NULL,1,'ad'), ('x3','x2',0,''), ('own',NULL,0,'')`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if p, err := GetSessionPolicy(ctx, q, "o1"); err != nil || p != (SessionPolicy{}) {
		t.Fatalf("no policy: %+v %v", p, err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	want := SessionPolicy{MaxAgeHours: 12, IdleMinutes: 15, Updated: 9, UpdatedBy: "ad", MaxWeb: 2, MaxDevice: 3, EndNeedsSession: true, AdminMaxAgeHours: 4, AdminIdleMinutes: 5}
	if err := PutSessionPolicy(cctx, q, "o1", want); err != nil {
		t.Fatal(err)
	}
	if p, err := GetSessionPolicy(ctx, q, "o1"); err != nil || p != want {
		t.Fatalf("policy: %+v %v", p, err)
	}
	want.EndNeedsSession = false
	if err := PutSessionPolicy(cctx, q, "o1", want); err != nil {
		t.Fatal(err)
	}
	if p, _ := GetSessionPolicy(ctx, q, "o1"); p != want {
		t.Fatalf("policy replaced: %+v", p)
	}
	if err := TouchSession(cctx, q, "x1", 77); err != nil {
		t.Fatal(err)
	}
	f, err := GetRefreshFacts(ctx, q, "x1")
	if err != nil || f.Tenant != "o1" || f.UserID != "mb" || f.LastSeen != 77 || f.Role != 1 || !f.ByAdmin {
		t.Fatalf("refresh facts: %+v %v", f, err)
	}
	if _, err := GetRefreshFacts(ctx, q, "nope"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("no session: %v", err)
	}
	if ss, err := AccountSessions(ctx, q, "mb"); err != nil || len(ss) != 4 || ss[0].UID != "own" || ss[3].Parent != "a1" {
		t.Fatalf("sessions: %+v %v", ss, err)
	}
	opened, err := SessionsOpenedAsMembersBy(ctx, q, "ad")
	sort.Strings(opened)
	if err != nil || len(opened) != 2 || opened[0] != "x1" || opened[1] != "x2" {
		t.Fatalf("opened as members: %v %v", opened, err)
	}
	if as, err := AdminSessionsAs(ctx, q, "mb"); err != nil || len(as) != 2 {
		t.Fatalf("admin sessions as: %v %v", as, err)
	}
	if fk, err := ForkedSessions(ctx, q, "x2"); err != nil || len(fk) != 1 || fk[0] != "x3" {
		t.Fatalf("forks: %v %v", fk, err)
	}
	if err := DeleteSession(cctx, q, "x3"); err != nil {
		t.Fatal(err)
	}
	if ss, _ := AccountSessions(ctx, q, "mb"); len(ss) != 3 {
		t.Fatalf("after delete: %d", len(ss))
	}
}
