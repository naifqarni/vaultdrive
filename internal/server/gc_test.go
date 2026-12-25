package server_test

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/blobstore"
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
	blocks  blobstore.Store
	v, root string
	addr    any
	// keys maps uploaded blocks to where their data is stored.
	keys map[string]string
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
	addr := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"]
	return &gcEnv{client: c, st: st, srv: srv, clock: clock, start: start, blocks: srv.Blocks(), v: v, root: root, addr: addr}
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
	if err := e.st.SystemQ("test").QueryRow(query, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

// stored reports whether the block store holds data for block id.
func (e *gcEnv) stored(id string) bool {
	e.t.Helper()
	if key := e.keys[id]; key != "" {
		id = key
	}
	o, err := e.blocks.Open(context.Background(), id)
	if errors.Is(err, blobstore.ErrNotExist) {
		return false
	}
	if err != nil {
		e.t.Fatal(err)
	}
	o.Close()
	return true
}

func (e *gcEnv) put(id string) {
	e.t.Helper()
	if err := e.blocks.Put(context.Background(), id, strings.NewReader("x"), 1); err != nil {
		e.t.Fatal(err)
	}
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
		var key string
		e.st.SystemQ("test").QueryRow(`SELECT id, storage_key FROM blocks WHERE revision_id=? AND idx=?`, revID, i+1).Scan(&id, &key)
		if e.keys == nil {
			e.keys = map[string]string{}
		}
		e.keys[id] = key
		ids = append(ids, id)
	}
	return ids
}

func TestGCAbandonedDraftFile(t *testing.T) {
	e := newGCEnv(t)
	linkID, revID, code, _ := e.draft("file")
	ids := e.upload(linkID, revID, code, randBytes(1000))
	if !e.stored(ids[0]) {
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
		if e.stored(id) {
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
	if e.stored(draftIDs[0]) {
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
	if !e.stored(activeIDs[0]) {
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
	e.st.SystemQ("test").Exec(`INSERT INTO blocks(id,revision_id,volume_id,kind,idx,uploaded) VALUES('dangling','no-such-revision',?,0,1,1)`, e.v)
	e.put("dangling")

	// Blocks that no row knows: an old one and one just written. Only the
	// local directory lets the test back-date a block; other stores write
	// the old one too, as a fresh one.
	e.put("stray-old")
	e.put("stray-fresh")
	wantStray := 0
	var other string
	if d, ok := e.blocks.(*blobstore.Dir); ok {
		past := e.start.Add(-4 * time.Hour)
		os.Chtimes(d.Path("stray-old"), past, past)
		wantStray = 1
		// A file that is not named like a block is not the collector's business.
		other = filepath.Join(d.Root(), "README")
		os.WriteFile(other, []byte("x"), 0o600)
		os.Chtimes(other, past, past)
	}

	st := e.gc()
	if st.Blocks != 1 || st.StrayFiles != wantStray || st.DraftRevisions != 0 {
		t.Fatalf("collection: %+v", st)
	}
	if e.stored("dangling") {
		t.Fatal("dangling block data survived")
	}
	if wantStray == 1 && e.stored("stray-old") {
		t.Fatal("old stray block survived")
	}
	if !e.stored("stray-fresh") {
		t.Fatal("fresh stray block removed")
	}
	if other != "" {
		if _, err := os.Stat(other); err != nil {
			t.Fatal("README removed")
		}
	}
	// The live draft and its block are kept.
	if n := e.count(`SELECT COUNT(*) FROM blocks WHERE revision_id=?`, revID); n != 1 {
		t.Fatal("live draft lost its block")
	}

	// Once the draft TTL has passed, the remaining strays go as well.
	e.at(4 * time.Hour)
	if st := e.gc(); st.StrayFiles != 2-wantStray {
		t.Fatalf("second collection: %+v", st)
	}
	if e.stored("stray-old") || e.stored("stray-fresh") {
		t.Fatal("stray blocks survived the TTL")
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

// knownBlockFiles stores n block files that block rows know (half by ID,
// half by storage key) on a live draft, back-dated past the draft TTL, and
// returns their stored names. Only the local directory can back-date.
func (e *gcEnv) knownBlockFiles(revID string, n int) []string {
	e.t.Helper()
	d, ok := e.blocks.(*blobstore.Dir)
	if !ok {
		e.t.Skip("only the local block directory lets the test back-date files")
	}
	past := e.start.Add(-4 * time.Hour)
	var names []string
	for i := range n {
		id, key := fmt.Sprintf("known-%05d", i), ""
		if i%2 == 1 {
			key = fmt.Sprintf("key-%05d", i)
		}
		if _, err := e.st.SystemQ("test").Exec(`INSERT INTO blocks(id,revision_id,volume_id,kind,idx,uploaded,storage_key) VALUES(?,?,?,0,?,1,?)`,
			id, revID, e.v, 1000+i, key); err != nil {
			e.t.Fatal(err)
		}
		name := id
		if key != "" {
			name = key
		}
		e.put(name)
		os.Chtimes(d.Path(name), past, past)
		names = append(names, name)
	}
	return names
}

func (e *gcEnv) oldStray(name string) {
	e.t.Helper()
	e.put(name)
	past := e.clock.Now().Add(-4 * time.Hour)
	os.Chtimes(e.blocks.(*blobstore.Dir).Path(name), past, past)
}

// The full sweeps for stray block files check the listed files a batch at a
// time and run at most hourly: their cost grows with everything stored, and
// they ran every ten minutes with one query per file.
func TestGCStraySweepBatchedAndHourly(t *testing.T) {
	e := newGCEnv(t)
	linkID, revID, code, _ := e.draft("live")
	e.upload(linkID, revID, code, randBytes(100))
	known := e.knownBlockFiles(revID, 1203) // more than two batches
	for _, s := range []string{"stray-a", "stray-b", "stray-c"} {
		e.oldStray(s)
	}

	if st := e.gc(); st.StrayFiles != 3 {
		t.Fatalf("first collection: %+v", st)
	}
	for _, name := range known {
		if !e.stored(name) {
			t.Fatalf("known block %s removed", name)
		}
	}
	for _, s := range []string{"stray-a", "stray-b", "stray-c"} {
		if e.stored(s) {
			t.Fatalf("%s survived", s)
		}
	}

	// Ten minutes later the drafts are collected again, but not the files.
	e.at(10 * time.Minute)
	e.oldStray("stray-d")
	if st := e.gc(); st.StrayFiles != 0 || !e.stored("stray-d") {
		t.Fatalf("swept again within the hour: %+v", st)
	}
	e.at(61 * time.Minute)
	if st := e.gc(); st.StrayFiles != 1 || e.stored("stray-d") {
		t.Fatalf("not swept after an hour: %+v", st)
	}
}
