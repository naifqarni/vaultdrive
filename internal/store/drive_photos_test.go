package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestDrivePhotos(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0)`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified) VALUES('pv','u1','ps',1,5,0), ('rv','u1','rs',1,1,0)`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified, org_id) VALUES('ov','u1','os',1,1,0,'org1')`,
		`INSERT INTO photo_volumes(volume_id, user_id) VALUES('pv','u1')`,
		`INSERT INTO shares(id, volume_id, type, link_id, creator, address_id, address_key_id, key, passphrase, passphrase_sig, created)
			VALUES('ps','pv',1,'root','u1','a','k','k','p','s',0), ('as','pv',2,'al','u1','a','k','k','p','s',0)`,
		`INSERT INTO links(id, volume_id, parent_id, type, state, name, name_hash, node_key, node_passphrase, node_passphrase_sig, created, modified) VALUES
			('root','pv',NULL,1,1,'r','','k','p','s',1,1),
			('al','pv','root',3,1,'a','','k','p','s',1,1),
			('main','pv','root',2,1,'m','hm','k','p','s',1,1),
			('rel','pv','root',2,1,'r','hr','k','p','s',1,1),
			('up','pv','al',2,1,'u','hu','k','p','s',3,1)`,
		`INSERT INTO albums(link_id, volume_id, locked, last_activity) VALUES('al','pv',0,1)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	for v, want := range map[string][2]any{"pv": {true, ""}, "rv": {false, ""}, "ov": {false, "org1"}, "none": {false, ""}} {
		photos, org, err := VolumeKind(ctx, q, v)
		if err != nil || photos != want[0] || org != want[1] {
			t.Fatalf("kind of %s: %v %q %v", v, photos, org, err)
		}
	}
	if v, err := UserPhotoVolume(ctx, q, "u1"); err != nil || v != "pv" {
		t.Fatalf("photo volume: %q %v", v, err)
	}
	if _, err := UserPhotoVolume(ctx, q, "u2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no photo volume: %v", err)
	}
	if r, err := VolumeRoot(ctx, q, "pv"); err != nil || r != "root" {
		t.Fatalf("root: %q %v", r, err)
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if err := SavePhoto(gone, q, "main", "pv", Photo{CaptureTime: 10, ContentHash: "c1"}, []int{3, 1, 3}); err != nil {
		t.Fatalf("save after cancel: %v", err)
	}
	if err := SavePhoto(ctx, q, "rel", "pv", Photo{CaptureTime: 11, ContentHash: "c2", Main: sql.NullString{String: "main", Valid: true}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := SavePhoto(ctx, q, "up", "pv", Photo{CaptureTime: 12, ContentHash: "c3"}, nil); err != nil {
		t.Fatal(err)
	}
	// Saving again without tags keeps them; with tags replaces them.
	if err := SavePhoto(ctx, q, "main", "pv", Photo{CaptureTime: 20, ContentHash: "c1"}, nil); err != nil {
		t.Fatal(err)
	}
	if tags, err := PhotoTags(ctx, q, "main"); err != nil || len(tags) != 2 || tags[0] != 1 || tags[1] != 3 {
		t.Fatalf("tags: %v %v", tags, err)
	}
	if p, err := GetPhoto(ctx, q, "main"); err != nil || p.CaptureTime != 20 || p.Main.Valid {
		t.Fatalf("photo: %+v %v", p, err)
	}
	if _, err := GetPhoto(ctx, q, "root"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("not a photo: %v", err)
	}
	if ids, err := RelatedPhotoIDs(ctx, q, "main"); err != nil || len(ids) != 1 || ids[0] != "rel" {
		t.Fatalf("related: %v %v", ids, err)
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO album_photos(album_id, link_id, name, name_hash, content_hash, node_passphrase, node_passphrase_sig, added)
		VALUES('al','main','n','ah','ac','ap','aps',7), ('al','rel','n2','ah2','ac2','ap2',NULL,8)`); err != nil {
		t.Fatal(err)
	}
	if r, err := RelatedPhotos(ctx, q, "main", "al"); err != nil || len(r) != 1 || r[0].Hash != "ah2" || r[0].ContentHash != "ac2" || r[0].CaptureTime != 11 {
		t.Fatalf("related in album: %+v %v", r, err)
	}
	if r, err := RelatedPhotos(ctx, q, "main", "other"); err != nil || len(r) != 1 || r[0].Hash != "hr" || r[0].ContentHash != "c2" {
		t.Fatalf("related outside the album: %+v %v", r, err)
	}
	if n, err := AlbumPhotoCount(ctx, q, "al"); err != nil || n != 2 {
		t.Fatalf("album count: %d %v", n, err)
	}
	if ok, err := AddedToAlbum(ctx, q, "al", "main"); err != nil || !ok {
		t.Fatalf("added: %v %v", ok, err)
	}
	if ok, err := AddedToAlbum(ctx, q, "al", "up"); err != nil || ok {
		t.Fatalf("uploaded, not added: %v %v", ok, err)
	}
	if id, err := AlbumShareID(ctx, q, "pv", "al"); err != nil || id != "as" {
		t.Fatalf("album share: %q %v", id, err)
	}
	if _, err := AlbumShareID(ctx, q, "pv", "root"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("not an album share: %v", err)
	}
	if err := TouchAlbum(ctx, q, "al", 99); err != nil {
		t.Fatal(err)
	}
	if a, err := GetAlbum(ctx, q, "al"); err != nil || a.LastActivity != 99 || a.Locked {
		t.Fatalf("album: %+v %v", a, err)
	}
	if _, err := GetAlbum(ctx, q, "main"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("not an album: %v", err)
	}
	if e, err := PhotoAlbumEntries(ctx, q, "main"); err != nil || len(e) != 1 || e[0].AlbumID != "al" || e[0].Hash != "ah" || e[0].Added != 7 {
		t.Fatalf("entries: %+v %v", e, err)
	}
	if lt, err := LinkType(ctx, q, "al"); err != nil || lt != 3 {
		t.Fatalf("type: %d %v", lt, err)
	}
	if _, err := LinkType(ctx, q, "none"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no link: %v", err)
	}
	if c, err := GetAlbumPhotoCopy(ctx, q, "al", "rel"); err != nil || c.Name != "n2" || c.Passphrase != "ap2" || c.PassphraseSig.Valid {
		t.Fatalf("copy: %+v %v", c, err)
	}
}
