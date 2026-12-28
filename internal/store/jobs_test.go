package store

import (
	"context"
	"testing"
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
