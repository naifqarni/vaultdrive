package store

import (
	"context"
	"database/sql"
	"errors"
)

// AccountStanding is what a user's standing in succession depends on:
// their name (deleted-<id> once deleted), whether they are suspended, and
// the organization that closed their account.
type AccountStanding struct {
	Name, ClosedOrg string
	Suspended       bool
}

// GetAccountStanding reads a user's AccountStanding; ErrNotFound if there
// is no such user.
func GetAccountStanding(ctx context.Context, q Querier, userID string) (AccountStanding, error) {
	var a AccountStanding
	var suspended int64
	err := q.QueryRowContext(ctx, `SELECT name, suspended, closed_org FROM users WHERE id=?`, userID).Scan(&a.Name, &suspended, &a.ClosedOrg)
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	a.Suspended = suspended != 0
	return a, err
}

// UserMembership is the organization a user is a member of and their
// state there; ErrNotFound if they are in none.
func UserMembership(ctx context.Context, q Querier, userID string) (orgID string, state int, err error) {
	err = q.QueryRowContext(ctx, `SELECT org_id, state FROM org_members WHERE user_id=?`, userID).Scan(&orgID, &state)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return orgID, state, err
}

// SuccessionShare is a share with what succession needs: its volume,
// root link, type and creator, the volume's holder, organization, name and
// state, the organization that closed the holder's account (while it is
// closed), and whether the share is the volume's root share.
type SuccessionShare struct {
	VolumeID, LinkID, Creator, HolderID string
	Type                                int
	VolumeOrg, VolumeName, ClosedOrg    string
	VolumeState                         int
	Root                                bool
}

// GetSuccessionShare reads a SuccessionShare; ErrNotFound if there is no
// such share.
func GetSuccessionShare(ctx context.Context, q Querier, shareID string) (SuccessionShare, error) {
	var s SuccessionShare
	err := q.QueryRowContext(ctx, `SELECT s.volume_id, s.link_id, s.type, s.creator, v.user_id, v.org_id, v.name, v.state,
			CASE WHEN u.name='deleted-'||u.id THEN u.closed_org ELSE '' END, (v.share_id=s.id)
		FROM shares s JOIN volumes v ON v.id=s.volume_id LEFT JOIN users u ON u.id=v.user_id WHERE s.id=?`, shareID).
		Scan(&s.VolumeID, &s.LinkID, &s.Type, &s.Creator, &s.HolderID, &s.VolumeOrg, &s.VolumeName, &s.VolumeState, &s.ClosedOrg, &s.Root)
	if errors.Is(err, sql.ErrNoRows) {
		return s, ErrNotFound
	}
	return s, err
}

// HolderEmail is a user's first address, "" if they have none.
func HolderEmail(ctx context.Context, q Querier, userID string) (string, error) {
	var email string
	err := q.QueryRowContext(ctx, `SELECT email FROM addresses WHERE user_id=? ORDER BY ord, id LIMIT 1`, userID).Scan(&email)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return email, err
}

// ShareMember is a member of a share with the permissions they hold.
type ShareMember struct {
	ID, UserID, Email string
	Perms             int
	Created           int64
}

// ShareMembers are a share's members, oldest first.
func ShareMembers(ctx context.Context, q Querier, shareID string) ([]ShareMember, error) {
	rows, err := q.QueryContext(ctx, `SELECT m.id, m.user_id, m.email, `+MemberPermsSQL+`, m.created
		FROM members m JOIN shares s ON s.id=m.share_id WHERE m.share_id=? ORDER BY m.created, m.id`, shareID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ShareMember{}
	for rows.Next() {
		var m ShareMember
		if err := rows.Scan(&m.ID, &m.UserID, &m.Email, &m.Perms, &m.Created); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// OrphanShareCandidates are the shares of an organization whose holder may
// no longer be active (suspended, disabled, closed, gone, or no longer
// in it), oldest first: standard shares and shared drives' root shares on
// its volumes, and standard shares on the personal drives of accounts it
// closed.
func OrphanShareCandidates(ctx context.Context, q Querier, orgID string, standard, enabled int) ([]string, error) {
	return strings1(ctx, q, `SELECT s.id FROM shares s JOIN volumes v ON v.id=s.volume_id
		LEFT JOIN users u ON u.id=v.user_id LEFT JOIN org_members om ON om.user_id=v.user_id
		WHERE (v.org_id=? AND v.state=1 AND (s.type=? OR v.share_id=s.id)
			AND (u.id IS NULL OR u.suspended<>0 OR u.closed_org<>'' OR om.state<>? OR om.org_id IS NULL OR om.org_id<>?))
		OR (v.org_id='' AND s.type=? AND u.closed_org=? AND u.name='deleted-'||u.id)
		ORDER BY s.created, s.id`, orgID, standard, enabled, orgID, standard, orgID)
}

// LockShareRow takes the share's row lock until q's transaction ends.
func LockShareRow(ctx context.Context, q Querier, shareID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE shares SET created=created WHERE id=?`, shareID)
	return err
}

// SetMemberPermissions sets a share member's permissions; ErrNotFound if
// the share has no such member.
func SetMemberPermissions(ctx context.Context, q Querier, shareID, memberID string, perms int) error {
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE members SET permissions=? WHERE id=? AND share_id=?`, perms, memberID, shareID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		err = ErrNotFound
	}
	return err
}
