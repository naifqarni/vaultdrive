package store

import (
	"context"
	"database/sql"
	"errors"
)

// ShareMembership is a member of a share as the member sees it, with the
// permissions they hold now (MemberPermsSQL).
type ShareMembership struct {
	ID, AddressID, Email, InviterEmail     string
	Permissions                            int
	KeyPacket, KeyPacketSig, SessionKeySig string
	Created                                int64
}

// GetShareMembership is userID's membership of shareID; ErrNotFound if
// they are not a member.
func GetShareMembership(ctx context.Context, q Querier, shareID, userID string) (ShareMembership, error) {
	var m ShareMembership
	err := q.QueryRowContext(ctx, `SELECT m.id, m.address_id, m.email, m.inviter_email, `+MemberPermsSQL+`, m.key_packet, m.key_packet_sig, m.session_key_sig, m.created
		FROM members m JOIN shares s ON s.id=m.share_id WHERE m.share_id=? AND m.user_id=?`, shareID, userID).
		Scan(&m.ID, &m.AddressID, &m.Email, &m.InviterEmail, &m.Permissions, &m.KeyPacket, &m.KeyPacketSig, &m.SessionKeySig, &m.Created)
	if errors.Is(err, sql.ErrNoRows) {
		return m, ErrNotFound
	}
	return m, err
}

// MemberOfShare is the account of a member of shareID and the permissions
// stored for them; ErrNotFound if shareID has no such member.
func MemberOfShare(ctx context.Context, q Querier, memberID, shareID string) (userID string, perms int, err error) {
	err = q.QueryRowContext(ctx, `SELECT user_id, permissions FROM members WHERE id=? AND share_id=?`, memberID, shareID).Scan(&userID, &perms)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return userID, perms, err
}

// ManagedShareRow is a share that can have members: its volume, root link
// and its type, and the volume's owner.
type ManagedShareRow struct {
	VolumeID, LinkID string
	LinkType         int
	OwnerID          string
}

// GetManagedShare reads shareID when it is a standard share (type
// standard) or the main share of an organization's shared drive;
// ErrNotFound otherwise.
func GetManagedShare(ctx context.Context, q Querier, shareID string, standard int) (ManagedShareRow, error) {
	var r ManagedShareRow
	err := q.QueryRowContext(ctx, `SELECT s.volume_id, s.link_id, l.type, v.user_id FROM shares s JOIN volumes v ON v.id=s.volume_id
		JOIN links l ON l.id=s.link_id WHERE s.id=? AND (s.type=? OR (s.type=1 AND v.org_id<>''))`, shareID, standard).
		Scan(&r.VolumeID, &r.LinkID, &r.LinkType, &r.OwnerID)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

// StoredMemberPerms is the role stored for userID on shareID, before the
// editors-can-share setting. A missing member is an internal error
// (sql.ErrNoRows): callers have just read the membership.
func StoredMemberPerms(ctx context.Context, q Querier, shareID, userID string) (int, error) {
	var p int
	err := q.QueryRowContext(ctx, `SELECT permissions FROM members WHERE share_id=? AND user_id=?`, shareID, userID).Scan(&p)
	return p, err
}

// DeleteLinkShares deletes the shares on a link other than a volume's
// main share, with their public links and those links' emails, codes and
// grants, their members and invitations.
func DeleteLinkShares(ctx context.Context, q Querier, volumeID, linkID string) error {
	for _, s := range []string{
		// A link's allowed emails, codes and grants before the link:
		// row-level security reaches them through it.
		`DELETE FROM share_url_emails WHERE share_url_id IN (SELECT u.id FROM share_urls u JOIN shares s ON s.id=u.share_id WHERE s.volume_id=? AND s.link_id=? AND s.type<>1)`,
		`DELETE FROM share_url_codes WHERE share_url_id IN (SELECT u.id FROM share_urls u JOIN shares s ON s.id=u.share_id WHERE s.volume_id=? AND s.link_id=? AND s.type<>1)`,
		`DELETE FROM share_url_grants WHERE share_url_id IN (SELECT u.id FROM share_urls u JOIN shares s ON s.id=u.share_id WHERE s.volume_id=? AND s.link_id=? AND s.type<>1)`,
		`DELETE FROM share_urls WHERE share_id IN (SELECT id FROM shares WHERE volume_id=? AND link_id=? AND type<>1)`,
		`DELETE FROM members WHERE share_id IN (SELECT id FROM shares WHERE volume_id=? AND link_id=? AND type<>1)`,
		`DELETE FROM invitations WHERE share_id IN (SELECT id FROM shares WHERE volume_id=? AND link_id=? AND type<>1)`,
		`DELETE FROM external_invitations WHERE share_id IN (SELECT id FROM shares WHERE volume_id=? AND link_id=? AND type<>1)`,
		`DELETE FROM shares WHERE volume_id=? AND link_id=? AND type<>1`,
	} {
		if _, err := q.ExecContext(ctxWrite(ctx), s, volumeID, linkID); err != nil {
			return err
		}
	}
	return nil
}

// LinkShareOf is the share of type typ on a link, "" when there is none.
func LinkShareOf(ctx context.Context, q Querier, volumeID, linkID string, typ int) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT id FROM shares WHERE volume_id=? AND link_id=? AND type=?`, volumeID, linkID, typ).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// NewLinkShare is a share to create on a link.
type NewLinkShare struct {
	ID, VolumeID                             string
	Type                                     int
	LinkID, Creator, AddressID, AddressKeyID string
	Key, Passphrase, PassphraseSig           string
	Created                                  int64
	PassphraseKeyPacket, NameKeyPacket       string
}

// AddLinkShare creates a share on a link.
func AddLinkShare(ctx context.Context, q Querier, s NewLinkShare) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO shares(id,volume_id,type,link_id,creator,address_id,address_key_id,key,passphrase,passphrase_sig,created,
			passphrase_key_packet,name_key_packet) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, s.ID, s.VolumeID, s.Type, s.LinkID, s.Creator, s.AddressID, s.AddressKeyID,
		s.Key, s.Passphrase, s.PassphraseSig, s.Created, s.PassphraseKeyPacket, s.NameKeyPacket)
	return err
}

// LinkShareRow is a share and the link it is on.
type LinkShareRow struct{ ID, LinkID string }

// ActiveLinkShares are a volume's shares of type typ on active links,
// oldest first.
func ActiveLinkShares(ctx context.Context, q Querier, volumeID string, typ int) ([]LinkShareRow, error) {
	rows, err := q.QueryContext(ctx, `SELECT s.id, s.link_id FROM shares s JOIN links l ON l.id=s.link_id
		WHERE s.volume_id=? AND s.type=? AND l.state=1 ORDER BY s.created`, volumeID, typ)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LinkShareRow{}
	for rows.Next() {
		var r LinkShareRow
		if err := rows.Scan(&r.ID, &r.LinkID); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ShareAccessCount counts a share's members, invitations, public links and
// invitations by email.
func ShareAccessCount(ctx context.Context, q Querier, shareID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM members WHERE share_id=?1) + (SELECT COUNT(*) FROM invitations WHERE share_id=?1)
			+ (SELECT COUNT(*) FROM share_urls WHERE share_id=?1) + (SELECT COUNT(*) FROM external_invitations WHERE share_id=?1)`, shareID).Scan(&n)
	return n, err
}

// SetEditorsCanShare sets whether a share's editors may manage access.
func SetEditorsCanShare(ctx context.Context, q Querier, shareID string, on bool) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE shares SET editors_can_share=? WHERE id=?`, on, shareID)
	return err
}
