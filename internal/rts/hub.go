package rts

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// Close codes from docs-proto ConnectionCloseReason.
const (
	CloseStaleCommitID     websocket.StatusCode = 3000
	CloseDocumentNotFound  websocket.StatusCode = 3001
	CloseUnauthorized      websocket.StatusCode = 3003
	CloseMaxDUSize         websocket.StatusCode = 3008
	CloseReadOnlyRequired  websocket.StatusCode = 3024
	ClosePolicyViolation   websocket.StatusCode = 1008
	CloseInternalError     websocket.StatusCode = 1011
	CloseNormal            websocket.StatusCode = 1000
	CloseUnsupportedData   websocket.StatusCode = 1003
	CloseMessageHandling   websocket.StatusCode = 3021
	closeSlowConsumer                           = ClosePolicyViolation
	sendQueue                                   = 256
	pingInterval                                = 30 * time.Second
	writeTimeout                                = 15 * time.Second
	maxMessageSize                              = 8 << 20
	maxUpdateSize                               = 2_000_000 // RTSConfig.MAX_DU_SIZE
	defaultCommitInterval                       = 30 * time.Second
	defaultCommitThreshold                      = 100
	// The most update bytes one database write takes from a room's queue
	// (more queued wait for the next write); the first sender's updates
	// always go, however large.
	maxBatchBytes = 8 << 20
	// How often a connection's rights are read again, so that someone whose
	// access was taken away, or who signed out, stops receiving updates, and
	// how old that reading may be when the connection sends updates.
	DefaultRecheckInterval = 30 * time.Second
	DefaultWriteRecheck    = 5 * time.Second
	maxFailedChecks        = 5 // rights checks in a row that may fail to answer

	// One token can be used for any number of connections while it is valid,
	// and a public link's visitors need no account: connections are counted
	// so that nobody can exhaust the server's memory by opening them. As in
	// the office relay (internal/officerelay).
	DefaultMaxRoomConns     = 64  // connections to one document
	DefaultMaxUserConns     = 32  // connections of one signed-in user, to all documents
	DefaultMaxShareURLConns = 128 // connections through one public link, to all its documents
	// Connections to one document through public links, all links together:
	// the rest of the room is kept for signed-in users, so that visitors of
	// a link cannot lock the owner and the editors out of their document.
	DefaultMaxRoomPublicConns = DefaultMaxRoomConns / 2
)

// ErrRevoked is what Hub.Check returns when the holder of a token may no
// longer open the document at all, or their session has ended.
var ErrRevoked = errors.New("rts: access revoked")

// Doc names a document: a file link in a volume.
type Doc struct{ VolumeID, LinkID string }

// Backend stores what the relay produces. Everything it is given is
// ciphertext in docs-proto framing.
type Backend interface {
	// LatestCommit returns the ID of the newest commit, "" when there is none.
	LatestCommit(d Doc) (string, error)
	// PendingUpdates returns the updates received since the newest commit.
	PendingUpdates(d Doc) ([][]byte, error)
	// AddUpdates stores updates durably. The senders are acknowledged after it returns.
	AddUpdates(d Doc, updates [][]byte) error
	// Commit folds the pending updates into a new commit and returns its ID
	// and how many updates it folded. It returns "" when there is nothing to
	// commit or the document is locked for squashing. The relay calls it
	// while AddUpdates may be storing more updates of the same document:
	// those it does not fold stay pending.
	Commit(d Doc) (id string, folded int, err error)
}

// Hub holds the rooms: one per document with someone connected.
type Hub struct {
	backend Backend
	log     *slog.Logger

	// CommitInterval is how long updates may wait before they are committed.
	CommitInterval time.Duration
	// CommitThreshold commits as soon as this many updates are pending.
	CommitThreshold int

	// Check reads the rights behind a connection's token again and returns
	// the permissions the holder has now, or ErrRevoked when they may not
	// read the document any more (or their session ended). It is asked when
	// a connection opens, every RecheckInterval while it is open, and before
	// taking updates when the last reading is older than WriteRecheck. A
	// connection that lost read access is closed as unauthorized (the editor
	// does not reconnect); one that lost write access is closed with "read
	// only mode required" (the editor reopens read-only). Any other error
	// leaves the connection as it is until the next check, five times in a
	// row at most, and then closes it as an internal error, which the editor
	// retries; so does an error when the connection opens. Nil: never
	// checked again.
	Check           func(*Claims) (int, error)
	RecheckInterval time.Duration
	WriteRecheck    time.Duration

	// Connection limits; see the defaults.
	MaxRoomConns       int
	MaxRoomPublicConns int
	MaxUserConns       int
	MaxShareURLConns   int

	// Peers relays to the same documents' rooms on other servers sharing
	// the database (see peers.go). Nil: this server is alone.
	Peers Peers

	mu     sync.Mutex
	rooms  map[Doc]*room
	holder map[string]int // connections per holder (connHolder), in all rooms
}

// NewHub creates a hub.
func NewHub(b Backend, log *slog.Logger) *Hub {
	return &Hub{backend: b, log: log, rooms: map[Doc]*room{}, holder: map[string]int{},
		CommitInterval: defaultCommitInterval, CommitThreshold: defaultCommitThreshold,
		RecheckInterval: DefaultRecheckInterval, WriteRecheck: DefaultWriteRecheck,
		MaxRoomConns: DefaultMaxRoomConns, MaxRoomPublicConns: DefaultMaxRoomPublicConns,
		MaxUserConns: DefaultMaxUserConns, MaxShareURLConns: DefaultMaxShareURLConns}
}

// connHolder is who a connection is counted against, and how many that one
// may have open: the signed-in user, else the public link.
func (h *Hub) connHolder(c *Claims) (string, int) {
	if c.UserID != "" {
		return "user:" + c.UserID, h.MaxUserConns
	}
	return "url:" + c.ShareURLID, h.MaxShareURLConns
}

type room struct {
	hub   *Hub
	doc   Doc
	mu    sync.Mutex // serialises joins, the storing and relaying of updates, and the last editor's commit
	conns map[*conn]bool
	// shared: another server has a room for this document (peers.go).
	shared atomic.Bool
	// pending counts updates not yet committed; timer commits them.
	pending int
	timer   *time.Timer

	// Updates waiting to be stored, in the order they arrived, and whether
	// a writer is storing them (see updates).
	qmu     sync.Mutex
	queue   []*batch
	writing bool

	// commitMu runs one commit at a time; committing is set while one
	// that the update path started is running (rm.mu guards it).
	commitMu   sync.Mutex
	committing bool
}

// A batch is the updates of one client message, waiting to be stored.
type batch struct {
	from    *conn
	updates [][]byte
	uuids   []string
	size    int
	done    chan error
}

type conn struct {
	id     string
	claims *Claims
	ws     *websocket.Conn
	out    chan []byte
	cancel context.CancelFunc
	closed sync.Once
	done   chan struct{} // closed once a close this side started has finished

	authMu  sync.Mutex // guards the fields below
	checked time.Time  // when the rights were last read
	failed  int        // checks in a row that failed to answer
	revoked bool

	// sent holds the sequence numbers of the pending updates the
	// connection has been sent (or sent itself), when the backend numbers
	// them (PeerBackend), so that updates from other servers are not sent
	// twice. Guarded by the room's lock; emptied at each commit.
	sent map[int64]bool
}

func newConnID() string {
	b := make([]byte, 12)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// enqueue queues a binary message. A client that cannot keep up is dropped:
// it reconnects and catches up from the stored commit and updates.
func (c *conn) enqueue(msg []byte) {
	select {
	case c.out <- msg:
	default:
		c.close(closeSlowConsumer, "Client is not reading fast enough")
	}
}

func (c *conn) close(code websocket.StatusCode, reason string) {
	c.closed.Do(func() {
		c.done = make(chan struct{})
		go func() {
			c.ws.Close(code, reason)
			c.cancel()
			close(c.done)
		}()
	})
}

// recheck reads the connection's rights again if they were last read more
// than maxAge ago, and reports whether the connection may go on. One that may
// no longer read the document, or that connected with write access it no
// longer has, is closed.
func (h *Hub) recheck(c *conn, maxAge time.Duration) bool {
	if h.Check == nil {
		return true
	}
	c.authMu.Lock()
	defer c.authMu.Unlock()
	if c.revoked {
		return false
	}
	now := time.Now()
	if !c.checked.IsZero() && now.Sub(c.checked) < maxAge {
		return true
	}
	perms, err := h.Check(c.claims)
	if err != nil && !errors.Is(err, ErrRevoked) {
		// Such as a busy database: asked again next time. Not for ever, and
		// not when the connection opens: a connection whose rights cannot be
		// read is closed, with a code the editor retries.
		h.log.Warn("rts rights check", "err", err)
		if c.failed++; c.failed < maxFailedChecks && !c.checked.IsZero() {
			return true
		}
		c.revoked = true
		c.close(CloseInternalError, "Internal error")
		return false
	}
	c.checked, c.failed = now, 0
	switch {
	case err != nil:
		c.revoked = true
		c.close(CloseUnauthorized, "Access to the document changed")
		return false
	case c.claims.CanWrite() && perms&2 == 0:
		c.revoked = true
		c.close(CloseReadOnlyRequired, "Read only mode required")
		return false
	}
	return true
}

func serverEvent(typ int, content any) *Event {
	var b []byte
	if content != nil {
		b, _ = json.Marshal(content)
	}
	return &Event{Type: typ, Content: b, Version: ServerEventVersion, Timestamp: uint64(time.Now().UnixMilli())}
}

// Serve upgrades the request to a websocket and runs the connection until it
// ends. The caller has verified the token in claims.
func (h *Hub) Serve(w http.ResponseWriter, r *http.Request, claims *Claims) {
	// The client offers its app version as the only subprotocol and browsers
	// fail the handshake unless it is echoed. The token, not a cookie,
	// authenticates, so any origin may connect: the editor runs on the docs
	// host and the relay on docs-rts.
	var protos []string
	for _, v := range r.Header.Values("Sec-WebSocket-Protocol") {
		for _, p := range strings.Split(v, ",") {
			if p = strings.TrimSpace(p); p != "" {
				protos = append(protos, p)
			}
		}
	}
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: protos, InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(maxMessageSize)
	ctx, cancel := context.WithCancel(context.Background())
	c := &conn{id: newConnID(), claims: claims, ws: ws, out: make(chan []byte, sendQueue), cancel: cancel}
	defer cancel()
	// Let a close this side started send its close frame before the
	// connection is torn down.
	defer func() {
		c.closed.Do(func() {})
		if c.done != nil {
			<-c.done
		}
	}()

	// The token may be up to TokenTTL old: read the rights behind it now.
	if !h.recheck(c, 0) {
		return
	}
	doc := Doc{claims.VolumeID, claims.LinkID}
	rm, err := h.join(doc, c)
	if err != nil {
		code, reason := CloseInternalError, "Internal error"
		if errors.Is(err, errStale) {
			code, reason = CloseStaleCommitID, "Stale commit ID"
		} else if errors.Is(err, errFull) {
			code, reason = ClosePolicyViolation, "Too many connections"
		} else {
			h.log.Error("rts join", "err", err)
		}
		ws.Close(code, reason)
		return
	}
	defer h.leave(rm, c)

	go c.writeLoop(ctx)
	go h.recheckLoop(ctx, c)
	for {
		typ, data, err := ws.Read(ctx)
		if err != nil {
			return
		}
		if typ != websocket.MessageBinary {
			c.close(CloseUnsupportedData, "Binary messages only")
			return
		}
		msg, err := UnmarshalClientMessage(data)
		if err != nil {
			c.close(CloseMessageHandling, "Malformed message")
			return
		}
		if len(msg.Updates) > 0 {
			if !claims.CanWrite() {
				c.close(CloseReadOnlyRequired, "Read only mode required")
				return
			}
			if !h.recheck(c, h.WriteRecheck) {
				return
			}
			if err := rm.updates(c, msg.Updates); err != nil {
				if errors.Is(err, errTooBig) {
					c.close(CloseMaxDUSize, "Document update too large")
				} else {
					h.log.Error("rts updates", "err", err)
					c.close(CloseInternalError, "Internal error")
				}
				return
			}
		}
		if len(msg.Events) > 0 {
			if !h.recheck(c, h.WriteRecheck) {
				return
			}
			rm.events(c, msg.Events)
		}
	}
}

// recheckLoop reads the connection's rights again every RecheckInterval, on
// its own so that a slow database does not hold up the connection's writes.
func (h *Hub) recheckLoop(ctx context.Context, c *conn) {
	if h.Check == nil {
		return
	}
	t := time.NewTicker(h.RecheckInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if !h.recheck(c, 0) {
				return
			}
		}
	}
}

func (c *conn) writeLoop(ctx context.Context) {
	ping := time.NewTicker(pingInterval)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case msg := <-c.out:
			wctx, cancel := context.WithTimeout(ctx, writeTimeout)
			err := c.ws.Write(wctx, websocket.MessageBinary, msg)
			cancel()
			if err != nil {
				c.close(CloseNormal, "")
				return
			}
		case <-ping.C:
			pctx, cancel := context.WithTimeout(ctx, writeTimeout)
			err := c.ws.Ping(pctx)
			cancel()
			if err != nil {
				c.close(CloseNormal, "")
				return
			}
		}
	}
}

var (
	errStale  = errors.New("rts: stale commit")
	errTooBig = errors.New("rts: update too large")
	errFull   = errors.New("rts: too many connections")
)

func (h *Hub) room(doc Doc) *room {
	h.mu.Lock()
	rm := h.rooms[doc]
	opened := rm == nil
	if opened {
		rm = &room{hub: h, doc: doc, conns: map[*conn]bool{}}
		h.rooms[doc] = rm
	}
	h.mu.Unlock()
	if opened && h.Peers != nil {
		h.Peers.Hello(doc)
	}
	return rm
}

// join adds a connection to its document's room and sends it what it is
// missing: the updates since its commit, then the ready and caught-up events.
func (h *Hub) join(doc Doc, c *conn) (*room, error) {
	for {
		rm := h.room(doc)
		rm.mu.Lock()
		h.mu.Lock()
		live := h.rooms[doc] == rm
		h.mu.Unlock()
		if !live { // emptied and removed while we waited
			rm.mu.Unlock()
			continue
		}
		holder, most := h.connHolder(c.claims)
		h.mu.Lock()
		full := len(rm.conns) >= h.MaxRoomConns || h.holder[holder] >= most ||
			(c.claims.UserID == "" && rm.publicConns() >= h.MaxRoomPublicConns)
		if !full {
			h.holder[holder]++ // taken back by leave
		}
		h.mu.Unlock()
		err := errFull
		if !full {
			if err = rm.admit(c); err != nil {
				h.release(holder)
			}
		}
		rm.mu.Unlock()
		if err != nil {
			h.leave(rm, nil)
			return nil, err
		}
		return rm, nil
	}
}

func (rm *room) admit(c *conn) error {
	b := rm.hub.backend
	latest, err := b.LatestCommit(rm.doc)
	if err != nil {
		return err
	}
	if latest != c.claims.CommitID {
		return errStale
	}
	var pending [][]byte
	c.sent = map[int64]bool{}
	if pb, ok := b.(PeerBackend); ok {
		var seqs []int64
		seqs, pending, err = pb.PendingSeq(rm.doc)
		for _, q := range seqs {
			c.sent[q] = true
		}
	} else {
		pending, err = b.PendingUpdates(rm.doc)
	}
	if err != nil {
		return err
	}
	// A commit outside this room (CommitNow, a squash) may have landed
	// between the two reads and taken the pending updates with it.
	if again, err := b.LatestCommit(rm.doc); err != nil {
		return err
	} else if again != latest {
		return errStale
	}
	rm.pending = len(pending)
	if len(pending) > 0 {
		c.out <- MarshalServerUpdates(pending)
	}
	userIdentifier, idType := c.claims.UserID, "user"
	if c.claims.ShareURLID != "" {
		userIdentifier, idType = c.claims.ShareURLID, "share-url"
	}
	c.out <- MarshalServerEvents(
		serverEvent(EventServerReady, map[string]any{"connectionId": c.id, "clientUpgradeRecommended": false, "clientUpgradeRequired": false}),
		serverEvent(EventServerSentEverything, map[string]any{"userIdentifier": userIdentifier, "userIdentifierType": idType, "connectionId": c.id}),
	)
	// Ask everyone already here to announce their presence to the newcomer.
	others := MarshalServerEvents(serverEvent(EventServerRequestsState, nil))
	for o := range rm.conns {
		o.enqueue(others)
	}
	rm.conns[c] = true
	return nil
}

// leave removes a connection. The last one out commits what is pending and
// closes the room. The room stays listed until the commit is done, so that a
// join in the meantime waits for it (and then finds its commit stale) rather
// than opening a new room that reads the commit before it lands and the
// pending updates after: that join would show the document empty.
func (h *Hub) leave(rm *room, c *conn) {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	if c != nil && rm.conns[c] {
		delete(rm.conns, c)
		holder, _ := h.connHolder(c.claims)
		h.release(holder)
	}
	if len(rm.conns) > 0 {
		return
	}
	if rm.timer != nil {
		rm.timer.Stop()
		rm.timer = nil
	}
	if rm.pending > 0 {
		id, _, err := h.backend.Commit(rm.doc)
		if err != nil {
			h.log.Error("rts commit", "err", err)
		}
		if id != "" && rm.shared.Load() && h.Peers != nil {
			h.Peers.Commit(rm.doc, id)
		}
	}
	h.mu.Lock()
	if h.rooms[rm.doc] == rm {
		delete(h.rooms, rm.doc)
	}
	h.mu.Unlock()
}

// publicConns counts the room's connections through public links. The
// caller holds rm.mu.
func (rm *room) publicConns() int {
	n := 0
	for c := range rm.conns {
		if c.claims.UserID == "" {
			n++
		}
	}
	return n
}

// release gives back one of a holder's connections.
func (h *Hub) release(holder string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.holder[holder]--; h.holder[holder] <= 0 {
		delete(h.holder, holder)
	}
}

// updates stores a client's updates, then relays them to the room and
// acknowledges them. Updates that arrive while the room's previous ones are
// being written wait and are stored together in the next write (group
// commit): a room takes one database transaction per round, not one per
// message, so a slow write delays the updates behind it by one round instead
// of piling them up. Every update is durable before it is acknowledged or
// relayed, and a room's updates are stored, relayed and acknowledged in the
// order they arrived. It returns once the updates are stored, so one
// connection's messages are handled one after the other.
func (rm *room) updates(from *conn, updates [][]byte) error {
	b := &batch{from: from, updates: updates, uuids: make([]string, len(updates)), done: make(chan error, 1)}
	for i, u := range updates {
		if len(u) > maxUpdateSize {
			return errTooBig
		}
		id, err := UpdateUUID(u)
		if err != nil {
			return err
		}
		b.uuids[i] = id
		b.size += len(u)
	}
	rm.qmu.Lock()
	rm.queue = append(rm.queue, b)
	lead := !rm.writing
	rm.writing = true
	rm.qmu.Unlock()
	if lead {
		rm.write(b)
	}
	return <-b.done
}

// write stores the queued updates, a round at a time, until the queue is
// empty. A sender that found no write running writes itself, in its own
// goroutine, until its own updates are stored; then a new goroutine takes
// over what queued meanwhile, so that the sender can read its next message.
func (rm *room) write(own *batch) {
	for {
		rm.qmu.Lock()
		if own != nil && len(own.done) > 0 && len(rm.queue) > 0 {
			rm.qmu.Unlock()
			go rm.write(nil)
			return
		}
		n, size := 0, 0
		for n < len(rm.queue) && (n == 0 || size+rm.queue[n].size <= maxBatchBytes) {
			size += rm.queue[n].size
			n++
		}
		if n == 0 {
			rm.writing = false
			rm.qmu.Unlock()
			return
		}
		round := rm.queue[:n:n]
		rm.queue = rm.queue[n:]
		rm.qmu.Unlock()

		var all [][]byte
		for _, b := range round {
			all = append(all, b.updates...)
		}
		// Under the room's lock, so that a connection joining reads either
		// the stored updates or gets them relayed, never neither nor both.
		rm.mu.Lock()
		var seqs []int64
		var err error
		if pb, ok := rm.hub.backend.(PeerBackend); ok {
			if seqs, err = pb.AddUpdatesSeq(rm.doc, all); err == nil && len(seqs) != len(all) {
				err = errors.New("rts: backend numbered the updates wrongly")
			}
		} else {
			err = rm.hub.backend.AddUpdates(rm.doc, all)
		}
		if err == nil {
			at := 0
			for _, b := range round {
				var own []int64
				if seqs != nil {
					own = seqs[at : at+len(b.updates)]
					for _, q := range own {
						if rm.conns[b.from] {
							b.from.sent[q] = true
						}
					}
				}
				at += len(b.updates)
				rm.deliver(own, b.updates, b.from)
				b.from.enqueue(MarshalServerAcks(b.uuids...))
			}
			rm.pending += len(all)
			if rm.pending >= rm.hub.CommitThreshold {
				rm.startCommitLocked()
			} else if rm.timer == nil {
				rm.timer = time.AfterFunc(rm.hub.CommitInterval, rm.commit)
			}
		}
		rm.mu.Unlock()
		for _, b := range round {
			b.done <- err
		}
	}
}

func (rm *room) events(from *conn, events []*Event) {
	var relay []*Event
	for _, e := range events {
		switch e.Type {
		case EventPresence, EventComment, EventRequestState:
			relay = append(relay, e)
		case EventDebugCommit:
			// A database write: not for viewers or public-link readers.
			if from.claims.CanWrite() {
				rm.commit()
			}
		}
	}
	if len(relay) == 0 {
		return
	}
	msg := MarshalServerEvents(relay...)
	rm.mu.Lock()
	defer rm.mu.Unlock()
	for o := range rm.conns {
		if o != from {
			o.enqueue(msg)
		}
	}
	if rm.shared.Load() && rm.hub.Peers != nil {
		rm.hub.Peers.Events(rm.doc, msg)
	}
}

// startCommitLocked starts a commit of the pending updates in the
// background, unless one the update path started is still running: a commit
// reads and rewrites the whole document, and the room keeps storing and
// relaying updates meanwhile. The caller holds rm.mu.
func (rm *room) startCommitLocked() {
	if rm.committing {
		return
	}
	rm.committing = true
	go func() {
		rm.commit()
		rm.mu.Lock()
		rm.committing = false
		rm.mu.Unlock()
	}()
}

// commit folds the pending updates into a new commit and announces it. It
// does not hold rm.mu while the commit is written, so updates go on being
// stored meanwhile; a connection that joins while it is written reads the
// commit ID twice and is told its commit is stale if it changed (admit).
func (rm *room) commit() {
	rm.commitMu.Lock()
	defer rm.commitMu.Unlock()
	rm.mu.Lock()
	if rm.timer != nil {
		rm.timer.Stop()
		rm.timer = nil
	}
	pending := rm.pending
	rm.mu.Unlock()
	if pending == 0 {
		return
	}
	id, folded, err := rm.hub.backend.Commit(rm.doc)
	if err != nil {
		rm.hub.log.Error("rts commit", "err", err)
	}
	rm.mu.Lock()
	defer rm.mu.Unlock()
	if id != "" {
		rm.pending = max(rm.pending-folded, 0)
		rm.announce(id)
	}
	if (id == "" || rm.pending > 0) && rm.timer == nil && len(rm.conns) > 0 {
		// Locked for squashing, failed, or updates came in meanwhile: try
		// again later.
		rm.timer = time.AfterFunc(rm.hub.CommitInterval, rm.commit)
	}
}

// announce tells the room's editors, and the document's rooms on other
// servers, about a new commit. The caller holds rm.mu.
func (rm *room) announce(commitID string) {
	rm.announceLocal(commitID)
	if rm.shared.Load() && rm.hub.Peers != nil {
		rm.hub.Peers.Commit(rm.doc, commitID)
	}
}

func (rm *room) announceLocal(commitID string) {
	msg := MarshalServerEvents(serverEvent(EventCommitUpdated,
		map[string]any{"commitId": commitID, "volumeId": rm.doc.VolumeID, "linkId": rm.doc.LinkID}))
	for o := range rm.conns {
		o.enqueue(msg)
		// What the commit folded is no longer pending; what it did not
		// may be sent again by a resend, which is harmless.
		clear(o.sent)
	}
}

// CommitNow commits a document's pending updates and tells its room, if it
// has one, about the new commit.
func (h *Hub) CommitNow(doc Doc) {
	h.mu.Lock()
	rm := h.rooms[doc]
	h.mu.Unlock()
	if rm != nil {
		rm.mu.Lock()
		rm.pending = max(rm.pending, 1)
		rm.mu.Unlock()
		rm.commit()
		return
	}
	id, _, err := h.backend.Commit(doc)
	if err != nil {
		h.log.Error("rts commit", "err", err)
	}
	if id != "" && h.Peers != nil {
		h.Peers.Commit(doc, id)
	}
}

// Announce tells the connected editors of a document that it has a new
// commit, after a squash made one outside the relay.
func (h *Hub) Announce(doc Doc, commitID string) {
	if h.Peers != nil {
		h.Peers.Commit(doc, commitID)
	}
	rm := h.existing(doc)
	if rm == nil {
		return
	}
	rm.mu.Lock()
	rm.announceLocal(commitID)
	rm.mu.Unlock()
}

// Disconnect closes every connection to a document, for example when it is
// deleted or its sharing changes, on every server.
func (h *Hub) Disconnect(doc Doc, code websocket.StatusCode, reason string) {
	if h.Peers != nil {
		h.Peers.Disconnect(doc, code, reason)
	}
	h.disconnectLocal(doc, code, reason)
}

func (h *Hub) disconnectLocal(doc Doc, code websocket.StatusCode, reason string) {
	rm := h.existing(doc)
	if rm == nil {
		return
	}
	rm.mu.Lock()
	rm.closeAll(code, reason)
	rm.mu.Unlock()
}
