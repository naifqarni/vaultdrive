package server

import (
	"strings"
)

// Batch loading of links (docs/performance.md, "Where the time goes now").
//
// A folder listing asks for up to maxBatch links at once, and rendering one
// link reads the link, its share, the share's public URL, the sizes of its
// revisions, its active revision and that revision's thumbnails: about eight
// queries a link. linkBatch reads each of those tables once for the whole
// batch, and linkJSONFrom renders from it with the same output as linkJSON.

type linkBatch struct {
	links     map[string]*link
	shareOf   map[string]string // link ID -> the share rooted at it (lowest type first)
	urlOf     map[string]string // share ID -> one of its public URL IDs
	totalSize map[string]int64  // link ID -> size of its active and obsolete revisions
	revisions map[string]*revision
	thumbs    map[string][]J // revision ID -> uploaded thumbnails
}

// placeholders returns "?,?,...?" for n values.
func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func anys(ids []string) []any {
	out := make([]any, len(ids))
	for i, id := range ids {
		out[i] = id
	}
	return out
}

// loadLinkBatch reads the given links of a volume and what rendering them
// needs. Links that do not exist in the volume are absent from links.
func loadLinkBatch(q querier, volumeID string, ids []string) (*linkBatch, error) {
	b := &linkBatch{links: map[string]*link{}, shareOf: map[string]string{}, urlOf: map[string]string{},
		totalSize: map[string]int64{}, revisions: map[string]*revision{}, thumbs: map[string][]J{}}
	if len(ids) == 0 {
		return b, nil
	}
	in := placeholders(len(ids))
	args := append([]any{volumeID}, anys(ids)...)

	rows, err := q.Query(`SELECT `+linkCols+` FROM links WHERE volume_id=? AND id IN (`+in+`)`, args...)
	if err != nil {
		return nil, err
	}
	var revIDs, fileIDs []string
	for rows.Next() {
		l, err := scanLink(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		b.links[l.ID] = l
		if l.Type != linkFolder {
			fileIDs = append(fileIDs, l.ID)
			if l.ActiveRevisionID.Valid {
				revIDs = append(revIDs, l.ActiveRevisionID.String)
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// The share rooted at each link: the one with the lowest type, as
	// linkJSON picks it.
	rows, err = q.Query(`SELECT link_id, id FROM shares WHERE volume_id=? AND link_id IN (`+in+`) ORDER BY link_id, type DESC`, args...)
	if err != nil {
		return nil, err
	}
	var shareIDs []string
	for rows.Next() {
		var linkID, shareID string
		if err := rows.Scan(&linkID, &shareID); err != nil {
			rows.Close()
			return nil, err
		}
		b.shareOf[linkID] = shareID // the last row per link has the lowest type
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, id := range b.shareOf {
		shareIDs = append(shareIDs, id)
	}
	if len(shareIDs) > 0 {
		rows, err = q.Query(`SELECT share_id, id FROM share_urls WHERE share_id IN (`+placeholders(len(shareIDs))+`)`, anys(shareIDs)...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var shareID, urlID string
			if err := rows.Scan(&shareID, &urlID); err != nil {
				rows.Close()
				return nil, err
			}
			if _, ok := b.urlOf[shareID]; !ok {
				b.urlOf[shareID] = urlID
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}

	if len(fileIDs) > 0 {
		rows, err = q.Query(`SELECT link_id, COALESCE(SUM(size),0) FROM revisions WHERE link_id IN (`+placeholders(len(fileIDs))+`) AND state IN (1,2) GROUP BY link_id`, anys(fileIDs)...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var linkID string
			var total int64
			if err := rows.Scan(&linkID, &total); err != nil {
				rows.Close()
				return nil, err
			}
			b.totalSize[linkID] = total
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}

	if len(revIDs) > 0 {
		rin := placeholders(len(revIDs))
		rows, err = q.Query(`SELECT `+revCols+` FROM revisions WHERE id IN (`+rin+`)`, anys(revIDs)...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			v, err := scanRevision(rows)
			if err != nil {
				rows.Close()
				return nil, err
			}
			b.revisions[v.ID] = v
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		rows, err = q.Query(`SELECT revision_id, id, idx, hash, size FROM blocks WHERE revision_id IN (`+rin+`) AND kind=1 AND uploaded=1 ORDER BY revision_id, idx`, anys(revIDs)...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var revID, id, hash string
			var typ int
			var size int64
			if err := rows.Scan(&revID, &id, &typ, &hash, &size); err != nil {
				rows.Close()
				return nil, err
			}
			b.thumbs[revID] = append(b.thumbs[revID], J{"ThumbnailID": id, "Type": typ, "Hash": hash, "EncryptedSize": size})
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return b, nil
}
