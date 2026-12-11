package server

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/naifqarni/vaultdrive/internal/rts"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// Proton Docs (and Sheets): the Docs API under /docs and the real-time relay
// at /websockets. See docs/inventory/docs.md.
//
// A document is a file link with a Docs media type. Its content is a list of
// encrypted updates. The relay passes new updates between editors and keeps
// them in doc_updates until it folds them into a commit, a snapshot of every
// update so far. The server never decrypts any of it.

const (
	codeCommitIDOutOfSync = 250000 // DocsApiErrorCode.CommitIdOutOfSync
	codeDocumentLocked    = 250001
	docLockTTL            = 10 * time.Minute
	keepCommits           = 3 // a loader may still fetch the commit before the newest
	maxDocBody            = 64 << 20
)

func (s *Server) docsRoutes() {
	if s.docsSecret == nil {
		secret, err := s.st.Secret("docs-rts-token-key")
		if err != nil {
			panic(err)
		}
		s.docsSecret = secret
	}
	s.rts = rts.NewHub(docsBackend{s}, s.log)
	s.rts.Check = s.docsCheck

	s.handle("GET /docs/recent", true, s.recentDocuments)

	for _, base := range []string{"/docs/volumes/{volumeID}/documents/{linkID}", "/docs/urls/{token}/documents/{linkID}"} {
		public := strings.Contains(base, "/urls/")
		h := func(pattern string, fn handler) {
			if public {
				s.handlePublic(pattern, fn)
			} else {
				s.handle(pattern, true, fn)
			}
		}
		raw := func(pattern string, fn func(*ctx) ([]byte, error)) {
			check := s.authenticate
			if public {
				check = s.authenticateAny
			}
			s.handleRaw(pattern, check, fn)
		}
		h("GET "+base+"/meta", s.documentMeta)
		raw("GET "+base+"/commits/{commitID}", s.documentCommit)
		h("POST "+base+"/tokens", s.realtimeToken)
		h("GET "+base+"/threads", s.listThreads)
		h("POST "+base+"/threads", s.createThread)
		h("GET "+base+"/threads/{threadID}", s.getThread)
		h("POST "+base+"/threads/{threadID}", s.addComment)
		h("DELETE "+base+"/threads/{threadID}", s.deleteThread)
		h("PUT "+base+"/threads/{threadID}/resolve", func(c *ctx) (J, error) { return s.setThreadState(c, threadResolved) })
		h("PUT "+base+"/threads/{threadID}/unresolve", func(c *ctx) (J, error) { return s.setThreadState(c, threadActive) })
		h("PUT "+base+"/threads/{threadID}/suggestion/{action}", s.changeSuggestion)
		h("PUT "+base+"/threads/{threadID}/comments/{commentID}", s.editComment)
		h("DELETE "+base+"/threads/{threadID}/comments/{commentID}", s.deleteComment)
		if !public {
			h("POST "+base+"/seed-initial-commit", s.seedInitialCommit)
			raw("POST "+base+"/lock", s.lockDocument)
			raw("POST "+base+"/unlock", s.unlockDocument)
			h("PUT "+base+"/commits/{commitID}/squash", s.squashCommit)
		}
	}

	// The relay. The Docs client connects to wss://docs-rts.<its own domain>/websockets,
	// so that host name must reach this server too.
	s.routes = append(s.routes, "GET /websockets")
	s.mux.HandleFunc("GET /websockets", s.realtimeConnect)
	// The web client appends "/?token=..." to that URL, so it asks for /websockets/.
	s.mux.HandleFunc("GET /websockets/{$}", s.realtimeConnect)
}

// handleRaw registers an endpoint whose answer is binary, not JSON.
func (s *Server) handleRaw(pattern string, check func(*ctx) error, h func(c *ctx) ([]byte, error)) {
	s.routes = append(s.routes, pattern)
	s.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		c := &ctx{s: s, w: w, r: r}
		if err := check(c); err != nil {
			s.writeErr(w, r, err)
			return
		}
		b, err := h(c)
		if err != nil {
			s.writeErr(w, r, err)
			return
		}
		if s.OnSuccess != nil {
			s.OnSuccess(pattern)
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(http.StatusOK)
		w.Write(b)
	})
}

// rawBody reads a binary request body.
func (c *ctx) rawBody() ([]byte, error) {
	b, err := io.ReadAll(http.MaxBytesReader(c.w, c.r.Body, maxDocBody))
	if err != nil || len(b) == 0 {
		return nil, errBadInput
	}
	return b, nil
}

// docAccess is the caller's view of one document.
type docAccess struct {
	a      *access
	l      *link
	perms  int
	doc    rts.Doc
	userID string // "" for a public-link visitor
	urlID  string // the public link used, if any
}

func isDocument(l *link) bool {
	if l.Type != 2 || !l.MIME.Valid {
		return false
	}
	for _, m := range documentTypes {
		if l.MIME.String == m {
			return true
		}
	}
	return false
}

// document resolves the document named in the path, from a volume ID for
// signed-in routes or a public link token for public ones, and checks that the
// caller holds the wanted permissions on it.
func (c *ctx) document(want int) (*docAccess, error) {
	s := c.s
	volumeID := c.r.PathValue("volumeID")
	d := &docAccess{userID: c.userID}
	if token := c.r.PathValue("token"); token != "" {
		u, err := s.publicURLByToken(token)
		if err != nil {
			return nil, err
		}
		if _, err := s.activeURL(u.ID); err != nil {
			return nil, err
		}
		if c.publicURL != "" && c.publicURL != u.ID {
			return nil, errNotFound
		}
		volumeID = u.VolumeID
		if c.publicURL != "" {
			d.urlID = u.ID
		}
	}
	a, err := c.accessTo(volumeID)
	if err != nil {
		return nil, err
	}
	l, perms, err := s.documentRights(a, c.r.PathValue("linkID"))
	if err != nil {
		return nil, err
	}
	if perms&want != want {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "You do not have permission to do this")
	}
	d.a, d.l, d.perms, d.doc = a, l, perms, rts.Doc{VolumeID: volumeID, LinkID: l.ID}
	return d, nil
}

// documentRights finds a document through a and says what a may do with it.
func (s *Server) documentRights(a *access, linkID string) (*link, int, error) {
	l, err := a.link(s.st.DB, linkID, permRead)
	if err != nil {
		return nil, 0, err
	}
	if !isDocument(l) || l.State == stateDraft {
		return nil, 0, errNotFound
	}
	perms, err := a.perms(s.st.DB, l.ID)
	if err != nil {
		return nil, 0, err
	}
	if l.State != stateActive {
		perms &= permRead // a trashed document opens read-only
	}
	return l, perms, nil
}

// docsCheck reads again what a real-time connection token was issued for:
// that its session still exists (not signed out, the user not suspended or
// deleted; for a public-link visitor, the link not revoked or expired) and
// what the holder may do with the document now. The relay asks when a
// connection opens and regularly while it stays open (rts.Hub.Check), so a
// connection does not outlive the rights behind it.
func (s *Server) docsCheck(claims *rts.Claims) (int, error) {
	alive, err := s.docsSessionAlive(claims)
	if err != nil {
		return 0, err
	}
	if !alive {
		return 0, rts.ErrRevoked
	}
	var a *access
	if claims.ShareURLID != "" {
		a, err = s.publicAccessIn(s.st.DB, claims.ShareURLID, claims.VolumeID)
	} else {
		a, err = s.volumeAccess(claims.UserID, claims.VolumeID)
	}
	if err == nil {
		var l *link
		var perms int
		if l, perms, err = s.documentRights(a, claims.LinkID); err == nil {
			if l.ID != claims.LinkID || perms&permRead != permRead {
				return 0, rts.ErrRevoked
			}
			return perms, nil
		}
	}
	var refused *apiError
	if errors.As(err, &refused) {
		return 0, rts.ErrRevoked
	}
	return 0, err
}

// docsSessionAlive reports whether the session a token was issued to still
// exists and is the one the token names: the user's own session, or a
// public-link session for the token's link whose link has not been revoked
// or expired. A database error is returned as an error, not as "gone", so a
// busy database does not cut editors off.
func (s *Server) docsSessionAlive(claims *rts.Claims) (bool, error) {
	if claims.SessionUID == "" {
		return false, nil
	}
	if claims.ShareURLID == "" {
		var n int
		err := s.st.DB.QueryRow(`SELECT COUNT(*) FROM sessions WHERE uid=? AND user_id=?`, claims.SessionUID, claims.UserID).Scan(&n)
		return n > 0, err
	}
	var urlID string
	var expires int64
	err := s.st.DB.QueryRow(`SELECT share_url_id, expires FROM public_sessions WHERE uid=?`, claims.SessionUID).Scan(&urlID, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return urlID == claims.ShareURLID && expires >= store.Now(), nil
}

// --- storage of commits and updates (the relay's backend) ---

type docsBackend struct{ s *Server }

func latestCommit(q querier, d rts.Doc) (id string, data []byte, created int64, err error) {
	err = q.QueryRow(`SELECT id, data, created FROM doc_commits WHERE volume_id=? AND link_id=? ORDER BY rowid DESC LIMIT 1`,
		d.VolumeID, d.LinkID).Scan(&id, &data, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, 0, nil
	}
	return
}

func (b docsBackend) LatestCommit(d rts.Doc) (string, error) {
	id, _, _, err := latestCommit(b.s.st.DB, d)
	return id, err
}

func (b docsBackend) PendingUpdates(d rts.Doc) ([][]byte, error) {
	rows, err := b.s.st.DB.Query(`SELECT data FROM doc_updates WHERE volume_id=? AND link_id=? ORDER BY seq`, d.VolumeID, d.LinkID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out [][]byte
	for rows.Next() {
		var u []byte
		if err := rows.Scan(&u); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (b docsBackend) AddUpdates(d rts.Doc, updates [][]byte) error {
	return b.s.st.TxContext(store.WithLocks(context.Background(), "volume:"+d.VolumeID), func(tx *sql.Tx) error {
		// The document may have been deleted since the connection opened.
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM links WHERE volume_id=? AND id=? AND state=?`, d.VolumeID, d.LinkID, stateActive).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return errNotFound
		}
		// Readers page by update ID, so one document's updates commit in
		// ID order.
		if err := store.Lock(tx, "doc_updates:"+d.LinkID); err != nil {
			return err
		}
		for _, u := range updates {
			if _, err := tx.Exec(`INSERT INTO doc_updates(volume_id,link_id,data,created) VALUES(?,?,?,?)`, d.VolumeID, d.LinkID, u, store.Now()); err != nil {
				return err
			}
		}
		return nil
	})
}

func (b docsBackend) Commit(d rts.Doc) (string, error) {
	var id string
	err := b.s.st.TxContext(store.WithLocks(context.Background(), "volume:"+d.VolumeID), func(tx *sql.Tx) error {
		if locked, err := docLocked(tx, d); err != nil || locked {
			return err
		}
		rows, err := tx.Query(`SELECT seq, data FROM doc_updates WHERE volume_id=? AND link_id=? ORDER BY seq`, d.VolumeID, d.LinkID)
		if err != nil {
			return err
		}
		var pending [][]byte
		var last int64
		for rows.Next() {
			var u []byte
			if err := rows.Scan(&last, &u); err != nil {
				rows.Close()
				return err
			}
			pending = append(pending, u)
		}
		rows.Close()
		if len(pending) == 0 {
			return rows.Err()
		}
		_, data, _, err := latestCommit(tx, d)
		if err != nil {
			return err
		}
		commit := &rts.Commit{}
		if data != nil {
			if commit, err = rts.UnmarshalCommit(data); err != nil {
				return err
			}
		}
		commit.Updates = append(commit.Updates, pending...)
		if id, err = insertCommit(tx, d, commit); err != nil {
			return err
		}
		_, err = tx.Exec(`DELETE FROM doc_updates WHERE volume_id=? AND link_id=? AND seq<=?`, d.VolumeID, d.LinkID, last)
		return err
	})
	return id, err
}

// insertCommit stores a new newest commit and drops the old ones a client can
// no longer need: clients only ever load the newest commit.
func insertCommit(tx *sql.Tx, d rts.Doc, c *rts.Commit) (string, error) {
	c.Version, c.LockID = rts.CommitVersion, ""
	id := store.NewID()
	if _, err := tx.Exec(`INSERT INTO doc_commits(id,volume_id,link_id,data,created) VALUES(?,?,?,?,?)`,
		id, d.VolumeID, d.LinkID, c.Marshal(), store.Now()); err != nil {
		return "", err
	}
	_, err := tx.Exec(`DELETE FROM doc_commits WHERE volume_id=? AND link_id=? AND rowid NOT IN
		(SELECT rowid FROM doc_commits WHERE volume_id=? AND link_id=? ORDER BY rowid DESC LIMIT ?)`,
		d.VolumeID, d.LinkID, d.VolumeID, d.LinkID, keepCommits)
	if err != nil {
		return "", err
	}
	_, err = tx.Exec(`UPDATE links SET modified=? WHERE volume_id=? AND id=?`, store.Now(), d.VolumeID, d.LinkID)
	return id, err
}

func docLocked(q querier, d rts.Doc) (bool, error) {
	var n int
	err := q.QueryRow(`SELECT COUNT(*) FROM doc_locks WHERE volume_id=? AND link_id=? AND expires>?`, d.VolumeID, d.LinkID, store.Now()).Scan(&n)
	return n > 0, err
}

// deleteDocumentData removes everything the Docs API stored for a link.
func deleteDocumentData(tx *sql.Tx, volumeID, linkID string) error {
	for _, q := range []string{
		`DELETE FROM doc_commits WHERE volume_id=? AND link_id=?`,
		`DELETE FROM doc_updates WHERE volume_id=? AND link_id=?`,
		`DELETE FROM doc_locks WHERE volume_id=? AND link_id=?`,
		`DELETE FROM doc_threads WHERE volume_id=? AND link_id=?`,
		`DELETE FROM doc_recents WHERE volume_id=? AND link_id=?`,
	} {
		if _, err := tx.Exec(q, volumeID, linkID); err != nil {
			return err
		}
	}
	return nil
}

// --- routes ---

func (s *Server) documentMeta(c *ctx) (J, error) {
	d, err := c.document(permRead)
	if err != nil {
		return nil, err
	}
	// Hand out a commit with everything in it when nobody is editing.
	s.rts.CommitNow(d.doc)
	rows, err := s.st.DB.Query(`SELECT id, created FROM doc_commits WHERE volume_id=? AND link_id=? ORDER BY rowid`, d.doc.VolumeID, d.doc.LinkID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	modified := d.l.Created
	for rows.Next() {
		var id string
		if err := rows.Scan(&id, &modified); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if d.userID != "" && d.urlID == "" {
		if _, err := s.st.DB.Exec(`INSERT INTO doc_recents(user_id,volume_id,link_id,last_open) VALUES(?,?,?,?)
			ON CONFLICT(user_id,volume_id,link_id) DO UPDATE SET last_open=excluded.last_open`,
			d.userID, d.doc.VolumeID, d.doc.LinkID, store.Now()); err != nil {
			return nil, err
		}
	}
	return J{"Document": J{"VolumeID": d.doc.VolumeID, "LinkID": d.doc.LinkID, "CommitIDs": ids,
		"CreateTime": d.l.Created, "ModifyTime": modified}}, nil
}

func (s *Server) documentCommit(c *ctx) ([]byte, error) {
	d, err := c.document(permRead)
	if err != nil {
		return nil, err
	}
	var data []byte
	err = s.st.DB.QueryRow(`SELECT data FROM doc_commits WHERE id=? AND volume_id=? AND link_id=?`,
		c.r.PathValue("commitID"), d.doc.VolumeID, d.doc.LinkID).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	return data, err
}

func (s *Server) seedInitialCommit(c *ctx) (J, error) {
	d, err := c.document(permWrite)
	if err != nil {
		return nil, err
	}
	body, err := c.rawBody()
	if err != nil {
		return nil, err
	}
	commit, err := rts.UnmarshalCommit(body)
	if err != nil {
		return nil, errBadInput
	}
	var id string
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		latest, _, _, err := latestCommit(tx, d.doc)
		if err != nil {
			return err
		}
		var pending int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM doc_updates WHERE volume_id=? AND link_id=?`, d.doc.VolumeID, d.doc.LinkID).Scan(&pending); err != nil {
			return err
		}
		if latest != "" || pending > 0 {
			return errf(http.StatusUnprocessableEntity, codeAlreadyExists, "The document already has content")
		}
		id, err = insertCommit(tx, d.doc, commit)
		return err
	})
	if err != nil {
		return nil, err
	}
	return J{"CommitID": id, "LinkID": d.doc.LinkID, "VolumeID": d.doc.VolumeID}, nil
}

func (s *Server) lockDocument(c *ctx) ([]byte, error) {
	d, err := c.document(permWrite)
	if err != nil {
		return nil, err
	}
	var req struct{ FetchCommitID *string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	lockID := store.NewID()
	expires := time.Now().Add(docLockTTL)
	var commitID string
	var data []byte
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if locked, err := docLocked(tx, d.doc); err != nil {
			return err
		} else if locked {
			return errf(http.StatusUnprocessableEntity, codeDocumentLocked, "The document is locked")
		}
		var err error
		commitID, data, _, err = latestCommit(tx, d.doc)
		if err != nil {
			return err
		}
		if commitID == "" {
			return errf(http.StatusUnprocessableEntity, codeNotExists, "The document has no commit")
		}
		if req.FetchCommitID != nil && *req.FetchCommitID != "" && *req.FetchCommitID != commitID {
			return errf(http.StatusUnprocessableEntity, codeCommitIDOutOfSync, "The commit is not the latest")
		}
		_, err = tx.Exec(`INSERT INTO doc_locks(volume_id,link_id,lock_id,commit_id,expires) VALUES(?,?,?,?,?)
			ON CONFLICT(volume_id,link_id) DO UPDATE SET lock_id=excluded.lock_id, commit_id=excluded.commit_id, expires=excluded.expires`,
			d.doc.VolumeID, d.doc.LinkID, lockID, commitID, expires.Unix())
		return err
	})
	if err != nil {
		return nil, err
	}
	return rts.MarshalSquashLock(lockID, uint64(expires.UnixMilli()), commitID, data), nil
}

func (s *Server) unlockDocument(c *ctx) ([]byte, error) {
	d, err := c.document(permWrite)
	if err != nil {
		return nil, err
	}
	var req struct{ LockID string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	res, err := s.st.DB.Exec(`DELETE FROM doc_locks WHERE volume_id=? AND link_id=? AND lock_id=?`, d.doc.VolumeID, d.doc.LinkID, req.LockID)
	if err := changed(res, err); err != nil {
		return nil, err
	}
	// Updates that arrived while it was locked can be committed now.
	s.rts.CommitNow(d.doc)
	return []byte{}, nil
}

func (s *Server) squashCommit(c *ctx) (J, error) {
	d, err := c.document(permWrite)
	if err != nil {
		return nil, err
	}
	body, err := c.rawBody()
	if err != nil {
		return nil, err
	}
	sq, err := rts.UnmarshalSquashCommit(body)
	if err != nil {
		return nil, errBadInput
	}
	commit, err := rts.UnmarshalCommit(sq.Commit)
	if err != nil || len(commit.Updates) == 0 {
		return nil, errBadInput
	}
	commitID := c.r.PathValue("commitID")
	var id string
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		var lockID, lockedCommit string
		var expires int64
		err := tx.QueryRow(`SELECT lock_id, commit_id, expires FROM doc_locks WHERE volume_id=? AND link_id=?`,
			d.doc.VolumeID, d.doc.LinkID).Scan(&lockID, &lockedCommit, &expires)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && (lockID != sq.LockID || expires <= store.Now())) {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "The document is not locked by this lock")
		}
		if err != nil {
			return err
		}
		latest, _, _, err := latestCommit(tx, d.doc)
		if err != nil {
			return err
		}
		if lockedCommit != commitID || sq.CommitID != commitID || latest != commitID {
			return errf(http.StatusUnprocessableEntity, codeCommitIDOutOfSync, "The commit is not the latest")
		}
		if id, err = insertCommit(tx, d.doc, commit); err != nil {
			return err
		}
		_, err = tx.Exec(`DELETE FROM doc_locks WHERE volume_id=? AND link_id=?`, d.doc.VolumeID, d.doc.LinkID)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.rts.Announce(d.doc, id)
	return J{"CommitID": id}, nil
}

func (s *Server) realtimeToken(c *ctx) (J, error) {
	d, err := c.document(permRead)
	if err != nil {
		return nil, err
	}
	var req struct{ LastCommitID *string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	latest, err := docsBackend{s}.LatestCommit(d.doc)
	if err != nil {
		return nil, err
	}
	last := ""
	if req.LastCommitID != nil {
		last = *req.LastCommitID
	}
	if last != latest {
		return nil, errf(http.StatusUnprocessableEntity, codeCommitIDOutOfSync, "The commit is not the latest")
	}
	token := rts.SignToken(s.docsSecret, rts.Claims{VolumeID: d.doc.VolumeID, LinkID: d.doc.LinkID, CommitID: latest,
		Permissions: d.perms, UserID: d.userID, ShareURLID: d.urlID, SessionUID: c.uid})
	wsBase := strings.Replace(strings.Replace(c.baseURL(), "https://", "wss://", 1), "http://", "ws://", 1)
	return J{"ValetToken": J{
		"Token":       token,
		"RtsApiUrl":   wsBase + "/websockets",
		"Preferences": []J{{"Name": "IncludeDocumentName", "Value": false}},
	}}, nil
}

func (s *Server) realtimeConnect(w http.ResponseWriter, r *http.Request) {
	claims, err := rts.VerifyToken(s.docsSecret, r.URL.Query().Get("token"))
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, J{"Code": 401, "Error": "Invalid token"})
		return
	}
	if s.OnSuccess != nil {
		s.OnSuccess("GET /websockets")
	}
	s.rts.Serve(w, r, claims)
}

// recentDocuments lists the documents the user opened, newest first, with the
// share they reach each one through and its ancestors up to that share's root.
func (s *Server) recentDocuments(c *ctx) (J, error) {
	rows, err := s.st.DB.Query(`SELECT r.volume_id, r.link_id, r.last_open FROM doc_recents r
		JOIN links l ON l.volume_id=r.volume_id AND l.id=r.link_id AND l.state=?
		WHERE r.user_id=? ORDER BY r.last_open DESC LIMIT 200`, stateActive, c.userID)
	if err != nil {
		return nil, err
	}
	type rec struct {
		volumeID, linkID string
		opened           int64
	}
	var recs []rec
	for rows.Next() {
		var r rec
		if err := rows.Scan(&r.volumeID, &r.linkID, &r.opened); err != nil {
			rows.Close()
			return nil, err
		}
		recs = append(recs, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []J{}
	for _, r := range recs {
		a, err := s.volumeAccess(c.userID, r.volumeID)
		if err != nil {
			continue // access was taken away
		}
		if p, err := a.perms(s.st.DB, r.linkID); err != nil || p == 0 {
			continue
		}
		shareID, ancestors, err := s.docContext(a, r.linkID)
		if err != nil {
			return nil, err
		}
		out = append(out, J{"VolumeID": r.volumeID, "LinkID": r.linkID, "LastOpenTime": r.opened,
			"ContextShareID": shareID, "AncestorIDs": ancestors})
	}
	return J{"RecentDocuments": out}, nil
}

// docContext finds the share through which the caller reaches a link and the
// link's ancestors up to that share's root, nearest first.
func (s *Server) docContext(a *access, linkID string) (shareID string, ancestors []string, err error) {
	ancestors = []string{}
	cur := linkID
	for depth := 0; depth < 1000; depth++ {
		if cur != linkID {
			ancestors = append(ancestors, cur)
		}
		if !a.owner && a.roots[cur] != 0 {
			err = s.st.DB.QueryRow(`SELECT s.id FROM shares s JOIN members m ON m.share_id=s.id
				WHERE s.volume_id=? AND s.link_id=? AND m.user_id=? LIMIT 1`, a.volumeID, cur, a.userID).Scan(&shareID)
			return shareID, ancestors, err
		}
		var parent sql.NullString
		if err = s.st.DB.QueryRow(`SELECT parent_id FROM links WHERE volume_id=? AND id=?`, a.volumeID, cur).Scan(&parent); err != nil {
			return "", nil, err
		}
		if !parent.Valid || parent.String == "" {
			break
		}
		cur = parent.String
	}
	err = s.st.DB.QueryRow(`SELECT share_id FROM volumes WHERE id=?`, a.volumeID).Scan(&shareID)
	return shareID, ancestors, err
}
