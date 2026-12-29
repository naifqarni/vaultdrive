package store

import (
	"context"
	"database/sql"
	"errors"
)

// SessionRuleMember is what a user's session rules depend on: their
// tenant, and their active membership ("" and 0 for none). A missing user
// answers sql.ErrNoRows.
func SessionRuleMember(ctx context.Context, q Querier, userID string) (tenant, memberID string, role int, err error) {
	err = q.QueryRowContext(ctx, `SELECT u.tenant_id, COALESCE(m.id,''), COALESCE(m.role,0) FROM users u
		LEFT JOIN org_members m ON m.user_id=u.id AND m.state=1 WHERE u.id=?`, userID).Scan(&tenant, &memberID, &role)
	return tenant, memberID, role, err
}

// MemberSessionRule is a member's own session limits: exempt from them,
// or limits replacing the organization's (-1 keeps the organization's).
type MemberSessionRule struct {
	MemberID             string
	Exempt               bool
	Web, Device, Updated int64
}

// GetMemberSessionRule is a member's own session limits; found is false
// when they have none.
func GetMemberSessionRule(ctx context.Context, q Querier, orgID, memberID string) (r MemberSessionRule, found bool, err error) {
	r.MemberID = memberID
	err = q.QueryRowContext(ctx, `SELECT exempt, max_web_sessions, max_device_sessions, updated FROM org_session_member_rules
		WHERE org_id=? AND member_id=?`, orgID, memberID).Scan(&r.Exempt, &r.Web, &r.Device, &r.Updated)
	if errors.Is(err, sql.ErrNoRows) {
		return r, false, nil
	}
	return r, err == nil, err
}

// OrgMemberSessionRules are the members' own session limits of an
// organization, for its members only.
func OrgMemberSessionRules(ctx context.Context, q Querier, orgID string) ([]MemberSessionRule, error) {
	rows, err := q.QueryContext(ctx, `SELECT r.member_id, r.exempt, r.max_web_sessions, r.max_device_sessions, r.updated
		FROM org_session_member_rules r JOIN org_members m ON m.id=r.member_id AND m.org_id=r.org_id WHERE r.org_id=? ORDER BY r.member_id`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MemberSessionRule{}
	for rows.Next() {
		var r MemberSessionRule
		if err := rows.Scan(&r.MemberID, &r.Exempt, &r.Web, &r.Device, &r.Updated); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// PutMemberSessionRule sets a member's own session limits.
func PutMemberSessionRule(ctx context.Context, q Querier, orgID, memberID string, exempt int, web, device, now int64, by string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO org_session_member_rules(org_id, member_id, exempt, max_web_sessions, max_device_sessions, updated, updated_by)
		VALUES(?,?,?,?,?,?,?) ON CONFLICT(org_id, member_id) DO UPDATE SET exempt=excluded.exempt, max_web_sessions=excluded.max_web_sessions,
		max_device_sessions=excluded.max_device_sessions, updated=excluded.updated, updated_by=excluded.updated_by`,
		orgID, memberID, exempt, web, device, now, by)
	return err
}

// DeleteMemberSessionRule removes a member's own session limits.
func DeleteMemberSessionRule(ctx context.Context, q Querier, orgID, memberID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM org_session_member_rules WHERE org_id=? AND member_id=?`, orgID, memberID)
	return err
}

// UserSession is one session of a user, with what groups it into a
// sign-in.
type UserSession struct {
	UID, Parent, SignIn, Kind, AppVersion, Label, Limit string
	Created, Seen, Rotated, Pending                     int64
	ByAdmin                                             bool
}

// UserSessions are a user's sessions, oldest first.
func UserSessions(ctx context.Context, q Querier, userID string) ([]UserSession, error) {
	rows, err := q.QueryContext(ctx, `SELECT s.uid, s.created, s.last_seen, s.rotated_at, COALESCE(i.parent_uid,''),
		COALESCE(i.sign_in_uid,''), COALESCE(i.sign_in_kind,''), COALESCE(i.app_version,''), COALESCE(i.limit_pending,0),
		COALESCE(i.by_admin,0), COALESCE(i.device_label,''), COALESCE(l.kind,'')
		FROM sessions s LEFT JOIN session_info i ON i.uid=s.uid LEFT JOIN session_limits l ON l.uid=s.uid
		WHERE s.user_id=? ORDER BY s.created, s.uid`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UserSession{}
	for rows.Next() {
		var r UserSession
		if err := rows.Scan(&r.UID, &r.Created, &r.Seen, &r.Rotated, &r.Parent, &r.SignIn, &r.Kind, &r.AppVersion, &r.Pending, &r.ByAdmin, &r.Label, &r.Limit); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// MarkSignIn records a session as the first of a new sign-in.
func MarkSignIn(ctx context.Context, q Querier, uid, kind string, state int, label string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE session_info SET sign_in_uid=?, sign_in_kind=?, limit_pending=?, device_label=? WHERE uid=?`,
		uid, kind, state, label, uid)
	return err
}

// JoinSignIn records that a session belongs to sign-in join.
func JoinSignIn(ctx context.Context, q Querier, uid, join string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE session_info SET sign_in_uid=? WHERE uid=?`, join, uid)
	return err
}

// MarkOwnSignIn records a session as the first of its own sign-in, without
// a pending limit.
func MarkOwnSignIn(ctx context.Context, q Querier, uid, kind, label string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE session_info SET sign_in_uid=?, sign_in_kind=?, device_label=? WHERE uid=?`, uid, kind, label, uid)
	return err
}

// SignInPending is a session's sign-in kind, pending limit and creation
// time. A missing session answers sql.ErrNoRows.
func SignInPending(ctx context.Context, q Querier, uid string) (kind string, state int, created int64, err error) {
	err = q.QueryRowContext(ctx, `SELECT i.sign_in_kind, i.limit_pending, s.created FROM session_info i JOIN sessions s ON s.uid=i.uid
		WHERE i.uid=?`, uid).Scan(&kind, &state, &created)
	return kind, state, created, err
}

// SessionLimitPending is a session's pending limit and sign-in kind, 0 and
// "" when it has no session_info.
func SessionLimitPending(ctx context.Context, q Querier, uid string) (state int, kind string, err error) {
	err = q.QueryRowContext(ctx, `SELECT limit_pending, sign_in_kind FROM session_info WHERE uid=?`, uid).Scan(&state, &kind)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", nil
	}
	return state, kind, err
}

// SetLimitPending sets a session's pending limit (0 for none).
func SetLimitPending(ctx context.Context, q Querier, uid string, state int) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE session_info SET limit_pending=? WHERE uid=?`, state, uid)
	return err
}

// ClearSessionParent forgets which session a session was forked from.
func ClearSessionParent(ctx context.Context, q Querier, uid string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE session_info SET parent_uid=NULL WHERE uid=?`, uid)
	return err
}
