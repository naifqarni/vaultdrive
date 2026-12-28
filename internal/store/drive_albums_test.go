package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestDriveAlbums(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0), ('u2','u2','','','',0,0)`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified) VALUES('pv','u1','ps',1,1,0), ('mine','u2','ms',1,1,0)`,
		`INSERT INTO shares(id, volume_id, type, link_id, creator, address_id, address_key_id, key, passphrase, passphrase_sig, created)
			VALUES('ps','pv',4,'root','me@x','a1','k1','k','p','s',0)`,
		`INSERT INTO links(id, volume_id, parent_id, type, state, name, name_hash, node_key, node_passphrase, node_passphrase_sig, created, modified) VALUES
			('root','pv',NULL,1,1,'r','','k','p','s',1,1),
			('p1','pv','root',2,1,'1','h1','k','p','s',5,1),
			('p2','pv','root',2,2,'2','h2','k','p','s',6,1),
			('f1','pv','root',1,1,'f','hf','k','p','s',1,1)`,
		`INSERT INTO photos(link_id, volume_id, capture_time, content_hash) VALUES('p1','pv',10,'c1'), ('p2','pv',20,'c2')`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if k, err := GetShareKeys(ctx, q, "ps"); err != nil || k.Creator != "me@x" || k.LinkID != "root" || k.Passphrase != "p" {
		t.Fatalf("share keys: %+v %v", k, err)
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	for i, id := range []string{"al", "al2"} {
		if err := AddAlbum(gone, q, NewAlbum{ID: id, VolumeID: "pv", ParentID: "root", Type: 3, Name: id, Hash: "ha" + id,
			NodeKey: "k", NodePassphrase: "p", NodePassphraseSig: "s", SignatureEmail: "me@x", Locked: i == 1, Now: 2}); err != nil {
			t.Fatalf("album after cancel: %v", err)
		}
	}
	if n, err := AlbumCount(ctx, q, "pv"); err != nil || n != 2 {
		t.Fatalf("count: %d %v", n, err)
	}
	if a, err := GetAlbum(ctx, q, "al2"); err != nil || !a.Locked || a.LastActivity != 2 {
		t.Fatalf("album: %+v %v", a, err)
	}
	seq, err := LinkSeq(ctx, q, "pv", "al")
	if err != nil {
		t.Fatal(err)
	}
	if ids, err := AlbumIDs(ctx, q, "pv", seq, 10); err != nil || len(ids) != 1 || ids[0] != "al2" {
		t.Fatalf("albums after the first: %v %v", ids, err)
	}
	if id, err := NonAlbumNameHolder(ctx, q, "pv", "root", "hf", "", 3); err != nil || id != "f1" {
		t.Fatalf("folder holds the name: %q %v", id, err)
	}
	if _, err := NonAlbumNameHolder(ctx, q, "pv", "root", "haal", "", 3); !errors.Is(err, ErrNotFound) {
		t.Fatalf("albums may share names: %v", err)
	}
	if _, err := NonAlbumNameHolder(ctx, q, "pv", "root", "hf", "f1", 3); !errors.Is(err, ErrNotFound) {
		t.Fatalf("itself: %v", err)
	}
	if err := AddToAlbum(ctx, q, AlbumPhotoAdd{AlbumID: "al", LinkID: "p1", Name: "n", Hash: "ah1", ContentHash: "ac1",
		Passphrase: "ap", SigEmail: sql.NullString{String: "me@x", Valid: true}, Now: 7}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.ExecContext(ctx, `UPDATE links SET parent_id='al' WHERE id='p2'`); err != nil {
		t.Fatal(err)
	}
	items, err := AlbumItems(ctx, q, "al", "pv")
	if err != nil || len(items) != 2 {
		t.Fatalf("items: %+v %v", items, err)
	}
	byID := map[string]AlbumItem{}
	for _, it := range items {
		byID[it.LinkID] = it
	}
	if a := byID["p1"]; a.Child || a.Hash != "ah1" || a.ContentHash != "ac1" || a.Added != 7 || a.CaptureTime != 10 {
		t.Fatalf("added photo: %+v", a)
	}
	if c := byID["p2"]; !c.Child || c.Hash != "h2" || c.State != 2 || c.Added != 6 {
		t.Fatalf("uploaded photo: %+v", c)
	}
	if id, ch, err := AlbumCopyByHash(ctx, q, "al", "ah1"); err != nil || id != "p1" || ch != "ac1" {
		t.Fatalf("copy by hash: %q %q %v", id, ch, err)
	}
	if _, _, err := AlbumCopyByHash(ctx, q, "al", "h1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("not the album's hash: %v", err)
	}
	if err := SetAlbumCover(ctx, q, "al", "p1"); err != nil {
		t.Fatal(err)
	}
	if err := DropAlbumCover(ctx, q, "al", "p2"); err != nil {
		t.Fatal(err)
	}
	if a, _ := GetAlbum(ctx, q, "al"); a.Cover.String != "p1" {
		t.Fatalf("another photo leaves the cover: %+v", a)
	}
	if err := DropAlbumCover(ctx, q, "al", "p1"); err != nil {
		t.Fatal(err)
	}
	if a, _ := GetAlbum(ctx, q, "al"); a.Cover.Valid {
		t.Fatalf("cover dropped: %+v", a)
	}
	if err := RenameAlbum(ctx, q, "al", "new", "hn", nil); err != nil {
		t.Fatal(err)
	}
	if err := SetLinkXAttr(ctx, q, "al", "x"); err != nil {
		t.Fatal(err)
	}
	if err := TouchLink(ctx, q, "al", 50); err != nil {
		t.Fatal(err)
	}
	if l, _ := GetLink(ctx, q, "pv", "al"); l.Name != "new" || l.NameHash.String != "hn" || l.XAttr.String != "x" || l.Modified != 50 || l.NameSigEmail.Valid {
		t.Fatalf("album link: %+v", l)
	}
	if ids, err := LinkChildren(ctx, q, "pv", "al"); err != nil || len(ids) != 1 || ids[0] != "p2" {
		t.Fatalf("children: %v %v", ids, err)
	}
	// u2 is a member of a share of al; al2 is shared too but trashed.
	for _, s := range []string{
		`INSERT INTO shares(id, volume_id, type, link_id, creator, address_id, address_key_id, key, passphrase, passphrase_sig, created)
			VALUES('s1','pv',2,'al','me@x','a1','k1','k','p','s',0), ('s2','pv',2,'al2','me@x','a1','k1','k','p','s',0)`,
		`INSERT INTO members(id, share_id, user_id, address_id, email, inviter_email, permissions, key_packet, key_packet_sig, session_key_sig, created)
			VALUES('m1','s1','u2','a2','u2@x','me@x',4,'','','',0), ('m2','s2','u2','a2','u2@x','me@x',4,'','','',0), ('m3','s1','u1','a1','me@x','me@x',4,'','','',0)`,
		`UPDATE links SET state=2 WHERE id='al2'`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	refs, err := SharedAlbums(ctx, q, "u2", 0, 10)
	if err != nil || len(refs) != 1 || refs[0].LinkID != "al" || refs[0].VolumeID != "pv" {
		t.Fatalf("shared with u2: %+v %v", refs, err)
	}
	if refs, err := SharedAlbums(ctx, q, "u1", 0, 10); err != nil || len(refs) != 0 {
		t.Fatalf("own albums are not shared with oneself: %+v %v", refs, err)
	}
	anchor, err := SharedAlbumAnchor(ctx, q, "u2", "al")
	if err != nil {
		t.Fatal(err)
	}
	if refs, err := SharedAlbums(ctx, q, "u2", anchor, 10); err != nil || len(refs) != 0 {
		t.Fatalf("after the anchor: %+v %v", refs, err)
	}
	if _, err := SharedAlbumAnchor(ctx, q, "u2", "root"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("not a member: %v", err)
	}
	if ok, err := RemoveFromAlbum(ctx, q, "al", "p1"); err != nil || !ok {
		t.Fatalf("remove: %v %v", ok, err)
	}
}
