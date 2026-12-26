package store

import (
	"context"
	"errors"
	"testing"
)

func TestDriveSettingsAndSearchKey(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	if _, err := q.ExecContext(ctx, `INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0)`); err != nil {
		t.Fatal(err)
	}
	if raw, err := DriveSettings(ctx, q, "u1"); err != nil || raw != "" {
		t.Fatalf("none yet: %q %v", raw, err)
	}
	for _, v := range []string{`{"a":1}`, `{"a":2}`} {
		if err := SetDriveSettings(ctx, q, "u1", v); err != nil {
			t.Fatal(err)
		}
		if raw, err := DriveSettings(ctx, q, "u1"); err != nil || raw != v {
			t.Fatalf("settings: %q %v", raw, err)
		}
	}
	if _, err := GetSearchKey(ctx, q, "u1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no key: %v", err)
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if err := PutSearchKey(gone, q, "u1", SearchKey{"k1", 1}); err != nil {
		t.Fatalf("put after cancel: %v", err)
	}
	if err := PutSearchKey(ctx, q, "u1", SearchKey{"k2", 2}); err != nil {
		t.Fatal(err)
	}
	if k, err := GetSearchKey(ctx, q, "u1"); err != nil || k != (SearchKey{"k2", 2}) {
		t.Fatalf("key: %+v %v", k, err)
	}
}
