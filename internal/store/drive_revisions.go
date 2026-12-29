package store

import (
	"context"
	"database/sql"
	"errors"
)

// Drive file revisions: a file's versions, the draft an upload fills, and
// committing or restoring one. The server checks who may do it (files.go);
// every revision here is named with its file, or found from one.

// Revision is one row of revisions.
type Revision struct {
	ID, LinkID                   string
	State                        int
	ManifestSig, XAttr, SigEmail sql.NullString
	Size                         int64
	ChecksumVerified             bool
	ClientUID                    sql.NullString
	Created                      int64
}

// RevisionCols are the columns ScanRevision reads.
const RevisionCols = `id, link_id, state, manifest_sig, xattr, signature_email, size, checksum_verified, client_uid, created`

// ScanRevision reads a row of RevisionCols.
func ScanRevision(r interface{ Scan(...any) error }) (*Revision, error) {
	v := &Revision{}
	err := r.Scan(&v.ID, &v.LinkID, &v.State, &v.ManifestSig, &v.XAttr, &v.SigEmail, &v.Size, &v.ChecksumVerified, &v.ClientUID, &v.Created)
	return v, err
}

// DetachBlocksSQL takes blocks off their revision, so that the clean-up
// removes their data: append the condition naming the blocks. blocks has
// UNIQUE(revision_id, kind, idx), so idx becomes -rowid, unique to the row
// and never a real index (those start at 1 and thumbnail types at 0):
// detaching two blocks with the same kind and index, in one statement or
// while an earlier detached block still waits for removal, must not
// collide.
const DetachBlocksSQL = `UPDATE blocks SET revision_id='', idx=-rowid WHERE `

// GetRevision returns a revision of a file, or ErrNotFound.
func GetRevision(ctx context.Context, q Querier, linkID, id string) (*Revision, error) {
	v, err := ScanRevision(q.QueryRowContext(ctx, `SELECT `+RevisionCols+` FROM revisions WHERE link_id=? AND id=?`, linkID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return v, err
}

// Revisions lists a file's active and older revisions: the active one
// first, then the newest first.
func Revisions(ctx context.Context, q Querier, linkID string) ([]*Revision, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+RevisionCols+` FROM revisions WHERE link_id=? AND state IN (1,2)
		ORDER BY CASE WHEN state=1 THEN 0 ELSE 1 END, created DESC, rowid DESC`, linkID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Revision{}
	for rows.Next() {
		v, err := ScanRevision(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// Thumbnail is an uploaded thumbnail of a revision.
type Thumbnail struct {
	ID, Hash string
	Type     int
	Size     int64
}

// Thumbnails lists a revision's uploaded thumbnails by type.
func Thumbnails(ctx context.Context, q Querier, revisionID string) ([]Thumbnail, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, idx, hash, size FROM blocks WHERE revision_id=? AND kind=1 AND uploaded=1 ORDER BY idx`, revisionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Thumbnail{}
	for rows.Next() {
		var t Thumbnail
		if err := rows.Scan(&t.ID, &t.Type, &t.Hash, &t.Size); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// RevisionBlock is an uploaded content block of a revision.
type RevisionBlock struct {
	ID, Hash               string
	Index                  int
	EncSignature, SigEmail sql.NullString
}

// RevisionBlocks lists up to limit uploaded content blocks of a revision
// from index from on.
func RevisionBlocks(ctx context.Context, q Querier, revisionID string, from, limit int) ([]RevisionBlock, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, idx, hash, enc_signature, signature_email FROM blocks
		WHERE revision_id=? AND kind=0 AND uploaded=1 AND idx>=? ORDER BY idx LIMIT ?`, revisionID, from, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RevisionBlock{}
	for rows.Next() {
		var b RevisionBlock
		if err := rows.Scan(&b.ID, &b.Index, &b.Hash, &b.EncSignature, &b.SigEmail); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// NewDraftFile is a file being uploaded: a draft link with one draft
// revision. The signature address signs both the passphrase and the name.
type NewDraftFile struct {
	LinkID, RevisionID, VolumeID, ParentID, Name, Hash string
	NodeKey, NodePass, NodePassSig, MIME               string
	ContentKeyPacket                                   string
	SigAddress, ContentKeySig, ClientUID               sql.NullString
	Now                                                int64
}

// AddDraftFile adds a draft file and its draft revision.
func AddDraftFile(ctx context.Context, q Querier, f NewDraftFile) error {
	w := ctxWrite(ctx)
	if _, err := q.ExecContext(w, `INSERT INTO links(id,volume_id,parent_id,type,state,name,name_hash,node_key,node_passphrase,node_passphrase_sig,
		signature_email,name_signature_email,mime,content_key_packet,content_key_packet_sig,client_uid,created,modified)
		VALUES(?,?,?,2,0,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		f.LinkID, f.VolumeID, f.ParentID, f.Name, f.Hash, f.NodeKey, f.NodePass, f.NodePassSig,
		f.SigAddress, f.SigAddress, f.MIME, f.ContentKeyPacket, f.ContentKeySig, f.ClientUID, f.Now, f.Now); err != nil {
		return err
	}
	_, err := q.ExecContext(w, `INSERT INTO revisions(id,link_id,volume_id,state,client_uid,created) VALUES(?,?,?,0,?,?)`,
		f.RevisionID, f.LinkID, f.VolumeID, f.ClientUID, f.Now)
	return err
}

// FileDraft returns a file's unfinished revision and the client that
// started it, or ErrNotFound.
func FileDraft(ctx context.Context, q Querier, linkID string) (id string, clientUID sql.NullString, err error) {
	err = q.QueryRowContext(ctx, `SELECT id, client_uid FROM revisions WHERE link_id=? AND state=0 LIMIT 1`, linkID).Scan(&id, &clientUID)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return id, clientUID, err
}

// AddDraftRevision adds an unfinished revision to a file; publicUID is the
// public-link session that started it, if any.
func AddDraftRevision(ctx context.Context, q Querier, id, linkID, volumeID string, clientUID sql.NullString, publicUID string, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO revisions(id,link_id,volume_id,state,client_uid,public_uid,created) VALUES(?,?,?,0,?,?,?)`,
		id, linkID, volumeID, clientUID, publicUID, now)
	return err
}

// DraftBlocks is what a draft revision's blocks add up to.
type DraftBlocks struct {
	Missing  int   // announced and not uploaded yet
	Content  int64 // content blocks
	MaxIndex int64 // highest content block index
	Size     int64 // bytes, thumbnails included
}

// RevisionDraftBlocks counts a draft revision's blocks.
func RevisionDraftBlocks(ctx context.Context, q Querier, revisionID string) (DraftBlocks, error) {
	var d DraftBlocks
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM blocks WHERE revision_id=? AND uploaded=0`, revisionID).Scan(&d.Missing); err != nil {
		return d, err
	}
	var n, maxIdx sql.NullInt64
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*), MAX(idx) FROM blocks WHERE revision_id=? AND kind=0`, revisionID).Scan(&n, &maxIdx); err != nil {
		return d, err
	}
	d.Content, d.MaxIndex = n.Int64, maxIdx.Int64
	err := q.QueryRowContext(ctx, `SELECT COALESCE(SUM(size),0) FROM blocks WHERE revision_id=?`, revisionID).Scan(&d.Size)
	return d, err
}

// CommittedRevision is what committing a draft records on it.
type CommittedRevision struct {
	ManifestSig      string
	XAttr, SigEmail  sql.NullString
	Size             int64
	ChecksumVerified bool
}

// CommitRevision makes a draft revision its file's active one, the active
// one before it older, and the file active.
func CommitRevision(ctx context.Context, q Querier, linkID, revisionID string, c CommittedRevision, now int64) error {
	w := ctxWrite(ctx)
	if _, err := q.ExecContext(w, `UPDATE revisions SET state=2 WHERE link_id=? AND state=1`, linkID); err != nil {
		return err
	}
	if _, err := q.ExecContext(w, `UPDATE revisions SET state=1, manifest_sig=?, xattr=?, signature_email=?, size=?, checksum_verified=?, created=? WHERE id=?`,
		c.ManifestSig, c.XAttr, c.SigEmail, c.Size, c.ChecksumVerified, now, revisionID); err != nil {
		return err
	}
	_, err := q.ExecContext(w, `UPDATE links SET state=1, active_revision_id=?, modified=? WHERE id=?`, revisionID, now, linkID)
	return err
}

// RestoreRevision makes an older revision its file's active one again.
func RestoreRevision(ctx context.Context, q Querier, linkID, revisionID string, now int64) error {
	w := ctxWrite(ctx)
	if _, err := q.ExecContext(w, `UPDATE revisions SET state=2 WHERE link_id=? AND state=1`, linkID); err != nil {
		return err
	}
	if _, err := q.ExecContext(w, `UPDATE revisions SET state=1 WHERE id=?`, revisionID); err != nil {
		return err
	}
	_, err := q.ExecContext(w, `UPDATE links SET active_revision_id=?, modified=? WHERE id=?`, revisionID, now, linkID)
	return err
}

// PublicUploadOf reports whether a public-link session started a revision,
// or created its file.
func PublicUploadOf(ctx context.Context, q Querier, revisionID, linkID, uid string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM revisions WHERE id=? AND public_uid=?)
		+ (SELECT COUNT(*) FROM public_created WHERE link_id=? AND uid=?)`, revisionID, uid, linkID, uid).Scan(&n)
	return n > 0, err
}

// DeleteRevision deletes a revision, its blocks left for the clean-up.
func DeleteRevision(ctx context.Context, q Querier, id string) error {
	w := ctxWrite(ctx)
	if _, err := q.ExecContext(w, DetachBlocksSQL+`revision_id=?`, id); err != nil {
		return err
	}
	_, err := q.ExecContext(w, `DELETE FROM revisions WHERE id=?`, id)
	return err
}
