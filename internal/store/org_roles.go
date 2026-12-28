package store

import (
	"context"
	"database/sql"
	"fmt"
)

// StoredRoles are the roles stored for a member, by role id, with when
// each was assigned.
func StoredRoles(ctx context.Context, q Querier, memberID string) (map[string]int64, error) {
	rows, err := q.QueryContext(ctx, `SELECT role_id, created FROM org_role_assignments WHERE member_id=?`, memberID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var id string
		var created int64
		if err := rows.Scan(&id, &created); err != nil {
			return nil, err
		}
		out[id] = created
	}
	return out, rows.Err()
}

// MemberRoleInfo is a member's admin role, when they joined, where they
// stand with the organization key, and their account ("" before joining).
type MemberRoleInfo struct {
	Role, KeyState int
	Created        int64
	UserID         sql.NullString
	AdminByIdP     bool
}

// GetMemberRoleInfo reads a member's role facts. Its callers have the
// member already, so a missing one is an internal error (sql.ErrNoRows,
// wrapped), not ErrNotFound.
func GetMemberRoleInfo(ctx context.Context, q Querier, memberID string) (MemberRoleInfo, error) {
	var m MemberRoleInfo
	err := q.QueryRowContext(ctx, `SELECT role, created, org_key_state, user_id, admin_by_idp FROM org_members WHERE id=?`, memberID).
		Scan(&m.Role, &m.Created, &m.KeyState, &m.UserID, &m.AdminByIdP)
	if err != nil {
		return m, fmt.Errorf("org member %s: %w", memberID, err)
	}
	return m, nil
}

// OrgCreated is when an organization was created. A missing one is an
// internal error, as for GetMemberRoleInfo.
func OrgCreated(ctx context.Context, q Querier, orgID string) (int64, error) {
	var created int64
	if err := q.QueryRowContext(ctx, `SELECT created FROM organizations WHERE id=?`, orgID).Scan(&created); err != nil {
		return 0, fmt.Errorf("organization %s: %w", orgID, err)
	}
	return created, nil
}

// JoinedOrgMembers are the ids of an organization's members who have an
// account.
func JoinedOrgMembers(ctx context.Context, q Querier, orgID string) ([]string, error) {
	return strings1(ctx, q, `SELECT id FROM org_members WHERE org_id=? AND user_id IS NOT NULL`, orgID)
}

// AssignRole gives a member a role, from created; nothing if they hold it.
func AssignRole(ctx context.Context, q Querier, memberID, roleID string, created int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO org_role_assignments(member_id, role_id, created) VALUES(?,?,?) ON CONFLICT DO NOTHING`, memberID, roleID, created)
	return err
}

// UnassignRole takes a role from a member.
func UnassignRole(ctx context.Context, q Querier, memberID, roleID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM org_role_assignments WHERE member_id=? AND role_id=?`, memberID, roleID)
	return err
}

// DemoteToMember makes an admin a plain member without the organization
// key.
func DemoteToMember(ctx context.Context, q Querier, memberID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_members SET role=1, org_key_state=0, org_key_token=NULL, org_key_signature=NULL,
		org_key_signature_address_id=NULL, org_key_encryption_address_id=NULL WHERE id=?`, memberID)
	return err
}
