package officerelay

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (f *fakeClock) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *fakeClock) add(d time.Duration) {
	f.mu.Lock()
	f.now = f.now.Add(d)
	f.mu.Unlock()
}

func testHub() (*Hub, *fakeClock) {
	mem := NewMemory()
	h := NewHub(mem)
	clk := &fakeClock{now: time.Unix(1_000_000, 0)}
	h.Now, mem.Now = clk.Now, clk.Now
	return h, clk
}

// mem is the hub's Memory backend.
func (h *Hub) mem() *Memory { return h.backend.(*Memory) }

// memRoom is the backend's state of a room.
func (h *Hub) memRoom(k Key) *memRoom {
	m := h.mem()
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.rooms[k]
}

type frame map[string]any

func newConn(user string, write bool) *conn {
	return &conn{m: Member{User: user, Name: user, Write: write}, out: make(chan []byte, 64), drop: func(string) {}}
}

func next(t *testing.T, c *conn) frame {
	t.Helper()
	select {
	case b := <-c.out:
		var f frame
		if err := json.Unmarshal(b, &f); err != nil {
			t.Fatal(err)
		}
		return f
	default:
		t.Fatal("no frame queued")
		return nil
	}
}

func empty(t *testing.T, c *conn) {
	t.Helper()
	if len(c.out) != 0 {
		t.Fatalf("unexpected frame: %s", <-c.out)
	}
}

func send(h *Hub, rm *room, c *conn, v any) {
	b, _ := json.Marshal(v)
	rm.handle(h, c, b)
}

func TestOfficeLogCap(t *testing.T) {
	h, _ := testHub()
	h.MaxLogEntries, h.MaxLogBytes, h.MaxMessage = 3, 12, 8
	k := Key{"v", "l"}
	a := newConn("a", true)
	rm := h.join(k, a)
	next(t, a) // welcome

	send(h, rm, a, frame{"t": "m", "d": "QUJDRA=="}) // 8 bytes
	if f := next(t, a); f["t"] != "m" || f["seq"] != 1.0 || f["from"] != 1.0 {
		t.Fatalf("echo: %v", f)
	}
	send(h, rm, a, frame{"t": "m", "d": "QUJDRA==="}) // 9 bytes, over MaxMessage
	if f := next(t, a); f["code"] != ErrTooLarge {
		t.Fatalf("too large: %v", f)
	}
	send(h, rm, a, frame{"t": "m", "d": "QUJDRA=="}) // 8+8 > 12 bytes
	if f := next(t, a); f["code"] != ErrLogFull {
		t.Fatalf("byte cap: %v", f)
	}
	send(h, rm, a, frame{"t": "m", "d": "QQ"})
	send(h, rm, a, frame{"t": "m", "d": "Qg"}) // 12 bytes, 3 entries
	next(t, a)
	next(t, a)
	send(h, rm, a, frame{"t": "m", "d": "Qw"}) // a fourth entry
	if f := next(t, a); f["code"] != ErrLogFull {
		t.Fatalf("entry cap: %v", f)
	}
	// A checkpoint makes room again.
	send(h, rm, a, frame{"t": "cp", "rev": "r1", "seq": 2})
	if f := next(t, a); f["t"] != "cp" || f["rev"] != "r1" || f["seq"] != 2.0 {
		t.Fatalf("checkpoint: %v", f)
	}
	if st := h.memRoom(k); len(st.log) != 1 || st.logBytes != 2 {
		t.Fatalf("log after checkpoint: %v %d", st.log, st.logBytes)
	}
	send(h, rm, a, frame{"t": "m", "d": "Qw"})
	if f := next(t, a); f["seq"] != 4.0 {
		t.Fatalf("after checkpoint: %v", f)
	}
	empty(t, a)
}

func TestOfficeBadMessages(t *testing.T) {
	h, _ := testHub()
	k := Key{"v", "l"}
	a, v := newConn("a", true), newConn("v", false)
	rm := h.join(k, a)
	h.join(k, v)
	next(t, a)
	next(t, a) // join
	next(t, v)
	for _, in := range []string{`nope`, `{}`, `{"t":"m"}`, `{"t":"x","d":"QQ"}`, `{"t":"m","d":"not base64!"}`, `{"t":"cp","rev":"r"}`, `{"t":"m","d":""}`} {
		rm.handle(h, a, []byte(in))
		if f := next(t, a); f["t"] != "error" || f["code"] != ErrBadMessage {
			t.Fatalf("%s: %v", in, f)
		}
	}
	send(h, rm, v, frame{"t": "m", "d": "QQ"})
	if f := next(t, v); f["code"] != ErrReadOnly {
		t.Fatalf("viewer message: %v", f)
	}
	send(h, rm, a, frame{"t": "m", "d": "QQ"})
	next(t, a)
	next(t, v)
	for _, cp := range []frame{
		{"t": "cp", "rev": "r", "seq": 2},                      // beyond the last seq
		{"t": "cp", "rev": "", "seq": 1},                       // no revision
		{"t": "cp", "rev": strings.Repeat("é", 257), "seq": 1}, // too long
		{"t": "cp", "rev": "r", "seq": 0},                      // not after the checkpoint
	} {
		send(h, rm, a, cp)
		if f := next(t, a); f["code"] != ErrBadCheckpoint {
			t.Fatalf("%v: %v", cp, f)
		}
	}
	send(h, rm, v, frame{"t": "cp", "rev": "r", "seq": 1})
	if f := next(t, v); f["code"] != ErrBadCheckpoint {
		t.Fatalf("viewer checkpoint: %v", f)
	}
	send(h, rm, a, frame{"t": "cp", "rev": strings.Repeat("é", 256), "seq": 1})
	next(t, a)
	next(t, v)
	send(h, rm, a, frame{"t": "cp", "rev": "r", "seq": 1}) // not after the checkpoint
	if f := next(t, a); f["code"] != ErrBadCheckpoint {
		t.Fatalf("repeated checkpoint: %v", f)
	}
	// Presence from a viewer reaches the others only.
	send(h, rm, v, frame{"t": "p", "d": "cA"})
	if f := next(t, a); f["t"] != "p" || f["from"] != 2.0 || f["d"] != "cA" {
		t.Fatalf("presence: %v", f)
	}
	send(h, rm, v, frame{"t": "p", "d": strings.Repeat("A", DefaultMaxPresence+1)})
	if f := next(t, v); f["code"] != ErrTooLarge {
		t.Fatalf("large presence: %v", f)
	}
	empty(t, a)
	empty(t, v)
}

func TestOfficeRoomExpiry(t *testing.T) {
	h, clk := testHub()
	h.mem().Retention = time.Hour // the real timer must not fire during the test
	k := Key{"v", "l"}
	a := newConn("a", true)
	rm := h.join(k, a)
	room := next(t, a)["room"]
	if s, _ := room.(string); len(s) < 20 {
		t.Fatalf("welcome without a room id: %v", room)
	}
	send(h, rm, a, frame{"t": "m", "d": "QQ"})
	next(t, a)
	h.leave(rm, a)

	// A late joiner within the retention gets the unsaved message, in the
	// same room: an editor that reconnects learns its edits are still there.
	clk.add(59 * time.Minute)
	h.mem().Sweep()
	b := newConn("b", true)
	rm2 := h.join(k, b)
	w := next(t, b)
	if w["room"] != room || w["you"] != 2.0 || w["seq"] != 1.0 || len(w["log"].([]any)) != 1 || len(w["members"].([]any)) != 1 {
		t.Fatalf("welcome: %v", w)
	}
	h.leave(rm2, b)

	// Sweeping while someone is connected keeps the room, however old.
	clk.add(2 * time.Hour)
	c := newConn("c", true)
	rm3 := h.join(k, c)
	h.mem().Sweep()
	if h.memRoom(k) == nil {
		t.Fatal("a room in use was dropped")
	}
	h.leave(rm3, c)

	clk.add(59 * time.Minute)
	h.mem().Sweep()
	if h.memRoom(k) == nil {
		t.Fatal("dropped before the retention ran out")
	}
	clk.add(time.Minute)
	h.mem().Sweep()
	if h.memRoom(k) != nil {
		t.Fatal("an expired room was kept")
	}
	d := newConn("d", true)
	h.join(k, d)
	if w := next(t, d); w["room"] == room || w["you"] != 1.0 || w["seq"] != 0.0 || len(w["log"].([]any)) != 0 {
		t.Fatalf("welcome to a new room: %v", w)
	}
}

func TestOfficeSlowConsumerDropped(t *testing.T) {
	h, _ := testHub()
	k := Key{"v", "l"}
	a := newConn("a", true)
	dropped := 0
	slow := &conn{m: Member{User: "s"}, out: make(chan []byte, 1), drop: func(string) { dropped++ }}
	rm := h.join(k, slow) // the welcome fills its queue
	h.join(k, a)
	next(t, a)
	for range 3 {
		send(h, rm, a, frame{"t": "m", "d": "QQ"})
	}
	if dropped != 1 {
		t.Fatalf("dropped %d times", dropped)
	}
}

func TestOfficeToken(t *testing.T) {
	secret := []byte("secret")
	tok := SignToken(secret, Claims{VolumeID: "v", LinkID: "l", UserID: "u", Write: true, Name: "Alice"})
	c, err := VerifyToken(secret, tok)
	if err != nil || c.VolumeID != "v" || c.LinkID != "l" || c.UserID != "u" || !c.Write || c.Name != "Alice" {
		t.Fatalf("verify: %v %+v", err, c)
	}
	if _, err := VerifyToken([]byte("other"), tok); err == nil {
		t.Fatal("accepted a token signed with another key")
	}
	old := SignToken(secret, Claims{VolumeID: "v", LinkID: "l", Expires: time.Now().Add(-time.Second).Unix()})
	if _, err := VerifyToken(secret, old); err == nil {
		t.Fatal("accepted an expired token")
	}
	for _, bad := range []string{"", "a.b", "a.b.c", tok + "x"} {
		if _, err := VerifyToken(secret, bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}

// One user cannot exhaust the server's memory: connections per room and per
// user are capped, and so is the total held in all rooms' logs.
func TestOfficeLimits(t *testing.T) {
	h, clk := testHub()
	h.MaxRoomConns, h.MaxUserConns, h.MaxTotalLogBytes = 2, 3, 20
	h.mem().Retention = time.Hour
	k1, k2, k3 := Key{"v", "1"}, Key{"v", "2"}, Key{"v", "3"}

	a1, b1 := newConn("a", true), newConn("b", true)
	r1 := h.join(k1, a1)
	if r1 == nil || h.join(k1, b1) == nil {
		t.Fatal("a room refused its first connections")
	}
	if h.join(k1, newConn("c", true)) != nil {
		t.Fatal("a full room took another connection")
	}
	a2, a3 := newConn("a", true), newConn("a", true)
	r2, r3 := h.join(k2, a2), h.join(k3, a3)
	if r2 == nil || r3 == nil {
		t.Fatal("a user was refused under their limit")
	}
	if h.join(Key{"v", "4"}, newConn("a", true)) != nil {
		t.Fatal("a user went over their connection limit")
	}
	// Leaving frees the place, in the room and for the user.
	h.leave(r1, a1)
	if h.join(k1, newConn("c", true)) == nil {
		t.Fatal("a place in the room was not freed")
	}
	a4 := newConn("a", true)
	if h.join(Key{"v", "4"}, a4) == nil {
		t.Fatal("the user's place was not freed")
	}

	// 20 bytes of log in all: 8 + 8 fit, the third message does not, in
	// whichever room.
	for _, c := range []*conn{a2, a3} {
		for len(c.out) > 0 {
			<-c.out
		}
	}
	send(h, r2, a2, frame{"t": "m", "d": "QUJDRA=="})
	send(h, r3, a3, frame{"t": "m", "d": "QUJDRA=="})
	if next(t, a2)["t"] != "m" || next(t, a3)["t"] != "m" {
		t.Fatal("edits under the limit were refused")
	}
	send(h, r2, a2, frame{"t": "m", "d": "QUJDRA=="})
	if f := next(t, a2); f["code"] != ErrLogFull {
		t.Fatalf("over the total: %v", f)
	}
	// A checkpoint frees its room's share.
	send(h, r3, a3, frame{"t": "cp", "rev": "r", "seq": 1})
	next(t, a3)
	send(h, r2, a2, frame{"t": "m", "d": "QUJDRA=="})
	if f := next(t, a2); f["t"] != "m" || f["seq"] != 2.0 {
		t.Fatalf("after the checkpoint: %v", f)
	}
	// So does dropping an abandoned room.
	send(h, r3, a3, frame{"t": "m", "d": "QUJD"})
	if f := next(t, a3); f["t"] != "m" || h.mem().totalLog != 20 {
		t.Fatalf("filling up: %v, %d", f, h.mem().totalLog)
	}
	h.leave(r2, a2)
	clk.add(2 * time.Hour)
	h.mem().Sweep()
	if h.mem().totalLog != 4 {
		t.Fatalf("an abandoned room's log still counts: %d", h.mem().totalLog)
	}
}

// A connection's rights are read again: when it sends an edit or a
// checkpoint, and from time to time.
func TestOfficeRecheck(t *testing.T) {
	h, clk := testHub()
	h.WriteRecheck = 5 * time.Second
	k := Key{"v", "l"}
	var mu sync.Mutex
	write, err, asked := true, error(nil), 0
	check := func() (bool, error) {
		mu.Lock()
		defer mu.Unlock()
		asked++
		return write, err
	}
	set := func(w bool, e error) {
		mu.Lock()
		write, err = w, e
		mu.Unlock()
	}
	closedWith := ""
	a, b := newConn("a", true), newConn("b", true)
	a.check, a.checked = check, clk.Now()
	a.drop = func(reason string) { closedWith = reason }
	rm := h.join(k, a)
	h.join(k, b)
	for _, c := range []*conn{a, b} {
		for len(c.out) > 0 {
			<-c.out
		}
	}

	// Within WriteRecheck of the last reading, an edit does not ask again.
	send(h, rm, a, frame{"t": "m", "d": "QQ=="})
	if asked != 0 || next(t, b)["t"] != "m" {
		t.Fatalf("asked %d times", asked)
	}
	next(t, a)
	// A failing check (a busy database) changes nothing.
	clk.add(6 * time.Second)
	set(false, errors.New("busy"))
	send(h, rm, a, frame{"t": "m", "d": "QQ=="})
	if asked != 1 || next(t, b)["t"] != "m" || closedWith != "" {
		t.Fatalf("after a failed check: asked %d, closed %q", asked, closedWith)
	}
	next(t, a)
	// But not for ever: after five checks in a row with no answer the
	// connection is closed.
	f := newConn("f", true)
	fclosed := ""
	f.check, f.checked = check, clk.Now()
	f.drop = func(reason string) { fclosed = reason }
	for i := 1; i <= maxFailedChecks; i++ {
		if ok := h.recheck(f, 0); ok != (i < maxFailedChecks) {
			t.Fatalf("failed check %d: goes on %v", i, ok)
		}
	}
	if fclosed != closeRevoked {
		t.Fatalf("after failed checks: closed %q", fclosed)
	}
	mu.Lock()
	asked = 1
	mu.Unlock()
	// An editor who may no longer write: the edit and the checkpoint are
	// dropped, the connection closed, and nothing more is taken from it.
	set(false, nil)
	send(h, rm, a, frame{"t": "m", "d": "QQ=="})
	send(h, rm, a, frame{"t": "cp", "rev": "r", "seq": 1})
	if closedWith != closeRevoked || asked != 2 {
		t.Fatalf("closed %q, asked %d", closedWith, asked)
	}
	empty(t, b)
	empty(t, a)
	if st := h.memRoom(k); st.seq != 2 || st.cp.Seq != 0 {
		t.Fatalf("the room changed: seq %d, checkpoint %d", st.seq, st.cp.Seq)
	}

	// The periodic check closes a connection whose user lost the file.
	closedWith = ""
	v := newConn("v", false)
	v.check, v.checked = check, clk.Now()
	v.drop = func(reason string) { closedWith = reason }
	h.join(k, v)
	if !h.recheck(v, 0) || closedWith != "" {
		t.Fatal("a viewer who may still read was closed")
	}
	set(false, ErrRevoked)
	if h.recheck(v, 0) || closedWith != closeRevoked {
		t.Fatalf("a revoked viewer stays: %q", closedWith)
	}

	// A checkpoint must name a revision the caller vouches for.
	w := newConn("w", true)
	w.validRev = func(rev string) bool { return rev == "good" }
	h.join(k, w)
	for len(w.out) > 0 {
		<-w.out
	}
	send(h, rm, w, frame{"t": "cp", "rev": "other-file", "seq": 1})
	if f := next(t, w); f["code"] != ErrBadCheckpoint {
		t.Fatalf("a checkpoint for an unknown revision: %v", f)
	}
	send(h, rm, w, frame{"t": "cp", "rev": "good", "seq": 1})
	if f := next(t, w); f["t"] != "cp" || f["rev"] != "good" {
		t.Fatalf("a good checkpoint: %v", f)
	}
}

// Presence goes to everyone in the room, viewers can send it, and nothing
// bounds it but its rate: past twice the rate at once, it is dropped until
// the allowance fills again.
func TestOfficePresenceRate(t *testing.T) {
	h, clk := testHub()
	h.PresenceRate = 100
	k := Key{"v", "l"}
	v, w := newConn("v", false), newConn("w", true)
	rm := h.join(k, v)
	h.join(k, w)
	next(t, v) // welcome
	next(t, v) // join
	next(t, w) // welcome
	d := strings.Repeat("A", 80)
	send(h, rm, v, frame{"t": "p", "d": d})
	send(h, rm, v, frame{"t": "p", "d": d})
	if f := next(t, w); f["t"] != "p" {
		t.Fatalf("first presence: %v", f)
	}
	if f := next(t, w); f["t"] != "p" {
		t.Fatalf("second presence: %v", f)
	}
	send(h, rm, v, frame{"t": "p", "d": d})
	if f := next(t, v); f["t"] != "error" || f["code"] != ErrTooFast {
		t.Fatalf("over the rate: %v", f)
	}
	empty(t, w)
	clk.add(time.Second)
	send(h, rm, v, frame{"t": "p", "d": d})
	if f := next(t, w); f["t"] != "p" {
		t.Fatalf("after a second: %v", f)
	}
	empty(t, v)
}
