package store

import (
	"context"
	"database/sql"
)

// TrashLink moves a link of a volume to the trash.
func TrashLink(ctx context.Context, q Querier, volumeID, id string, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE links SET state=2, trashed=?, modified=? WHERE volume_id=? AND id=?`, now, now, volumeID, id)
	return err
}

// RestoreLink takes a link of a volume out of the trash.
func RestoreLink(ctx context.Context, q Querier, volumeID, id string, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE links SET state=1, trashed=NULL, modified=? WHERE volume_id=? AND id=?`, now, volumeID, id)
	return err
}

// SortDepth is LinkDepth counted up to 1000 at most, for ordering items
// (0 for the root or a link that isn't there).
func SortDepth(ctx context.Context, q Querier, volumeID, id string) (int, error) {
	var d int
	err := q.QueryRowContext(ctx, `WITH RECURSIVE up(id, d) AS (SELECT ?2, 0 UNION ALL
		SELECT l.parent_id, up.d+1 FROM links l JOIN up ON l.id=up.id WHERE l.volume_id=?1 AND l.parent_id IS NOT NULL AND up.d<1000)
		SELECT MAX(d) FROM up`, volumeID, id).Scan(&d)
	return d, err
}

// DropLinkRevisions removes a link's revisions, leaving their blocks for
// the clean-up of orphan blocks.
func DropLinkRevisions(ctx context.Context, q Querier, linkID string) error {
	ctx = ctxWrite(ctx)
	if _, err := q.ExecContext(ctx, DetachBlocksSQL+`revision_id IN (SELECT id FROM revisions WHERE link_id=?)`, linkID); err != nil {
		return err
	}
	_, err := q.ExecContext(ctx, `DELETE FROM revisions WHERE link_id=?`, linkID)
	return err
}

// DeleteLinkRow removes a link of a volume.
func DeleteLinkRow(ctx context.Context, q Querier, volumeID, id string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM links WHERE volume_id=? AND id=?`, volumeID, id)
	return err
}

// OrphanBlock is a block whose revision is gone.
type OrphanBlock struct{ ID, StorageKey string }

// OrphanBlocks are the blocks whose revision is gone.
func OrphanBlocks(ctx context.Context, q Querier) ([]OrphanBlock, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, storage_key FROM blocks WHERE revision_id=''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OrphanBlock{}
	for rows.Next() {
		var b OrphanBlock
		if err := rows.Scan(&b.ID, &b.StorageKey); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// DeleteOrphanBlock removes an orphan block's row, once its data is gone.
func DeleteOrphanBlock(ctx context.Context, q Querier, id string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM blocks WHERE id=?`, id)
	return err
}

// CreatedInLinkSession reports whether a public link session made a link.
func CreatedInLinkSession(ctx context.Context, q Querier, linkID, uid string) (bool, error) {
	var n int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM public_created WHERE link_id=? AND uid=?`, linkID, uid).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}

// TrashItem is an item in a volume's trash.
type TrashItem struct{ ID, ParentID string }

// TrashPage is a page of a volume's trash, oldest first.
func TrashPage(ctx context.Context, q Querier, volumeID string, limit, offset int) ([]TrashItem, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, parent_id FROM links WHERE volume_id=? AND state=2 ORDER BY seq LIMIT ? OFFSET ?`, volumeID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TrashItem{}
	for rows.Next() {
		var t TrashItem
		var parent sql.NullString
		if err := rows.Scan(&t.ID, &parent); err != nil {
			return nil, err
		}
		t.ParentID = parent.String
		out = append(out, t)
	}
	return out, rows.Err()
}

// TrashedLinks are every link in a volume's trash.
func TrashedLinks(ctx context.Context, q Querier, volumeID string) ([]*Link, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+LinkCols+` FROM links WHERE volume_id=? AND state=2`, volumeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Link{}
	for rows.Next() {
		l, err := ScanLink(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// LatestVolumeEvent is a volume's newest event, 0 for none.
func LatestVolumeEvent(ctx context.Context, q Querier, volumeID string) (int64, error) {
	var id int64
	err := q.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0) FROM events WHERE volume_id=?`, volumeID).Scan(&id)
	return id, err
}

// WasInVolume reports whether an active volume is the tenant's, or one the
// account was invited to or removed from (the activity log names it).
func WasInVolume(ctx context.Context, q Querier, tenant, userID, volumeID string) (bool, error) {
	var n int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM volumes v WHERE v.id=?1 AND v.state=1
		AND (v.tenant_id=?2 OR EXISTS (SELECT 1 FROM activity a WHERE a.volume_id=?1 AND a.target_user=?3))`,
		volumeID, tenant, userID).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}
