package store

import (
	"context"
	"database/sql"
	"errors"
)

// Comment threads of a Docs document (doc_threads) and their comments
// (doc_comments). Content is encrypted by the client. Who may read, write,
// edit or delete them is the server's (docs_comments.go); these are the rows.

// DocThread is one row of doc_threads.
type DocThread struct {
	ID, Mark          string
	Type, State       int
	Created, Modified int64
}

// DocComment is one row of doc_comments. UserID is the author's account,
// Session the public-link visitor session that wrote it.
type DocComment struct {
	ID                string
	ParentID, Email   sql.NullString
	UserID, Session   sql.NullString
	Type              int
	Content           string
	Created, Modified int64
}

const docCommentSelect = `SELECT id, parent_id, author_email, author_user_id, author_url_id, type, content, created, modified FROM doc_comments`

func scanDocComment(r interface{ Scan(...any) error }) (*DocComment, error) {
	c := &DocComment{}
	err := r.Scan(&c.ID, &c.ParentID, &c.Email, &c.UserID, &c.Session, &c.Type, &c.Content, &c.Created, &c.Modified)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return c, err
}

// AddDocThread stores thread t on item linkID of volume volumeID.
func AddDocThread(ctx context.Context, q Querier, volumeID, linkID string, t *DocThread) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO doc_threads(id,volume_id,link_id,mark,type,state,created,modified) VALUES(?,?,?,?,?,?,?,?)`,
		t.ID, volumeID, linkID, t.Mark, t.Type, t.State, t.Created, t.Modified)
	return err
}

// GetDocThread is thread id of item linkID of volume volumeID, or
// ErrNotFound.
func GetDocThread(ctx context.Context, q Querier, volumeID, linkID, id string) (*DocThread, error) {
	t := &DocThread{ID: id}
	err := q.QueryRowContext(ctx, `SELECT mark, type, state, created, modified FROM doc_threads WHERE id=? AND volume_id=? AND link_id=?`,
		id, volumeID, linkID).Scan(&t.Mark, &t.Type, &t.State, &t.Created, &t.Modified)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return t, err
}

// DocThreadIDs lists the threads of item linkID of volume volumeID, oldest
// first.
func DocThreadIDs(ctx context.Context, q Querier, volumeID, linkID string) ([]string, error) {
	return strings1(ctx, q, `SELECT id FROM doc_threads WHERE volume_id=? AND link_id=? ORDER BY created, rowid`, volumeID, linkID)
}

// SetDocThreadState sets the state of thread id at now.
func SetDocThreadState(ctx context.Context, q Querier, id string, state int, now int64) error {
	return affected(q.ExecContext(ctxWrite(ctx), `UPDATE doc_threads SET state=?, modified=? WHERE id=?`, state, now, id))
}

// TouchDocThread marks thread id changed at now.
func TouchDocThread(ctx context.Context, q Querier, id string, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE doc_threads SET modified=? WHERE id=?`, now, id)
	return err
}

// DeleteDocThread deletes thread id and, by its foreign key, its comments.
func DeleteDocThread(ctx context.Context, q Querier, id string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM doc_threads WHERE id=?`, id)
	return err
}

// AddDocComment stores comment c in thread threadID and marks the thread
// changed at c.Modified.
func AddDocComment(ctx context.Context, q Querier, threadID string, c *DocComment) error {
	ctx = ctxWrite(ctx)
	if _, err := q.ExecContext(ctx, `INSERT INTO doc_comments(id,thread_id,parent_id,type,content,author_email,author_user_id,author_url_id,created,modified)
		VALUES(?,?,?,?,?,?,?,?,?,?)`, c.ID, threadID, c.ParentID, c.Type, c.Content, c.Email, c.UserID, c.Session, c.Created, c.Modified); err != nil {
		return err
	}
	return TouchDocThread(ctx, q, threadID, c.Modified)
}

// GetDocComment is comment id of thread threadID, or ErrNotFound.
func GetDocComment(ctx context.Context, q Querier, threadID, id string) (*DocComment, error) {
	return scanDocComment(q.QueryRowContext(ctx, docCommentSelect+` WHERE thread_id=? AND id=?`, threadID, id))
}

// FirstDocComment is the first comment of thread threadID, or ErrNotFound.
func FirstDocComment(ctx context.Context, q Querier, threadID string) (*DocComment, error) {
	return scanDocComment(q.QueryRowContext(ctx, docCommentSelect+` WHERE thread_id=? ORDER BY created, rowid LIMIT 1`, threadID))
}

// DocComments lists the comments of thread threadID, oldest first.
func DocComments(ctx context.Context, q Querier, threadID string) ([]*DocComment, error) {
	rows, err := q.QueryContext(ctx, docCommentSelect+` WHERE thread_id=? ORDER BY created, rowid`, threadID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*DocComment{}
	for rows.Next() {
		c, err := scanDocComment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// EditDocComment sets the content of comment id of thread threadID at now,
// and marks the thread changed.
func EditDocComment(ctx context.Context, q Querier, threadID, id, content string, now int64) error {
	ctx = ctxWrite(ctx)
	if err := affected(q.ExecContext(ctx, `UPDATE doc_comments SET content=?, modified=? WHERE thread_id=? AND id=?`, content, now, threadID, id)); err != nil {
		return err
	}
	return TouchDocThread(ctx, q, threadID, now)
}

// DeleteDocComment deletes comment id of thread threadID; its replies stay,
// as replies to nothing.
func DeleteDocComment(ctx context.Context, q Querier, threadID, id string) error {
	ctx = ctxWrite(ctx)
	if _, err := q.ExecContext(ctx, `UPDATE doc_comments SET parent_id=NULL WHERE thread_id=? AND parent_id=?`, threadID, id); err != nil {
		return err
	}
	return affected(q.ExecContext(ctx, `DELETE FROM doc_comments WHERE thread_id=? AND id=?`, threadID, id))
}
