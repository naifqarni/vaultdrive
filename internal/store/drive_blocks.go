package store

import (
	"context"
	"database/sql"
	"errors"
)

// Drive blocks: the encrypted pieces of a file revision and its thumbnails.
// The server signs the storage tokens that name a block (files.go); a block
// is only written while its revision is a draft.

// ShareVolume is the volume of a share, or ErrNotFound.
func ShareVolume(ctx context.Context, q Querier, shareID string) (string, error) {
	var v string
	err := q.QueryRowContext(ctx, `SELECT volume_id FROM shares WHERE id=?`, shareID).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return v, err
}

// DraftBlock is a block announced for upload.
type DraftBlock struct {
	RevisionID, VolumeID string
	Kind, Index          int
	EncSignature, Email  sql.NullString
	Verifier             any
}

// AnnounceBlock adds a block that is to be uploaded, and returns its id.
// A block announced before at the same kind and index is detached, so the
// clean-up removes whatever had arrived for it.
func AnnounceBlock(ctx context.Context, q Querier, b DraftBlock) (string, error) {
	w := ctxWrite(ctx)
	if _, err := q.ExecContext(w, DetachBlocksSQL+`revision_id=? AND kind=? AND idx=?`, b.RevisionID, b.Kind, b.Index); err != nil {
		return "", err
	}
	id := NewID()
	_, err := q.ExecContext(w, `INSERT INTO blocks(id,revision_id,volume_id,kind,idx,enc_signature,signature_email,verifier) VALUES(?,?,?,?,?,?,?,?)`,
		id, b.RevisionID, b.VolumeID, b.Kind, b.Index, b.EncSignature, b.Email, b.Verifier)
	return id, err
}

// UploadedBlock is a block whose data came with the request that made it.
type UploadedBlock struct {
	ID, RevisionID, VolumeID, Hash string
	Kind, Index                    int
	Size                           int64
	EncSignature, Email            sql.NullString
}

// AddUploadedBlock adds a block whose data is already stored.
func AddUploadedBlock(ctx context.Context, q Querier, b UploadedBlock) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO blocks(id,revision_id,volume_id,kind,idx,hash,size,enc_signature,signature_email,uploaded) VALUES(?,?,?,?,?,?,?,?,?,1)`,
		b.ID, b.RevisionID, b.VolumeID, b.Kind, b.Index, b.Hash, b.Size, b.EncSignature, b.Email)
	return err
}

// BlockTarget is what an upload needs to know about the block it fills.
type BlockTarget struct {
	VolumeID, RevisionID string
	Kind                 int
	Uploaded             bool
	Verifier             sql.NullString
	Size                 int64  // of the data that already arrived
	Hash                 string // of the data that already arrived
}

// BlockForUpload returns the block a storage token names, or ErrNotFound
// when it is gone or detached from its revision.
func BlockForUpload(ctx context.Context, q Querier, id string) (BlockTarget, error) {
	var t BlockTarget
	var uploaded int
	err := q.QueryRowContext(ctx, `SELECT volume_id, revision_id, kind, uploaded, verifier, COALESCE(size,0), COALESCE(hash,'') FROM blocks WHERE id=?`, id).
		Scan(&t.VolumeID, &t.RevisionID, &t.Kind, &uploaded, &t.Verifier, &t.Size, &t.Hash)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && t.RevisionID == "") {
		return t, ErrNotFound
	}
	t.Uploaded = uploaded == 1
	return t, err
}

// RevisionState is a revision's state, or ErrNotFound.
func RevisionState(ctx context.Context, q Querier, id string) (int, error) {
	var st int
	err := q.QueryRowContext(ctx, `SELECT state FROM revisions WHERE id=?`, id).Scan(&st)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return st, err
}

// RevisionContentKey is the content key packet of a revision's file.
func RevisionContentKey(ctx context.Context, q Querier, revisionID string) (string, error) {
	var ckp string
	err := q.QueryRowContext(ctx, `SELECT l.content_key_packet FROM links l JOIN revisions r ON r.link_id=l.id WHERE r.id=?`, revisionID).Scan(&ckp)
	return ckp, err
}

// AttachBlockData records that a draft block's data arrived under key. It
// returns the key of the data it replaced, and whether there was any; it
// reports ErrNotFound when the block is no longer on a draft of revisionID.
// Run it in a transaction holding the revision's lock.
func AttachBlockData(ctx context.Context, q Querier, revisionID, id, key string, size int64, hash string) (old string, had bool, err error) {
	var up int
	err = q.QueryRowContext(ctx, `SELECT b.storage_key, b.uploaded FROM blocks b JOIN revisions r ON r.id=b.revision_id
		WHERE b.id=? AND r.id=? AND r.state=0`, id, revisionID).Scan(&old, &up)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, ErrNotFound
	}
	if err != nil {
		return "", false, err
	}
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE blocks SET uploaded=1, size=?, hash=?, storage_key=? WHERE id=? AND revision_id=?`,
		size, hash, key, id, revisionID)
	if err := affected(res, err); err != nil {
		return "", false, err
	}
	return old, up == 1 || old != "", nil
}

// BlockStorageKey is where a block's data is stored, or ErrNotFound.
func BlockStorageKey(ctx context.Context, q Querier, id string) (string, error) {
	var key string
	err := q.QueryRowContext(ctx, `SELECT storage_key FROM blocks WHERE id=?`, id).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return key, err
}

// ThumbnailLink returns the file of an uploaded thumbnail in a volume, or
// ErrNotFound.
func ThumbnailLink(ctx context.Context, q Querier, volumeID, id string) (string, error) {
	var linkID string
	err := q.QueryRowContext(ctx, `SELECT r.link_id FROM blocks b JOIN revisions r ON r.id=b.revision_id
		WHERE b.id=? AND b.volume_id=? AND b.kind=1 AND b.uploaded=1 AND b.revision_id<>''`, id, volumeID).Scan(&linkID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return linkID, err
}

// DetachLostBlocks takes off their revision the blocks of revisions that
// disappeared without detaching them, so the clean-up removes their data.
// It reads every block.
func DetachLostBlocks(ctx context.Context, q Querier) error {
	_, err := q.ExecContext(ctxWrite(ctx), DetachBlocksSQL+`revision_id<>''
		AND NOT EXISTS (SELECT 1 FROM revisions r WHERE r.id=blocks.revision_id)`)
	return err
}
