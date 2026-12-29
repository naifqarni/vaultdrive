package store

import (
	"context"
	"database/sql"
)

// Copying files and folders, and photos with their related photos, into a
// volume (internal/server/misc.go, copyTree).

// CopySourceTree reads a link and every active link under it, parents
// before their children, so that a folder can be copied into itself.
func CopySourceTree(ctx context.Context, q Querier, volumeID, rootID string) ([]*Link, error) {
	rows, err := q.QueryContext(ctx, `WITH RECURSIVE t(id, depth) AS (SELECT ?2, 0 UNION ALL
		SELECT l.id, t.depth+1 FROM links l JOIN t ON l.parent_id=t.id WHERE l.volume_id=?1 AND l.state=1)
		SELECT `+LinkCols+` FROM links WHERE volume_id=?1 AND id IN (SELECT id FROM t)
		ORDER BY (SELECT depth FROM t WHERE t.id=links.id), seq`, volumeID, rootID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tree := []*Link{}
	for rows.Next() {
		l, err := ScanLink(rows)
		if err != nil {
			return nil, err
		}
		tree = append(tree, l)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return tree, nil
}

// UploadedSize is the size of a revision's uploaded blocks.
func UploadedSize(ctx context.Context, q Querier, revisionID string) (int64, error) {
	var n int64
	err := q.QueryRowContext(ctx, `SELECT COALESCE(SUM(size),0) FROM blocks WHERE revision_id=? AND uploaded=1`, revisionID).Scan(&n)
	return n, err
}

// CopiedRevision is the active revision of a copy, already committed.
// The nullable columns take nil for NULL.
type CopiedRevision struct {
	ID, LinkID, VolumeID         string
	ManifestSig, XAttr, SigEmail any
	Size                         int64
	ChecksumVerified             bool
	Created                      int64
}

// AddCopiedRevision stores a copy's revision.
func AddCopiedRevision(ctx context.Context, q Querier, r CopiedRevision) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO revisions(id,link_id,volume_id,state,manifest_sig,xattr,signature_email,size,checksum_verified,created)
		VALUES(?,?,?,1,?,?,?,?,?,?)`, r.ID, r.LinkID, r.VolumeID, r.ManifestSig, r.XAttr, r.SigEmail, r.Size, r.ChecksumVerified, r.Created)
	return err
}

// CopyBlock is an uploaded block of a revision being copied.
type CopyBlock struct {
	ID, StorageKey, Hash             string
	Kind, Index                      int
	Size                             int64
	EncSignature, SigEmail, Verifier sql.NullString
}

// UploadedBlocksForCopy lists a revision's uploaded blocks.
func UploadedBlocksForCopy(ctx context.Context, q Querier, revisionID string) ([]CopyBlock, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, storage_key, kind, idx, hash, size, enc_signature, signature_email, verifier
		FROM blocks WHERE revision_id=? AND uploaded=1`, revisionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CopyBlock{}
	for rows.Next() {
		var b CopyBlock
		if err := rows.Scan(&b.ID, &b.StorageKey, &b.Kind, &b.Index, &b.Hash, &b.Size, &b.EncSignature, &b.SigEmail, &b.Verifier); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// AddCopiedBlock stores, as uploaded, the copy id of block b in a new
// revision of a volume.
func AddCopiedBlock(ctx context.Context, q Querier, id, revisionID, volumeID string, b CopyBlock) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO blocks(id,revision_id,volume_id,kind,idx,hash,size,enc_signature,signature_email,verifier,uploaded)
		VALUES(?,?,?,?,?,?,?,?,?,?,1)`, id, revisionID, volumeID, b.Kind, b.Index, b.Hash, b.Size, b.EncSignature, b.SigEmail, b.Verifier)
	return err
}

// CopiedLink is a new, active link made by a copy. The nullable columns take
// nil for NULL.
type CopiedLink struct {
	ID, VolumeID, ParentID, Name, NodeKey, NodePass                string
	Type                                                           int
	NameHash, NodePassSig, SigEmail, NameSigEmail, HashKey         any
	XAttr, MIME, ContentKeyPacket, ContentKeySig, ActiveRevisionID any
	Created                                                        int64
}

// AddCopiedLink stores a link made by a copy.
func AddCopiedLink(ctx context.Context, q Querier, l CopiedLink) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO links(id,volume_id,parent_id,type,state,name,name_hash,node_key,node_passphrase,node_passphrase_sig,
		signature_email,name_signature_email,node_hash_key,xattr,mime,content_key_packet,content_key_packet_sig,active_revision_id,
		created,modified) VALUES(?,?,?,?,1,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		l.ID, l.VolumeID, l.ParentID, l.Type, l.Name, l.NameHash, l.NodeKey, l.NodePass, l.NodePassSig, l.SigEmail, l.NameSigEmail, l.HashKey,
		l.XAttr, l.MIME, l.ContentKeyPacket, l.ContentKeySig, l.ActiveRevisionID, l.Created, l.Created)
	return err
}

// AddCopiedPhoto records a copied file as a photo. main is the main photo's
// link ID for a related photo, nil for a main one.
func AddCopiedPhoto(ctx context.Context, q Querier, linkID, volumeID string, captureTime int64, contentHash string, main any) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO photos(link_id,volume_id,capture_time,content_hash,main_link_id) VALUES(?,?,?,?,?)`,
		linkID, volumeID, captureTime, contentHash, main)
	return err
}

// CopyPhotoTags gives a copied photo the tags of the one it was copied from,
// except one.
func CopyPhotoTags(ctx context.Context, q Querier, toLinkID, fromLinkID string, except int) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO photo_tags(link_id,tag) SELECT ?, tag FROM photo_tags WHERE link_id=? AND tag<>?`,
		toLinkID, fromLinkID, except)
	return err
}
