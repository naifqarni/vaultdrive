package store

import (
	"context"
	"database/sql"
	"errors"
)

// The share-scoped routes of older Drive clients
// (internal/server/legacy.go).

// ShareURLSummary is one public URL of a share, as the legacy routes show it.
type ShareURLSummary struct {
	ID, Token         string
	Created           int64
	Expires, Accesses sql.NullInt64
}

// AnyShareURL returns one of a share's public URLs, or ErrNotFound.
func AnyShareURL(ctx context.Context, q Querier, shareID string) (ShareURLSummary, error) {
	var u ShareURLSummary
	err := q.QueryRowContext(ctx, `SELECT id, token, created, expires, num_accesses FROM share_urls WHERE share_id=? LIMIT 1`, shareID).
		Scan(&u.ID, &u.Token, &u.Created, &u.Expires, &u.Accesses)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return u, err
}

// ChildSort is a column a legacy folder listing sorts by.
type ChildSort string

// The sorts of a legacy folder listing.
const (
	ChildBySeq      ChildSort = "seq"
	ChildByCreated  ChildSort = "created"
	ChildByModified ChildSort = "modified"
	ChildByType     ChildSort = "type"
	ChildByMIME     ChildSort = "mime"
)

// ChildPage selects a page of a folder's children.
type ChildPage struct {
	All         bool // drafts and trashed ones too (states 0, 1, 2), else active ones
	FoldersOnly bool
	Sort        ChildSort // ChildBySeq for anything else
	Desc        bool
	Limit       int
	Offset      int
}

// ChildLinks lists a page of a folder's children, ties in seq order.
func ChildLinks(ctx context.Context, q Querier, volumeID, parentID string, p ChildPage) ([]*Link, error) {
	where := `volume_id=? AND parent_id=? AND state=1`
	if p.All {
		where = `volume_id=? AND parent_id=? AND state IN (0,1,2)`
	}
	if p.FoldersOnly {
		where += ` AND type=1`
	}
	order := ChildBySeq
	switch p.Sort {
	case ChildByCreated, ChildByModified, ChildByType, ChildByMIME:
		order = p.Sort
	}
	dir := "ASC"
	if p.Desc {
		dir = "DESC"
	}
	rows, err := q.QueryContext(ctx, `SELECT `+LinkCols+` FROM links WHERE `+where+` ORDER BY `+string(order)+` `+dir+`, seq `+dir+` LIMIT ? OFFSET ?`,
		volumeID, parentID, p.Limit, p.Offset)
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

// UploadedThumbnail returns the block of a revision's uploaded thumbnail
// of type typ, or ErrNotFound.
func UploadedThumbnail(ctx context.Context, q Querier, revisionID string, typ int) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT id FROM blocks WHERE revision_id=? AND kind=1 AND idx=? AND uploaded=1`, revisionID, typ).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return id, err
}

// MemberShareOn returns a share rooted at a link that userID is a member
// of, or ErrNotFound.
func MemberShareOn(ctx context.Context, q Querier, volumeID, linkID, userID string) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT s.id FROM shares s JOIN members m ON m.share_id=s.id
		WHERE s.volume_id=? AND s.link_id=? AND m.user_id=? LIMIT 1`, volumeID, linkID, userID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return id, err
}
