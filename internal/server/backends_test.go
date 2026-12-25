package server_test

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/naifqarni/vaultdrive/internal/blobstore"
	"github.com/naifqarni/vaultdrive/internal/blobstore/blobtest"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// The contract tests run against whichever backends the environment picks,
// so the same suite checks every combination:
//
//   - VAULTDRIVE_TEST_POSTGRES: a postgres:// URL. Each test gets its own
//     schema in that database, dropped at the end. SQLite when unset.
//   - VAULTDRIVE_TEST_S3: see package blobtest. Local disk when unset.

// openTestStore opens the metadata store for one test.
func openTestStore(t testing.TB, dir string) *store.Store {
	t.Helper()
	dsn := os.Getenv("VAULTDRIVE_TEST_POSTGRES")
	if dsn == "" {
		st, err := store.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		return st
	}
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Close() })
	var b [8]byte
	rand.Read(b[:])
	schema := "t_" + hex.EncodeToString(b[:])
	if _, err := admin.Exec(`CREATE SCHEMA ` + schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Exec(`DROP SCHEMA ` + schema + ` CASCADE`) })
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	st, err := store.OpenPostgres(u.String())
	if err != nil {
		t.Fatal(err)
	}
	// Registered after the schema cleanup, so it runs first.
	t.Cleanup(func() { st.Close() })
	return st
}

// testConfig fills in the block store of a server configuration: the one
// VAULTDRIVE_TEST_S3 picks, or else the server's default directory, set
// explicitly so tests can reach it through Server.Blocks.
func testConfig(t testing.TB, cfg server.Config) server.Config {
	cfg.Mailer = teeMailer(cfg.Mailer)
	if cfg.Blocks != nil { // a test that brings its own
		return cfg
	}
	cfg.Blocks = blobtest.Store(t)
	if cfg.Blocks == nil {
		d, err := blobstore.NewDir(filepath.Join(cfg.DataDir, "blocks"))
		if err != nil {
			t.Fatal(err)
		}
		cfg.Blocks = d
	}
	return cfg
}
