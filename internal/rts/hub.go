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
	defaultRecheckInterval                      = 30 * time.Second
	defaultCommitThreshold                      = 100
)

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
	// Commit folds the pending updates into a new commit and returns its ID.
	// It returns "" when there is nothing to commit or the document is
	// locked for squashing.
	Commit(d Doc) (string, error)
}

// Hub holds the rooms: one per document with someone connected.
type Hub struct {
	backend Backend
	log     *slog.Logger

	// CommitInterval is how long updates may wait before they are committed.
	CommitInterval time.Duration
	// CommitThreshold commits as soon as this many updates are pending.
	CommitThreshold int
	// Allowed, when set, tells whether the holder of a connection's token
	// may still use it: the token was checked when it was issued, but the
	// connection outlives it, and access can be taken away meanwhile (a
	// share member removed, a member out of the organization). It is asked
	// before the connection joins and every RecheckInterval after; a
	// connection it refuses is closed with CloseUnauthorized.
	Allowed         func(*Claims) bool
	RecheckInterval time.Duration

	mu    sync.Mutex
	rooms map[Doc]*room
}

// NewHub creates a hub.
func NewHub(b Backend, log *slog.Logger) *Hub {
	return &Hub{backend: b, log: log, rooms: map[Doc]*room{},
		CommitInterval: defaultCommitInterval, CommitThreshold: defaultCommitThreshold, RecheckInterval: defaultRecheckInterval}
}

type room struct {
	hub   *Hub
	doc   Doc
	mu    sync.Mutex // serialises joins, updates and commits
	conns map[*conn]bool
	// pending counts updates not yet committed; timer commits them.
	pending int
	timer   *time.Timer
}

type conn struct {
	id     string
	claims *Claims
	ws     *websocket.Conn
	out    chan []byte
	cancel context.CancelFunc
	closed sync.Once
	done   chan struct{} // closed once a close this side started has finished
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

	if h.Allowed != nil && !h.Allowed(claims) {
		ws.Close(CloseUnauthorized, "Access removed")
		return
	}
	doc := Doc{claims.VolumeID, claims.LinkID}
	rm, err := h.join(doc, c)
	if err != nil {
		code, reason := CloseInternalError, "Internal error"
		if errors.Is(err, errStale) {
			code, reason = CloseStaleCommitID, "Stale commit ID"
		} else {
			h.log.Error("rts join", "err", err)
		}
		ws.Close(code, reason)
		return
	}
	defer h.leave(rm, c)

	go c.writeLoop(ctx)
	if h.Allowed != nil {
		go h.recheck(ctx, c)
	}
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
			rm.events(c, msg.Events)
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
)

func (h *Hub) room(doc Doc) *room {
	h.mu.Lock()
	defer h.mu.Unlock()
	rm := h.rooms[doc]
	if rm == nil {
		rm = &room{hub: h, doc: doc, conns: map[*conn]bool{}}
		h.rooms[doc] = rm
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
		err := rm.admit(c)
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
	pending, err := b.PendingUpdates(rm.doc)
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
	if c != nil {
		delete(rm.conns, c)
	}
	if len(rm.conns) > 0 {
		return
	}
	if rm.timer != nil {
		rm.timer.Stop()
		rm.timer = nil
	}
	if rm.pending > 0 {
		if _, err := h.backend.Commit(rm.doc); err != nil {
			h.log.Error("rts commit", "err", err)
		}
	}
	h.mu.Lock()
	if h.rooms[rm.doc] == rm {
		delete(h.rooms, rm.doc)
	}
	h.mu.Unlock()
}

func (rm *room) updates(from *conn, updates [][]byte) error {
	uuids := make([]string, len(updates))
	for i, u := range updates {
		if len(u) > maxUpdateSize {
			return errTooBig
		}
		id, err := UpdateUUID(u)
		if err != nil {
			return err
		}
		uuids[i] = id
	}
	rm.mu.Lock()
	defer rm.mu.Unlock()
	if err := rm.hub.backend.AddUpdates(rm.doc, updates); err != nil {
		return err
	}
	relay := MarshalServerUpdates(updates)
	for o := range rm.conns {
		if o != from {
			o.enqueue(relay)
		}
	}
	from.enqueue(MarshalServerAcks(uuids...))
	rm.pending += len(updates)
	if rm.pending >= rm.hub.CommitThreshold {
		rm.commitLocked()
	} else if rm.timer == nil {
		rm.timer = time.AfterFunc(rm.hub.CommitInterval, rm.commit)
	}
	return nil
}

func (rm *room) events(from *conn, events []*Event) {
	var relay []*Event
	for _, e := range events {
		switch e.Type {
		case EventPresence, EventComment, EventRequestState:
			relay = append(relay, e)
		case EventDebugCommit:
			rm.commit()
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
}

func (rm *room) commit() {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	rm.commitLocked()
}

func (rm *room) commitLocked() {
	if rm.timer != nil {
		rm.timer.Stop()
		rm.timer = nil
	}
	if rm.pending == 0 {
		return
	}
	id, err := rm.hub.backend.Commit(rm.doc)
	if err != nil {
		rm.hub.log.Error("rts commit", "err", err)
	}
	if id == "" {
		// Locked for squashing, or failed: try again later.
		if len(rm.conns) > 0 {
			rm.timer = time.AfterFunc(rm.hub.CommitInterval, rm.commit)
		}
		return
	}
	rm.pending = 0
	rm.announce(id)
}

func (rm *room) announce(commitID string) {
	msg := MarshalServerEvents(serverEvent(EventCommitUpdated,
		map[string]any{"commitId": commitID, "volumeId": rm.doc.VolumeID, "linkId": rm.doc.LinkID}))
	for o := range rm.conns {
		o.enqueue(msg)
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
		rm.commitLocked()
		rm.mu.Unlock()
		return
	}
	if _, err := h.backend.Commit(doc); err != nil {
		h.log.Error("rts commit", "err", err)
	}
}

// Announce tells the connected editors of a document that it has a new
// commit, after a squash made one outside the relay.
func (h *Hub) Announce(doc Doc, commitID string) {
	h.mu.Lock()
	rm := h.rooms[doc]
	h.mu.Unlock()
	if rm == nil {
		return
	}
	rm.mu.Lock()
	rm.announce(commitID)
	rm.mu.Unlock()
}

// Disconnect closes every connection to a document, for example when it is
// deleted or its sharing changes.
func (h *Hub) Disconnect(doc Doc, code websocket.StatusCode, reason string) {
	h.mu.Lock()
	rm := h.rooms[doc]
	h.mu.Unlock()
	if rm == nil {
		return
	}
	rm.mu.Lock()
	for c := range rm.conns {
		c.close(code, reason)
	}
	rm.mu.Unlock()
}

// recheck closes the connection once Allowed refuses its token.
func (h *Hub) recheck(ctx context.Context, c *conn) {
	every := h.RecheckInterval
	if every <= 0 {
		every = defaultRecheckInterval
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if !h.Allowed(c.claims) {
				c.close(CloseUnauthorized, "Access removed")
				return
			}
		}
	}
}
