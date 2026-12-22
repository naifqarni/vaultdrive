package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// scopeTestStores returns a fresh SQLite store, and a fresh Postgres schema
// when VAULTDRIVE_TEST_POSTGRES is set.
func scopeTestStores(t *testing.T) map[string]*Store {
	t.Helper()
	out := map[string]*Store{}
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	out["sqlite"] = st
	if pg := scopeTestPostgres(t); pg != nil {
		out["postgres"] = pg
	}
	return out
}

func scopeTestPostgres(t testing.TB) *Store {
	t.Helper()
	dsn := os.Getenv("VAULTDRIVE_TEST_POSTGRES")
	if dsn == "" {
		return nil
	}
	admin, err := OpenPostgres(dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("scope_test_%d", time.Now().UnixNano())
	if _, err := admin.SystemQ("test").Exec(`CREATE SCHEMA ` + schema); err != nil {
		t.Fatal(err)
	}
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	st, err := OpenPostgres(dsn + sep + "search_path=" + schema)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		st.Close()
		admin.SystemQ("test").Exec(`DROP SCHEMA ` + schema + ` CASCADE`)
		admin.Close()
	})
	return st
}

// seedTenant adds a user in tenant, with a volume, a folder and a share of
// that folder, and returns the volume, link and share IDs.
func seedTenant(t testing.TB, st *Store, tenant string) (volume, link, share string) {
	t.Helper()
	q := st.SystemQ("test: seed")
	user, volume, link, share := "u-"+tenant, "v-"+tenant, "l-"+tenant, "s-"+tenant
	for _, s := range []struct {
		q    string
		args []any
	}{
		{`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, tenant_id) VALUES(?,?,'','','',0,0,?)`, []any{user, user, tenant}},
		{`INSERT INTO volumes(id, user_id, state, share_id, created, modified) VALUES(?,?,1,?,0,0)`, []any{volume, user, share}},
		{`INSERT INTO links(id, volume_id, type, state, name, node_key, node_passphrase, node_passphrase_sig, created, modified) VALUES(?,?,1,1,'n','k','p','s',0,0)`, []any{link, volume}},
		{`INSERT INTO shares(id, volume_id, type, link_id, creator, address_id, address_key_id, key, passphrase, passphrase_sig, created) VALUES(?,?,1,?,'c','a','ak','k','p','s',0)`, []any{share, volume, link}},
		{`INSERT INTO photo_tags(link_id, tag) VALUES(?, 1)`, []any{link}},
	} {
		if _, err := q.Exec(s.q, s.args...); err != nil {
			t.Fatalf("seed %s: %s: %v", tenant, s.q, err)
		}
	}
	var got string
	if err := q.QueryRow(`SELECT tenant_id FROM volumes WHERE id=?`, volume).Scan(&got); err != nil || got != tenant {
		t.Fatalf("volume of %s has tenant %q: %v", tenant, got, err)
	}
	return volume, link, share
}

// rowsErr is the error of a query, closing its rows.
func rowsErr(rows *sql.Rows, err error) error {
	if err != nil {
		return err
	}
	rows.Close()
	return rows.Err()
}

// A statement on organization data without a scope fails before it reaches
// the database, whichever way it is run.
func TestQueryWithoutScopeFails(t *testing.T) {
	for name, st := range scopeTestStores(t) {
		t.Run(name, func(t *testing.T) {
			seedTenant(t, st, "a")
			bg := context.Background()
			db := st.DB
			want := func(what string, err error) {
				t.Helper()
				if !errors.Is(err, ErrNoScope) {
					t.Errorf("%s without a scope: got %v, want ErrNoScope", what, err)
				}
			}
			var n int
			want("QueryRow", db.QueryRow(`SELECT COUNT(*) FROM links`).Scan(&n))
			want("Query", rowsErr(db.Query(`SELECT id FROM volumes`)))
			_, err := db.Exec(`UPDATE links SET name='x'`)
			want("Exec", err)
			want("join", db.QueryRow(`SELECT COUNT(*) FROM users u JOIN volumes v ON v.user_id=u.id`).Scan(&n))
			want("subquery", db.QueryRow(`SELECT COUNT(*) FROM users WHERE id IN (SELECT user_id FROM volumes)`).Scan(&n))
			want("lower case", db.QueryRow(`select count(*) from Links`).Scan(&n))
			want("link_id table", db.QueryRow(`SELECT COUNT(*) FROM photo_tags`).Scan(&n))
			_, err = db.Prepare(`SELECT id FROM links WHERE id=?`)
			if err == nil {
				stmt, _ := db.Prepare(`SELECT id FROM links WHERE id=?`)
				err = rowsErr(stmt.Query("l-a"))
				stmt.Close()
			}
			want("prepared statement", err)

			// A transaction takes its scope from the context it began with.
			tx, err := db.BeginTx(bg, nil)
			if err != nil {
				t.Fatal(err)
			}
			want("transaction", tx.QueryRow(`SELECT COUNT(*) FROM links`).Scan(&n))
			tx.Rollback()
			want("store transaction", st.TxContext(bg, func(tx *sql.Tx) error {
				return tx.QueryRow(`SELECT COUNT(*) FROM shares`).Scan(&n)
			}))

			// The error names the tables, so it points at the code.
			err = db.QueryRow(`SELECT COUNT(*) FROM links l JOIN shares s ON s.link_id=l.id`).Scan(&n)
			if err == nil || !strings.Contains(err.Error(), "links, shares") {
				t.Errorf("error does not name the tables: %v", err)
			}

			// Tables outside organization data need no scope.
			if err := db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n); err != nil || n != 1 {
				t.Errorf("users without a scope: %d %v", n, err)
			}
			// Nothing ran: the update above changed no name.
			var name string
			if err := st.SystemQ("test").QueryRow(`SELECT name FROM links WHERE id='l-a'`).Scan(&name); err != nil || name != "n" {
				t.Errorf("unscoped update ran: %q %v", name, err)
			}

			// With a scope the same statements run.
			a := st.With(WithScope(bg, TenantScope("a")))
			if err := a.QueryRow(`SELECT COUNT(*) FROM links WHERE volume_id=?`, "v-a").Scan(&n); err != nil || n != 1 {
				t.Errorf("tenant scope: %d %v", n, err)
			}
			if err := st.TxContext(WithScope(bg, TenantScope("a")), func(tx *sql.Tx) error {
				return tx.QueryRow(`SELECT COUNT(*) FROM shares WHERE volume_id='v-a'`).Scan(&n)
			}); err != nil || n != 1 {
				t.Errorf("tenant scope in a transaction: %d %v", n, err)
			}
			if err := st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM links`).Scan(&n); err != nil || n != 1 {
				t.Errorf("system scope: %d %v", n, err)
			}
			// Q's context methods run with Q's scope; the call's context
			// gives only its cancellation.
			if err := a.QueryRowContext(bg, `SELECT COUNT(*) FROM volumes WHERE id='v-a'`).Scan(&n); err != nil || n != 1 {
				t.Errorf("Q.QueryRowContext: %d %v", n, err)
			}
		})
	}
}

func TestTenantScope(t *testing.T) {
	if s := TenantScope(""); !s.IsZero() {
		t.Errorf("TenantScope(\"\") = %v, want no scope", s)
	}
	s := TenantScope("b", "a", "", "b")
	if got := strings.Join(s.Tenants(), ","); got != "a,b" || s.String() != "tenants(a,b)" {
		t.Errorf("TenantScope = %v", s)
	}
	if r, ok := SystemScope("gc").System(); !ok || r != "gc" {
		t.Errorf("SystemScope: %q %v", r, ok)
	}
	if _, ok := s.System(); ok {
		t.Error("tenant scope reports system")
	}
}

// Every table that holds a volume's, share's or link's rows is listed in
// ScopedTables. A new table with such a column fails here until it is
// listed (and so guarded, and on Postgres given a policy) or exempted.
func TestScopedTablesCoverVolumeData(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	q := st.SystemQ("test")
	rows, err := q.Query(`SELECT name FROM sqlite_master WHERE type='table'`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var n string
		rows.Scan(&n)
		tables = append(tables, n)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, table := range tables {
		cols, err := q.Query(`SELECT name FROM pragma_table_info(?)`, table)
		if err != nil {
			t.Fatal(err)
		}
		for cols.Next() {
			var c string
			cols.Scan(&c)
			if c != "volume_id" && c != "share_id" && c != "link_id" {
				continue
			}
			if _, ok := ScopedTables[table]; !ok {
				t.Errorf("table %s has a %s column but is not in ScopedTables", table, c)
			}
		}
		cols.Close()
		if err := cols.Err(); err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range tables {
		if strings.HasPrefix(table, "calendar") || strings.HasPrefix(table, "contact") || table == "labels" {
			if _, ok := ScopedTables[table]; !ok {
				t.Errorf("table %s holds calendar or contact data but is not in ScopedTables", table)
			}
		}
	}
	for table, p := range ScopedTables {
		if p.via == "" || p == guardOnly {
			continue
		}
		var n int
		if err := q.QueryRow(`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name=?`, table, p.via).Scan(&n); err != nil || n != 1 {
			t.Errorf("ScopedTables[%s] goes by %s, which the table lacks", table, p.via)
		}
	}
}

// On Postgres, row-level security hides other organizations' rows from a
// statement that forgot its tenant filter, and refuses writes into them.
func TestPostgresRowLevelSecurity(t *testing.T) {
	st := scopeTestPostgres(t)
	if st == nil {
		t.Skip("VAULTDRIVE_TEST_POSTGRES is not set")
	}
	if on, why := st.RLS(); !on {
		t.Fatalf("row-level security is off: %s", why)
	}
	seedTenant(t, st, "a")
	vb, lb, sb := seedTenant(t, st, "b")
	// One connection, so every scope change below reuses it.
	st.DB.SetMaxOpenConns(1)
	bg := context.Background()
	a := st.With(WithScope(bg, TenantScope("a")))
	b := st.With(WithScope(bg, TenantScope("b")))
	ab := st.With(WithScope(bg, TenantScope("a", "b")))
	sys := st.SystemQ("test")

	count := func(q Q, table string) int {
		t.Helper()
		var n int
		if err := q.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
			t.Fatalf("count %s under %v: %v", table, ScopeOf(q.Context()), err)
		}
		return n
	}
	for i := 0; i < 2; i++ {
		for table, p := range ScopedTables {
			if p == guardOnly {
				continue // no row-level security
			}
			want := map[string]int{"volumes": 1, "links": 1, "shares": 1, "photo_tags": 1}[table]
			if got := count(a, table); got != want {
				t.Errorf("%s: tenant a sees %d rows, want %d", table, got, want)
			}
			if got := count(b, table); got != want {
				t.Errorf("%s: tenant b sees %d rows, want %d", table, got, want)
			}
			if got := count(ab, table); got != 2*want {
				t.Errorf("%s: tenants a and b see %d rows, want %d", table, got, 2*want)
			}
			if got := count(sys, table); got != 2*want {
				t.Errorf("%s: system scope sees %d rows, want %d", table, got, 2*want)
			}
		}
	}
	// A system Q stays a system scope when handed a request's context.
	var all int
	if err := sys.QueryRowContext(WithScope(bg, TenantScope("a")), `SELECT COUNT(*) FROM volumes`).Scan(&all); err != nil || all != 2 {
		t.Errorf("system Q with a tenant context sees %d volumes: %v", all, err)
	}
	var id string
	if err := a.QueryRow(`SELECT id FROM links WHERE id=?`, lb).Scan(&id); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("tenant a read b's link by id: %q %v", id, err)
	}
	res, err := a.Exec(`UPDATE links SET name='taken' WHERE id=?`, lb)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := res.RowsAffected(); n != 0 {
		t.Errorf("tenant a updated %d of b's links", n)
	}
	res, err = a.Exec(`DELETE FROM shares WHERE id=?`, sb)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := res.RowsAffected(); n != 0 {
		t.Errorf("tenant a deleted %d of b's shares", n)
	}
	if _, err := a.Exec(`INSERT INTO links(id, volume_id, type, state, name, node_key, node_passphrase, node_passphrase_sig, created, modified) VALUES('planted',?,1,1,'n','k','p','s',0,0)`, vb); err == nil {
		t.Error("tenant a put a link into b's volume")
	}
	if _, err := a.Exec(`UPDATE volumes SET tenant_id='b' WHERE id='v-a'`); err == nil {
		t.Error("tenant a moved its volume into b")
	}
	// A transaction keeps its scope, and the next statement on the same
	// connection gets its own.
	if err := st.TxContext(WithScope(bg, TenantScope("b")), func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM links`).Scan(&n); err != nil || n != 1 {
			return fmt.Errorf("links in b's transaction: %d %v", n, err)
		}
		return tx.QueryRow(`SELECT id FROM links`).Scan(&id)
	}); err != nil || id != lb {
		t.Errorf("transaction under b: %q %v", id, err)
	}
	if got := count(a, "links"); got != 1 {
		t.Errorf("after b's transaction, tenant a sees %d links", got)
	}
	if got := count(sys, "links"); got != 2 {
		t.Errorf("after b's transaction, system scope sees %d links", got)
	}
	// b's data is unchanged.
	var name string
	if err := sys.QueryRow(`SELECT name FROM links WHERE id=?`, lb).Scan(&name); err != nil || name != "n" {
		t.Errorf("b's link: %q %v", name, err)
	}
}

// BenchmarkScopedQuery measures a point read of a scoped table through the
// guard. Set VAULTDRIVE_TEST_POSTGRES to run it on Postgres too, where
// "switching" alternates two tenants on one connection, so each read also
// changes the connection's role and tenants.
func BenchmarkScopedQuery(b *testing.B) {
	for name, st := range map[string]func() *Store{
		"sqlite": func() *Store {
			st, err := Open(b.TempDir())
			if err != nil {
				b.Fatal(err)
			}
			return st
		},
		"postgres": func() *Store { return scopeTestPostgres(b) },
	} {
		st := st()
		if st == nil {
			continue
		}
		seedTenant(b, st, "a")
		seedTenant(b, st, "b")
		st.DB.SetMaxOpenConns(1)
		bg := context.Background()
		qa := st.With(WithScope(bg, TenantScope("a")))
		qb := st.With(WithScope(bg, TenantScope("b")))
		read := func(q Q, id string) {
			var n string
			if err := q.QueryRow(`SELECT name FROM links WHERE id=?`, id).Scan(&n); err != nil {
				b.Fatal(err)
			}
		}
		b.Run(name+"/same-tenant", func(b *testing.B) {
			for b.Loop() {
				read(qa, "l-a")
			}
		})
		b.Run(name+"/system", func(b *testing.B) {
			sys := st.SystemQ("benchmark")
			for b.Loop() {
				read(sys, "l-a")
			}
		})
		b.Run(name+"/switching", func(b *testing.B) {
			i := 0
			for b.Loop() {
				if i++; i%2 == 0 {
					read(qa, "l-a")
				} else {
					read(qb, "l-b")
				}
			}
		})
	}
}
