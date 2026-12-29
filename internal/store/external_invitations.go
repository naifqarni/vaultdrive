package store

import (
	"context"
	"database/sql"
	"errors"
)

// Invitations to share with people who have no account yet
// (internal/server/external.go).

// ShareVolumeTenant is the tenant of the volume a share is in.
func ShareVolumeTenant(ctx context.Context, q Querier, shareID string) (string, error) {
	var t string
	err := q.QueryRowContext(ctx, `SELECT v.tenant_id FROM shares s JOIN volumes v ON v.id=s.volume_id WHERE s.id=?`, shareID).Scan(&t)
	return t, err
}

// ExternalInvitation is an invitation of someone without an account.
type ExternalInvitation struct {
	ID, ShareID, InviterEmail, InviteeEmail, Signature string
	Permissions                                        int
	Created                                            int64
}

// GetExternalInvitation returns an external invitation, or ErrNotFound.
func GetExternalInvitation(ctx context.Context, q Querier, id string) (ExternalInvitation, error) {
	e := ExternalInvitation{ID: id}
	err := q.QueryRowContext(ctx, `SELECT inviter_email, invitee_email, permissions, signature, created, share_id FROM external_invitations WHERE id=?`, id).
		Scan(&e.InviterEmail, &e.InviteeEmail, &e.Permissions, &e.Signature, &e.Created, &e.ShareID)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return e, err
}

// ExternalInviteeCount counts a share's external invitations of an email,
// ignoring case.
func ExternalInviteeCount(ctx context.Context, q Querier, shareID, email string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM external_invitations WHERE share_id=? AND LOWER(invitee_email)=LOWER(?)`, shareID, email).Scan(&n)
	return n, err
}

// AddExternalInvitation stores an external invitation.
func AddExternalInvitation(ctx context.Context, q Querier, e ExternalInvitation) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO external_invitations(id,share_id,inviter_email,invitee_email,permissions,signature,created) VALUES(?,?,?,?,?,?,?)`,
		e.ID, e.ShareID, e.InviterEmail, e.InviteeEmail, e.Permissions, e.Signature, e.Created)
	return err
}

// ExternalInvitationPerms returns the permissions of a share's external
// invitation, or ErrNotFound.
func ExternalInvitationPerms(ctx context.Context, q Querier, id, shareID string) (int, error) {
	var p int
	err := q.QueryRowContext(ctx, `SELECT permissions FROM external_invitations WHERE id=? AND share_id=?`, id, shareID).Scan(&p)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return p, err
}

// SetExternalInvitationPerms changes an external invitation's permissions.
func SetExternalInvitationPerms(ctx context.Context, q Querier, id string, perms int) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE external_invitations SET permissions=? WHERE id=?`, perms, id)
	return err
}

// DeleteExternalInvitation deletes an external invitation.
func DeleteExternalInvitation(ctx context.Context, q Querier, id string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM external_invitations WHERE id=?`, id)
	return err
}

// ExternalInvitationIDs lists a share's external invitations, oldest first.
func ExternalInvitationIDs(ctx context.Context, q Querier, shareID string) ([]string, error) {
	return strings1(ctx, q, `SELECT id FROM external_invitations WHERE share_id=? ORDER BY created`, shareID)
}

// ManagedExternalInvitation is an external invitation on a share someone
// manages, with the share's volume and tenant.
type ManagedExternalInvitation struct {
	ID, ShareID, VolumeID, Tenant, InviteeEmail string
}

// ManagedExternalInvitations lists, oldest first, the external invitations
// on the shares of userID's volumes and on shares where userID is a member
// with all of perms.
func ManagedExternalInvitations(ctx context.Context, q Querier, userID string, perms int) ([]ManagedExternalInvitation, error) {
	rows, err := q.QueryContext(ctx, `SELECT e.id, s.id, s.volume_id, v.tenant_id, e.invitee_email FROM external_invitations e JOIN shares s ON s.id=e.share_id
		JOIN volumes v ON v.id=s.volume_id
		WHERE (v.user_id=?1 OR EXISTS (SELECT 1 FROM members m WHERE m.share_id=s.id AND m.user_id=?1 AND (`+MemberPermsSQL+` & ?2)=?2))
		ORDER BY e.created`, userID, perms)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ManagedExternalInvitation{}
	for rows.Next() {
		var x ManagedExternalInvitation
		if err := rows.Scan(&x.ID, &x.ShareID, &x.VolumeID, &x.Tenant, &x.InviteeEmail); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
