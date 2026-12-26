package store

import (
	"maps"
	"strings"
	"testing"
	"testing/fstest"
)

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

func TestMigrationsNamed(t *testing.T) {
	all, err := Migrations()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) == 0 || all[0].File() != "20261227000000_schema.sql" {
		t.Fatalf("first migration must be 20261227000000_schema.sql, got %+v", all)
	}
	for _, m := range all {
		if strings.TrimSpace(m.SQL) == "" {
			t.Errorf("%s is empty", m.File())
		}
	}
}

// Timestamp IDs: a migration merged after a newer one was applied still
// runs, and IDs must be times and must not repeat.
func TestMigrationIDs(t *testing.T) {
	files := fstest.MapFS{
		"m/20261227000000_schema.sql":  &fstest.MapFile{Data: []byte("SELECT 1;")},
		"m/20261229021600_later.sql":   &fstest.MapFile{Data: []byte("SELECT 1;")},
		"m/20261229010000_earlier.sql": &fstest.MapFile{Data: []byte("SELECT 1;")},
	}
	all, err := parseMigrations(files, "m")
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 || all[1].Name != "earlier" || all[2].Name != "later" || all[2].File() != "20261229021600_later.sql" {
		t.Fatalf("order: %+v", all)
	}
	done := map[int64]bool{20261227000000: true, 20261229021600: true} // the later one was applied first
	p, err := pendingFrom(all, done)
	if err != nil || len(p) != 1 || p[0].Name != "earlier" {
		t.Fatalf("pending %+v, %v", p, err)
	}
	done[30000101000000] = true
	if _, err := pendingFrom(all, done); err == nil || !strings.Contains(err.Error(), "newer vaultdrive") {
		t.Fatalf("unknown applied migration: %v", err)
	}

	for name, want := range map[string]string{
		"m/0009_numbered.sql":        "name must be",
		"m/20261310000000_month.sql": "not a YYYYMMDDHHMMSS time",
		"m/20261229021600_dup.sql":   "the same ID",
		"m/2026121002_short.sql":     "name must be",
	} {
		bad := fstest.MapFS{name: &fstest.MapFile{Data: []byte("SELECT 1;")}}
		maps.Copy(bad, files)
		if _, err := parseMigrations(bad, "m"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", name, err, want)
		}
	}
}

func TestFreshDatabase(t *testing.T) {
	s := openTest(t)
	if v, _ := s.Version(); v != mustNewest(t) {
		t.Fatalf("version %d, want %d", v, mustNewest(t))
	}
	if p, _ := s.Pending(); len(p) != 0 {
		t.Fatalf("pending after open: %+v", p)
	}
}

func TestReopenRunsNothing(t *testing.T) {
	url := testURL(t)
	s, err := OpenPostgres(url)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = OpenPostgres(url)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var n int
	s.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&n)
	if n != mustLatest(t) {
		t.Fatalf("%d rows in schema_migrations, want %d", n, mustLatest(t))
	}
}

func TestNewerDatabaseRefused(t *testing.T) {
	url := testURL(t)
	s, err := OpenPostgres(url)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SystemQ("test").Exec(`INSERT INTO schema_migrations(version, name, applied) VALUES(?, 'from_the_future', 0)`, int64(99991231235959)); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err := OpenPostgres(url); err == nil || !strings.Contains(err.Error(), "newer vaultdrive") {
		t.Fatalf("opening a newer database: %v", err)
	}
}

// Every table has a rowid identity column: queries order by it, as they
// did by SQLite's implicit rowid (docs/storage.md, "Changing the schema").
func TestEveryTableHasRowid(t *testing.T) {
	s := openTest(t)
	rows, err := s.SystemQ("test").Query(`SELECT t.table_name FROM information_schema.tables t
		WHERE t.table_schema=current_schema() AND t.table_type='BASE TABLE' AND t.table_name<>'schema_migrations'
		AND NOT EXISTS (SELECT 1 FROM information_schema.columns c WHERE c.table_schema=t.table_schema
			AND c.table_name=t.table_name AND c.column_name='rowid' AND c.is_identity='YES')`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		t.Errorf("table %s has no rowid identity column", name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}
