package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestLockedVolumes(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	if _, _, _, err := LiveVolumeLock(ctx, q, "v1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no volume: %v", err)
	}
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0)`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified, locked) VALUES('v1','u1','s0',1,0,0,1), ('v2','u1','s9',1,0,0,0)`,
		`INSERT INTO links(id, volume_id, parent_id, type, state, name, node_key, node_passphrase, node_passphrase_sig, created, modified, node_hash_key)
			VALUES('root','v1',NULL,1,1,'r','k','p','s',1,1,'hk'), ('root2','v2',NULL,1,1,'r','k','p','s',1,1,'hk2')`,
		`INSERT INTO shares(id, volume_id, link_id, type, creator, address_id, address_key_id, key, passphrase, passphrase_sig, created)
			VALUES('s0','v1','root',1,'a@x','a1','k1','k','p0','s',0), ('sd','v1','root',3,'a@x','a1','k1','k','pd','s',0),
			('s2','v1','root',2,'a@x','a1','k1','k','p2','s',0)`,
		`INSERT INTO watermark_policies(scope, scope_id, data, updated) VALUES('share','s0','{}',0), ('share','s2','{}',0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if owner, org, locked, err := LiveVolumeLock(ctx, q, "v1"); err != nil || owner != "u1" || org != "" || !locked {
		t.Fatalf("lock = %q %q %v, %v", owner, org, locked, err)
	}
	if _, _, locked, _ := LiveVolumeLock(ctx, q, "v2"); locked {
		t.Fatal("v2 is not locked")
	}
	if _, _, _, err := ActiveAddressKey(ctx, q, "u1", "k1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no key: %v", err)
	}
	if types, err := RootShareTypes(ctx, q, "v1"); err != nil || len(types) != 2 || types["s0"] != 1 || types["sd"] != 3 {
		t.Fatalf("types = %v, %v (standard shares are not root shares)", types, err)
	}
	if _, _, err := ShareInVolume(ctx, q, "s0", "v2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another volume's share: %v", err)
	}
	if link, pass, err := ShareInVolume(ctx, q, "sd", "v1"); err != nil || link != "root" || pass != "pd" {
		t.Fatalf("share = %q %q, %v", link, pass, err)
	}

	// Writes go through even when the request has ended.
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if err := RekeyShare(gone, q, "sd", "new", "sig", ShareSigner{AddressID: "a2", KeyID: "k2", Email: "b@x"}); err != nil {
		t.Fatal(err)
	}
	if _, pass, _ := ShareInVolume(ctx, q, "sd", "v1"); pass != "new" {
		t.Fatalf("rekeyed = %q", pass)
	}
	if err := MoveRootLink(gone, q, "v2", "root2", MovedRoot{ParentID: "root", Name: "n", Hash: "h", NodePassphrase: "np", NodePassphraseSig: "ns",
		SignatureEmail: "b@x"}, 9); err != nil {
		t.Fatal(err)
	}
	var parent, hk string
	if err := q.QueryRowContext(ctx, `SELECT parent_id, node_hash_key FROM links WHERE id='root2'`).Scan(&parent, &hk); err != nil || parent != "root" || hk != "hk2" {
		t.Fatalf("moved = %q %q, %v (no new hash key keeps the old one)", parent, hk, err)
	}
	if err := MoveRootLink(gone, q, "v2", "root2", MovedRoot{ParentID: "root", NodeHashKey: sql.NullString{String: "hk3", Valid: true}}, 9); err != nil {
		t.Fatal(err)
	}
	if err := q.QueryRowContext(ctx, `SELECT node_hash_key FROM links WHERE id='root2'`).Scan(&hk); err != nil || hk != "hk3" {
		t.Fatalf("hash key = %q, %v", hk, err)
	}
	if err := DeleteShareRow(gone, q, "s0"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteVolumeShareWatermarks(gone, q, "v1"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM watermark_policies`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("policies left = %d, %v", n, err)
	}
	if left, err := VolumeLeftovers(ctx, q, "v1"); err != nil || left != "links" {
		t.Fatalf("leftovers = %q, %v", left, err)
	}
	if err := MoveColumnValue(gone, q, "links", "volume_id", "v1", "v2"); err != nil {
		t.Fatal(err)
	}
	if err := MoveColumnValue(gone, q, "shares", "volume_id", "v1", "v2"); err != nil {
		t.Fatal(err)
	}
	if left, err := VolumeLeftovers(ctx, q, "v1"); err != nil || left != "" {
		t.Fatalf("leftovers = %q, %v", left, err)
	}
	if err := DetachVolumeBlocks(gone, q, "v1"); err != nil {
		t.Fatal(err)
	}
}
