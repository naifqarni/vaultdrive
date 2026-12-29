package store

import (
	"context"
	"database/sql"
	"errors"
)

// OpenPQUpgrade sets the end of a session's window for its account's
// first post-quantum keys.
func OpenPQUpgrade(ctx context.Context, q Querier, uid string, until int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE session_info SET pq_upgrade_until=? WHERE uid=?`, until, uid)
	return err
}

// InheritPQUpgrade gives a forked session its parent's window (none when
// the parent has gone).
func InheritPQUpgrade(ctx context.Context, q Querier, parentUID, uid string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE session_info SET pq_upgrade_until=COALESCE((SELECT p.pq_upgrade_until FROM session_info p WHERE p.uid=?1), 0)
		WHERE uid=?2`, parentUID, uid)
	return err
}

// PQUpgradeUntil is the end of a session's window (ErrNotFound when there
// is no such session).
func PQUpgradeUntil(ctx context.Context, q Querier, uid string) (int64, error) {
	var until int64
	err := q.QueryRowContext(ctx, `SELECT pq_upgrade_until FROM session_info WHERE uid=?`, uid).Scan(&until)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return until, err
}

// V6UserKeys are an account's active v6 user keys.
func V6UserKeys(ctx context.Context, q Querier, userID string) ([]string, error) {
	return strings1(ctx, q, `SELECT private_key FROM user_keys WHERE user_id=? AND key_version=6 AND active=1`, userID)
}

// V6AddressKeys are an address's v6 keys.
func V6AddressKeys(ctx context.Context, q Querier, addressID string) ([]string, error) {
	return strings1(ctx, q, `SELECT private_key FROM address_keys WHERE address_id=? AND key_version=6`, addressID)
}

// V6KeyCount counts an account's v6 keys, user and address keys together.
func V6KeyCount(ctx context.Context, q Querier, userID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM user_keys WHERE user_id=? AND key_version=6) +
		(SELECT COUNT(*) FROM address_keys k JOIN addresses a ON a.id=k.address_id WHERE a.user_id=? AND k.key_version=6)`,
		userID, userID).Scan(&n)
	return n, err
}

// PrimaryUserKey is an account's primary user key, active or not
// (ErrNotFound for none).
func PrimaryUserKey(ctx context.Context, q Querier, userID string) (string, error) {
	var armored string
	err := q.QueryRowContext(ctx, `SELECT private_key FROM user_keys WHERE user_id=? AND is_primary=1 ORDER BY id LIMIT 1`, userID).Scan(&armored)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return armored, err
}

// AddUserKey adds a user key. A primary one takes over from the account's
// other keys. Run it in a transaction.
func AddUserKey(ctx context.Context, q Querier, id, userID, privateKey string, primary bool, version int) error {
	ctx = ctxWrite(ctx)
	p := 0
	if primary {
		p = 1
		if _, err := q.ExecContext(ctx, `UPDATE user_keys SET is_primary=0 WHERE user_id=?`, userID); err != nil {
			return err
		}
	}
	_, err := q.ExecContext(ctx, `INSERT INTO user_keys(id,user_id,private_key,is_primary,key_version) VALUES(?,?,?,?,?)`,
		id, userID, privateKey, p, version)
	return err
}

// KeepTokenBeforeUpgrade keeps one of an account's address keys' token and
// signature as they were before the post-quantum upgrade replaces them
// (ErrNotFound when the key isn't the account's).
func KeepTokenBeforeUpgrade(ctx context.Context, q Querier, userID, keyID string) error {
	return affected(q.ExecContext(ctxWrite(ctx), `UPDATE address_keys SET token_before_upgrade=token, signature_before_upgrade=signature
		WHERE id=? AND address_id IN (SELECT id FROM addresses WHERE user_id=?)`, keyID, userID))
}
