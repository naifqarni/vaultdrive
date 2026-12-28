package server_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/coder/websocket"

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
	// Whether an update is stored: pending, or folded into the newest
	// commit once old enough.
	stored := func(du []byte) bool {
		t.Helper()
		rows, err := st.SystemQ("test").Query(`SELECT data FROM doc_updates WHERE volume_id=? AND link_id=?`, v, doc)
		if err != nil {
			t.Fatal(err)
		}
		var all [][]byte
		for rows.Next() {
			var u []byte
			if err := rows.Scan(&u); err != nil {
				t.Fatal(err)
			}
			all = append(all, u)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			t.Fatal(err)
		}
		var data []byte
		err = st.SystemQ("test").QueryRow(`SELECT data FROM doc_commits WHERE volume_id=? AND link_id=? ORDER BY rowid DESC LIMIT 1`, v, doc).Scan(&data)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			t.Fatal(err)
		default:
			commit, err := rts.UnmarshalCommit(data)
			if err != nil {
				t.Fatal(err)
			}
			all = append(all, commit.Updates...)
		}
		for _, u := range all {
			if bytes.Equal(u, du) {
				return true
			}
		}
		return false
	}

	// hold runs fn in a transaction that stays open until the returned
	// function is called. With VAULTDRIVE_TEST_TX_REPLAY the first run is
	// rolled back: it does not wait, so the one held is the one that commits.
	// It runs on a pool of its own, as another server would: the server's
	// pool may have one connection only (VAULTDRIVE_TEST_ONE_CONN).
	other, err := st.Another()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { other.Close() })
	other.ReplayTx = st.ReplayTx
	hold := func(fn func(tx *sql.Tx) error) (release func()) {
		in, out := make(chan error), make(chan struct{})
		done := make(chan error, 1)
		go func() {
			replay, held := other.ReplayTx, false
			done <- other.TxContext(store.System(context.Background(), "test"), func(tx *sql.Tx) error {
				err := fn(tx)
				if replay {
					replay = false
					return err
				}
				if !held {
					held = true
					in <- err
					<-out
				}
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
	first := du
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
	refused := du
	ed.send(rts.MarshalClientUpdates([][]byte{du}))
	time.Sleep(300 * time.Millisecond) // the update is waiting for the folder's row
	release()
	if code := closeCode(t, ed); code != rts.CloseInternalError {
		t.Fatalf("an edit stored while its folder was trashed (closed with %d)", code)
	}
	if !stored(first) {
		t.Fatal("the update before the trash was not stored")
	}
	if stored(refused) {
		t.Fatal("an update was stored while its folder was trashed")
	}
}

// Deleting a folder while a document in it is being edited (as deleting an
// organization's shared drive does) waits for the update being stored and
// removes it too. The relay locks the document's folders from the top down,
// the order deleteTree deletes them in, so the two do not deadlock (Postgres
// would then stall both for its deadlock_timeout and abort one).
func TestDocsRelayDeleteFolderWhileEditing(t *testing.T) {
	c, st := newServer(t)
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	if status, res := c.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	v, root := c.bootstrap()
	for i := 0; i < 10; i++ {
		dir := c.folder(v, root, fmt.Sprint("dir", i))
		sub := c.folder(v, dir, "sub")
		doc := c.createDoc(v, sub, 1)
		dp := "/docs/volumes/" + v + "/documents/" + doc
		stop := make(chan struct{})
		for range 3 {
			ed := connect(t, c.base, token(t, c, dp, nil))
			go func() { // edit as fast as the relay acknowledges
				for {
					select {
					case <-stop:
						return
					default:
					}
					du, _ := newUpdate("alice@example.test")
					if ed.ws.Write(context.Background(), websocket.MessageBinary, rts.MarshalClientUpdates([][]byte{du})) != nil {
						return
					}
					time.Sleep(time.Millisecond)
				}
			}()
			go func() {
				for {
					if _, _, err := ed.ws.Read(context.Background()); err != nil {
						return
					}
				}
			}()
			t.Cleanup(func() { ed.ws.CloseNow() })
		}
		time.Sleep(100 * time.Millisecond)
		retries := st.TxRetries.Load()
		// What deleteTree does, slowed down so that the relay runs in between.
		err := st.TxContext(store.WithLocks(store.System(context.Background(), "test"), "volume:"+v), func(tx *sql.Tx) error {
			for _, id := range []string{dir, sub, doc} {
				if _, err := tx.Exec(`DELETE FROM links WHERE volume_id=? AND id=?`, v, id); err != nil {
					return err
				}
				time.Sleep(20 * time.Millisecond)
				if _, err := tx.Exec(`DELETE FROM doc_updates WHERE volume_id=? AND link_id=?`, v, id); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if n := st.TxRetries.Load() - retries; n > 0 {
			t.Errorf("deleting a folder while its document was edited deadlocked (%d retries)", n)
		}
		time.Sleep(100 * time.Millisecond)
		var n int
		if err := st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM doc_updates WHERE volume_id=? AND link_id=?`, v, doc).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("%d updates of a deleted document left behind", n)
		}
		close(stop)
	}
}
