package server_test

import (
	"path/filepath"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/naifqarni/vaultdrive/internal/blobstore"
	"github.com/naifqarni/vaultdrive/internal/blobstore/blobtest"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
	"github.com/naifqarni/vaultdrive/internal/store/pgtest"
)

// The contract tests run against whichever backends the environment picks,
// so the same suite checks every combination:
//
//   - VAULTDRIVE_TEST_POSTGRES: a postgres:// URL, required. Each test gets
//     a database of its own, dropped at the end (package pgtest).
//   - VAULTDRIVE_TEST_S3: see package blobtest. Local disk when unset.

// openTestStore opens the metadata store for one test: a database of its
// own on VAULTDRIVE_TEST_POSTGRES (package pgtest). dir is unused, kept so
// callers read as before.
func openTestStore(t testing.TB, dir string) *store.Store {
	t.Helper()
	return pgtest.Open(t)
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
