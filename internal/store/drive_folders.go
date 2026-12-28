package store

import (
	"context"
	"database/sql"
	"errors"
)

// Drive folders: listing a folder, the names taken in it, and adding,
// renaming and moving the links in it. Every read and write here names
// the volume, or a link the caller has already loaded from it.

// LinkSeq returns a link's position in its volume's listing order, or
// ErrNotFound.
func LinkSeq(ctx context.Context, q Querier, volumeID, id string) (int64, error) {
	var seq int64
	err := q.QueryRowContext(ctx, `SELECT seq FROM links WHERE volume_id=? AND id=?`, volumeID, id).Scan(&seq)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return seq, err
}

// ActiveChildren lists up to limit active children of a folder after
// position after, in order; with foldersOnly, the folders only.
func ActiveChildren(ctx context.Context, q Querier, volumeID, parentID string, after int64, foldersOnly bool, limit int) ([]string, error) {
	query := `SELECT id FROM links WHERE volume_id=? AND parent_id=? AND state=1 AND seq>?`
	if foldersOnly {
		query += ` AND type=1`
	}
	ids, err := strings1(ctx, q, query+` ORDER BY seq LIMIT ?`, volumeID, parentID, after, limit)
	if ids == nil {
		ids = []string{}
	}
	return ids, err
}

// NameHolder returns the active or draft link of a folder with a name
// hash, other than exceptID, or ErrNotFound.
func NameHolder(ctx context.Context, q Querier, volumeID, parentID, hash, exceptID string) (*Link, error) {
	l, err := ScanLink(q.QueryRowContext(ctx, `SELECT `+LinkCols+` FROM links
		WHERE volume_id=? AND parent_id=? AND name_hash=? AND state IN (0,1) AND id<>? LIMIT 1`,
		volumeID, parentID, hash, exceptID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return l, err
}

// DraftRevision returns a link's unfinished revision, "" when it has none.
func DraftRevision(ctx context.Context, q Querier, linkID string) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT id FROM revisions WHERE link_id=? AND state=0 LIMIT 1`, linkID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// NewFolder is a folder to add.
type NewFolder struct {
	ID, VolumeID, ParentID, Name, Hash string
	NodeKey, NodePass, NodePassSig     string
	HashKey                            string
	SigEmail, XAttr                    sql.NullString
	Now                                int64
}

// AddFolder adds an active folder. The signature email signs both the
// passphrase and the name.
func AddFolder(ctx context.Context, q Querier, f NewFolder) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO links(id,volume_id,parent_id,type,state,name,name_hash,node_key,node_passphrase,node_passphrase_sig,
		signature_email,name_signature_email,node_hash_key,xattr,created,modified) VALUES(?,?,?,1,1,?,?,?,?,?,?,?,?,?,?,?)`,
		f.ID, f.VolumeID, f.ParentID, f.Name, f.Hash, f.NodeKey, f.NodePass, f.NodePassSig,
		f.SigEmail, f.SigEmail, f.HashKey, f.XAttr, f.Now, f.Now)
	return err
}

// RenameLink sets a link's name, name hash, name signer and type.
func RenameLink(ctx context.Context, q Querier, id, name string, hash, nameSigEmail, mime sql.NullString, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE links SET name=?, name_hash=?, name_signature_email=?, mime=?, modified=? WHERE id=?`,
		name, hash, nameSigEmail, mime, now, id)
	return err
}

// LinkMove is a link's new place: its parent, and its name and
// passphrase re-encrypted for it.
type LinkMove struct {
	ParentID, NodePass, NodePassSig string
	SigEmail, NameSigEmail          sql.NullString
	Name, Hash                      string
}

// MoveLink puts a link in another folder.
func MoveLink(ctx context.Context, q Querier, id string, m LinkMove, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE links SET parent_id=?, node_passphrase=?, node_passphrase_sig=?, signature_email=?, name=?,
		name_signature_email=?, name_hash=?, modified=? WHERE id=?`,
		m.ParentID, m.NodePass, m.NodePassSig, m.SigEmail, m.Name, m.NameSigEmail, m.Hash, now, id)
	return err
}

// SetPhotoContentHash sets a photo's content hash, re-keyed for its new
// parent.
func SetPhotoContentHash(ctx context.Context, q Querier, linkID, hash string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE photos SET content_hash=? WHERE link_id=?`, hash, linkID)
	return err
}

// HashUse is the link holding a name hash in a folder.
type HashUse struct {
	ID        string
	State     int
	ClientUID sql.NullString
}

// HashUser returns the active or draft link of a folder with a name hash,
// or ErrNotFound.
func HashUser(ctx context.Context, q Querier, volumeID, parentID, hash string) (HashUse, error) {
	var u HashUse
	err := q.QueryRowContext(ctx, `SELECT id, state, client_uid FROM links WHERE volume_id=? AND parent_id=? AND name_hash=? AND state IN (0,1) LIMIT 1`,
		volumeID, parentID, hash).Scan(&u.ID, &u.State, &u.ClientUID)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return u, err
}

// Descendants returns a link's ID followed by the IDs of everything below
// it in its volume.
func Descendants(ctx context.Context, q Querier, volumeID, id string) ([]string, error) {
	return strings1(ctx, q, `WITH RECURSIVE t(id) AS (SELECT ?2 UNION ALL SELECT l.id FROM links l JOIN t ON l.parent_id=t.id WHERE l.volume_id=?1)
		SELECT id FROM t`, volumeID, id)
}

// ActiveFileSize returns the size of an active link's current revision,
// 0 for a folder or a link that is not active.
func ActiveFileSize(ctx context.Context, q Querier, id string) (int64, error) {
	var n int64
	err := q.QueryRowContext(ctx, `SELECT COALESCE(SUM(r.size),0) FROM revisions r JOIN links l ON l.active_revision_id=r.id WHERE l.id=? AND l.state=1`, id).Scan(&n)
	return n, err
}
