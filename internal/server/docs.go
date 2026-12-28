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
	s.docsPeers = newDocsPeers(s)
	s.rts.Peers = s.docsPeers
	if s.cfg.RealtimeRecheck > 0 {
		s.rts.RecheckInterval = s.cfg.RealtimeRecheck
	}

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
		if err := s.scopeRequest(c); err != nil {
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
		u, err := s.publicURLByToken(c, token)
		if err != nil {
			return nil, err
		}
		if _, err := s.activeURLIn(c.db(), u.ID); err != nil {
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
	l, err := a.link(c.db(), c.r.PathValue("linkID"), permRead)
	if err != nil {
		return nil, err
	}
	if !isDocument(l) || l.State == stateDraft {
		return nil, errNotFound
	}
	perms, err := a.perms(c.db(), l.ID)
	if err != nil {
		return nil, err
	}
	if l.State != stateActive {
		perms &= permRead // a trashed document opens read-only
	} else if trashed, err := underTrashedFolder(c.db(), volumeID, l.ID); err != nil {
		return nil, err
	} else if trashed {
		perms &= permRead // and so does one in a trashed folder
	}
	if perms&want != want {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "You do not have permission to do this")
	}
	d.a, d.l, d.perms, d.doc = a, l, perms, rts.Doc{VolumeID: volumeID, LinkID: l.ID}
	return d, nil
}

// --- storage of commits and updates (the relay's backend) ---

// sharedCommitGrace is how old, in seconds, an update must be before a
// commit folds it while another server has a room for the document.
var sharedCommitGrace int64 = 5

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
	id, _, _, err := latestCommit(b.s.st.SystemQ("live editing: document updates"), d)
	return id, err
}

func (b docsBackend) PendingUpdates(d rts.Doc) ([][]byte, error) {
	_, out, err := b.PendingSeq(d)
	return out, err
}

// PendingSeq returns the pending updates and their sequence numbers
// (rts.PeerBackend).
func (b docsBackend) PendingSeq(d rts.Doc) ([]int64, [][]byte, error) {
	return b.updates(d, `ORDER BY seq`)
}

// UpdatesBetween reads back updates another server stored (rts.PeerBackend).
func (b docsBackend) UpdatesBetween(d rts.Doc, from, to int64) ([]int64, [][]byte, error) {
	return b.updates(d, `AND seq>=? AND seq<=? ORDER BY seq`, from, to)
}

func (b docsBackend) updates(d rts.Doc, where string, args ...any) ([]int64, [][]byte, error) {
	rows, err := b.s.st.SystemQ("live editing: document updates").Query(`SELECT seq, data FROM doc_updates WHERE volume_id=? AND link_id=? `+where,
		append([]any{d.VolumeID, d.LinkID}, args...)...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var seqs []int64
	var out [][]byte
	for rows.Next() {
		var q int64
		var u []byte
		if err := rows.Scan(&q, &u); err != nil {
			return nil, nil, err
		}
		seqs, out = append(seqs, q), append(out, u)
	}
	return seqs, out, rows.Err()
}

// AddUpdates and Commit do not lock the volume (as requests that name it
// do): editing a document then waited for every other write to its volume,
// an organization's shared drive included, and for every other document
// being edited there. What the volume lock gave them, the link's state and
// path staying as they were read until the transaction ends, they take from
// row locks on the link and its folders (lockLiveDocument), which only a
// change to those rows (trashing, moving, deleting) waits for.

func (b docsBackend) AddUpdates(d rts.Doc, updates [][]byte) error {
	_, err := b.AddUpdatesSeq(d, updates)
	return err
}

// AddUpdatesSeq stores updates and returns their sequence numbers
// (rts.PeerBackend).
func (b docsBackend) AddUpdatesSeq(d rts.Doc, updates [][]byte) ([]int64, error) {
	var seqs []int64
	ctx := store.System(context.Background(), "live editing: document updates")
	err := b.s.st.TxContext(ctx, func(tx *sql.Tx) error {
		seqs = seqs[:0]
		// The document may have been deleted, trashed or moved into the
		// trash since the connection opened.
		if err := lockLiveDocument(tx, d); err != nil {
			return err
		}
		// Readers page by update ID, so one document's updates commit in
		// ID order; Commit relies on it too.
		if err := store.Lock(tx, "doc_updates:"+d.LinkID); err != nil {
			return err
		}
		for _, u := range updates {
			var q int64
			if err := tx.QueryRow(`INSERT INTO doc_updates(volume_id,link_id,data,created) VALUES(?,?,?,?) RETURNING seq`, d.VolumeID, d.LinkID, u, store.Now()).Scan(&q); err != nil {
				return err
			}
			seqs = append(seqs, q)
		}
		// Another server has a room for this document: tell it, in this
		// transaction (rts/peers.go). The room's lock is held, so the
		// answer cannot change before the transaction ends.
		if b.s.docsPeers != nil && len(updates) > 0 && b.s.rts.Shared(d) {
			return b.s.docsPeers.notifyUpdates(ctx, tx, d, seqs, updates)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return seqs, nil
}

// lockLiveDocument returns errNotFound unless the document's link is active
// and none of its folders is trashed, and on Postgres keeps the link and its
// folders from being changed (trashed, moved or deleted) until the
// transaction ends: FOR SHARE, which concurrent editors of documents in the
// same folders share. The rows are locked from the top folder down, the
// order in which deleteTree deletes them, so deleting a folder while its
// document is being edited waits instead of deadlocking (and stalling for
// Postgres's deadlock_timeout before a retry). One
// query reads and locks the whole path; if a folder on it was moved between
// the walk and the lock, the locked rows no longer form the path and the
// query runs again.
func lockLiveDocument(tx *sql.Tx, d rts.Doc) error {
	const lock = " FOR SHARE OF l"
	for attempt := 0; attempt < 5; attempt++ {
		rows, err := tx.Query(`WITH RECURSIVE up(id, d) AS (
			SELECT id, 0 FROM links WHERE volume_id=?1 AND id=?2
			UNION ALL SELECT p.parent_id, up.d+1 FROM links p JOIN up ON p.id=up.id WHERE p.volume_id=?1 AND p.parent_id IS NOT NULL AND p.parent_id<>'' AND up.d<1000)
			SELECT l.id, l.parent_id, l.state FROM links l JOIN up ON l.id=up.id WHERE l.volume_id=?1 ORDER BY up.d DESC`+lock,
			d.VolumeID, d.LinkID)
		if err != nil {
			return err
		}
		type row struct {
			parent string
			state  int
		}
		path := map[string]row{}
		for rows.Next() {
			var id string
			var parent sql.NullString
			var r row
			if err := rows.Scan(&id, &parent, &r.state); err != nil {
				rows.Close()
				return err
			}
			r.parent = parent.String
			path[id] = r
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		if r, ok := path[d.LinkID]; !ok || r.state != stateActive {
			return errNotFound
		}
		complete := true
		for cur, n := d.LinkID, 0; cur != ""; n++ {
			r, ok := path[cur]
			if !ok || n > len(path) {
				complete = false // moved meanwhile (or a cycle): read it again
				break
			}
			if cur != d.LinkID && r.state == stateTrashed {
				return errNotFound
			}
			cur = r.parent
		}
		if complete {
			return nil
		}
	}
	return errors.New("docs: the document's folders kept moving")
}

func (b docsBackend) Commit(d rts.Doc) (string, int, error) {
	// While another server has a room for the document, the commit stops
	// at the first update younger than a few seconds: that server may
	// still be reading it back (rts/peers.go), and folded rows are gone.
	var young int64 = 1 << 62
	if b.s.rts.Shared(d) {
		young = store.Now() - sharedCommitGrace
	}
	return b.commitUpTo(d, young)
}

// commitUpTo folds the pending updates in sequence order, stopping at the
// first one created after young. It folds a prefix only, so the DELETE
// never removes a row it did not fold, whatever the servers' clocks say.
func (b docsBackend) commitUpTo(d rts.Doc, young int64) (string, int, error) {
	var id string
	var folded int
	ctx := store.WithLocks(store.System(context.Background(), "live editing: document updates"), docLockKey(d.LinkID))
	err := b.s.st.TxContext(ctx, func(tx *sql.Tx) error {
		id, folded = "", 0
		// Hold the link, so that a deletion (deleteTree removes the link
		// first, then the document's rows) waits for this commit and then
		// removes it too.
		var one int
		if err := tx.QueryRow(`SELECT 1 FROM links WHERE volume_id=? AND id=? FOR SHARE`, d.VolumeID, d.LinkID).Scan(&one); errors.Is(err, sql.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		if locked, err := docLocked(tx, d); err != nil || locked {
			return err
		}
		// AddUpdates may be storing more updates meanwhile. They take
		// doc_updates:<link> before they insert, so their IDs are higher
		// than every row this reads: the DELETE below removes only rows read
		// here, and the rest stay pending.
		rows, err := tx.Query(`SELECT seq, data, created FROM doc_updates WHERE volume_id=? AND link_id=? ORDER BY seq`, d.VolumeID, d.LinkID)
		if err != nil {
			return err
		}
		var pending [][]byte
		var last int64
		for rows.Next() {
			var q, created int64
			var u []byte
			if err := rows.Scan(&q, &u, &created); err != nil {
				rows.Close()
				return err
			}
			if created > young {
				break
			}
			last = q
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
		folded = len(pending)
		_, err = tx.Exec(`DELETE FROM doc_updates WHERE volume_id=? AND link_id=? AND seq<=?`, d.VolumeID, d.LinkID, last)
		return err
	})
	if err != nil {
		return "", 0, err
	}
	return id, folded, nil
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

// docLockKey names the lock (store.Lock) that the writers of a document's
// commits take: the relay's Commit, the squash steps, the first commit and a
// copy's read. The relay's AddUpdates does not take it, so storing updates
// never waits for a commit.
func docLockKey(linkID string) string { return "doc:" + linkID }

func docLocked(q querier, d rts.Doc) (bool, error) {
	var n int
	err := q.QueryRow(`SELECT COUNT(*) FROM doc_locks WHERE volume_id=? AND link_id=? AND expires>?`, d.VolumeID, d.LinkID, store.Now()).Scan(&n)
	return n > 0, err
}

// copyDocumentData gives a copied document the content of the original: one
// commit holding the original's newest commit and the updates not yet folded
// into it. The copy keeps the original's content key, so the client reads the
// same updates. Comment threads stay with the original.
func copyDocumentData(tx *sql.Tx, fromVolume, fromLink, toVolume, toLink string) error {
	from, to := rts.Doc{VolumeID: fromVolume, LinkID: fromLink}, rts.Doc{VolumeID: toVolume, LinkID: toLink}
	// So that the relay does not fold updates into a new commit between the
	// two reads (docLockKey).
	if err := store.Lock(tx, docLockKey(fromLink)); err != nil {
		return err
	}
	_, data, _, err := latestCommit(tx, from)
	if err != nil {
		return err
	}
	commit := &rts.Commit{}
	if data != nil {
		if commit, err = rts.UnmarshalCommit(data); err != nil {
			return err
		}
	}
	rows, err := tx.Query(`SELECT data FROM doc_updates WHERE volume_id=? AND link_id=? ORDER BY seq`, from.VolumeID, from.LinkID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var u []byte
		if err := rows.Scan(&u); err != nil {
			rows.Close()
			return err
		}
		commit.Updates = append(commit.Updates, u)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	if len(commit.Updates) == 0 {
		return nil // a document nobody wrote in yet
	}
	_, err = insertCommit(tx, to, commit)
	return err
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
	rows, err := c.db().Query(`SELECT id, created FROM doc_commits WHERE volume_id=? AND link_id=? ORDER BY rowid`, d.doc.VolumeID, d.doc.LinkID)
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
		if _, err := c.db().Exec(`INSERT INTO doc_recents(user_id,volume_id,link_id,last_open) VALUES(?,?,?,?)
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
	err = c.db().QueryRow(`SELECT data FROM doc_commits WHERE id=? AND volume_id=? AND link_id=?`,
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
	err = s.st.TxContext(store.WithLocks(c.Context(), docLockKey(d.doc.LinkID)), func(tx *sql.Tx) error {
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
	err = s.st.TxContext(store.WithLocks(c.Context(), docLockKey(d.doc.LinkID)), func(tx *sql.Tx) error {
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
	res, err := c.db().Exec(`DELETE FROM doc_locks WHERE volume_id=? AND link_id=? AND lock_id=?`, d.doc.VolumeID, d.doc.LinkID, req.LockID)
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
	err = s.st.TxContext(store.WithLocks(c.Context(), docLockKey(d.doc.LinkID)), func(tx *sql.Tx) error {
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
// Documents in the trash, or in a trashed folder, are left out.
func (s *Server) recentDocuments(c *ctx) (J, error) {
	rows, err := c.db().Query(`SELECT r.volume_id, r.link_id, r.last_open FROM doc_recents r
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
		a, err := s.volumeAccessIn(c.db(), c.userID, r.volumeID)
		if err != nil {
			continue // access was taken away
		}
		if p, err := a.perms(c.db(), r.linkID); err != nil || p == 0 {
			continue
		}
		if trashed, err := underTrashedFolder(c.db(), r.volumeID, r.linkID); err != nil {
			return nil, err
		} else if trashed {
			continue // kept: restoring the folder brings it back
		}
		shareID, ancestors, err := s.docContext(c.db(), a, r.linkID)
		if err != nil {
			return nil, err
		}
		out = append(out, J{"VolumeID": r.volumeID, "LinkID": r.linkID, "LastOpenTime": r.opened,
			"ContextShareID": shareID, "AncestorIDs": ancestors})
	}
	return J{"RecentDocuments": out}, nil
}

// underTrashedFolder reports whether one of the folders above a link is
// trashed. Trashing a folder marks only the folder, but what is inside it is
// in the trash with it.
func underTrashedFolder(q querier, volumeID, linkID string) (bool, error) {
	var n int
	err := q.QueryRow(`WITH RECURSIVE up(id, d) AS (
		SELECT parent_id, 0 FROM links WHERE volume_id=?1 AND id=?2
		UNION ALL SELECT l.parent_id, up.d+1 FROM links l JOIN up ON l.id=up.id WHERE l.volume_id=?1 AND up.d<1000)
		SELECT COUNT(*) FROM links WHERE volume_id=?1 AND state=?3 AND id IN (SELECT id FROM up)`,
		volumeID, linkID, stateTrashed).Scan(&n)
	return n > 0, err
}

// docContext finds the share through which the caller reaches a link and the
// link's ancestors up to that share's root, nearest first.
func (s *Server) docContext(q querier, a *access, linkID string) (shareID string, ancestors []string, err error) {
	ancestors = []string{}
	cur := linkID
	for depth := 0; depth < 1000; depth++ {
		if cur != linkID {
			ancestors = append(ancestors, cur)
		}
		if !a.owner && a.roots[cur] != 0 {
			err = q.QueryRow(`SELECT s.id FROM shares s JOIN members m ON m.share_id=s.id
				WHERE s.volume_id=? AND s.link_id=? AND m.user_id=? LIMIT 1`, a.volumeID, cur, a.userID).Scan(&shareID)
			return shareID, ancestors, err
		}
		var parent sql.NullString
		if err = q.QueryRow(`SELECT parent_id FROM links WHERE volume_id=? AND id=?`, a.volumeID, cur).Scan(&parent); err != nil {
			return "", nil, err
		}
		if !parent.Valid || parent.String == "" {
			break
		}
		cur = parent.String
	}
	err = q.QueryRow(`SELECT share_id FROM volumes WHERE id=?`, a.volumeID).Scan(&shareID)
	return shareID, ancestors, err
}
