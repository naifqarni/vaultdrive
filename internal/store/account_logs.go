package store

import "context"

// AuthLogEntry is one sign-in event an account sees in its security log:
// when, what, from where, and, for a sign-in, whether its session went on
// to give a second factor.
type AuthLogEntry struct {
	Time       int64
	Action, IP string
	TwoFactor  bool
}

// AuthLogs are a page of an account's own sign-in events in its
// organization's audit log, newest first, after event since and among
// actions, with how many there are in all.
func AuthLogs(ctx context.Context, q Querier, userID string, since int64, actions []string, limit, offset int) (int, []AuthLogEntry, error) {
	where := `tenant_id=(SELECT tenant_id FROM users WHERE id=?) AND actor_user=? AND e.id>? AND action = ANY(?)`
	args := []any{userID, userID, since, actions}
	var total int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events e WHERE `+where, args...).Scan(&total); err != nil {
		return 0, nil, err
	}
	// A sign-in that went on to ask for the second factor shows as
	// "awaiting 2FA"; the second factor is the sign-in's success.
	rows, err := q.QueryContext(ctx, `SELECT e.time, e.action, e.client_ip,
		EXISTS(SELECT 1 FROM audit_events f WHERE f.actor_session=e.actor_session AND f.actor_session<>''
			AND f.action IN ('auth.second_factor','auth.second_factor_failed'))
		FROM audit_events e WHERE `+where+` ORDER BY e.time DESC, e.id DESC LIMIT ? OFFSET ?`,
		append(args, limit, offset)...)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	out := []AuthLogEntry{}
	for rows.Next() {
		var e AuthLogEntry
		if err := rows.Scan(&e.Time, &e.Action, &e.IP, &e.TwoFactor); err != nil {
			return 0, nil, err
		}
		out = append(out, e)
	}
	return total, out, rows.Err()
}

// LastAuditEventOf is the newest audit event an account made, 0 for none.
func LastAuditEventOf(ctx context.Context, q Querier, userID string) (int64, error) {
	var last int64
	err := q.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0) FROM audit_events WHERE actor_user=?`, userID).Scan(&last)
	return last, err
}

// SettingsRow is an account's raw saved settings.
type SettingsRow struct {
	UserID, Data string
}

// SettingsContaining are the saved settings whose lowercased text matches
// the LIKE pattern (escaped with \). It only narrows the rows: the caller
// checks each one.
func SettingsContaining(ctx context.Context, q Querier, pattern string) ([]SettingsRow, error) {
	rows, err := q.QueryContext(ctx, `SELECT user_id, data FROM user_settings WHERE LOWER(data) COLLATE "C" ILIKE ? ESCAPE '\'`, pattern)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SettingsRow{}
	for rows.Next() {
		var r SettingsRow
		if err := rows.Scan(&r.UserID, &r.Data); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// AddressOwners are the accounts with an address equal to email
// (lowercase).
func AddressOwners(ctx context.Context, q Querier, email string) ([]string, error) {
	return strings1(ctx, q, `SELECT user_id FROM addresses WHERE LOWER(email)=?`, email)
}

// EnabledOrgAdminsExcept are an organization's enabled administrators
// (role, state) besides userID, owner first, then oldest.
func EnabledOrgAdminsExcept(ctx context.Context, q Querier, orgID string, role, state int, userID string) ([]string, error) {
	return strings1(ctx, q, `SELECT user_id FROM org_members WHERE org_id=? AND role=? AND state=? AND user_id IS NOT NULL AND user_id<>?
		ORDER BY owner DESC, created, id`, orgID, role, state, userID)
}
