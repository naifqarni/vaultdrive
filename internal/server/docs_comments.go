package server

import (
	"context"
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
	mine, err := ownsAddress(c.db(), d.userID, *claimed)
	if err != nil {
		return a, err
	}
	if !mine {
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
	now := store.Now()
	parent := ""
	if parentID != nil {
		parent = *parentID
	}
	cm := &store.DocComment{ID: store.NewID(), ParentID: nullOf(parent), Email: nullOf(a.email), UserID: nullOf(a.userID),
		Session: nullOf(a.session), Type: r.Type, Content: r.Content, Created: now, Modified: now}
	return cm.ID, store.AddDocComment(context.TODO(), q, threadID, cm)
}

// nullOf is v, or NULL when empty.
func nullOf(v string) sql.NullString { return sql.NullString{String: v, Valid: v != ""} }

type commentRow = store.DocComment

func commentJSON(c *commentRow) J {
	return J{"CommentID": c.ID, "CreateTime": c.Created, "ModifyTime": c.Modified, "Content": c.Content,
		"Author": nullStr(c.Email), "AuthorEmail": nullStr(c.Email), "ParentCommentID": nullStr(c.ParentID),
		"Comments": []J{}, "Type": c.Type}
}

// docFound turns the store's not found into the API's.
func docFound[T any](v T, err error) (T, error) {
	if errors.Is(err, store.ErrNotFound) {
		var zero T
		return zero, errNotFound
	}
	return v, err
}

func getComment(q querier, threadID, id string) (*commentRow, error) {
	return docFound(store.GetDocComment(context.TODO(), q, threadID, id))
}

type threadRow = store.DocThread

// thread loads a thread of the document in the path.
func thread(q querier, d *docAccess, id string) (*threadRow, error) {
	return docFound(store.GetDocThread(context.TODO(), q, d.doc.VolumeID, d.doc.LinkID, id))
}

func threadJSON(q querier, t *threadRow) (J, error) {
	list, err := store.DocComments(context.TODO(), q, t.ID)
	if err != nil {
		return nil, err
	}
	comments := []J{}
	for _, c := range list {
		comments = append(comments, commentJSON(c))
	}
	return J{"CommentThreadID": t.ID, "CreateTime": t.Created, "ModifyTime": t.Modified, "Mark": t.Mark,
		"Comments": comments, "State": t.State, "Type": t.Type}, nil
}

func (s *Server) listThreads(c *ctx) (J, error) {
	d, err := c.document(permRead)
	if err != nil {
		return nil, err
	}
	ids, err := store.DocThreadIDs(c.Context(), c.db(), d.doc.VolumeID, d.doc.LinkID)
	if err != nil {
		return nil, err
	}
	if ids == nil {
		ids = []string{}
	}
	return J{"CommentThreads": ids}, nil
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
		if err := store.AddDocThread(context.TODO(), tx, d.doc.VolumeID, d.doc.LinkID, t); err != nil {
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
	t, err := thread(c.db(), d, c.r.PathValue("threadID"))
	if err != nil {
		return nil, err
	}
	out, err := threadJSON(c.db(), t)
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
		out = commentJSON(cm)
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
		if err := store.EditDocComment(context.TODO(), tx, t.ID, cm.ID, req.Content, now); err != nil {
			return err
		}
		cm.Content, cm.Modified = req.Content, now
		out = commentJSON(cm)
		return nil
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
		return store.DeleteDocComment(context.TODO(), tx, t.ID, cm.ID)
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
		first, err := store.FirstDocComment(context.TODO(), tx, t.ID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if d.perms&permAdmin != permAdmin && (first == nil || !a.owns(first.UserID, first.Session)) {
			return errNotAuthor
		}
		return store.DeleteDocThread(context.TODO(), tx, t.ID)
	})
}

func (s *Server) setThreadState(c *ctx, state int) (J, error) {
	d, err := c.document(permWrite)
	if err != nil {
		return nil, err
	}
	t, err := thread(c.db(), d, c.r.PathValue("threadID"))
	if err != nil {
		return nil, err
	}
	if t.Type != commentTypeComment {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "Suggestions are accepted or rejected, not resolved")
	}
	return J{}, store.SetDocThreadState(c.Context(), c.db(), t.ID, state, store.Now())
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
	t, err := thread(c.db(), d, c.r.PathValue("threadID"))
	if err != nil {
		return nil, err
	}
	if t.Type != commentTypeSuggestion {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "This thread is not a suggestion")
	}
	return J{}, store.SetDocThreadState(c.Context(), c.db(), t.ID, state, store.Now())
}
