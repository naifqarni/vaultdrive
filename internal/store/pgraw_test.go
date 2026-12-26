package store

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// PostgresTx runs as the owner, only under a system scope, and leaves no
// connection behind that could carry its settings into a later query.
func TestPostgresTx(t *testing.T) {
	dsn := os.Getenv("VAULTDRIVE_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("VAULTDRIVE_TEST_POSTGRES is not set")
	}
	st, err := OpenPostgres(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	if err := st.PostgresTx(ctx, pgx.TxOptions{}, func(pgx.Tx) error { return nil }); err == nil || !strings.Contains(err.Error(), "system scope") {
		t.Fatalf("without a scope: %v", err)
	}
	if err := st.PostgresTx(WithScope(ctx, TenantScope("t1")), pgx.TxOptions{}, func(pgx.Tx) error { return nil }); err == nil {
		t.Fatal("ran under an organization's scope")
	}

	sys := System(ctx, "test")
	var owner, role string
	if err := st.DB.QueryRowContext(sys, `SELECT session_user`).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	before := st.DB.Stats().OpenConnections
	err = st.PostgresTx(sys, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		return tx.QueryRow(sys, `SELECT current_user`).Scan(&role)
	})
	if err != nil {
		t.Fatal(err)
	}
	if role != owner {
		t.Fatalf("ran as %q, want the owner %q", role, owner)
	}
	if after := st.DB.Stats().OpenConnections; after > before {
		t.Fatalf("%d connections open after, %d before: the connection went back to the pool", after, before)
	}
	// An error from fn is returned, and the transaction rolled back.
	err = st.PostgresTx(sys, pgx.TxOptions{}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(sys, `CREATE TABLE pgraw_test_rollback(x int)`); err != nil {
			return err
		}
		return context.Canceled
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("fn's error: %v", err)
	}
	var n int
	if err := st.DB.QueryRowContext(sys, `SELECT COUNT(*) FROM pg_class WHERE relname = 'pgraw_test_rollback'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("the table is there after a failed transaction: %d %v", n, err)
	}
}
