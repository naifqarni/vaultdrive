package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestDriveLinks(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0)`,
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u2','u2','','','',0,0)`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified) VALUES('v1','u1','s0',1,0,0)`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified) VALUES('v2','u1','s9',2,0,0)`,
		`INSERT INTO links(id, volume_id, parent_id, type, state, name, node_key, node_passphrase, node_passphrase_sig, created, modified)
			VALUES('root','v1',NULL,1,1,'r','k','p','s',1,1), ('f','v1','root',1,1,'f','k','p','s',2,2), ('x','v1','f',2,2,'x','k','p','s',3,3)`,
		`INSERT INTO shares(id, volume_id, type, link_id, creator, address_id, address_key_id, key, passphrase, passphrase_sig, created, editors_can_share)
			VALUES('s1','v1',2,'f','u1','a','k','k','p','s',5,1), ('s2','v1',2,'root','u1','a','k','k','p','s',4,0)`,
		`INSERT INTO members(id, share_id, user_id, address_id, email, inviter_email, permissions, key_packet, key_packet_sig, session_key_sig, created)
			VALUES('m1','s1','u2','a','e','i',6,'','','',0), ('m2','s2','u2','a','e','i',4,'','','',0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	l, err := GetLink(ctx, q, "v1", "x")
	if err != nil || l.ParentID.String != "f" || l.State != 2 || l.Name != "x" || l.Created != 3 {
		t.Fatalf("link: %+v %v", l, err)
	}
	if _, err := GetLink(ctx, q, "v2", "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other volume's link: %v", err)
	}
	if ok, err := LinkExists(ctx, q, "v1", "f"); err != nil || !ok {
		t.Fatalf("exists: %v %v", ok, err)
	}
	if ok, err := LinkExists(ctx, q, "v2", "f"); err != nil || ok {
		t.Fatalf("exists in another volume: %v %v", ok, err)
	}
	if p, s, err := LinkParent(ctx, q, "v1", "x"); err != nil || p != "f" || s != 2 {
		t.Fatalf("parent: %q %d %v", p, s, err)
	}
	if p, _, err := LinkParent(ctx, q, "v1", "root"); err != nil || p != "" {
		t.Fatalf("root's parent: %q %v", p, err)
	}
	if _, _, err := LinkParent(ctx, q, "v1", "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing parent: %v", err)
	}
	if o, org, err := ActiveVolumeOwner(ctx, q, "v1"); err != nil || o != "u1" || org != "" {
		t.Fatalf("owner: %q %q %v", o, org, err)
	}
	if _, _, err := ActiveVolumeOwner(ctx, q, "v2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("inactive volume: %v", err)
	}
	if s, err := VolumeMainShare(ctx, q, "v1"); err != nil || s != "s0" {
		t.Fatalf("main share: %q %v", s, err)
	}
	roots, err := MemberShareRoots(ctx, q, "u2", "v1")
	want := []ShareRoot{{"root", "s2", 4}, {"f", "s1", 22}}
	if err != nil || len(roots) != 2 || roots[0] != want[0] || roots[1] != want[1] {
		t.Fatalf("roots: %+v %v", roots, err)
	}
	if roots, err := MemberShareRoots(ctx, q, "u1", "v1"); err != nil || len(roots) != 0 {
		t.Fatalf("owner's roots: %+v %v", roots, err)
	}

	tx, err := st.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if err := AddLinkEvent(gone, tx, "v1", 2, &Link{ID: "x", ParentID: sql.NullString{String: "f", Valid: true}, State: 2}, 2); err != nil {
		t.Fatalf("event after cancel: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var typ, trashed int
	var parent string
	if err := q.QueryRowContext(ctx, `SELECT type, parent_id, trashed FROM events WHERE volume_id='v1' AND link_id='x'`).Scan(&typ, &parent, &trashed); err != nil || typ != 2 || parent != "f" || trashed != 1 {
		t.Fatalf("event: %d %q %d %v", typ, parent, trashed, err)
	}
}
