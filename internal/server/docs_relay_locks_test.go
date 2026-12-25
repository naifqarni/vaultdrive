package server_test

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/rts"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// On Postgres the relay stores a document's updates without locking its
// volume, so editing does not wait for the other writes to that volume (an
// organization's shared drive) or for the volume's other documents. It holds
// the document's link and folders instead: trashing a folder above the
// document while an update is being stored either lands first, and the
// update is refused, or waits for the update.
func TestDocsRelayLocksTheDocumentNotTheVolume(t *testing.T) {
	if os.Getenv("VAULTDRIVE_TEST_POSTGRES") == "" {
		t.Skip("on SQLite transactions run one at a time")
	}
	c, st := newServer(t)
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	if status, res := c.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	v, root := c.bootstrap()
	dir := c.folder(v, root, "dir")
	doc := c.createDoc(v, dir, 1)
	dp := "/docs/volumes/" + v + "/documents/" + doc
	ed := connect(t, c.base, token(t, c, dp, nil))
	ed.joined(0)

	// hold runs fn in a transaction that stays open until the returned
	// function is called.
	hold := func(fn func(tx *sql.Tx) error) (release func()) {
		in, out := make(chan error), make(chan struct{})
		done := make(chan error, 1)
		go func() {
			done <- st.TxContext(store.System(context.Background(), "test"), func(tx *sql.Tx) error {
				err := fn(tx)
				in <- err
				<-out
				return err
			})
		}()
		if err := <-in; err != nil {
			t.Fatal(err)
		}
		return func() {
			close(out)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
	}
	acked := func(id string, within time.Duration) bool {
		t.Helper()
		got := make(chan *rts.ServerMessage, 1)
		go func() { got <- ed.read() }()
		select {
		case m := <-got:
			if m.Type != rts.ServerMessageAck || len(m.Acks) != 1 || m.Acks[0] != id {
				t.Fatalf("want the ack of %s, got %+v", id, m)
			}
			return true
		case <-time.After(within):
			return false
		}
	}

	// Another write to the volume is in progress.
	release := hold(func(tx *sql.Tx) error { return store.Lock(tx, "volume:"+v) })
	du, id := newUpdate("alice@example.test")
	ed.send(rts.MarshalClientUpdates([][]byte{du}))
	if !acked(id, 3*time.Second) {
		t.Fatal("an edit waited for another write to its volume")
	}
	release()

	// The document's folder is being trashed: the edit waits, then is refused.
	release = hold(func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE links SET state=2 WHERE volume_id=? AND id=?`, v, dir)
		return err
	})
	du, _ = newUpdate("alice@example.test")
	ed.send(rts.MarshalClientUpdates([][]byte{du}))
	time.Sleep(300 * time.Millisecond) // the update is waiting for the folder's row
	release()
	if code := closeCode(t, ed); code != rts.CloseInternalError {
		t.Fatalf("an edit stored while its folder was trashed (closed with %d)", code)
	}
	var n int
	if err := st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM doc_updates WHERE volume_id=? AND link_id=?`, v, doc).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("%d updates stored, want 1 (the one before the trash)", n)
	}
}
