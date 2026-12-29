package store

import (
	"context"
	"errors"
	"testing"
)

func TestAccountTwoFactor(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	if _, err := q.ExecContext(ctx, `INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, tenant_id) VALUES
		('u1','alice','','','',0,0,'o1'), ('u2','bob','','','',0,0,'')`); err != nil {
		t.Fatal(err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if k, err := SessionLimitKind(ctx, q, "s1"); err != nil || k != "" {
		t.Fatalf("no limit: %q %v", k, err)
	}
	if err := SetSessionLimitKind(cctx, q, "s1", "2fa"); err != nil {
		t.Fatal(err)
	}
	if err := SetSessionLimitKind(cctx, q, "s1", "mnemonic"); err != nil {
		t.Fatal(err)
	}
	if k, err := SessionLimitKind(ctx, q, "s1"); err != nil || k != "mnemonic" {
		t.Fatalf("limit: %q %v", k, err)
	}
	if err := SetSessionLimitKind(cctx, q, "s1", ""); err != nil {
		t.Fatal(err)
	}
	if k, _ := SessionLimitKind(ctx, q, "s1"); k != "" {
		t.Fatalf("lifted: %q", k)
	}
	if _, err := SecondFactorAt(ctx, q, "s1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no record: %v", err)
	}
	if err := SetSecondFactorAt(cctx, q, "s1", 5); err != nil {
		t.Fatal(err)
	}
	if err := SetSecondFactorAt(cctx, q, "s1", 6); err != nil {
		t.Fatal(err)
	}
	if at, err := SecondFactorAt(ctx, q, "s1"); err != nil || at != 6 {
		t.Fatalf("second factor at: %d %v", at, err)
	}
	if _, err := TwoFactorScopeUntil(ctx, q, "s1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no scope: %v", err)
	}
	if err := GrantTwoFactorScope(cctx, q, "s1", 9); err != nil {
		t.Fatal(err)
	}
	if err := GrantTwoFactorScope(cctx, q, "s1", 10); err != nil {
		t.Fatal(err)
	}
	if u, err := TwoFactorScopeUntil(ctx, q, "s1"); err != nil || u != 10 {
		t.Fatalf("scope: %d %v", u, err)
	}
	if p, s, err := TOTPState(ctx, q, "u1"); err != nil || p.Valid || s.Valid {
		t.Fatalf("no seeds: %v %v %v", p, s, err)
	}
	if _, _, err := TOTPSeed(ctx, q, "u1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no seed: %v", err)
	}
	if err := SetPendingTOTP(cctx, q, "u1", "sealed1"); err != nil {
		t.Fatal(err)
	}
	if err := SetPendingTOTP(cctx, q, "u1", "sealed2"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := TOTPSeed(ctx, q, "u1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a pending seed is not set up: %v", err)
	}
	if err := ConfirmTOTP(cctx, q, "u1", 100); err != nil {
		t.Fatal(err)
	}
	if p, s, err := TOTPState(ctx, q, "u1"); err != nil || p.Valid || s.String != "sealed2" {
		t.Fatalf("confirmed: %v %v %v", p, s, err)
	}
	if sealed, last, err := TOTPSeed(ctx, q, "u1"); err != nil || sealed != "sealed2" || last != 100 {
		t.Fatalf("seed: %q %d %v", sealed, last, err)
	}
	if tc, kc, err := SecondFactorCounts(ctx, q, "u1"); err != nil || tc != 1 || kc != 0 {
		t.Fatalf("counts: %d %d %v", tc, kc, err)
	}
	if ok, err := UseTOTPStep(cctx, q, "u1", 100); err != nil || ok {
		t.Fatalf("a used step again: %v %v", ok, err)
	}
	if ok, err := UseTOTPStep(cctx, q, "u1", 101); err != nil || !ok {
		t.Fatalf("a new step: %v %v", ok, err)
	}
	if ok, err := UseTOTPStep(cctx, q, "u1", 101); err != nil || ok {
		t.Fatalf("the same step twice: %v %v", ok, err)
	}
	for _, h := range []string{"h1", "h2"} {
		if err := AddRecoveryCode(cctx, q, "u1", h); err != nil {
			t.Fatal(err)
		}
	}
	if ok, err := SpendRecoveryCode(cctx, q, "u2", "h1"); err != nil || ok {
		t.Fatalf("someone else's code: %v %v", ok, err)
	}
	if ok, err := SpendRecoveryCode(cctx, q, "u1", "h1"); err != nil || !ok {
		t.Fatalf("spend: %v %v", ok, err)
	}
	if ok, err := SpendRecoveryCode(cctx, q, "u1", "h1"); err != nil || ok {
		t.Fatalf("spent twice: %v %v", ok, err)
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO fido2_keys(id, user_id, public_key, name, format, created) VALUES('f1','u1','\x00','k','none',0)`); err != nil {
		t.Fatal(err)
	}
	if err := DeleteTOTP(cctx, q, "u1"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteSecurityKeys(cctx, q, "u1"); err != nil {
		t.Fatal(err)
	}
	if tc, kc, err := SecondFactorCounts(ctx, q, "u1"); err != nil || tc != 0 || kc != 0 {
		t.Fatalf("removed: %d %d %v", tc, kc, err)
	}
	if ok, _ := SpendRecoveryCode(ctx, q, "u1", "h2"); ok {
		t.Fatal("recovery codes go with the authenticator")
	}
	if id, tenant, err := UserIDAndTenant(ctx, q, "alice"); err != nil || id != "u1" || tenant != "o1" {
		t.Fatalf("by name: %s %s %v", id, tenant, err)
	}
	if _, _, err := UserIDAndTenant(ctx, q, "nobody"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no user: %v", err)
	}
}
