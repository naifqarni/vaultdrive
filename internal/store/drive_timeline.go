package store

import (
	"context"
	"database/sql"
	"errors"
)

// The photos timeline: making a photos volume, listing and moving photos,
// tags, and the one-off tag upload of clients that tagged photos locally.

// PrimaryAddressKey is the email of a user's address and the id of its
// newest primary key, or ErrNotFound.
func PrimaryAddressKey(ctx context.Context, q Querier, addressID, userID string) (email, keyID string, err error) {
	err = q.QueryRowContext(ctx, `SELECT a.email, k.id FROM addresses a JOIN address_keys k ON k.address_id=a.id AND k.is_primary=1
		WHERE a.id=? AND a.user_id=? ORDER BY k.key_version DESC LIMIT 1`, addressID, userID).Scan(&email, &keyID)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return email, keyID, err
}

// ActivePhotoVolumes counts a user's active, unlocked photos volumes.
func ActivePhotoVolumes(ctx context.Context, q Querier, userID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM photo_volumes p JOIN volumes v ON v.id=p.volume_id WHERE p.user_id=? AND v.state=1 AND v.locked=0`,
		userID).Scan(&n)
	return n, err
}

// NewPhotoVolume is a photos volume with its share and root folder.
type NewPhotoVolume struct {
	VolumeID, ShareID, LinkID, UserID    string
	Email, AddressID, AddressKeyID       string
	ShareKey, SharePass, SharePassSig    string
	Name, NodeKey, NodePass, NodePassSig string
	NodeHashKey                          string
	ShareType                            int
	Now                                  int64
}

// AddPhotoVolume adds a photos volume, its share and its root folder.
func AddPhotoVolume(ctx context.Context, q Querier, v NewPhotoVolume) error {
	w := ctxWrite(ctx)
	if _, err := q.ExecContext(w, `INSERT INTO volumes(id,user_id,state,share_id,created,modified) VALUES(?,?,1,?,?,?)`,
		v.VolumeID, v.UserID, v.ShareID, v.Now, v.Now); err != nil {
		return err
	}
	if _, err := q.ExecContext(w, `INSERT INTO photo_volumes(volume_id,user_id) VALUES(?,?)`, v.VolumeID, v.UserID); err != nil {
		return err
	}
	if _, err := q.ExecContext(w, `INSERT INTO shares(id,volume_id,type,link_id,creator,address_id,address_key_id,key,passphrase,passphrase_sig,created)
		VALUES(?,?,?,?,?,?,?,?,?,?,?)`, v.ShareID, v.VolumeID, v.ShareType, v.LinkID, v.Email, v.AddressID, v.AddressKeyID,
		v.ShareKey, v.SharePass, v.SharePassSig, v.Now); err != nil {
		return err
	}
	_, err := q.ExecContext(w, `INSERT INTO links(id,volume_id,parent_id,type,state,name,node_key,node_passphrase,node_passphrase_sig,
		signature_email,name_signature_email,node_hash_key,created,modified) VALUES(?,?,NULL,1,1,?,?,?,?,?,?,?,?,?)`,
		v.LinkID, v.VolumeID, v.Name, v.NodeKey, v.NodePass, v.NodePassSig, v.Email, v.Email, v.NodeHashKey, v.Now, v.Now)
	return err
}

// ExtraShareRoot is the root folder of a share of a volume, of the given
// type, that is not the volume's own share; or ErrNotFound.
func ExtraShareRoot(ctx context.Context, q Querier, shareID, volumeID string, shareType int) (string, error) {
	var linkID string
	err := q.QueryRowContext(ctx, `SELECT s.link_id FROM shares s JOIN volumes v ON v.id=s.volume_id
		WHERE s.id=? AND s.volume_id=? AND s.type=? AND v.share_id<>s.id`, shareID, volumeID, shareType).Scan(&linkID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return linkID, err
}

// LiveChildren counts a folder's active and draft children.
func LiveChildren(ctx context.Context, q Querier, volumeID, parentID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM links WHERE volume_id=? AND parent_id=? AND state IN (0,1)`, volumeID, parentID).Scan(&n)
	return n, err
}

// DeleteShare deletes a share.
func DeleteShare(ctx context.Context, q Querier, id string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM shares WHERE id=?`, id)
	return err
}

// TimelineQuery is a page of a photos timeline: the main photos in the
// volume's root folder.
type TimelineQuery struct {
	VolumeID, Root string
	MinCapture     *int64
	Tag            *int
	After          *[2]int64 // capture time and seq of the previous page's last photo
	Desc           bool
	Limit          int
}

// TimelinePhoto is a photo of the timeline.
type TimelinePhoto struct {
	LinkID, RevisionID, Hash, ContentHash string
	CaptureTime                           int64
}

// Timeline lists a page of a photos timeline, by capture time.
func Timeline(ctx context.Context, q Querier, t TimelineQuery) ([]TimelinePhoto, error) {
	query := `SELECT l.id, COALESCE(l.active_revision_id,''), COALESCE(l.name_hash,''), p.capture_time, p.content_hash
		FROM links l JOIN photos p ON p.link_id=l.id
		WHERE l.volume_id=? AND l.parent_id=? AND l.state=1 AND p.main_link_id IS NULL`
	args := []any{t.VolumeID, t.Root}
	if t.MinCapture != nil {
		query += ` AND p.capture_time>=?`
		args = append(args, *t.MinCapture)
	}
	if t.Tag != nil {
		query += ` AND EXISTS (SELECT 1 FROM photo_tags t WHERE t.link_id=l.id AND t.tag=?)`
		args = append(args, *t.Tag)
	}
	cmp, order := ">", "ASC"
	if t.Desc {
		cmp, order = "<", "DESC"
	}
	if t.After != nil {
		query += ` AND (p.capture_time, l.seq) ` + cmp + ` (?, ?)`
		args = append(args, t.After[0], t.After[1])
	}
	query += ` ORDER BY p.capture_time ` + order + `, l.seq ` + order + ` LIMIT ?`
	args = append(args, t.Limit)
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TimelinePhoto{}
	for rows.Next() {
		var p TimelinePhoto
		if err := rows.Scan(&p.LinkID, &p.RevisionID, &p.Hash, &p.CaptureTime, &p.ContentHash); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// TimelineAnchor is the capture time and seq of a photo in a volume, or
// ErrNotFound.
func TimelineAnchor(ctx context.Context, q Querier, volumeID, linkID string) ([2]int64, error) {
	var a [2]int64
	err := q.QueryRowContext(ctx, `SELECT p.capture_time, l.seq FROM links l JOIN photos p ON p.link_id=l.id WHERE l.volume_id=? AND l.id=?`,
		volumeID, linkID).Scan(&a[0], &a[1])
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	return a, err
}

// NameHashHolder is the link of a folder that holds a name hash, active or
// not (active and drafts first), or ErrNotFound.
func NameHashHolder(ctx context.Context, q Querier, volumeID, parentID, hash string) (*Link, error) {
	l, err := ScanLink(q.QueryRowContext(ctx, `SELECT `+LinkCols+` FROM links WHERE volume_id=? AND parent_id=? AND name_hash=? ORDER BY state LIMIT 1`,
		volumeID, parentID, hash))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return l, err
}

// PhotoMove is a photo's new place and the name and passphrase encrypted
// for it.
type PhotoMove struct {
	LinkID, ParentID, Name, Hash, Passphrase, PassphraseSig string
	SigEmail, NameSigEmail                                  any
}

// MovePhoto moves a photo, active again, under a new parent.
func MovePhoto(ctx context.Context, q Querier, m PhotoMove, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE links SET parent_id=?, name=?, name_hash=?, node_passphrase=?, node_passphrase_sig=?, signature_email=?,
		name_signature_email=?, state=1, trashed=NULL, modified=? WHERE id=?`,
		m.ParentID, m.Name, m.Hash, m.Passphrase, m.PassphraseSig, m.SigEmail, m.NameSigEmail, now, m.LinkID)
	return err
}

// RemoveFromAlbum takes a photo that was added to an album out of it, and
// reports whether it was there.
func RemoveFromAlbum(ctx context.Context, q Querier, albumID, linkID string) (bool, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM album_photos WHERE album_id=? AND link_id=?`, albumID, linkID)
	if err := affected(res, err); err != nil {
		if errors.Is(err, ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// SetCaptureTime changes when a photo was taken.
func SetCaptureTime(ctx context.Context, q Querier, linkID string, at int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE photos SET capture_time=? WHERE link_id=?`, at, linkID)
	return err
}

// SetPhotoTag adds a tag to a photo, or removes it.
func SetPhotoTag(ctx context.Context, q Querier, linkID string, tag int, on bool) error {
	query := `DELETE FROM photo_tags WHERE link_id=? AND tag=?`
	if on {
		query = `INSERT INTO photo_tags(link_id,tag) VALUES(?,?) ON CONFLICT DO NOTHING`
	}
	_, err := q.ExecContext(ctxWrite(ctx), query, linkID, tag)
	return err
}

// SetRevisionXAttr replaces a revision's extended attributes.
func SetRevisionXAttr(ctx context.Context, q Querier, revisionID, xattr string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE revisions SET xattr=? WHERE id=?`, xattr, revisionID)
	return err
}

// TagMigration is how far a client got uploading the tags it kept locally.
type TagMigration struct {
	Finished                       bool
	LastLinkID                     string
	LastCaptureTime, LastTimestamp int64
	ClientUID                      sql.NullString
}

// GetTagMigration returns a volume's tag upload, or ErrNotFound.
func GetTagMigration(ctx context.Context, q Querier, volumeID string) (*TagMigration, error) {
	m := &TagMigration{}
	err := q.QueryRowContext(ctx, `SELECT finished, last_link_id, last_capture_time, last_timestamp, client_uid FROM photo_tag_migrations WHERE volume_id=?`,
		volumeID).Scan(&m.Finished, &m.LastLinkID, &m.LastCaptureTime, &m.LastTimestamp, &m.ClientUID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return m, err
}

// SetTagMigration records how far a client got uploading tags.
func SetTagMigration(ctx context.Context, q Querier, volumeID string, m TagMigration) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO photo_tag_migrations(volume_id,finished,last_link_id,last_capture_time,last_timestamp,client_uid)
		VALUES(?,?,?,?,?,?) ON CONFLICT(volume_id) DO UPDATE SET finished=excluded.finished, last_link_id=excluded.last_link_id,
		last_capture_time=excluded.last_capture_time, last_timestamp=excluded.last_timestamp, client_uid=excluded.client_uid`,
		volumeID, m.Finished, m.LastLinkID, m.LastCaptureTime, m.LastTimestamp, m.ClientUID)
	return err
}
