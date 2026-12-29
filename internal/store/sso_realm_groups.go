package store

import (
	"context"
	"database/sql"
	"errors"
)

// What a realm's groups give an organization's single sign-on members:
// roles (admin_group and the others) and teams (the subgroups of
// team_group, kept as contact groups of the owner whose realm_group is
// "<org ID>:<group ID>").

// RealmRoleMember is a member a role sync looks at.
type RealmRoleMember struct {
	MemberID, UserID, Email string // Email: its first address
	Role, KeyState          int
	ByIdP                   bool // the realm gave them their role
}

// RealmRoleMembers lists an organization's enabled single sign-on members
// other than its owner, by member ID.
func RealmRoleMembers(ctx context.Context, q Querier, orgID string) ([]RealmRoleMember, error) {
	rows, err := q.QueryContext(ctx, `SELECT m.id, u.id, a.email, m.role, m.org_key_state, m.admin_by_idp FROM org_members m
		JOIN users u ON u.id=m.user_id JOIN addresses a ON a.user_id=u.id AND a.ord=1
		WHERE m.org_id=? AND m.owner=0 AND m.state=1 AND u.sso=1 ORDER BY m.id`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RealmRoleMember{}
	for rows.Next() {
		var m RealmRoleMember
		if err := rows.Scan(&m.MemberID, &m.UserID, &m.Email, &m.Role, &m.KeyState, &m.ByIdP); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// IdPHoldsRole reports whether a member the realm made an administrator
// holds the role.
func IdPHoldsRole(ctx context.Context, q Querier, orgID, roleID string) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM org_members m JOIN org_role_assignments r ON r.member_id=m.id
		WHERE m.org_id=? AND m.admin_by_idp=1 AND r.role_id=?)`, orgID, roleID).Scan(&ok)
	return ok, err
}

// MemberRoleState is a member's role as it is now.
type MemberRoleState struct {
	Role, KeyState, State int
	ByIdP                 bool
}

// GetMemberRoleState reads it. A member that is gone is ErrNotFound.
func GetMemberRoleState(ctx context.Context, q Querier, memberID string) (MemberRoleState, error) {
	var m MemberRoleState
	err := q.QueryRowContext(ctx, `SELECT role, org_key_state, admin_by_idp, state FROM org_members WHERE id=?`, memberID).
		Scan(&m.Role, &m.KeyState, &m.ByIdP, &m.State)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return m, err
}

// SetAdminByIdP records whether the realm gave a member their role.
func SetAdminByIdP(ctx context.Context, q Querier, memberID string, on bool) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_members SET admin_by_idp=? WHERE id=?`, boolInt(on), memberID)
	return err
}

// DropMemberKeyCopy takes a member's copy of the organization key away.
func DropMemberKeyCopy(ctx context.Context, q Querier, memberID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_members SET org_key_state=0, org_key_token=NULL, org_key_signature=NULL,
		org_key_signature_address_id=NULL, org_key_encryption_address_id=NULL WHERE id=?`, memberID)
	return err
}

// ClearMemberRoles takes every role from a member.
func ClearMemberRoles(ctx context.Context, q Querier, memberID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM org_role_assignments WHERE member_id=?`, memberID)
	return err
}

// RealmEmptySeen reads the groups that answered empty at the last sync,
// space-separated. A realm that is gone is a plain sql.ErrNoRows: the sync
// read it a moment ago.
func RealmEmptySeen(ctx context.Context, q Querier, orgID string) (string, error) {
	var seen string
	err := q.QueryRowContext(ctx, `SELECT empty_seen FROM org_realms WHERE org_id=?`, orgID).Scan(&seen)
	return seen, err
}

// SetRealmEmptySeen records them.
func SetRealmEmptySeen(ctx context.Context, q Querier, orgID, seen string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_realms SET empty_seen=? WHERE org_id=?`, seen, orgID)
	return err
}

// ReleaseRealmTeams makes the teams a realm made, those whose realm_group
// starts with prefix, ordinary teams of their owner, and counts them.
func ReleaseRealmTeams(ctx context.Context, q Querier, prefix string) (int64, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE labels SET realm_group='' WHERE realm_group<>'' AND substr(realm_group,1,?)=?`, len(prefix), prefix)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ActiveOwner is the account of an organization's enabled owner. None is
// ErrNotFound.
func ActiveOwner(ctx context.Context, q Querier, orgID string) (string, error) {
	var owner string
	err := q.QueryRowContext(ctx, `SELECT user_id FROM org_members WHERE org_id=? AND owner=1 AND state=1 AND user_id IS NOT NULL`, orgID).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return owner, err
}

// ActiveSSOMemberAddresses lists the first addresses of an organization's
// enabled, not suspended single sign-on members.
func ActiveSSOMemberAddresses(ctx context.Context, q Querier, orgID string) ([]string, error) {
	return strings1(ctx, q, `SELECT a.email FROM org_members m JOIN users u ON u.id=m.user_id AND u.suspended=0 AND u.sso=1
		JOIN addresses a ON a.user_id=u.id AND a.ord=1 WHERE m.org_id=? AND m.state=1`, orgID)
}

// RealmTeamCount counts the teams whose realm_group starts with prefix.
func RealmTeamCount(ctx context.Context, q Querier, prefix string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM labels WHERE realm_group<>'' AND substr(realm_group,1,?)=?`, len(prefix), prefix).Scan(&n)
	return n, err
}

// LabelNameClash reports whether a user has a label of that type and name
// other than the team for key.
func LabelNameClash(ctx context.Context, q Querier, userID string, typ int, name, key string) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM labels WHERE user_id=? AND type=? AND name=? AND realm_group<>?)`,
		userID, typ, name, key).Scan(&ok)
	return ok, err
}

// RealmTeamLabel is a team a realm made.
type RealmTeamLabel struct{ ID, UserID, Name, Key string }

// RealmTeamLabels lists the teams whose realm_group starts with prefix.
func RealmTeamLabels(ctx context.Context, q Querier, prefix string) ([]RealmTeamLabel, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, user_id, name, realm_group FROM labels WHERE realm_group<>'' AND substr(realm_group,1,?)=?`, len(prefix), prefix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RealmTeamLabel{}
	for rows.Next() {
		var l RealmTeamLabel
		if err := rows.Scan(&l.ID, &l.UserID, &l.Name, &l.Key); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// RealmTeamByKey reads the team of type typ for a realm group. None is
// ErrNotFound.
func RealmTeamByKey(ctx context.Context, q Querier, key string, typ int) (RealmTeamLabel, error) {
	l := RealmTeamLabel{Key: key}
	err := q.QueryRowContext(ctx, `SELECT id, user_id, name FROM labels WHERE realm_group=? AND type=?`, key, typ).Scan(&l.ID, &l.UserID, &l.Name)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return l, err
}

// AddRealmTeam stores a new team of the owner for a realm group, after the
// owner's other labels. Run it in a transaction.
func AddRealmTeam(ctx context.Context, q Querier, l RealmTeamLabel, typ int, color string) error {
	var ord int
	if err := q.QueryRowContext(ctx, `SELECT COALESCE(MAX(ord),0)+1 FROM labels WHERE user_id=?`, l.UserID).Scan(&ord); err != nil {
		return err
	}
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO labels(id,user_id,parent_id,name,type,color,ord,notify,expanded,sticky,team,realm_group)
		VALUES(?,?,NULL,?,?,?,?,1,0,0,1,?)`, l.ID, l.UserID, l.Name, typ, color, ord, l.Key)
	return err
}

// SetRealmTeam gives a team its owner and name.
func SetRealmTeam(ctx context.Context, q Querier, id, owner, name string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE labels SET user_id=?, name=?, team=1 WHERE id=?`, owner, name, id)
	return err
}

// SetGroupMembers makes a contact group's members exactly emails. Run it
// in a transaction.
func SetGroupMembers(ctx context.Context, q Querier, labelID string, emails []string) error {
	ctx = ctxWrite(ctx)
	if _, err := q.ExecContext(ctx, `DELETE FROM contact_group_members WHERE label_id=?`, labelID); err != nil {
		return err
	}
	for _, e := range emails {
		if _, err := q.ExecContext(ctx, `INSERT INTO contact_group_members(label_id,email) VALUES(?,?)`, labelID, e); err != nil {
			return err
		}
	}
	return nil
}

// DeleteRealmTeam removes a team a realm made.
func DeleteRealmTeam(ctx context.Context, q Querier, id string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM labels WHERE id=?`, id)
	return err
}
