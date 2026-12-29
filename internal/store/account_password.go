package store

import (
	"context"
	"database/sql"
	"errors"
)

// LockSession takes back a session's password and second-factor scopes.
func LockSession(ctx context.Context, q Querier, uid string) error {
	// One statement, so the session never keeps one scope without the other.
	_, err := q.ExecContext(ctxWrite(ctx), `WITH f AS (DELETE FROM session_scope_2fa WHERE uid=?1)
		UPDATE session_info SET scope_until=0 WHERE uid=?1`, uid)
	return err
}

// GrantPasswordScope gives a session the password scope until then.
func GrantPasswordScope(ctx context.Context, q Querier, uid string, until int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO session_info(uid,scope_until) VALUES(?,?)
		ON CONFLICT(uid) DO UPDATE SET scope_until=excluded.scope_until`, uid, until)
	return err
}

// UserCreated is when an account was made.
func UserCreated(ctx context.Context, q Querier, userID string) (int64, error) {
	var created int64
	err := q.QueryRowContext(ctx, `SELECT created FROM users WHERE id=?`, userID).Scan(&created)
	return created, err
}

// OwnAddressKey is the address and public key of one of an account's
// address keys. ErrNotFound when it has no such key.
func OwnAddressKey(ctx context.Context, q Querier, userID, keyID string) (addressID, publicKey string, err error) {
	err = q.QueryRowContext(ctx, `SELECT k.address_id, k.public_key FROM address_keys k JOIN addresses a ON a.id=k.address_id
		WHERE k.id=? AND a.user_id=?`, keyID, userID).Scan(&addressID, &publicKey)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return addressID, publicKey, err
}

// OwnAddressKeyToken is the token of one of an account's address keys ("" for
// a key without one). ErrNotFound when it has no such key.
func OwnAddressKeyToken(ctx context.Context, q Querier, userID, keyID string) (string, error) {
	var token string
	err := q.QueryRowContext(ctx, `SELECT k.token FROM address_keys k JOIN addresses a ON a.id=k.address_id
		WHERE k.id=? AND a.user_id=?`, keyID, userID).Scan(&token)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return token, err
}

// AddressKeyPrimaries are the keys of one of an account's addresses, each
// with whether it is the primary one. Empty when it has no such address.
func AddressKeyPrimaries(ctx context.Context, q Querier, userID, addressID string) (map[string]bool, error) {
	rows, err := q.QueryContext(ctx, `SELECT k.id, k.is_primary FROM address_keys k JOIN addresses a ON a.id=k.address_id
		WHERE a.id=? AND a.user_id=?`, addressID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		var p int
		if err := rows.Scan(&id, &p); err != nil {
			return nil, err
		}
		out[id] = p == 1
	}
	return out, rows.Err()
}

// SetAddressKeyActive marks an address key active or inactive.
func SetAddressKeyActive(ctx context.Context, q Querier, keyID string, active bool) error {
	query := `DELETE FROM inactive_address_keys WHERE key_id=?`
	if !active {
		query = `INSERT INTO inactive_address_keys(key_id) VALUES(?) ON CONFLICT DO NOTHING`
	}
	_, err := q.ExecContext(ctxWrite(ctx), query, keyID)
	return err
}

// RelockTokenlessAddressKey is RelockAddressKey for a key that has no token
// yet: ErrNotFound when it is not the account's, or has one by now.
func RelockTokenlessAddressKey(ctx context.Context, q Querier, userID, keyID, privateKey, token, signature string) error {
	return affected(q.ExecContext(ctxWrite(ctx), `UPDATE address_keys SET private_key=?, token=?, signature=?
		WHERE id=? AND token='' AND address_id IN (SELECT id FROM addresses WHERE user_id=?)`, privateKey, token, signature, keyID, userID))
}

// RelockAddressKey stores one of an account's address keys locked anew,
// with its token and signature. ErrNotFound when it has no such key.
func RelockAddressKey(ctx context.Context, q Querier, userID, keyID, privateKey, token, signature string) error {
	return affected(q.ExecContext(ctxWrite(ctx), `UPDATE address_keys SET private_key=?, token=?, signature=?
		WHERE id=? AND address_id IN (SELECT id FROM addresses WHERE user_id=?)`, privateKey, token, signature, keyID, userID))
}
