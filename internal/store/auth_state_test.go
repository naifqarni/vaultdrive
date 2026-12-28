package store

import (
	"context"
	"errors"
	"testing"
)

func TestAuthState(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	const window = 900

	// Reserve up to the limit, then refuse; a release gives one back; the
	// window passing starts again.
	for i := 1; i <= 3; i++ {
		if n, ok, err := FailReserve(ctx, q, "k", 3, 1000, window); err != nil || !ok || n != i {
			t.Fatalf("reserve %d: %d %v %v", i, n, ok, err)
		}
	}
	if _, ok, err := FailReserve(ctx, q, "k", 3, 1001, window); err != nil || ok {
		t.Fatalf("reserve past the limit: %v %v", ok, err)
	}
	if err := FailRelease(ctx, q, "k"); err != nil {
		t.Fatal(err)
	}
	if n, ok, err := FailReserve(ctx, q, "k", 3, 1002, window); err != nil || !ok || n != 3 {
		t.Fatalf("reserve after release: %d %v %v", n, ok, err)
	}
	if n, err := FailCount(ctx, q, "k", 1000+window, window); err != nil || n != 3 {
		t.Fatalf("count at the window's end: %d %v", n, err)
	}
	if n, err := FailCount(ctx, q, "k", 1001+window, window); err != nil || n != 0 {
		t.Fatalf("count after the window: %d %v", n, err)
	}
	if n, ok, err := FailReserve(ctx, q, "k", 3, 1001+window, window); err != nil || !ok || n != 1 {
		t.Fatalf("reserve in a new window: %d %v %v", n, ok, err)
	}
	if err := FailAdd(ctx, q, "k", 1002+window, window); err != nil {
		t.Fatal(err)
	}
	if n, _ := FailCount(ctx, q, "k", 1002+window, window); n != 2 {
		t.Fatalf("after add: %d", n)
	}
	if err := FailClear(ctx, q, "k"); err != nil {
		t.Fatal(err)
	}
	if n, _ := FailCount(ctx, q, "k", 1002+window, window); n != 0 {
		t.Fatalf("after clear: %d", n)
	}

	// SRP challenges: capped, taken once.
	c := SRPChallenge{ID: "c1", Subject: "u1", Name: "alice", State: "sealed", Expires: 2000}
	if err := PutSRPChallenge(ctx, q, c, 1, 1000); err != nil {
		t.Fatal(err)
	}
	if err := PutSRPChallenge(ctx, q, SRPChallenge{ID: "c2", State: "x", Expires: 2000}, 1, 1000); !errors.Is(err, ErrLimit) {
		t.Fatalf("past the cap: %v", err)
	}
	// An expired one doesn't count against the cap.
	if err := PutSRPChallenge(ctx, q, SRPChallenge{ID: "c3", State: "x", Expires: 2000}, 1, 2001); err != nil {
		t.Fatalf("cap with the other expired: %v", err)
	}
	if got, err := TakeSRPChallenge(ctx, q, "c1"); err != nil || *got != c {
		t.Fatalf("take: %+v %v", got, err)
	}
	if _, err := TakeSRPChallenge(ctx, q, "c1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("taken twice: %v", err)
	}

	// WebAuthn challenges: used once.
	if ok, err := UseChallenge(ctx, q, []byte("ch"), 2000); err != nil || !ok {
		t.Fatalf("first use: %v %v", ok, err)
	}
	if ok, err := UseChallenge(ctx, q, []byte("ch"), 2000); err != nil || ok {
		t.Fatalf("second use: %v %v", ok, err)
	}

	// Codes: a new one replaces the old, expired ones are gone, spent once.
	if err := PutCode(ctx, q, CodeEmail, "a@x", []byte("h1"), 2000); err != nil {
		t.Fatal(err)
	}
	if err := PutCode(ctx, q, CodeEmail, "a@x", []byte("h2"), 2000); err != nil {
		t.Fatal(err)
	}
	if h, err := CodeHash(ctx, q, CodeEmail, "a@x", 1000); err != nil || string(h) != "h2" {
		t.Fatalf("hash: %q %v", h, err)
	}
	if _, err := CodeHash(ctx, q, CodePhone, "a@x", 1000); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other kind: %v", err)
	}
	if _, err := CodeHash(ctx, q, CodeEmail, "a@x", 2001); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired: %v", err)
	}
	if ok, err := SpendCode(ctx, q, CodeEmail, "a@x", []byte("h1")); err != nil || ok {
		t.Fatalf("spend a replaced code: %v %v", ok, err)
	}
	if ok, err := SpendCode(ctx, q, CodeEmail, "a@x", []byte("h2")); err != nil || !ok {
		t.Fatalf("spend: %v %v", ok, err)
	}
	if ok, _ := SpendCode(ctx, q, CodeEmail, "a@x", []byte("h2")); ok {
		t.Fatal("spent twice")
	}

	// The text message budget: max an hour, then a new hour.
	for i := range 2 {
		if ok, err := TakeSMS(ctx, q, "reset", 2, 1000+int64(i)); err != nil || !ok {
			t.Fatalf("sms %d: %v %v", i, ok, err)
		}
	}
	if ok, _ := TakeSMS(ctx, q, "reset", 2, 1002); ok {
		t.Fatal("sms past the cap")
	}
	if ok, _ := TakeSMS(ctx, q, "verify", 2, 1002); !ok {
		t.Fatal("the other budget was spent too")
	}
	if ok, _ := TakeSMS(ctx, q, "reset", 2, 1000+3600); !ok {
		t.Fatal("no new hour")
	}

	// Pruning leaves only what is live.
	if err := FailAdd(ctx, q, "old", 10, window); err != nil {
		t.Fatal(err)
	}
	if err := PruneAuthState(ctx, q, 2001, 100); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := q.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM auth_fail_counters) + (SELECT COUNT(*) FROM srp_challenges)
		+ (SELECT COUNT(*) FROM auth_used_challenges) + (SELECT COUNT(*) FROM auth_codes)`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("left after pruning: %d %v", n, err)
	}
}
