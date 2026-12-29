package store

import (
	"context"
	"database/sql"
	"errors"
)

// SessionPolicy is an organization's rules for its members' sessions: how
// long they last and may stay idle (0: the default), how many sign-ins
// at once (0: no limit), whether only a signed-in session may end others,
// and the administrators' own lifetime and idle timeout.
type SessionPolicy struct {
	MaxAgeHours, IdleMinutes           int64
	Updated                            int64
	UpdatedBy                          string
	MaxWeb, MaxDevice                  int64
	EndNeedsSession                    bool
	AdminMaxAgeHours, AdminIdleMinutes int64
}

// GetSessionPolicy is an organization's session rules, the zero policy
// when it has made none.
func GetSessionPolicy(ctx context.Context, q Querier, orgID string) (SessionPolicy, error) {
	var p SessionPolicy
	err := q.QueryRowContext(ctx, `SELECT max_age_hours, idle_minutes, updated, updated_by, max_web_sessions, max_device_sessions,
		end_needs_session, admin_max_age_hours, admin_idle_minutes FROM org_session_policies WHERE org_id=?`, orgID).
		Scan(&p.MaxAgeHours, &p.IdleMinutes, &p.Updated, &p.UpdatedBy, &p.MaxWeb, &p.MaxDevice, &p.EndNeedsSession, &p.AdminMaxAgeHours, &p.AdminIdleMinutes)
	if errors.Is(err, sql.ErrNoRows) {
		return SessionPolicy{}, nil
	}
	return p, err
}

// PutSessionPolicy sets an organization's session rules.
func PutSessionPolicy(ctx context.Context, q Querier, orgID string, p SessionPolicy) error {
	end := 0
	if p.EndNeedsSession {
		end = 1
	}
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO org_session_policies(org_id, max_age_hours, idle_minutes, updated, updated_by,
		max_web_sessions, max_device_sessions, end_needs_session, admin_max_age_hours, admin_idle_minutes) VALUES(?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(org_id) DO UPDATE SET max_age_hours=excluded.max_age_hours, idle_minutes=excluded.idle_minutes,
		updated=excluded.updated, updated_by=excluded.updated_by, max_web_sessions=excluded.max_web_sessions,
		max_device_sessions=excluded.max_device_sessions, end_needs_session=excluded.end_needs_session,
		admin_max_age_hours=excluded.admin_max_age_hours, admin_idle_minutes=excluded.admin_idle_minutes`,
		orgID, p.MaxAgeHours, p.IdleMinutes, p.Updated, p.UpdatedBy, p.MaxWeb, p.MaxDevice, end, p.AdminMaxAgeHours, p.AdminIdleMinutes)
	return err
}

// TouchSession records that a session was used at now.
func TouchSession(ctx context.Context, q Querier, uid string, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE sessions SET last_seen=? WHERE uid=?`, now, uid)
	return err
}

// RefreshFacts is what a session's refresh needs to apply its rules: the
// account, its tenant, when the session was last used, the account's
// active membership role (0 for none), and whether an administrator opened
// it as the member.
type RefreshFacts struct {
	Tenant, UserID string
	LastSeen       int64
	Role           int
	ByAdmin        bool
}

// GetRefreshFacts reads a session's RefreshFacts; sql.ErrNoRows for no
// such session.
func GetRefreshFacts(ctx context.Context, q Querier, uid string) (RefreshFacts, error) {
	var f RefreshFacts
	var byAdmin int
	err := q.QueryRowContext(ctx, `SELECT u.tenant_id, u.id, s.last_seen,
		COALESCE((SELECT m.role FROM org_members m WHERE m.user_id=u.id AND m.state=1 LIMIT 1),0),
		COALESCE((SELECT i.by_admin FROM session_info i WHERE i.uid=s.uid),0)
		FROM sessions s JOIN users u ON u.id=s.user_id WHERE s.uid=?`, uid).
		Scan(&f.Tenant, &f.UserID, &f.LastSeen, &f.Role, &byAdmin)
	f.ByAdmin = byAdmin != 0
	return f, err
}

// AccountSession is one session of an account as an administrator lists
// it.
type AccountSession struct {
	UID, Parent, AppVersion    string
	Created, LastSeen, Rotated int64
}

// AccountSessions are an account's sessions, newest first.
func AccountSessions(ctx context.Context, q Querier, userID string) ([]AccountSession, error) {
	rows, err := q.QueryContext(ctx, `SELECT s.uid, s.created, s.last_seen, s.rotated_at, COALESCE(i.parent_uid,''), COALESCE(i.app_version,'')
		FROM sessions s LEFT JOIN session_info i ON i.uid=s.uid WHERE s.user_id=? ORDER BY s.created DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AccountSession{}
	for rows.Next() {
		var a AccountSession
		if err := rows.Scan(&a.UID, &a.Created, &a.LastSeen, &a.Rotated, &a.Parent, &a.AppVersion); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// SessionsOpenedAsMembersBy are the sessions administrator adminUserID
// opened as members: by admin_user_id, and through their own session
// that is the parent.
func SessionsOpenedAsMembersBy(ctx context.Context, q Querier, adminUserID string) ([]string, error) {
	return strings1(ctx, q, `SELECT i.uid FROM session_info i WHERE i.by_admin=1 AND i.admin_user_id=?1
		UNION SELECT i.uid FROM session_info i JOIN sessions p ON p.uid=i.parent_uid
		WHERE p.user_id=?1 AND i.by_admin=1 AND i.uid NOT IN (SELECT uid FROM sessions WHERE user_id=?1)`, adminUserID)
}

// AdminSessionsAs are the sessions administrators opened as member
// memberUserID.
func AdminSessionsAs(ctx context.Context, q Querier, memberUserID string) ([]string, error) {
	return strings1(ctx, q, `SELECT s.uid FROM sessions s JOIN session_info i ON i.uid=s.uid WHERE s.user_id=? AND i.by_admin=1`, memberUserID)
}

// ForkedSessions are the sessions forked from session uid.
func ForkedSessions(ctx context.Context, q Querier, uid string) ([]string, error) {
	return strings1(ctx, q, `SELECT uid FROM session_info WHERE parent_uid=?`, uid)
}

// DeleteSession removes a session and what hangs off it: its limit, its
// second-factor scope, the forks it offered and its info.
func DeleteSession(ctx context.Context, q Querier, uid string) error {
	ctx = ctxWrite(ctx)
	for _, s := range []string{
		`DELETE FROM session_limits WHERE uid=?`,
		`DELETE FROM session_scope_2fa WHERE uid=?`,
		`DELETE FROM session_forks WHERE parent_uid=?`,
		`DELETE FROM session_info WHERE uid=?`,
		`DELETE FROM sessions WHERE uid=?`,
	} {
		if _, err := q.ExecContext(ctx, s, uid); err != nil {
			return err
		}
	}
	return nil
}
