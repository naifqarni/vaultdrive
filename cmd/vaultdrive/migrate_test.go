package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// A database made before migrations is copied aside before it is migrated,
// and the copy is the old database, untouched.
func TestOpenStoreBacksUpBeforeMigrating(t *testing.T) {
	data := t.TempDir()
	legacy, err := os.ReadFile(filepath.Join("..", "..", "internal", "store", "testdata", "schema_bf45e58.sql"))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", "file:"+filepath.Join(data, "drive.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(string(legacy)); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`INSERT INTO users VALUES('u1','alice','',x'aa',x'bb','salt',1,1)`); err != nil {
		t.Fatal(err)
	}
	raw.Close()

	st, err := openStore(data, "")
	if err != nil {
		t.Fatal(err)
	}
	all, _ := store.Migrations()
	if v, _ := st.Version(); v != all[len(all)-1].Version {
		t.Fatalf("version %d, want %d", v, all[len(all)-1].Version)
	}
	st.Close()

	backups, _ := filepath.Glob(filepath.Join(data, "migration-backups", "drive-v0-*.db"))
	if len(backups) != 1 {
		t.Fatalf("backups: %v", backups)
	}
	old, err := sql.Open("sqlite", "file:"+backups[0]+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	var name string
	var n int
	if err := old.QueryRow(`SELECT name FROM users`).Scan(&name); err != nil || name != "alice" {
		t.Fatalf("backup users: %q %v", name, err)
	}
	old.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name='schema_migrations'`).Scan(&n)
	if n != 0 {
		t.Fatal("the backup is of the migrated database")
	}

	// Opening again migrates nothing and writes no second copy.
	st, err = openStore(data, "")
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	if b, _ := filepath.Glob(filepath.Join(data, "migration-backups", "*.db")); len(b) != 1 {
		t.Fatalf("backups after reopening: %v", b)
	}
}

// A new data directory gets no backup: there is nothing to keep.
func TestOpenStoreNewDatabaseNoBackup(t *testing.T) {
	data := t.TempDir()
	st, err := openStore(data, "")
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	if _, err := os.Stat(filepath.Join(data, "migration-backups")); !os.IsNotExist(err) {
		t.Fatalf("migration-backups exists for a new database: %v", err)
	}
}

func TestMigrateCommand(t *testing.T) {
	data := t.TempDir()
	st, err := openStore(data, "")
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	out := captureStdout(t, func() {
		if err := migrate([]string{"-data", data}); err != nil {
			t.Fatal(err)
		}
	})
	all, _ := store.Migrations()
	if !strings.Contains(out, "schema version") || strings.Contains(out, "pending") {
		t.Fatalf("migrate output %q (%d migrations)", out, len(all))
	}
	if err := migrate([]string{"-data", data, "-apply"}); err != nil {
		t.Fatal(err)
	}
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stdout
	os.Stdout = w
	fn()
	os.Stdout = orig
	w.Close()
	b := make([]byte, 4096)
	n, _ := r.Read(b)
	return string(b[:n])
}
