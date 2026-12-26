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
	"database/sql/driver"
	"encoding/base64"
	"errors"
	"fmt"
	mrand "math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"modernc.org/sqlite"
)

// Store wraps the database handle.
type Store struct {
	DB *sql.DB
	// Dialect is "sqlite" or "postgres". Queries are written for SQLite;
	// a Postgres DB translates them (see postgres.go).
	Dialect string
	// ReplayTx makes every transaction run its function twice: once in a
	// transaction that is rolled back, then for real. Tests set it to prove
	// that transaction functions are safe to retry (see TxContext).
	ReplayTx bool
	// TxRetries counts transactions retried after a deadlock or
	// serialization failure.
	TxRetries atomic.Int64

	// rls is the row-level security setup of a Postgres store, nil on
	// SQLite; rlsOff says why it is not in force (rls.go).
	rls    *rlsConfig
	rlsOff string

	// secrets seals the secrets kept in the database (secrets.go); nil
	// until SetSecretsKeys.
	secrets atomic.Pointer[SecretsKeys]
}

// openSQLite opens a SQLite database through the scope guard (guard.go).
func openSQLite(dsn string) (*sql.DB, error) {
	c, err := sqlite.NewConnector(dsn)
	if err != nil {
		return nil, err
	}
	return sql.OpenDB(&guardConnector{inner: c}), nil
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
	db, err := openSQLite("file:" + path + "?mode=ro&_pragma=busy_timeout(10000)")
	if err != nil {
		return nil, err
	}
	return &Store{DB: db, Dialect: "sqlite"}, nil
}

// OpenWith is Open with options.
func OpenWith(dataDir string, opts Options) (*Store, error) {
	dsn := "file:" + filepath.Join(dataDir, "drive.db") +
		"?_txlock=immediate&_pragma=journal_mode(WAL)&_pragma=busy_timeout(10000)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)"
	db, err := openSQLite(dsn)
	if err != nil {
		return nil, err
	}
	// Write transactions take the write lock up front (_txlock=immediate), so
	// concurrent writers queue on the busy timeout instead of failing.
	db.SetMaxOpenConns(8)
	// Keep every connection open between queries. database/sql keeps only two
	// idle by default, so under load nearly every query closed a connection
	// and opened a new one (on Postgres a new backend process, a TLS and
	// authentication handshake, and an empty statement cache), which capped
	// throughput (docs/performance.md, "What the load test
	// found and fixed").
	db.SetMaxIdleConns(8)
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

// Secret returns a persistent random server secret, creating it on first
// use. It is kept in the meta table sealed with the secrets key
// (secrets.go), when the store has one.
func (s *Store) Secret(name string) ([]byte, error) {
	var v []byte
	err := s.DB.QueryRow(`SELECT v FROM meta WHERE k=?`, name).Scan(&v)
	if err == nil {
		return s.Open(SealMeta, name, string(v))
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	v = make([]byte, 32)
	if _, err := rand.Read(v); err != nil {
		return nil, err
	}
	stored := v
	if s.secrets.Load() != nil {
		sealed, err := s.Seal(SealMeta, name, v)
		if err != nil {
			return nil, err
		}
		stored = []byte(sealed)
	}
	if _, err := s.DB.Exec(`INSERT INTO meta(k,v) VALUES(?,?)`, name, stored); err != nil {
		// Another server sharing the database may have made it first.
		var theirs []byte
		if rerr := s.DB.QueryRow(`SELECT v FROM meta WHERE k=?`, name).Scan(&theirs); rerr == nil {
			return s.Open(SealMeta, name, string(theirs))
		}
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
//
// On SQLite a transaction takes the write lock when it begins
// (_txlock=immediate), so transactions run one at a time. On Postgres they
// run concurrently at READ COMMITTED, and a transaction first takes the locks
// named in ctx (WithLocks): transactions that name the same resource (a
// user, a volume) run one after the other, so their read-then-write steps
// see each other's results, while transactions on different resources run
// in parallel. Code that reads then writes something no key covers takes
// its own lock with Lock (docs/storage.md, "Transactions").
//
// A transaction that fails with a deadlock or serialization error runs
// again from the start, so fn must be safe to run more than once: it may
// only change the database and its own local variables (ReplayTx tests
// this).
func (s *Store) TxContext(ctx context.Context, fn func(tx *sql.Tx) error) error {
	if s.ReplayTx {
		if err := s.txOnce(ctx, fn, false); err != nil {
			return err
		}
	}
	for attempt := 0; ; attempt++ {
		err := s.txOnce(ctx, fn, true)
		if err == nil || !retryable(err) || attempt >= maxTxRetries {
			return err
		}
		s.TxRetries.Add(1)
		// Back off with jitter so the conflicting transactions do not
		// collide again: 1-2 ms, doubling up to about 100 ms.
		d := time.Millisecond << min(attempt, 7)
		select {
		case <-time.After(d + time.Duration(mrand.Int64N(int64(d)))):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

const maxTxRetries = 20

func (s *Store) txOnce(ctx context.Context, fn func(tx *sql.Tx) error, commit bool) error {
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
		// Sorted, so two transactions that share keys cannot deadlock.
		for _, k := range locksOf(ctx) {
			if err := Lock(tx, k); err != nil {
				return err
			}
		}
	}
	if err := fn(tx); err != nil {
		return err
	}
	if !commit {
		return nil
	}
	committed = true
	return tx.Commit()
}

// Lock takes a lock on key, held until q's transaction ends, so that
// transactions taking the same key run one after the other. Event logs use
// it: their IDs come from a sequence, and readers page by ID, so the rows of
// one log must commit in ID order. On SQLite, where transactions already run
// one at a time, the function does nothing.
func Lock(q interface {
	Exec(string, ...any) (sql.Result, error)
}, key string) error {
	_, err := q.Exec(`SELECT vd_lock(?)`, key)
	return err
}

func init() {
	sqlite.MustRegisterDeterministicScalarFunction("vd_lock", 1, func(*sqlite.FunctionContext, []driver.Value) (driver.Value, error) {
		return int64(0), nil
	})
}

type locksKey struct{}

// WithLocks returns ctx naming keys that every transaction run with it
// locks first (see TxContext). Keys added to a context that already names
// some are kept with them.
func WithLocks(ctx context.Context, keys ...string) context.Context {
	all := append(append([]string(nil), locksOf(ctx)...), keys...)
	slices.Sort(all)
	return context.WithValue(ctx, locksKey{}, slices.Compact(all))
}

func locksOf(ctx context.Context) []string {
	keys, _ := ctx.Value(locksKey{}).([]string)
	return keys
}
