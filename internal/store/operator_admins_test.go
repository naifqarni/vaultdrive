package store

import (
	"context"
	"errors"
	"testing"
)

func TestOperatorAdmins(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	if list, err := OperatorAccounts(ctx, q); err != nil || list == nil || len(list) != 0 {
		t.Fatalf("no operators = %#v, %v", list, err)
	}
	if _, _, err := OperatorStatusByName(ctx, q, "ann"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	if _, _, _, err := OperatorPasswordState(ctx, q, "ann"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}

	// Writes go through even when the request has ended.
	gone, cancel := context.WithCancel(ctx)
	cancel()
	for _, o := range []NewOperator{{ID: "o1", Name: "ann", Status: 0, CodeHash: "h", CodeExpires: 9, Created: 1, CreatedBy: "cli"},
		{ID: "o2", Name: "bob", Status: 0, CodeHash: "h", CodeExpires: 9, Created: 2, CreatedBy: "cli"}} {
		if err := AddOperatorAccount(gone, q, o); err != nil {
			t.Fatal(err)
		}
	}
	if err := SetOperatorStatus(gone, q, "o1", 1); err != nil {
		t.Fatal(err)
	}
	if n, err := ActiveOperatorCount(ctx, q, 1); err != nil || n != 1 {
		t.Fatalf("active = %d, %v", n, err)
	}
	if id, status, err := OperatorStatusByName(ctx, q, "ANN"); err != nil || id != "o1" || status != 1 {
		t.Fatalf("by name = %s %d %v (names ignore case)", id, status, err)
	}
	if _, err := q.ExecContext(ctx, `UPDATE operators SET password_hash='p', totp_secret='s' WHERE id='o1'`); err != nil {
		t.Fatal(err)
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO operator_sessions(id, operator_id, created, expires) VALUES('s1','o1',0,9)`); err != nil {
		t.Fatal(err)
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO operator_tokens(id, hash, operator_id, created, expires) VALUES('t1','h','o1',0,9)`); err != nil {
		t.Fatal(err)
	}
	if _, _, pw, err := OperatorPasswordState(ctx, q, "ann"); err != nil || pw != "p" {
		t.Fatalf("password = %q, %v", pw, err)
	}
	list, err := OperatorAccounts(ctx, q)
	if err != nil || len(list) != 2 || list[0].Name != "ann" || !list[0].Authenticator || list[1].Authenticator {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if err := RestartOperatorSetup(gone, q, "o1", 0, "h2", 20); err != nil {
		t.Fatal(err)
	}
	if err := EndOperatorAccess(gone, q, "o1"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := q.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM operator_sessions)+(SELECT COUNT(*) FROM operator_tokens)`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("access left = %d, %v", n, err)
	}
	if _, status, pw, err := OperatorPasswordState(ctx, q, "ann"); err != nil || status != 0 || pw != "" {
		t.Fatalf("after restart = %d %q %v", status, pw, err)
	}
	if err := DisableOperatorSetup(gone, q, "o2", 2); err != nil {
		t.Fatal(err)
	}
	var hash string
	var exp int64
	if err := q.QueryRowContext(ctx, `SELECT status, enroll_hash, enroll_expires FROM operators WHERE id='o2'`).Scan(&n, &hash, &exp); err != nil || n != 2 || hash != "" || exp != 0 {
		t.Fatalf("disabled setup = %d %q %d, %v", n, hash, exp, err)
	}
}
