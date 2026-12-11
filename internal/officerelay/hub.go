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
	"encoding/json"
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
	// Every room's log is in memory, so the hub as a whole has limits too:
	// a few users with write access to small files must not be able to
	// fill the server's memory with rooms that are kept for Retention.
	DefaultMaxTotalLogBytes = 256 << 20
	DefaultMaxRooms         = 2000
	maxRevLength            = 256
	sendQueue               = 256
)

// Error codes sent as {"t":"error","code":...}.
const (
	ErrReadOnly      = "read-only"
	ErrTooLarge      = "too-large"
	ErrLogFull       = "log-full"
	ErrBadCheckpoint = "bad-checkpoint"
	ErrBadMessage    = "bad-message"
	ErrBusy          = "busy" // the hub holds as many rooms as it may
)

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
	// MaxTotalLogBytes bounds the logs of all rooms together, MaxRooms the
	// number of rooms, open or kept after their last connection closed.
	// Zero means no limit.
	MaxTotalLogBytes int
	MaxRooms         int
	// Allowed, when set, tells whether a user may still be in a file's
	// room, with write access when write is true: the token was checked
	// when it was issued, but the connection outlives it. It is asked
	// before the connection joins and every RecheckInterval after; a
	// connection it refuses is closed.
	Allowed         func(key Key, userID string, write bool) bool
	RecheckInterval time.Duration

	mu    sync.Mutex
	rooms map[Key]*room
	// totalLog is the sum of every room's logBytes. It is atomic because
	// rooms change their logs under their own lock only.
	totalLog atomic.Int64
}

// NewHub creates a hub with the default limits.
func NewHub() *Hub {
	return &Hub{
		Now: time.Now, Retention: DefaultRetention,
		MaxMessage: DefaultMaxMessage, MaxPresence: DefaultMaxPresence,
		MaxLogBytes: DefaultMaxLogBytes, MaxLogEntries: DefaultMaxLogEntries,
		PingInterval: 30 * time.Second, WriteTimeout: time.Minute, RecheckInterval: 30 * time.Second,
		MaxTotalLogBytes: DefaultMaxTotalLogBytes, MaxRooms: DefaultMaxRooms,
		rooms: map[Key]*room{},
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
	drop func() // closes a connection that cannot keep up
	once sync.Once
}

// enqueue queues a frame. A connection that cannot keep up is dropped: it
// reconnects and catches up from the welcome.
func (c *conn) enqueue(msg []byte) {
	select {
	case c.out <- msg:
	default:
		c.once.Do(c.drop)
	}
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
// ends. The caller has verified the connection token.
func (h *Hub) Serve(w http.ResponseWriter, r *http.Request, key Key, userID, name string, write bool) {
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
	c := &conn{m: Member{User: userID, Name: name, Write: write}, out: make(chan []byte, sendQueue)}
	closeWith := func(reason string) {
		go func() {
			ws.Close(websocket.StatusPolicyViolation, reason)
			cancel()
			close(closing)
		}()
	}
	c.drop = func() { closeWith("Client is not reading fast enough") }
	if h.Allowed != nil && !h.Allowed(key, userID, write) {
		ws.Close(websocket.StatusPolicyViolation, "Access removed")
		return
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

	rm := h.join(key, c)
	if rm == nil {
		_ = ws.Write(ctx, websocket.MessageText, errorFrame(ErrBusy))
		ws.Close(websocket.StatusTryAgainLater, "Too many files are open for editing on this server")
		return
	}
	defer h.leave(rm, c)
	go h.writeLoop(ctx, ws, c, cancel)
	if h.Allowed != nil {
		go h.recheck(ctx, func() bool { return h.Allowed(key, userID, write) },
			func() { c.once.Do(func() { closeWith("Access removed") }) })
	}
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
	for {
		select {
		case <-ctx.Done():
			return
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
// welcome and tells the others. It returns nil, and adds nothing, when the
// room would be new and the hub already holds MaxRooms rooms.
func (h *Hub) join(key Key, c *conn) *room {
	h.mu.Lock()
	rm := h.rooms[key]
	if rm == nil {
		if h.MaxRooms > 0 && len(h.rooms) >= h.MaxRooms {
			h.mu.Unlock()
			return nil
		}
		rm = &room{key: key, conns: map[*conn]bool{}}
		h.rooms[key] = rm
	}
	rm.users++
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
		You     int        `json:"you"`
		Write   bool       `json:"write"`
		Members []Member   `json:"members"`
		CP      checkpoint `json:"cp"`
		Log     []entry    `json:"log"`
		Seq     int64      `json:"seq"`
	}{"welcome", c.m.ID, c.m.Write, members, rm.cp, log, rm.seq}))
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
			delete(h.rooms, k)
			rm.mu.Lock()
			h.totalLog.Add(-int64(rm.logBytes))
			rm.mu.Unlock()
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
	if total := h.totalLog.Add(int64(len(d))); h.MaxTotalLogBytes > 0 && total > int64(h.MaxTotalLogBytes) {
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
	rm.mu.Lock()
	defer rm.mu.Unlock()
	if !c.m.Write || rev == "" || utf8.RuneCountInString(rev) > maxRevLength || seq <= rm.cp.Seq || seq > rm.seq {
		c.enqueue(errorFrame(ErrBadCheckpoint))
		return
	}
	rm.cp = checkpoint{Rev: rev, Seq: seq}
	i, freed := 0, 0
	for i < len(rm.log) && rm.log[i].Seq <= seq {
		freed += len(rm.log[i].D)
		i++
	}
	rm.logBytes -= freed
	h.totalLog.Add(-int64(freed))
	rm.log = slices.Clone(rm.log[i:]) // let the dropped entries be freed
	rm.broadcast(marshal(struct {
		T string `json:"t"`
		checkpoint
	}{"cp", rm.cp}), nil)
}

func (rm *room) presence(h *Hub, c *conn, d string) {
	if len(d) > h.MaxPresence {
		c.enqueue(errorFrame(ErrTooLarge))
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

// recheck calls refused once allowed says no, and stops with the connection.
func (h *Hub) recheck(ctx context.Context, allowed func() bool, refused func()) {
	every := h.RecheckInterval
	if every <= 0 {
		every = 30 * time.Second
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if !allowed() {
				refused()
				return
			}
		}
	}
}
