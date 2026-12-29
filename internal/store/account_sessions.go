package store

import (
	"context"
	"database/sql"
	"errors"
)

// SessionTokens are what checks a session's access token: the current
// hash and its expiry, and the previous hash in its grace window after a
// rotation.
type SessionTokens struct {
	AccessHash, PrevAccessHash string
	AccessExpires, RotatedAt   int64
	CurrentUsed                bool
}

// CreateSession records a new signed-in session, replacing the guest
// session of the same UID. Run it in the transaction that checked the
// account may sign in.
func CreateSession(ctx context.Context, q Querier, uid, userID, accessHash, refreshHash string, accessExpires, created int64) error {
	ctx = ctxWrite(ctx)
	if _, err := q.ExecContext(ctx, `DELETE FROM guest_sessions WHERE uid=?`, uid); err != nil {
		return err
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO sessions(uid,user_id,access_hash,refresh_hash,access_expires,created) VALUES(?,?,?,?,?,?)`,
		uid, userID, accessHash, refreshHash, accessExpires, created); err != nil {
		return err
	}
	_, err := q.ExecContext(ctx, `INSERT INTO session_info(uid) VALUES(?)`, uid)
	return err
}

// SessionAccess returns a signed-in session's account and access token
// state. ErrNotFound when there is no such session.
func SessionAccess(ctx context.Context, q Querier, uid string) (userID string, t SessionTokens, err error) {
	err = q.QueryRowContext(ctx, `SELECT user_id, access_hash, access_expires, prev_access_hash, rotated_at FROM sessions WHERE uid=?`, uid).
		Scan(&userID, &t.AccessHash, &t.AccessExpires, &t.PrevAccessHash, &t.RotatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return userID, t, err
}

// GuestSessionAccess returns a guest session's access token state.
// ErrNotFound when there is no such guest session.
func GuestSessionAccess(ctx context.Context, q Querier, uid string) (SessionTokens, error) {
	var t SessionTokens
	err := q.QueryRowContext(ctx, `SELECT access_hash, access_expires, prev_access_hash, rotated_at, current_used FROM guest_sessions WHERE uid=?`, uid).
		Scan(&t.AccessHash, &t.AccessExpires, &t.PrevAccessHash, &t.RotatedAt, &t.CurrentUsed)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return t, err
}

// AddGuestSession records a session that has no account yet.
func AddGuestSession(ctx context.Context, q Querier, uid, accessHash, refreshHash string, accessExpires, created int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO guest_sessions(uid,access_hash,refresh_hash,access_expires,created) VALUES(?,?,?,?,?)`,
		uid, accessHash, refreshHash, accessExpires, created)
	return err
}

// SessionLocalID returns the number a session has in its browser (the /u/N/
// of web URLs). ErrNotFound when the session has no record.
func SessionLocalID(ctx context.Context, q Querier, uid string) (int, error) {
	var id int
	err := q.QueryRowContext(ctx, `SELECT local_id FROM session_info WHERE uid=?`, uid).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return id, err
}

// SetSessionLocalID sets the number a session has in its browser.
func SetSessionLocalID(ctx context.Context, q Querier, uid string, id int) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE session_info SET local_id=? WHERE uid=?`, id, uid)
	return err
}

// SessionForks returns the sessions opened from uid; with adminOnly, only
// those an administrator opened from it as a member.
func SessionForks(ctx context.Context, q Querier, uid string, adminOnly bool) ([]string, error) {
	query := `SELECT uid FROM session_info WHERE parent_uid=?`
	if adminOnly {
		query += ` AND by_admin=1`
	}
	return strings1(ctx, q, query, uid)
}

// DetachSessionForks makes the sessions opened from uid stand alone.
//
// It and DeleteSessionRows run with the context they are given, which
// ending a session already keeps from cancellation and bounds in time.
func DetachSessionForks(ctx context.Context, q Querier, uid string) error {
	_, err := q.ExecContext(ctx, `UPDATE session_info SET parent_uid=NULL WHERE parent_uid=?`, uid)
	return err
}

// DeleteSessionRows removes a session with its record, its sign-in limit
// and its two-factor scope.
func DeleteSessionRows(ctx context.Context, q Querier, uid string) error {
	for _, query := range []string{
		`DELETE FROM sessions WHERE uid=?`,
		`DELETE FROM session_info WHERE uid=?`,
		`DELETE FROM session_limits WHERE uid=?`,
		`DELETE FROM session_scope_2fa WHERE uid=?`,
	} {
		if _, err := q.ExecContext(ctx, query, uid); err != nil {
			return err
		}
	}
	return nil
}

// OtherSessions returns an account's sessions besides except.
func OtherSessions(ctx context.Context, q Querier, userID, except string) ([]string, error) {
	return strings1(ctx, q, `SELECT uid FROM sessions WHERE user_id=? AND uid<>?`, userID, except)
}

// DetachSession makes a session stand alone, so it outlives the session it
// was opened from.
func DetachSession(ctx context.Context, q Querier, uid string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE session_info SET parent_uid=NULL WHERE uid=?`, uid)
	return err
}

// SessionOwner returns the account of a signed-in session. ErrNotFound when
// there is no such session.
func SessionOwner(ctx context.Context, q Querier, uid string) (string, error) {
	var owner string
	err := q.QueryRowContext(ctx, `SELECT user_id FROM sessions WHERE uid=?`, uid).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return owner, err
}

// SessionPersistent reports whether a session's cookies outlive the
// browser. False when the session has no record.
func SessionPersistent(ctx context.Context, q Querier, uid string) (bool, error) {
	var persistent int
	err := q.QueryRowContext(ctx, `SELECT persistent FROM session_info WHERE uid=?`, uid).Scan(&persistent)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return persistent == 1, err
}

// SetSessionPersistent sets whether a session's cookies outlive the
// browser.
func SetSessionPersistent(ctx context.Context, q Querier, uid string, on bool) error {
	v := 0
	if on {
		v = 1
	}
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE session_info SET persistent=? WHERE uid=?`, v, uid)
	return err
}

// BrowserAccount returns the account behind a session of this browser: its
// name, display name and the session's number in the browser (0 without a
// record). ErrNotFound when there is no such account.
func BrowserAccount(ctx context.Context, q Querier, uid, userID string) (name, display string, localID int, err error) {
	err = q.QueryRowContext(ctx, `SELECT u.name, u.display_name, COALESCE(i.local_id,0) FROM users u
		LEFT JOIN session_info i ON i.uid=? WHERE u.id=?`, uid, userID).Scan(&name, &display, &localID)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return name, display, localID, err
}

// SessionClientKey returns the key a web client keeps for a session; not
// valid when there is none.
func SessionClientKey(ctx context.Context, q Querier, uid string) (sql.NullString, error) {
	var key sql.NullString
	err := q.QueryRowContext(ctx, `SELECT client_key FROM session_info WHERE uid=?`, uid).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return key, err
}

// SetSessionClientKey stores the key a web client keeps for a session.
func SetSessionClientKey(ctx context.Context, q Querier, uid, key string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO session_info(uid,client_key) VALUES(?,?)
		ON CONFLICT(uid) DO UPDATE SET client_key=excluded.client_key`, uid, key)
	return err
}
