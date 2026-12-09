package server_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// fakeClock is the injectable clock of the garbage collector.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (f *fakeClock) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.t
}

func (f *fakeClock) Set(t time.Time) {
	f.mu.Lock()
	f.t = t
	f.mu.Unlock()
}

type gcEnv struct {
	*client
	st      *store.Store
	srv     *server.Server
	clock   *fakeClock
	start   time.Time
	dataDir string
	v, root string
	addr    any
}

func newGCEnv(t *testing.T) *gcEnv {
	start := time.Now()
	clock := &fakeClock{t: start}
	c, st, srv := newServerWith(t, server.Config{Now: clock.Now})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	if status, res := c.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	v, root := c.bootstrap()
	var dir string
	st.DB.QueryRow(`PRAGMA database_list`).Scan(new(int), new(string), &dir)
	addr := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"]
	return &gcEnv{client: c, st: st, srv: srv, clock: clock, start: start, dataDir: filepath.Dir(dir), v: v, root: root, addr: addr}
}

// at moves the clock to start+d.
func (e *gcEnv) at(d time.Duration) { e.clock.Set(e.start.Add(d)) }

func (e *gcEnv) gc() server.GCStats {
	e.t.Helper()
	st, err := e.srv.CollectGarbage()
	if err != nil {
		e.t.Fatal(err)
	}
	return st
}

func (e *gcEnv) count(query string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.st.DB.QueryRow(query, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *gcEnv) blockFile(id string) string {
	sum := sha256.Sum256([]byte(id))
	return filepath.Join(e.dataDir, "blocks", hex.EncodeToString(sum[:1]), id)
}

// draft creates a draft file and returns its link, revision and verification code.
func (e *gcEnv) draft(name string) (linkID, revID string, code []byte, status int) {
	ckp := randBytes(96)
	st, res := e.call("POST", "/drive/v2/volumes/"+e.v+"/files", J{"ParentLinkID": e.root, "Name": "enc:" + name, "Hash": "hash:" + name,
		"MIMEType": "text/plain", "ClientUID": "client-1", "NodeKey": "k", "NodePassphrase": "p", "NodePassphraseSignature": "s",
		"ContentKeyPacket": base64.StdEncoding.EncodeToString(ckp), "SignatureAddress": "alice@example.test"})
	if st != 200 {
		return "", "", nil, st
	}
	f := res["File"].(J)
	return f["ID"].(string), f["RevisionID"].(string), ckp[len(ckp)-32:], st
}

// upload requests a URL for each block, sends them and returns the block IDs.
func (e *gcEnv) upload(linkID, revID string, code []byte, blocks ...[]byte) []string {
	e.t.Helper()
	list := []J{}
	for i, b := range blocks {
		list = append(list, J{"Index": i + 1, "EncSignature": "sig", "Verifier": J{"Token": xor32(code, b)}})
	}
	links := e.ok("POST", "/drive/blocks", J{"AddressID": e.addr, "VolumeID": e.v, "LinkID": linkID, "RevisionID": revID, "BlockList": list})["UploadLinks"].([]any)
	var ids []string
	for i, l := range links {
		if st, body := e.storage("POST", l.(J)["BareURL"].(string), l.(J)["Token"].(string), blocks[i]); st != 200 {
			e.t.Fatalf("upload: %d %s", st, body)
		}
		var id string
		e.st.DB.QueryRow(`SELECT id FROM blocks WHERE revision_id=? AND idx=?`, revID, i+1).Scan(&id)
		ids = append(ids, id)
	}
	return ids
}

func TestGCAbandonedDraftFile(t *testing.T) {
	e := newGCEnv(t)
	linkID, revID, code, _ := e.draft("file")
	ids := e.upload(linkID, revID, code, randBytes(1000))
	if _, err := os.Stat(e.blockFile(ids[0])); err != nil {
		t.Fatal("block file missing after upload")
	}

	// Two hours later the client is still sending blocks.
	e.at(2 * time.Hour)
	if st := e.gc(); st != (server.GCStats{}) {
		t.Fatalf("early collection removed %+v", st)
	}
	e.upload(linkID, revID, code, randBytes(1000), randBytes(2000))

	// Four hours after the start is only two hours after the last block.
	e.at(4 * time.Hour)
	if st := e.gc(); st != (server.GCStats{}) {
		t.Fatalf("collection of an active draft removed %+v", st)
	}
	// While the draft lives, a second upload of the same name conflicts.
	if _, _, _, st := e.draft("file"); st != 422 {
		t.Fatalf("second draft with a live draft in the way: %d", st)
	}

	// Three hours and a minute after the last block, the draft goes.
	e.at(5*time.Hour + time.Minute)
	st := e.gc()
	if st.DraftLinks != 1 || st.DraftRevisions != 1 || st.Blocks != 2 {
		t.Fatalf("collection: %+v", st)
	}
	if n := e.count(`SELECT COUNT(*) FROM links WHERE id=?`, linkID); n != 0 {
		t.Fatal("draft link survived")
	}
	if n := e.count(`SELECT COUNT(*) FROM blocks`); n != 0 {
		t.Fatalf("%d block rows survived", n)
	}
	if n := e.count(`SELECT COUNT(*) FROM upload_activity`); n != 0 {
		t.Fatal("upload activity survived")
	}
	for _, id := range ids {
		if _, err := os.Stat(e.blockFile(id)); !os.IsNotExist(err) {
			t.Fatal("block file survived")
		}
	}
	// The name is free again, and the collected draft left no event.
	if _, _, _, st := e.draft("file"); st != 200 {
		t.Fatalf("new draft after collection: %d", st)
	}
	if n := e.count(`SELECT COUNT(*) FROM events WHERE link_id=?`, linkID); n != 0 {
		t.Fatal("collected draft has events")
	}
}

func TestGCDraftWithoutBlocks(t *testing.T) {
	e := newGCEnv(t)
	linkID, _, _, _ := e.draft("quiet")
	e.at(2*time.Hour + 59*time.Minute)
	if st := e.gc(); st.DraftLinks != 0 {
		t.Fatal("draft collected before the TTL")
	}
	e.at(3*time.Hour + time.Minute)
	if st := e.gc(); st.DraftLinks != 1 || st.DraftRevisions != 1 || st.Blocks != 0 {
		t.Fatalf("collection: %+v", st)
	}
	if n := e.count(`SELECT COUNT(*) FROM links WHERE id=?`, linkID); n != 0 {
		t.Fatal("draft link survived")
	}
}

func TestGCDraftRevisionKeepsFile(t *testing.T) {
	e := newGCEnv(t)
	vp := "/drive/v2/volumes/" + e.v
	linkID, revID, code, _ := e.draft("doc")
	data := randBytes(3000)
	activeIDs := e.upload(linkID, revID, code, data)
	e.ok("PUT", vp+"/files/"+linkID+"/revisions/"+revID, J{"ManifestSignature": "m", "SignatureAddress": "alice@example.test", "XAttr": "x"})

	rev2 := e.ok("POST", vp+"/files/"+linkID+"/revisions", J{"CurrentRevisionID": revID, "ClientUID": "client-2"})["Revision"].(J)["ID"].(string)
	draftIDs := e.upload(linkID, rev2, code, randBytes(500))

	e.at(30 * 24 * time.Hour)
	st := e.gc()
	if st.DraftRevisions != 1 || st.DraftLinks != 0 || st.Blocks != 1 {
		t.Fatalf("collection: %+v", st)
	}
	if n := e.count(`SELECT COUNT(*) FROM revisions WHERE id=?`, rev2); n != 0 {
		t.Fatal("draft revision survived")
	}
	if _, err := os.Stat(e.blockFile(draftIDs[0])); !os.IsNotExist(err) {
		t.Fatal("draft block file survived")
	}
	// The committed file is untouched and still downloads.
	if got := e.children(e.v, e.root); len(got) != 1 || got[0] != linkID {
		t.Fatalf("children: %v", got)
	}
	blocks := e.ok("GET", vp+"/files/"+linkID+"/revisions/"+revID, nil)["Revision"].(J)["Blocks"].([]any)
	if len(blocks) != 1 {
		t.Fatalf("blocks: %v", blocks)
	}
	b := blocks[0].(J)
	if st, body := e.storage("GET", b["BareURL"].(string), b["Token"].(string), nil); st != 200 || string(body) != string(data) {
		t.Fatalf("download after collection: %d", st)
	}
	if _, err := os.Stat(e.blockFile(activeIDs[0])); err != nil {
		t.Fatal("active block file removed")
	}
	// A new revision can be started now that the draft is gone.
	e.ok("POST", vp+"/files/"+linkID+"/revisions", J{"CurrentRevisionID": revID, "ClientUID": "client-1"})
}

func TestGCOrphanBlocksAndStrayFiles(t *testing.T) {
	e := newGCEnv(t)
	linkID, revID, code, _ := e.draft("f")
	e.upload(linkID, revID, code, randBytes(100))

	// A block row whose revision vanished without detaching it.
	e.st.DB.Exec(`INSERT INTO blocks(id,revision_id,volume_id,kind,idx,uploaded) VALUES('dangling','no-such-revision',?,0,1,1)`, e.v)
	dangling := e.blockFile("dangling")
	os.MkdirAll(filepath.Dir(dangling), 0o700)
	os.WriteFile(dangling, []byte("x"), 0o600)

	// Files on disk that no row knows: an old one and one just written.
	old, fresh := e.blockFile("stray-old"), e.blockFile("stray-fresh")
	for _, p := range []string{old, fresh} {
		os.MkdirAll(filepath.Dir(p), 0o700)
		os.WriteFile(p, []byte("x"), 0o600)
	}
	past := e.start.Add(-4 * time.Hour)
	os.Chtimes(old, past, past)
	// A file that is not named like a block is not the collector's business.
	other := filepath.Join(e.dataDir, "blocks", "README")
	os.WriteFile(other, []byte("x"), 0o600)
	os.Chtimes(other, past, past)

	st := e.gc()
	if st.Blocks != 1 || st.StrayFiles != 1 || st.DraftRevisions != 0 {
		t.Fatalf("collection: %+v", st)
	}
	if _, err := os.Stat(dangling); !os.IsNotExist(err) {
		t.Fatal("dangling block file survived")
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("old stray file survived")
	}
	for _, p := range []string{fresh, other} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("%s removed", filepath.Base(p))
		}
	}
	// The live draft and its block are kept.
	if n := e.count(`SELECT COUNT(*) FROM blocks WHERE revision_id=?`, revID); n != 1 {
		t.Fatal("live draft lost its block")
	}
}

func TestGCCustomTTLAndRun(t *testing.T) {
	start := time.Now()
	clock := &fakeClock{t: start}
	c, st, srv := newServerWith(t, server.Config{Now: clock.Now, DraftTTL: time.Hour})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	c.login("alice", "correct horse")
	v, root := c.bootstrap()
	e := &gcEnv{client: c, st: st, srv: srv, clock: clock, start: start, v: v, root: root}
	linkID, _, _, _ := e.draft("short")
	e.at(time.Hour + time.Minute)

	// RunGC collects once at start, then stops when its context ends.
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { srv.RunGC(ctx, time.Hour); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for e.count(`SELECT COUNT(*) FROM links WHERE id=?`, linkID) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("RunGC did not collect the draft")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("RunGC did not stop")
	}
}
