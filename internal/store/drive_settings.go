package store

import (
	"context"
	"database/sql"
	"errors"
)

// A user's Drive settings and their encrypted search key.

// DriveSettings returns a user's stored Drive settings (a JSON object), or
// "" when they never changed one.
func DriveSettings(ctx context.Context, q Querier, userID string) (string, error) {
	var raw string
	err := q.QueryRowContext(ctx, `SELECT settings FROM drive_settings WHERE user_id=?`, userID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return raw, err
}

// SetDriveSettings stores a user's Drive settings (a JSON object).
func SetDriveSettings(ctx context.Context, q Querier, userID, settings string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO drive_settings(user_id,settings) VALUES(?,?)
		ON CONFLICT(user_id) DO UPDATE SET settings=excluded.settings`, userID, settings)
	return err
}

// SearchKey is a user's search key, encrypted by their client, and its
// version (1 for the first, one more for each replacement).
type SearchKey struct {
	EncryptedKey string
	Version      int
}

// GetSearchKey returns a user's search key, or ErrNotFound.
func GetSearchKey(ctx context.Context, q Querier, userID string) (SearchKey, error) {
	var k SearchKey
	err := q.QueryRowContext(ctx, `SELECT encrypted_key, version FROM search_keys WHERE user_id=?`, userID).Scan(&k.EncryptedKey, &k.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return k, ErrNotFound
	}
	return k, err
}

// PutSearchKey stores a user's search key, replacing the one there.
func PutSearchKey(ctx context.Context, q Querier, userID string, k SearchKey) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO search_keys(user_id,encrypted_key,version) VALUES(?,?,?)
		ON CONFLICT(user_id) DO UPDATE SET encrypted_key=excluded.encrypted_key, version=excluded.version`,
		userID, k.EncryptedKey, k.Version)
	return err
}
