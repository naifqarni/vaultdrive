// Package officerelay relays end-to-end encrypted messages between the
// browsers co-editing one office file (.xlsx, .docx, .pptx) in the web app.
//
// The browsers encrypt every message with a key derived from the file's
// content session key, which the server never has. The relay only gives each
// message a sequence number, keeps it until a writer saves a revision that
// contains it (a checkpoint), and forwards it. See docs/office-relay.md.
//
// Rooms live in memory only, with no database tables: a room, with its
// sequence counter, checkpoint and log, is kept while anyone is connected and
// for Hub.Retention after the last connection closes, then dropped. A server
// restart drops every room; the editors then reload the saved file.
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
	"sync/atomic"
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
	DefaultMaxTotalLogBytes = 512 << 20 // total length of d in all rooms' logs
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
	maxRevLength           = 256
	sendQueue              = 256
	maxFailedChecks        = 5 // rights checks in a row that may fail to answer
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

// Hub holds the rooms. Its fields may be changed before the first
// connection, for tests.
type Hub struct {
	Now           func() time.Time
	Retention     time.Duration // how long an empty room is kept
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
	PresenceRate     int // bytes of presence per second and connection

	totalLog atomic.Int64 // the length of d in every room's log

	mu        sync.Mutex
	rooms     map[Key]*room
	userConns map[string]int // user ID -> connections, in all rooms
}

// NewHub creates a hub with the default limits.
func NewHub() *Hub {
	return &Hub{
		Now: time.Now, Retention: DefaultRetention,
		MaxMessage: DefaultMaxMessage, MaxPresence: DefaultMaxPresence,
		MaxLogBytes: DefaultMaxLogBytes, MaxLogEntries: DefaultMaxLogEntries,
		PingInterval: 30 * time.Second, WriteTimeout: time.Minute,
		MaxTotalLogBytes: DefaultMaxTotalLogBytes, MaxRoomConns: DefaultMaxRoomConns, MaxUserConns: DefaultMaxUserConns,
		RecheckInterval: DefaultRecheckInterval, WriteRecheck: DefaultWriteRecheck, PresenceRate: DefaultPresenceRate,
		rooms: map[Key]*room{}, userConns: map[string]int{},
	}
}

type entry struct {
	Seq  int64  `json:"seq"`
	From int    `json:"from"`
	D    string `json:"d"`
}

type checkpoint struct {
	Rev string `json:"rev"`
	Seq int64  `json:"seq"`
}

type room struct {
	key Key
	// A random name for this room's lifetime, in every welcome: an editor
	// that reconnects learns from it whether its room, with the edits it has
	// already sent, still exists, or was dropped (a server restart) and
	// started again.
	id string
	// Guarded by Hub.mu: connections counted in (joining or joined), and
	// since when the room has had none.
	users      int
	emptySince time.Time

	mu       sync.Mutex // guards the rest
	conns    map[*conn]bool
	lastID   int
	seq      int64
	cp       checkpoint
	log      []entry
	logBytes int
}

type conn struct {
	m    Member
	out  chan []byte
	drop func(reason string) // closes the connection from this side
	once sync.Once

	// The presence allowance (Hub.PresenceRate): bytes left, and when it
	// was last topped up. Used by the connection's read loop only.
	pBudget float64
	pAt     time.Time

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
	c := &conn{m: Member{User: s.UserID, Name: s.Name, Write: s.Write}, out: make(chan []byte, sendQueue),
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
	for {
		select {
		case <-ctx.Done():
			return
		case <-recheck.C:
			h.recheck(c, 0)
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
// has as many connections as it may.
func (h *Hub) join(key Key, c *conn) *room {
	h.mu.Lock()
	rm := h.rooms[key]
	if (rm != nil && rm.users >= h.MaxRoomConns) || h.userConns[c.m.User] >= h.MaxUserConns {
		h.mu.Unlock()
		return nil
	}
	if rm == nil {
		rm = &room{key: key, id: newRoomID(), conns: map[*conn]bool{}}
		h.rooms[key] = rm
	}
	rm.users++
	h.userConns[c.m.User]++
	h.mu.Unlock()

	rm.mu.Lock()
	defer rm.mu.Unlock()
	rm.lastID++
	c.m.ID = rm.lastID
	members := []Member{c.m}
	for o := range rm.conns {
		members = append(members, o.m)
	}
	slices.SortFunc(members, func(a, b Member) int { return a.ID - b.ID })
	log := rm.log
	if log == nil {
		log = []entry{}
	}
	c.enqueue(marshal(struct {
		T       string     `json:"t"`
		Room    string     `json:"room"`
		You     int        `json:"you"`
		Write   bool       `json:"write"`
		Members []Member   `json:"members"`
		CP      checkpoint `json:"cp"`
		Log     []entry    `json:"log"`
		Seq     int64      `json:"seq"`
	}{"welcome", rm.id, c.m.ID, c.m.Write, members, rm.cp, log, rm.seq}))
	rm.broadcast(marshal(struct {
		T      string `json:"t"`
		Member Member `json:"member"`
	}{"join", c.m}), c)
	rm.conns[c] = true
	return rm
}

// leave removes a connection and tells the others. An empty room is kept for
// Retention, so that a late joiner still gets the unsaved changes.
func (h *Hub) leave(rm *room, c *conn) {
	rm.mu.Lock()
	delete(rm.conns, c)
	rm.broadcast(marshal(struct {
		T  string `json:"t"`
		ID int    `json:"id"`
	}{"leave", c.m.ID}), nil)
	rm.mu.Unlock()

	h.mu.Lock()
	defer h.mu.Unlock()
	if h.userConns[c.m.User]--; h.userConns[c.m.User] <= 0 {
		delete(h.userConns, c.m.User)
	}
	rm.users--
	if rm.users == 0 {
		rm.emptySince = h.Now()
		time.AfterFunc(h.Retention, h.Sweep)
	}
}

// Sweep drops the rooms that have been empty for Retention. It runs on its
// own after each room empties; tests call it with a fake clock.
func (h *Hub) Sweep() {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.Now()
	for k, rm := range h.rooms {
		if rm.users == 0 && now.Sub(rm.emptySince) >= h.Retention {
			rm.mu.Lock()
			h.totalLog.Add(-int64(rm.logBytes))
			rm.log, rm.logBytes = nil, 0
			rm.mu.Unlock()
			delete(h.rooms, k)
		}
	}
}

// broadcast sends a frame to every connection but skip. The caller holds rm.mu.
func (rm *room) broadcast(msg []byte, skip *conn) {
	for o := range rm.conns {
		if o != skip {
			o.enqueue(msg)
		}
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
	rm.mu.Lock()
	defer rm.mu.Unlock()
	if len(rm.log) >= h.MaxLogEntries || rm.logBytes+len(d) > h.MaxLogBytes {
		c.enqueue(errorFrame(ErrLogFull))
		return
	}
	if h.totalLog.Add(int64(len(d))) > h.MaxTotalLogBytes {
		h.totalLog.Add(-int64(len(d)))
		c.enqueue(errorFrame(ErrLogFull))
		return
	}
	rm.seq++
	e := entry{Seq: rm.seq, From: c.m.ID, D: d}
	rm.log = append(rm.log, e)
	rm.logBytes += len(d)
	// The sender gets its own message back: that is how it learns the order.
	rm.broadcast(marshal(struct {
		T string `json:"t"`
		entry
	}{"m", e}), nil)
}

func (rm *room) checkpoint(h *Hub, c *conn, rev string, seq int64) {
	// Asked outside the room's lock: it reads the database.
	if !c.m.Write || rev == "" || utf8.RuneCountInString(rev) > maxRevLength || (c.validRev != nil && !c.validRev(rev)) {
		c.enqueue(errorFrame(ErrBadCheckpoint))
		return
	}
	rm.mu.Lock()
	defer rm.mu.Unlock()
	if seq <= rm.cp.Seq || seq > rm.seq {
		c.enqueue(errorFrame(ErrBadCheckpoint))
		return
	}
	rm.cp = checkpoint{Rev: rev, Seq: seq}
	i := 0
	for i < len(rm.log) && rm.log[i].Seq <= seq {
		rm.logBytes -= len(rm.log[i].D)
		h.totalLog.Add(-int64(len(rm.log[i].D)))
		i++
	}
	rm.log = slices.Clone(rm.log[i:]) // let the dropped entries be freed
	rm.broadcast(marshal(struct {
		T string `json:"t"`
		checkpoint
	}{"cp", rm.cp}), nil)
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
	msg := marshal(struct {
		T    string `json:"t"`
		From int    `json:"from"`
		D    string `json:"d"`
	}{"p", c.m.ID, d})
	rm.mu.Lock()
	defer rm.mu.Unlock()
	rm.broadcast(msg, c)
}
