package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestDriveTimeline(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a1','u1','me@x',0)`,
		`INSERT INTO address_keys(id, address_id, private_key, public_key, token, signature, is_primary, key_version) VALUES
			('k1','a1','','','','',1,1), ('k2','a1','','','','',1,2), ('k3','a1','','','','',0,3)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if e, k, err := PrimaryAddressKey(ctx, q, "a1", "u1"); err != nil || e != "me@x" || k != "k2" {
		t.Fatalf("primary key: %q %q %v", e, k, err)
	}
	if _, _, err := PrimaryAddressKey(ctx, q, "a1", "u2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("someone else's address: %v", err)
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if err := AddPhotoVolume(gone, q, NewPhotoVolume{VolumeID: "pv", ShareID: "ps", LinkID: "root", UserID: "u1", Email: "me@x",
		AddressID: "a1", AddressKeyID: "k2", ShareKey: "k", SharePass: "p", SharePassSig: "s", Name: "n", NodeKey: "nk",
		NodePass: "np", NodePassSig: "nps", NodeHashKey: "hk", ShareType: 4, Now: 1}); err != nil {
		t.Fatalf("photo volume after cancel: %v", err)
	}
	if n, err := ActivePhotoVolumes(ctx, q, "u1"); err != nil || n != 1 {
		t.Fatalf("active: %d %v", n, err)
	}
	if r, err := VolumeRoot(ctx, q, "pv"); err != nil || r != "root" {
		t.Fatalf("root: %q %v", r, err)
	}
	for _, s := range []string{
		`INSERT INTO shares(id, volume_id, type, link_id, creator, address_id, address_key_id, key, passphrase, passphrase_sig, created)
			VALUES('old','pv',4,'oldroot','me@x','a1','k2','k','p','s',0)`,
		`INSERT INTO links(id, volume_id, parent_id, type, state, name, name_hash, node_key, node_passphrase, node_passphrase_sig, created, modified) VALUES
			('oldroot','pv',NULL,1,1,'o','','k','p','s',1,1),
			('p1','pv','root',2,1,'1','h1','k','p','s',1,1),
			('p2','pv','root',2,1,'2','h2','k','p','s',1,1),
			('p3','pv','root',2,1,'3','h3','k','p','s',1,1),
			('d1','pv','root',2,0,'d','h1','k','p','s',1,1),
			('al','pv','root',3,1,'a','ha','k','p','s',1,1)`,
		`INSERT INTO photos(link_id, volume_id, capture_time, content_hash) VALUES('p1','pv',10,'c1'), ('p2','pv',20,'c2'), ('p3','pv',30,'c3')`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if r, err := ExtraShareRoot(ctx, q, "old", "pv", 4); err != nil || r != "oldroot" {
		t.Fatalf("extra share: %q %v", r, err)
	}
	if _, err := ExtraShareRoot(ctx, q, "ps", "pv", 4); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the volume's own share: %v", err)
	}
	if n, err := LiveChildren(ctx, q, "pv", "root"); err != nil || n != 5 {
		t.Fatalf("children: %d %v", n, err)
	}
	if err := DeleteShare(ctx, q, "old"); err != nil {
		t.Fatal(err)
	}
	if err := SetPhotoTag(ctx, q, "p2", 1, true); err != nil {
		t.Fatal(err)
	}
	if err := SetPhotoTag(ctx, q, "p2", 1, true); err != nil {
		t.Fatalf("tag twice: %v", err)
	}
	ids := func(p []TimelinePhoto) (out []string) {
		for _, x := range p {
			out = append(out, x.LinkID)
		}
		return out
	}
	page, err := Timeline(ctx, q, TimelineQuery{VolumeID: "pv", Root: "root", Desc: true, Limit: 2})
	if got := ids(page); err != nil || len(got) != 2 || got[0] != "p3" || got[1] != "p2" || page[0].ContentHash != "c3" {
		t.Fatalf("first page: %v %v", got, err)
	}
	after, err := TimelineAnchor(ctx, q, "pv", "p2")
	if err != nil {
		t.Fatal(err)
	}
	if page, err := Timeline(ctx, q, TimelineQuery{VolumeID: "pv", Root: "root", Desc: true, Limit: 2, After: &after}); err != nil || len(page) != 1 || page[0].LinkID != "p1" {
		t.Fatalf("next page: %v %v", ids(page), err)
	}
	from, tag := int64(15), 1
	if page, err := Timeline(ctx, q, TimelineQuery{VolumeID: "pv", Root: "root", Limit: 10, MinCapture: &from}); err != nil || len(page) != 2 || page[0].LinkID != "p2" {
		t.Fatalf("from 15: %v %v", ids(page), err)
	}
	if page, err := Timeline(ctx, q, TimelineQuery{VolumeID: "pv", Root: "root", Limit: 10, Tag: &tag}); err != nil || len(page) != 1 || page[0].LinkID != "p2" {
		t.Fatalf("tagged: %v %v", ids(page), err)
	}
	if err := SetPhotoTag(ctx, q, "p2", 1, false); err != nil {
		t.Fatal(err)
	}
	if tags, _ := PhotoTags(ctx, q, "p2"); len(tags) != 0 {
		t.Fatalf("untagged: %v", tags)
	}
	if _, err := TimelineAnchor(ctx, q, "other", "p2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("anchor in another volume: %v", err)
	}
	if l, err := NameHashHolder(ctx, q, "pv", "root", "h1"); err != nil || l.ID != "d1" {
		t.Fatalf("holder (drafts first): %+v %v", l, err)
	}
	if _, err := NameHashHolder(ctx, q, "pv", "root", "none"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no holder: %v", err)
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO album_photos(album_id, link_id, name, name_hash, content_hash, node_passphrase, added) VALUES('al','p1','n','h','c','p',1)`); err != nil {
		t.Fatal(err)
	}
	if err := MovePhoto(ctx, q, PhotoMove{LinkID: "p1", ParentID: "al", Name: "nn", Hash: "nh", Passphrase: "pp", PassphraseSig: "ps", SigEmail: "me@x"}, 5); err != nil {
		t.Fatal(err)
	}
	if l, _ := GetLink(ctx, q, "pv", "p1"); l.ParentID.String != "al" || l.NameHash.String != "nh" || l.SigEmail.String != "me@x" || l.NameSigEmail.Valid || l.State != 1 {
		t.Fatalf("moved: %+v", l)
	}
	if ok, err := RemoveFromAlbum(ctx, q, "al", "p1"); err != nil || !ok {
		t.Fatalf("removed: %v %v", ok, err)
	}
	if ok, err := RemoveFromAlbum(ctx, q, "al", "p1"); err != nil || ok {
		t.Fatalf("removed twice: %v %v", ok, err)
	}
	if err := SetCaptureTime(ctx, q, "p1", 99); err != nil {
		t.Fatal(err)
	}
	if p, _ := GetPhoto(ctx, q, "p1"); p.CaptureTime != 99 {
		t.Fatalf("capture time: %+v", p)
	}
	if _, err := GetTagMigration(ctx, q, "pv"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no migration: %v", err)
	}
	for _, m := range []TagMigration{
		{LastLinkID: "p1", LastCaptureTime: 1, LastTimestamp: 2, ClientUID: sql.NullString{String: "c", Valid: true}},
		{Finished: true, LastLinkID: "p3", LastCaptureTime: 3, LastTimestamp: 4, ClientUID: sql.NullString{String: "d", Valid: true}},
	} {
		if err := SetTagMigration(ctx, q, "pv", m); err != nil {
			t.Fatal(err)
		}
	}
	if m, err := GetTagMigration(ctx, q, "pv"); err != nil || !m.Finished || m.LastLinkID != "p3" || m.LastTimestamp != 4 || m.ClientUID.String != "d" {
		t.Fatalf("migration: %+v %v", m, err)
	}
	if err := AddDraftFile(ctx, q, NewDraftFile{LinkID: "f", RevisionID: "r", VolumeID: "pv", ParentID: "root", Name: "f", Hash: "hf",
		NodeKey: "k", NodePass: "p", NodePassSig: "s", ContentKeyPacket: "c", Now: 1}); err != nil {
		t.Fatal(err)
	}
	if err := CommitRevision(ctx, q, "f", "r", CommittedRevision{ManifestSig: "m"}, 2); err != nil {
		t.Fatal(err)
	}
	if err := SetRevisionXAttr(ctx, q, "r", "x"); err != nil {
		t.Fatal(err)
	}
	if v, _ := GetRevision(ctx, q, "f", "r"); v.XAttr.String != "x" {
		t.Fatalf("xattr: %+v", v)
	}
}
