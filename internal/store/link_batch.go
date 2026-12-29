package store

import (
	"context"
	"strings"
)

// Batch loading of links for folder listings (internal/server/linkbatch.go,
// docs/performance.md): each table a link's rendering needs is read once
// for the whole batch.

// BatchThumb is an uploaded thumbnail of a revision.
type BatchThumb struct {
	ID, Hash string
	Type     int
	Size     int64
}

// LinkBatch is what rendering a batch of links needs.
type LinkBatch struct {
	Links     map[string]*Link
	ShareOf   map[string]string // link ID -> the share rooted at it (lowest type first)
	URLOf     map[string]string // share ID -> one of its public URL IDs
	TotalSize map[string]int64  // file link ID -> size of its active and obsolete revisions
	Revisions map[string]*Revision
	Thumbs    map[string][]BatchThumb // revision ID -> uploaded thumbnails, in order
}

// inList returns "?,?,...?" for n values.
func inList(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func anys(ids []string) []any {
	out := make([]any, len(ids))
	for i, id := range ids {
		out[i] = id
	}
	return out
}

// LoadLinkBatch reads the given links of a volume and what rendering them
// needs. Links that do not exist in the volume are absent from Links. Each
// query is read in full before the next, so it runs on a one-connection
// pool. folder is the server's link type of folders.
func LoadLinkBatch(ctx context.Context, q Querier, volumeID string, ids []string, folder int) (*LinkBatch, error) {
	b := &LinkBatch{Links: map[string]*Link{}, ShareOf: map[string]string{}, URLOf: map[string]string{},
		TotalSize: map[string]int64{}, Revisions: map[string]*Revision{}, Thumbs: map[string][]BatchThumb{}}
	if len(ids) == 0 {
		return b, nil
	}
	in := inList(len(ids))
	args := append([]any{volumeID}, anys(ids)...)

	var revIDs, fileIDs []string
	err := each(ctx, q, func(r rowScanner) error {
		l, err := ScanLink(r)
		if err != nil {
			return err
		}
		b.Links[l.ID] = l
		if l.Type != folder {
			fileIDs = append(fileIDs, l.ID)
			if l.ActiveRevisionID.Valid {
				revIDs = append(revIDs, l.ActiveRevisionID.String)
			}
		}
		return nil
	}, `SELECT `+LinkCols+` FROM links WHERE volume_id=? AND id IN (`+in+`)`, args...)
	if err != nil {
		return nil, err
	}

	// The share rooted at each link: the one with the lowest type.
	err = each(ctx, q, func(r rowScanner) error {
		var linkID, shareID string
		if err := r.Scan(&linkID, &shareID); err != nil {
			return err
		}
		b.ShareOf[linkID] = shareID // the last row per link has the lowest type
		return nil
	}, `SELECT link_id, id FROM shares WHERE volume_id=? AND link_id IN (`+in+`) ORDER BY link_id, type DESC`, args...)
	if err != nil {
		return nil, err
	}
	var shareIDs []string
	for _, id := range b.ShareOf {
		shareIDs = append(shareIDs, id)
	}
	if len(shareIDs) > 0 {
		err = each(ctx, q, func(r rowScanner) error {
			var shareID, urlID string
			if err := r.Scan(&shareID, &urlID); err != nil {
				return err
			}
			if _, ok := b.URLOf[shareID]; !ok {
				b.URLOf[shareID] = urlID
			}
			return nil
		}, `SELECT share_id, id FROM share_urls WHERE share_id IN (`+inList(len(shareIDs))+`)`, anys(shareIDs)...)
		if err != nil {
			return nil, err
		}
	}

	if len(fileIDs) > 0 {
		err = each(ctx, q, func(r rowScanner) error {
			var linkID string
			var total int64
			if err := r.Scan(&linkID, &total); err != nil {
				return err
			}
			b.TotalSize[linkID] = total
			return nil
		}, `SELECT link_id, COALESCE(SUM(size),0) FROM revisions WHERE link_id IN (`+inList(len(fileIDs))+`) AND state IN (1,2) GROUP BY link_id`, anys(fileIDs)...)
		if err != nil {
			return nil, err
		}
	}

	if len(revIDs) > 0 {
		rin := inList(len(revIDs))
		err = each(ctx, q, func(r rowScanner) error {
			v, err := ScanRevision(r)
			if err != nil {
				return err
			}
			b.Revisions[v.ID] = v
			return nil
		}, `SELECT `+RevisionCols+` FROM revisions WHERE id IN (`+rin+`)`, anys(revIDs)...)
		if err != nil {
			return nil, err
		}
		err = each(ctx, q, func(r rowScanner) error {
			var revID string
			var t BatchThumb
			if err := r.Scan(&revID, &t.ID, &t.Type, &t.Hash, &t.Size); err != nil {
				return err
			}
			b.Thumbs[revID] = append(b.Thumbs[revID], t)
			return nil
		}, `SELECT revision_id, id, idx, hash, size FROM blocks WHERE revision_id IN (`+rin+`) AND kind=1 AND uploaded=1 ORDER BY revision_id, idx`, anys(revIDs)...)
		if err != nil {
			return nil, err
		}
	}
	return b, nil
}

// rowScanner is a row to scan.
type rowScanner = interface{ Scan(...any) error }

// each runs a query and calls fn for every row.
func each(ctx context.Context, q Querier, fn func(rowScanner) error, query string, args ...any) error {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := fn(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}
