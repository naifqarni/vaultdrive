package store

import (
	"context"
	"errors"
	"testing"
)

func TestSessionTokens(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','a','','','',0,0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	if err := CreateSession(ctx, q, "s1", "u1", "a1", "r1", 100, 10); err != nil {
		t.Fatal(err)
	}
	if err := AddGuestSession(ctx, q, "g1", "ga1", "gr1", 100, 10); err != nil {
		t.Fatal(err)
	}
	// Only the two session tables.
	if err := MarkSessionTokensUsed(ctx, q, "users", "s1"); err == nil {
		t.Fatal("another table")
	}
	if _, err := SessionRefreshState(ctx, q, "sessions; DROP TABLE users", "s1"); err == nil {
		t.Fatal("SQL in the table name")
	}
	if _, err := RotateSessionTokens(ctx, q, "x", "s1", "r1", "a", "r", 1, 1); err == nil {
		t.Fatal("rotate in another table")
	}
	if _, err := SessionRefreshState(ctx, q, "sessions", "nobody"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no session: %v", err)
	}
	for _, table := range []string{"sessions", "guest_sessions"} {
		uid, old := "s1", "r1"
		if table == "guest_sessions" {
			uid, old = "g1", "gr1"
		}
		if _, err := q.ExecContext(ctx, `UPDATE `+table+` SET current_used=0 WHERE uid=?`, uid); err != nil {
			t.Fatal(err)
		}
		r, err := SessionRefreshState(ctx, q, table, uid)
		if err != nil || r.RefreshHash != old || r.PrevRefreshHash != "" || r.Created != 10 || r.Used {
			t.Fatalf("%s before: %+v %v", table, r, err)
		}
		// Writes outside a transaction go through even when the request has gone away.
		if err := MarkSessionTokensUsed(cctx, q, table, uid); err != nil {
			t.Fatal(err)
		}
		if r, _ := SessionRefreshState(ctx, q, table, uid); !r.Used {
			t.Fatalf("%s used: %+v", table, r)
		}
		if ok, err := RotateSessionTokens(cctx, q, table, uid, old, "a2", "r2", 200, 50); err != nil || !ok {
			t.Fatalf("%s rotate: %v %v", table, ok, err)
		}
		r, err = SessionRefreshState(ctx, q, table, uid)
		if err != nil || r.RefreshHash != "r2" || r.PrevRefreshHash != old || r.RotatedAt != 50 || r.Used {
			t.Fatalf("%s after: %+v %v", table, r, err)
		}
		var access, prevAccess string
		var expires int64
		if err := q.QueryRowContext(ctx, `SELECT access_hash, prev_access_hash, access_expires FROM `+table+` WHERE uid=?`, uid).Scan(&access, &prevAccess, &expires); err != nil ||
			access != "a2" || expires != 200 || prevAccess == "" {
			t.Fatalf("%s access: %q %q %d %v", table, access, prevAccess, expires, err)
		}
		// A refresh that lost the race rotates nothing.
		if ok, err := RotateSessionTokens(ctx, q, table, uid, old, "a3", "r3", 300, 60); err != nil || ok {
			t.Fatalf("%s stale rotate: %v %v", table, ok, err)
		}
		if r, _ := SessionRefreshState(ctx, q, table, uid); r.RefreshHash != "r2" {
			t.Fatalf("%s unchanged: %+v", table, r)
		}
	}
	if err := DeleteGuestSession(cctx, q, "g1"); err != nil {
		t.Fatal(err)
	}
	if _, err := SessionRefreshState(ctx, q, "guest_sessions", "g1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("guest session ended: %v", err)
	}
	if _, err := SessionRefreshState(ctx, q, "sessions", "s1"); err != nil {
		t.Fatalf("signed-in session kept: %v", err)
	}
}
