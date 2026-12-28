package store

import (
	"context"
	"database/sql/driver"
	"fmt"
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
