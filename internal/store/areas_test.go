package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestBookmarks(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	b := Bookmark{UserID: "u1", ShareURLID: "url1", AddressID: "a1", AddressKeyID: "k1", Created: 10, Modified: 10,
		EncryptedURLPassword: sql.NullString{String: "pw", Valid: true}}
	if err := AddBookmark(ctx, q, b); err != nil {
		t.Fatal(err)
	}
	if err := AddBookmark(ctx, q, b); !errors.Is(err, ErrExists) {
		t.Fatalf("again: %v", err)
	}
	b2 := b
	b2.ShareURLID, b2.Created, b2.EncryptedURLPassword = "url2", 5, sql.NullString{}
	if err := AddBookmark(ctx, q, b2); err != nil {
		t.Fatal(err)
	}
	list, err := Bookmarks(ctx, q, "u1")
	if err != nil || len(list) != 2 || list[0] != b2 || list[1] != b {
		t.Fatalf("list: %+v %v", list, err)
	}
	if list, err := Bookmarks(ctx, q, "u2"); err != nil || len(list) != 0 {
		t.Fatalf("someone else's: %+v %v", list, err)
	}

	// A write runs to the end when the request's context is cancelled.
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if err := DeleteBookmark(gone, q, "u1", "url2"); err != nil {
		t.Fatalf("delete after cancel: %v", err)
	}
	if _, err := Bookmarks(gone, q, "u1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("a read after cancel: %v", err)
	}
	if err := DeleteBookmark(ctx, q, "u1", "url2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete again: %v", err)
	}
}

func TestFavorites(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	if _, err := q.ExecContext(ctx, `INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0)`); err != nil {
		t.Fatal(err)
	}
	if err := AddFavorite(ctx, q, "u1", "v1", "l1", 10, 2); err != nil {
		t.Fatal(err)
	}
	if err := AddFavorite(ctx, q, "u1", "v1", "l1", 11, 2); err != nil {
		t.Fatalf("again: %v", err)
	}
	if err := AddFavorite(ctx, q, "u1", "v1", "l2", 12, 2); err != nil {
		t.Fatal(err)
	}
	if err := AddFavorite(ctx, q, "u1", "v1", "l3", 13, 2); !errors.Is(err, ErrLimit) {
		t.Fatalf("past the limit: %v", err)
	}
	if err := AddFavorite(ctx, q, "u1", "v1", "l2", 14, 2); err != nil {
		t.Fatalf("again at the limit: %v", err)
	}
	list, err := Favorites(ctx, q, "u1")
	if err != nil || len(list) != 2 || list[0].LinkID != "l2" || list[1].LinkID != "l1" || list[1].Created != 10 || list[0].LinkState.Valid {
		t.Fatalf("list: %+v %v", list, err)
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if err := RemoveFavorite(gone, q, "u1", "v1", "l1"); err != nil {
		t.Fatalf("remove after cancel: %v", err)
	}
	if err := RemoveFavorite(ctx, q, "u1", "v1", "l1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("remove again: %v", err)
	}
}
