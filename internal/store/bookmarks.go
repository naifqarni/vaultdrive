package store

import (
	"context"
	"database/sql"
)

// Bookmarks: public links a user saved for later ("Saved for later" in the
// web app's Shared with me).

// Bookmark is one saved public link.
type Bookmark struct {
	UserID, ShareURLID      string
	EncryptedURLPassword    sql.NullString
	AddressID, AddressKeyID string
	Created, Modified       int64
}

// AddBookmark saves b, or returns ErrExists if the user saved that link
// already.
func AddBookmark(ctx context.Context, q Querier, b Bookmark) error {
	res, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO bookmarks(user_id,share_url_id,encrypted_url_password,address_id,address_key_id,created,modified)
		VALUES(?,?,?,?,?,?,?) ON CONFLICT(user_id, share_url_id) DO NOTHING`,
		b.UserID, b.ShareURLID, b.EncryptedURLPassword, b.AddressID, b.AddressKeyID, b.Created, b.Modified)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrExists
	}
	return nil
}

// DeleteBookmark removes a user's bookmark of a link, or returns
// ErrNotFound.
func DeleteBookmark(ctx context.Context, q Querier, userID, shareURLID string) error {
	res, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM bookmarks WHERE user_id=? AND share_url_id=?`, userID, shareURLID)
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

// Bookmarks lists a user's bookmarks, oldest first.
func Bookmarks(ctx context.Context, q Querier, userID string) ([]Bookmark, error) {
	rows, err := q.QueryContext(ctx, `SELECT share_url_id, encrypted_url_password, address_id, address_key_id, created, modified
		FROM bookmarks WHERE user_id=? ORDER BY created, rowid`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Bookmark{}
	for rows.Next() {
		b := Bookmark{UserID: userID}
		if err := rows.Scan(&b.ShareURLID, &b.EncryptedURLPassword, &b.AddressID, &b.AddressKeyID, &b.Created, &b.Modified); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}
