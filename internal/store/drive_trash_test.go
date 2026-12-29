package store

import (
	"context"
	"testing"
)

func TestDriveTrash(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','alice','','','',0,0), ('u2','bob','','','',0,0)`,
		`INSERT INTO volumes(id, user_id, state, share_id, created, modified) VALUES('v1','u1',1,'s1',0,0), ('v2','u2',1,'s2',0,0)`,
		`INSERT INTO links(id, volume_id, parent_id, type, state, name, node_key, node_passphrase, node_passphrase_sig, created, modified) VALUES
			('root','v1',NULL,1,1,'n','k','p','s',0,0), ('f','v1','root',1,1,'n','k','p','s',0,0), ('x','v1','f',2,1,'n','k','p','s',0,0)`,
		`INSERT INTO revisions(id, link_id, volume_id, state, created) VALUES('r1','x','v1',1,0)`,
		`INSERT INTO blocks(id, revision_id, volume_id, kind, idx, storage_key) VALUES('b1','r1','v1',0,1,'key1')`,
		`INSERT INTO public_created(link_id, uid) VALUES('x','sess1')`,
		`INSERT INTO events(volume_id, type, link_id, trashed, created) VALUES('v1',1,'x',0,0), ('v1',1,'x',0,0)`,
		`INSERT INTO activity(volume_id, link_id, action, created, target_user) VALUES('v2','', 'share.remove', 0, 'u1')`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	if d, err := SortDepth(ctx, q, "v1", "x"); err != nil || d != 2 {
		t.Fatalf("depth: %d %v", d, err)
	}
	if d, err := SortDepth(ctx, q, "v1", "nope"); err != nil || d != 0 {
		t.Fatalf("depth of nothing: %d %v", d, err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	for _, id := range []string{"x", "f"} {
		if err := TrashLink(cctx, q, "v1", id, 5); err != nil {
			t.Fatal(err)
		}
	}
	items, err := TrashPage(ctx, q, "v1", 10, 0)
	if err != nil || len(items) != 2 || items[0].ID != "f" || items[0].ParentID != "root" {
		t.Fatalf("trash: %+v %v", items, err)
	}
	if links, err := TrashedLinks(ctx, q, "v1"); err != nil || len(links) != 2 || !links[0].Trashed.Valid {
		t.Fatalf("trashed: %v %v", links, err)
	}
	if err := RestoreLink(cctx, q, "v1", "f", 6); err != nil {
		t.Fatal(err)
	}
	if links, _ := TrashedLinks(ctx, q, "v1"); len(links) != 1 || links[0].ID != "x" {
		t.Fatalf("after restore: %v", links)
	}
	if mine, err := CreatedInLinkSession(ctx, q, "x", "sess1"); err != nil || !mine {
		t.Fatalf("session made it: %v %v", mine, err)
	}
	if mine, _ := CreatedInLinkSession(ctx, q, "x", "sess2"); mine {
		t.Fatal("another session")
	}
	if err := DropLinkRevisions(cctx, q, "x"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteLinkRow(cctx, q, "v1", "x"); err != nil {
		t.Fatal(err)
	}
	orphans, err := OrphanBlocks(ctx, q)
	if err != nil || len(orphans) != 1 || orphans[0].ID != "b1" || orphans[0].StorageKey != "key1" {
		t.Fatalf("orphans: %+v %v", orphans, err)
	}
	if err := DeleteOrphanBlock(cctx, q, "b1"); err != nil {
		t.Fatal(err)
	}
	if orphans, _ := OrphanBlocks(ctx, q); len(orphans) != 0 {
		t.Fatalf("orphan left: %v", orphans)
	}
	if id, err := LatestVolumeEvent(ctx, q, "v1"); err != nil || id < 2 {
		t.Fatalf("latest event: %d %v", id, err)
	}
	if id, err := LatestVolumeEvent(ctx, q, "v2"); err != nil || id != 0 {
		t.Fatalf("no events: %d %v", id, err)
	}
	// A volume's tenant is its owner's (here, the owner).
	for _, c := range []struct {
		tenant, user, volume string
		want                 bool
	}{{"u1", "u9", "v1", true}, {"t9", "u1", "v2", true}, {"t9", "u9", "v2", false}, {"u1", "u1", "v9", false}} {
		if ok, err := WasInVolume(ctx, q, c.tenant, c.user, c.volume); err != nil || ok != c.want {
			t.Fatalf("was in %+v: %v %v", c, ok, err)
		}
	}
}
