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
