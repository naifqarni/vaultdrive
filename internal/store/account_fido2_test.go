package store

import (
	"context"
	"errors"
	"testing"
)

func TestAccountSecurityKeys(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	if _, err := q.ExecContext(ctx, `INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES
		('u1','alice','','','',0,0), ('u2','bob','','','',0,0)`); err != nil {
		t.Fatal(err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if ok, err := SecurityKeyRegistered(ctx, q, "c1"); err != nil || ok {
		t.Fatalf("registered: %v %v", ok, err)
	}
	if err := AddSecurityKey(cctx, q, "c2", "u1", []byte{1}, "Second", "none", 0, 2); err != nil {
		t.Fatal(err)
	}
	if err := AddSecurityKey(cctx, q, "c1", "u1", []byte{2}, "First", "packed", 7, 1); err != nil {
		t.Fatal(err)
	}
	if err := AddSecurityKey(cctx, q, "c9", "u2", []byte{3}, "Bob's", "none", 0, 1); err != nil {
		t.Fatal(err)
	}
	if ok, _ := SecurityKeyRegistered(ctx, q, "c9"); !ok {
		t.Fatal("someone else's key counts as registered")
	}
	keys, err := SecurityKeys(ctx, q, "u1")
	if err != nil || len(keys) != 2 || keys[0] != (SecurityKey{"c1", "First", "packed"}) {
		t.Fatalf("keys: %v %v", keys, err)
	}
	if n, err := SecurityKeyCount(ctx, q, "u1"); err != nil || n != 2 {
		t.Fatalf("count: %d %v", n, err)
	}
	if pk, c, err := SecurityKeyForAssertion(ctx, q, "u1", "c1"); err != nil || len(pk) != 1 || pk[0] != 2 || c != 7 {
		t.Fatalf("assertion key: %v %d %v", pk, c, err)
	}
	if _, _, err := SecurityKeyForAssertion(ctx, q, "u1", "c9"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("someone else's key: %v", err)
	}
	if ok, err := AdvanceSignCount(cctx, q, "u1", "c1", 7); err != nil || ok {
		t.Fatalf("same counter: %v %v", ok, err)
	}
	if ok, err := AdvanceSignCount(cctx, q, "u1", "c1", 8); err != nil || !ok {
		t.Fatalf("grown counter: %v %v", ok, err)
	}
	if ok, err := AdvanceSignCount(cctx, q, "u1", "c1", 8); err != nil || ok {
		t.Fatalf("counter used twice: %v %v", ok, err)
	}
	if ok, err := AdvanceSignCount(cctx, q, "u1", "c2", 0); err != nil || !ok {
		t.Fatalf("key without a counter: %v %v", ok, err)
	}
	if ok, err := AdvanceSignCount(cctx, q, "u1", "c1", 0); err != nil || ok {
		t.Fatalf("a 0 overwrote a counter: %v %v", ok, err)
	}
	if ok, err := AdvanceSignCount(cctx, q, "u1", "c1", 1<<31+5); err != nil || !ok {
		t.Fatalf("counter past 2^31: %v %v", ok, err)
	}
	if _, c, _ := SecurityKeyForAssertion(ctx, q, "u1", "c1"); c != 1<<31+5 {
		t.Fatalf("stored counter: %d", c)
	}
	if ok, err := AdvanceSignCount(cctx, q, "u1", "c9", 5); err != nil || ok {
		t.Fatalf("someone else's key: %v %v", ok, err)
	}
	if err := RenameSecurityKey(cctx, q, "u1", "c9", "mine"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("renamed someone else's: %v", err)
	}
	if err := RenameSecurityKey(cctx, q, "u1", "c1", "Renamed"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteSecurityKey(cctx, q, "u1", "c9"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted someone else's: %v", err)
	}
	if err := DeleteSecurityKey(cctx, q, "u1", "c1"); err != nil {
		t.Fatal(err)
	}
	if keys, _ := SecurityKeys(ctx, q, "u1"); len(keys) != 1 || keys[0].ID != "c2" {
		t.Fatalf("after delete: %v", keys)
	}
}
