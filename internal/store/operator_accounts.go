package store

import (
	"context"
	"database/sql"
	"errors"
)

// What the operator console shows and changes of accounts, and the audit
// log across every tenant. The console runs with a system scope.

// SharedOrg is true for an organization o that is more than a personal
// account's own: it has a name or more than one member.
const SharedOrg = `(o.name<>'' OR (SELECT COUNT(*) FROM org_members x WHERE x.org_id=o.id) > 1)`

// OperatorOverview is the console's front page.
type OperatorOverview struct {
	Users, Suspended, Organizations, Sessions int64
	UsedSpace, AllocatedSpace, Invites        int64
}

// GetOperatorOverview counts the server's accounts, organizations,
// sessions, storage and sign-up invitations.
func GetOperatorOverview(ctx context.Context, q Querier) (OperatorOverview, error) {
	var o OperatorOverview
	err := q.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM users),
		(SELECT COUNT(*) FROM users WHERE suspended<>0),
		(SELECT COUNT(*) FROM organizations o WHERE `+SharedOrg+`),
		(SELECT COUNT(*) FROM sessions),
		COALESCE((SELECT SUM(bytes) FROM volume_usage),0),
		COALESCE((SELECT SUM(max_space) FROM users),0),
		(SELECT COUNT(*) FROM signup_invites)`).
		Scan(&o.Users, &o.Suspended, &o.Organizations, &o.Sessions, &o.UsedSpace, &o.AllocatedSpace, &o.Invites)
	return o, err
}

// OperatorUser is one account in the console's list.
type OperatorUser struct {
	ID, Name, Email, OrgID, OrgName    string
	MaxSpace, Created, Suspended, Used int64
	Role, Sessions, LastSignIn, TOTP   int64
	SecurityKeys                       int64
	SSO                                bool
}

// OperatorUsers lists accounts, newest first, one page of limit from
// offset, and counts every match. With raw set, only accounts whose name
// or an address matches the ILIKE pattern, or whose user or organization
// ID is raw.
func OperatorUsers(ctx context.Context, q Querier, raw, pattern string, limit, offset int) ([]OperatorUser, int64, error) {
	where, args := "", []any{}
	if raw != "" {
		where = `WHERE LOWER(u.name) COLLATE "C" ILIKE ? ESCAPE '\' OR u.id=? OR u.tenant_id=? OR u.id IN (SELECT user_id FROM addresses WHERE LOWER(email) COLLATE "C" ILIKE ? ESCAPE '\')`
		args = append(args, pattern, raw, raw, pattern)
	}
	var total int64
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM users u `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := q.QueryContext(ctx, `SELECT u.id, u.name, u.max_space, u.created, u.suspended,
		COALESCE((SELECT email FROM addresses a WHERE a.user_id=u.id ORDER BY a.ord LIMIT 1),''),
		COALESCE((SELECT SUM(vu.bytes) FROM volume_usage vu JOIN volumes v ON v.id=vu.volume_id WHERE v.user_id=u.id AND v.org_id=''),0),
		COALESCE((SELECT o.id FROM org_members m JOIN organizations o ON o.id=m.org_id WHERE m.user_id=u.id AND `+SharedOrg+`),''),
		COALESCE((SELECT o.name FROM org_members m JOIN organizations o ON o.id=m.org_id WHERE m.user_id=u.id),''),
		COALESCE((SELECT m.role FROM org_members m JOIN organizations o ON o.id=m.org_id WHERE m.user_id=u.id AND `+SharedOrg+`),0),
		(SELECT COUNT(*) FROM sessions s WHERE s.user_id=u.id),
		COALESCE((SELECT MAX(s.created) FROM sessions s WHERE s.user_id=u.id),0),
		(SELECT COUNT(*) FROM totp t WHERE t.user_id=u.id AND t.secret IS NOT NULL), (SELECT COUNT(*) FROM fido2_keys k WHERE k.user_id=u.id), u.sso
		FROM users u `+where+` ORDER BY u.created DESC, u.id LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []OperatorUser{}
	for rows.Next() {
		var u OperatorUser
		if err := rows.Scan(&u.ID, &u.Name, &u.MaxSpace, &u.Created, &u.Suspended, &u.Email, &u.Used, &u.OrgID, &u.OrgName, &u.Role,
			&u.Sessions, &u.LastSignIn, &u.TOTP, &u.SecurityKeys, &u.SSO); err != nil {
			return nil, 0, err
		}
		out = append(out, u)
	}
	return out, total, rows.Err()
}

// UserNameAndTenant reads an account's login name and tenant. None is
// ErrNotFound.
func UserNameAndTenant(ctx context.Context, q Querier, id string) (name, tenant string, err error) {
	err = q.QueryRowContext(ctx, `SELECT name, tenant_id FROM users WHERE id=?`, id).Scan(&name, &tenant)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return name, tenant, err
}

// SuspendUser marks an account suspended from now, unless it is already.
func SuspendUser(ctx context.Context, q Querier, id string, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE users SET suspended=? WHERE id=? AND suspended=0`, now, id)
	return err
}

// UnsuspendUser lifts the operator's and the sign-in service's suspension
// of an account.
func UnsuspendUser(ctx context.Context, q Querier, id string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE users SET suspended=0, scim_suspended=0 WHERE id=?`, id)
	return err
}

// SharedOrgMembership is the organization, and membership, an account
// shares with others; ok is false for an account on its own.
func SharedOrgMembership(ctx context.Context, q Querier, userID string) (orgID, memberID string, ok bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT o.id, m.id FROM org_members m JOIN organizations o ON o.id=m.org_id
		WHERE m.user_id=? AND `+SharedOrg, userID).Scan(&orgID, &memberID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	return orgID, memberID, err == nil, err
}

// DeleteUserSessions deletes every session of an account, with the rows
// kept beside each one, and the forks it approved that no app has pulled.
func DeleteUserSessions(ctx context.Context, q Querier, userID string) error {
	ctx = ctxWrite(ctx)
	for _, s := range []string{
		`DELETE FROM session_limits WHERE uid IN (SELECT uid FROM sessions WHERE user_id=?)`,
		`DELETE FROM session_scope_2fa WHERE uid IN (SELECT uid FROM sessions WHERE user_id=?)`,
		`DELETE FROM session_info WHERE uid IN (SELECT uid FROM sessions WHERE user_id=?)`,
		`DELETE FROM sessions WHERE user_id=?`,
		`DELETE FROM session_forks WHERE user_id=?`,
	} {
		if _, err := q.ExecContext(ctx, s, userID); err != nil {
			return err
		}
	}
	return nil
}

// SignInStanding reads whether an account is suspended and its
// membership's state (none: enabled, the value passed). An unknown
// account is sql.ErrNoRows, as callers that sign people in expect.
func SignInStanding(ctx context.Context, q Querier, userID string, enabled int) (suspended, memberState int64, err error) {
	err = q.QueryRowContext(ctx, `SELECT u.suspended, COALESCE(m.state, ?) FROM users u LEFT JOIN org_members m ON m.user_id=u.id WHERE u.id=?`,
		enabled, userID).Scan(&suspended, &memberState)
	return suspended, memberState, err
}

// OrgSuspended reports whether the operator suspended an organization; an
// organization that is not there is not.
func OrgSuspended(ctx context.Context, q Querier, orgID string) (bool, error) {
	var on bool
	err := q.QueryRowContext(ctx, `SELECT suspended FROM organizations WHERE id=?`, orgID).Scan(&on)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return on, err
}

// OperatorAuditEvent is one audit event in the console's list.
type OperatorAuditEvent struct {
	ID, Time                            int64
	Tenant, Org, Actor, ActorName       string
	Action, Target, ClientIP, RequestID string
}

// OperatorAuditEvents lists audit events of every tenant, newest first,
// one page of limit from offset, and counts every match. With raw set,
// only events of tenant or actor raw, whose action matches prefix, or
// whose actor's name matches pattern (ILIKE patterns).
func OperatorAuditEvents(ctx context.Context, q Querier, raw, prefix, pattern string, limit, offset int) ([]OperatorAuditEvent, int64, error) {
	where, args := "", []any{}
	if raw != "" {
		where = `WHERE e.tenant_id=? OR e.actor_user=? OR LOWER(e.action) COLLATE "C" ILIKE ? ESCAPE '\' OR LOWER(COALESCE(u.name,'')) COLLATE "C" ILIKE ? ESCAPE '\'`
		args = append(args, raw, raw, prefix, pattern)
	}
	const from = ` FROM audit_events e LEFT JOIN users u ON u.id=e.actor_user LEFT JOIN organizations o ON o.id=e.tenant_id `
	var total int64
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*)`+from+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := q.QueryContext(ctx, `SELECT e.id, e.time, e.tenant_id, COALESCE(o.name,''), e.actor_user, COALESCE(u.name,''),
		e.action, e.target, e.client_ip, e.request_id`+from+where+` ORDER BY e.id DESC LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []OperatorAuditEvent{}
	for rows.Next() {
		var e OperatorAuditEvent
		if err := rows.Scan(&e.ID, &e.Time, &e.Tenant, &e.Org, &e.Actor, &e.ActorName, &e.Action, &e.Target, &e.ClientIP, &e.RequestID); err != nil {
			return nil, 0, err
		}
		out = append(out, e)
	}
	return out, total, rows.Err()
}

// OrgNameByID reads an organization's name. None is ErrNotFound.
func OrgNameByID(ctx context.Context, q Querier, id string) (string, error) {
	var name string
	err := q.QueryRowContext(ctx, `SELECT name FROM organizations WHERE id=?`, id).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return name, err
}

// SetOrgSuspended sets an organization's suspended flag.
func SetOrgSuspended(ctx context.Context, q Querier, id string, on bool) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE organizations SET suspended=? WHERE id=?`, boolInt(on), id)
	return err
}

// UnsuspendOrgAccounts lifts the suspension of every account in an
// organization but those its sign-in service deactivated.
func UnsuspendOrgAccounts(ctx context.Context, q Querier, orgID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE users SET suspended=0 WHERE scim_suspended=0
		AND id IN (SELECT user_id FROM org_members WHERE org_id=? AND user_id IS NOT NULL)`, orgID)
	return err
}

// OrgAccountIDs lists the accounts of an organization's members (not
// invitations).
func OrgAccountIDs(ctx context.Context, q Querier, orgID string) ([]string, error) {
	return strings1(ctx, q, `SELECT user_id FROM org_members WHERE org_id=? AND user_id IS NOT NULL`, orgID)
}
