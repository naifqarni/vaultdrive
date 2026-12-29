package store

import (
	"context"
	"database/sql"
	"errors"
)

// Smaller Drive endpoints (internal/server/extras.go): what a public link's
// visitor created, removing one's own fresh items, the trash list,
// revision thumbnails, missing folder hash keys and onboarding.

// NoteVisitorCreated records that a public link's visitor session made a
// node.
func NoteVisitorCreated(ctx context.Context, q Querier, linkID, uid string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO public_created(link_id, uid) VALUES(?,?)
		ON CONFLICT(link_id) DO UPDATE SET uid=excluded.uid`, linkID, uid)
	return err
}

// VisitorCreated reports whether a visitor session made a node.
func VisitorCreated(ctx context.Context, q Querier, linkID, uid string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM public_created WHERE link_id=? AND uid=?`, linkID, uid).Scan(&n)
	return n > 0, err
}

// ForgetVisitorCreated forgets who made a node.
func ForgetVisitorCreated(ctx context.Context, q Querier, linkID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM public_created WHERE link_id=?`, linkID)
	return err
}

// RevisionsSignedByOthers counts a link's revisions signed with an address
// that is not one of userID's.
func RevisionsSignedByOthers(ctx context.Context, q Querier, linkID, userID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM revisions WHERE link_id=? AND signature_email IS NOT NULL
		AND signature_email NOT IN (SELECT email FROM addresses WHERE user_id=?)`, linkID, userID).Scan(&n)
	return n, err
}

// LiveChildCount counts a folder's children that are drafts, active or
// trashed.
func LiveChildCount(ctx context.Context, q Querier, folderID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM links WHERE parent_id=? AND state IN (0,1,2)`, folderID).Scan(&n)
	return n, err
}

// TrashedLinkIDs pages through a volume's trashed links in order.
func TrashedLinkIDs(ctx context.Context, q Querier, volumeID string, limit, offset int) ([]string, error) {
	return strings1(ctx, q, `SELECT id FROM links WHERE volume_id=? AND state=2 ORDER BY seq LIMIT ? OFFSET ?`, volumeID, limit, offset)
}

// RevisionThumbnail returns the link and the uploaded thumbnail block of
// one type of an active or obsolete revision of a volume, or ErrNotFound.
func RevisionThumbnail(ctx context.Context, q Querier, volumeID, revisionID string, typ int) (linkID, blockID string, err error) {
	err = q.QueryRowContext(ctx, `SELECT r.link_id, b.id FROM revisions r JOIN blocks b ON b.revision_id=r.id
		WHERE r.id=? AND r.volume_id=? AND r.state IN (1,2) AND b.kind=1 AND b.idx=? AND b.uploaded=1`, revisionID, volumeID, typ).Scan(&linkID, &blockID)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return linkID, blockID, err
}

// FolderWithoutHashKey is a folder with no node hash key.
type FolderWithoutHashKey struct{ LinkID, VolumeID, ShareID string }

// FoldersWithoutHashKey lists the active and trashed folders on a person's
// own volumes that have no node hash key.
func FoldersWithoutHashKey(ctx context.Context, q Querier, userID string) ([]FolderWithoutHashKey, error) {
	rows, err := q.QueryContext(ctx, `SELECT l.id, l.volume_id, v.share_id FROM links l JOIN volumes v ON v.id=l.volume_id
		WHERE v.user_id=? AND l.type=1 AND l.state IN (1,2) AND (l.node_hash_key IS NULL OR l.node_hash_key='')`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []FolderWithoutHashKey{}
	for rows.Next() {
		var f FolderWithoutHashKey
		if err := rows.Scan(&f.LinkID, &f.VolumeID, &f.ShareID); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// SetMissingHashKey gives a folder on one of userID's volumes the hash key
// it has none of; ErrNotFound when there is no such folder or it has one.
func SetMissingHashKey(ctx context.Context, q Querier, userID, volumeID, linkID, key string) error {
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE links SET node_hash_key=? WHERE id=? AND volume_id=? AND type=1
		AND (node_hash_key IS NULL OR node_hash_key='') AND volume_id IN (SELECT id FROM volumes WHERE user_id=?)`,
		key, linkID, volumeID, userID)
	return affected(res, err)
}

// Onboarding reports whether a person has invitations waiting and whether
// they have any volume yet.
func Onboarding(ctx context.Context, q Querier, userID string) (pendingInvitations, volumes int, err error) {
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM invitations WHERE invitee_user_id=?`, userID).Scan(&pendingInvitations); err != nil {
		return 0, 0, err
	}
	err = q.QueryRowContext(ctx, `SELECT COUNT(*) FROM volumes WHERE user_id=?`, userID).Scan(&volumes)
	return pendingInvitations, volumes, err
}
