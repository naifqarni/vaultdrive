package server_test

import (
	"bytes"
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/rts"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// Two editors of one document, each connected to a different server sharing
// the database, see each other's updates, presence and commits.
func TestDocsEditingAcrossServers(t *testing.T) {
	dir := t.TempDir()
	st := openTestStore(t, dir)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	start := func() (*server.Server, string) {
		srv, err := server.New(testConfig(t, server.Config{DataDir: dir}), st)
		if err != nil {
			t.Fatal(err)
		}
		go srv.RunDocsSync(ctx)
		hs := httptest.NewServer(srv)
		t.Cleanup(hs.Close)
		return srv, hs.URL
	}
	srvA, baseA := start()
	srvB, baseB := start()

	c := &client{t: t, base: baseA}
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	if status, res := c.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	v, root := c.bootstrap()
	doc := c.createDoc(v, root, 1)
	dp := "/docs/volumes/" + v + "/documents/" + doc

	// Give both listeners time to connect: a hello sent before the other
	// server listens is missed (its listener then says hello itself).
	time.Sleep(300 * time.Millisecond)

	// An update stored before the second server has a room.
	a := connect(t, baseA, token(t, c, dp, nil))
	a.joined(0)
	du0, _ := newUpdate("alice@example.test")
	a.send(rts.MarshalClientUpdates([][]byte{du0}))
	if m := a.read(); m.Type != rts.ServerMessageAck {
		t.Fatalf("ack: %+v", m)
	}

	b := connect(t, baseB, token(t, c, dp, nil))
	b.joined(1) // the pending update, read from the database

	for start := time.Now(); !srvA.DocsShared(v, doc) || !srvB.DocsShared(v, doc); time.Sleep(10 * time.Millisecond) {
		if time.Since(start) > 5*time.Second {
			t.Fatalf("rooms never found each other: a %v, b %v", srvA.DocsShared(v, doc), srvB.DocsShared(v, doc))
		}
	}

	// Small updates travel in the message, large ones are read back; both
	// arrive once.
	small, _ := newUpdate("alice@example.test")
	large := rts.MarshalDocumentUpdate(randBytes(20000), uint64(time.Now().UnixMilli()), "alice@example.test", "large")
	for _, du := range [][]byte{small, large} {
		a.send(rts.MarshalClientUpdates([][]byte{du}))
		if m := a.read(); m.Type != rts.ServerMessageAck {
			t.Fatalf("ack: %+v", m)
		}
		if m := b.read(); m.Type != rts.ServerRelayDocumentUpdates || len(m.Updates) != 1 || !bytes.Equal(m.Updates[0], du) {
			t.Fatalf("relayed update: %+v", m)
		}
	}
	// And the other way.
	fromB, _ := newUpdate("alice@example.test")
	b.send(rts.MarshalClientUpdates([][]byte{fromB}))
	if m := b.read(); m.Type != rts.ServerMessageAck {
		t.Fatalf("ack: %+v", m)
	}
	if m := a.read(); m.Type != rts.ServerRelayDocumentUpdates || len(m.Updates) != 1 || !bytes.Equal(m.Updates[0], fromB) {
		t.Fatalf("relayed update to a: %+v", m)
	}

	// Presence.
	addr := "alice@example.test"
	presence := &rts.Event{Type: rts.EventPresence, Content: randBytes(50), Version: 1, Timestamp: 1, AuthorAddress: &addr}
	b.send(rts.MarshalClientEvents(presence))
	if ev := a.expectEvents(rts.EventPresence); !bytes.Equal(ev[0].Content, presence.Content) {
		t.Fatalf("relayed presence: %+v", ev[0])
	}

	// A commit made on one server is announced on both. While both servers
	// have the document open, a commit leaves the last few seconds of
	// updates pending; without that grace it folds everything.
	defer server.SetSharedCommitGrace(0)()
	a.send(rts.MarshalClientEvents(&rts.Event{Type: rts.EventDebugCommit, Version: 1, Timestamp: 1, AuthorAddress: &addr}))
	idA := commitID(t, a.expectEvents(rts.EventCommitUpdated)[0])
	if idB := commitID(t, b.expectEvents(rts.EventCommitUpdated)[0]); idB != idA {
		t.Fatalf("commit announced as %s on a, %s on b", idA, idB)
	}
}

// A commit that leaves young updates pending folds only a prefix in
// sequence order: an older update stored after a younger one (servers'
// clocks differ) is neither folded nor deleted.
func TestDocsCommitGraceFoldsPrefix(t *testing.T) {
	c, st, srv := newServerWith(t, server.Config{})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	if status, res := c.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	v, root := c.bootstrap()
	doc := c.createDoc(v, root, 1)
	q := st.SystemQ("test")
	for _, created := range []int64{100, 300, 150} { // the third: a server whose clock is behind
		if _, err := q.Exec(`INSERT INTO doc_updates(volume_id,link_id,data,created) VALUES(?,?,?,?)`, v, doc, randBytes(10), created); err != nil {
			t.Fatal(err)
		}
	}
	if _, folded, err := srv.CommitDocUpTo(v, doc, 200); err != nil || folded != 1 {
		t.Fatalf("folded %d: %v", folded, err)
	}
	var left int
	if err := q.QueryRow(`SELECT COUNT(*) FROM doc_updates WHERE volume_id=? AND link_id=?`, v, doc).Scan(&left); err != nil || left != 2 {
		t.Fatalf("%d updates left pending, want 2: %v", left, err)
	}
}
