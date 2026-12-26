package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/backup"
	"github.com/naifqarni/vaultdrive/internal/blobstore"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// testPostgres opens a fresh schema in VAULTDRIVE_TEST_POSTGRES, or skips.
func testPostgres(t *testing.T) *store.Store {
	t.Helper()
	dsn := os.Getenv("VAULTDRIVE_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("VAULTDRIVE_TEST_POSTGRES is not set")
	}
	admin, err := store.OpenPostgres(dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("left_behind_%d", time.Now().UnixNano())
	if _, err := admin.SystemQ("test").Exec(`CREATE SCHEMA ` + schema); err != nil {
		t.Fatal(err)
	}
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	st, err := store.OpenPostgres(dsn + sep + "search_path=" + schema)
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

// A server switched to Postgres before its SQLite data was moved does not
// start; once the data is restored into Postgres it starts, and drive.db is
// set aside.
func TestRefuseSQLiteLeftBehind(t *testing.T) {
	pg := testPostgres(t)
	data := t.TempDir()

	// No SQLite file: nothing to lose.
	if err := refuseSQLiteLeftBehind(data, pg); err != nil {
		t.Fatalf("no drive.db: %v", err)
	}

	old, err := store.Open(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"alice", "bob"} {
		if _, err := account.Create(old, account.Params{Name: name, Email: name + "@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 20}); err != nil {
			t.Fatal(err)
		}
	}
	err = refuseSQLiteLeftBehind(data, pg)
	if err == nil || !strings.Contains(err.Error(), "Postgres database holds 0 accounts") || !strings.Contains(err.Error(), "holds 2") {
		t.Fatalf("accounts left in drive.db: %v", err)
	}
	// SQLite itself is never stopped.
	if err := refuseSQLiteLeftBehind(data, old); err != nil {
		t.Fatalf("on SQLite: %v", err)
	}

	// Move the data the documented way: a backup, restored into Postgres.
	blocks, err := blobstore.NewDir(filepath.Join(data, "blocks"))
	if err != nil {
		t.Fatal(err)
	}
	snap := filepath.Join(t.TempDir(), "snap")
	if _, err := backup.Snapshot(context.Background(), old, blocks, snap, backup.Options{}); err != nil {
		t.Fatal(err)
	}
	old.Close()

	// One account made in the new database first does not let it start.
	other := testPostgres(t)
	if _, err := account.Create(other, account.Params{Name: "carol", Email: "carol@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	if err := refuseSQLiteLeftBehind(data, other); err == nil {
		t.Fatal("started with one new account in Postgres and two left in drive.db")
	}

	if _, err := backup.Restore(context.Background(), snap, pg, blocks, backup.RestoreOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := refuseSQLiteLeftBehind(data, pg); err != nil {
		t.Fatalf("after the move: %v", err)
	}
	if _, err := os.Stat(filepath.Join(data, "drive.db")); !os.IsNotExist(err) {
		t.Fatalf("drive.db is still there after the move: %v", err)
	}
	if _, err := os.Stat(filepath.Join(data, sqliteMovedName)); err != nil {
		t.Fatalf("the old database was not set aside: %v", err)
	}
	// Later starts no longer look at it, even with fewer accounts.
	if err := refuseSQLiteLeftBehind(data, other); err != nil {
		t.Fatalf("a later start: %v", err)
	}
}

// A drive.db that cannot be read refuses the start instead of being
// taken for an empty one.
func TestRefuseSQLiteUnreadable(t *testing.T) {
	pg := testPostgres(t)
	data := t.TempDir()
	if err := os.WriteFile(filepath.Join(data, "drive.db"), []byte("not a database, but not empty either: "+strings.Repeat("x", 4096)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := refuseSQLiteLeftBehind(data, pg); err == nil || !strings.Contains(err.Error(), "cannot be read") {
		t.Fatalf("unreadable drive.db: %v", err)
	}
}
