// Package store owns the Postgres database that holds all server metadata.
//
// The schema is built by the migrations in migrations/; see migrate.go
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
	mrand "math/rand/v2"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
)

// Store wraps the database handle.
type Store struct {
	DB *sql.DB
	// Dialect is "postgres". Queries are still written in SQLite's
	// dialect and translated (see postgres.go).
	Dialect string
	// ReplayTx makes every transaction run its function twice: once in a
	// transaction that is rolled back, then for real. Tests set it to prove
	// that transaction functions are safe to retry (see TxContext).
	ReplayTx bool
	// TxRetries counts transactions retried after a deadlock or
	// serialization failure.
	TxRetries atomic.Int64

	// rls is the row-level security setup (rls.go).
	rls *rlsConfig

	// listenCfg opens the connections Listen keeps, outside the pool.
	listenCfg *pgx.ConnConfig

	// secrets seals the secrets kept in the database (secrets.go); nil
	// until SetSecretsKeys.
	secrets atomic.Pointer[SecretsKeys]
}

// OpenURL opens the metadata database: spec is a postgres:// or
// postgresql:// URL. dataDir is unused, kept for callers that also name
// the data directory.
func OpenURL(spec, dataDir string) (*Store, error) {
	switch {
	case strings.HasPrefix(spec, "postgres://"), strings.HasPrefix(spec, "postgresql://"):
		return OpenPostgres(spec)
	case spec == "":
		return nil, errors.New("no database: set VAULTDRIVE_DB to the Postgres URL (docs/storage.md)")
	}
	// Not the value itself: it may hold a password.
	scheme, _, _ := strings.Cut(spec, ":")
	if len(scheme) > 16 {
		scheme = scheme[:16]
	}
	return nil, fmt.Errorf("unknown database %q... (want a postgres:// URL)", scheme)
}

func (s *Store) Close() error { return s.DB.Close() }

// Another opens a second Store on the same database, with a pool of its
// own and the same row-level security role: for tests that hold a
// transaction open while the server works.
func (s *Store) Another() (*Store, error) {
	if s.listenCfg == nil {
		return nil, errors.New("store: needs a database opened with OpenPostgres")
	}
	// Without setting the database up again (OpenPostgres): that would
	// replace the row-level security policies under the running server.
	o, err := OpenPostgresReadOnly(s.listenCfg.ConnString())
	if err != nil {
		return nil, err
	}
	if s.rls != nil {
		o.rls.role.Store(s.rls.role.Load())
	}
	return o, nil
}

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
	sealed, err := s.Seal(SealMeta, name, v)
	if err != nil {
		return nil, err
	}
	if _, err := s.DB.Exec(`INSERT INTO meta(k,v) VALUES(?,?)`, name, []byte(sealed)); err != nil {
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
// Transactions run concurrently at READ COMMITTED, and a transaction first takes the locks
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
	// Sorted, so two transactions that share keys cannot deadlock.
	for _, k := range locksOf(ctx) {
		if err := Lock(tx, k); err != nil {
			return err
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
// one log must commit in ID order.
func Lock(q interface {
	Exec(string, ...any) (sql.Result, error)
}, key string) error {
	_, err := q.Exec(`SELECT vd_lock(?)`, key)
	return err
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
