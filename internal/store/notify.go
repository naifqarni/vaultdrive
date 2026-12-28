package store

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"time"
)

// Messages between the servers sharing a database, over Postgres
// LISTEN/NOTIFY: a server that changes something others keep a copy of
// (a cached policy) says so, and every server, itself included, hears it.
// A message is delivered once its transaction commits, and lost by a
// server that is not listening at that moment: a listener that reconnects
// is told (onConnect) so that it can drop everything it keeps. Payloads
// are at most 8000 bytes.

// Notify sends payload on channel.
func Notify(ctx context.Context, q Querier, channel, payload string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `SELECT pg_notify(?, ?)`, channel, payload)
	return err
}

// Listen calls fn with each message on channel until ctx ends, on a
// connection of its own. onConnect runs each time it starts listening,
// the first time included; between connections messages may have been
// missed. It waits a moment and tries again when the connection fails.
func (s *Store) Listen(ctx context.Context, channel string, onConnect func(), fn func(payload string)) {
	wait := time.Second
	for ctx.Err() == nil {
		err := s.listenOnce(ctx, channel, onConnect, fn)
		if ctx.Err() != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		if err != nil {
			wait = min(2*wait, 30*time.Second)
		}
	}
}

func (s *Store) listenOnce(ctx context.Context, channel string, onConnect func(), fn func(string)) error {
	conn, err := s.DB.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	var listenErr error
	rawErr := conn.Raw(func(dc any) error {
		g, ok := dc.(*guardConn)
		if !ok {
			listenErr = fmt.Errorf("store: unexpected connection type %T", dc)
			return driver.ErrBadConn
		}
		pc, ok := g.inner.(*pgConn)
		if !ok {
			listenErr = fmt.Errorf("store: unexpected connection type %T", g.inner)
			return driver.ErrBadConn
		}
		c := pc.Conn.Conn()
		if _, err := c.Exec(ctx, `SELECT pg_catalog.set_config('application_name', 'vaultdrive: listen', false)`); err != nil {
			listenErr = err
			return driver.ErrBadConn
		}
		if _, err := c.Exec(ctx, "LISTEN "+quoteIdent(channel)); err != nil {
			listenErr = err
			return driver.ErrBadConn
		}
		onConnect()
		for {
			n, err := c.WaitForNotification(ctx)
			if err != nil {
				listenErr = err
				// Never pooled again: it is still listening.
				return driver.ErrBadConn
			}
			fn(n.Payload)
		}
	})
	if listenErr != nil {
		return listenErr
	}
	if rawErr != nil && !errors.Is(rawErr, driver.ErrBadConn) {
		return rawErr
	}
	return nil
}

func quoteIdent(s string) string {
	out := []byte{'"'}
	for i := 0; i < len(s); i++ {
		if s[i] == '"' {
			out = append(out, '"')
		}
		out = append(out, s[i])
	}
	return string(append(out, '"'))
}
