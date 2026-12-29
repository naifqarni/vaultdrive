package store

import (
	"context"
	"errors"
	"testing"
)

func TestDriveExtras(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a1','u1','me@x',0)`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified) VALUES('v1','u1','s0',1,0,0)`,
		`INSERT INTO links(id, volume_id, parent_id, type, state, name, node_key, node_passphrase, node_passphrase_sig, node_hash_key, created, modified)
			VALUES('root','v1',NULL,1,1,'r','k','p','s','hk',1,1), ('dir','v1','root',1,1,'d','k','p','s',NULL,2,2),
			('f','v1','dir',2,2,'f','k','p','s',NULL,3,3), ('g','v1','root',2,2,'g','k','p','s',NULL,4,4)`,
		`INSERT INTO revisions(id, link_id, volume_id, state, size, signature_email, created) VALUES('r1','f','v1',1,1,'me@x',0), ('r2','f','v1',2,1,'other@x',0)`,
		`INSERT INTO blocks(id, revision_id, volume_id, kind, idx, hash, size, uploaded) VALUES('t1','r1','v1',1,1,'h',1,1), ('t2','r1','v1',1,2,'h',1,0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if n, err := RevisionsSignedByOthers(ctx, q, "f", "u1"); err != nil || n != 1 {
		t.Fatalf("signed by others = %d, %v", n, err)
	}
	if n, err := LiveChildCount(ctx, q, "dir"); err != nil || n != 1 {
		t.Fatalf("children = %d, %v", n, err)
	}
	if ids, err := TrashedLinkIDs(ctx, q, "v1", 1, 1); err != nil || len(ids) != 1 || ids[0] != "g" {
		t.Fatalf("trash page = %v, %v", ids, err)
	}
	if ids, err := TrashedLinkIDs(ctx, q, "v1", 10, 10); err != nil || ids == nil || len(ids) != 0 {
		t.Fatalf("empty trash page = %#v, %v", ids, err)
	}
	if l, b, err := RevisionThumbnail(ctx, q, "v1", "r1", 1); err != nil || l != "f" || b != "t1" {
		t.Fatalf("thumbnail = %s %s %v", l, b, err)
	}
	if _, _, err := RevisionThumbnail(ctx, q, "v1", "r1", 2); !errors.Is(err, ErrNotFound) {
		t.Fatalf("not uploaded: %v", err)
	}
	folders, err := FoldersWithoutHashKey(ctx, q, "u1")
	if err != nil || len(folders) != 1 || folders[0].LinkID != "dir" || folders[0].ShareID != "s0" {
		t.Fatalf("folders = %v, %v", folders, err)
	}
	if p, v, err := Onboarding(ctx, q, "u1"); err != nil || p != 0 || v != 1 {
		t.Fatalf("onboarding = %d %d %v", p, v, err)
	}

	// Writes go through even when the request has ended.
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if err := SetMissingHashKey(gone, q, "u1", "v1", "dir", "k2"); err != nil {
		t.Fatal(err)
	}
	if err := SetMissingHashKey(gone, q, "u1", "v1", "dir", "k3"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second key: %v (a folder that has one keeps it)", err)
	}
	if err := SetMissingHashKey(gone, q, "someone", "v1", "root", "k"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("someone else's: %v", err)
	}
	if f, _ := FoldersWithoutHashKey(ctx, q, "u1"); f == nil || len(f) != 0 {
		t.Fatalf("folders left = %#v", f)
	}
	if err := NoteVisitorCreated(gone, q, "g", "uid1"); err != nil {
		t.Fatal(err)
	}
	if err := NoteVisitorCreated(gone, q, "g", "uid2"); err != nil {
		t.Fatal(err)
	}
	if mine, err := VisitorCreated(ctx, q, "g", "uid1"); err != nil || mine {
		t.Fatalf("old visitor = %v, %v (the latest session owns it)", mine, err)
	}
	if mine, err := VisitorCreated(ctx, q, "g", "uid2"); err != nil || !mine {
		t.Fatalf("visitor = %v, %v", mine, err)
	}
	if err := ForgetVisitorCreated(gone, q, "g"); err != nil {
		t.Fatal(err)
	}
	if mine, _ := VisitorCreated(ctx, q, "g", "uid2"); mine {
		t.Fatal("forgotten visitor still owns it")
	}
}
