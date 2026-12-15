package server_test

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/blobstore"
	"github.com/naifqarni/vaultdrive/internal/blobstore/blobtest"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// rewriteEnv is a signed-in user on a server whose block store can hold a
// write, with one draft file whose single block has an upload link.
type rewriteEnv struct {
	c                 *client
	st                *store.Store
	srv               *server.Server
	dir               *blobstore.Dir
	faulty            *blobtest.Faulty
	v, root           string
	linkID, revID     string
	blockID, url, tok string
	first             []byte
}

func newRewriteEnv(t *testing.T, clock func() time.Time) *rewriteEnv {
	dir, err := blobstore.NewDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := blobtest.NewFaulty(dir)
	c, st, srv := newServerWith(t, server.Config{Blocks: f, Now: clock})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	if status, res := c.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	e := &rewriteEnv{c: c, st: st, srv: srv, dir: dir, faulty: f}
	e.v, e.root = c.bootstrap()
	var code []byte
	e.linkID, e.revID, code = c.createDraftFile(e.v, e.root, "f.bin", "client-1")
	e.first = randBytes(5000)
	up := c.ok("POST", "/drive/blocks", J{"AddressID": c.primaryAddressID(), "VolumeID": e.v, "LinkID": e.linkID, "RevisionID": e.revID,
		"BlockList": []J{{"Index": 1, "EncSignature": "sig", "Verifier": J{"Token": xor32(code, e.first)}}}, "ThumbnailList": []J{}})
	l := up["UploadLinks"].([]any)[0].(J)
	e.url, e.tok = l["BareURL"].(string), l["Token"].(string)
	e.blockID, _ = l["BlockID"].(string)
	if e.blockID == "" {
		st.SystemQ("test").QueryRow(`SELECT id FROM blocks WHERE revision_id=?`, e.revID).Scan(&e.blockID)
	}
	return e
}

// variant is other data that passes the same verifier (same first bytes).
func (e *rewriteEnv) variant() []byte {
	b := randBytes(len(e.first))
	copy(b, e.first[:64])
	return b
}

func (e *rewriteEnv) download(t *testing.T) []byte {
	t.Helper()
	rev := e.c.ok("GET", "/drive/v2/volumes/"+e.v+"/files/"+e.linkID+"/revisions/"+e.revID, nil)["Revision"].(J)
	b0 := rev["Blocks"].([]any)[0].(J)
	status, got := e.c.storage("GET", b0["BareURL"].(string), b0["Token"].(string), nil)
	if status != http.StatusOK {
		t.Fatalf("download: %d %s", status, got)
	}
	if b0["Hash"] != sha256Base64(got) {
		t.Fatalf("the block's hash %v does not match its data", b0["Hash"])
	}
	return got
}

// keys lists what the block store holds for the block.
func (e *rewriteEnv) keys(t *testing.T) []string {
	t.Helper()
	var out []string
	e.dir.List(context.Background(), func(id string, _ time.Time) error {
		if strings.HasPrefix(id, e.blockID) {
			out = append(out, id)
		}
		return nil
	})
	return out
}

// An upload attempt still in flight when the file is committed (a retry
// with other bytes, which the client no longer waits for) must not change
// the committed file's data.
func TestLateUploadAttemptCannotRewriteCommittedBlock(t *testing.T) {
	e := newRewriteEnv(t, nil)
	if st, body := e.c.storage("POST", e.url, e.tok, e.first); st != 200 {
		t.Fatalf("first attempt: %d %s", st, body)
	}
	// The second attempt is held in the block store, past every check.
	reached, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	hook := func(string) {
		once.Do(func() { close(reached); <-release })
	}
	e.faulty.BeforePut.Store(&hook)
	late := e.variant()
	done := make(chan int)
	go func() {
		st, _ := e.c.storage("POST", e.url, e.tok, late)
		done <- st
	}()
	<-reached
	e.c.commitRevision(e.v, e.linkID, e.revID)
	close(release)
	if st := <-done; st == http.StatusOK {
		t.Fatal("the late attempt was accepted after the commit")
	}
	if got := e.download(t); !bytes.Equal(got, e.first) {
		t.Fatal("the committed block was rewritten by a late attempt")
	}
	if k := e.keys(t); len(k) != 1 {
		t.Fatalf("stored data for the block: %v", k)
	}
}

// Rewrites of a draft's block still replace its data, and concurrent
// attempts leave a row whose hash matches the data it names, with no
// stored data left behind.
func TestDraftBlockRewrites(t *testing.T) {
	e := newRewriteEnv(t, nil)
	if st, body := e.c.storage("POST", e.url, e.tok, e.first); st != 200 {
		t.Fatalf("first attempt: %d %s", st, body)
	}
	second := e.variant()
	if st, body := e.c.storage("POST", e.url, e.tok, second); st != 200 {
		t.Fatalf("rewrite: %d %s", st, body)
	}
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.c.storage("POST", e.url, e.tok, e.variant())
		}()
	}
	wg.Wait()
	e.c.commitRevision(e.v, e.linkID, e.revID)
	e.download(t) // checks the hash against the data
	if k := e.keys(t); len(k) != 1 {
		t.Fatalf("stored data for the block: %v", k)
	}
}

// The garbage collector keeps data stored under a key, copies take it
// along, and deleting the file removes it.
func TestBlockKeysThroughGCCopyAndDelete(t *testing.T) {
	start := time.Now()
	clock := &fakeClock{t: start}
	e := newRewriteEnv(t, clock.Now)
	e.c.storage("POST", e.url, e.tok, e.first)
	data := e.variant()
	e.c.storage("POST", e.url, e.tok, data)
	e.c.commitRevision(e.v, e.linkID, e.revID)
	keys := e.keys(t)
	if len(keys) != 1 || keys[0] == e.blockID {
		t.Fatalf("stored keys: %v", keys)
	}
	// Old enough to be taken for a stray if the row's key were ignored.
	past := start.Add(-48 * time.Hour)
	if err := os.Chtimes(e.dir.Path(keys[0]), past, past); err != nil {
		t.Fatal(err)
	}
	clock.Set(start.Add(48 * time.Hour))
	if _, err := e.srv.CollectGarbage(); err != nil {
		t.Fatal(err)
	}
	if got := e.download(t); !bytes.Equal(got, data) {
		t.Fatal("the garbage collector removed a block's data")
	}

	// A copy of the file reads the same data.
	dst := e.c.folder(e.v, e.root, "dst")
	res := e.c.ok("POST", "/drive/volumes/"+e.v+"/links/"+e.linkID+"/copy", J{"TargetVolumeID": e.v, "TargetParentLinkID": dst,
		"Name": "enc:copy", "Hash": "hash:copy", "NodePassphrase": "p", "NameSignatureEmail": "alice@example.test"})
	copyID, _ := res["LinkID"].(string)
	if copyID == "" {
		t.Fatalf("copy: %v", res)
	}
	var copied string
	e.st.SystemQ("test").QueryRow(`SELECT b.id FROM blocks b JOIN revisions r ON r.id=b.revision_id WHERE r.link_id=?`, copyID).Scan(&copied)
	o, err := e.srv.Blocks().Open(context.Background(), copied)
	if err != nil {
		t.Fatalf("copied block: %v", err)
	}
	var buf bytes.Buffer
	buf.ReadFrom(o)
	o.Close()
	if !bytes.Equal(buf.Bytes(), data) {
		t.Fatal("the copy has other data")
	}

	// Deleting the file removes the keyed data.
	e.c.ok("POST", "/drive/v2/volumes/"+e.v+"/trash_multiple", J{"LinkIDs": []string{e.linkID}})
	e.c.ok("POST", "/drive/v2/volumes/"+e.v+"/trash/delete_multiple", J{"LinkIDs": []string{e.linkID}})
	if k := e.keys(t); len(k) != 0 {
		t.Fatalf("data left after delete: %v", k)
	}
}
