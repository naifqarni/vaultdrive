package store

import (
	"context"
	"errors"
	"testing"
)

func TestClaimOrgReminder(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	if _, err := q.ExecContext(ctx, `INSERT INTO organizations(id, name, settings, created) VALUES('o1', 'Org', '{"Keep":"me"}', 0)`); err != nil {
		t.Fatal(err)
	}
	settings := func() string {
		var s string
		if err := q.QueryRowContext(ctx, `SELECT settings FROM organizations WHERE id='o1'`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	for _, c := range []struct {
		now  int64
		want bool
	}{{1000, true}, {1000 + 3599, false}, {1000 + 3600, true}} {
		got, err := ClaimOrgReminder(ctx, q, "o1", "_Reminded2FA", c.now, 3600)
		if err != nil || got != c.want {
			t.Fatalf("at %d: %v %v, want %v", c.now, got, err, c.want)
		}
	}
	if s := settings(); s != `{"Keep": "me", "_Reminded2FA": 4600}` {
		t.Fatalf("settings: %s", s)
	}
	// Another kind has its own hour.
	if got, err := ClaimOrgReminder(ctx, q, "o1", "_RemindedRecovery", 4600, 3600); err != nil || !got {
		t.Fatalf("other kind: %v %v", got, err)
	}
	// Settings that are not JSON are an error, never overwritten.
	if _, err := q.ExecContext(ctx, `UPDATE organizations SET settings='not json' WHERE id='o1'`); err != nil {
		t.Fatal(err)
	}
	if _, err := ClaimOrgReminder(ctx, q, "o1", "_Reminded2FA", 99999, 3600); err == nil {
		t.Fatal("claimed over settings that are not JSON")
	}
	if s := settings(); s != "not json" {
		t.Fatalf("settings changed: %s", s)
	}
	if _, err := OrgName(ctx, q, "none"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing organization: %v", err)
	}
}
