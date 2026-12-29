package store

import (
	"context"
	"database/sql"
	"errors"
)

// ActiveShareVolume is the volume of a share in an active volume, and that
// volume's owner (ErrNotFound for none).
func ActiveShareVolume(ctx context.Context, q Querier, shareID string) (volumeID, owner string, err error) {
	err = q.QueryRowContext(ctx, `SELECT s.volume_id, v.user_id FROM shares s JOIN volumes v ON v.id=s.volume_id
		WHERE s.id=? AND v.state=1`, shareID).Scan(&volumeID, &owner)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return volumeID, owner, err
}

// LinkShare is the share rooted at a link, the main kind first
// (ErrNotFound for none).
func LinkShare(ctx context.Context, q Querier, volumeID, linkID string) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT id FROM shares WHERE volume_id=? AND link_id=? ORDER BY type LIMIT 1`, volumeID, linkID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return id, err
}

// ShareRootKeyPackets are the key packets a share's members open its root's
// passphrase and name with ("" each when none, or no such share).
func ShareRootKeyPackets(ctx context.Context, q Querier, shareID string) (passphrase, name string, err error) {
	var p, n sql.NullString
	err = q.QueryRowContext(ctx, `SELECT passphrase_key_packet, name_key_packet FROM shares WHERE id=?`, shareID).Scan(&p, &n)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return p.String, n.String, err
}

// ShareURLOf is one of a share's public links (ErrNotFound for none).
func ShareURLOf(ctx context.Context, q Querier, shareID string) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT id FROM share_urls WHERE share_id=? LIMIT 1`, shareID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return id, err
}

// FileStoredSize is the size of a file's committed and obsolete revisions.
func FileStoredSize(ctx context.Context, q Querier, linkID string) (int64, error) {
	var n int64
	err := q.QueryRowContext(ctx, `SELECT COALESCE(SUM(size),0) FROM revisions WHERE link_id=? AND state IN (1,2)`, linkID).Scan(&n)
	return n, err
}

// VolumeEvent is a volume event as the event loop sends it.
type VolumeEvent struct {
	ID              int64
	Type            int
	LinkID          string
	ParentID        sql.NullString
	Trashed, Shared bool
	Created         int64
}

// VolumeEventsAfter are a volume's events after since, oldest first, at
// most limit, each with whether its link is the root of a standard share.
func VolumeEventsAfter(ctx context.Context, q Querier, volumeID string, since int64, limit int) ([]VolumeEvent, error) {
	rows, err := q.QueryContext(ctx, `SELECT e.id, e.type, e.link_id, e.parent_id, e.trashed, e.created,
		EXISTS(SELECT 1 FROM shares sh WHERE sh.link_id=e.link_id AND sh.type=2)
		FROM events e WHERE e.volume_id=? AND e.id>? ORDER BY e.id LIMIT ?`,
		volumeID, since, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []VolumeEvent{}
	for rows.Next() {
		var e VolumeEvent
		if err := rows.Scan(&e.ID, &e.Type, &e.LinkID, &e.ParentID, &e.Trashed, &e.Created, &e.Shared); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ConvertibleExternalSQL lists a volume's invitations of people without an
// account. Every volume event poll runs it, so it must find the volume's
// shares by index (shares_volume), not read every share on the server.
const ConvertibleExternalSQL = `SELECT s.id, s.link_id, v.tenant_id, e.invitee_email FROM external_invitations e JOIN shares s ON s.id=e.share_id
		JOIN volumes v ON v.id=s.volume_id
		WHERE s.volume_id=? ORDER BY s.link_id LIMIT 2000`

// ExternalInvite is an invitation of someone without an account, with its
// share, link and volume tenant.
type ExternalInvite struct{ ShareID, LinkID, Tenant, Email string }

// VolumeExternalInvites are a volume's external invitations (ConvertibleExternalSQL).
func VolumeExternalInvites(ctx context.Context, q Querier, volumeID string) ([]ExternalInvite, error) {
	rows, err := q.QueryContext(ctx, ConvertibleExternalSQL, volumeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ExternalInvite{}
	for rows.Next() {
		var e ExternalInvite
		if err := rows.Scan(&e.ShareID, &e.LinkID, &e.Tenant, &e.Email); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// VolumeUser is a volume's owner (ErrNotFound for no such volume).
func VolumeUser(ctx context.Context, q Querier, volumeID string) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT user_id FROM volumes WHERE id=?`, volumeID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return id, err
}

// VolumeCreator is the address a volume's main share was made with.
func VolumeCreator(ctx context.Context, q Querier, volumeID string) (string, error) {
	var creator string
	err := q.QueryRowContext(ctx, `SELECT s.creator FROM volumes v JOIN shares s ON s.id=v.share_id WHERE v.id=?`, volumeID).Scan(&creator)
	return creator, err
}
