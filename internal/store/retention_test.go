package store

import (
	"context"
	"testing"
)

func TestRetention(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0)`,
		`INSERT INTO user_events(id, user_id, kind, created) VALUES(1,'u1',0,1), (2,'u1',0,2), (3,'u1',0,3), (4,'u1',0,100)`,
		`INSERT INTO organizations(id, name, created, audit_retention_days) VALUES('o1','one',0,0), ('o2','two',0,-1), ('o3','three',0,120)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	l := CoreSyncLog
	if l.Table() != "user_events" {
		t.Fatal(l.Table())
	}
	end, ok, err := l.WindowEnd(ctx, q, 50, 0, 2)
	if err != nil || !ok || end != 2 {
		t.Fatalf("window = %d %v %v", end, ok, err)
	}
	if _, ok, err := l.WindowEnd(ctx, q, 50, 3, 2); err != nil || ok {
		t.Fatalf("no window: %v %v", ok, err)
	}
	evs, err := l.Prunable(ctx, q, 0, 4, 200)
	if err != nil || len(evs) != 3 || evs[0].Stream != "u1" {
		t.Fatalf("prunable = %v, %v (the newest event of a stream stays)", evs, err)
	}
	if evs, err := l.Prunable(ctx, q, 4, 9, 200); err != nil || evs == nil || len(evs) != 0 {
		t.Fatalf("none prunable = %#v, %v", evs, err)
	}

	gone, cancel := context.WithCancel(ctx)
	cancel()
	if f, err := l.Floor(ctx, q, "u1"); err != nil || f != 0 {
		t.Fatalf("floor before = %d, %v", f, err)
	}
	if err := l.RaiseFloor(gone, q, "u1", 3); err != nil {
		t.Fatal(err)
	}
	if err := l.RaiseFloor(gone, q, "u1", 2); err != nil {
		t.Fatal(err)
	}
	if f, err := l.Floor(ctx, q, "u1"); err != nil || f != 3 {
		t.Fatalf("floor = %d, %v (it never goes down)", f, err)
	}
	if n, err := l.Delete(gone, q, []any{int64(1), int64(2), int64(3)}); err != nil || n != 3 {
		t.Fatalf("deleted = %d, %v", n, err)
	}
	if n, err := l.Delete(gone, q, nil); err != nil || n != 0 {
		t.Fatalf("deleted none = %d, %v", n, err)
	}

	days, err := OrgAuditRetentions(ctx, q)
	if err != nil || len(days) != 2 || days["o2"] != -1 || days["o3"] != 120 {
		t.Fatalf("retentions = %v, %v", days, err)
	}
	if ok, err := SetOrgAuditRetentionDays(gone, q, "o1", 90, 5); err != nil || ok {
		t.Fatalf("stale change = %v, %v", ok, err)
	}
	if ok, err := SetOrgAuditRetentionDays(gone, q, "o1", 90, 0); err != nil || !ok {
		t.Fatalf("change = %v, %v", ok, err)
	}
	if d, err := OrgAuditRetentionDays(ctx, q, "o1"); err != nil || d != 90 {
		t.Fatalf("days = %d, %v", d, err)
	}
	if uids, err := DeadSessionUIDs(ctx, q, 0, 0, 0, 10); err != nil || uids == nil || len(uids) != 0 {
		t.Fatalf("dead sessions = %#v, %v", uids, err)
	}
	if n, err := DeleteDeadGuestSessions(gone, q, 0, 0, 0, 10); err != nil || n != 0 {
		t.Fatalf("guests = %d, %v", n, err)
	}
	if _, err := PruneExpired(gone, q, 10); err == nil {
		t.Fatal("expired-row pruning went on after its context ended")
	}
	if _, err := PruneExpired(ctx, q, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := PruneActivity(gone, q, 10, 100); err == nil {
		t.Fatal("activity pruning went on after its context ended")
	}
	if n, err := PruneActivity(ctx, q, 10, 100); err != nil || n != 0 {
		t.Fatalf("activity = %d, %v", n, err)
	}
}
