package store

import (
	"context"
	"errors"
	"testing"
)

func TestDriveEvents(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','alice','','','',0,0)`,
		`INSERT INTO volumes(id, user_id, state, share_id, created, modified) VALUES('v1','u1',1,'s1',0,0), ('v0','u1',2,'s0',0,0)`,
		`INSERT INTO links(id, volume_id, parent_id, type, state, name, node_key, node_passphrase, node_passphrase_sig, created, modified) VALUES
			('root','v1',NULL,1,1,'n','k','p','s',0,0), ('f','v1','root',1,1,'n','k','p','s',0,0), ('x','v1','f',2,1,'n','k','p','s',0,0)`,
		`INSERT INTO shares(id, volume_id, type, link_id, creator, address_id, address_key_id, key, passphrase, passphrase_sig, created, passphrase_key_packet) VALUES
			('s1','v1',1,'root','a@x','a1','k','key','pass','sig',0,NULL), ('s2','v1',2,'f','a@x','a1','k','key','pass','sig',0,'pkp'),
			('s0','v0',1,'root','a@x','a1','k','key','pass','sig',0,NULL)`,
		`INSERT INTO share_urls(id, share_id, token, creator_email, permissions, flags, url_password_salt, share_password_salt, srp_verifier,
			srp_modulus_id, share_passphrase_key_packet, password, created) VALUES('url1','s2','t','a@x',4,0,'','','','','','',0)`,
		`INSERT INTO revisions(id, link_id, volume_id, state, created, size) VALUES('r1','x','v1',1,0,10), ('r2','x','v1',2,0,5), ('r3','x','v1',0,0,99)`,
		`INSERT INTO events(volume_id, type, link_id, parent_id, trashed, created) VALUES('v1',1,'f','root',0,1), ('v1',2,'x','f',1,2)`,
		`INSERT INTO external_invitations(id, share_id, inviter_email, invitee_email, permissions, signature, created) VALUES('e1','s2','a@x','z@y',4,'',0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	if v, o, err := ActiveShareVolume(ctx, q, "s2"); err != nil || v != "v1" || o != "u1" {
		t.Fatalf("share volume: %q %q %v", v, o, err)
	}
	if _, _, err := ActiveShareVolume(ctx, q, "s0"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("inactive volume: %v", err)
	}
	if id, err := LinkShare(ctx, q, "v1", "root"); err != nil || id != "s1" {
		t.Fatalf("link share: %q %v", id, err)
	}
	if _, err := LinkShare(ctx, q, "v1", "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no share: %v", err)
	}
	if p, n, err := ShareRootKeyPackets(ctx, q, "s2"); err != nil || p != "pkp" || n != "" {
		t.Fatalf("key packets: %q %q %v", p, n, err)
	}
	if p, n, err := ShareRootKeyPackets(ctx, q, "s9"); err != nil || p != "" || n != "" {
		t.Fatalf("no share's key packets: %q %q %v", p, n, err)
	}
	if id, err := ShareURLOf(ctx, q, "s2"); err != nil || id != "url1" {
		t.Fatalf("url: %q %v", id, err)
	}
	if _, err := ShareURLOf(ctx, q, "s1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no url: %v", err)
	}
	if n, err := FileStoredSize(ctx, q, "x"); err != nil || n != 15 {
		t.Fatalf("size: %d %v", n, err)
	}
	evs, err := VolumeEventsAfter(ctx, q, "v1", 0, 10)
	if err != nil || len(evs) != 2 || !evs[0].Shared || evs[1].Shared || !evs[1].Trashed || evs[1].ParentID.String != "f" {
		t.Fatalf("events: %+v %v", evs, err)
	}
	if evs2, _ := VolumeEventsAfter(ctx, q, "v1", evs[0].ID, 10); len(evs2) != 1 {
		t.Fatalf("after: %+v", evs2)
	}
	if inv, err := VolumeExternalInvites(ctx, q, "v1"); err != nil || len(inv) != 1 || inv[0].LinkID != "f" || inv[0].Tenant != "u1" {
		t.Fatalf("invites: %+v %v", inv, err)
	}
	if u, err := VolumeUser(ctx, q, "v1"); err != nil || u != "u1" {
		t.Fatalf("user: %q %v", u, err)
	}
	if _, err := VolumeUser(ctx, q, "v9"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no volume: %v", err)
	}
	if c, err := VolumeCreator(ctx, q, "v1"); err != nil || c != "a@x" {
		t.Fatalf("creator: %q %v", c, err)
	}
}
