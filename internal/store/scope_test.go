package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// scopeTestStores returns a fresh store, by database.
func scopeTestStores(t *testing.T) map[string]*Store {
	t.Helper()
	return map[string]*Store{"postgres": openTest(t)}
}

func scopeTestPostgres(t testing.TB) *Store { return openTest(t) }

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
		// One row in each table reached through a public link, a document
		// thread, a revision or an account.
		{`INSERT INTO share_urls(id, share_id, token, creator_email, permissions, flags, url_password_salt, share_password_salt, srp_verifier, srp_modulus_id, share_passphrase_key_packet, password, created) VALUES(?,?,?,'c',4,0,'','','','','','',0)`, []any{"su-" + tenant, share, "tok-" + tenant}},
		{`INSERT INTO share_url_emails(share_url_id, email, created) VALUES(?, 'x@example.com', 0)`, []any{"su-" + tenant}},
		{`INSERT INTO share_url_codes(share_url_id, email, code_hash, expires) VALUES(?, 'x@example.com', 'h', 0)`, []any{"su-" + tenant}},
		{`INSERT INTO share_url_grants(token_hash, share_url_id, email, expires) VALUES(?, ?, 'x@example.com', 0)`, []any{"g-" + tenant, "su-" + tenant}},
		{`INSERT INTO public_sessions(uid, share_url_id, access_hash, expires) VALUES(?, ?, 'h', 0)`, []any{"ps-" + tenant, "su-" + tenant}},
		{`INSERT INTO bookmarks(user_id, share_url_id, address_id, address_key_id, created, modified) VALUES(?, ?, 'a', 'ak', 0, 0)`, []any{user, "su-" + tenant}},
		{`INSERT INTO doc_threads(id, volume_id, link_id, mark, type, state, created, modified) VALUES(?,?,?,'m',1,1,0,0)`, []any{"th-" + tenant, volume, link}},
		{`INSERT INTO doc_comments(id, thread_id, type, content, created, modified) VALUES(?,?,1,'c',0,0)`, []any{"cm-" + tenant, "th-" + tenant}},
		{`INSERT INTO revisions(id, link_id, volume_id, state, created) VALUES(?,?,?,0,0)`, []any{"r-" + tenant, link, volume}},
		{`INSERT INTO upload_activity(revision_id, at) VALUES(?, 0)`, []any{"r-" + tenant}},
		{`INSERT INTO contacts(id, user_id, name, cards, created, modified) VALUES(?,?,'n','[]',0,0)`, []any{"c-" + tenant, user}},
		{`INSERT INTO contact_emails(id, contact_id, user_id, name, email, ord) VALUES(?,?,?,'n','friend@example.com',0)`, []any{"ce-" + tenant, "c-" + tenant, user}},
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

// driveRefs are the columns that point at an organization's drive data:
// a table with one of them, or with a column ending in "_" and one of them
// (cover_link_id, active_revision_id), holds rows of that data.
var driveRefs = []string{
	"volume_id", "share_id", "link_id", "share_url_id", "revision_id",
	"thread_id", "album_id", "commit_id", "block_id", "photo_id", "device_id",
}

// notDriveData are columns named like a driveRefs column that point at
// something else, with the reason. Keep it short: a table here is not
// guarded.
var notDriveData = map[string]string{}

// Every table that holds drive data is listed in ScopedTables: one with a
// column that points at a volume, share, link, public link, revision,
// document thread or the like (driveRefs), and one with a foreign key to a
// scoped table. A new such table fails here until it is listed (and so
// guarded, and on Postgres given a policy) or its column is exempted in
// notDriveData. Tables are read from the migrated schema, not from a list,
// so a migration cannot add one quietly.
func TestScopedTablesCoverVolumeData(t *testing.T) {
	st := openTest(t)
	q := st.SystemQ("test")
	rows, err := q.Query(`SELECT table_name FROM information_schema.tables WHERE table_schema=current_schema() AND table_type='BASE TABLE'`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, n)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	isRef := func(c string) bool {
		for _, r := range driveRefs {
			if c == r || strings.HasSuffix(c, "_"+r) {
				return true
			}
		}
		return false
	}
	for _, table := range tables {
		cols, err := q.Query(`SELECT column_name FROM information_schema.columns WHERE table_schema=current_schema() AND table_name=?`, table)
		if err != nil {
			t.Fatal(err)
		}
		for cols.Next() {
			var c string
			if err := cols.Scan(&c); err != nil {
				t.Fatal(err)
			}
			if !isRef(c) || notDriveData[table+"."+c] != "" {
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
	// Foreign keys into scoped tables, whatever the column is called.
	fks, err := q.Query(`SELECT c.conrelid::regclass::text, c.confrelid::regclass::text FROM pg_constraint c
		WHERE c.contype = 'f' AND c.connamespace = current_schema()::regnamespace`)
	if err != nil {
		t.Fatal(err)
	}
	for fks.Next() {
		var from, to string
		if err := fks.Scan(&from, &to); err != nil {
			t.Fatal(err)
		}
		if _, ok := ScopedTables[to]; !ok {
			continue
		}
		if _, ok := ScopedTables[from]; !ok {
			t.Errorf("table %s has a foreign key to scoped table %s but is not in ScopedTables", from, to)
		}
	}
	fks.Close()
	if err := fks.Err(); err != nil {
		t.Fatal(err)
	}
	// A policy that goes through a parent table is only as tight as the
	// parent's: the parent must have a policy itself, or EXISTS on it would
	// match every organization's rows. users is the one parent without a
	// policy, and the user_id path filters on its tenant_id itself.
	parents := map[string]string{"volume_id": "volumes", "share_id": "shares", "link_id": "links",
		"share_url_id": "share_urls", "thread_id": "doc_threads", "revision_id": "revisions", "user_id": "users", "person": "users"}
	for table, p := range ScopedTables {
		if p.via == "" || p == guardOnly {
			continue
		}
		parent, ok := parents[p.via]
		if !ok {
			t.Errorf("ScopedTables[%s] goes by %s, which this test does not know", table, p.via)
			continue
		}
		if parent == "users" {
			continue
		}
		if pp, ok := ScopedTables[parent]; !ok || pp == guardOnly {
			t.Errorf("ScopedTables[%s] goes through %s, which has no row-level security", table, parent)
		}
	}
	for c := range notDriveData {
		table, _, _ := strings.Cut(c, ".")
		if !slices.Contains(tables, table) {
			t.Errorf("notDriveData names %s, whose table is gone", c)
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
		col := p.via
		if col == "person" {
			col = "user_id"
		}
		var n int
		if err := q.QueryRow(`SELECT COUNT(*) FROM information_schema.columns WHERE table_schema=current_schema() AND table_name=? AND column_name=?`, table, col).Scan(&n); err != nil || n != 1 {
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
	if !st.RLS() {
		t.Fatal("row-level security is off")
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
			if p.via == "person" {
				// No scope here acts for a person: none sees these rows.
				for _, q := range []Q{a, b, ab} {
					if got := count(q, table); got != 0 {
						t.Errorf("%s: %v sees %d rows without acting for a person", table, ScopeOf(q.Context()), got)
					}
				}
				if got := count(sys, table); got != 2 {
					t.Errorf("%s: system scope sees %d rows, want 2", table, got)
				}
				continue
			}
			want := map[string]int{"volumes": 1, "links": 1, "shares": 1, "photo_tags": 1,
				"share_urls": 1, "share_url_emails": 1, "share_url_codes": 1, "share_url_grants": 1, "public_sessions": 1,
				"bookmarks": 1, "doc_threads": 1, "doc_comments": 1, "revisions": 1, "upload_activity": 1}[table]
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
	// Rows reached through a public link, thread, revision or account
	// cannot be planted in, or moved into, another organization's.
	for _, w := range []string{
		`INSERT INTO share_url_emails(share_url_id, email, created) VALUES('su-b', 'y@example.com', 0)`,
		`INSERT INTO public_sessions(uid, share_url_id, access_hash, expires) VALUES('planted', 'su-b', 'h', 0)`,
		`UPDATE public_sessions SET share_url_id='su-b' WHERE uid='ps-a'`,
		`INSERT INTO doc_comments(id, thread_id, type, content, created, modified) VALUES('planted', 'th-b', 1, 'c', 0, 0)`,
		`INSERT INTO upload_activity(revision_id, at) VALUES('r-b', 1) ON CONFLICT(revision_id) DO NOTHING`,
		`INSERT INTO bookmarks(user_id, share_url_id, address_id, address_key_id, created, modified) VALUES('u-b', 'su-a', 'a', 'ak', 0, 0)`,
		`INSERT INTO share_url_codes(share_url_id, email, code_hash, expires) VALUES('su-b', 'y@example.com', 'h', 0)`,
		`INSERT INTO share_url_grants(token_hash, share_url_id, email, expires) VALUES('planted', 'su-b', 'y@example.com', 0)`,
		`UPDATE bookmarks SET user_id='u-b' WHERE user_id='u-a'`,
		`UPDATE doc_comments SET thread_id='th-b' WHERE id='cm-a'`,
	} {
		if _, err := a.Exec(w); err == nil {
			t.Errorf("tenant a wrote into b's rows: %s", w)
		}
	}
	// A session that lost its link (share_url_id '', public.go) shows to
	// no tenant, and a tenant cannot make one: that takes a system scope.
	if _, err := a.Exec(`UPDATE public_sessions SET share_url_id='' WHERE uid='ps-a'`); err == nil {
		t.Error("tenant a ended its link's session without a system scope")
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

// A person's contacts show only to a scope acting for that person, within
// the scope's organizations: not to a colleague in the same organization,
// not to a scope that names the person but not their organization, and no
// one can write contacts into another person's.
func TestPostgresContactsArePerPerson(t *testing.T) {
	st := scopeTestPostgres(t)
	if st == nil {
		t.Skip("VAULTDRIVE_TEST_POSTGRES is not set")
	}
	seedTenant(t, st, "a")
	seedTenant(t, st, "b")
	sys := st.SystemQ("test")
	if _, err := sys.Exec(`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, tenant_id) VALUES('u-a2','u-a2','','','',0,0,'a')`); err != nil {
		t.Fatal(err)
	}
	st.DB.SetMaxOpenConns(1)
	bg := context.Background()
	as := func(scope Scope) Q { return st.With(WithScope(bg, scope)) }
	count := func(q Q, table string) int {
		t.Helper()
		var n int
		if err := q.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
			t.Fatalf("count %s under %v: %v", table, ScopeOf(q.Context()), err)
		}
		return n
	}
	for _, c := range []struct {
		scope Scope
		want  int
	}{
		{TenantScope("a").ForPerson("u-a"), 1},
		{TenantScope("a", "b").ForPerson("u-a"), 1},
		{TenantScope("a").ForPerson("u-a2"), 0}, // a colleague
		{TenantScope("b").ForPerson("u-a"), 0},  // the person, outside their organization
		{TenantScope("a"), 0},                   // the organization, for no one
		{TenantScope("b").ForPerson("u-b"), 1},
	} {
		for _, table := range []string{"contacts", "contact_emails"} {
			if got := count(as(c.scope), table); got != c.want {
				t.Errorf("%s under %v: %d rows, want %d", table, c.scope, got, c.want)
			}
		}
	}
	// Switching person on one connection takes effect at once, inside
	// transactions too.
	if err := st.TxContext(WithScope(bg, TenantScope("a").ForPerson("u-a2")), func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM contact_emails`).Scan(&n); err != nil || n != 0 {
			return fmt.Errorf("colleague's transaction sees %d: %v", n, err)
		}
		return nil
	}); err != nil {
		t.Error(err)
	}
	if got := count(as(TenantScope("a").ForPerson("u-a")), "contacts"); got != 1 {
		t.Errorf("after a colleague's transaction, u-a sees %d contacts", got)
	}
	me := as(TenantScope("a").ForPerson("u-a2"))
	for _, w := range []string{
		`INSERT INTO contacts(id, user_id, name, cards, created, modified) VALUES('planted','u-a','n','[]',0,0)`,
		`INSERT INTO contact_emails(id, contact_id, user_id, name, email, ord) VALUES('planted','c-a','u-a','n','x@example.com',0)`,
		`UPDATE contacts SET user_id='u-a' WHERE id='mine'`,
	} {
		if _, err := me.Exec(`INSERT INTO contacts(id, user_id, name, cards, created, modified) VALUES('mine','u-a2','n','[]',0,0) ON CONFLICT DO NOTHING`); err != nil {
			t.Fatal(err)
		}
		if _, err := me.Exec(w); err == nil {
			t.Errorf("a colleague wrote another person's contacts: %s", w)
		}
	}
	for _, w := range []string{`UPDATE contacts SET name='x' WHERE id='c-a'`, `DELETE FROM contact_emails WHERE id='ce-a'`} {
		res, err := me.Exec(w)
		if err != nil {
			t.Fatal(err)
		}
		if n, _ := res.RowsAffected(); n != 0 {
			t.Errorf("a colleague changed %d of another person's rows: %s", n, w)
		}
	}
	// A system scope stays one: ForPerson does not narrow it.
	if got := count(st.With(WithScope(bg, SystemScope("test").ForPerson("u-a"))), "contacts"); got != 3 {
		t.Errorf("system scope with a person sees %d contacts, want 3", got)
	}
}
