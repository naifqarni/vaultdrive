package store

import (
	"context"
	"database/sql"
	"errors"
)

// Photo albums: making, changing and deleting them, the photos in them, and
// the albums other people share with someone. The server checks who may do
// it (photos.go).

// ShareKeys is the part of a share that unlocks its root folder.
type ShareKeys struct {
	Creator, AddressID, Key, Passphrase, PassphraseSig, LinkID string
}

// GetShareKeys returns a share's keys.
func GetShareKeys(ctx context.Context, q Querier, shareID string) (*ShareKeys, error) {
	k := &ShareKeys{}
	err := q.QueryRowContext(ctx, `SELECT creator, address_id, key, passphrase, passphrase_sig, link_id FROM shares WHERE id=?`, shareID).
		Scan(&k.Creator, &k.AddressID, &k.Key, &k.Passphrase, &k.PassphraseSig, &k.LinkID)
	return k, err
}

// AlbumIDs lists up to limit active albums of a volume after seq after.
func AlbumIDs(ctx context.Context, q Querier, volumeID string, after int64, limit int) ([]string, error) {
	return strings1(ctx, q, `SELECT l.id FROM links l JOIN albums a ON a.link_id=l.id
		WHERE l.volume_id=? AND l.state=1 AND l.seq>? ORDER BY l.seq LIMIT ?`, volumeID, after, limit)
}

// AlbumCount counts a volume's albums.
func AlbumCount(ctx context.Context, q Querier, volumeID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM albums WHERE volume_id=?`, volumeID).Scan(&n)
	return n, err
}

// NewAlbum is an album to add.
type NewAlbum struct {
	ID, VolumeID, ParentID, Name, Hash         string
	NodeKey, NodePassphrase, NodePassphraseSig string
	SignatureEmail, NodeHashKey, XAttr         any
	Type                                       int
	Locked                                     bool
	Now                                        int64
}

// AddAlbum adds an album's link and its row.
func AddAlbum(ctx context.Context, q Querier, a NewAlbum) error {
	w := ctxWrite(ctx)
	if _, err := q.ExecContext(w, `INSERT INTO links(id,volume_id,parent_id,type,state,name,name_hash,node_key,node_passphrase,node_passphrase_sig,
		signature_email,name_signature_email,node_hash_key,xattr,created,modified) VALUES(?,?,?,?,1,?,?,?,?,?,?,?,?,?,?,?)`,
		a.ID, a.VolumeID, a.ParentID, a.Type, a.Name, a.Hash, a.NodeKey, a.NodePassphrase, a.NodePassphraseSig,
		a.SignatureEmail, a.SignatureEmail, a.NodeHashKey, a.XAttr, a.Now, a.Now); err != nil {
		return err
	}
	_, err := q.ExecContext(w, `INSERT INTO albums(link_id,volume_id,locked,last_activity) VALUES(?,?,?,?)`, a.ID, a.VolumeID, a.Locked, a.Now)
	return err
}

// SetAlbumCover makes a photo an album's cover.
func SetAlbumCover(ctx context.Context, q Querier, albumID, coverID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE albums SET cover_link_id=? WHERE link_id=?`, coverID, albumID)
	return err
}

// DropAlbumCover takes a photo off as its album's cover, if it is.
func DropAlbumCover(ctx context.Context, q Querier, albumID, linkID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE albums SET cover_link_id=NULL WHERE link_id=? AND cover_link_id=?`, albumID, linkID)
	return err
}

// RenameAlbum changes an album's name.
func RenameAlbum(ctx context.Context, q Querier, id, name, hash string, nameSigEmail any) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE links SET name=?, name_hash=?, name_signature_email=? WHERE id=?`, name, hash, nameSigEmail, id)
	return err
}

// SetLinkXAttr replaces a link's extended attributes.
func SetLinkXAttr(ctx context.Context, q Querier, id, xattr string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE links SET xattr=? WHERE id=?`, xattr, id)
	return err
}

// TouchLink records that a link changed.
func TouchLink(ctx context.Context, q Querier, id string, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE links SET modified=? WHERE id=?`, now, id)
	return err
}

// LinkChildren lists a folder's draft, active and trashed children.
func LinkChildren(ctx context.Context, q Querier, volumeID, parentID string) ([]string, error) {
	return strings1(ctx, q, `SELECT id FROM links WHERE volume_id=? AND parent_id=? AND state IN (0,1,2) ORDER BY seq`, volumeID, parentID)
}

// AlbumItem is a main photo of an album: added to it, or uploaded into it
// (Child).
type AlbumItem struct {
	LinkID, RevisionID, ContentHash, Hash string
	State                                 int
	CaptureTime, Added, Seq               int64
	Child                                 bool
}

// AlbumItems lists an album's active and trashed main photos, unsorted.
// Added photos carry the album copy's hashes.
func AlbumItems(ctx context.Context, q Querier, albumID, volumeID string) ([]AlbumItem, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT l.id, COALESCE(l.active_revision_id,''), l.state, p.capture_time, ap.content_hash, ap.name_hash, ap.added, 0, l.seq
		FROM album_photos ap JOIN links l ON l.id=ap.link_id JOIN photos p ON p.link_id=l.id
		WHERE ap.album_id=? AND p.main_link_id IS NULL AND l.state IN (1,2)
		UNION ALL
		SELECT l.id, COALESCE(l.active_revision_id,''), l.state, p.capture_time, p.content_hash, COALESCE(l.name_hash,''), l.created, 1, l.seq
		FROM links l JOIN photos p ON p.link_id=l.id
		WHERE l.volume_id=? AND l.parent_id=? AND p.main_link_id IS NULL AND l.state IN (1,2)`, albumID, volumeID, albumID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AlbumItem{}
	for rows.Next() {
		var it AlbumItem
		var child int
		if err := rows.Scan(&it.LinkID, &it.RevisionID, &it.State, &it.CaptureTime, &it.ContentHash, &it.Hash, &it.Added, &child, &it.Seq); err != nil {
			return nil, err
		}
		it.Child = child == 1
		out = append(out, it)
	}
	return out, rows.Err()
}

// AlbumPhotoAdd is a photo added to an album, with its name and passphrase
// encrypted to the album's key.
type AlbumPhotoAdd struct {
	AlbumID, LinkID, Name, Hash, ContentHash, Passphrase string
	PassphraseSig, SigEmail, NameSigEmail                sql.NullString
	Now                                                  int64
}

// AddToAlbum adds a photo to an album.
func AddToAlbum(ctx context.Context, q Querier, a AlbumPhotoAdd) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO album_photos(album_id,link_id,name,name_hash,content_hash,node_passphrase,node_passphrase_sig,
		signature_email,name_signature_email,added) VALUES(?,?,?,?,?,?,?,?,?,?)`, a.AlbumID, a.LinkID, a.Name, a.Hash, a.ContentHash,
		a.Passphrase, a.PassphraseSig, a.SigEmail, a.NameSigEmail, a.Now)
	return err
}

// NonAlbumNameHolder is a live link other than an album, and other than
// exceptID, that holds a name hash in a folder; or ErrNotFound.
func NonAlbumNameHolder(ctx context.Context, q Querier, volumeID, parentID, hash, exceptID string, albumType int) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT id FROM links WHERE volume_id=? AND parent_id=? AND name_hash=? AND state IN (0,1) AND id<>? AND type<>? LIMIT 1`,
		volumeID, parentID, hash, exceptID, albumType).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return id, err
}

// AlbumCopyByHash is the photo added to an album under a name hash, and its
// content hash there; or ErrNotFound.
func AlbumCopyByHash(ctx context.Context, q Querier, albumID, hash string) (linkID, contentHash string, err error) {
	err = q.QueryRowContext(ctx, `SELECT link_id, content_hash FROM album_photos WHERE album_id=? AND name_hash=? LIMIT 1`, albumID, hash).
		Scan(&linkID, &contentHash)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return linkID, contentHash, err
}

// SharedAlbumAnchor is the membership order of a user's first membership of
// a share of a link, or ErrNotFound.
func SharedAlbumAnchor(ctx context.Context, q Querier, userID, linkID string) (int64, error) {
	var seq int64
	err := q.QueryRowContext(ctx, `SELECT m.rowid FROM members m JOIN shares sh ON sh.id=m.share_id
		WHERE m.user_id=? AND sh.link_id=? ORDER BY m.rowid LIMIT 1`, userID, linkID).Scan(&seq)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return seq, err
}

// AlbumRef names an album in a volume.
type AlbumRef struct{ VolumeID, LinkID string }

// SharedAlbums lists up to limit active albums of other people's active
// volumes that a user is a member of, in membership order after after.
func SharedAlbums(ctx context.Context, q Querier, userID string, after int64, limit int) ([]AlbumRef, error) {
	rows, err := q.QueryContext(ctx, `SELECT l.volume_id, l.id, MIN(m.rowid) FROM members m
		JOIN shares sh ON sh.id=m.share_id
		JOIN links l ON l.id=sh.link_id AND l.volume_id=sh.volume_id
		JOIN albums al ON al.link_id=l.id
		JOIN volumes v ON v.id=l.volume_id
		WHERE m.user_id=? AND v.user_id<>? AND v.state=1 AND l.state=1
		GROUP BY l.volume_id, l.id HAVING MIN(m.rowid)>? ORDER BY MIN(m.rowid) LIMIT ?`,
		userID, userID, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AlbumRef{}
	for rows.Next() {
		var r AlbumRef
		var seq int64
		if err := rows.Scan(&r.VolumeID, &r.LinkID, &seq); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
