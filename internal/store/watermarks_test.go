package store

import (
	"context"
	"errors"
	"testing"
)

func TestWatermarks(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0)`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified) VALUES('v1','u1','s0',1,0,0)`,
		`INSERT INTO links(id, volume_id, parent_id, type, state, name, node_key, node_passphrase, node_passphrase_sig, created, modified)
			VALUES('root','v1',NULL,1,1,'r','k','p','s',1,1)`,
		`INSERT INTO shares(id, volume_id, link_id, type, creator, address_id, address_key_id, key, passphrase, passphrase_sig, created)
			VALUES('s0','v1','root',1,'a@x','a1','k1','k','p','s',0), ('s1','v1','root',2,'a@x','a1','k1','k','p','s',1)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if _, _, err := WatermarkPolicy(ctx, q, "org", "o1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no policy: %v", err)
	}
	if _, _, _, err := ShareWatermarkOnLink(ctx, q, "v1", "root"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no share policy: %v", err)
	}
	if _, _, _, err := Viewer(ctx, q, "nobody"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no viewer: %v", err)
	}
	if _, _, err := VolumeTenantOwner(ctx, q, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no volume: %v", err)
	}
	if tenant, owner, err := VolumeTenantOwner(ctx, q, "v1"); err != nil || owner != "u1" {
		t.Fatalf("volume = %q %q, %v", tenant, owner, err)
	}
	if id, err := SettingsShareOfLink(ctx, q, "v1", "root", 2); err != nil || id != "s1" {
		t.Fatalf("settings share = %q, %v", id, err)
	}

	// Writes go through even when the request has ended.
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if err := SetWatermarkPolicy(gone, q, "share", "s1", "custom", `{"a":1}`, 5, "u1"); err != nil {
		t.Fatal(err)
	}
	if err := SetWatermarkPolicy(gone, q, "share", "s1", "off", `{}`, 6, "u1"); err != nil {
		t.Fatal(err)
	}
	if err := SetWatermarkPolicy(gone, q, "share", "s0", "custom", `{}`, 6, "u1"); err != nil {
		t.Fatal(err)
	}
	if mode, data, err := WatermarkPolicy(ctx, q, "share", "s1"); err != nil || mode != "off" || data != "{}" {
		t.Fatalf("replaced = %q %q, %v", mode, data, err)
	}
	if id, mode, _, err := ShareWatermarkOnLink(ctx, q, "v1", "root"); err != nil || id != "s0" || mode != "custom" {
		t.Fatalf("first share policy = %q %q, %v", id, mode, err)
	}
	if err := DeleteShareWatermarks(gone, q, "v1", "root"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := WatermarkPolicy(ctx, q, "share", "s1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("standard share policy kept: %v", err)
	}
	if _, _, err := WatermarkPolicy(ctx, q, "share", "s0"); err != nil {
		t.Fatalf("root share policy gone: %v", err)
	}
	if err := DeleteWatermarkPolicy(gone, q, "share", "s0"); err != nil {
		t.Fatal(err)
	}
	if n, err := RecentAccessEvents(ctx, q, "t", 0, "u1", "a", "x", "ip"); err != nil || n != 0 {
		t.Fatalf("events = %d, %v", n, err)
	}
}
