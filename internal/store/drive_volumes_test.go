package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestDriveVolumes(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','alice','','','',0,0), ('u2','bob','','','',0,0)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a1','u1','a@x',1), ('a2','u2','b@x',1)`,
		`INSERT INTO address_keys(id, address_id, private_key, public_key, token, signature, is_primary, key_version) VALUES
			('k4','a1','p','pub','','',1,4), ('k6','a1','p','pub','','',1,6), ('k0','a1','p','pub','','',0,9)`,
		`INSERT INTO volumes(id, user_id, state, share_id, created, modified, locked) VALUES('vp','u1',1,'sp',1,1,0), ('vl','u1',1,'sl',2,2,1)`,
		`INSERT INTO photo_volumes(volume_id, user_id) VALUES('vp','u1')`,
		`INSERT INTO links(id, volume_id, type, state, name, node_key, node_passphrase, node_passphrase_sig, created, modified) VALUES
			('lp','vp',1,1,'n','k','rootpass','s',0,0), ('ll','vl',1,1,'n','k','p','s',0,0)`,
		`INSERT INTO shares(id, volume_id, type, link_id, creator, address_id, address_key_id, key, passphrase, passphrase_sig, created) VALUES
			('sp','vp',4,'lp','a@x','a1','k6','key','pass','sig',5), ('sl','vl',1,'ll','a@x','a1','k6','key','pass','sig',6), ('sx','vl',2,'ll','a@x','a1','k6','key','pass','sig',7)`,
		`INSERT INTO members(id, share_id, user_id, address_id, email, inviter_email, permissions, key_packet, key_packet_sig, session_key_sig, created) VALUES
			('m1','sl','u2','a2','b@x','a@x',4,'','','',0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := MainVolume(ctx, q, "u1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("only a photos and a locked volume: %v", err)
	}
	if id, err := PrimaryAddressKeyID(ctx, q, "a1"); err != nil || id != "k6" {
		t.Fatalf("newest primary: %q %v", id, err)
	}
	if ok, err := ReachesVolume(ctx, q, "u2", "vl"); err != nil || !ok {
		t.Fatalf("member reaches: %v %v", ok, err)
	}
	if ok, _ := ReachesVolume(ctx, q, "u2", "vp"); ok {
		t.Fatal("reaches a volume with no share for them")
	}
	nv := NewVolume{VolumeID: "vm", ShareID: "sm", LinkID: "lm", UserID: "u1", Email: "a@x", AddressID: "a1", AddressKeyID: "k6",
		ShareKey: "k", SharePassphrase: "p", SharePassphraseSig: "s", FolderName: "n", FolderKey: "fk", FolderPassphrase: "fp",
		FolderPassphraseSig: "fs", Hash: "h", Now: 9}
	add := func(v NewVolume) bool {
		t.Helper()
		var made bool
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		if err := st.TxContext(ctx, func(tx *sql.Tx) error {
			var err error
			made, err = AddMainVolume(cctx, tx, v)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return made
	}
	if !add(nv) {
		t.Fatal("first main volume refused")
	}
	nv.VolumeID, nv.ShareID, nv.LinkID = "vm2", "sm2", "lm2"
	if add(nv) {
		t.Fatal("a second main volume")
	}
	if id, err := MainVolume(ctx, q, "u1"); err != nil || id != "vm" {
		t.Fatalf("main: %q %v", id, err)
	}
	v, err := GetVolumeInfo(ctx, q, "vm")
	if err != nil || v.ShareID != "sm" || v.LinkID != "lm" || v.State != 1 || v.Created != 9 {
		t.Fatalf("volume: %+v %v", v, err)
	}
	if _, err := GetVolumeInfo(ctx, q, "v9"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no volume: %v", err)
	}
	if vs, err := PersonalVolumes(ctx, q, "u1"); err != nil || joinSpace(vs) != "vp vm" {
		t.Fatalf("personal: %v %v", vs, err)
	}
	sh, err := GetShareInfo(ctx, q, "sp")
	if err != nil || sh.VolumeID != "vp" || sh.Owner != "u1" || sh.RootPassphrase != "rootpass" || sh.Type != 4 || sh.EditorsCanShare || sh.VolumeShareID != "sp" {
		t.Fatalf("share: %+v %v", sh, err)
	}
	if _, err := GetShareInfo(ctx, q, "s9"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no share: %v", err)
	}
	if h, err := GetHolderShare(ctx, q, "sl"); err != nil || h.Created != 6 || h.Passphrase != "pass" {
		t.Fatalf("holder: %+v %v", h, err)
	}
	if ids, err := UserShares(ctx, q, "u1", false, 0); err != nil || joinSpace(ids) != "sp sm" {
		t.Fatalf("shares: %v %v", ids, err)
	}
	if ids, err := UserShares(ctx, q, "u1", true, 0); err != nil || joinSpace(ids) != "sp sm sl" {
		t.Fatalf("shares with locked: %v %v", ids, err)
	}
	if ids, err := UserShares(ctx, q, "u1", true, 1); err != nil || joinSpace(ids) != "sm sl" {
		t.Fatalf("main shares: %v %v", ids, err)
	}
}
