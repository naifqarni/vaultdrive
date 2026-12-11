package officerelay

import (
	"encoding/json"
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
	h := NewHub()
	clk := &fakeClock{now: time.Unix(1_000_000, 0)}
	h.Now = clk.Now
	return h, clk
}

type frame map[string]any

func newConn(user string, write bool) *conn {
	return &conn{m: Member{User: user, Name: user, Write: write}, out: make(chan []byte, 64), drop: func() {}}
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
	if len(rm.log) != 1 || rm.logBytes != 2 {
		t.Fatalf("log after checkpoint: %v %d", rm.log, rm.logBytes)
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
	h.Retention = time.Hour // the real timer must not fire during the test
	k := Key{"v", "l"}
	a := newConn("a", true)
	rm := h.join(k, a)
	next(t, a)
	send(h, rm, a, frame{"t": "m", "d": "QQ"})
	next(t, a)
	h.leave(rm, a)

	// A late joiner within the retention gets the unsaved message.
	clk.add(59 * time.Minute)
	h.Sweep()
	b := newConn("b", true)
	rm2 := h.join(k, b)
	if rm2 != rm {
		t.Fatal("the room was dropped early")
	}
	w := next(t, b)
	if w["you"] != 2.0 || w["seq"] != 1.0 || len(w["log"].([]any)) != 1 || len(w["members"].([]any)) != 1 {
		t.Fatalf("welcome: %v", w)
	}
	h.leave(rm2, b)

	// Sweeping while someone is connected keeps the room, however old.
	clk.add(2 * time.Hour)
	c := newConn("c", true)
	h.join(k, c)
	h.Sweep()
	if len(h.rooms) != 1 {
		t.Fatal("a room in use was dropped")
	}
	h.leave(rm, c)

	clk.add(59 * time.Minute)
	h.Sweep()
	if len(h.rooms) != 1 {
		t.Fatal("dropped before the retention ran out")
	}
	clk.add(time.Minute)
	h.Sweep()
	if len(h.rooms) != 0 {
		t.Fatal("an expired room was kept")
	}
	d := newConn("d", true)
	h.join(k, d)
	if w := next(t, d); w["you"] != 1.0 || w["seq"] != 0.0 || len(w["log"].([]any)) != 0 {
		t.Fatalf("welcome to a new room: %v", w)
	}
}

func TestOfficeSlowConsumerDropped(t *testing.T) {
	h, _ := testHub()
	k := Key{"v", "l"}
	a := newConn("a", true)
	dropped := 0
	slow := &conn{m: Member{User: "s"}, out: make(chan []byte, 1), drop: func() { dropped++ }}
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

// The logs of all rooms together have a ceiling, and so does the number of
// rooms, so that many small files kept open cannot fill the server's memory.
func TestOfficeHubLimits(t *testing.T) {
	h, clk := testHub()
	h.MaxTotalLogBytes, h.MaxRooms = 12, 2
	a, b := newConn("a", true), newConn("b", true)
	ra := h.join(Key{"v", "1"}, a)
	rb := h.join(Key{"v", "2"}, b)
	next(t, a)
	next(t, b)
	if h.join(Key{"v", "3"}, newConn("c", true)) != nil {
		t.Fatal("a third room was opened past MaxRooms")
	}
	// An existing room still takes new connections.
	a2 := newConn("a2", true)
	if h.join(Key{"v", "1"}, a2) != ra {
		t.Fatal("joining an existing room was refused")
	}
	next(t, a2)
	next(t, a) // a2's join
	h.leave(ra, a2)
	next(t, a) // a2's leave

	send(h, ra, a, frame{"t": "m", "d": "QUJDRA=="}) // 8 bytes
	next(t, a)
	send(h, rb, b, frame{"t": "m", "d": "QUJDRA=="}) // 8 more: over 12 in all
	if f := next(t, b); f["t"] != "error" || f["code"] != ErrLogFull {
		t.Fatalf("over the hub's total: %v", f)
	}
	// A checkpoint frees room in the total.
	send(h, ra, a, frame{"t": "cp", "rev": "r1", "seq": 1})
	next(t, a)
	send(h, rb, b, frame{"t": "m", "d": "QUJDRA=="})
	if f := next(t, b); f["t"] != "m" {
		t.Fatalf("after a checkpoint freed the total: %v", f)
	}
	// So does a room that is dropped after Retention.
	h.leave(rb, b)
	clk.add(h.Retention)
	h.Sweep()
	if n := h.totalLog.Load(); n != 0 {
		t.Fatalf("total after the room was dropped: %d", n)
	}
	if h.join(Key{"v", "3"}, newConn("c", true)) == nil {
		t.Fatal("a room could not be opened after one was dropped")
	}
	h.leave(ra, a)
}
