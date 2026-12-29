package store

import (
	"context"
	"database/sql"
	"errors"
)

// HasAddress reports whether address id is the account's.
func HasAddress(ctx context.Context, q Querier, userID, id string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM addresses WHERE id=? AND user_id=?`, id, userID).Scan(&n)
	return n > 0, err
}

// SetAddressSettings sets an address's display name and signature, each
// only when given. Run it in a transaction.
func SetAddressSettings(ctx context.Context, q Querier, addressID string, displayName, signature *string) error {
	ctx = ctxWrite(ctx)
	if _, err := q.ExecContext(ctx, `INSERT INTO address_settings(address_id, display_name, signature) VALUES(?, '', '') ON CONFLICT DO NOTHING`, addressID); err != nil {
		return err
	}
	if displayName != nil {
		if _, err := q.ExecContext(ctx, `UPDATE address_settings SET display_name=? WHERE address_id=?`, *displayName, addressID); err != nil {
			return err
		}
	}
	if signature != nil {
		if _, err := q.ExecContext(ctx, `UPDATE address_settings SET signature=? WHERE address_id=?`, *signature, addressID); err != nil {
			return err
		}
	}
	return nil
}

// OwnUserKey is one of an account's user keys, armored, and whether it is
// active. ErrNotFound when it has no such key.
func OwnUserKey(ctx context.Context, q Querier, userID, id string) (privateKey string, active int, err error) {
	err = q.QueryRowContext(ctx, `SELECT private_key, active FROM user_keys WHERE id=? AND user_id=?`, id, userID).Scan(&privateKey, &active)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return privateKey, active, err
}

// ReactivateUserKey makes one of an account's inactive user keys active
// again, locked with the current password. ErrNotFound when it has no such
// inactive key.
func ReactivateUserKey(ctx context.Context, q Querier, userID, id, privateKey string) error {
	return affected(q.ExecContext(ctxWrite(ctx), `UPDATE user_keys SET private_key=?, active=1, old_key_salt='' WHERE id=? AND user_id=? AND active=0`,
		privateKey, id, userID))
}

// ResetAddressKey is an address key that a password reset made inactive.
type ResetAddressKey struct {
	ID, AddressID, PublicKey string
}

// AddressKeysOffByReset are an account's address keys that a password reset
// made inactive (not those the owner turned off).
func AddressKeysOffByReset(ctx context.Context, q Querier, userID string) ([]ResetAddressKey, error) {
	rows, err := q.QueryContext(ctx, `SELECT k.id, k.address_id, k.public_key FROM address_keys k JOIN addresses a ON a.id=k.address_id
		JOIN inactive_address_keys i ON i.key_id=k.id WHERE a.user_id=? AND i.by_reset=1`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ResetAddressKey{}
	for rows.Next() {
		var k ResetAddressKey
		if err := rows.Scan(&k.ID, &k.AddressID, &k.PublicKey); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// VerifiedEpoch is the last key transparency epoch an address's own client
// checked, and its signature. ErrNotFound when it uploaded none.
func VerifiedEpoch(ctx context.Context, q Querier, addressID string) (data, signature string, err error) {
	err = q.QueryRowContext(ctx, `SELECT data, signature FROM kt_verified_epochs WHERE address_id=?`, addressID).Scan(&data, &signature)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return data, signature, err
}

// SetVerifiedEpoch stores the last key transparency epoch an address's own
// client checked.
func SetVerifiedEpoch(ctx context.Context, q Querier, addressID, data, signature string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO kt_verified_epochs(address_id, data, signature) VALUES(?,?,?) ON CONFLICT(address_id) DO UPDATE SET data=excluded.data, signature=excluded.signature`,
		addressID, data, signature)
	return err
}

// SaveUserSettingsData stores an account's raw saved settings.
func SaveUserSettingsData(ctx context.Context, q Querier, userID, data string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO user_settings(user_id,data) VALUES(?,?)
		ON CONFLICT(user_id) DO UPDATE SET data=excluded.data`, userID, data)
	return err
}

// SetUserName gives an account a new login name.
func SetUserName(ctx context.Context, q Querier, userID, name string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE users SET name=? WHERE id=?`, name, userID)
	return err
}

// AddressKeyCount counts the keys of one of an account's addresses.
func AddressKeyCount(ctx context.Context, q Querier, userID, addressID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM address_keys k JOIN addresses a ON a.id=k.address_id
		WHERE k.address_id=? AND a.user_id=?`, addressID, userID).Scan(&n)
	return n, err
}

// UserAddressCount counts an account's addresses.
func UserAddressCount(ctx context.Context, q Querier, userID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM addresses WHERE user_id=?`, userID).Scan(&n)
	return n, err
}

// OrderAddresses puts an account's addresses in the order given, which
// must name each of them exactly once. It reports false, changing nothing
// it keeps, when the list doesn't: run it in a transaction and roll back.
// Places become 1, 2, ..., whatever they were before.
func OrderAddresses(ctx context.Context, q Querier, userID string, ids []string) (bool, error) {
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if seen[id] {
			return false, nil
		}
		seen[id] = true
	}
	ctx = ctxWrite(ctx)
	n, err := UserAddressCount(ctx, q, userID)
	if err != nil || n != len(ids) {
		return false, err
	}
	// As many distinct IDs as addresses, each one the account's: every
	// address is named once.
	for i, id := range ids {
		res, err := q.ExecContext(ctx, `UPDATE addresses SET ord=? WHERE id=? AND user_id=?`, i+1, id, userID)
		if err != nil {
			return false, err
		}
		m, err := res.RowsAffected()
		if err != nil || m == 0 {
			return false, err
		}
	}
	return true, nil
}
