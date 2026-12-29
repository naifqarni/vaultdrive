package store

import (
	"context"
	"database/sql"
	"errors"
)

// SecurityKey is a registered security key as its owner's list shows it.
type SecurityKey struct {
	ID, Name, Format string
}

// SecurityKeys are an account's security keys, oldest first.
func SecurityKeys(ctx context.Context, q Querier, userID string) ([]SecurityKey, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, name, format FROM fido2_keys WHERE user_id=? ORDER BY created, id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SecurityKey{}
	for rows.Next() {
		var k SecurityKey
		if err := rows.Scan(&k.ID, &k.Name, &k.Format); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// SecurityKeyCount counts an account's security keys.
func SecurityKeyCount(ctx context.Context, q Querier, userID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM fido2_keys WHERE user_id=?`, userID).Scan(&n)
	return n, err
}

// SecurityKeyRegistered reports whether a credential ID is registered, by
// anyone.
func SecurityKeyRegistered(ctx context.Context, q Querier, id string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM fido2_keys WHERE id=?`, id).Scan(&n)
	return n > 0, err
}

// AddSecurityKey registers a security key.
func AddSecurityKey(ctx context.Context, q Querier, id, userID string, publicKey []byte, name, format string, signCount uint32, created int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO fido2_keys(id,user_id,public_key,name,format,sign_count,created) VALUES(?,?,?,?,?,?,?)`,
		id, userID, publicKey, name, format, signCount, created)
	return err
}

// DeleteSecurityKey removes one of an account's security keys. ErrNotFound
// when it has no such key.
func DeleteSecurityKey(ctx context.Context, q Querier, userID, id string) error {
	return affected(q.ExecContext(ctxWrite(ctx), `DELETE FROM fido2_keys WHERE id=? AND user_id=?`, id, userID))
}

// RenameSecurityKey renames one of an account's security keys. ErrNotFound
// when it has no such key.
func RenameSecurityKey(ctx context.Context, q Querier, userID, id, name string) error {
	return affected(q.ExecContext(ctxWrite(ctx), `UPDATE fido2_keys SET name=? WHERE id=? AND user_id=?`, name, id, userID))
}

// SecurityKeyForAssertion is the public key and signature counter of one
// of an account's security keys. ErrNotFound when it has no such key.
func SecurityKeyForAssertion(ctx context.Context, q Querier, userID, id string) (publicKey []byte, signCount int64, err error) {
	err = q.QueryRowContext(ctx, `SELECT public_key, sign_count FROM fido2_keys WHERE id=? AND user_id=?`, id, userID).Scan(&publicKey, &signCount)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return publicKey, signCount, err
}

// AdvanceSignCount stores a security key's new signature counter, only if
// it grows, or if the key keeps no counter (0, stored and new). It reports
// whether it did: of two answers with the same non-zero counter, only one
// gets through, and a 0 never overwrites a counter another answer just
// stored. Keys without a counter rely on single-use challenges alone.
func AdvanceSignCount(ctx context.Context, q Querier, userID, id string, signCount uint32) (bool, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE fido2_keys SET sign_count=?1 WHERE id=?2 AND user_id=?3 AND (sign_count<?1 OR (?1=0 AND sign_count=0))`,
		int64(signCount), id, userID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}
