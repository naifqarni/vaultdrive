package store

import (
	"context"
	"database/sql"
	"errors"
)

// Labels and contact groups. A contact group is a label of type 2 whose
// members are addresses; a team is a contact group its owner shared with
// the members of their organization (team=1). The rules of who sees and
// changes which group are the server's (contact_groups.go); these are the
// rows.

// ContactGroupType is the label type of a contact group.
const ContactGroupType = 2

// Label is a label of a user.
type Label struct {
	ID, UserID               string
	ParentID                 sql.NullString
	Name, Color              string
	Type, Ord                int
	Notify, Expanded, Sticky int
	Team                     int
}

// GetLabel returns a label by ID, or ErrNotFound.
func GetLabel(ctx context.Context, q Querier, id string) (Label, error) {
	l := Label{ID: id}
	err := q.QueryRowContext(ctx, `SELECT user_id, parent_id, name, type, color, ord, notify, expanded, sticky, team FROM labels WHERE id=?`, id).
		Scan(&l.UserID, &l.ParentID, &l.Name, &l.Type, &l.Color, &l.Ord, &l.Notify, &l.Expanded, &l.Sticky, &l.Team)
	if errors.Is(err, sql.ErrNoRows) {
		return l, ErrNotFound
	}
	return l, err
}

// LabelIDs lists the IDs of a user's labels other than contact groups, in
// their order; typ, when not 0, keeps that type only.
func LabelIDs(ctx context.Context, q Querier, userID string, typ int) ([]string, error) {
	query, args := `SELECT id FROM labels WHERE user_id=? AND type<>2`, []any{userID}
	if typ != 0 {
		query += ` AND type=?`
		args = append(args, typ)
	}
	return strings1(ctx, q, query+` ORDER BY ord`, args...)
}

// LabelNameTaken reports whether a user has a label of that type and name.
func LabelNameTaken(ctx context.Context, q Querier, userID string, typ int, name string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM labels WHERE user_id=? AND type=? AND name=?`, userID, typ, name).Scan(&n)
	return n > 0, err
}

// AddLabel stores a new label after the user's others (its Ord is set).
// Run it in a transaction.
func AddLabel(ctx context.Context, q Querier, l *Label) error {
	if err := q.QueryRowContext(ctx, `SELECT COALESCE(MAX(ord),0)+1 FROM labels WHERE user_id=?`, l.UserID).Scan(&l.Ord); err != nil {
		return err
	}
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO labels(id,user_id,parent_id,name,type,color,ord,notify,expanded,sticky,team) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
		l.ID, l.UserID, l.ParentID, l.Name, l.Type, l.Color, l.Ord, l.Notify, l.Expanded, l.Sticky, l.Team)
	return err
}

// LabelChange is what UpdateLabel changes: ParentID, Name and Color always,
// the others when not nil.
type LabelChange struct {
	ParentID                       sql.NullString
	Name, Color                    string
	Notify, Expanded, Sticky, Team *int
}

// UpdateLabel changes the label id of owner, or returns ErrNotFound.
func UpdateLabel(ctx context.Context, q Querier, owner, id string, ch LabelChange) error {
	return affected(q.ExecContext(ctxWrite(ctx), `UPDATE labels SET parent_id=?, name=?, color=?, notify=COALESCE(?,notify), expanded=COALESCE(?,expanded),
		sticky=COALESCE(?,sticky), team=COALESCE(?,team) WHERE id=? AND user_id=?`,
		ch.ParentID, ch.Name, ch.Color, ch.Notify, ch.Expanded, ch.Sticky, ch.Team, id, owner))
}

// DeleteLabel deletes the label id of owner, or returns ErrNotFound.
func DeleteLabel(ctx context.Context, q Querier, owner, id string) error {
	return affected(q.ExecContext(ctxWrite(ctx), `DELETE FROM labels WHERE id=? AND user_id=?`, id, owner))
}

// ContactGroup is a contact group as the server checks it.
type ContactGroup struct {
	ID, OwnerID string
	Team        bool
	// Realm is set for a group made from a group of the organization's
	// realm.
	Realm bool
}

// CandidateGroups lists a user's own contact groups and the teams of other
// users that hold one of the user's addresses, in no order. Whether each
// team's owner is a colleague is for the caller to check.
func CandidateGroups(ctx context.Context, q Querier, userID string) ([]ContactGroup, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, user_id, team=1, realm_group<>'' FROM labels WHERE type=2 AND user_id=?
		UNION SELECT l.id, l.user_id, l.team=1, l.realm_group<>'' FROM labels l
		WHERE l.type=2 AND l.team=1 AND l.user_id<>? AND EXISTS(SELECT 1 FROM contact_group_members g
			JOIN addresses a ON a.email=g.email COLLATE NOCASE WHERE g.label_id=l.id AND a.user_id=?)`, userID, userID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ContactGroup{}
	for rows.Next() {
		var g ContactGroup
		if err := rows.Scan(&g.ID, &g.OwnerID, &g.Team, &g.Realm); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// GroupMembers lists the addresses in a contact group, sorted.
func GroupMembers(ctx context.Context, q Querier, labelID string) ([]string, error) {
	return strings1(ctx, q, `SELECT email FROM contact_group_members WHERE label_id=? ORDER BY email`, labelID)
}

// AddGroupMember puts an address in a contact group; one already there
// stays.
func AddGroupMember(ctx context.Context, q Querier, labelID, email string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO contact_group_members(label_id,email) VALUES(?,?) ON CONFLICT DO NOTHING`, labelID, email)
	return err
}

// RemoveGroupMember takes an address out of a contact group.
func RemoveGroupMember(ctx context.Context, q Querier, labelID, email string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM contact_group_members WHERE label_id=? AND email=?`, labelID, email)
	return err
}

// Colleagues maps the user IDs of the other enabled members of userID's
// organization whose account is not suspended to their primary address, as
// stored. It is empty for a user outside any organization.
func Colleagues(ctx context.Context, q Querier, userID string) (map[string]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT m.user_id, a.email
		FROM org_members me
		JOIN org_members m ON m.org_id=me.org_id AND m.id<>me.id AND m.state=1
		JOIN users u ON u.id=m.user_id AND u.suspended=0
		JOIN addresses a ON a.user_id=u.id AND a.ord=(SELECT MIN(ord) FROM addresses WHERE user_id=u.id)
		WHERE me.user_id=? AND me.state=1`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, email string
		if err := rows.Scan(&id, &email); err != nil {
			return nil, err
		}
		out[id] = email
	}
	return out, rows.Err()
}

// UserAddresses lists a user's addresses in lower case.
func UserAddresses(ctx context.Context, q Querier, userID string) ([]string, error) {
	list, err := strings1(ctx, q, `SELECT email FROM addresses WHERE user_id=?`, userID)
	return lower(list), err
}

// AdminMemberOver returns the membership ID of userID as an enabled
// administrator (role 2) of an organization that ownerID is in, or
// ErrNotFound.
func AdminMemberOver(ctx context.Context, q Querier, userID, ownerID string) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT me.id FROM org_members me JOIN org_members o ON o.org_id=me.org_id
		WHERE me.user_id=? AND me.role=2 AND me.state=1 AND o.user_id=?`, userID, ownerID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return id, err
}
