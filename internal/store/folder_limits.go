package store

import "context"

// Folder limits: how full and how deep a Drive folder is. The limits
// themselves are server policy (internal/server/limit_folders.go).

// FolderChildren counts the live and trashed items in parentID, leaving out
// exceptID (a node that is already there and is being moved or renamed).
func FolderChildren(ctx context.Context, q Querier, volumeID, parentID, exceptID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM links WHERE volume_id=? AND parent_id=? AND state IN (0,1) AND id<>?`,
		volumeID, parentID, exceptID).Scan(&n)
	return n, err
}

// LinkDepth is how many ancestors id has (0 for a share's root).
func LinkDepth(ctx context.Context, q Querier, volumeID, id string) (int, error) {
	var d int
	err := q.QueryRowContext(ctx, `WITH RECURSIVE up(id, d) AS (SELECT ?2, 0 UNION ALL
		SELECT l.parent_id, up.d+1 FROM links l JOIN up ON l.id=up.id WHERE l.volume_id=?1 AND l.parent_id IS NOT NULL)
		SELECT MAX(d) FROM up`, volumeID, id).Scan(&d)
	return d, err
}

// SubtreeHeight is how many levels of live and trashed links sit below id
// (0 for a file or an empty folder).
func SubtreeHeight(ctx context.Context, q Querier, volumeID, id string) (int, error) {
	var h int
	err := q.QueryRowContext(ctx, `WITH RECURSIVE t(id, d) AS (SELECT ?2, 0 UNION ALL
		SELECT l.id, t.d+1 FROM links l JOIN t ON l.parent_id=t.id WHERE l.volume_id=?1 AND l.state IN (0,1))
		SELECT MAX(d) FROM t`, volumeID, id).Scan(&h)
	return h, err
}
