package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestOperatorSignIn(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	const pending, active = 0, 1
	if _, err := q.ExecContext(ctx, `INSERT INTO operators(id, name, status, password_hash, totp_secret, totp_last_step, enroll_hash, enroll_expires) VALUES
		('o1','ann',1,'h1','sealed',5,'',0), ('o2','bo',1,'h2','',0,'',0), ('o3','cy',0,'','',0,'code3',100)`); err != nil {
		t.Fatal(err)
	}
	if _, err := OperatorLoginByName(ctx, q, "nobody"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown: %v", err)
	}
	if l, err := OperatorLoginByName(ctx, q, "ANN"); err != nil || l.ID != "o1" || l.TOTPLastStep != 5 || l.TOTPSecret != "sealed" {
		t.Fatalf("login, any case: %+v %v", l, err)
	}
	if ok, err := UseOperatorCode(ctx, q, "o1", 5, 10); err != nil || ok {
		t.Fatalf("a used step: %v %v", ok, err)
	}
	if ok, err := UseOperatorCode(ctx, q, "o1", 6, 10); err != nil || !ok {
		t.Fatalf("a new step: %v %v", ok, err)
	}
	if err := NoteOperatorSignIn(ctx, q, "o2", 11); err != nil {
		t.Fatal(err)
	}
	if err := st.TxContext(ctx, func(tx *sql.Tx) error {
		if err := AddOperatorSession(context.TODO(), tx, "old", "o1", 0, 5, "ip", true); err != nil {
			return err
		}
		if err := AddOperatorSession(context.TODO(), tx, "s1", "o1", 10, 50, "ip", true); err != nil {
			return err
		}
		return AddOperatorSession(context.TODO(), tx, "s2", "o2", 10, 50, "ip", false)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := OperatorBySession(ctx, q, "old", 10, active, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired session: %v", err)
	}
	if o, err := OperatorBySession(ctx, q, "s1", 10, active, false); err != nil || o.ID != "o1" || !o.SecondFactor {
		t.Fatalf("session: %+v %v", o, err)
	}
	if _, err := OperatorBySession(ctx, q, "s2", 10, active, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("password-only session without the setting: %v", err)
	}
	if o, err := OperatorBySession(ctx, q, "s2", 10, active, true); err != nil || o.SecondFactor {
		t.Fatalf("password-only session with it: %+v %v", o, err)
	}
	if _, err := OperatorBySession(ctx, q, "s1", 60, active, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("past expiry: %v", err)
	}
	if err := DeleteOperatorSession(ctx, q, "s1"); err != nil {
		t.Fatal(err)
	}
	if _, err := OperatorBySession(ctx, q, "s1", 10, active, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("signed out: %v", err)
	}

	if err := AddOperatorToken(ctx, q, "t1", "th1", "o1", "ci", 10, 100, true); err != nil {
		t.Fatal(err)
	}
	if err := AddOperatorToken(ctx, q, "t2", "th2", "o2", "x", 20, 100, false); err != nil {
		t.Fatal(err)
	}
	o, err := OperatorByToken(ctx, q, "th1", 30, active, false)
	if err != nil || o.ID != "o1" || o.TokenID != "t1" || !o.SecondFactor {
		t.Fatalf("token: %+v %v", o, err)
	}
	if _, err := OperatorByToken(ctx, q, "th2", 30, active, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("password-only token: %v", err)
	}
	if err := NoteOperatorTokenUse(ctx, q, "t1", 100); err != nil {
		t.Fatal(err)
	}
	if ts, err := OperatorTokens(ctx, q, "o1"); err != nil || len(ts) != 1 || ts[0].LastUsed != 100 || ts[0].Label != "ci" {
		t.Fatalf("tokens: %+v %v", ts, err)
	}
	if err := DeleteOperatorToken(ctx, q, "t1", "o2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("someone else's token: %v", err)
	}
	if err := DeleteOperatorToken(ctx, q, "t1", "o1"); err != nil {
		t.Fatal(err)
	}

	if _, _, err := PendingOperatorByCode(ctx, q, "code3", pending, 200); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired code: %v", err)
	}
	if id, name, err := PendingOperatorByCode(ctx, q, "code3", pending, 50); err != nil || id != "o3" || name != "cy" {
		t.Fatalf("code: %q %q %v", id, name, err)
	}
	if ok, err := SetOperatorEnrollment(ctx, q, "o1", "", "x", "y", pending, 50); err != nil || ok {
		t.Fatalf("enrolling an active operator: %v %v", ok, err)
	}
	if ok, _ := SetOperatorEnrollment(ctx, q, "o3", "oldcode", "h3", "pend3", pending, 50); ok {
		t.Fatal("enrolled with a code that is not the account's")
	}
	if ok, _ := SetOperatorEnrollment(ctx, q, "o3", "code3", "h3", "pend3", pending, 200); ok {
		t.Fatal("enrolled with an expired code")
	}
	if ok, err := SetOperatorEnrollment(ctx, q, "o3", "code3", "h3", "pend3", pending, 50); err != nil || !ok {
		t.Fatalf("enroll: %v %v", ok, err)
	}
	if p, h, err := OperatorEnrollment(ctx, q, "o3"); err != nil || p != "pend3" || h != "h3" {
		t.Fatalf("enrollment: %q %q %v", p, h, err)
	}
	if ok, _ := ActivateOperator(ctx, q, "o3", "code3", "other", 7, false, pending, active, 50); ok {
		t.Fatal("activated with a stale key")
	}
	if ok, _ := ActivateOperator(ctx, q, "o3", "oldcode", "pend3", 7, false, pending, active, 50); ok {
		t.Fatal("activated with a code that is not the account's")
	}
	if ok, err := ActivateOperator(ctx, q, "o3", "code3", "pend3", 7, false, pending, active, 50); err != nil || !ok {
		t.Fatalf("activate: %v %v", ok, err)
	}
	if l, _ := OperatorLoginByName(ctx, q, "cy"); l.Status != active || l.TOTPSecret != "pend3" || l.TOTPLastStep != 7 {
		t.Fatalf("after activation: %+v", l)
	}
	if _, _, err := PendingOperatorByCode(ctx, q, "code3", pending, 50); !errors.Is(err, ErrNotFound) {
		t.Fatalf("code used: %v", err)
	}
	if n, err := OperatorName(ctx, q, "o2"); err != nil || n != "bo" {
		t.Fatalf("name: %q %v", n, err)
	}
	if _, err := OperatorName(ctx, q, "o9"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no operator: %v", err)
	}
}
