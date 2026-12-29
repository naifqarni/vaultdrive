package store

import (
	"context"
	"database/sql"
	"errors"
)

// Photos volumes: photo metadata, tags, related photos and albums. The
// server checks who may see or change them (photos.go).

// VolumeKind tells a photos volume and an organization's volume apart from
// a regular one: photos is true for a photos volume, and orgID is set for
// an organization's.
func VolumeKind(ctx context.Context, q Querier, volumeID string) (photos bool, orgID string, err error) {
	var n int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM photo_volumes WHERE volume_id=?`, volumeID).Scan(&n); err != nil {
		return false, "", err
	}
	if n > 0 {
		return true, "", nil
	}
	var org sql.NullString
	err = q.QueryRowContext(ctx, `SELECT org_id FROM volumes WHERE id=?`, volumeID).Scan(&org)
	if errors.Is(err, sql.ErrNoRows) {
		return false, "", nil
	}
	return false, org.String, err
}

// UserPhotoVolume is a user's active photos volume, or ErrNotFound.
func UserPhotoVolume(ctx context.Context, q Querier, userID string) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT p.volume_id FROM photo_volumes p JOIN volumes v ON v.id=p.volume_id
		WHERE p.user_id=? AND v.state=1 AND v.locked=0 ORDER BY v.created LIMIT 1`, userID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return id, err
}

// VolumeRoot is the root folder of a volume.
func VolumeRoot(ctx context.Context, q Querier, volumeID string) (string, error) {
	var root string
	err := q.QueryRowContext(ctx, `SELECT s.link_id FROM volumes v JOIN shares s ON s.id=v.share_id WHERE v.id=?`, volumeID).Scan(&root)
	return root, err
}

// Photo is the photo metadata of a file.
type Photo struct {
	CaptureTime int64
	ContentHash string
	Main        sql.NullString // the main photo, for a related one
}

// GetPhoto returns a file's photo metadata, or ErrNotFound.
func GetPhoto(ctx context.Context, q Querier, linkID string) (*Photo, error) {
	p := &Photo{}
	err := q.QueryRowContext(ctx, `SELECT capture_time, content_hash, main_link_id FROM photos WHERE link_id=?`, linkID).
		Scan(&p.CaptureTime, &p.ContentHash, &p.Main)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return p, err
}

// SavePhoto stores a file's photo metadata. Tags replace the file's tags
// unless they are nil.
func SavePhoto(ctx context.Context, q Querier, linkID, volumeID string, p Photo, tags []int) error {
	w := ctxWrite(ctx)
	if _, err := q.ExecContext(w, `INSERT INTO photos(link_id,volume_id,capture_time,content_hash,main_link_id) VALUES(?,?,?,?,?)
		ON CONFLICT(link_id) DO UPDATE SET capture_time=excluded.capture_time, content_hash=excluded.content_hash,
		main_link_id=excluded.main_link_id`, linkID, volumeID, p.CaptureTime, p.ContentHash, p.Main); err != nil {
		return err
	}
	if tags == nil {
		return nil
	}
	if _, err := q.ExecContext(w, `DELETE FROM photo_tags WHERE link_id=?`, linkID); err != nil {
		return err
	}
	for _, t := range tags {
		if _, err := q.ExecContext(w, `INSERT INTO photo_tags(link_id,tag) VALUES(?,?) ON CONFLICT DO NOTHING`, linkID, t); err != nil {
			return err
		}
	}
	return nil
}

// TouchAlbum records activity on an album; other ids change nothing.
func TouchAlbum(ctx context.Context, q Querier, id string, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE albums SET last_activity=? WHERE link_id=?`, now, id)
	return err
}

// PhotoTags lists a photo's tags in order.
func PhotoTags(ctx context.Context, q Querier, linkID string) ([]int, error) {
	rows, err := q.QueryContext(ctx, `SELECT tag FROM photo_tags WHERE link_id=? ORDER BY tag`, linkID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []int{}
	for rows.Next() {
		var t int
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// RelatedPhotoIDs lists the active related photos of a main photo.
func RelatedPhotoIDs(ctx context.Context, q Querier, mainID string) ([]string, error) {
	return strings1(ctx, q, `SELECT l.id FROM photos p JOIN links l ON l.id=p.link_id
		WHERE p.main_link_id=? AND l.state=1 ORDER BY l.seq`, mainID)
}

// RelatedPhoto is a related photo as an album lists it.
type RelatedPhoto struct {
	LinkID, ContentHash, Hash string
	CaptureTime               int64
}

// RelatedPhotos lists the active related photos of a main photo. Inside an
// album the hashes are the album copy's, where there is one.
func RelatedPhotos(ctx context.Context, q Querier, mainID, albumID string) ([]RelatedPhoto, error) {
	rows, err := q.QueryContext(ctx, `SELECT l.id, p.capture_time, COALESCE(ap.content_hash, p.content_hash), COALESCE(ap.name_hash, l.name_hash, '')
		FROM photos p JOIN links l ON l.id=p.link_id LEFT JOIN album_photos ap ON ap.link_id=l.id AND ap.album_id=?
		WHERE p.main_link_id=? AND l.state=1 ORDER BY l.seq`, albumID, mainID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RelatedPhoto{}
	for rows.Next() {
		var r RelatedPhoto
		if err := rows.Scan(&r.LinkID, &r.CaptureTime, &r.ContentHash, &r.Hash); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Album is an album's own row.
type Album struct {
	Locked       bool
	Cover        sql.NullString
	LastActivity int64
}

// GetAlbum returns an album's row, or ErrNotFound.
func GetAlbum(ctx context.Context, q Querier, linkID string) (*Album, error) {
	a := &Album{}
	err := q.QueryRowContext(ctx, `SELECT locked, cover_link_id, last_activity FROM albums WHERE link_id=?`, linkID).
		Scan(&a.Locked, &a.Cover, &a.LastActivity)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return a, err
}

// AlbumPhotoCount counts the active main photos in an album, added to it or
// uploaded into it.
func AlbumPhotoCount(ctx context.Context, q Querier, albumID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM (
		SELECT ap.link_id FROM album_photos ap JOIN links l ON l.id=ap.link_id JOIN photos p ON p.link_id=l.id
			WHERE ap.album_id=? AND l.state=1 AND p.main_link_id IS NULL
		UNION
		SELECT l.id FROM links l JOIN photos p ON p.link_id=l.id WHERE l.parent_id=? AND l.state=1 AND p.main_link_id IS NULL) t`,
		albumID, albumID).Scan(&n)
	return n, err
}

// AddedToAlbum reports whether a photo was added to an album.
func AddedToAlbum(ctx context.Context, q Querier, albumID, linkID string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM album_photos WHERE album_id=? AND link_id=?`, albumID, linkID).Scan(&n)
	return n > 0, err
}

// AlbumShareID is the share of a shared album, or ErrNotFound.
func AlbumShareID(ctx context.Context, q Querier, volumeID, albumID string) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT id FROM shares WHERE volume_id=? AND link_id=? AND type=2`, volumeID, albumID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return id, err
}

// AlbumEntry is a photo's entry in an album it was added to.
type AlbumEntry struct {
	AlbumID, Hash, ContentHash string
	Added                      int64
}

// PhotoAlbumEntries lists the albums a photo was added to, oldest first.
func PhotoAlbumEntries(ctx context.Context, q Querier, linkID string) ([]AlbumEntry, error) {
	rows, err := q.QueryContext(ctx, `SELECT album_id, name_hash, content_hash, added FROM album_photos WHERE link_id=? ORDER BY added`, linkID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AlbumEntry{}
	for rows.Next() {
		var e AlbumEntry
		if err := rows.Scan(&e.AlbumID, &e.Hash, &e.ContentHash, &e.Added); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// LinkType is a link's type, or ErrNotFound.
func LinkType(ctx context.Context, q Querier, id string) (int, error) {
	var t int
	err := q.QueryRowContext(ctx, `SELECT type FROM links WHERE id=?`, id).Scan(&t)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return t, err
}

// AlbumPhotoCopy is a photo's name and passphrase encrypted to an album's
// key when it was added to the album.
type AlbumPhotoCopy struct {
	Name, Hash, Passphrase           string
	PassphraseSig, SigEmail, NameSig sql.NullString
}

// GetAlbumPhotoCopy returns a photo's copy in an album.
func GetAlbumPhotoCopy(ctx context.Context, q Querier, albumID, linkID string) (*AlbumPhotoCopy, error) {
	c := &AlbumPhotoCopy{}
	err := q.QueryRowContext(ctx, `SELECT name, name_hash, node_passphrase, node_passphrase_sig, signature_email, name_signature_email
		FROM album_photos WHERE album_id=? AND link_id=?`, albumID, linkID).
		Scan(&c.Name, &c.Hash, &c.Passphrase, &c.PassphraseSig, &c.SigEmail, &c.NameSig)
	return c, err
}
