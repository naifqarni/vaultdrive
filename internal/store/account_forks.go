package store

import (
	"context"
	"database/sql"
	"errors"
)

// ForkGrant is what a signed-in session hands to the session it forks:
// its account and itself, the encrypted payload, whether the child stands
// alone, whether an administrator opened the parent as the account (and
// who), and what kind of sign-in the child is.
type ForkGrant struct {
	UserID, ParentUID, Payload string
	Independent, ByAdmin       int
	AdminUserID, ChildKind     string
}

// Fork is a pending session fork. UserID is not valid while a device-flow
// fork waits for approval.
type Fork struct {
	UserID, ParentUID, Payload sql.NullString
	Independent, ByAdmin       int
	AdminUserID, ChildKind     string
	Expires                    int64
}

// CancelFork removes a fork that userID pushed, or a device-flow fork
// nobody approved. ErrNotFound when there is none.
func CancelFork(ctx context.Context, q Querier, selector, userID string) error {
	return affected(q.ExecContext(ctxWrite(ctx), `DELETE FROM session_forks WHERE selector=? AND (user_id=? OR user_id IS NULL)`, selector, userID))
}

// PruneForks removes the forks that expired before now.
func PruneForks(ctx context.Context, q Querier, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM session_forks WHERE expires<?`, now)
	return err
}

// ApproveDeviceFork fills the unapproved, unexpired device-flow fork with
// this user code and returns its selector. ErrNotFound when there is none.
func ApproveDeviceFork(ctx context.Context, q Querier, g ForkGrant, userCode string, now int64) (string, error) {
	var sel string
	err := q.QueryRowContext(ctxWrite(ctx), `UPDATE session_forks SET user_id=?, parent_uid=?, payload=?, independent=?, by_admin=?, admin_user_id=?, child_kind=?
		WHERE user_code=? AND user_id IS NULL AND expires>=? RETURNING selector`,
		g.UserID, g.ParentUID, g.Payload, g.Independent, g.ByAdmin, g.AdminUserID, g.ChildKind, userCode, now).Scan(&sel)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return sel, err
}

// AddFork records a fork pushed by a signed-in session.
func AddFork(ctx context.Context, q Querier, selector string, g ForkGrant, expires int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO session_forks(selector,user_id,parent_uid,payload,independent,by_admin,admin_user_id,child_kind,expires) VALUES(?,?,?,?,?,?,?,?,?)`,
		selector, g.UserID, g.ParentUID, g.Payload, g.Independent, g.ByAdmin, g.AdminUserID, g.ChildKind, expires)
	return err
}

// AddDeviceFork records a device-flow fork that waits for a signed-in
// session to approve its user code.
func AddDeviceFork(ctx context.Context, q Querier, selector, userCode string, expires int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO session_forks(selector,user_code,expires) VALUES(?,?,?)`, selector, userCode, expires)
	return err
}

// PendingDeviceFork is the selector of the unapproved, unexpired
// device-flow fork with this user code. ErrNotFound when there is none.
func PendingDeviceFork(ctx context.Context, q Querier, userCode string, now int64) (string, error) {
	var sel string
	err := q.QueryRowContext(ctx, `SELECT selector FROM session_forks WHERE user_code=? AND user_id IS NULL AND expires>=?`, userCode, now).Scan(&sel)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return sel, err
}

// GetFork reads a fork. ErrNotFound when there is none.
func GetFork(ctx context.Context, q Querier, selector string) (Fork, error) {
	var f Fork
	err := q.QueryRowContext(ctx, `SELECT user_id, parent_uid, payload, independent, by_admin, admin_user_id, child_kind, expires FROM session_forks WHERE selector=?`, selector).
		Scan(&f.UserID, &f.ParentUID, &f.Payload, &f.Independent, &f.ByAdmin, &f.AdminUserID, &f.ChildKind, &f.Expires)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return f, err
}

// TakeFork uses a fork up. ErrNotFound when it is already gone (pulled
// concurrently).
func TakeFork(ctx context.Context, q Querier, selector string) error {
	return affected(q.ExecContext(ctxWrite(ctx), `DELETE FROM session_forks WHERE selector=?`, selector))
}

// SessionOfUser reports whether session uid exists and is userID's.
func SessionOfUser(ctx context.Context, q Querier, uid, userID string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions WHERE uid=? AND user_id=?`, uid, userID).Scan(&n)
	return n > 0, err
}

// MarkForkByAdmin records that session uid, forked from one an
// administrator opened as the account, is adminUserID's too.
func MarkForkByAdmin(ctx context.Context, q Querier, uid, adminUserID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE session_info SET by_admin=1, admin_user_id=? WHERE uid=?`, adminUserID, uid)
	return err
}

// SetSessionParent records that session uid was forked from parent and
// ends with it.
func SetSessionParent(ctx context.Context, q Querier, uid, parent string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE session_info SET parent_uid=? WHERE uid=?`, parent, uid)
	return err
}

// SessionAdmin reports whether an administrator opened session uid as the
// account (1), and who. ErrNotFound when the session has no record.
func SessionAdmin(ctx context.Context, q Querier, uid string) (byAdmin int, adminUserID string, err error) {
	err = q.QueryRowContext(ctx, `SELECT by_admin, admin_user_id FROM session_info WHERE uid=?`, uid).Scan(&byAdmin, &adminUserID)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return byAdmin, adminUserID, err
}
