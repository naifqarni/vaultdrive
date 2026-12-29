package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestDocComments(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	if ids, err := DocThreadIDs(ctx, q, "v1", "d1"); err != nil || len(ids) != 0 {
		t.Fatalf("none yet: %v %v", ids, err)
	}
	for _, th := range []*DocThread{{ID: "t1", Mark: "m1", Type: 1, State: 1, Created: 5, Modified: 5},
		{ID: "t2", Mark: "m2", Type: 2, State: 1, Created: 5, Modified: 5}} {
		if err := AddDocThread(ctx, q, "v1", "d1", th); err != nil {
			t.Fatal(err)
		}
	}
	if err := AddDocThread(ctx, q, "v1", "d2", &DocThread{ID: "t3", Mark: "m", Type: 1, State: 1}); err != nil {
		t.Fatal(err)
	}
	if ids, err := DocThreadIDs(ctx, q, "v1", "d1"); err != nil || len(ids) != 2 || ids[0] != "t1" || ids[1] != "t2" {
		t.Fatalf("threads in order of creation: %v %v", ids, err)
	}
	if th, err := GetDocThread(ctx, q, "v1", "d1", "t2"); err != nil || th.Mark != "m2" || th.Type != 2 || th.Created != 5 {
		t.Fatalf("thread: %+v %v", th, err)
	}
	if _, err := GetDocThread(ctx, q, "v1", "d1", "t3"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another document's thread: %v", err)
	}
	if _, err := FirstDocComment(ctx, q, "t1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no comment yet: %v", err)
	}

	add := func(th, id, parent, user, session string, at int64) {
		t.Helper()
		c := &DocComment{ID: id, ParentID: sql.NullString{String: parent, Valid: parent != ""}, Email: sql.NullString{String: "a@x.test", Valid: user != ""},
			UserID: sql.NullString{String: user, Valid: user != ""}, Session: sql.NullString{String: session, Valid: session != ""},
			Type: 1, Content: "c-" + id, Created: at, Modified: at}
		if err := AddDocComment(ctx, q, th, c); err != nil {
			t.Fatal(err)
		}
	}
	add("t1", "c1", "", "u1", "", 10)
	add("t1", "c2", "c1", "", "sess", 10)
	add("t1", "c3", "c1", "u2", "", 12)
	add("t3", "c9", "", "u1", "", 13)
	if th, _ := GetDocThread(ctx, q, "v1", "d1", "t1"); th.Modified != 12 {
		t.Fatalf("adding marks the thread changed: %d", th.Modified)
	}
	list, err := DocComments(ctx, q, "t1")
	if err != nil || len(list) != 3 || list[0].ID != "c1" || list[1].ID != "c2" || list[2].ID != "c3" {
		t.Fatalf("comments in order: %v %v", list, err)
	}
	if c := list[1]; c.UserID.Valid || c.Email.Valid || c.Session.String != "sess" || c.ParentID.String != "c1" || c.Content != "c-c2" {
		t.Fatalf("visitor's comment: %+v", c)
	}
	if c, err := FirstDocComment(ctx, q, "t1"); err != nil || c.ID != "c1" || c.UserID.String != "u1" {
		t.Fatalf("first: %+v %v", c, err)
	}
	if _, err := GetDocComment(ctx, q, "t2", "c1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("comment through another thread: %v", err)
	}
	if err := EditDocComment(ctx, q, "t1", "c3", "new", 20); err != nil {
		t.Fatal(err)
	}
	if c, _ := GetDocComment(ctx, q, "t1", "c3"); c.Content != "new" || c.Modified != 20 || c.Created != 12 {
		t.Fatalf("edited: %+v", c)
	}
	if th, _ := GetDocThread(ctx, q, "v1", "d1", "t1"); th.Modified != 20 {
		t.Fatalf("editing marks the thread changed: %d", th.Modified)
	}
	if err := EditDocComment(ctx, q, "t3", "c3", "x", 21); !errors.Is(err, ErrNotFound) {
		t.Fatalf("edit through another thread: %v", err)
	}
	if err := DeleteDocComment(ctx, q, "t3", "c1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete through another thread: %v", err)
	}
	if c, _ := GetDocComment(ctx, q, "t1", "c2"); c.ParentID.String != "c1" {
		t.Fatalf("a wrong-thread delete changed replies: %+v", c)
	}
	if err := DeleteDocComment(ctx, q, "t1", "c1"); err != nil {
		t.Fatal(err)
	}
	if _, err := GetDocComment(ctx, q, "t1", "c1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted: %v", err)
	}
	for _, id := range []string{"c2", "c3"} {
		if c, err := GetDocComment(ctx, q, "t1", id); err != nil || c.ParentID.Valid {
			t.Fatalf("reply %s stays, as a reply to nothing: %+v %v", id, c, err)
		}
	}
	if err := SetDocThreadState(ctx, q, "t2", 4, 30); err != nil {
		t.Fatal(err)
	}
	if th, _ := GetDocThread(ctx, q, "v1", "d1", "t2"); th.State != 4 || th.Modified != 30 {
		t.Fatalf("state: %+v", th)
	}
	if err := SetDocThreadState(ctx, q, "nope", 4, 30); !errors.Is(err, ErrNotFound) {
		t.Fatalf("state of a missing thread: %v", err)
	}
	if err := DeleteDocThread(ctx, q, "t1"); err != nil {
		t.Fatal(err)
	}
	if list, err := DocComments(ctx, q, "t1"); err != nil || len(list) != 0 {
		t.Fatalf("a thread's comments go with it: %v %v", list, err)
	}
	if list, err := DocComments(ctx, q, "t3"); err != nil || len(list) != 1 {
		t.Fatalf("another thread untouched: %v %v", list, err)
	}
}
