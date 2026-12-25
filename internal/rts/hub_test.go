package rts

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"
)

// memBackend keeps one document in memory. Commit can be held half way, so a
// test can run a join while the last editor's commit is in flight.
type memBackend struct {
	mu      sync.Mutex
	commit  string
	pending [][]byte
	n       int

	committing  bool
	started     chan struct{} // closed when a Commit is waiting to apply
	release     chan struct{} // closed to let it apply
	releaseOnce sync.Once
	applied     chan struct{} // closed once it has applied
}

func (b *memBackend) LatestCommit(Doc) (string, error) {
	b.mu.Lock()
	id, inFlight := b.commit, b.committing
	b.mu.Unlock()
	if inFlight {
		// The worst moment for the commit to land: right after a joiner
		// read the commit ID and before it reads the pending updates.
		b.releaseOnce.Do(func() { close(b.release) })
		<-b.applied
	}
	return id, nil
}

func (b *memBackend) PendingUpdates(Doc) ([][]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([][]byte(nil), b.pending...), nil
}

func (b *memBackend) AddUpdates(_ Doc, u [][]byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pending = append(b.pending, u...)
	return nil
}

func (b *memBackend) Commit(Doc) (string, error) {
	b.mu.Lock()
	b.committing = true
	b.mu.Unlock()
	close(b.started)
	<-b.release
	b.mu.Lock()
	defer b.mu.Unlock()
	b.committing = false
	if len(b.pending) == 0 {
		close(b.applied)
		return "", nil
	}
	b.n++
	b.commit = "commit-" + string(rune('0'+b.n))
	b.pending = nil
	close(b.applied)
	return b.commit, nil
}

func testConn(commitID string) *conn {
	return &conn{id: newConnID(), claims: &Claims{CommitID: commitID, Permissions: 2}, out: make(chan []byte, sendQueue), cancel: func() {}}
}

// A document reopened while its last editor's connection is closing (a page
// reload) must not open empty: the newcomer either gets the pending updates
// or is told its commit is stale, so that it loads the new one.
func TestJoinWhileLastEditorLeaves(t *testing.T) {
	b := &memBackend{started: make(chan struct{}), release: make(chan struct{}), applied: make(chan struct{})}
	h := NewHub(b, slog.New(slog.NewTextHandler(io.Discard, nil)))
	doc := Doc{"vol", "link"}

	first := testConn("")
	rm, err := h.join(doc, first)
	if err != nil {
		t.Fatal(err)
	}
	<-first.out // ready events
	first.out = make(chan []byte, sendQueue)
	if err := rm.updates(first, [][]byte{MarshalDocumentUpdate([]byte("hello"), 1, "alice", "u-1")}); err != nil {
		t.Fatal(err)
	}

	left := make(chan struct{})
	go func() { h.leave(rm, first); close(left) }()
	<-b.started

	second := testConn("") // its token was made before the commit
	joined := make(chan error, 1)
	go func() {
		_, err := h.join(doc, second)
		joined <- err
	}()
	select {
	case err = <-joined:
	case <-time.After(200 * time.Millisecond):
		// The join waits for the commit; let it finish.
		b.releaseOnce.Do(func() { close(b.release) })
		err = <-joined
	}
	<-left

	if errors.Is(err, errStale) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	msg, err := UnmarshalServerMessage(<-second.out)
	if err != nil {
		t.Fatal(err)
	}
	if len(msg.Updates) == 0 {
		t.Fatal("the document reopened with neither its pending updates nor a stale commit: it shows empty")
	}
}

type openBackend struct{ memBackend }

func (b *openBackend) Commit(Doc) (string, error) { return "", nil }

// One token opens any number of connections while it is valid, and a public
// link needs no account: the connections of one document, one user and one
// public link are limited, and a closed one frees its place.
func TestConnectionLimits(t *testing.T) {
	h := NewHub(&openBackend{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	h.MaxRoomConns, h.MaxUserConns, h.MaxShareURLConns = 3, 2, 2
	as := func(user, url string) *conn {
		c := testConn("")
		c.claims.UserID, c.claims.ShareURLID = user, url
		return c
	}
	doc := Doc{"vol", "a"}
	rm, err := h.join(doc, as("alice", ""))
	if err != nil {
		t.Fatal(err)
	}
	second := as("alice", "")
	if _, err := h.join(Doc{"vol", "b"}, second); err != nil {
		t.Fatal(err)
	}
	if _, err := h.join(Doc{"vol", "c"}, as("alice", "")); !errors.Is(err, errFull) {
		t.Fatalf("third connection of one user: %v, want errFull", err)
	}
	h.leave(h.rooms[Doc{"vol", "b"}], second)
	if _, err := h.join(Doc{"vol", "c"}, as("alice", "")); err != nil {
		t.Fatalf("after one closed: %v", err)
	}
	if _, err := h.join(doc, as("", "url1")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.join(doc, as("", "url1")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.join(doc, as("bob", "")); !errors.Is(err, errFull) {
		t.Fatalf("fourth connection to one document: %v, want errFull", err)
	}
	if _, err := h.join(Doc{"vol", "d"}, as("", "url1")); !errors.Is(err, errFull) {
		t.Fatalf("third connection through one link: %v, want errFull", err)
	}
	if n := len(rm.conns); n != 3 {
		t.Fatalf("room has %d connections, want 3", n)
	}
}

// Visitors of public links, all links together, get at most part of a
// document's room: the rest stays for signed-in users, so that one visitor
// (whose link allows more connections than a room) cannot lock the owner
// and the editors out of their own document.
func TestPublicConnectionsLeaveRoomForUsers(t *testing.T) {
	h := NewHub(&openBackend{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if h.MaxRoomPublicConns <= 0 || h.MaxRoomPublicConns > h.MaxRoomConns/2 {
		t.Fatalf("public connections may take %d of a room of %d", h.MaxRoomPublicConns, h.MaxRoomConns)
	}
	as := func(user, url string) *conn {
		c := testConn("")
		c.claims.UserID, c.claims.ShareURLID = user, url
		return c
	}
	doc := Doc{"vol", "a"}
	public := 0
	for i := 0; i < h.MaxRoomConns; i++ {
		url := "url1"
		if i%2 == 1 {
			url = "url2"
		}
		if _, err := h.join(doc, as("", url)); err != nil {
			if !errors.Is(err, errFull) {
				t.Fatal(err)
			}
			break
		}
		public++
	}
	if public != h.MaxRoomPublicConns {
		t.Fatalf("public links opened %d connections to one document, want %d", public, h.MaxRoomPublicConns)
	}
	for i := 0; i < h.MaxRoomConns-public; i++ {
		if _, err := h.join(doc, as(fmt.Sprint("user", i), "")); err != nil {
			t.Fatalf("signed-in connection %d with %d public ones: %v", i, public, err)
		}
	}
}

type countingBackend struct {
	openBackend
	commits int
}

func (b *countingBackend) Commit(Doc) (string, error) { b.commits++; return "", nil }

// Only a writer can ask for a commit, which writes to the database.
func TestDebugCommitNeedsWrite(t *testing.T) {
	b := &countingBackend{}
	h := NewHub(b, slog.New(slog.NewTextHandler(io.Discard, nil)))
	reader, writer := testConn(""), testConn("")
	reader.claims.Permissions, reader.claims.UserID, writer.claims.UserID = 1, "r", "w"
	rm, err := h.join(Doc{"vol", "a"}, reader)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.join(Doc{"vol", "a"}, writer); err != nil {
		t.Fatal(err)
	}
	rm.pending = 1
	rm.events(reader, []*Event{{Type: EventDebugCommit}})
	if b.commits != 0 {
		t.Fatal("a reader's debug commit committed")
	}
	rm.events(writer, []*Event{{Type: EventDebugCommit}})
	if b.commits != 1 {
		t.Fatalf("a writer's debug commit: %d commits", b.commits)
	}
}
