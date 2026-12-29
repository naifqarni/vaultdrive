package store

import (
	"context"
	"errors"
	"testing"
)

func TestDriveRecent(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, display_name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','n1','Disp','','','',0,0)`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified) VALUES('v1','u1','s0',1,0,0)`,
		`INSERT INTO links(id, volume_id, parent_id, type, state, name, node_key, node_passphrase, node_passphrase_sig, created, modified)
			VALUES('root','v1',NULL,1,1,'r','k','p','s',1,1)`,
		`INSERT INTO links(id, volume_id, parent_id, type, state, name, node_key, node_passphrase, node_passphrase_sig, mime, created, modified)
			VALUES('a','v1','root',2,1,'a','k','p','s','text/plain',1,30)`,
		`INSERT INTO links(id, volume_id, parent_id, type, state, name, node_key, node_passphrase, node_passphrase_sig, mime, created, modified)
			VALUES('b','v1','root',2,1,'b','k','p','s','application/rtf',1,20)`,
		`INSERT INTO links(id, volume_id, parent_id, type, state, name, node_key, node_passphrase, node_passphrase_sig, created, modified)
			VALUES('bin','v1','root',1,2,'t','k','p','s',1,1)`,
		`INSERT INTO links(id, volume_id, parent_id, type, state, name, node_key, node_passphrase, node_passphrase_sig, mime, created, modified)
			VALUES('c','v1','bin',2,1,'c','k','p','s','application/rtf',1,10)`,
		`INSERT INTO links(id, volume_id, parent_id, type, state, name, node_key, node_passphrase, node_passphrase_sig, mime, created, modified)
			VALUES('gone','v1','root',2,2,'g','k','p','s','application/rtf',1,99)`,
		`INSERT INTO recently_accessed(user_id, volume_id, link_id, access_time) VALUES('u1','v1','b',50),('u1','v1','gone',60),('u1','v1','root',70)`,
		`INSERT INTO revisions(id, link_id, volume_id, state, size, created) VALUES('r1','b','v1',1,10,0),('r0','b','v1',0,10,0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	opened, err := RecentlyOpened(ctx, q, "u1", nil, 10)
	if err != nil || len(opened) != 1 || opened[0] != (RecentFile{"v1", "b", 50}) {
		t.Fatalf("opened: %+v %v", opened, err)
	}
	changed, err := RecentlyChanged(ctx, q, "v1", nil, 2)
	if err != nil || len(changed) != 2 || changed[0].LinkID != "a" || changed[1].LinkID != "b" {
		t.Fatalf("changed: %+v %v", changed, err)
	}
	office, err := RecentlyChanged(ctx, q, "v1", []string{"application/rtf"}, 10)
	if err != nil || len(office) != 2 || office[0].LinkID != "b" || office[1].LinkID != "c" {
		t.Fatalf("changed by type: %+v %v", office, err)
	}
	if none, err := RecentlyOpened(ctx, q, "u1", []string{"text/plain"}, 10); err != nil || none == nil || len(none) != 0 {
		t.Fatalf("opened by type: %+v %v", none, err)
	}
	for id, want := range map[string]bool{"a": false, "bin": true, "c": true, "gone": true, "nope": false} {
		if got, err := InTrash(ctx, q, "v1", id); err != nil || got != want {
			t.Fatalf("in trash %s: %v %v", id, got, err)
		}
	}
	if s, err := LinkStateOf(ctx, q, "v1", "bin"); err != nil || s != 2 {
		t.Fatalf("state: %d %v", s, err)
	}
	if _, err := LinkStateOf(ctx, q, "v1", "nope"); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("missing link: %v", err)
	}
	for id, want := range map[string]bool{"r1": true, "r0": false, "r9": false} {
		if got, err := LiveRevision(ctx, q, "v1", "b", id); err != nil || got != want {
			t.Fatalf("revision %s: %v %v", id, got, err)
		}
	}
	if live, err := LiveRevision(ctx, q, "v1", "a", "r1"); err != nil || live {
		t.Fatalf("other file's revision: %v %v", live, err)
	}
	if n, d, err := UserNames(ctx, q, "u1"); err != nil || n != "n1" || d != "Disp" {
		t.Fatalf("names: %s %s %v", n, d, err)
	}
	if _, _, err := UserNames(ctx, q, "u9"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing user: %v", err)
	}
}

func TestDeviceRoot(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0)`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified) VALUES('v1','u1','s0',1,0,0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	r := DeviceRoot{VolumeID: "v1", ShareID: "s1", LinkID: "l1", Email: "e@x", AddressID: "a1", AddressKeyID: "k1",
		ShareKey: "sk", SharePass: "sp", SharePassSig: "sps", Name: "n", NodeKey: "nk", NodePass: "np", NodePassSig: "nps", NodeHashKey: "hk", Now: 7}
	if err := AddDeviceRoot(gone, q, r, 2, 1, 1); err != nil {
		t.Fatalf("add after cancel: %v", err)
	}
	var typ, ltype, state int
	var creator, hash, sigEmail string
	if err := q.QueryRowContext(ctx, `SELECT s.type, s.creator, l.type, l.state, l.node_hash_key, l.signature_email FROM shares s JOIN links l ON l.id=s.link_id
		WHERE s.id='s1' AND l.parent_id IS NULL`).Scan(&typ, &creator, &ltype, &state, &hash, &sigEmail); err != nil {
		t.Fatal(err)
	}
	if typ != 2 || creator != "e@x" || ltype != 1 || state != 1 || hash != "hk" || sigEmail != "e@x" {
		t.Fatalf("root: %d %s %d %d %s %s", typ, creator, ltype, state, hash, sigEmail)
	}
	if err := DeleteShare(gone, q, "s1"); err != nil {
		t.Fatal(err)
	}
}
