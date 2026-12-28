package store

import (
	"context"
	"database/sql/driver"
	"fmt"
	"time"
)

// TryJob runs fn unless another server (or another goroutine of this one)
// is running the job of the same name: background jobs that every server
// starts run on one server at a time, and the others skip that round. It
// holds a session-level advisory lock on a connection of its own while fn
// runs; Postgres releases it if this server dies, so another server takes
// the job over on its next round. It reports whether fn ran.
func (s *Store) TryJob(ctx context.Context, name string, fn func(context.Context) error) (bool, error) {
	conn, err := s.DB.Conn(ctx)
	if err != nil {
		return false, err
	}
	defer conn.Close()
	var got bool
	if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock(hashtextextended(?, 1))`, "job:"+name).Scan(&got); err != nil {
		return false, fmt.Errorf("job %s: lock: %w", name, err)
	}
	if !got {
		return false, nil
	}
	defer func() {
		// The connection goes back to the pool: the lock must not go with it.
		if _, err := conn.ExecContext(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(hashtextextended(?, 1))`, "job:"+name); err != nil {
			// ErrBadConn makes database/sql close the connection, lock and all.
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
	}()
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
	conn, err := s.DB.Conn(ctx)
	if err != nil {
		free()
		return nil, err
	}
	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock(hashtextextended(?, 1))`, key); err != nil {
		// A cancelled wait may leave the lock taken just after: the
		// connection is closed rather than pooled.
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		conn.Close()
		free()
		return nil, err
	}
	return func() {
		// A stalled database must not hold the caller: past 5 s the
		// connection is closed instead, which releases the lock too.
		uctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := conn.ExecContext(uctx, `SELECT pg_advisory_unlock(hashtextextended(?, 1))`, key); err != nil {
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
		conn.Close()
		free()
	}, nil
}
