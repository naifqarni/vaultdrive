package store

import (
	"context"
	"database/sql/driver"
	"strings"
	"sync/atomic"
)

// The guard is a database/sql driver wrapped around the real one (the
// translating Postgres connection, see postgres.go). It sees every
// statement the server runs, with the statement's context, and:
//
//   - fails a statement that names a scoped table (ScopedTables) when neither
//     the statement's context nor its transaction's carries a Scope;
//   - on Postgres, before such a statement, makes the connection's
//     row-level security settings match the scope (rls.go): the application
//     role and the tenants it may see for a tenant scope, the table owner for
//     a system scope. A connection remembers what it last set, so a run of
//     statements for the same tenant costs one round trip in all, not one
//     each; inside a transaction the setting is local to it.
//
// Outside a transaction the settings are the session's, and remembered on
// this side: that is only sound while the Postgres session stays this
// connection's own, from one statement to the next. Direct connections and
// session-mode poolers keep it so; a transaction-mode pooler (PgBouncer
// pool_mode=transaction) does not, and is not supported (docs/storage.md,
// "Connection poolers"; session advisory locks and LISTEN need the same).
//
// The scope of a transaction is the one its context carried when it began
// (Store.TxContext): statements run on *sql.Tx without a context of their
// own still have it.

type guardConnector struct {
	inner driver.Connector
	pg    *rlsConfig
}

func (c *guardConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.inner.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &guardConn{inner: conn, pg: c.pg}, nil
}

func (c *guardConnector) Driver() driver.Driver { return c.inner.Driver() }

// rlsConfig is a Postgres store's row-level security setup, filled in once
// the schema is migrated (enableRLS).
type rlsConfig struct {
	// role is the application role statements run as under a tenant scope;
	// empty while row-level security is not in force.
	role atomic.Pointer[string]
}

func (r *rlsConfig) appRole() string {
	if r == nil {
		return ""
	}
	if p := r.role.Load(); p != nil {
		return *p
	}
	return ""
}

// pgState is what a connection's row-level security settings are.
type pgState struct{ role, tenants, user string }

type guardConn struct {
	inner driver.Conn
	pg    *rlsConfig

	inTx    bool
	txScope Scope

	// The connection's settings as last set: for the session, and inside the
	// current transaction when it changed them locally.
	sess      pgState
	sessKnown bool
	local     pgState
	localSet  bool

	// SetStatements counts the statements run to change the settings, for
	// tests of how often that happens.
	setStatements int
}

// before checks a statement's scope and readies the connection for it.
func (c *guardConn) before(ctx context.Context, q string) error {
	// ROLLBACK TO SAVEPOINT undoes the settings made since the savepoint,
	// so after it what the connection has is not known: the next
	// statement sets its own again.
	if isRollbackTo(q) {
		defer func() { c.sessKnown, c.localSet = false, false }()
	}
	scope := ScopeOf(ctx)
	if scope.IsZero() && c.inTx {
		scope = c.txScope
	}
	if _, err := checkScope(scope, q); err != nil {
		return err
	}
	role := c.pg.appRole()
	if role == "" {
		return nil
	}
	// Every statement runs as the role its scope calls for, whatever tables
	// the text seemed to name: scopedTablesOf reads only the first table
	// after FROM or JOIN, so a comma join or a DELETE ... USING can name a
	// scoped table it does not see, and such a statement must not run as
	// the owner a system statement left the connection as, which bypasses
	// row-level security. A system scope runs as the owner, so that schema
	// changes and maintenance always have the owner's rights; a tenant
	// scope as the application role with its tenants; no scope as the
	// application role with none, so a scoped table the check missed shows
	// no rows and takes no writes. The application role may read and write
	// every table, so other statements are unaffected.
	want := pgState{role: role}
	if _, sys := scope.System(); sys {
		want = pgState{role: "none"}
	} else if !scope.IsZero() {
		want.tenants = strings.Join(scope.tenants, ",")
		want.user = scope.user
	}
	cur, known := c.sess, c.sessKnown
	if c.localSet {
		cur, known = c.local, true
	}
	if known && cur == want {
		return nil
	}
	ex, ok := c.inner.(driver.ExecerContext)
	if !ok {
		return driver.ErrBadConn
	}
	// The values are passed as arguments, never spliced into the text.
	stmt := `SELECT set_config('role', $1, false), set_config('app.tenants', $2, false), set_config('app.user', $3, false)`
	if c.inTx {
		stmt = `SELECT set_config('role', $1, true), set_config('app.tenants', $2, true), set_config('app.user', $3, true)`
	}
	c.setStatements++
	if _, err := ex.ExecContext(ctx, stmt, []driver.NamedValue{
		{Ordinal: 1, Value: want.role}, {Ordinal: 2, Value: want.tenants}, {Ordinal: 3, Value: want.user},
	}); err != nil {
		c.sessKnown, c.localSet = false, false
		return err
	}
	if c.inTx {
		c.local, c.localSet = want, true
	} else {
		c.sess, c.sessKnown = want, true
	}
	return nil
}

func (c *guardConn) Prepare(q string) (driver.Stmt, error) {
	return c.PrepareContext(context.Background(), q)
}

func (c *guardConn) PrepareContext(ctx context.Context, q string) (driver.Stmt, error) {
	var st driver.Stmt
	var err error
	if p, ok := c.inner.(driver.ConnPrepareContext); ok {
		st, err = p.PrepareContext(ctx, q)
	} else {
		st, err = c.inner.Prepare(q)
	}
	if err != nil {
		return nil, err
	}
	return &guardStmt{Stmt: st, c: c, q: q}, nil
}

func (c *guardConn) Close() error { return c.inner.Close() }

func (c *guardConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}

func (c *guardConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	var tx driver.Tx
	var err error
	if b, ok := c.inner.(driver.ConnBeginTx); ok {
		tx, err = b.BeginTx(ctx, opts)
	} else {
		tx, err = c.inner.Begin() //nolint:staticcheck // drivers without BeginTx
	}
	if err != nil {
		return nil, err
	}
	c.inTx, c.txScope, c.localSet = true, ScopeOf(ctx), false
	return &guardTx{inner: tx, c: c}, nil
}

func (c *guardConn) endTx() { c.inTx, c.txScope, c.localSet = false, Scope{}, false }

func (c *guardConn) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	ex, ok := c.inner.(driver.ExecerContext)
	if !ok {
		return nil, driver.ErrSkip
	}
	if err := c.before(ctx, q); err != nil {
		return nil, err
	}
	return ex.ExecContext(ctx, q, args)
}

func (c *guardConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	qr, ok := c.inner.(driver.QueryerContext)
	if !ok {
		return nil, driver.ErrSkip
	}
	if err := c.before(ctx, q); err != nil {
		return nil, err
	}
	return qr.QueryContext(ctx, q, args)
}

func (c *guardConn) Ping(ctx context.Context) error {
	if p, ok := c.inner.(driver.Pinger); ok {
		return p.Ping(ctx)
	}
	return nil
}

func (c *guardConn) ResetSession(ctx context.Context) error {
	if r, ok := c.inner.(driver.SessionResetter); ok {
		return r.ResetSession(ctx)
	}
	return nil
}

func (c *guardConn) IsValid() bool {
	if v, ok := c.inner.(driver.Validator); ok {
		return v.IsValid()
	}
	return true
}

func (c *guardConn) CheckNamedValue(nv *driver.NamedValue) error {
	if ch, ok := c.inner.(driver.NamedValueChecker); ok {
		return ch.CheckNamedValue(nv)
	}
	return driver.ErrSkip
}

type guardTx struct {
	inner driver.Tx
	c     *guardConn
}

func (t *guardTx) Commit() error {
	defer t.c.endTx()
	return t.inner.Commit()
}

func (t *guardTx) Rollback() error {
	defer t.c.endTx()
	return t.inner.Rollback()
}

// isRollbackTo reports a ROLLBACK TO [SAVEPOINT] statement.
func isRollbackTo(q string) bool {
	f := strings.Fields(q)
	return len(f) >= 2 && strings.EqualFold(f[0], "ROLLBACK") && strings.EqualFold(f[1], "TO")
}

// guardStmt is a prepared statement. Its scope is the one it runs with (in
// a transaction, the transaction's when it runs with none), never the one
// it was prepared with: database/sql prepares a statement again on another
// connection with whichever caller's context runs it then, so that scope
// may be another caller's, even a system one.
type guardStmt struct {
	driver.Stmt
	c *guardConn
	q string
}

func (s *guardStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	if err := s.c.before(ctx, s.q); err != nil {
		return nil, err
	}
	if e, ok := s.Stmt.(driver.StmtExecContext); ok {
		return e.ExecContext(ctx, args)
	}
	return s.Stmt.Exec(namedToValues(args)) //nolint:staticcheck // drivers without ExecContext
}

func (s *guardStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	if err := s.c.before(ctx, s.q); err != nil {
		return nil, err
	}
	if e, ok := s.Stmt.(driver.StmtQueryContext); ok {
		return e.QueryContext(ctx, args)
	}
	return s.Stmt.Query(namedToValues(args)) //nolint:staticcheck // drivers without QueryContext
}

func (s *guardStmt) Exec(args []driver.Value) (driver.Result, error) {
	return s.ExecContext(context.Background(), valuesToNamed(args))
}

func (s *guardStmt) Query(args []driver.Value) (driver.Rows, error) {
	return s.QueryContext(context.Background(), valuesToNamed(args))
}

func (s *guardStmt) CheckNamedValue(nv *driver.NamedValue) error {
	if ch, ok := s.Stmt.(driver.NamedValueChecker); ok {
		return ch.CheckNamedValue(nv)
	}
	return s.c.CheckNamedValue(nv)
}

func namedToValues(args []driver.NamedValue) []driver.Value {
	out := make([]driver.Value, len(args))
	for i, a := range args {
		out[i] = a.Value
	}
	return out
}

func valuesToNamed(args []driver.Value) []driver.NamedValue {
	out := make([]driver.NamedValue, len(args))
	for i, a := range args {
		out[i] = driver.NamedValue{Ordinal: i + 1, Value: a}
	}
	return out
}
