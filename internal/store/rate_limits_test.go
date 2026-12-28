package store

import (
	"context"
	"testing"
	"time"
)

func TestTakeToken(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	now := time.Unix(1000, 0)
	// 60 a minute, 3 at once: three pass, the fourth waits a second.
	for i := range 3 {
		if ok, _, err := TakeToken(ctx, q, "b", 60, 3, now); err != nil || !ok {
			t.Fatalf("take %d: %v %v", i, ok, err)
		}
	}
	ok, wait, err := TakeToken(ctx, q, "b", 60, 3, now)
	if err != nil || ok || wait != time.Second {
		t.Fatalf("past the burst: %v %v %v", ok, wait, err)
	}
	if ok, _, _ := TakeToken(ctx, q, "other", 60, 3, now); !ok {
		t.Fatal("another bucket was spent too")
	}
	if ok, _, _ := TakeToken(ctx, q, "b", 60, 3, now.Add(time.Second)); !ok {
		t.Fatal("no token a second later")
	}
	if ok, _, _ := TakeToken(ctx, q, "b", 60, 3, now.Add(time.Second)); ok {
		t.Fatal("two tokens a second later")
	}
	// Full again after the whole burst's time; pruning then leaves nothing.
	if err := PruneRateLimits(ctx, q, now.Add(10*time.Second)); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM rate_limits`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("left: %d %v", n, err)
	}
}
