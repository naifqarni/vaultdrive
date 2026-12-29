package store

import (
	"context"
	"database/sql"
	"errors"
)

// Favorites: items a user starred on the Files page.

// Favorite is one starred item, with its link's state (not valid when the
// link is gone).
type Favorite struct {
	VolumeID, LinkID string
	Created          int64
	LinkState        sql.NullInt64
}

// ErrLimit is a list that is full.
var ErrLimit = errors.New("store: limit reached")

// Favorites lists a user's stars, newest first.
func Favorites(ctx context.Context, q Querier, userID string) ([]Favorite, error) {
	rows, err := q.QueryContext(ctx, `SELECT f.volume_id, f.link_id, f.created, l.state FROM favorites f
		LEFT JOIN links l ON l.volume_id=f.volume_id AND l.id=f.link_id
		WHERE f.user_id=? ORDER BY f.created DESC, f.link_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Favorite{}
	for rows.Next() {
		var f Favorite
		if err := rows.Scan(&f.VolumeID, &f.LinkID, &f.Created, &f.LinkState); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// AddFavorite stars an item for a user. Starring it again changes nothing;
// a new star past limit returns ErrLimit.
func AddFavorite(ctx context.Context, q Querier, userID, volumeID, linkID string, now int64, limit int) error {
	ctx = ctxWrite(ctx)
	res, err := q.ExecContext(ctx, `INSERT INTO favorites(user_id,volume_id,link_id,created)
		SELECT ?,?,?,? WHERE (SELECT COUNT(*) FROM favorites WHERE user_id=?) < ?
		ON CONFLICT(user_id,volume_id,link_id) DO NOTHING`, userID, volumeID, linkID, now, userID, limit)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n > 0 {
		return err
	}
	var starred int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM favorites WHERE user_id=? AND volume_id=? AND link_id=?`,
		userID, volumeID, linkID).Scan(&starred); err != nil {
		return err
	}
	if starred == 0 {
		return ErrLimit
	}
	return nil
}

// RemoveFavorite unstars an item, or returns ErrNotFound.
func RemoveFavorite(ctx context.Context, q Querier, userID, volumeID, linkID string) error {
	res, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM favorites WHERE user_id=? AND volume_id=? AND link_id=?`, userID, volumeID, linkID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrNotFound
	}
	return nil
}
