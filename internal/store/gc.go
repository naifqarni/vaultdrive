package store

import (
	"context"
	"strings"
)

// Garbage collection of abandoned uploads: the rows the collector reads and
// deletes (internal/server/gc.go holds the schedule and the block store).

// TouchUpload records block activity on a draft revision at now. The write
// finishes even if the request that caused it is cancelled.
func TouchUpload(ctx context.Context, q Querier, revisionID string, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO upload_activity(revision_id, at) VALUES(?,?)
		ON CONFLICT(revision_id) DO UPDATE SET at=GREATEST(upload_activity.at, excluded.at)`, revisionID, now)
	return err
}

// QuietDrafts counts what DeleteQuietDrafts removed.
type QuietDrafts struct {
	Revisions, Links int
}

// DeleteQuietDrafts deletes draft revisions with neither creation nor block
// activity since cutoff, then draft links left with no revision, then the
// activity rows of revisions that are no longer drafts. Each statement
// re-checks the draft state of the row it deletes, so a revision committed
// meanwhile on another connection is left alone. The blocks of the deleted
// revisions are left for the caller to detach.
func DeleteQuietDrafts(ctx context.Context, q Querier, cutoff int64) (QuietDrafts, error) {
	var d QuietDrafts
	ctx = ctxWrite(ctx)
	res, err := q.ExecContext(ctx, `DELETE FROM revisions WHERE state=0
		AND GREATEST(created, COALESCE((SELECT at FROM upload_activity a WHERE a.revision_id=revisions.id), 0)) < ?`, cutoff)
	if err != nil {
		return d, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return d, err
	}
	d.Revisions = int(n)
	// A draft link is never listed, has no events and no shares, so it goes
	// without a trace once no revision is left on it.
	res, err = q.ExecContext(ctx, `DELETE FROM links WHERE state=0 AND created < ?
		AND NOT EXISTS (SELECT 1 FROM revisions r WHERE r.link_id=links.id)`, cutoff)
	if err != nil {
		return d, err
	}
	if n, err = res.RowsAffected(); err != nil {
		return d, err
	}
	d.Links = int(n)
	_, err = q.ExecContext(ctx, `DELETE FROM upload_activity WHERE revision_id NOT IN (SELECT id FROM revisions WHERE state=0)`)
	return d, err
}

// CountBlocks counts every block row.
func CountBlocks(ctx context.Context, q Querier) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM blocks`).Scan(&n)
	return n, err
}

// KnownBlocks reports which of the stored names a block row knows, by its ID
// or by its storage key, in one query. A name it leaves out is a stray file.
func KnownBlocks(ctx context.Context, q Querier, names []string) (map[string]bool, error) {
	known := map[string]bool{}
	if len(names) == 0 {
		return known, nil
	}
	marks := strings.TrimSuffix(strings.Repeat("?,", len(names)), ",")
	args := make([]any, 0, 2*len(names))
	for _, n := range names {
		args = append(args, n)
	}
	for _, n := range names {
		args = append(args, n)
	}
	rows, err := q.QueryContext(ctx, `SELECT id FROM blocks WHERE id IN (`+marks+`)
		UNION SELECT storage_key FROM blocks WHERE storage_key<>'' AND storage_key IN (`+marks+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		known[n] = true
	}
	return known, rows.Err()
}
