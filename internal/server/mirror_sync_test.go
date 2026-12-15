package server_test

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/blobstore"
	"github.com/naifqarni/vaultdrive/internal/blobstore/blobtest"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// A file uploaded while one store of a mirrored block store was down (with
// degraded writes) downloads while the other is down too once the sync has
// copied it, and a sync with -verify replaces a corrupted copy.
func TestMirroredBlockStore(t *testing.T) {
	da, err := blobstore.NewDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	db, err := blobstore.NewDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a, b := blobtest.NewFaulty(da), blobtest.NewFaulty(db)
	m := blobstore.NewMirror(a, b, blobstore.MirrorOptions{DegradedWrites: true})
	c, st, srv := newServerWith(t, server.Config{Blocks: m})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	if status, res := c.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	v, root := c.bootstrap()
	ctx := context.Background()
	sync := func(opt blobstore.RepairOptions) server.MirrorSyncStats {
		t.Helper()
		s, err := server.SyncMirror(ctx, st, m, opt, nil)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}

	// The secondary is down during the upload.
	b.Down(true)
	block := randBytes(70000)
	linkID, revID, code := c.createDraftFile(v, root, "mirrored.bin", "client-1")
	c.uploadRevisionBlocks(v, linkID, revID, code, [][]byte{block})
	c.commitRevision(v, linkID, revID)
	b.Down(false)
	var id string
	// The block's data is stored under its storage key.
	st.SystemQ("test").QueryRow(`SELECT storage_key FROM blocks WHERE revision_id=? AND kind=0`, revID).Scan(&id)
	if blockStored(t, b, id) {
		t.Fatal("the store that was down has the block")
	}
	download := func() (int, []byte) {
		t.Helper()
		rev := c.ok("GET", "/drive/v2/volumes/"+v+"/files/"+linkID+"/revisions/"+revID, nil)["Revision"].(J)
		b0 := rev["Blocks"].([]any)[0].(J)
		return c.storage("GET", b0["BareURL"].(string), b0["Token"].(string), nil)
	}

	// A dry run reports without copying.
	if s := sync(blobstore.RepairOptions{DryRun: true}); s.Copied != 1 || blockStored(t, b, id) {
		t.Fatalf("dry run: %+v", s)
	}
	if s := sync(blobstore.RepairOptions{}); s.Copied != 1 || s.Checked != 1 || s.Lost != 0 {
		t.Fatalf("sync: %+v", s)
	}
	if s := sync(blobstore.RepairOptions{Verify: true}); s.OK != 1 || s.Copied != 0 {
		t.Fatalf("second sync: %+v", s)
	}

	// The primary is down: the secondary serves the download.
	a.FailOpen.Store(true)
	if status, got := download(); status != http.StatusOK || !bytes.Equal(got, block) {
		t.Fatalf("download with the primary down: %d", status)
	}
	a.FailOpen.Store(false)

	// A corrupted copy is found and replaced by -verify.
	if err := da.Put(ctx, id, strings.NewReader("bit rot"), 7); err != nil {
		t.Fatal(err)
	}
	if s := sync(blobstore.RepairOptions{Verify: true}); s.Copied != 1 {
		t.Fatalf("verify: %+v", s)
	}
	if got, _ := readBlockData(t, da, id); !bytes.Equal(got, block) {
		t.Fatal("corrupted copy not replaced")
	}

	// The periodic sync records what it found in the metrics.
	db.Delete(ctx, id)
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { srv.RunMirrorSync(runCtx, time.Hour); close(done) }()
	deadline := time.Now().Add(10 * time.Second)
	for !blockStored(t, db, id) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	if !blockStored(t, db, id) {
		t.Fatal("the periodic sync did not copy the block")
	}
	out := scrape(t, srv)
	for _, want := range []string{
		"vaultdrive_blocks_mirror_secondary_write_errors_total 1",
		"vaultdrive_blocks_mirror_primary_read_fallbacks_total 1",
		"vaultdrive_blocks_mirror_sync_copied_total 1",
		"vaultdrive_blocks_mirror_lost_blocks 0",
	} {
		if !strings.Contains(out, want+"\n") {
			t.Errorf("metrics lack %q", want)
		}
	}
	if strings.Contains(out, "vaultdrive_blocks_mirror_sync_last_success_timestamp_seconds 0\n") {
		t.Error("no successful sync recorded")
	}

	// A draft's block (which a retry may still rewrite) is not synced,
	// and neither is a deleted file's.
	b.Down(true)
	draftID, draftRev, draftCode := c.createDraftFile(v, root, "draft.bin", "client-1")
	c.uploadRevisionBlocks(v, draftID, draftRev, draftCode, [][]byte{randBytes(100)})
	b.Down(false)
	var draftBlock string
	st.SystemQ("test").QueryRow(`SELECT storage_key FROM blocks WHERE revision_id=?`, draftRev).Scan(&draftBlock)
	if s := sync(blobstore.RepairOptions{}); s.Checked != 1 || blockStored(t, db, draftBlock) {
		t.Fatalf("draft synced: %+v", s)
	}

	// A block gone from both stores is reported lost.
	da.Delete(ctx, id)
	db.Delete(ctx, id)
	if s := sync(blobstore.RepairOptions{}); s.Lost != 1 {
		t.Fatalf("lost: %+v", s)
	}
}

// A server without a mirror has no mirror metrics, and its periodic sync
// returns at once.
func TestNoMirrorNoSync(t *testing.T) {
	_, _, srv := newServerWith(t, server.Config{})
	if _, ok := srv.Blocks().(*blobstore.Mirror); ok {
		t.Skip("VAULTDRIVE_TEST_S3 picked a mirror")
	}
	srv.RunMirrorSync(context.Background(), time.Millisecond)
	if strings.Contains(scrape(t, srv), "vaultdrive_blocks_mirror_") {
		t.Fatal("mirror metrics without a mirror")
	}
}

func blockStored(t *testing.T, s blobstore.Store, id string) bool {
	t.Helper()
	o, err := s.Open(context.Background(), id)
	if err != nil {
		return false
	}
	o.Close()
	return true
}

func readBlockData(t *testing.T, s blobstore.Store, id string) ([]byte, error) {
	t.Helper()
	o, err := s.Open(context.Background(), id)
	if err != nil {
		return nil, err
	}
	defer o.Close()
	var buf bytes.Buffer
	_, err = buf.ReadFrom(o)
	return buf.Bytes(), err
}
