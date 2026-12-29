package store

import (
	"context"
	"errors"
	"testing"
)

func TestAccountForks(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	if _, err := q.ExecContext(ctx, `INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES
		('u1','alice','','','',0,0), ('u2','bob','','','',0,0)`); err != nil {
		t.Fatal(err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	g := ForkGrant{UserID: "u1", ParentUID: "p1", Payload: "enc", Independent: 1, ByAdmin: 1, AdminUserID: "adm", ChildKind: "web"}
	if err := AddFork(cctx, q, "f1", g, 100); err != nil {
		t.Fatal(err)
	}
	f, err := GetFork(ctx, q, "f1")
	if err != nil || f.UserID.String != "u1" || f.ParentUID.String != "p1" || f.Payload.String != "enc" || f.Independent != 1 ||
		f.ByAdmin != 1 || f.AdminUserID != "adm" || f.ChildKind != "web" || f.Expires != 100 {
		t.Fatalf("fork: %+v %v", f, err)
	}
	if err := CancelFork(cctx, q, "f1", "u2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("someone else cancelled: %v", err)
	}
	if err := TakeFork(cctx, q, "f1"); err != nil {
		t.Fatal(err)
	}
	if err := TakeFork(cctx, q, "f1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("taken twice: %v", err)
	}
	if _, err := GetFork(ctx, q, "f1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("taken fork: %v", err)
	}
	// Device flow.
	if err := AddDeviceFork(cctx, q, "d1", "CODE1", 100); err != nil {
		t.Fatal(err)
	}
	if err := AddDeviceFork(cctx, q, "d2", "CODE1", 100); !IsUniqueViolation(err) {
		t.Fatalf("a code twice: %v", err)
	}
	if sel, err := PendingDeviceFork(ctx, q, "CODE1", 50); err != nil || sel != "d1" {
		t.Fatalf("pending: %s %v", sel, err)
	}
	if _, err := PendingDeviceFork(ctx, q, "CODE1", 101); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired: %v", err)
	}
	if f, _ := GetFork(ctx, q, "d1"); f.UserID.Valid {
		t.Fatal("unapproved fork has an account")
	}
	if _, err := ApproveDeviceFork(cctx, q, g, "CODE1", 101); !errors.Is(err, ErrNotFound) {
		t.Fatalf("approved an expired code: %v", err)
	}
	if sel, err := ApproveDeviceFork(cctx, q, g, "CODE1", 50); err != nil || sel != "d1" {
		t.Fatalf("approve: %s %v", sel, err)
	}
	if _, err := ApproveDeviceFork(cctx, q, ForkGrant{UserID: "u2"}, "CODE1", 50); !errors.Is(err, ErrNotFound) {
		t.Fatalf("approved twice: %v", err)
	}
	if _, err := PendingDeviceFork(ctx, q, "CODE1", 50); !errors.Is(err, ErrNotFound) {
		t.Fatalf("approved fork still pending: %v", err)
	}
	if f, _ := GetFork(ctx, q, "d1"); f.UserID.String != "u1" {
		t.Fatalf("approved fork: %+v", f)
	}
	if err := AddDeviceFork(cctx, q, "d3", "CODE3", 100); err != nil {
		t.Fatal(err)
	}
	if err := CancelFork(cctx, q, "d3", "u2"); err != nil {
		t.Fatalf("anyone cancels an unapproved fork: %v", err)
	}
	if err := CancelFork(cctx, q, "d1", "u1"); err != nil {
		t.Fatalf("owner cancels: %v", err)
	}
	if err := AddDeviceFork(cctx, q, "old", "OLD", 10); err != nil {
		t.Fatal(err)
	}
	if err := PruneForks(cctx, q, 11); err != nil {
		t.Fatal(err)
	}
	if _, err := GetFork(ctx, q, "old"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("not pruned: %v", err)
	}
	// Sessions.
	for _, s := range []string{
		`INSERT INTO sessions(uid,user_id,access_hash,refresh_hash,access_expires,created) VALUES('p1','u1','','',0,5), ('c1','u1','','',0,9)`,
		`INSERT INTO session_info(uid, by_admin, admin_user_id) VALUES('p1',1,'adm'), ('c1',0,'')`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	if ok, err := SessionOfUser(ctx, q, "p1", "u1"); err != nil || !ok {
		t.Fatalf("own session: %v %v", ok, err)
	}
	if ok, _ := SessionOfUser(ctx, q, "p1", "u2"); ok {
		t.Fatal("someone else's session")
	}
	if b, a, err := SessionAdmin(ctx, q, "p1"); err != nil || b != 1 || a != "adm" {
		t.Fatalf("admin: %d %s %v", b, a, err)
	}
	if _, _, err := SessionAdmin(ctx, q, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no record: %v", err)
	}
	if err := MarkForkByAdmin(cctx, q, "c1", "adm"); err != nil {
		t.Fatal(err)
	}
	if err := SetSessionParent(cctx, q, "c1", "p1"); err != nil {
		t.Fatal(err)
	}
	if b, a, _ := SessionAdmin(ctx, q, "c1"); b != 1 || a != "adm" {
		t.Fatalf("marked: %d %s", b, a)
	}
	if f, _ := SessionForks(ctx, q, "p1", true); len(f) != 1 || f[0] != "c1" {
		t.Fatalf("parent: %v", f)
	}
}
