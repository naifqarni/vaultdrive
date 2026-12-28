package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestIsUniqueViolation(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	ins := `INSERT INTO organizations(id, created) VALUES('o1',0)`
	if _, err := q.ExecContext(ctx, ins); err != nil {
		t.Fatal(err)
	}
	_, err := q.ExecContext(ctx, ins)
	if !IsUniqueViolation(err) {
		t.Fatalf("duplicate key not recognised: %v", err)
	}
	if c := UniqueViolation(err); c != "organizations_pkey" {
		t.Fatalf("constraint %q", c)
	}
	err = st.TxContext(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, ins)
		return err
	})
	if !IsUniqueViolation(err) {
		t.Fatalf("duplicate key out of a transaction not recognised: %v", err)
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO organizations(id) VALUES('o2')`); err == nil || IsUniqueViolation(err) {
		t.Fatalf("a missing value is not a duplicate: %v", err)
	}
	if IsUniqueViolation(nil) || IsUniqueViolation(errors.New("UNIQUE")) {
		t.Fatal("not a database error")
	}
}
