package server

import (
	"context"

	"github.com/naifqarni/vaultdrive/internal/store"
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

// loadLinkBatch reads the given links of a volume and what rendering them
// needs (store.LoadLinkBatch). Links that do not exist in the volume are
// absent from links.
func loadLinkBatch(q querier, volumeID string, ids []string) (*linkBatch, error) {
	sb, err := store.LoadLinkBatch(context.TODO(), q, volumeID, ids, linkFolder)
	if err != nil {
		return nil, err
	}
	b := &linkBatch{links: sb.Links, shareOf: sb.ShareOf, urlOf: sb.URLOf, totalSize: sb.TotalSize, revisions: sb.Revisions,
		thumbs: map[string][]J{}}
	for revID, ts := range sb.Thumbs {
		for _, t := range ts {
			b.thumbs[revID] = append(b.thumbs[revID], J{"ThumbnailID": t.ID, "Type": t.Type, "Hash": t.Hash, "EncryptedSize": t.Size})
		}
	}
	return b, nil
}
