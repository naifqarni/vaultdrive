package store

import (
	"context"
	"database/sql"
	"errors"
)

// Addresses as outgoing mail sees them: the sender's own address, and the
// account an email address reaches, for its language.

// OwnAddressByEmail is userID's address with email, whatever its case: its
// id, the email as stored, and whether an admin attached it without proof.
// ErrNotFound if userID has no such address.
func OwnAddressByEmail(ctx context.Context, q Querier, userID, email string) (id, stored string, unvouched bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT id, email, unvouched<>0 FROM addresses WHERE user_id=? AND email=? COLLATE NOCASE`, userID, email).
		Scan(&id, &stored, &unvouched)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return id, stored, unvouched, err
}

// FirstUserIDByEmail is the account with an address (case ignored), taking
// the address that comes first in its account's order; ErrNotFound if none.
func FirstUserIDByEmail(ctx context.Context, q Querier, email string) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT user_id FROM addresses WHERE email=? COLLATE NOCASE ORDER BY ord LIMIT 1`, email).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return id, err
}
