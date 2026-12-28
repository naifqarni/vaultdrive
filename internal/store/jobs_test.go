package store

import (
	"context"
	"testing"
	"time"
)

func TestTryJob(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	inner := false
	ran, err := st.TryJob(ctx, "j", func(ctx context.Context) error {
		// While it runs, the same job is skipped (another server's round).
		r, err := st.TryJob(ctx, "j", func(context.Context) error { inner = true; return nil })
		if err != nil || r {
			t.Fatalf("second run: %v %v", r, err)
		}
		// Another job is not.
		r, err = st.TryJob(ctx, "other", func(context.Context) error { return nil })
		if err != nil || !r {
			t.Fatalf("other job: %v %v", r, err)
		}
		return nil
	})
	if err != nil || !ran || inner {
		t.Fatalf("first run: %v %v %v", ran, err, inner)
	}
	// Released afterwards.
	if ran, err := st.TryJob(ctx, "j", func(context.Context) error { return nil }); err != nil || !ran {
		t.Fatalf("after: %v %v", ran, err)
	}
}

func TestLockSession(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	release, err := st.LockSession(ctx, "k", nil)
	if err != nil {
		t.Fatal(err)
	}
	// Another holder waits until it is released (here: until its wait ends).
	short, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	if _, err := st.LockSession(short, "k", nil); err == nil {
		t.Fatal("took a held lock")
	}
	// Another key is free.
	other, err := st.LockSession(ctx, "other", nil)
	if err != nil {
		t.Fatal(err)
	}
	other()
	release()
	again, err := st.LockSession(ctx, "k", nil)
	if err != nil {
		t.Fatalf("after release: %v", err)
	}
	again()

	// With every slot taken, a new lock waits for one.
	slots := make(chan struct{}, 1)
	r1, err := st.LockSession(ctx, "a", slots)
	if err != nil {
		t.Fatal(err)
	}
	short2, cancel2 := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel2()
	if _, err := st.LockSession(short2, "b", slots); err == nil {
		t.Fatal("took a lock with no slot free")
	}
	r1()
	r2, err := st.LockSession(ctx, "b", slots)
	if err != nil {
		t.Fatalf("slot after release: %v", err)
	}
	r2()
}

// Locks, jobs and listeners keep connections outside the pool: with a pool
// of one, the statements run while they are held still get a connection.
func TestHeldConnectionsLeaveThePool(t *testing.T) {
	st := openTest(t)
	st.DB.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	listening := make(chan struct{})
	lctx, stop := context.WithCancel(ctx)
	defer stop()
	go st.Listen(lctx, "held_test", func() { close(listening) }, func(string) {})
	<-listening
	release, err := st.LockSession(ctx, "held", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ran, err := st.TryJob(ctx, "held", func(ctx context.Context) error {
		var n int
		return st.DB.QueryRowContext(ctx, `SELECT 1`).Scan(&n)
	})
	if err != nil || !ran {
		t.Fatalf("job with the pool's one connection: %v %v", ran, err)
	}
}

// A wait given up on ends its backend too, not only its connection.
func TestLockSessionGivenUpEndsBackend(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	release, err := st.LockSession(ctx, "given-up", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	short, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	if _, err := st.LockSession(short, "given-up", nil); err == nil {
		t.Fatal("took a held lock")
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		var waiting int
		if err := st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM pg_stat_activity
			WHERE datname=current_database() AND application_name='vaultdrive: lock' AND wait_event_type='Lock'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d backends still wait for the lock", waiting)
		}
		time.Sleep(100 * time.Millisecond)
	}
}
