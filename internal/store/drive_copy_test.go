package store

import (
	"context"
	"testing"
)

func TestDriveCopy(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0)`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified) VALUES('v1','u1','s0',1,0,0)`,
		`INSERT INTO links(id, volume_id, parent_id, type, state, name, node_key, node_passphrase, node_passphrase_sig, created, modified)
			VALUES('root','v1',NULL,1,1,'r','k','p','s',1,1), ('sub','v1','root',1,1,'s','k','p','s',2,2),
			('f','v1','sub',2,1,'f','k','p','s',3,3), ('trashed','v1','sub',2,2,'t','k','p','s',4,4)`,
		`INSERT INTO revisions(id, link_id, volume_id, state, size, created) VALUES('r1','f','v1',1,10,0)`,
		`INSERT INTO blocks(id, revision_id, volume_id, kind, idx, hash, size, uploaded) VALUES('b1','r1','v1',0,1,'h',4,1), ('b2','r1','v1',0,2,'h',6,1), ('b3','r1','v1',0,3,'h',99,0)`,
		`INSERT INTO photos(link_id, volume_id, capture_time, content_hash) VALUES('f','v1',5,'c')`,
		`INSERT INTO photo_tags(link_id, tag) VALUES('f',0), ('f',3)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	tree, err := CopySourceTree(ctx, q, "v1", "sub")
	if err != nil || len(tree) != 2 || tree[0].ID != "sub" || tree[1].ID != "f" {
		t.Fatalf("tree = %v, %v", tree, err)
	}
	if tree, err := CopySourceTree(ctx, q, "v1", "none"); err != nil || tree == nil || len(tree) != 0 {
		t.Fatalf("empty tree = %#v, %v", tree, err)
	}
	if n, err := UploadedSize(ctx, q, "r1"); err != nil || n != 10 {
		t.Fatalf("size = %d, %v", n, err)
	}
	blocks, err := UploadedBlocksForCopy(ctx, q, "r1")
	if err != nil || len(blocks) != 2 {
		t.Fatalf("blocks = %v, %v", blocks, err)
	}
	if b, err := UploadedBlocksForCopy(ctx, q, "none"); err != nil || b == nil || len(b) != 0 {
		t.Fatalf("no blocks = %#v, %v", b, err)
	}

	// The copy's writes go through even when the request has ended.
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if err := AddCopiedLink(gone, q, CopiedLink{ID: "f2", VolumeID: "v1", ParentID: "root", Type: 2, Name: "f", NodeKey: "k",
		NodePass: "p", NodePassSig: "s", ActiveRevisionID: "r2", Created: 7}); err != nil {
		t.Fatalf("link: %v", err)
	}
	if err := AddCopiedRevision(gone, q, CopiedRevision{ID: "r2", LinkID: "f2", VolumeID: "v1", Size: 10, Created: 7}); err != nil {
		t.Fatalf("revision: %v", err)
	}
	for i, b := range blocks {
		if err := AddCopiedBlock(gone, q, []string{"c1", "c2"}[i], "r2", "v1", b); err != nil {
			t.Fatalf("block: %v", err)
		}
	}
	if err := AddCopiedPhoto(gone, q, "f2", "v1", 5, "c", nil); err != nil {
		t.Fatalf("photo: %v", err)
	}
	if err := CopyPhotoTags(gone, q, "f2", "f", 0); err != nil {
		t.Fatalf("tags: %v", err)
	}
	if n, err := UploadedSize(ctx, q, "r2"); err != nil || n != 10 {
		t.Fatalf("copied size = %d, %v", n, err)
	}
	var tags []int
	rows, err := q.QueryContext(ctx, `SELECT tag FROM photo_tags WHERE link_id='f2'`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var tag int
		if err := rows.Scan(&tag); err != nil {
			t.Fatal(err)
		}
		tags = append(tags, tag)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	if len(tags) != 1 || tags[0] != 3 {
		t.Fatalf("tags = %v, want [3] (favorite left out)", tags)
	}
}
