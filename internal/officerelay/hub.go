// Package officerelay relays end-to-end encrypted messages between the
// browsers co-editing one office file (.xlsx, .docx, .pptx) in the web app.
//
// The browsers encrypt every message with a key derived from the file's
// content session key, which the server never has. The relay only gives each
// message a sequence number, keeps it until a writer saves a revision that
// contains it (a checkpoint), and forwards it. See docs/office-relay.md.
//
// A room's state (members, sequence counter, checkpoint, log) is kept by a
// Backend (backend.go), so that its connections can be spread over several
// servers; the Hub keeps this server's connections and gives each what
// happens in its room.
package officerelay

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
)

// Defaults for the Hub's limits.
const (
	DefaultMaxMessage    = 4 << 20  // length of d in an "m" message
	DefaultMaxPresence   = 64 << 10 // length of d in a "p" message
	DefaultMaxLogBytes   = 64 << 20 // total length of d in a room's log
	DefaultMaxLogEntries = 20000
	DefaultRetention     = 24 * time.Hour
	// One person filling many rooms' logs, or opening many connections that
	// each get a room's whole log in their welcome, must not exhaust the
	// server's memory.
	DefaultMaxTotalLogBytes = 512 << 20 // total length of d in all rooms' logs (the server: of one volume)
	DefaultMaxRoomConns     = 64        // connections to one room
	DefaultMaxUserConns     = 32        // connections of one user, to all rooms
	// How often a connection's rights are read again, so that someone whose
	// access was taken away, or who signed out, stops receiving edits, and
	// how old that reading may be when the connection sends an edit.
	DefaultRecheckInterval = 30 * time.Second
	DefaultWriteRecheck    = 5 * time.Second
	// Presence (cursors, selections) is relayed to everyone else in the
	// room, viewers included, and is not kept: a connection may send this
	// much of it per second, with bursts of twice that. More is dropped, so
	// that one connection cannot flood the others until the relay closes
	// them as too slow.
	DefaultPresenceRate = 256 << 10
	// A backend shared by several servers drops a member whose server has
	// not touched it for a few of these (the server stopped).
	DefaultTouchInterval = 10 * time.Second
	maxRevLength         = 256
	sendQueue            = 256
	maxFailedChecks      = 5 // rights checks in a row that may fail to answer
)

// Error codes sent as {"t":"error","code":...}.
const (
	ErrReadOnly      = "read-only"
	ErrTooLarge      = "too-large"
	ErrLogFull       = "log-full"
	ErrBadCheckpoint = "bad-checkpoint"
	ErrBadMessage    = "bad-message"
	ErrTooFast       = "too-fast"
)

// ErrRevoked is what a Session's Check returns when the user may no longer
// open the file at all.
var ErrRevoked = errors.New("officerelay: access revoked")

// Session is one connection to open: who connects to which file, and how the
// hub asks the caller about that again later.
type Session struct {
	Key    Key
	UserID string
	Name   string
	Write  bool
	// Check reads the user's rights again: whether they may still change the
	// file, or ErrRevoked when they may not even read it (or signed out).
	// The connection is closed when either differs from what it started
	// with; the editor then reopens the file. Any other error leaves the
	// connection as it is until the next check, five times in a row at
	// most. Nil: never checked again.
	Check func() (write bool, err error)
	// ValidRev reports whether rev names a stored revision of this file. A
	// checkpoint with any other revision is refused, so that no editor can
	// point the others at another file. Nil: any revision.
	ValidRev func(rev string) bool
}

// Key names a room: one file.
type Key struct{ VolumeID, LinkID string }

// Member is one connection as the others see it.
type Member struct {
	ID    int    `json:"id"`
	User  string `json:"user"`
	Name  string `json:"name"`
	Write bool   `json:"write"`
}

// Hub holds this server's connections, by room. Its fields may be changed
// before the first connection, for tests.
type Hub struct {
	Now           func() time.Time
	MaxMessage    int
	MaxPresence   int
	MaxLogBytes   int
	MaxLogEntries int
	PingInterval  time.Duration
	WriteTimeout  time.Duration
	// See the defaults.
	MaxTotalLogBytes int64
	MaxRoomConns     int
	MaxUserConns     int
	RecheckInterval  time.Duration
	WriteRecheck     time.Duration
	PresenceRate     int           // bytes of presence per second and connection
	TouchInterval    time.Duration // how often a connection tells the backend it is still there

	backend Backend

	mu        sync.Mutex
	rooms     map[Key]*room
	userConns map[string]int // user ID -> connections, in all rooms
}

// NewHub creates a hub with the default limits and its rooms in b. A
// Memory backend delivers to this hub; any other backend's events are given
// to Deliver by its owner.
func NewHub(b Backend) *Hub {
	h := &Hub{
		Now: time.Now, backend: b,
		MaxMessage: DefaultMaxMessage, MaxPresence: DefaultMaxPresence,
		MaxLogBytes: DefaultMaxLogBytes, MaxLogEntries: DefaultMaxLogEntries,
		PingInterval: 30 * time.Second, WriteTimeout: time.Minute,
		MaxTotalLogBytes: DefaultMaxTotalLogBytes, MaxRoomConns: DefaultMaxRoomConns, MaxUserConns: DefaultMaxUserConns,
		RecheckInterval: DefaultRecheckInterval, WriteRecheck: DefaultWriteRecheck, PresenceRate: DefaultPresenceRate,
		TouchInterval: DefaultTouchInterval,
		rooms:         map[Key]*room{}, userConns: map[string]int{},
	}
	if m, ok := b.(*Memory); ok {
		m.deliver = h.Deliver
	}
	return h
}

func (h *Hub) limits() Limits {
	return Limits{MaxRoomConns: h.MaxRoomConns, MaxLogEntries: h.MaxLogEntries, MaxLogBytes: h.MaxLogBytes, MaxTotalLogBytes: h.MaxTotalLogBytes}
}

// room is this server's connections to one file.
type room struct {
	key   Key
	users int // guarded by Hub.mu: connections joining or joined

	mu    sync.Mutex // guards conns and the connections' delivery state
	conns map[*conn]bool
}

type conn struct {
	m   Member
	out chan []byte
	// Delivery (guarded by the room's lock): a connection gets what
	// happens in the room from its own join on (seen), and once its
	// welcome is queued (ready); what comes between waits in held.
	nonce string
	seen  bool
	ready bool
	held  [][]byte

	drop func(reason string) // closes the connection from this side
	once sync.Once

	// The presence allowance (Hub.PresenceRate): bytes left, and when it
	// was last topped up. Used by the connection's read loop only.
	pBudget float64
	pAt     time.Time

	key      Key
	check    func() (bool, error)
	validRev func(string) bool
	authMu   sync.Mutex // guards the rest
	checked  time.Time  // when check last answered
	failed   int        // checks in a row that could not be answered
	revoked  bool
}

// Why the relay closes a connection (the close frame's reason).
const (
	closeSlow    = "Client is not reading fast enough"
	closeRevoked = "Access to the file changed"
	closeFull    = "Too many connections"
	// The editor reconnects (it does after closeSlow) and catches up.
	closeResync = closeSlow
)

// enqueue queues a frame. A connection that cannot keep up is dropped: it
// reconnects and catches up from the welcome.
func (c *conn) enqueue(msg []byte) {
	select {
	case c.out <- msg:
	default:
		c.close(closeSlow)
	}
}

func (c *conn) close(reason string) {
	c.once.Do(func() { c.drop(reason) })
}

// recheck reads the connection's rights again if they were last read more
// than maxAge ago, and reports whether the connection may go on. One that
// may no longer read the file, or whose right to change it is not what it
// connected with, is closed.
func (h *Hub) recheck(c *conn, maxAge time.Duration) bool {
	if c.check == nil {
		return true
	}
	c.authMu.Lock()
	defer c.authMu.Unlock()
	if c.revoked {
		return false
	}
	now := h.Now()
	if now.Sub(c.checked) < maxAge {
		return true
	}
	write, err := c.check()
	if err != nil && !errors.Is(err, ErrRevoked) {
		// Such as a busy database: asked again next time. Not for ever: a
		// connection whose rights cannot be read is closed.
		if c.failed++; c.failed < maxFailedChecks {
			return true
		}
		err = ErrRevoked
	}
	c.checked, c.failed = now, 0
	if err != nil || write != c.m.Write {
		c.revoked = true
		c.close(closeRevoked)
		return false
	}
	return true
}

func newRoomID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b) // never fails (crypto/rand)
	return base64.RawURLEncoding.EncodeToString(b)
}

func marshal(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func errorFrame(code string) []byte {
	return marshal(struct {
		T    string `json:"t"`
		Code string `json:"code"`
	}{"error", code})
}

// Serve upgrades the request to a websocket and runs the connection until it
// ends. The caller has verified the connection token and the user's rights.
func (h *Hub) Serve(w http.ResponseWriter, r *http.Request, s Session) {
	// The token, not a cookie, authenticates, so any origin may connect.
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(int64(h.MaxMessage) + 64<<10)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	closing := make(chan struct{})
	c := &conn{m: Member{User: s.UserID, Name: s.Name, Write: s.Write}, out: make(chan []byte, sendQueue), key: s.Key,
		check: s.Check, validRev: s.ValidRev, checked: h.Now()}
	c.drop = func(reason string) {
		go func() {
			ws.Close(websocket.StatusPolicyViolation, reason)
			cancel()
			close(closing)
		}()
	}
	// Let a close this side started send its close frame before the
	// connection is torn down.
	defer func() {
		started := true
		c.once.Do(func() { started = false })
		if started {
			<-closing
		}
	}()

	rm := h.join(s.Key, c)
	if rm == nil {
		c.close(closeFull)
		return
	}
	defer h.leave(rm, c)
	go h.writeLoop(ctx, ws, c, cancel)
	for {
		typ, data, err := ws.Read(ctx)
		if err != nil {
			return
		}
		if typ != websocket.MessageText {
			c.enqueue(errorFrame(ErrBadMessage))
			continue
		}
		rm.handle(h, c, data)
	}
}

func (h *Hub) writeLoop(ctx context.Context, ws *websocket.Conn, c *conn, cancel context.CancelFunc) {
	ping := time.NewTicker(h.PingInterval)
	defer ping.Stop()
	recheck := time.NewTicker(h.RecheckInterval)
	defer recheck.Stop()
	touch := time.NewTicker(h.TouchInterval)
	defer touch.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-recheck.C:
			h.recheck(c, 0)
		case <-touch.C:
			if !h.backend.Touch(c.key, c.m.ID) {
				c.close(closeResync)
			}
		case msg := <-c.out:
			wctx, wcancel := context.WithTimeout(ctx, h.WriteTimeout)
			err := ws.Write(wctx, websocket.MessageText, msg)
			wcancel()
			if err != nil {
				cancel()
				return
			}
		case <-ping.C:
			pctx, pcancel := context.WithTimeout(ctx, h.WriteTimeout)
			err := ws.Ping(pctx)
			pcancel()
			if err != nil {
				cancel()
				return
			}
		}
	}
}

// join adds a connection to its file's room, gives it an ID, sends it the
// welcome and tells the others. It returns nil when the room, or the user,
// has as many connections as it may, or the backend fails.
func (h *Hub) join(key Key, c *conn) *room {
	c.key = key
	h.mu.Lock()
	if h.userConns[c.m.User] >= h.MaxUserConns {
		h.mu.Unlock()
		return nil
	}
	rm := h.rooms[key]
	if rm == nil {
		rm = &room{key: key, conns: map[*conn]bool{}}
		h.rooms[key] = rm
	}
	rm.users++
	h.userConns[c.m.User]++
	h.mu.Unlock()

	c.nonce = newRoomID()
	rm.mu.Lock()
	rm.conns[c] = true
	rm.mu.Unlock()
	st, err := h.backend.Join(key, c.m, c.nonce, h.limits())
	rm.mu.Lock()
	if err != nil {
		delete(rm.conns, c)
		rm.mu.Unlock()
		h.release(rm, c)
		return nil
	}
	c.m.ID = st.You
	if st.Log == nil {
		st.Log = []Entry{}
	}
	slices.SortFunc(st.Members, func(a, b Member) int { return a.ID - b.ID })
	c.enqueue(marshal(struct {
		T       string     `json:"t"`
		Room    string     `json:"room"`
		You     int        `json:"you"`
		Write   bool       `json:"write"`
		Members []Member   `json:"members"`
		CP      Checkpoint `json:"cp"`
		Log     []Entry    `json:"log"`
		Seq     int64      `json:"seq"`
	}{"welcome", st.Room, c.m.ID, c.m.Write, st.Members, st.CP, st.Log, st.Seq}))
	for _, msg := range c.held {
		c.enqueue(msg)
	}
	c.held, c.ready = nil, true
	rm.mu.Unlock()
	return rm
}

// leave removes a connection, and tells the others through the backend.
func (h *Hub) leave(rm *room, c *conn) {
	rm.mu.Lock()
	delete(rm.conns, c)
	rm.mu.Unlock()
	if err := h.backend.Leave(rm.key, c.m.ID); err != nil {
		// A shared backend drops the member once nobody touches it.
		_ = err
	}
	h.release(rm, c)
}

// release gives back the places a connection held, and drops the room when
// it was the last.
func (h *Hub) release(rm *room, c *conn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.userConns[c.m.User]--; h.userConns[c.m.User] <= 0 {
		delete(h.userConns, c.m.User)
	}
	if rm.users--; rm.users == 0 && h.rooms[rm.key] == rm {
		delete(h.rooms, rm.key)
	}
}

// Deliver gives an event in a room to this server's connections to it. The
// backend calls it in the room's order.
func (h *Hub) Deliver(key Key, ev Event) {
	h.mu.Lock()
	rm := h.rooms[key]
	h.mu.Unlock()
	if rm == nil {
		return
	}
	var msg []byte
	switch ev.Kind {
	case EventJoin:
		msg = marshal(struct {
			T      string `json:"t"`
			Member Member `json:"member"`
		}{"join", ev.Member})
	case EventLeave:
		msg = marshal(struct {
			T  string `json:"t"`
			ID int    `json:"id"`
		}{"leave", ev.ID})
	case EventEdit:
		// The sender gets its own edit back: that is how it learns the order.
		msg = marshal(struct {
			T string `json:"t"`
			Entry
		}{"m", ev.Entry})
	case EventCP:
		msg = marshal(struct {
			T string `json:"t"`
			Checkpoint
		}{"cp", ev.CP})
	case EventPresence:
		msg = marshal(struct {
			T    string `json:"t"`
			From int    `json:"from"`
			D    string `json:"d"`
		}{"p", ev.From, ev.D})
	default:
		return
	}
	rm.mu.Lock()
	defer rm.mu.Unlock()
	for c := range rm.conns {
		switch {
		case ev.Kind == EventJoin && c.nonce == ev.Nonce:
			c.seen = true // its own join: everything after it is news
		case !c.seen:
			// It joined after this happened: its welcome has it.
		case ev.Kind == EventPresence && c.m.ID == ev.From:
		case !c.ready:
			c.held = append(c.held, msg)
		default:
			c.enqueue(msg)
		}
	}
}

// Has reports whether this server has connections to the file's room.
func (h *Hub) Has(key Key) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.rooms[key] != nil
}

// ResyncRoom closes the connections to one room, when one of its events
// could not be delivered: the editors reconnect and catch up.
func (h *Hub) ResyncRoom(key Key) {
	h.mu.Lock()
	rm := h.rooms[key]
	h.mu.Unlock()
	if rm == nil {
		return
	}
	rm.mu.Lock()
	for c := range rm.conns {
		c.close(closeResync)
	}
	rm.mu.Unlock()
}

// Resync closes every connection, when the backend's events may have been
// missed: the editors reconnect and catch up from the welcome.
func (h *Hub) Resync() {
	h.mu.Lock()
	rooms := make([]*room, 0, len(h.rooms))
	for _, rm := range h.rooms {
		rooms = append(rooms, rm)
	}
	h.mu.Unlock()
	for _, rm := range rooms {
		rm.mu.Lock()
		for c := range rm.conns {
			c.close(closeResync)
		}
		rm.mu.Unlock()
	}
}

type clientMessage struct {
	T   string  `json:"t"`
	D   *string `json:"d"`
	Rev *string `json:"rev"`
	Seq *int64  `json:"seq"`
}

// handle answers one frame from a connection.
func (rm *room) handle(h *Hub, c *conn, data []byte) {
	var msg clientMessage
	if err := json.Unmarshal(data, &msg); err != nil {
		c.enqueue(errorFrame(ErrBadMessage))
		return
	}
	// An edit or a checkpoint counts only from someone who may still change
	// the file.
	if (msg.T == "m" || msg.T == "cp") && c.m.Write && !h.recheck(c, h.WriteRecheck) {
		return
	}
	switch {
	case msg.T == "m" && msg.D != nil:
		rm.message(h, c, *msg.D)
	case msg.T == "cp" && msg.Rev != nil && msg.Seq != nil:
		rm.checkpoint(h, c, *msg.Rev, *msg.Seq)
	case msg.T == "p" && msg.D != nil:
		rm.presence(h, c, *msg.D)
	default:
		c.enqueue(errorFrame(ErrBadMessage))
	}
}

// isBase64 checks that s is non-empty base64 text, in the standard or the
// URL alphabet. The relay never decodes it.
func isBase64(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		switch b := s[i]; {
		case b >= 'A' && b <= 'Z', b >= 'a' && b <= 'z', b >= '0' && b <= '9',
			b == '+', b == '/', b == '-', b == '_', b == '=':
		default:
			return false
		}
	}
	return true
}

func (rm *room) message(h *Hub, c *conn, d string) {
	if !c.m.Write {
		c.enqueue(errorFrame(ErrReadOnly))
		return
	}
	if len(d) > h.MaxMessage {
		c.enqueue(errorFrame(ErrTooLarge))
		return
	}
	if !isBase64(d) {
		c.enqueue(errorFrame(ErrBadMessage))
		return
	}
	if err := h.backend.Edit(rm.key, c.m.ID, d, h.limits()); err != nil {
		c.enqueue(errorFrame(ErrLogFull)) // over a limit, or the backend failed: the editor sends it again
	}
}

func (rm *room) checkpoint(h *Hub, c *conn, rev string, seq int64) {
	if !c.m.Write || rev == "" || utf8.RuneCountInString(rev) > maxRevLength || (c.validRev != nil && !c.validRev(rev)) {
		c.enqueue(errorFrame(ErrBadCheckpoint))
		return
	}
	if err := h.backend.Checkpoint(rm.key, c.m.ID, rev, seq); err != nil {
		c.enqueue(errorFrame(ErrBadCheckpoint))
	}
}

// presenceAllowed takes n bytes from the connection's presence allowance.
func (h *Hub) presenceAllowed(c *conn, n int) bool {
	if h.PresenceRate <= 0 {
		return true
	}
	now, most := h.Now(), float64(2*h.PresenceRate)
	if c.pAt.IsZero() {
		c.pBudget = most
	} else {
		c.pBudget = min(most, c.pBudget+now.Sub(c.pAt).Seconds()*float64(h.PresenceRate))
	}
	c.pAt = now
	if c.pBudget < float64(n) {
		return false
	}
	c.pBudget -= float64(n)
	return true
}

func (rm *room) presence(h *Hub, c *conn, d string) {
	if len(d) > h.MaxPresence {
		c.enqueue(errorFrame(ErrTooLarge))
		return
	}
	if !h.presenceAllowed(c, len(d)) {
		c.enqueue(errorFrame(ErrTooFast))
		return
	}
	if !isBase64(d) {
		c.enqueue(errorFrame(ErrBadMessage))
		return
	}
	h.backend.Presence(rm.key, c.m.ID, d)
}
