package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestOrgVolumes(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0), ('u2','u2','','','',0,0), ('u3','u3','','','',0,0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	for i, n := range []string{"Team", "Sales"} {
		id := []string{"d1", "d2"}[i]
		if err := AddOrgVolume(gone, q, NewOrgVolume{VolumeID: id, ShareID: "s" + id, LinkID: "r" + id, UserID: "u1", OrgID: "o1",
			Name: n, MaxSpace: 100, Email: "a@x", AddressID: "a1", AddressKeyID: "k1", ShareKey: "k", SharePass: "p", SharePassSig: "s",
			FolderName: "f", FolderKey: "fk", FolderPass: "fp", FolderSig: "fs", FolderHashKey: "h", Now: int64(i + 1)}); err != nil {
			t.Fatalf("drive after cancel: %v", err)
		}
	}
	v, err := GetOrgVolume(ctx, q, "d1", "o1")
	if err != nil || v.Holder != "u1" || v.ShareID != "sd1" || v.RootID != "rd1" {
		t.Fatalf("drive: %+v %v", v, err)
	}
	if _, err := GetOrgVolume(ctx, q, "d1", "o2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another organization's drive: %v", err)
	}
	if taken, err := OrgVolumeNameTaken(ctx, q, "o1", "Sales", ""); err != nil || !taken {
		t.Fatalf("name taken: %v %v", taken, err)
	}
	if taken, err := OrgVolumeNameTaken(ctx, q, "o1", "Sales", "d2"); err != nil || taken {
		t.Fatalf("its own name: %v %v", taken, err)
	}
	if taken, err := OrgVolumeNameTaken(ctx, q, "o2", "Sales", ""); err != nil || taken {
		t.Fatalf("another organization's name: %v %v", taken, err)
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO members(id, share_id, user_id, address_id, email, inviter_email, permissions, key_packet, key_packet_sig, session_key_sig, created)
		VALUES('m2','sd1','u2','a2','u2@x','a@x',22,'','','',5)`); err != nil {
		t.Fatal(err)
	}
	if p, err := MemberPermissions(ctx, q, "sd1", "u2"); err != nil || p != 22 {
		t.Fatalf("permissions: %d %v", p, err)
	}
	if _, err := MemberPermissions(ctx, q, "sd1", "u3"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("not a member: %v", err)
	}
	if users, err := VolumeUsers(ctx, q, "d1"); err != nil || len(users) != 2 {
		t.Fatalf("users: %v %v", users, err)
	}
	vols, err := UserOrgVolumes(ctx, q, "o1", "u2")
	if err != nil || len(vols) != 1 || vols[0].VolumeID != "d1" || vols[0].Holder != "u1" || vols[0].Permissions != 22 || vols[0].Created != 5 || vols[0].RootID != "rd1" {
		t.Fatalf("u2's drives: %+v %v", vols, err)
	}
	if vols, err := UserOrgVolumes(ctx, q, "o1", "u1"); err != nil || len(vols) != 2 || vols[0].Created != 1 {
		t.Fatalf("holder's drives: %+v %v", vols, err)
	}
	if vols, err := UserOrgVolumes(ctx, q, "o1", "u3"); err != nil || len(vols) != 0 {
		t.Fatalf("u3's drives: %+v %v", vols, err)
	}
	if err := RenameOrgVolume(ctx, q, "d1", "Team 2", 9); err != nil {
		t.Fatal(err)
	}
	if err := RenameRoot(ctx, q, "rd1", "f2", sql.NullString{}, 9); err != nil {
		t.Fatal(err)
	}
	if l, _ := GetLink(ctx, q, "d1", "rd1"); l.Name != "f2" || l.NameSigEmail.String != "a@x" {
		t.Fatalf("root keeps its signature address: %+v", l)
	}
	if names, err := OrgVolumeNames(ctx, q, "o1"); err != nil || len(names) != 2 || names[0].Name != "Team 2" || names[1].ID != "d2" {
		t.Fatalf("names: %v %v", names, err)
	}
	if err := DeleteOrgVolume(ctx, q, "d2", "sd2", 2, 10); err != nil {
		t.Fatal(err)
	}
	if err := DeleteOrgVolume(ctx, q, "d1", "sd1", 2, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := MemberPermissions(ctx, q, "sd1", "u2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("members go with the drive: %v", err)
	}
	if names, err := OrgVolumeNames(ctx, q, "o1"); err != nil || len(names) != 0 {
		t.Fatalf("deleted drives are not listed: %v %v", names, err)
	}
	if _, err := GetOrgVolume(ctx, q, "d1", "o1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted drive: %v", err)
	}
}
