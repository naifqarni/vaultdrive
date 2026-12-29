package store

import (
	"context"
	"database/sql"
	"errors"
)

// What a request's scope is made of: the tenant of a public link's share,
// and the other organizations that shared with a person.

// ShareURLTenant is the tenant that owns the share of public link urlID, or
// ErrNotFound.
func ShareURLTenant(ctx context.Context, q Querier, urlID string) (string, error) {
	var t string
	err := q.QueryRowContext(ctx, `SELECT v.tenant_id FROM share_urls u JOIN shares sh ON sh.id=u.share_id JOIN volumes v ON v.id=sh.volume_id WHERE u.id=?`,
		urlID).Scan(&t)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return t, err
}

// SharedTenants are the tenants other than tenant that hold a share userID
// is a member of or invited to.
func SharedTenants(ctx context.Context, q Querier, userID, tenant string) ([]string, error) {
	return strings1(ctx, q, `SELECT v.tenant_id FROM members m JOIN shares sh ON sh.id=m.share_id JOIN volumes v ON v.id=sh.volume_id
			WHERE m.user_id=?1 AND v.tenant_id<>?2
		UNION SELECT v.tenant_id FROM invitations i JOIN shares sh ON sh.id=i.share_id JOIN volumes v ON v.id=sh.volume_id
			WHERE i.invitee_user_id=?1 AND v.tenant_id<>?2`, userID, tenant)
}

// SessionExists reports whether signed-in session uid exists.
func SessionExists(ctx context.Context, q Querier, uid string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions WHERE uid=?`, uid).Scan(&n)
	return n > 0, err
}
