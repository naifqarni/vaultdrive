package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestDriveBlocks(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0)`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified) VALUES('v1','u1','s1',1,0,0)`,
		`INSERT INTO links(id, volume_id, parent_id, type, state, name, node_key, node_passphrase, node_passphrase_sig, created, modified)
			VALUES('root','v1',NULL,1,1,'r','k','p','s',1,1)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if _, err := ShareVolume(ctx, q, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown share: %v", err)
	}
	if err := AddDraftFile(ctx, q, NewDraftFile{LinkID: "f", RevisionID: "r1", VolumeID: "v1", ParentID: "root", Name: "n", Hash: "h",
		NodeKey: "k", NodePass: "p", NodePassSig: "s", ContentKeyPacket: "ckp", Now: 1}); err != nil {
		t.Fatal(err)
	}
	if ckp, err := RevisionContentKey(ctx, q, "r1"); err != nil || ckp != "ckp" {
		t.Fatalf("content key: %q %v", ckp, err)
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	first, err := AnnounceBlock(gone, q, DraftBlock{RevisionID: "r1", VolumeID: "v1", Kind: 0, Index: 1, Verifier: "vt"})
	if err != nil {
		t.Fatalf("announce after cancel: %v", err)
	}
	b, err := BlockForUpload(ctx, q, first)
	if err != nil || b.RevisionID != "r1" || b.VolumeID != "v1" || b.Uploaded || b.Verifier.String != "vt" || b.Size != 0 {
		t.Fatalf("block for upload: %+v %v", b, err)
	}
	old, had, err := AttachBlockData(ctx, q, "r1", first, "k1", 10, "h1")
	if err != nil || had || old != "" {
		t.Fatalf("first data: %q %v %v", old, had, err)
	}
	if b, _ := BlockForUpload(ctx, q, first); !b.Uploaded || b.Size != 10 || b.Hash != "h1" {
		t.Fatalf("after upload: %+v", b)
	}
	if old, had, err := AttachBlockData(ctx, q, "r1", first, "k2", 11, "h2"); err != nil || !had || old != "k1" {
		t.Fatalf("replaced data: %q %v %v", old, had, err)
	}
	if key, err := BlockStorageKey(ctx, q, first); err != nil || key != "k2" {
		t.Fatalf("storage key: %q %v", key, err)
	}
	// Announcing the same index again detaches the first block.
	second, err := AnnounceBlock(ctx, q, DraftBlock{RevisionID: "r1", VolumeID: "v1", Kind: 0, Index: 1, Email: sql.NullString{String: "a@b", Valid: true}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := BlockForUpload(ctx, q, first); !errors.Is(err, ErrNotFound) {
		t.Fatalf("detached block: %v", err)
	}
	if _, _, err := AttachBlockData(ctx, q, "r1", first, "k3", 1, "h"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("data for a detached block: %v", err)
	}
	if err := AddUploadedBlock(ctx, q, UploadedBlock{ID: "th", RevisionID: "r1", VolumeID: "v1", Kind: 1, Index: 1, Hash: "x", Size: 3}); err != nil {
		t.Fatal(err)
	}
	if l, err := ThumbnailLink(ctx, q, "v1", "th"); err != nil || l != "f" {
		t.Fatalf("thumbnail: %q %v", l, err)
	}
	for _, c := range [][2]string{{"v2", "th"}, {"v1", second}} {
		if _, err := ThumbnailLink(ctx, q, c[0], c[1]); !errors.Is(err, ErrNotFound) {
			t.Fatalf("thumbnail %v: %v", c, err)
		}
	}
	if s, err := RevisionState(ctx, q, "r1"); err != nil || s != 0 {
		t.Fatalf("state: %d %v", s, err)
	}
	if _, _, err := AttachBlockData(ctx, q, "r1", second, "k", 1, "h"); err != nil {
		t.Fatal(err)
	}
	if err := CommitRevision(ctx, q, "f", "r1", CommittedRevision{ManifestSig: "m"}, 2); err != nil {
		t.Fatal(err)
	}
	if _, _, err := AttachBlockData(ctx, q, "r1", second, "k9", 1, "h"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("data for a committed revision: %v", err)
	}
	if _, err := RevisionState(ctx, q, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown revision: %v", err)
	}
}
