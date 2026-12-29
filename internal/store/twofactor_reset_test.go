package store

import (
	"context"
	"errors"
	"testing"
)

func TestTwoFactorReset(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','a','','','',0,0), ('u2','b','','','',0,0)`,
		`INSERT INTO totp(user_id, secret) VALUES('u1','s'), ('u2','s')`,
		`INSERT INTO totp_recovery_codes(user_id, code_hash) VALUES('u1','c1'), ('u2','c2')`,
		`INSERT INTO fido2_keys(id, user_id, public_key, name, format, created) VALUES('f1','u1','\x00','k','packed',0), ('f2','u2','\x00','k','packed',0)`,
		`INSERT INTO organizations(id, name, created) VALUES('o1','Acme',0)`,
		`INSERT INTO org_members(id, org_id, user_id, role, private, created) VALUES('m1','o1','u1',1,0,0)`,
		`INSERT INTO operators(id, name, status, password_hash, totp_secret, totp_last_step) VALUES('op1','ann',1,'hash','sealed',100)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	// Writes go through even when the request has gone away.
	if err := DeleteSecondFactors(cctx, q, "u1"); err != nil {
		t.Fatal(err)
	}
	if totp, keys, err := SecondFactorCounts(ctx, q, "u1"); err != nil || totp != 0 || keys != 0 {
		t.Fatalf("u1 reset: %d %d %v", totp, keys, err)
	}
	if totp, keys, err := SecondFactorCounts(ctx, q, "u2"); err != nil || totp != 1 || keys != 1 {
		t.Fatalf("u2 kept: %d %d %v", totp, keys, err)
	}
	var codes int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM totp_recovery_codes`).Scan(&codes); err != nil || codes != 1 {
		t.Fatalf("recovery codes: %d %v", codes, err)
	}
	if err := MarkTwoFactorReset(cctx, q, "u1", 50); err != nil {
		t.Fatal(err)
	}
	var at int64
	if err := q.QueryRowContext(ctx, `SELECT two_factor_reset FROM org_members WHERE id='m1'`).Scan(&at); err != nil || at != 50 {
		t.Fatalf("marked: %d %v", at, err)
	}
	if err := ClearTwoFactorReset(cctx, q, "u1"); err != nil {
		t.Fatal(err)
	}
	if err := q.QueryRowContext(ctx, `SELECT two_factor_reset FROM org_members WHERE id='m1'`).Scan(&at); err != nil || at != 0 {
		t.Fatalf("cleared: %d %v", at, err)
	}

	if h, sec, last, err := OperatorCredentials(ctx, q, "op1", 1); err != nil || h != "hash" || sec != "sealed" || last != 100 {
		t.Fatalf("operator: %q %q %d %v", h, sec, last, err)
	}
	if _, _, _, err := OperatorCredentials(ctx, q, "op1", 2); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other status: %v", err)
	}
	if ok, err := UseOperatorConfirmCode(cctx, q, "op1", 101); err != nil || !ok {
		t.Fatalf("new code: %v %v", ok, err)
	}
	if ok, err := UseOperatorConfirmCode(ctx, q, "op1", 101); err != nil || ok {
		t.Fatalf("same code again: %v %v", ok, err)
	}
	if ok, err := UseOperatorConfirmCode(ctx, q, "op1", 99); err != nil || ok {
		t.Fatalf("older code: %v %v", ok, err)
	}
}
