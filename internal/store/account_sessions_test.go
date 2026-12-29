package store

import (
	"context"
	"errors"
	"testing"
)

func TestAccountSessions(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	if _, err := q.ExecContext(ctx, `INSERT INTO users(id, name, display_name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES
		('u1','alice','Alice','','','',0,0), ('u2','bob','','','','',0,0)`); err != nil {
		t.Fatal(err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := AddGuestSession(cctx, q, "g1", "ga", "gr", 50, 1); err != nil {
		t.Fatal(err)
	}
	if gt, err := GuestSessionAccess(ctx, q, "g1"); err != nil || gt.AccessHash != "ga" || gt.AccessExpires != 50 || !gt.CurrentUsed {
		t.Fatalf("guest: %+v %v", gt, err)
	}
	// Signing in over the guest session keeps its UID.
	if err := CreateSession(cctx, q, "g1", "u1", "a1", "r1", 60, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := GuestSessionAccess(ctx, q, "g1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("guest session replaced: %v", err)
	}
	if u, tk, err := SessionAccess(ctx, q, "g1"); err != nil || u != "u1" || tk.AccessHash != "a1" || tk.AccessExpires != 60 {
		t.Fatalf("access: %s %+v %v", u, tk, err)
	}
	if _, _, err := SessionAccess(ctx, q, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no session: %v", err)
	}
	for _, s := range []struct {
		uid, user string
		at        int64
	}{{"s2", "u1", 3}, {"s3", "u1", 4}, {"s4", "u2", 5}} {
		if err := CreateSession(cctx, q, s.uid, s.user, "a"+s.uid, "r"+s.uid, 60, s.at); err != nil {
			t.Fatal(err)
		}
	}
	if err := SetSessionLocalID(cctx, q, "s2", 3); err != nil {
		t.Fatal(err)
	}
	if id, err := SessionLocalID(ctx, q, "s2"); err != nil || id != 3 {
		t.Fatalf("local id: %d %v", id, err)
	}
	if _, err := SessionLocalID(ctx, q, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no record: %v", err)
	}
	if _, err := q.ExecContext(ctx, `UPDATE session_info SET parent_uid='g1', by_admin=CASE WHEN uid='s3' THEN 1 ELSE 0 END WHERE uid IN ('s2','s3')`); err != nil {
		t.Fatal(err)
	}
	if f, err := SessionForks(ctx, q, "g1", false); err != nil || len(f) != 2 {
		t.Fatalf("forks: %v %v", f, err)
	}
	if f, err := SessionForks(ctx, q, "g1", true); err != nil || len(f) != 1 || f[0] != "s3" {
		t.Fatalf("admin forks: %v %v", f, err)
	}
	if o, err := OtherSessions(ctx, q, "u1", "g1"); err != nil || len(o) != 2 {
		t.Fatalf("others: %v %v", o, err)
	}
	if err := DetachSession(cctx, q, "s2"); err != nil {
		t.Fatal(err)
	}
	if f, _ := SessionForks(ctx, q, "g1", false); len(f) != 1 {
		t.Fatalf("detached one: %v", f)
	}
	if err := DetachSessionForks(ctx, q, "g1"); err != nil {
		t.Fatal(err)
	}
	if f, _ := SessionForks(ctx, q, "g1", false); len(f) != 0 {
		t.Fatalf("detached all: %v", f)
	}
	if o, err := SessionOwner(ctx, q, "s4"); err != nil || o != "u2" {
		t.Fatalf("owner: %s %v", o, err)
	}
	if _, err := SessionOwner(ctx, q, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no owner: %v", err)
	}
	if p, err := SessionPersistent(ctx, q, "nope"); err != nil || p {
		t.Fatalf("no record: %v %v", p, err)
	}
	if err := SetSessionPersistent(cctx, q, "s2", true); err != nil {
		t.Fatal(err)
	}
	if p, err := SessionPersistent(ctx, q, "s2"); err != nil || !p {
		t.Fatalf("persistent: %v %v", p, err)
	}
	if n, d, id, err := BrowserAccount(ctx, q, "s2", "u1"); err != nil || n != "alice" || d != "Alice" || id != 3 {
		t.Fatalf("browser account: %s %s %d %v", n, d, id, err)
	}
	if _, _, id, err := BrowserAccount(ctx, q, "nope", "u2"); err != nil || id != 0 {
		t.Fatalf("no record: %d %v", id, err)
	}
	if _, _, _, err := BrowserAccount(ctx, q, "s2", "nobody"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no account: %v", err)
	}
	if k, err := SessionClientKey(ctx, q, "s9"); err != nil || k.Valid {
		t.Fatalf("no key: %v %v", k, err)
	}
	for _, k := range []string{"k1", "k2"} {
		if err := SetSessionClientKey(cctx, q, "s2", k); err != nil {
			t.Fatal(err)
		}
	}
	if k, err := SessionClientKey(ctx, q, "s2"); err != nil || k.String != "k2" {
		t.Fatalf("key: %v %v", k, err)
	}
	if err := GrantTwoFactorScope(ctx, q, "s2", 9); err != nil {
		t.Fatal(err)
	}
	if err := SetSessionLimitKind(ctx, q, "s2", "2fa"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteSessionRows(ctx, q, "s2"); err != nil {
		t.Fatal(err)
	}
	if _, err := SessionOwner(ctx, q, "s2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted: %v", err)
	}
	if _, err := TwoFactorScopeUntil(ctx, q, "s2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("scope deleted: %v", err)
	}
	if k, _ := SessionLimitKind(ctx, q, "s2"); k != "" {
		t.Fatalf("limit deleted: %q", k)
	}
}
