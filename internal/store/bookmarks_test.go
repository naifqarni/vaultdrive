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
