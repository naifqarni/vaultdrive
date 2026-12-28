package rts

import (
	"bytes"
	"io"
	"log/slog"
	"sync"
	"testing"

	"github.com/coder/websocket"
)

// seqBackend numbers updates, as the database does, for two hubs sharing it.
type seqBackend struct {
	mu      sync.Mutex
	next    int64
	seqs    []int64
	pending [][]byte
}

func (b *seqBackend) LatestCommit(Doc) (string, error) { return "", nil }
func (b *seqBackend) PendingUpdates(d Doc) ([][]byte, error) {
	_, u, err := b.PendingSeq(d)
	return u, err
}
func (b *seqBackend) AddUpdates(d Doc, u [][]byte) error {
	_, err := b.AddUpdatesSeq(d, u)
	return err
}
func (b *seqBackend) Commit(Doc) (string, int, error) { return "", 0, nil }
func (b *seqBackend) AddUpdatesSeq(_ Doc, u [][]byte) ([]int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []int64
	for _, x := range u {
		b.next++
		b.seqs, b.pending, out = append(b.seqs, b.next), append(b.pending, x), append(out, b.next)
	}
	return out, nil
}
func (b *seqBackend) PendingSeq(Doc) ([]int64, [][]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]int64(nil), b.seqs...), append([][]byte(nil), b.pending...), nil
}
func (b *seqBackend) UpdatesBetween(_ Doc, from, to int64) ([]int64, [][]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var s []int64
	var u [][]byte
	for i, q := range b.seqs {
		if q >= from && q <= to {
			s, u = append(s, q), append(u, b.pending[i])
		}
	}
	return s, u, nil
}

// quietPeers drops what a hub sends: the test plays the other server.
type quietPeers struct{}

func (quietPeers) Hello(Doc)                                    {}
func (quietPeers) Here(Doc)                                     {}
func (quietPeers) Ready(Doc)                                    {}
func (quietPeers) Events(Doc, []byte)                           {}
func (quietPeers) Commit(Doc, string)                           {}
func (quietPeers) Disconnect(Doc, websocket.StatusCode, string) {}

// updatesSent returns the updates queued for c since the last call.
func updatesSent(t *testing.T, c *conn) [][]byte {
	t.Helper()
	var out [][]byte
	for {
		select {
		case msg := <-c.out:
			m, err := UnmarshalServerMessage(msg)
			if err != nil {
				t.Fatal(err)
			}
			if m.Type == ServerRelayDocumentUpdates {
				out = append(out, m.Updates...)
			}
		default:
			return out
		}
	}
}

// Updates stored on either server before the rooms knew of each other
// reach the other server's editors once they do, and nothing arrives twice.
func TestPeersCatchUpWithoutRepeats(t *testing.T) {
	b := &seqBackend{}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ha, hb := NewHub(b, log), NewHub(b, log)
	ha.Peers, hb.Peers = quietPeers{}, quietPeers{}
	doc := Doc{"vol", "link"}
	u := func(s string) []byte { return MarshalDocumentUpdate([]byte(s), 1, "alice", s) }

	ca := testConn("")
	rmA, err := ha.join(doc, ca)
	if err != nil {
		t.Fatal(err)
	}
	if err := rmA.updates(ca, [][]byte{u("u1")}); err != nil { // before b's room exists
		t.Fatal(err)
	}
	cb := testConn("")
	rmB, err := hb.join(doc, cb)
	if err != nil {
		t.Fatal(err)
	}
	if got := updatesSent(t, cb); len(got) != 1 || !bytes.Equal(got[0], u("u1")) {
		t.Fatalf("joined with %d updates", len(got))
	}
	if err := rmB.updates(cb, [][]byte{u("u2")}); err != nil { // before a knows of b's room
		t.Fatal(err)
	}
	updatesSent(t, ca)

	ha.PeerHello(doc) // b's hello: a catches up on u2 only
	if got := updatesSent(t, ca); len(got) != 1 || !bytes.Equal(got[0], u("u2")) {
		t.Fatalf("a caught up with %q", got)
	}
	hb.PeerHere(doc) // a's answer: b has everything already
	ha.PeerReady(doc)
	if got := append(updatesSent(t, ca), updatesSent(t, cb)...); len(got) != 0 {
		t.Fatalf("repeated %d updates", len(got))
	}
	if !ha.Shared(doc) || !hb.Shared(doc) {
		t.Fatal("rooms not shared")
	}

	// From now on a's updates are relayed by message, once.
	if err := rmA.updates(ca, [][]byte{u("u3")}); err != nil {
		t.Fatal(err)
	}
	seqs, ups, _ := b.UpdatesBetween(doc, 3, 3)
	hb.PeerUpdates(doc, seqs, ups, 3, 3, 1)
	hb.PeerUpdates(doc, nil, nil, 3, 3, 1) // the same, read back
	if got := updatesSent(t, cb); len(got) != 1 || !bytes.Equal(got[0], u("u3")) {
		t.Fatalf("b got %q", got)
	}
}

// An update from the other server may arrive before its answer to hello:
// the first message from it, whatever its kind, triggers the catch-up.
func TestPeersUpdateBeforeHere(t *testing.T) {
	b := &seqBackend{}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ha, hb := NewHub(b, log), NewHub(b, log)
	ha.Peers, hb.Peers = quietPeers{}, quietPeers{}
	doc := Doc{"vol", "link"}
	u := func(s string) []byte { return MarshalDocumentUpdate([]byte(s), 1, "alice", s) }

	cb := testConn("")
	if _, err := hb.join(doc, cb); err != nil {
		t.Fatal(err)
	}
	ca := testConn("")
	rmA, err := ha.join(doc, ca)
	if err != nil {
		t.Fatal(err)
	}
	updatesSent(t, cb)
	if err := rmA.updates(ca, [][]byte{u("u1")}); err != nil { // a not shared yet: not announced
		t.Fatal(err)
	}
	ha.PeerHello(doc)
	if err := rmA.updates(ca, [][]byte{u("u2")}); err != nil { // announced
		t.Fatal(err)
	}
	seqs, ups, _ := b.UpdatesBetween(doc, 2, 2)
	hb.PeerUpdates(doc, seqs, ups, 2, 2, 1) // before here
	hb.PeerHere(doc)
	got := updatesSent(t, cb)
	if len(got) != 2 || !bytes.Equal(got[0], u("u1")) || !bytes.Equal(got[1], u("u2")) {
		t.Fatalf("b got %q", got)
	}
}
