package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Session token rotation: the refresh and access token hashes of a signed-in
// session (sessions) or of a session before sign-in (guest_sessions)
// (internal/server/session_tokens.go).

// sessionTable refuses any table but the two that hold session tokens: the
// name goes into the SQL text.
func sessionTable(table string) error {
	if table != "sessions" && table != "guest_sessions" {
		return fmt.Errorf("store: %q holds no session tokens", table)
	}
	return nil
}

// MarkSessionTokensUsed records that a session's current token pair reached
// the client.
func MarkSessionTokensUsed(ctx context.Context, q Querier, table, uid string) error {
	if err := sessionTable(table); err != nil {
		return err
	}
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE `+table+` SET current_used=1 WHERE uid=? AND current_used=0`, uid)
	return err
}

// RefreshState is what a refresh checks: the current and previous refresh
// token hashes, when the session began and was last rotated, and whether the
// current pair reached the client.
type RefreshState struct {
	RefreshHash, PrevRefreshHash string
	Created, RotatedAt           int64
	Used                         bool
}

// SessionRefreshState reads a session's refresh state (ErrNotFound for no
// such session).
func SessionRefreshState(ctx context.Context, q Querier, table, uid string) (RefreshState, error) {
	var r RefreshState
	if err := sessionTable(table); err != nil {
		return r, err
	}
	err := q.QueryRowContext(ctx, `SELECT refresh_hash, prev_refresh_hash, created, rotated_at, current_used FROM `+table+` WHERE uid=?`, uid).
		Scan(&r.RefreshHash, &r.PrevRefreshHash, &r.Created, &r.RotatedAt, &r.Used)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return r, err
}

// RotateSessionTokens makes the session's current pair the previous one and
// stores a new current pair, unused, if its refresh hash is still
// oldRefreshHash. It reports whether it rotated: false means a concurrent
// refresh got there first.
func RotateSessionTokens(ctx context.Context, q Querier, table, uid, oldRefreshHash, accessHash, refreshHash string, accessExpires, now int64) (bool, error) {
	if err := sessionTable(table); err != nil {
		return false, err
	}
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE `+table+` SET prev_access_hash=access_hash, prev_refresh_hash=refresh_hash,
		access_hash=?, refresh_hash=?, access_expires=?, rotated_at=?, current_used=0
		WHERE uid=? AND refresh_hash=?`,
		accessHash, refreshHash, accessExpires, now, uid, oldRefreshHash)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// DeleteGuestSession ends a session from before sign-in.
func DeleteGuestSession(ctx context.Context, q Querier, uid string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM guest_sessions WHERE uid=?`, uid)
	return err
}
