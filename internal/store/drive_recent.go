package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Recent files: what a person opened lately and what changed lately in
// their own files, for the recent and office file lists; and whether an
// item is in the trash through a folder above it.

// RecentFile is a file with the time it was opened or changed.
type RecentFile struct {
	VolumeID, LinkID string
	Time             int64
}

func recentFiles(ctx context.Context, q Querier, query string, args []any, mimes []string, limit int) ([]RecentFile, error) {
	if len(mimes) > 0 {
		query += ` AND l.mime IN (` + inList(len(mimes)) + `)`
		args = append(args, anys(mimes)...)
	}
	args = append(args, limit)
	rows, err := q.QueryContext(ctx, query+` ORDER BY t DESC, l.id LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RecentFile{}
	for rows.Next() {
		var f RecentFile
		if err := rows.Scan(&f.VolumeID, &f.LinkID, &f.Time); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// RecentlyOpened are the active files a person opened lately, newest first,
// at most limit. With mimes, only files of those types.
func RecentlyOpened(ctx context.Context, q Querier, userID string, mimes []string, limit int) ([]RecentFile, error) {
	return recentFiles(ctx, q, `SELECT r.volume_id, r.link_id, r.access_time AS t FROM recently_accessed r
		JOIN links l ON l.volume_id=r.volume_id AND l.id=r.link_id AND l.state=1 AND l.type=2
		WHERE r.user_id=?`, []any{userID}, mimes, limit)
}

// RecentlyChanged are the active files of a volume changed lately, newest
// first, at most limit. With mimes, only files of those types.
func RecentlyChanged(ctx context.Context, q Querier, volumeID string, mimes []string, limit int) ([]RecentFile, error) {
	return recentFiles(ctx, q, `SELECT l.volume_id, l.id, l.modified AS t FROM links l
		WHERE l.volume_id=? AND l.state=1 AND l.type=2`, []any{volumeID}, mimes, limit)
}

// InTrash reports whether a link or one of the folders above it is trashed.
func InTrash(ctx context.Context, q Querier, volumeID, linkID string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `WITH RECURSIVE up(id, parent, state, d) AS (
		SELECT id, parent_id, state, 0 FROM links WHERE volume_id=?1 AND id=?2
		UNION ALL SELECT l.id, l.parent_id, l.state, up.d+1 FROM links l JOIN up ON l.id=up.parent
		WHERE l.volume_id=?1 AND up.d<1000)
		SELECT COUNT(*) FROM up WHERE state=2`, volumeID, linkID).Scan(&n)
	return n > 0, err
}

// LinkStateOf is a link's state. A missing link is an error: callers ask
// only about links they have just found.
func LinkStateOf(ctx context.Context, q Querier, volumeID, linkID string) (int, error) {
	var state int
	err := q.QueryRowContext(ctx, `SELECT state FROM links WHERE volume_id=? AND id=?`, volumeID, linkID).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("link %s: no row in volume %s", linkID, volumeID)
	}
	return state, err
}

// LiveRevision reports whether revision id is a stored, not deleted,
// revision of the file.
func LiveRevision(ctx context.Context, q Querier, volumeID, linkID, id string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM revisions WHERE id=? AND volume_id=? AND link_id=? AND state<>0`, id, volumeID, linkID).Scan(&n)
	return n == 1, err
}

// UserNames are a user's name and display name, or ErrNotFound.
func UserNames(ctx context.Context, q Querier, userID string) (name, display string, err error) {
	err = q.QueryRowContext(ctx, `SELECT name, display_name FROM users WHERE id=?`, userID).Scan(&name, &display)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return name, display, err
}
