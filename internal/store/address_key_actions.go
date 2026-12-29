package store

import (
	"context"
	"database/sql"
	"errors"
)

// An account's own address keys: which is primary, their flags, and deleting
// one (internal/server/account_key_actions.go).

// AddressKeyState is one address key of an account.
type AddressKeyState struct {
	AddressID       string
	Primary, Active bool
	Flags           int
}

// OwnAddressKeyState reads one of the account's address keys (ErrNotFound
// when the account has no such key).
func OwnAddressKeyState(ctx context.Context, q Querier, userID, keyID string) (AddressKeyState, error) {
	var k AddressKeyState
	var primary int
	err := q.QueryRowContext(ctx, `SELECT k.address_id, k.is_primary, ik.key_id IS NULL, k.flags FROM address_keys k
		JOIN addresses a ON a.id=k.address_id LEFT JOIN inactive_address_keys ik ON ik.key_id=k.id
		WHERE k.id=? AND a.user_id=?`, keyID, userID).Scan(&k.AddressID, &primary, &k.Active, &k.Flags)
	if errors.Is(err, sql.ErrNoRows) {
		return k, ErrNotFound
	}
	k.Primary = primary == 1
	return k, err
}

// MakeAddressKeyPrimary makes the key its address's primary key of its
// OpenPGP version, leaving the primary key of the other version as it is.
func MakeAddressKeyPrimary(ctx context.Context, q Querier, addressID, keyID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE address_keys SET is_primary=CASE WHEN id=? THEN 1 ELSE 0 END
		WHERE address_id=? AND key_version=(SELECT key_version FROM address_keys WHERE id=?)`, keyID, addressID, keyID)
	return err
}

// SetAddressKeyFlags sets an address key's flags.
func SetAddressKeyFlags(ctx context.Context, q Querier, keyID string, flags int) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE address_keys SET flags=? WHERE id=?`, flags, keyID)
	return err
}

// AddressKeyInUse says whether a share or a saved link has its passphrase
// encrypted to the key.
func AddressKeyInUse(ctx context.Context, q Querier, keyID string) (bool, error) {
	var used int
	err := q.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM shares WHERE address_key_id=?) +
		(SELECT COUNT(*) FROM bookmarks WHERE address_key_id=?)`, keyID, keyID).Scan(&used)
	return used > 0, err
}

// DeleteAddressKey deletes an address key, with its inactive mark and the
// organization's copy.
func DeleteAddressKey(ctx context.Context, q Querier, keyID string) error {
	ctx = ctxWrite(ctx)
	for _, s := range []string{
		`DELETE FROM inactive_address_keys WHERE key_id=?`,
		`DELETE FROM org_address_keys WHERE key_id=?`,
		`DELETE FROM address_keys WHERE id=?`,
	} {
		if _, err := q.ExecContext(ctx, s, keyID); err != nil {
			return err
		}
	}
	return nil
}
