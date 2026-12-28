package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// ownConn opens a database connection outside the pool, for work that
// keeps a connection while it waits or runs: an advisory lock held across
// other statements, or LISTEN. Taken from the pool, such a connection
// leaves the pool short while it is held, and the statements run under the
// lock, which need a pooled connection of their own, wait for ever on a
// pool of one. These connections count towards Postgres's max_connections
// (docs/multiple-servers.md, "Database connections").
func (s *Store) ownConn(ctx context.Context, name string) (*pgx.Conn, error) {
	if s.listenCfg == nil {
		return nil, errors.New("store: needs a database opened with OpenPostgres")
	}
	cfg := s.listenCfg.Copy()
	if cfg.RuntimeParams == nil {
		cfg.RuntimeParams = map[string]string{}
	}
	cfg.RuntimeParams["application_name"] = "vaultdrive: " + name
	return pgx.ConnectConfig(ctx, cfg)
}

// TryJob runs fn unless another server (or another goroutine of this one)
// is running the job of the same name: background jobs that every server
// starts run on one server at a time, and the others skip that round. It
// holds a session-level advisory lock on a connection of its own while fn
// runs; Postgres releases it if this server dies, so another server takes
// the job over on its next round. It reports whether fn ran.
func (s *Store) TryJob(ctx context.Context, name string, fn func(context.Context) error) (bool, error) {
	conn, err := s.ownConn(ctx, "job "+name)
	if err != nil {
		return false, fmt.Errorf("job %s: connect: %w", name, err)
	}
	// Closing the connection releases the lock.
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	var got bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtextextended($1, 1))`, "job:"+name).Scan(&got); err != nil {
		return false, fmt.Errorf("job %s: lock: %w", name, err)
	}
	if !got {
		return false, nil
	}
	return true, fn(ctx)
}

// LockSession takes the Postgres advisory lock named key on a connection of
// its own, waiting for it until ctx ends, and returns the function that
// releases it. slots, when not nil, caps how many connections wait or hold
// such locks at once: a slot is taken first and given back on release.
func (s *Store) LockSession(ctx context.Context, key string, slots chan struct{}) (func(), error) {
	if slots != nil {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	free := func() {
		if slots != nil {
			<-slots
		}
	}
	conn, err := s.ownConn(ctx, "lock")
	if err != nil {
		free()
		return nil, err
	}
	closeConn := func() {
		// Closing the connection releases the lock. A stalled database
		// must not hold the caller: past 5 s the connection is dropped.
		cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = conn.Close(cctx)
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(hashtextextended($1, 1))`, key); err != nil {
		closeConn()
		free()
		return nil, err
	}
	return func() {
		closeConn()
		free()
	}, nil
}
