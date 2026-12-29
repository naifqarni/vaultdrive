package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// InvitableUserID is the account that owns an address on this server.
// Guest addresses ("guest:<organization>:<email>") and guest accounts are
// not invitable: ErrNotFound.
func InvitableUserID(ctx context.Context, q Querier, email string) (string, error) {
	var uid string
	err := q.QueryRowContext(ctx, `SELECT a.user_id FROM addresses a JOIN users u ON u.id=a.user_id
		WHERE lower(a.email)=lower(?) AND a.email COLLATE "C" NOT ILIKE 'guest:%' AND u.guest_of=''`, strings.TrimSpace(email)).Scan(&uid)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return uid, err
}

// OtherOrgMembers counts an organization's members but one.
func OtherOrgMembers(ctx context.Context, q Querier, orgID, exceptMember string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM org_members WHERE org_id=? AND id<>?`, orgID, exceptMember).Scan(&n)
	return n, err
}

// MemberOrInvited reports whether an account is a member of the
// organization or its email already invited.
func MemberOrInvited(ctx context.Context, q Querier, orgID, userID, email string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM org_members WHERE org_id=? AND (user_id=? OR lower(invite_email)=lower(?))`, orgID, userID, email).Scan(&n)
	return n > 0, err
}

// NewInvitation is an invitation of an existing account to join.
type NewInvitation struct {
	ID, OrgID, Email       string
	Role, State            int
	MaxVPN, MaxAI, MaxLumo int64
	MaxSpace               int64
}

// AddInvitation adds a private membership with no account yet.
func AddInvitation(ctx context.Context, q Querier, i NewInvitation, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO org_members(id,org_id,user_id,role,private,state,owner,max_vpn,max_ai,max_lumo,invite_email,invite_max_space,created)
		VALUES(?,?,NULL,?,1,?,0,?,?,?,?,?,?)`, i.ID, i.OrgID, i.Role, i.State, i.MaxVPN, i.MaxAI, i.MaxLumo, i.Email, i.MaxSpace, now)
	return err
}

// EditInvitation changes the storage and VPN an invitation comes with.
func EditInvitation(ctx context.Context, q Querier, memberID string, maxSpace, maxVPN int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_members SET invite_max_space=?, max_vpn=? WHERE id=?`, maxSpace, maxVPN, memberID)
	return err
}

// Invitation is an invitation to an organization as its invitee sees it.
type Invitation struct {
	ID, OrgID, OrgName string
	MaxSpace           int64
}

// PendingInvitations lists the invitations in state sent to any of an
// account's addresses, oldest first; with id set, only that one.
func PendingInvitations(ctx context.Context, q Querier, userID string, state int, id string) ([]Invitation, error) {
	query := `SELECT m.id, m.org_id, o.name, COALESCE(m.invite_max_space,0) FROM org_members m JOIN organizations o ON o.id=m.org_id
		WHERE m.user_id IS NULL AND m.state=? AND lower(m.invite_email) IN (SELECT lower(email) FROM addresses WHERE user_id=?)`
	args := []any{state, userID}
	if id != "" {
		query += ` AND m.id=?`
		args = append(args, id)
	}
	rows, err := q.QueryContext(ctx, query+` ORDER BY m.created`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Invitation{}
	for rows.Next() {
		var r Invitation
		if err := rows.Scan(&r.ID, &r.OrgID, &r.OrgName, &r.MaxSpace); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// OrgOwnerEmail is the first address of an organization's owner, or "".
func OrgOwnerEmail(ctx context.Context, q Querier, orgID string) (string, error) {
	var email string
	err := q.QueryRowContext(ctx, `SELECT a.email FROM org_members m JOIN addresses a ON a.user_id=m.user_id WHERE m.org_id=? AND m.owner=1 ORDER BY a.ord LIMIT 1`, orgID).Scan(&email)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return email, err
}

// ActiveOrgVolumeCount counts an organization's shared drives in use.
func ActiveOrgVolumeCount(ctx context.Context, q Querier, orgID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM volumes WHERE org_id=? AND state=1`, orgID).Scan(&n)
	return n, err
}

// DissolveOrg deletes an organization whose only member is ownerMember,
// with that member's admin roles.
func DissolveOrg(ctx context.Context, q Querier, orgID, ownerMember string) error {
	ctx = ctxWrite(ctx)
	if _, err := q.ExecContext(ctx, `DELETE FROM org_role_assignments WHERE member_id=?`, ownerMember); err != nil {
		return err
	}
	for _, s := range []string{`DELETE FROM org_members WHERE org_id=?`, `DELETE FROM organizations WHERE id=?`} {
		if _, err := q.ExecContext(ctx, s, orgID); err != nil {
			return err
		}
	}
	return nil
}

// AcceptInvitation turns an invitation into a private membership of the
// account, with the storage it came with, remembered as joined by
// invitation.
func AcceptInvitation(ctx context.Context, q Querier, memberID, userID string, state int, maxSpace int64) error {
	ctx = ctxWrite(ctx)
	if _, err := q.ExecContext(ctx, `UPDATE org_members SET user_id=?, state=?, private=1, invite_email=NULL WHERE id=?`, userID, state, memberID); err != nil {
		return err
	}
	if _, err := q.ExecContext(ctx, `UPDATE users SET max_space=? WHERE id=?`, maxSpace, userID); err != nil {
		return err
	}
	_, err := q.ExecContext(ctx, `INSERT INTO org_invited_members(member_id) VALUES(?) ON CONFLICT DO NOTHING`, memberID)
	return err
}

// JoinedByInvitation reports whether a member joined with an account of
// their own.
func JoinedByInvitation(ctx context.Context, q Querier, memberID string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM org_invited_members WHERE member_id=?`, memberID).Scan(&n)
	return n > 0, err
}
