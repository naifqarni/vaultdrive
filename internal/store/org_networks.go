package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// NetworkPolicy is an organization's list of the networks its accounts may
// use: on or off, whether guests are held to it too, and the list (JSON).
type NetworkPolicy struct {
	Enabled, IncludeGuests int
	Networks               string
	Updated                int64
}

// GetNetworkPolicy is an organization's network list; found is false when
// it has none.
func GetNetworkPolicy(ctx context.Context, q Querier, orgID string) (p NetworkPolicy, found bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT enabled, include_guests, networks, updated FROM org_network_policies WHERE org_id=?`, orgID).
		Scan(&p.Enabled, &p.IncludeGuests, &p.Networks, &p.Updated)
	if errors.Is(err, sql.ErrNoRows) {
		return NetworkPolicy{}, false, nil
	}
	return p, err == nil, err
}

// PutNetworkPolicy sets an organization's network list.
func PutNetworkPolicy(ctx context.Context, q Querier, orgID string, enabled, includeGuests int, networks string, now int64, by string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO org_network_policies(org_id,enabled,include_guests,networks,updated,updated_by) VALUES(?,?,?,?,?,?)
		ON CONFLICT(org_id) DO UPDATE SET enabled=excluded.enabled, include_guests=excluded.include_guests, networks=excluded.networks,
		updated=excluded.updated, updated_by=excluded.updated_by`, orgID, enabled, includeGuests, networks, now, by)
	return err
}

// DisableNetworkPolicy turns an organization's network list off, keeping
// it; ErrNotFound when it was not on.
func DisableNetworkPolicy(ctx context.Context, q Querier, orgID string, now int64, by string) error {
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_network_policies SET enabled=0, updated=?, updated_by=? WHERE org_id=? AND enabled=1`, now, by, orgID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		err = ErrNotFound
	}
	return err
}

// SessionAccount is the account of a session and its tenant; ErrNotFound
// for a session that is not an account's.
func SessionAccount(ctx context.Context, q Querier, uid string) (userID, tenant string, err error) {
	err = q.QueryRowContext(ctx, `SELECT s.user_id, u.tenant_id FROM sessions s JOIN users u ON u.id=s.user_id WHERE s.uid=?`, uid).Scan(&userID, &tenant)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return userID, tenant, err
}

// SessionUser is the account of a session, "" if there is no such session.
func SessionUser(ctx context.Context, q Querier, uid string) (string, error) {
	var u string
	err := q.QueryRowContext(ctx, `SELECT user_id FROM sessions WHERE uid=?`, uid).Scan(&u)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return u, err
}

// ParentSessionUser is the account of the session a session was forked
// from, "" if it has none.
func ParentSessionUser(ctx context.Context, q Querier, uid string) (string, error) {
	var u string
	err := q.QueryRowContext(ctx, `SELECT p.user_id FROM session_info i JOIN sessions p ON p.uid=i.parent_uid WHERE i.uid=?`, uid).Scan(&u)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return u, err
}

// OrgAdminEmails are the first addresses of an organization's members
// with role and state.
func OrgAdminEmails(ctx context.Context, q Querier, orgID string, role, state int) ([]string, error) {
	return strings1(ctx, q, `SELECT a.email FROM org_members m JOIN addresses a ON a.user_id=m.user_id
		WHERE m.org_id=? AND m.role=? AND m.state=? AND a.ord=(SELECT MIN(ord) FROM addresses b WHERE b.user_id=m.user_id)`, orgID, role, state)
}

// StartTwoFactorGrace starts a member's grace period to set up a second
// factor at now.
func StartTwoFactorGrace(ctx context.Context, q Querier, memberID string, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_members SET two_factor_grace_from=? WHERE id=?`, now, memberID)
	return err
}

// MemberByUserName is the account and organization of the member whose
// account is named name; an error naming it if there is none.
func MemberByUserName(ctx context.Context, q Querier, name string) (userID, orgID, memberID string, err error) {
	err = q.QueryRowContext(ctx, `SELECT m.user_id, m.org_id, m.id FROM org_members m JOIN users u ON u.id=m.user_id WHERE u.name=?`, name).Scan(&userID, &orgID, &memberID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", "", fmt.Errorf("no organization member %q", name)
	}
	return userID, orgID, memberID, err
}
