package store

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// A server whose database user cannot set up row-level security does not
// start: the store fails to open, and says what an administrator runs. It
// never opens with row-level security quietly off.
func TestRLSFailsClosed(t *testing.T) {
	dsn := os.Getenv("VAULTDRIVE_TEST_POSTGRES")
	if dsn == "" {
		t.Fatal("VAULTDRIVE_TEST_POSTGRES is not set: the tests need a Postgres server")
	}
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	n := time.Now().UnixNano()
	user := fmt.Sprintf("vdt_rls_%d", n)
	role := user + "_rls"
	schema := fmt.Sprintf("rls_test_%d", n)
	const pw = "rls-test-password"
	// An ordinary user, like deploy/postgres-init's, that may not create roles.
	for _, q := range []string{
		`CREATE ROLE ` + user + ` LOGIN NOSUPERUSER NOCREATEROLE NOCREATEDB NOBYPASSRLS PASSWORD '` + pw + `'`,
		`CREATE SCHEMA ` + schema + ` AUTHORIZATION ` + user,
	} {
		if _, err := admin.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		admin.Exec(`DROP SCHEMA ` + schema + ` CASCADE`)
		admin.Exec(`DROP ROLE IF EXISTS ` + role)
		admin.Exec(`DROP OWNED BY ` + user)
		admin.Exec(`DROP ROLE IF EXISTS ` + user)
	})
	// The test database must let the user connect and create in it.
	var db string
	if err := admin.QueryRow(`SELECT current_database()`).Scan(&db); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(`GRANT CONNECT, TEMPORARY ON DATABASE "` + db + `" TO ` + user); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	u.User = url.UserPassword(user, pw)
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()

	open := func() (*Store, error) {
		st, err := OpenPostgres(u.String())
		if err == nil {
			t.Cleanup(func() { st.Close() })
		}
		return st, err
	}

	// No role, and no right to make one: the store does not open.
	if _, err := open(); err == nil || !strings.Contains(err.Error(), "may not create the role") ||
		!strings.Contains(err.Error(), "CREATE ROLE") {
		t.Fatalf("open without the role: got %v, want a refusal naming the statements to run", err)
	}

	// A role that bypasses row-level security is refused as well.
	if _, err := admin.Exec(`CREATE ROLE ` + role + ` NOLOGIN BYPASSRLS`); err != nil {
		t.Fatal(err)
	}
	if _, err := open(); err == nil || !strings.Contains(err.Error(), "bypasses row-level security") {
		t.Fatalf("open with a role that bypasses it: got %v", err)
	}

	// A role that exists but is not granted to the user, which may not grant it.
	if _, err := admin.Exec(`ALTER ROLE ` + role + ` NOBYPASSRLS`); err != nil {
		t.Fatal(err)
	}
	if _, err := open(); err == nil || !strings.Contains(err.Error(), "is not a member of") {
		t.Fatalf("open without membership: got %v", err)
	}

	// Once an administrator has run what the error says, it opens with
	// row-level security in force.
	if _, err := admin.Exec(`GRANT ` + role + ` TO ` + user); err != nil {
		t.Fatal(err)
	}
	st, err := open()
	if err != nil {
		t.Fatalf("open after the role was granted: %v", err)
	}
	if !st.RLS() {
		t.Fatal("row-level security is not in force")
	}
}

// The scope check reads table names from the statement's text (scope.go).
// Should it ever miss one, the statement still runs as the role its scope
// calls for, never as the owner a system statement left the connection as,
// so row-level security still keeps other organizations' rows out. The
// check no longer misses any shape we know of, so the test makes it miss.
func TestRLSAppliesToTablesTheCheckMisses(t *testing.T) {
	st := openTest(t)
	seedTenant(t, st, "a")
	_, lb, _ := seedTenant(t, st, "b")
	// One connection: each statement below follows a system one on it.
	st.DB.SetMaxOpenConns(1)
	bg := context.Background()
	sys := st.SystemQ("test")
	a := st.With(WithScope(bg, TenantScope("a")))
	none := st.With(bg)
	missed := []string{
		`SELECT COUNT(*) FROM (SELECT DISTINCT l.id FROM users u, links l) x`,
		`UPDATE users SET name = 'x' FROM users u2, links l WHERE l.id = ? AND users.id = 'u-a' AND u2.id = users.id`,
	}
	for _, q := range missed {
		tablesCache.get(q, func(string) []string { return nil }) // the check sees nothing scoped
		t.Cleanup(func() { tablesCache.drop(q) })
	}
	count := func(qq Q) int {
		t.Helper()
		var n int
		if err := sys.QueryRow(`SELECT COUNT(*) FROM links`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if err := qq.QueryRow(`SELECT COUNT(*) FROM (SELECT DISTINCT l.id FROM users u, links l) x`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(a); n != 1 {
		t.Errorf("tenant a, comma join after a system statement: %d links, want its own 1", n)
	}
	if n := count(none); n != 0 {
		t.Errorf("no scope, comma join after a system statement: %d links, want 0", n)
	}
	// A write that reaches another organization's row through a missed
	// table changes nothing.
	if _, err := sys.Exec(`SELECT 1 FROM links`); err != nil {
		t.Fatal(err)
	}
	res, err := a.Exec(`UPDATE users SET name = 'x' FROM users u2, links l WHERE l.id = ? AND users.id = 'u-a' AND u2.id = users.id`, lb)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := res.RowsAffected(); n != 0 {
		t.Errorf("tenant a's update joined tenant b's link: %d rows", n)
	}
}

// ROLLBACK TO SAVEPOINT undoes the role and tenants set since the
// savepoint; the guard does not trust what it set before it, so a tenant
// statement after it still runs as the application role, not as the owner
// a system statement before the savepoint left the transaction as.
func TestRLSAfterRollbackToSavepoint(t *testing.T) {
	st := openTest(t)
	seedTenant(t, st, "a")
	seedTenant(t, st, "b")
	bg := context.Background()
	ta := WithScope(bg, TenantScope("a"))
	sys := System(bg, "test")
	err := st.TxContext(ta, func(tx *sql.Tx) error {
		var n int
		// The savepoint is taken while the transaction runs as the owner.
		if _, err := tx.ExecContext(sys, `SAVEPOINT sp`); err != nil {
			return err
		}
		if err := tx.QueryRow(`SELECT COUNT(*) FROM links`).Scan(&n); err != nil {
			return err
		}
		if _, err := tx.Exec(`ROLLBACK TO SAVEPOINT sp`); err != nil {
			return err
		}
		if err := tx.QueryRow(`SELECT COUNT(*) FROM links`).Scan(&n); err != nil {
			return err
		}
		if n != 1 {
			t.Errorf("tenant a after ROLLBACK TO SAVEPOINT sees %d links, want its own 1", n)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A prepared statement runs with the scope of the context it runs with,
// not the one it was first prepared with.
func TestPreparedStatementTakesItsCallersScope(t *testing.T) {
	st := openTest(t)
	seedTenant(t, st, "a")
	st.DB.SetMaxOpenConns(1)
	stmt, err := st.DB.PrepareContext(System(context.Background(), "test"), `SELECT COUNT(*) FROM links`)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close()
	var n int
	if err := stmt.QueryRow().Scan(&n); err == nil {
		t.Errorf("a statement prepared under a system scope ran without one: %d rows", n)
	}
}

// Moving a user to another organization moves their volumes too, through
// triggers that update volumes the statement does not name. Those
// functions run as their owner (enableRLS makes every trigger function
// SECURITY DEFINER), so the move works from an unscoped or a tenant
// statement, which run as the application role.
func TestTenantMoveTriggersRunAsOwner(t *testing.T) {
	st := openTest(t)
	bg := context.Background()
	sys := st.SystemQ("test")
	var insecure []string
	rows, err := sys.Query(`SELECT p.proname FROM pg_proc p WHERE p.pronamespace = current_schema()::regnamespace
		AND p.prorettype = 'trigger'::regtype AND NOT p.prosecdef`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var f string
		if err := rows.Scan(&f); err != nil {
			t.Fatal(err)
		}
		insecure = append(insecure, f)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	if len(insecure) > 0 {
		t.Errorf("trigger functions not SECURITY DEFINER: %v", insecure)
	}
	for i, q := range []Q{st.With(bg), st.With(WithScope(bg, TenantScope("a", "z")))} {
		tenant := fmt.Sprintf("a%d", i)
		seedTenant(t, st, tenant)
		if _, err := q.Exec(`UPDATE users SET tenant_id = ? WHERE id = ?`, "z", "u-"+tenant); err != nil {
			t.Fatal(err)
		}
		var got string
		if err := sys.QueryRow(`SELECT tenant_id FROM volumes WHERE id = ?`, "v-"+tenant).Scan(&got); err != nil || got != "z" {
			t.Errorf("statement %d: the user's volume has tenant %q after the move, want z (%v)", i, got, err)
		}
	}
}
