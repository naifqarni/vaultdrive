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
// start empty; once the data is restored into Postgres it starts.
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
	// An empty SQLite database holds nothing either.
	if err := refuseSQLiteLeftBehind(data, pg); err != nil {
		t.Fatalf("empty drive.db: %v", err)
	}
	if _, err := account.Create(old, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	err = refuseSQLiteLeftBehind(data, pg)
	if err == nil || !strings.Contains(err.Error(), "holds 1 accounts") {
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
	if _, err := backup.Restore(context.Background(), snap, pg, blocks, backup.RestoreOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := refuseSQLiteLeftBehind(data, pg); err != nil {
		t.Fatalf("after the move: %v", err)
	}
}
