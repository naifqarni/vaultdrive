package store

import (
	"context"
	"database/sql"
	"errors"
)

// ShareAccessOf counts userID's membership of and invitations to shareID.
func ShareAccessOf(ctx context.Context, q Querier, shareID, userID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM members WHERE share_id=?1 AND user_id=?2) +
			(SELECT COUNT(*) FROM invitations WHERE share_id=?1 AND invitee_user_id=?2)`, shareID, userID).Scan(&n)
	return n, err
}

// NewShareInvitation is an invitation of an account to a share.
type NewShareInvitation struct {
	ID, ShareID, InviterEmail, InviteeEmail, InviteeUserID, InviteeAddressID string
	Permissions                                                              int
	KeyPacket, KeyPacketSig                                                  string
	Created                                                                  int64
}

// AddShareInvitation invites an account to a share.
func AddShareInvitation(ctx context.Context, q Querier, i NewShareInvitation) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO invitations(id,share_id,inviter_email,invitee_email,invitee_user_id,invitee_address_id,permissions,key_packet,key_packet_sig,created)
			VALUES(?,?,?,?,?,?,?,?,?,?)`, i.ID, i.ShareID, i.InviterEmail, i.InviteeEmail, i.InviteeUserID, i.InviteeAddressID, i.Permissions, i.KeyPacket, i.KeyPacketSig, i.Created)
	return err
}

// DeleteShareExternalInvitation deletes an invitation by email to
// shareID, if there is one.
func DeleteShareExternalInvitation(ctx context.Context, q Querier, id, shareID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM external_invitations WHERE id=? AND share_id=?`, id, shareID)
	return err
}

// ShareInvitationRow is a pending invitation to a share.
type ShareInvitationRow struct {
	ID, InviterEmail, InviteeEmail string
	Permissions                    int
	KeyPacket, KeyPacketSig        string
	Created                        int64
}

// ShareInvitations are a share's pending invitations, oldest first.
func ShareInvitations(ctx context.Context, q Querier, shareID string) ([]ShareInvitationRow, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, inviter_email, invitee_email, permissions, key_packet, key_packet_sig, created FROM invitations WHERE share_id=? ORDER BY created`, shareID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ShareInvitationRow{}
	for rows.Next() {
		var r ShareInvitationRow
		if err := rows.Scan(&r.ID, &r.InviterEmail, &r.InviteeEmail, &r.Permissions, &r.KeyPacket, &r.KeyPacketSig, &r.Created); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ShareInvitationPerms is what an invitation to shareID offers;
// ErrNotFound if shareID has no such invitation.
func ShareInvitationPerms(ctx context.Context, q Querier, id, shareID string) (int, error) {
	var p int
	err := q.QueryRowContext(ctx, `SELECT permissions FROM invitations WHERE id=? AND share_id=?`, id, shareID).Scan(&p)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return p, err
}

// SetShareInvitationPerms changes what an invitation to shareID offers;
// ErrNotFound if shareID has no such invitation.
func SetShareInvitationPerms(ctx context.Context, q Querier, id, shareID string, perms int) error {
	return affected(q.ExecContext(ctxWrite(ctx), `UPDATE invitations SET permissions=? WHERE id=? AND share_id=?`, perms, id, shareID))
}

// ShareInvitee is the account invited by an invitation to shareID;
// ErrNotFound if shareID has no such invitation.
func ShareInvitee(ctx context.Context, q Querier, id, shareID string) (string, error) {
	var u string
	err := q.QueryRowContext(ctx, `SELECT invitee_user_id FROM invitations WHERE id=? AND share_id=?`, id, shareID).Scan(&u)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return u, err
}

// DeleteShareInvitation deletes an invitation to shareID, if there is one.
func DeleteShareInvitation(ctx context.Context, q Querier, id, shareID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM invitations WHERE id=? AND share_id=?`, id, shareID)
	return err
}

// ShareMemberRow is a member of a share as its managers see it, with the
// permissions they hold now (MemberPermsSQL).
type ShareMemberRow struct {
	ID, InviterEmail, Email                string
	Permissions                            int
	KeyPacket, KeyPacketSig, SessionKeySig string
	Created                                int64
}

// ShareMemberList are a share's members, oldest first.
func ShareMemberList(ctx context.Context, q Querier, shareID string) ([]ShareMemberRow, error) {
	rows, err := q.QueryContext(ctx, `SELECT m.id, m.inviter_email, m.email, `+MemberPermsSQL+`, m.key_packet, m.key_packet_sig, m.session_key_sig, m.created
		FROM members m JOIN shares s ON s.id=m.share_id WHERE m.share_id=? ORDER BY m.created`, shareID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ShareMemberRow{}
	for rows.Next() {
		var r ShareMemberRow
		if err := rows.Scan(&r.ID, &r.InviterEmail, &r.Email, &r.Permissions, &r.KeyPacket, &r.KeyPacketSig, &r.SessionKeySig, &r.Created); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ShareMemberEmail is a member's address on shareID, "" if there is no
// such member.
func ShareMemberEmail(ctx context.Context, q Querier, memberID, shareID string) (string, error) {
	var e string
	err := q.QueryRowContext(ctx, `SELECT email FROM members WHERE id=? AND share_id=?`, memberID, shareID).Scan(&e)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return e, err
}

// RemoveShareMember deletes a member of shareID; ErrNotFound if shareID
// has no such member.
func RemoveShareMember(ctx context.Context, q Querier, memberID, shareID string) error {
	return affected(q.ExecContext(ctxWrite(ctx), `DELETE FROM members WHERE id=? AND share_id=?`, memberID, shareID))
}

// PendingInvitation is an invitation waiting for its invitee, with the
// share's volume and the type of the shared link.
type PendingInvitation struct {
	ID, ShareID, VolumeID string
	LinkType              int
}

// InvitationsFor are userID's pending invitations, oldest first.
func InvitationsFor(ctx context.Context, q Querier, userID string) ([]PendingInvitation, error) {
	rows, err := q.QueryContext(ctx, `SELECT i.id, i.share_id, s.volume_id, l.type FROM invitations i JOIN shares s ON s.id=i.share_id
		JOIN links l ON l.id=s.link_id WHERE i.invitee_user_id=? ORDER BY i.created, i.id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PendingInvitation{}
	for rows.Next() {
		var r PendingInvitation
		if err := rows.Scan(&r.ID, &r.ShareID, &r.VolumeID, &r.LinkType); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// InvitationsOnLink are userID's pending invitations to shares on a link
// (VolumeID is left empty: it is the link's).
func InvitationsOnLink(ctx context.Context, q Querier, userID, volumeID, linkID string) ([]PendingInvitation, error) {
	rows, err := q.QueryContext(ctx, `SELECT i.id, i.share_id, l.type FROM invitations i JOIN shares s ON s.id=i.share_id JOIN links l ON l.id=s.link_id
		WHERE i.invitee_user_id=? AND s.volume_id=? AND s.link_id=?`, userID, volumeID, linkID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PendingInvitation{}
	for rows.Next() {
		var r PendingInvitation
		if err := rows.Scan(&r.ID, &r.ShareID, &r.LinkType); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// InvitationDetail is an invitation as its invitee loads it: the
// invitation, its share and the shared link.
type InvitationDetail struct {
	ID, ShareID, InviterEmail, InviteeEmail string
	Permissions                             int
	KeyPacket, KeyPacketSig                 string
	Created                                 int64
	VolumeID, Passphrase, ShareKey, Creator string
	NameKeyPacket                           sql.NullString
	LinkID                                  string
	LinkType                                int
	Name                                    string
	MIME                                    sql.NullString
}

// GetInvitationDetail reads invitationID for its invitee userID;
// ErrNotFound if it is not theirs or not there.
func GetInvitationDetail(ctx context.Context, q Querier, invitationID, userID string) (InvitationDetail, error) {
	var d InvitationDetail
	err := q.QueryRowContext(ctx, `SELECT i.id, i.share_id, i.inviter_email, i.invitee_email, i.permissions, i.key_packet, i.key_packet_sig, i.created,
		s.volume_id, s.passphrase, s.key, s.creator, s.name_key_packet, l.id, l.type, l.name, l.mime
		FROM invitations i JOIN shares s ON s.id=i.share_id JOIN links l ON l.id=s.link_id WHERE i.id=? AND i.invitee_user_id=?`,
		invitationID, userID).Scan(&d.ID, &d.ShareID, &d.InviterEmail, &d.InviteeEmail, &d.Permissions, &d.KeyPacket, &d.KeyPacketSig, &d.Created,
		&d.VolumeID, &d.Passphrase, &d.ShareKey, &d.Creator, &d.NameKeyPacket, &d.LinkID, &d.LinkType, &d.Name, &d.MIME)
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNotFound
	}
	return d, err
}

// InvitationToAccept is what accepting an invitation makes a membership
// of.
type InvitationToAccept struct {
	ShareID, InviterEmail, InviteeEmail, InviteeAddressID string
	Permissions                                           int
	KeyPacket, KeyPacketSig                               string
}

// GetInvitationToAccept reads invitationID for its invitee userID;
// ErrNotFound if it is not theirs or not there.
func GetInvitationToAccept(ctx context.Context, q Querier, invitationID, userID string) (InvitationToAccept, error) {
	var i InvitationToAccept
	err := q.QueryRowContext(ctx, `SELECT share_id, inviter_email, invitee_email, invitee_address_id, permissions, key_packet, key_packet_sig
			FROM invitations WHERE id=? AND invitee_user_id=?`, invitationID, userID).
		Scan(&i.ShareID, &i.InviterEmail, &i.InviteeEmail, &i.InviteeAddressID, &i.Permissions, &i.KeyPacket, &i.KeyPacketSig)
	if errors.Is(err, sql.ErrNoRows) {
		return i, ErrNotFound
	}
	return i, err
}

// NewShareMember is a membership to add to a share.
type NewShareMember struct {
	ID, ShareID, UserID, AddressID, Email, InviterEmail string
	Permissions                                         int
	KeyPacket, KeyPacketSig, SessionKeySig              string
	Created                                             int64
}

// AddShareMember adds a member to a share.
func AddShareMember(ctx context.Context, q Querier, m NewShareMember) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO members(id,share_id,user_id,address_id,email,inviter_email,permissions,key_packet,key_packet_sig,session_key_sig,created)
			VALUES(?,?,?,?,?,?,?,?,?,?,?)`, m.ID, m.ShareID, m.UserID, m.AddressID, m.Email, m.InviterEmail, m.Permissions, m.KeyPacket, m.KeyPacketSig, m.SessionKeySig, m.Created)
	return err
}

// DeleteInvitationOf deletes invitationID when userID is its invitee;
// ErrNotFound otherwise.
func DeleteInvitationOf(ctx context.Context, q Querier, invitationID, userID string) error {
	return affected(q.ExecContext(ctxWrite(ctx), `DELETE FROM invitations WHERE id=? AND invitee_user_id=?`, invitationID, userID))
}

// SharedWithRow is a share someone is a member of, with its root link.
type SharedWithRow struct {
	VolumeID, ShareID, LinkID string
	LinkType                  int
}

// SharedWith are the shares userID is a member of whose link and volume
// are active, oldest membership first.
func SharedWith(ctx context.Context, q Querier, userID string) ([]SharedWithRow, error) {
	rows, err := q.QueryContext(ctx, `SELECT s.volume_id, s.id, s.link_id, l.type FROM members m JOIN shares s ON s.id=m.share_id
		JOIN links l ON l.id=s.link_id JOIN volumes v ON v.id=s.volume_id
		WHERE m.user_id=? AND l.state=1 AND v.state=1 ORDER BY m.created`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SharedWithRow{}
	for rows.Next() {
		var r SharedWithRow
		if err := rows.Scan(&r.VolumeID, &r.ShareID, &r.LinkID, &r.LinkType); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// VolumeRootShare is a volume's main share and its root link. A missing
// one is an internal error (sql.ErrNoRows): callers have the volume.
func VolumeRootShare(ctx context.Context, q Querier, volumeID string) (shareID, rootID string, err error) {
	err = q.QueryRowContext(ctx, `SELECT s.id, s.link_id FROM shares s JOIN volumes v ON v.share_id=s.id WHERE v.id=?`, volumeID).Scan(&shareID, &rootID)
	return shareID, rootID, err
}

// MemberShareOnLink is the share on linkID that userID is a member of. A
// missing one is an internal error (sql.ErrNoRows): callers know there is
// one.
func MemberShareOnLink(ctx context.Context, q Querier, linkID, userID string) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT s.id FROM shares s JOIN members m ON m.share_id=s.id WHERE s.link_id=? AND m.user_id=?`, linkID, userID).Scan(&id)
	return id, err
}
