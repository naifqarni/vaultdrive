package store

import (
	"context"
	"database/sql"
	"errors"
)

// MemberRoleOwner is an organization member's role and whether they are
// its owner; ErrNotFound if orgID has no such member.
func MemberRoleOwner(ctx context.Context, q Querier, memberID, orgID string) (role int, owner bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT role, owner FROM org_members WHERE id=? AND org_id=?`, memberID, orgID).Scan(&role, &owner)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return role, owner, err
}

// UserSignsInBySSO reports whether a user signs in through their
// organization's identity provider; ErrNotFound if there is no such user.
func UserSignsInBySSO(ctx context.Context, q Querier, userID string) (bool, error) {
	var sso bool
	err := q.QueryRowContext(ctx, `SELECT sso FROM users WHERE id=?`, userID).Scan(&sso)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrNotFound
	}
	return sso, err
}

// SessionScopeUntil is when a session's password unlock runs out;
// ErrNotFound if there is no such session.
func SessionScopeUntil(ctx context.Context, q Querier, uid string) (int64, error) {
	var until int64
	err := q.QueryRowContext(ctx, `SELECT scope_until FROM session_info WHERE uid=?`, uid).Scan(&until)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return until, err
}
