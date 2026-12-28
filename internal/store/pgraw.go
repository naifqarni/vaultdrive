package store

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// PostgresTx runs fn in a transaction on a Postgres connection of its own,
// with pgx's full interface (COPY in particular), as the database owner.
// It is for whole-database work that the SQL-text guard cannot follow, so
// it runs only under a system scope (System), the same rule the guard
// applies to statements that cross organizations.
//
// The transaction sets the owner's role with SET LOCAL, so the connection's
// session settings (its role and tenants, as the guard last set them) are
// back as they were when it ends. The connection is closed afterwards all
// the same, so that nothing fn did can carry over to a later query.
func (s *Store) PostgresTx(ctx context.Context, opts pgx.TxOptions, fn func(pgx.Tx) error) error {
	if s.Dialect != "postgres" {
		return errors.New("store: this needs Postgres")
	}
	reason, ok := ScopeOf(ctx).System()
	if !ok {
		return errors.New("store: PostgresTx runs only under a system scope")
	}
	conn, err := s.DB.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	var fnErr error
	rawErr := conn.Raw(func(dc any) error {
		g, ok := dc.(*guardConn)
		if !ok {
			fnErr = fmt.Errorf("store: unexpected connection type %T", dc)
			return driver.ErrBadConn
		}
		pc, ok := g.inner.(*pgConn)
		if !ok {
			fnErr = fmt.Errorf("store: unexpected connection type %T", g.inner)
			return driver.ErrBadConn
		}
		fnErr = runPostgresTx(ctx, pc.Conn.Conn(), opts, reason, fn)
		// Returning ErrBadConn makes database/sql close the connection
		// instead of putting it back in the pool.
		return driver.ErrBadConn
	})
	if fnErr != nil {
		return fnErr
	}
	if rawErr != nil && !errors.Is(rawErr, driver.ErrBadConn) {
		return rawErr
	}
	return nil
}

func runPostgresTx(ctx context.Context, c *pgx.Conn, opts pgx.TxOptions, reason string, fn func(pgx.Tx) error) error {
	tx, err := c.BeginTx(ctx, opts)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	// The owner's rights, for this transaction only. app.tenants and
	// app.user are cleared as well: the owner is not bound by row-level security, but nothing
	// should read a stale value either.
	if _, err := tx.Exec(ctx, `SELECT set_config('role', 'none', true), set_config('app.tenants', '', true), set_config('app.user', '', true), set_config('application_name', $1, true)`,
		"vaultdrive: "+reason); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
