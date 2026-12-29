package store

import (
	"context"
	"errors"
	"testing"
)

func TestActivity(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0), ('u2','u2','','','',0,0)`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified) VALUES('v1','u1','s0',1,0,0), ('v2','u2','s9',2,0,0)`,
		`INSERT INTO links(id, volume_id, parent_id, type, state, name, node_key, node_passphrase, node_passphrase_sig, created, modified)
			VALUES('root','v1',NULL,1,1,'r','k','p','s',1,1)`,
		`INSERT INTO shares(id, volume_id, link_id, type, creator, address_id, address_key_id, key, passphrase, passphrase_sig, created)
			VALUES('s1','v1','root',2,'a@x','a1','k1','k','p','s',0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if _, err := ActivitySettings(ctx, q, "u1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no settings: %v", err)
	}
	if _, _, _, _, err := ShareLink(ctx, q, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no share: %v", err)
	}
	if vol, link, typ, parent, err := ShareLink(ctx, q, "s1"); err != nil || vol != "v1" || link != "root" || typ != 1 || parent != "" {
		t.Fatalf("share link = %q %q %d %q, %v", vol, link, typ, parent, err)
	}
	if users, err := ActivityMailUsers(ctx, q); err != nil || users == nil || len(users) != 0 {
		t.Fatalf("no mail users = %#v, %v", users, err)
	}
	f := ActivityFilter{UserID: "u1", Limit: 10}
	if rows, err := ActivityBatch(ctx, q, f); err != nil || rows == nil || len(rows) != 0 {
		t.Fatalf("empty feed = %#v, %v", rows, err)
	}

	// Writes go through even when the request has ended.
	gone, cancel := context.WithCancel(ctx)
	cancel()
	for _, a := range []Activity{
		{VolumeID: "v1", LinkID: "root", Actor: "u1", Act: "a1"},
		{VolumeID: "v1", LinkID: "other", Actor: "u1", Act: "a2"},
		{VolumeID: "v2", LinkID: "x", Target: "u1", Act: "a3"}, // in a deleted volume
		{VolumeID: "v9", LinkID: "y", Target: "u1", Act: "a4"}, // naming u1 elsewhere
	} {
		if err := AddActivity(gone, q, a); err != nil {
			t.Fatal(err)
		}
	}
	if err := SetActivitySettings(gone, q, "u1", `{"a":1}`, true, true, 7); err != nil {
		t.Fatal(err)
	}
	if raw, err := ActivitySettings(ctx, q, "u1"); err != nil || raw != `{"a":1}` {
		t.Fatalf("settings = %q, %v", raw, err)
	}
	users, err := ActivityMailUsers(ctx, q)
	if err != nil || len(users) != 1 || users[0].UserID != "u1" || users[0].Mailed == 0 {
		t.Fatalf("mail users = %#v, %v (turning mail on starts from the newest entry)", users, err)
	}
	if ok, err := ClaimActivityMail(gone, q, "u1", users[0].Mailed, users[0].Mailed+1, 8); err != nil || !ok {
		t.Fatalf("claim: %v, %v", ok, err)
	}
	if ok, err := ClaimActivityMail(gone, q, "u1", users[0].Mailed, users[0].Mailed+2, 8); err != nil || ok {
		t.Fatalf("second claim from the same entry: %v, %v", ok, err)
	}

	vols, err := ActivityVolumes(ctx, q, "u1")
	if err != nil || len(vols) != 1 || !vols["v1"] {
		t.Fatalf("volumes = %v, %v", vols, err)
	}
	f.Volumes = []string{"v1"}
	rows, err := ActivityBatch(ctx, q, f)
	if err != nil || len(rows) != 3 || rows[0].Act != "a4" || rows[2].Act != "a1" {
		t.Fatalf("feed = %#v, %v", rows, err)
	}
	f.Cursor = rows[0].ID
	if rows, err := ActivityBatch(ctx, q, f); err != nil || len(rows) != 2 || rows[0].Act != "a2" {
		t.Fatalf("older = %#v, %v", rows, err)
	}
	f.Forward, f.Cursor, f.Limit = true, 0, 1
	if rows, err := ActivityBatch(ctx, q, f); err != nil || len(rows) != 1 || rows[0].Act != "a1" {
		t.Fatalf("oldest first = %#v, %v", rows, err)
	}
	f = ActivityFilter{UserID: "u1", Volumes: []string{"v1"}, Volume: "v1", Link: "other", Limit: 10}
	if rows, err := ActivityBatch(ctx, q, f); err != nil || len(rows) != 1 || rows[0].Act != "a2" {
		t.Fatalf("one item = %#v, %v", rows, err)
	}
}
