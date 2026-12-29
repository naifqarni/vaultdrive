package store

import (
	"context"
	"database/sql"
	"errors"
)

// OrgLimits is the storage pool and member limit the operator set for an
// organization (0 when not set); ErrNotFound if there is no such
// organization.
func OrgLimits(ctx context.Context, q Querier, orgID string) (maxSpace, maxMembers int64, err error) {
	err = q.QueryRowContext(ctx, `SELECT max_space, max_members FROM organizations WHERE id=?`, orgID).Scan(&maxSpace, &maxMembers)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return maxSpace, maxMembers, err
}

// OrgVerifiedDomain is an organization's verified domain, "" when it has
// none.
func OrgVerifiedDomain(ctx context.Context, q Querier, orgID string) (string, error) {
	var d string
	err := q.QueryRowContext(ctx, `SELECT domain FROM org_domains WHERE org_id=? AND verified=1`, orgID).Scan(&d)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return d, err
}

// SSOAddressOf is the id of userID's address email when the account signs
// in through single sign-on, "" otherwise.
func SSOAddressOf(ctx context.Context, q Querier, userID, email string) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT a.id FROM addresses a JOIN users u ON u.id=a.user_id WHERE a.user_id=? AND a.email=? AND u.sso=1`, userID, email).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}
