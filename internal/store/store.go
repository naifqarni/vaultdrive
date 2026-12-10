// Package store owns the SQLite database that holds all server metadata.
//
// The schema is built by numbered migrations in migrations/; see migrate.go
// and docs/storage.md.
//
// Everything the server stores about files is ciphertext produced by the
// client: names, keys, passphrases, extended attributes and blocks. The
// server never holds a key that can decrypt any of it.
package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Store wraps the database handle.
type Store struct {
	DB *sql.DB
	// Dialect is "sqlite" or "postgres". Queries are written for SQLite;
	// a Postgres DB translates them (see postgres.go).
	Dialect string
}

// OpenURL opens the metadata database named by spec: the SQLite file in
// dataDir when spec is empty, or Postgres for a postgres:// or
// postgresql:// URL.
func OpenURL(spec, dataDir string) (*Store, error) {
	switch {
	case spec == "" || spec == "sqlite":
		return Open(dataDir)
	case strings.HasPrefix(spec, "postgres://"), strings.HasPrefix(spec, "postgresql://"):
		return OpenPostgres(spec)
	}
	return nil, fmt.Errorf("unknown database %q (want empty for SQLite, or a postgres:// URL)", spec)
}

// Open opens (and creates if needed) the database in dataDir and brings its
// schema up to date (see migrate.go).
func Open(dataDir string) (*Store, error) {
	return OpenWith(dataDir, Options{})
}

// Options change how OpenWith prepares the database.
type Options struct {
	// BeforeMigrate, when set, is called before migrations are applied to a
	// database that already holds data, with the versions about to run. An
	// error stops the open; the database is left as it was.
	BeforeMigrate func(s *Store, pending []Migration) error
}

// OpenReadOnly opens an existing database in dataDir without changing it:
// no migration runs. For inspecting the schema version.
func OpenReadOnly(dataDir string) (*Store, error) {
	path := filepath.Join(dataDir, "drive.db")
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(10000)")
	if err != nil {
		return nil, err
	}
	return &Store{DB: db, Dialect: "sqlite"}, nil
}

// OpenWith is Open with options.
func OpenWith(dataDir string, opts Options) (*Store, error) {
	dsn := "file:" + filepath.Join(dataDir, "drive.db") +
		"?_txlock=immediate&_pragma=journal_mode(WAL)&_pragma=busy_timeout(10000)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// Write transactions take the write lock up front (_txlock=immediate), so
	// concurrent writers queue on the busy timeout instead of failing.
	db.SetMaxOpenConns(8)
	s := &Store{DB: db, Dialect: "sqlite"}
	if err := s.migrate(opts); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.DB.Close() }

// NewID returns a random URL-safe identifier. It never contains '~', which
// clients use to join identifiers into composite UIDs.
func NewID() string {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// Now returns the current unix time in seconds.
func Now() int64 { return time.Now().Unix() }

// Secret returns a persistent random server secret, creating it on first use.
func (s *Store) Secret(name string) ([]byte, error) {
	var v []byte
	err := s.DB.QueryRow(`SELECT v FROM meta WHERE k=?`, name).Scan(&v)
	if err == nil {
		return v, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	v = make([]byte, 32)
	if _, err := rand.Read(v); err != nil {
		return nil, err
	}
	if _, err := s.DB.Exec(`INSERT INTO meta(k,v) VALUES(?,?)`, name, v); err != nil {
		return nil, err
	}
	return v, nil
}

// Tx runs fn in a transaction, committing if it returns nil and rolling
// back otherwise. If fn panics the transaction is rolled back before the
// panic continues: transactions take the write lock up front, so one left
// open would stall every later write.
func (s *Store) Tx(fn func(tx *sql.Tx) error) error {
	return s.TxContext(context.Background(), fn)
}

// TxContext is Tx bound to a context: when the context is cancelled (the
// client went away, or a deadline passed) the transaction's statements
// stop and it rolls back.
func (s *Store) TxContext(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	if s.Dialect == "postgres" {
		// SQLite takes the write lock when a transaction begins
		// (_txlock=immediate), so transactions never interleave, and the
		// handlers' read-then-write logic relies on it. Postgres's READ
		// COMMITTED would let two of them interleave; a transaction-wide
		// advisory lock serialises them the same way, across processes too.
		if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(7262434716)`); err != nil {
			return err
		}
	}
	if err := fn(tx); err != nil {
		return err
	}
	committed = true
	return tx.Commit()
}
