package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
)

// The hash of migrations/0001_baseline.sql. Existing databases are adopted
// by comparing them with the baseline, so it must never change: add a new
// migration instead (docs/storage.md, "Changing the schema").
const baselineSHA256 = "82a322816ff5844d4da579c205e95cce0eca3fdb11cd1f020a3fca718a6c4d29"

func TestBaselineUnchanged(t *testing.T) {
	b, err := migrationFiles.ReadFile("migrations/0001_baseline.sql")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	if got := hex.EncodeToString(sum[:]); got != baselineSHA256 {
		t.Fatalf("migrations/0001_baseline.sql changed (sha256 %s). Never edit an applied migration: "+
			"put the change in a new file, migrations/YYYYMMDDHHMMSS_<name>.sql. See docs/storage.md.", got)
	}
}

func mustLatest(t *testing.T) int {
	t.Helper()
	all, err := Migrations()
	if err != nil {
		t.Fatal(err)
	}
	return len(all)
}

// mustNewest is the ID of the newest migration.
func mustNewest(t *testing.T) int64 {
	t.Helper()
	all, err := Migrations()
	if err != nil {
		t.Fatal(err)
	}
	return all[len(all)-1].Version
}

func TestMigrationsNumbered(t *testing.T) {
	all, err := Migrations()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) == 0 || all[0].Name != "baseline" {
		t.Fatalf("first migration must be 0001_baseline.sql, got %+v", all)
	}
	for _, m := range all {
		if strings.TrimSpace(m.SQL) == "" {
			t.Errorf("%04d_%s.sql is empty", m.Version, m.Name)
		}
	}
}

func TestFreshDatabase(t *testing.T) {
	dir := t.TempDir()
	called := false
	s, err := OpenWith(dir, Options{BeforeMigrate: func(*Store, []Migration) error { called = true; return nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if called {
		t.Error("BeforeMigrate ran for a new, empty database")
	}
	if v, _ := s.Version(); v != mustNewest(t) {
		t.Fatalf("version %d, want %d", v, mustNewest(t))
	}
	if p, _ := s.Pending(); len(p) != 0 {
		t.Fatalf("pending after open: %+v", p)
	}
}

func TestReopenRunsNothing(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = OpenWith(dir, Options{BeforeMigrate: func(*Store, []Migration) error {
		t.Error("BeforeMigrate ran on an up-to-date database")
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var n int
	s.DB.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&n)
	if n != mustLatest(t) {
		t.Fatalf("%d rows in schema_migrations, want %d", n, mustLatest(t))
	}
}

// TestUpgradeLegacyDatabase opens a database made by vaultdrive's first
// commit, with data in it, and checks that it ends up with exactly the
// schema of a new database and that nothing was lost.
func TestUpgradeLegacyDatabase(t *testing.T) {
	dir := t.TempDir()
	legacy, err := os.ReadFile(filepath.Join("testdata", "schema_bf45e58.sql"))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "drive.db"))
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		string(legacy),
		`INSERT INTO meta(k,v) VALUES('session-secret', x'0102')`,
		`INSERT INTO users VALUES('u1','alice','Alice',x'aa',x'bb','salt',1073741824,1700000000)`,
		`INSERT INTO addresses VALUES('a1','u1','alice@example.com',1)`,
		`INSERT INTO volumes VALUES('v1','u1',1,'s1',1700000000,1700000000)`,
		`INSERT INTO shares VALUES('s1','v1',1,'l1','alice@example.com','a1','k1','KEY','PASS','SIG',1700000000)`,
		`INSERT INTO links(id,volume_id,parent_id,type,state,name,node_key,node_passphrase,node_passphrase_sig,created,modified)
		 VALUES('l1','v1',NULL,1,1,'root','NK','NP','NPS',1700000000,1700000000)`,
		`INSERT INTO events(volume_id,type,link_id,trashed,created) VALUES('v1',1,'l1',0,1700000000)`,
	} {
		if _, err := raw.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	raw.Close()

	var gotPending []Migration
	s, err := OpenWith(dir, Options{BeforeMigrate: func(_ *Store, p []Migration) error { gotPending = p; return nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if len(gotPending) != mustLatest(t) || gotPending[0].Version != 1 {
		t.Fatalf("BeforeMigrate got %d migrations, want all %d", len(gotPending), mustLatest(t))
	}
	if v, _ := s.Version(); v != mustNewest(t) {
		t.Fatalf("version %d after upgrade, want %d", v, mustNewest(t))
	}

	// Same tables, columns and indexes as a database created today.
	fresh, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	if got, want := describe(t, s.DB), describe(t, fresh.DB); !reflect.DeepEqual(got, want) {
		for k := range want {
			if !reflect.DeepEqual(got[k], want[k]) {
				t.Errorf("%s: upgraded %v, new %v", k, got[k], want[k])
			}
		}
		for k := range got {
			if _, ok := want[k]; !ok {
				t.Errorf("%s: only in the upgraded database", k)
			}
		}
	}

	// The old rows are all there, and columns added later read as defaults.
	var name, email, key string
	var editors int
	var pkp sql.NullString
	if err := s.SystemQ("test").QueryRow(`SELECT u.name, a.email, sh.key, sh.editors_can_share, sh.passphrase_key_packet
		FROM users u JOIN addresses a ON a.user_id=u.id JOIN volumes v ON v.user_id=u.id JOIN shares sh ON sh.volume_id=v.id`).
		Scan(&name, &email, &key, &editors, &pkp); err != nil {
		t.Fatal(err)
	}
	if name != "alice" || email != "alice@example.com" || key != "KEY" || editors != 0 || pkp.Valid {
		t.Fatalf("got %q %q %q %d %v", name, email, key, editors, pkp)
	}
	var secret []byte
	if err := s.DB.QueryRow(`SELECT v FROM meta WHERE k='session-secret'`).Scan(&secret); err != nil || len(secret) != 2 {
		t.Fatalf("meta lost: %v %x", err, secret)
	}
	var links, events int
	s.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM links`).Scan(&links)
	s.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM events`).Scan(&events)
	if links != 1 || events != 1 {
		t.Fatalf("links %d events %d", links, events)
	}
	// Tables added since then work.
	if _, err := s.DB.Exec(`INSERT INTO drive_settings(user_id, settings) VALUES('u1','{}')`); err != nil {
		t.Fatal(err)
	}
}

// describe lists every table's columns (name, type, not null, default) and
// every index's columns.
func describe(t *testing.T, db *sql.DB) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	rows, err := db.Query(`SELECT type, name, tbl_name FROM sqlite_master WHERE type IN ('table','index') AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		t.Fatal(err)
	}
	type obj struct{ typ, name, table string }
	var objs []obj
	for rows.Next() {
		var o obj
		rows.Scan(&o.typ, &o.name, &o.table)
		objs = append(objs, o)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	for _, o := range objs {
		key := o.typ + " " + o.name
		if o.typ == "index" {
			r, err := db.Query(`SELECT name FROM pragma_index_info(?) ORDER BY seqno`, o.name)
			if err != nil {
				t.Fatal(err)
			}
			for r.Next() {
				var c string
				r.Scan(&c)
				out[key] = append(out[key], c)
			}
			if err := r.Err(); err != nil {
				t.Fatal(err)
			}
			r.Close()
			continue
		}
		r, err := db.Query(`SELECT name, type, "notnull" FROM pragma_table_info(?)`, o.name)
		if err != nil {
			t.Fatal(err)
		}
		for r.Next() {
			var c, typ string
			var nn int
			r.Scan(&c, &typ, &nn)
			// Column order and the defaults given to adopted NOT NULL columns
			// may differ; names, types and nullability must not.
			out[key] = append(out[key], c+" "+typ+map[int]string{0: "", 1: " NOT NULL"}[nn])
		}
		if err := r.Err(); err != nil {
			t.Fatal(err)
		}
		r.Close()
		sortStrings(out[key])
	}
	return out
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

func TestNewerDatabaseRefused(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`INSERT INTO schema_migrations VALUES(?, 'from_the_future', 0)`, int64(99991231235959)); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err := Open(dir); err == nil || !strings.Contains(err.Error(), "newer vaultdrive") {
		t.Fatalf("opening a newer database: %v", err)
	}
}

func TestBeforeMigrateErrorLeavesDatabase(t *testing.T) {
	dir := t.TempDir()
	raw, _ := sql.Open("sqlite", "file:"+filepath.Join(dir, "drive.db"))
	if _, err := raw.Exec(`CREATE TABLE meta(k TEXT PRIMARY KEY, v BLOB NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	raw.Close()
	stop := errors.New("no backup")
	if _, err := OpenWith(dir, Options{BeforeMigrate: func(*Store, []Migration) error { return stop }}); !errors.Is(err, stop) {
		t.Fatalf("got %v", err)
	}
	raw, _ = sql.Open("sqlite", "file:"+filepath.Join(dir, "drive.db"))
	defer raw.Close()
	if ok, _ := tableExists(raw, "sqlite", "schema_migrations"); ok {
		t.Fatal("migrations ran although BeforeMigrate failed")
	}
}

func TestSplitColumnDefs(t *testing.T) {
	got := splitColumnDefs("a TEXT,\n  b INTEGER NOT NULL DEFAULT 0,\n  UNIQUE(a, b)")
	want := []string{"a TEXT", "b INTEGER NOT NULL DEFAULT 0", "UNIQUE(a, b)"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q", got)
	}
}

// Timestamp IDs: a migration merged after a newer one was applied still
// runs, numbered migrations stop at 0008, and IDs must not repeat.
func TestMigrationIDs(t *testing.T) {
	files := fstest.MapFS{}
	for i := 1; i <= lastNumbered; i++ {
		files[fmt.Sprintf("m/%04d_n%d.sql", i, i)] = &fstest.MapFile{Data: []byte("SELECT 1;")}
	}
	files["m/20261210021600_later.sql"] = &fstest.MapFile{Data: []byte("SELECT 1;")}
	files["m/20261210010000_earlier.sql"] = &fstest.MapFile{Data: []byte("SELECT 1;")}
	all, err := parseMigrations(files, "m")
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 10 || all[8].Name != "earlier" || all[9].Name != "later" || all[9].File() != "20261210021600_later.sql" || all[0].File() != "0001_n1.sql" {
		t.Fatalf("order: %+v", all)
	}

	// A live database at the old schema version 8 has rows 1..8: nothing of
	// them runs again.
	done := map[int64]bool{}
	for i := int64(1); i <= lastNumbered; i++ {
		done[i] = true
	}
	done[20261210021600] = true // the later one was applied first
	p, err := pendingFrom(all, done)
	if err != nil || len(p) != 1 || p[0].Name != "earlier" {
		t.Fatalf("pending %+v, %v", p, err)
	}
	done[30000101000000] = true
	if _, err := pendingFrom(all, done); err == nil || !strings.Contains(err.Error(), "newer vaultdrive") {
		t.Fatalf("unknown applied migration: %v", err)
	}

	for name, want := range map[string]string{
		"m/0009_numbered.sql":        "numbered migrations end at 0008",
		"m/20261310000000_month.sql": "not a YYYYMMDDHHMMSS time",
		"m/20261210021600_dup.sql":   "the same ID",
		"m/2026121002_short.sql":     "name must be",
	} {
		bad := fstest.MapFS{name: &fstest.MapFile{Data: []byte("SELECT 1;")}}
		maps.Copy(bad, files)
		if _, err := parseMigrations(bad, "m"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", name, err, want)
		}
	}
}
