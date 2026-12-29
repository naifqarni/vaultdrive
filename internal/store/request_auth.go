package store

import (
	"context"
	"database/sql"
	"errors"
)

// What every signed-in request reads of its session, in one query
// (authenticate), and the reads around it.

// TwoFactorPolicy is what an organization's two-factor requirement needs
// to know of a user: from users, their enabled membership, if any, and
// its organization.
type TwoFactorPolicy struct {
	SSO           bool
	Role          int
	MemberCreated int64
	GraceFrom     int64
	// Reset is when someone else removed the member's second factors, 0
	// for never.
	Reset       int64
	OrgSettings string
}

// twoFactorPolicyColumns are a TwoFactorPolicy's columns, from users u,
// org_members m (enabled, state 1) and organizations o.
const twoFactorPolicyColumns = `u.sso, COALESCE(m.role,0), COALESCE(m.created,0), COALESCE(m.two_factor_grace_from,0),
	COALESCE(m.two_factor_reset,0), COALESCE(o.settings,'')`

func (p *TwoFactorPolicy) dest() []any {
	return []any{&p.SSO, &p.Role, &p.MemberCreated, &p.GraceFrom, &p.Reset, &p.OrgSettings}
}

// GetTwoFactorPolicy reads userID's policy row. An unknown user is
// ErrNotFound.
func GetTwoFactorPolicy(ctx context.Context, q Querier, userID string) (TwoFactorPolicy, error) {
	var p TwoFactorPolicy
	err := q.QueryRowContext(ctx, `SELECT `+twoFactorPolicyColumns+`
		FROM users u LEFT JOIN org_members m ON m.user_id=u.id AND m.state=1 LEFT JOIN organizations o ON o.id=m.org_id
		WHERE u.id=?`, userID).Scan(p.dest()...)
	if errors.Is(err, sql.ErrNoRows) {
		return TwoFactorPolicy{}, ErrNotFound
	}
	return p, err
}

// RequestSession is a signed-in session as a request checks it.
type RequestSession struct {
	UserID, TenantID  string
	Tokens            SessionTokens
	Created, LastSeen int64
	// Limit is the session's stored limit, "" for none.
	Limit     string
	Suspended int64
	// MemberState is disabled when one of the user's memberships is,
	// otherwise enabled (the two values the caller passes).
	MemberState int64
	// Held: a sign-in the organization's session limit holds back.
	Held int64
	// ByAdmin: a session an administrator opened as the member.
	ByAdmin int64
	Policy  TwoFactorPolicy
}

// GetRequestSession reads session uid with everything a request checks,
// in one query. disabled and enabled are the member states it reports.
// A session that is not there is ErrNotFound.
func GetRequestSession(ctx context.Context, q Querier, uid string, disabled, enabled int) (RequestSession, error) {
	var r RequestSession
	t := &r.Tokens
	err := q.QueryRowContext(ctx, `SELECT s.user_id, u.tenant_id, s.access_hash, s.access_expires, s.prev_access_hash, s.rotated_at, s.current_used,
		s.created, s.last_seen, COALESCE(l.kind,''), u.suspended,
		COALESCE((SELECT md.state FROM org_members md WHERE md.user_id=s.user_id AND md.state=? LIMIT 1), ?),
		COALESCE((SELECT si.limit_pending FROM session_info si WHERE si.uid=s.uid), 0),
		COALESCE((SELECT si.by_admin FROM session_info si WHERE si.uid=s.uid), 0),
		`+twoFactorPolicyColumns+`
		FROM sessions s JOIN users u ON u.id=s.user_id LEFT JOIN session_limits l ON l.uid=s.uid
		LEFT JOIN org_members m ON m.user_id=s.user_id AND m.state=1 LEFT JOIN organizations o ON o.id=m.org_id
		WHERE s.uid=?`, disabled, enabled, uid).
		Scan(append([]any{&r.UserID, &r.TenantID, &t.AccessHash, &t.AccessExpires, &t.PrevAccessHash, &t.RotatedAt, &t.CurrentUsed,
			&r.Created, &r.LastSeen, &r.Limit, &r.Suspended, &r.MemberState, &r.Held, &r.ByAdmin}, r.Policy.dest()...)...)
	if errors.Is(err, sql.ErrNoRows) {
		return RequestSession{}, ErrNotFound
	}
	return r, err
}

// IsGuestSession reports whether uid is a session from before sign-in.
func IsGuestSession(ctx context.Context, q Querier, uid string) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM guest_sessions WHERE uid=?)`, uid).Scan(&ok)
	return ok, err
}

// SessionTenant is the tenant of signed-in session uid's account. A
// session that is not there is ErrNotFound.
func SessionTenant(ctx context.Context, q Querier, uid string) (string, error) {
	var t string
	err := q.QueryRowContext(ctx, `SELECT u.tenant_id FROM sessions s JOIN users u ON u.id=s.user_id WHERE s.uid=?`, uid).Scan(&t)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return t, err
}
