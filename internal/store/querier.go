package store

import (
	"context"
	"database/sql"
	"errors"
)

// The data-access layer (docs/architecture.md, section 5). SQL moves out of
// the handlers into this package one area at a time; each area is a file
// of functions that:
//
//   - take a context first and a Querier (the request's Q, or a *sql.Tx
//     to compose several in one transaction);
//   - read with that context, so a read stops when the client goes away;
//   - write with ctxWrite(ctx), so a write runs to the end once started:
//     a client that disconnects never leaves half a change;
//   - return typed values, ErrNotFound for a missing row, and ErrExists
//     for a row that is already there.
//
// noctx, errcheck and sqlclosecheck are enforced on the areas that have
// moved (.golangci.yml).

// Querier runs statements: a Q, a *sql.Tx or a *sql.DB.
type Querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

var (
	// ErrNotFound is a row that is not there. Return it only for what the
	// client asked for (the handlers answer it as "not found", without a
	// log); a row that should exist and is missing is an internal error.
	ErrNotFound = errors.New("store: not found")
	// ErrExists is a row that is already there.
	ErrExists = errors.New("store: already exists")
)

// ctxWrite is ctx for a write: its values (the scope) without its
// cancellation.
func ctxWrite(ctx context.Context) context.Context { return context.WithoutCancel(ctx) }
