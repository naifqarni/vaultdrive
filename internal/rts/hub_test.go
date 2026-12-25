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

func (b *memBackend) Commit(Doc) (string, int, error) {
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
		return "", 0, nil
	}
	b.n++
	b.commit = "commit-" + string(rune('0'+b.n))
	n := len(b.pending)
	b.pending = nil
	close(b.applied)
	return b.commit, n, nil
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

func (b *openBackend) Commit(Doc) (string, int, error) { return "", 0, nil }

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

func (b *countingBackend) Commit(Doc) (string, int, error) { b.commits++; return "", 0, nil }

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

// slowBackend stores updates in memory; AddUpdates and Commit can be held
// until a test lets them go.
type slowBackend struct {
	mu       sync.Mutex
	stored   [][]byte
	writes   int // AddUpdates calls
	commits  int
	addGate  chan struct{} // when set, each AddUpdates waits for a receive
	addIn    chan struct{} // signalled when an AddUpdates is waiting
	commitIn chan struct{} // when set, Commit signals, then waits on commitGo
	commitGo chan struct{}
	failAdd  error
}

func (b *slowBackend) LatestCommit(Doc) (string, error)     { return "", nil }
func (b *slowBackend) PendingUpdates(Doc) ([][]byte, error) { return nil, nil }

func (b *slowBackend) AddUpdates(_ Doc, u [][]byte) error {
	if b.addGate != nil {
		b.addIn <- struct{}{}
		<-b.addGate
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.failAdd != nil {
		return b.failAdd
	}
	b.writes++
	b.stored = append(b.stored, u...)
	return nil
}

func (b *slowBackend) Commit(Doc) (string, int, error) {
	b.mu.Lock()
	n := len(b.stored)
	b.mu.Unlock()
	if b.commitIn != nil {
		b.commitIn <- struct{}{}
		<-b.commitGo
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.commits++
	return fmt.Sprint("commit-", b.commits), n, nil
}

func update(id string) []byte { return MarshalDocumentUpdate([]byte(id), 1, "alice", id) }

// recv returns the next message queued for c, failing after a while.
func recv(t *testing.T, c *conn) *ServerMessage {
	t.Helper()
	select {
	case b := <-c.out:
		m, err := UnmarshalServerMessage(b)
		if err != nil {
			t.Fatal(err)
		}
		return m
	case <-time.After(5 * time.Second):
		t.Fatal("no message")
		return nil
	}
}

func joined(t *testing.T, h *Hub, doc Doc, user string) (*room, *conn) {
	t.Helper()
	c := testConn("")
	c.claims.UserID = user
	rm, err := h.join(doc, c)
	if err != nil {
		t.Fatal(err)
	}
	for m := recv(t, c); ; m = recv(t, c) { // up to the ready events
		if len(m.Events) > 0 && m.Events[len(m.Events)-1].Type == EventServerSentEverything {
			break
		}
	}
	return rm, c
}

// Updates that arrive while the room's previous ones are being stored are
// stored together in the next write, in the order they arrived, and nobody
// is acknowledged or sent an update before it is stored.
func TestUpdatesAreStoredTogetherInOrder(t *testing.T) {
	b := &slowBackend{addGate: make(chan struct{}), addIn: make(chan struct{})}
	h := NewHub(b, slog.New(slog.NewTextHandler(io.Discard, nil)))
	doc := Doc{"vol", "a"}
	rm, watcher := joined(t, h, doc, "w")
	var senders []*conn
	for i := 0; i < 4; i++ {
		_, c := joined(t, h, doc, fmt.Sprint("u", i))
		senders = append(senders, c)
	}
	drain := func(c *conn) {
		for {
			select {
			case <-c.out:
			default:
				return
			}
		}
	}
	drain(watcher)
	for _, c := range senders {
		drain(c)
	}

	errs := make(chan error, len(senders))
	go func() { errs <- rm.updates(senders[0], [][]byte{update("u-0")}) }()
	<-b.addIn // the first write is in flight
	for i := 1; i < len(senders); i++ {
		i := i
		go func() { errs <- rm.updates(senders[i], [][]byte{update(fmt.Sprint("u-", i))}) }()
		time.Sleep(20 * time.Millisecond) // so that they queue in this order
	}
	select {
	case <-watcher.out:
		t.Fatal("an update was relayed before it was stored")
	case <-senders[0].out:
		t.Fatal("an update was acknowledged before it was stored")
	default:
	}
	b.addGate <- struct{}{} // first write
	<-b.addIn               // the second, with everything that queued meanwhile
	b.addGate <- struct{}{}
	for range senders {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if b.writes != 2 {
		t.Fatalf("%d writes for 4 messages, 3 of them sent during the first write: want 2", b.writes)
	}
	var got []string
	for range senders {
		m := recv(t, watcher)
		for _, u := range m.Updates {
			id, _ := UpdateUUID(u)
			got = append(got, id)
		}
	}
	if want := "[u-0 u-1 u-2 u-3]"; fmt.Sprint(got) != want {
		t.Fatalf("relayed %v, want %v", got, want)
	}
	b.mu.Lock()
	var stored []string
	for _, u := range b.stored {
		id, _ := UpdateUUID(u)
		stored = append(stored, id)
	}
	b.mu.Unlock()
	if fmt.Sprint(stored) != fmt.Sprint(got) {
		t.Fatalf("stored %v, relayed %v", stored, got)
	}
	for i, c := range senders {
		m := recv(t, c)
		for len(m.Acks) == 0 { // the others' updates
			m = recv(t, c)
		}
		if fmt.Sprint(m.Acks) != fmt.Sprint([]string{fmt.Sprint("u-", i)}) {
			t.Fatalf("sender %d got acks %v", i, m.Acks)
		}
	}
}

// An update that could not be stored is neither acknowledged nor relayed.
func TestUnstoredUpdatesAreNotAcknowledged(t *testing.T) {
	b := &slowBackend{failAdd: errors.New("database down")}
	h := NewHub(b, slog.New(slog.NewTextHandler(io.Discard, nil)))
	doc := Doc{"vol", "a"}
	rm, sender := joined(t, h, doc, "s")
	_, watcher := joined(t, h, doc, "w")
	<-sender.out // asked to announce itself to the watcher
	if err := rm.updates(sender, [][]byte{update("u-1")}); err == nil {
		t.Fatal("no error")
	}
	select {
	case <-sender.out:
		t.Fatal("acknowledged")
	case <-watcher.out:
		t.Fatal("relayed")
	default:
	}
}

// A commit rewrites the whole document; while it is written, the room goes on
// storing, relaying and acknowledging updates, and those it did not fold stay
// pending for the next commit.
func TestUpdatesFlowDuringCommit(t *testing.T) {
	b := &slowBackend{commitIn: make(chan struct{}), commitGo: make(chan struct{})}
	h := NewHub(b, slog.New(slog.NewTextHandler(io.Discard, nil)))
	h.CommitThreshold = 2
	doc := Doc{"vol", "a"}
	rm, sender := joined(t, h, doc, "s")
	for i := 0; i < 2; i++ {
		if err := rm.updates(sender, [][]byte{update(fmt.Sprint("u-", i))}); err != nil {
			t.Fatal(err)
		}
		recv(t, sender)
	}
	<-b.commitIn // the threshold started a commit, which is held
	done := make(chan error, 1)
	go func() { done <- rm.updates(sender, [][]byte{update("u-2")}) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("an update waited for the commit")
	}
	if m := recv(t, sender); fmt.Sprint(m.Acks) != "[u-2]" {
		t.Fatalf("acks %v", m.Acks)
	}
	close(b.commitGo) // it folds the two updates stored before it began
	m := recv(t, sender)
	if len(m.Events) != 1 || m.Events[0].Type != EventCommitUpdated {
		t.Fatalf("want the commit announced, got %+v", m)
	}
	rm.mu.Lock()
	defer rm.mu.Unlock()
	if rm.pending != 1 {
		t.Fatalf("%d updates pending after the commit, want 1 (the one stored during it)", rm.pending)
	}
	if rm.timer == nil {
		t.Fatal("no commit scheduled for the update stored during the commit")
	}
}
