package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestDriveFolders(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0)`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified) VALUES('v1','u1','s0',1,0,0)`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified) VALUES('v2','u1','s9',1,0,0)`,
		`INSERT INTO links(id, volume_id, parent_id, type, state, name, node_key, node_passphrase, node_passphrase_sig, created, modified)
			VALUES('root','v1',NULL,1,1,'r','k','p','s',1,1)`,
		`INSERT INTO links(id, volume_id, parent_id, type, state, name, name_hash, node_key, node_passphrase, node_passphrase_sig, client_uid, active_revision_id, created, modified)
			VALUES('file','v1','root',2,1,'f','h1','k','p','s',NULL,'r1',2,2), ('draft','v1','root',2,0,'d','h2','k','p','s','me',NULL,3,3),
			('gone','v1','root',2,2,'g','h3','k','p','s',NULL,NULL,4,4), ('other','v2',NULL,1,1,'o','h1','k','p','s',NULL,NULL,5,5)`,
		`INSERT INTO revisions(id, link_id, volume_id, state, size, created) VALUES('r1','file','v1',1,100,0), ('r2','draft','v1',0,7,0)`,
		`INSERT INTO photos(link_id, volume_id, capture_time, content_hash) VALUES('file','v1',0,'old')`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	tx, err := st.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if err := AddFolder(gone, tx, NewFolder{ID: "sub", VolumeID: "v1", ParentID: "root", Name: "s", Hash: "h4",
		NodeKey: "k", NodePass: "p", NodePassSig: "s", HashKey: "hk", SigEmail: sql.NullString{String: "a@b", Valid: true}, Now: 9}); err != nil {
		t.Fatalf("add after cancel: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	sub, err := GetLink(ctx, q, "v1", "sub")
	if err != nil || sub.Type != 1 || sub.State != 1 || sub.SigEmail.String != "a@b" || sub.NameSigEmail.String != "a@b" || sub.HashKey.String != "hk" || sub.XAttr.Valid {
		t.Fatalf("folder: %+v %v", sub, err)
	}

	ids, err := ActiveChildren(ctx, q, "v1", "root", 0, false, 10)
	if err != nil || len(ids) != 2 || ids[0] != "file" || ids[1] != "sub" {
		t.Fatalf("children: %v %v", ids, err)
	}
	seq, err := LinkSeq(ctx, q, "v1", "file")
	if err != nil {
		t.Fatal(err)
	}
	if ids, err := ActiveChildren(ctx, q, "v1", "root", seq, true, 10); err != nil || len(ids) != 1 || ids[0] != "sub" {
		t.Fatalf("folders after file: %v %v", ids, err)
	}
	if ids, err := ActiveChildren(ctx, q, "v1", "nothing", 0, false, 10); err != nil || ids == nil || len(ids) != 0 {
		t.Fatalf("empty folder: %#v %v", ids, err)
	}
	if _, err := LinkSeq(ctx, q, "v2", "file"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("seq in another volume: %v", err)
	}

	if l, err := NameHolder(ctx, q, "v1", "root", "h1", ""); err != nil || l.ID != "file" {
		t.Fatalf("holder: %+v %v", l, err)
	}
	if _, err := NameHolder(ctx, q, "v1", "root", "h1", "file"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("holder except itself: %v", err)
	}
	if _, err := NameHolder(ctx, q, "v1", "root", "h3", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("trashed holder: %v", err)
	}
	if r, err := DraftRevision(ctx, q, "draft"); err != nil || r != "r2" {
		t.Fatalf("draft revision: %q %v", r, err)
	}
	if r, err := DraftRevision(ctx, q, "file"); err != nil || r != "" {
		t.Fatalf("no draft revision: %q %v", r, err)
	}
	if u, err := HashUser(ctx, q, "v1", "root", "h2"); err != nil || u.ID != "draft" || u.State != 0 || u.ClientUID.String != "me" {
		t.Fatalf("hash user: %+v %v", u, err)
	}
	if _, err := HashUser(ctx, q, "v2", "root", "h2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("hash in another volume: %v", err)
	}

	if err := RenameLink(ctx, q, "file", "n", sql.NullString{String: "h9", Valid: true}, sql.NullString{}, sql.NullString{String: "text/plain", Valid: true}, 10); err != nil {
		t.Fatal(err)
	}
	if err := MoveLink(ctx, q, "file", LinkMove{ParentID: "sub", NodePass: "p2", NodePassSig: "s2", Name: "m", Hash: "h8",
		SigEmail: sql.NullString{String: "x@y", Valid: true}}, 11); err != nil {
		t.Fatal(err)
	}
	if err := SetPhotoContentHash(ctx, q, "file", "new"); err != nil {
		t.Fatal(err)
	}
	l, err := GetLink(ctx, q, "v1", "file")
	if err != nil || l.ParentID.String != "sub" || l.Name != "m" || l.NameHash.String != "h8" || l.NodePass != "p2" || l.NodePassSig != "s2" ||
		l.SigEmail.String != "x@y" || l.NameSigEmail.Valid || l.MIME.String != "text/plain" || l.Modified != 11 {
		t.Fatalf("after rename and move: %+v %v", l, err)
	}
	var hash string
	if err := q.QueryRowContext(ctx, `SELECT content_hash FROM photos WHERE link_id='file'`).Scan(&hash); err != nil || hash != "new" {
		t.Fatalf("photo hash: %q %v", hash, err)
	}

	d, err := Descendants(ctx, q, "v1", "root")
	if err != nil || len(d) != 5 || d[0] != "root" {
		t.Fatalf("descendants: %v %v", d, err)
	}
	if d, err := Descendants(ctx, q, "v2", "root"); err != nil || len(d) != 1 {
		t.Fatalf("descendants from another volume: %v %v", d, err)
	}
	if n, err := ActiveFileSize(ctx, q, "file"); err != nil || n != 100 {
		t.Fatalf("size: %d %v", n, err)
	}
	if n, err := ActiveFileSize(ctx, q, "draft"); err != nil || n != 0 {
		t.Fatalf("draft size: %d %v", n, err)
	}
}
