package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestDriveRevisions(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0)`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified) VALUES('v1','u1','s0',1,0,0)`,
		`INSERT INTO links(id, volume_id, parent_id, type, state, name, node_key, node_passphrase, node_passphrase_sig, created, modified)
			VALUES('root','v1',NULL,1,1,'r','k','p','s',1,1)`,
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
	if err := AddDraftFile(gone, tx, NewDraftFile{LinkID: "f", RevisionID: "r1", VolumeID: "v1", ParentID: "root", Name: "n", Hash: "h",
		NodeKey: "k", NodePass: "p", NodePassSig: "s", MIME: "text/plain", ContentKeyPacket: "c",
		SigAddress: sql.NullString{String: "a@b", Valid: true}, ClientUID: sql.NullString{String: "cl", Valid: true}, Now: 5}); err != nil {
		t.Fatalf("draft after cancel: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	l, err := GetLink(ctx, q, "v1", "f")
	if err != nil || l.Type != 2 || l.State != 0 || l.SigEmail.String != "a@b" || l.NameSigEmail.String != "a@b" || l.MIME.String != "text/plain" || l.ContentKeySig.Valid {
		t.Fatalf("draft file: %+v %v", l, err)
	}
	if id, cl, err := FileDraft(ctx, q, "f"); err != nil || id != "r1" || cl.String != "cl" {
		t.Fatalf("draft: %q %v %v", id, cl, err)
	}
	for _, s := range []string{
		`INSERT INTO blocks(id, revision_id, volume_id, kind, idx, hash, size, uploaded) VALUES('b1','r1','v1',0,1,'h1',10,1), ('b2','r1','v1',0,2,'h2',20,0), ('t1','r1','v1',1,1,'th',5,1)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	d, err := RevisionDraftBlocks(ctx, q, "r1")
	if err != nil || d.Missing != 1 || d.Content != 2 || d.MaxIndex != 2 || d.Size != 35 {
		t.Fatalf("draft blocks: %+v %v", d, err)
	}
	if b, err := RevisionBlocks(ctx, q, "r1", 1, 10); err != nil || len(b) != 1 || b[0].ID != "b1" || b[0].Index != 1 {
		t.Fatalf("uploaded blocks: %+v %v", b, err)
	}
	if th, err := Thumbnails(ctx, q, "r1"); err != nil || len(th) != 1 || th[0].ID != "t1" || th[0].Size != 5 || th[0].Type != 1 {
		t.Fatalf("thumbnails: %+v %v", th, err)
	}
	if err := CommitRevision(ctx, q, "f", "r1", CommittedRevision{ManifestSig: "m", Size: 35, ChecksumVerified: true}, 6); err != nil {
		t.Fatal(err)
	}
	if err := AddDraftRevision(ctx, q, "r2", "f", "v1", sql.NullString{}, "pub", 7); err != nil {
		t.Fatal(err)
	}
	if ok, err := PublicUploadOf(ctx, q, "r2", "f", "pub"); err != nil || !ok {
		t.Fatalf("public upload: %v %v", ok, err)
	}
	if ok, err := PublicUploadOf(ctx, q, "r2", "f", "other"); err != nil || ok {
		t.Fatalf("someone else's upload: %v %v", ok, err)
	}
	if err := CommitRevision(ctx, q, "f", "r2", CommittedRevision{ManifestSig: "m2"}, 8); err != nil {
		t.Fatal(err)
	}
	revs, err := Revisions(ctx, q, "f")
	if err != nil || len(revs) != 2 || revs[0].ID != "r2" || revs[0].State != 1 || revs[1].ID != "r1" || revs[1].State != 2 || revs[1].Size != 35 {
		t.Fatalf("revisions: %+v %v", revs, err)
	}
	if err := RestoreRevision(ctx, q, "f", "r1", 9); err != nil {
		t.Fatal(err)
	}
	if l, _ := GetLink(ctx, q, "v1", "f"); l.ActiveRevisionID.String != "r1" || l.State != 1 {
		t.Fatalf("after restore: %+v", l)
	}
	if err := DeleteRevision(ctx, q, "r2"); err != nil {
		t.Fatal(err)
	}
	if _, err := GetRevision(ctx, q, "f", "r2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted revision: %v", err)
	}
	if v, err := GetRevision(ctx, q, "f", "r1"); err != nil || v.State != 1 || v.ManifestSig.String != "m" || !v.ChecksumVerified {
		t.Fatalf("restored revision: %+v %v", v, err)
	}
	if _, err := GetRevision(ctx, q, "other", "r1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revision of another file: %v", err)
	}
}
