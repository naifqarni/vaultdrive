package server

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Comment threads of a document. Content is encrypted by the client with the
// document's key. The Mark ties a thread to a spot in the document and is an
// opaque ID. DocumentName, which the client sends in plain text for e-mail
// notifications, is never stored: this server sends no notifications and so
// answers the IncludeDocumentName preference with false.

const (
	threadActive   = 1
	threadResolved = 2
	threadAccepted = 4
	threadRejected = 5

	commentTypeComment    = 1
	commentTypeSuggestion = 2
	maxCommentSize        = 1 << 20
)

type commentReq struct {
	Content         string
	Type            int
	AuthorEmail     *string
	ParentCommentId *string //nolint:revive // the client's field name
	DocumentName    *string
}

// author is who writes a comment: a user with one of their addresses, or an
// anonymous public-link visitor, identified by their session.
type author struct {
	userID, email, session string
}

func (c *ctx) commentAuthor(d *docAccess, claimed *string) (author, error) {
	if d.urlID != "" || d.userID == "" {
		// An anonymous visitor cannot prove an address, so none is kept.
		return author{session: c.uid}, nil
	}
	a := author{userID: d.userID}
	if claimed == nil || *claimed == "" {
		email, err := c.s.primaryEmail(d.userID)
		if err != nil {
			return a, err
		}
		a.email = email
		return a, nil
	}
	var n int
	if err := c.s.st.DB.QueryRow(`SELECT COUNT(*) FROM addresses WHERE user_id=? AND email=?`, d.userID, *claimed).Scan(&n); err != nil {
		return a, err
	}
	if n == 0 {
		return a, errf(http.StatusUnprocessableEntity, codeNotAllowed, "The author address is not yours")
	}
	a.email = *claimed
	return a, nil
}

func (a author) owns(userID, session sql.NullString) bool {
	if a.userID != "" {
		return userID.Valid && userID.String == a.userID
	}
	return session.Valid && a.session != "" && session.String == a.session
}

func validComment(r *commentReq) error {
	if r.Content == "" || len(r.Content) > maxCommentSize {
		return errBadInput
	}
	if r.Type == 0 {
		r.Type = commentTypeComment
	}
	if r.Type != commentTypeComment && r.Type != commentTypeSuggestion {
		return errBadInput
	}
	return nil
}

func insertComment(q querier, threadID string, parentID *string, r *commentReq, a author) (string, error) {
	id := store.NewID()
	now := store.Now()
	var email, userID, session any
	if a.email != "" {
		email = a.email
	}
	if a.userID != "" {
		userID = a.userID
	}
	if a.session != "" {
		session = a.session
	}
	_, err := q.Exec(`INSERT INTO doc_comments(id,thread_id,parent_id,type,content,author_email,author_user_id,author_url_id,created,modified)
		VALUES(?,?,?,?,?,?,?,?,?,?)`, id, threadID, optStr(parentID), r.Type, r.Content, email, userID, session, now, now)
	if err != nil {
		return "", err
	}
	_, err = q.Exec(`UPDATE doc_threads SET modified=? WHERE id=?`, now, threadID)
	return id, err
}

type commentRow struct {
	ID                string
	ParentID, Email   sql.NullString
	UserID, Session   sql.NullString
	Type              int
	Content           string
	Created, Modified int64
}

const commentCols = `id, parent_id, author_email, author_user_id, author_url_id, type, content, created, modified`

func scanComment(r scanner) (*commentRow, error) {
	c := &commentRow{}
	err := r.Scan(&c.ID, &c.ParentID, &c.Email, &c.UserID, &c.Session, &c.Type, &c.Content, &c.Created, &c.Modified)
	return c, err
}

func (c *commentRow) json() J {
	return J{"CommentID": c.ID, "CreateTime": c.Created, "ModifyTime": c.Modified, "Content": c.Content,
		"Author": nullStr(c.Email), "AuthorEmail": nullStr(c.Email), "ParentCommentID": nullStr(c.ParentID),
		"Comments": []J{}, "Type": c.Type}
}

func getComment(q querier, threadID, id string) (*commentRow, error) {
	c, err := scanComment(q.QueryRow(`SELECT `+commentCols+` FROM doc_comments WHERE thread_id=? AND id=?`, threadID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	return c, err
}

type threadRow struct {
	ID, Mark          string
	Type, State       int
	Created, Modified int64
}

// thread loads a thread of the document in the path.
func thread(q querier, d *docAccess, id string) (*threadRow, error) {
	t := &threadRow{ID: id}
	err := q.QueryRow(`SELECT mark, type, state, created, modified FROM doc_threads WHERE id=? AND volume_id=? AND link_id=?`,
		id, d.doc.VolumeID, d.doc.LinkID).Scan(&t.Mark, &t.Type, &t.State, &t.Created, &t.Modified)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	return t, err
}

func threadJSON(q querier, t *threadRow) (J, error) {
	rows, err := q.Query(`SELECT `+commentCols+` FROM doc_comments WHERE thread_id=? ORDER BY created, rowid`, t.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	comments := []J{}
	for rows.Next() {
		c, err := scanComment(rows)
		if err != nil {
			return nil, err
		}
		comments = append(comments, c.json())
	}
	return J{"CommentThreadID": t.ID, "CreateTime": t.Created, "ModifyTime": t.Modified, "Mark": t.Mark,
		"Comments": comments, "State": t.State, "Type": t.Type}, rows.Err()
}

func (s *Server) listThreads(c *ctx) (J, error) {
	d, err := c.document(permRead)
	if err != nil {
		return nil, err
	}
	rows, err := s.st.DB.Query(`SELECT id FROM doc_threads WHERE volume_id=? AND link_id=? ORDER BY created, rowid`, d.doc.VolumeID, d.doc.LinkID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return J{"CommentThreads": ids}, rows.Err()
}

func (s *Server) createThread(c *ctx) (J, error) {
	d, err := c.document(permWrite)
	if err != nil {
		return nil, err
	}
	var req struct {
		Mark    string
		Type    int
		Comment commentReq
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.Mark == "" || len(req.Mark) > 256 || (req.Type != commentTypeComment && req.Type != commentTypeSuggestion) {
		return nil, errBadInput
	}
	if err := validComment(&req.Comment); err != nil {
		return nil, err
	}
	a, err := c.commentAuthor(d, req.Comment.AuthorEmail)
	if err != nil {
		return nil, err
	}
	var out J
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		now := store.Now()
		t := &threadRow{ID: store.NewID(), Mark: req.Mark, Type: req.Type, State: threadActive, Created: now, Modified: now}
		if _, err := tx.Exec(`INSERT INTO doc_threads(id,volume_id,link_id,mark,type,state,created,modified) VALUES(?,?,?,?,?,?,?,?)`,
			t.ID, d.doc.VolumeID, d.doc.LinkID, t.Mark, t.Type, t.State, now, now); err != nil {
			return err
		}
		if _, err := insertComment(tx, t.ID, nil, &req.Comment, a); err != nil {
			return err
		}
		out, err = threadJSON(tx, t)
		return err
	})
	if err != nil {
		return nil, err
	}
	return J{"CommentThread": out}, nil
}

func (s *Server) getThread(c *ctx) (J, error) {
	d, err := c.document(permRead)
	if err != nil {
		return nil, err
	}
	t, err := thread(s.st.DB, d, c.r.PathValue("threadID"))
	if err != nil {
		return nil, err
	}
	out, err := threadJSON(s.st.DB, t)
	if err != nil {
		return nil, err
	}
	return J{"CommentThread": out}, nil
}

func (s *Server) addComment(c *ctx) (J, error) {
	d, err := c.document(permWrite)
	if err != nil {
		return nil, err
	}
	var req commentReq
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if err := validComment(&req); err != nil {
		return nil, err
	}
	a, err := c.commentAuthor(d, req.AuthorEmail)
	if err != nil {
		return nil, err
	}
	var out J
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		t, err := thread(tx, d, c.r.PathValue("threadID"))
		if err != nil {
			return err
		}
		if req.ParentCommentId != nil && *req.ParentCommentId != "" {
			if _, err := getComment(tx, t.ID, *req.ParentCommentId); err != nil {
				return err
			}
		}
		id, err := insertComment(tx, t.ID, req.ParentCommentId, &req, a)
		if err != nil {
			return err
		}
		cm, err := getComment(tx, t.ID, id)
		if err != nil {
			return err
		}
		out = cm.json()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return J{"Comment": out}, nil
}

var errNotAuthor = errf(http.StatusUnprocessableEntity, codeNotAllowed, "Only the author can do this")

func (s *Server) editComment(c *ctx) (J, error) {
	d, err := c.document(permWrite)
	if err != nil {
		return nil, err
	}
	var req commentReq
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.Content == "" || len(req.Content) > maxCommentSize {
		return nil, errBadInput
	}
	a, err := c.commentAuthor(d, nil)
	if err != nil {
		return nil, err
	}
	var out J
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		t, err := thread(tx, d, c.r.PathValue("threadID"))
		if err != nil {
			return err
		}
		cm, err := getComment(tx, t.ID, c.r.PathValue("commentID"))
		if err != nil {
			return err
		}
		if !a.owns(cm.UserID, cm.Session) {
			return errNotAuthor
		}
		now := store.Now()
		if _, err := tx.Exec(`UPDATE doc_comments SET content=?, modified=? WHERE id=?`, req.Content, now, cm.ID); err != nil {
			return err
		}
		cm.Content, cm.Modified = req.Content, now
		out = cm.json()
		_, err = tx.Exec(`UPDATE doc_threads SET modified=? WHERE id=?`, now, t.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return J{"Comment": out}, nil
}

func (s *Server) deleteComment(c *ctx) (J, error) {
	d, err := c.document(permWrite)
	if err != nil {
		return nil, err
	}
	a, err := c.commentAuthor(d, nil)
	if err != nil {
		return nil, err
	}
	return J{}, s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		t, err := thread(tx, d, c.r.PathValue("threadID"))
		if err != nil {
			return err
		}
		cm, err := getComment(tx, t.ID, c.r.PathValue("commentID"))
		if err != nil {
			return err
		}
		if !a.owns(cm.UserID, cm.Session) && d.perms&permAdmin != permAdmin {
			return errNotAuthor
		}
		// Replies to it stay, as replies to nothing.
		if _, err := tx.Exec(`UPDATE doc_comments SET parent_id=NULL WHERE parent_id=?`, cm.ID); err != nil {
			return err
		}
		_, err = tx.Exec(`DELETE FROM doc_comments WHERE id=?`, cm.ID)
		return err
	})
}

func (s *Server) deleteThread(c *ctx) (J, error) {
	d, err := c.document(permWrite)
	if err != nil {
		return nil, err
	}
	a, err := c.commentAuthor(d, nil)
	if err != nil {
		return nil, err
	}
	return J{}, s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		t, err := thread(tx, d, c.r.PathValue("threadID"))
		if err != nil {
			return err
		}
		// The author of the first comment started the thread.
		first, err := scanComment(tx.QueryRow(`SELECT `+commentCols+` FROM doc_comments WHERE thread_id=? ORDER BY created, rowid LIMIT 1`, t.ID))
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if d.perms&permAdmin != permAdmin && (first == nil || !a.owns(first.UserID, first.Session)) {
			return errNotAuthor
		}
		_, err = tx.Exec(`DELETE FROM doc_threads WHERE id=?`, t.ID)
		return err
	})
}

func (s *Server) setThreadState(c *ctx, state int) (J, error) {
	d, err := c.document(permWrite)
	if err != nil {
		return nil, err
	}
	t, err := thread(s.st.DB, d, c.r.PathValue("threadID"))
	if err != nil {
		return nil, err
	}
	if t.Type != commentTypeComment {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "Suggestions are accepted or rejected, not resolved")
	}
	_, err = s.st.DB.Exec(`UPDATE doc_threads SET state=?, modified=? WHERE id=?`, state, store.Now(), t.ID)
	return J{}, err
}

func (s *Server) changeSuggestion(c *ctx) (J, error) {
	d, err := c.document(permWrite)
	if err != nil {
		return nil, err
	}
	states := map[string]int{"accept": threadAccepted, "reject": threadRejected, "reopen": threadActive}
	state, ok := states[strings.ToLower(c.r.PathValue("action"))]
	if !ok {
		return nil, errBadInput
	}
	t, err := thread(s.st.DB, d, c.r.PathValue("threadID"))
	if err != nil {
		return nil, err
	}
	if t.Type != commentTypeSuggestion {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "This thread is not a suggestion")
	}
	_, err = s.st.DB.Exec(`UPDATE doc_threads SET state=?, modified=? WHERE id=?`, state, store.Now(), t.ID)
	return J{}, err
}
