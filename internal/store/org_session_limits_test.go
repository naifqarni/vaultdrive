package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestOrgSessionLimits(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO organizations(id, created) VALUES('o1',0)`,
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, tenant_id) VALUES('u1','u1','','','',0,0,'o1'), ('u2','u2','','','',0,0,'u2')`,
		`INSERT INTO org_members(id, org_id, user_id, role, private, state, owner, created) VALUES('m1','o1','u1',2,1,1,0,0), ('m2','o1',NULL,1,1,1,0,0)`,
		`INSERT INTO sessions(uid, user_id, access_hash, refresh_hash, access_expires, created, last_seen, rotated_at) VALUES
			('s1','u1','a1','r1',0,10,15,12), ('s2','u1','a2','r2',0,20,0,0)`,
		`INSERT INTO session_info(uid, parent_uid) VALUES('s1',NULL), ('s2','s1')`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	tn, mid, role, err := SessionRuleMember(ctx, q, "u1")
	if err != nil || tn != "o1" || mid != "m1" || role != 2 {
		t.Fatalf("rule member: %s %s %d %v", tn, mid, role, err)
	}
	if tn, mid, _, err := SessionRuleMember(ctx, q, "u2"); err != nil || tn != "u2" || mid != "" {
		t.Fatalf("no member: %s %s %v", tn, mid, err)
	}
	if _, _, _, err := SessionRuleMember(ctx, q, "nope"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("no user: %v", err)
	}
	if _, found, err := GetMemberSessionRule(ctx, q, "o1", "m1"); err != nil || found {
		t.Fatalf("no rule yet: %v %v", found, err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := PutMemberSessionRule(cctx, q, "o1", "m1", 1, 3, -1, 50, "u1"); err != nil {
		t.Fatal(err)
	}
	if err := PutMemberSessionRule(cctx, q, "o1", "m1", 0, 4, 2, 60, "u1"); err != nil { // replaces it
		t.Fatal(err)
	}
	r, found, err := GetMemberSessionRule(ctx, q, "o1", "m1")
	if err != nil || !found || r.Exempt || r.Web != 4 || r.Device != 2 || r.Updated != 60 {
		t.Fatalf("rule: %+v %v %v", r, found, err)
	}
	if err := PutMemberSessionRule(cctx, q, "o1", "m2", 1, -1, -1, 70, "u1"); err != nil {
		t.Fatal(err)
	}
	if rs, err := OrgMemberSessionRules(ctx, q, "o1"); err != nil || len(rs) != 2 || rs[1].MemberID != "m2" || !rs[1].Exempt {
		t.Fatalf("rules: %+v %v", rs, err)
	}
	if err := DeleteMemberSessionRule(cctx, q, "o1", "m2"); err != nil {
		t.Fatal(err)
	}
	if err := MarkSignIn(cctx, q, "s1", "web", 1, "Firefox"); err != nil {
		t.Fatal(err)
	}
	if err := JoinSignIn(cctx, q, "s2", "s1"); err != nil {
		t.Fatal(err)
	}
	us, err := UserSessions(ctx, q, "u1")
	if err != nil || len(us) != 2 || us[0].SignIn != "s1" || us[0].Kind != "web" || us[0].Pending != 1 || us[0].Label != "Firefox" ||
		us[0].Seen != 15 || us[1].SignIn != "s1" || us[1].Parent != "s1" {
		t.Fatalf("sessions: %+v %v", us, err)
	}
	if kind, state, created, err := SignInPending(ctx, q, "s1"); err != nil || kind != "web" || state != 1 || created != 10 {
		t.Fatalf("pending: %s %d %d %v", kind, state, created, err)
	}
	if err := SetLimitPending(cctx, q, "s1", 0); err != nil {
		t.Fatal(err)
	}
	if state, kind, err := SessionLimitPending(ctx, q, "s1"); err != nil || state != 0 || kind != "web" {
		t.Fatalf("limit pending: %d %s %v", state, kind, err)
	}
	if state, kind, err := SessionLimitPending(ctx, q, "nope"); err != nil || state != 0 || kind != "" {
		t.Fatalf("no info: %d %s %v", state, kind, err)
	}
	if err := MarkOwnSignIn(cctx, q, "s2", "device", "App"); err != nil {
		t.Fatal(err)
	}
	if err := ClearSessionParent(cctx, q, "s2"); err != nil {
		t.Fatal(err)
	}
	us, _ = UserSessions(ctx, q, "u1")
	if us[1].SignIn != "s2" || us[1].Kind != "device" || us[1].Parent != "" {
		t.Fatalf("own sign-in: %+v", us[1])
	}
}
