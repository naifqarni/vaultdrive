package store

import (
	"fmt"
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
