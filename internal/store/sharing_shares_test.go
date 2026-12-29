package store

import (
	"context"
	"errors"
	"testing"
)

func TestSharingShares(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO organizations(id, created) VALUES('o1',0)`,
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, tenant_id) VALUES
			('own','own','','','',0,0,'o1'), ('ed','ed','','','',0,0,'o1')`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified) VALUES('v1','own','root',1,0,0)`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified, org_id, name) VALUES('vd','own','dr',1,0,0,'o1','Team')`,
		`INSERT INTO links(id, volume_id, type, state, name, node_key, node_passphrase, node_passphrase_sig, created, modified) VALUES
			('l0','v1',1,1,'n','k','p','s',0,0), ('ld','vd',1,1,'n','k','p','s',0,0), ('l1','v1',2,1,'n','k','p','s',0,0), ('l2','v1',1,2,'n','k','p','s',0,0)`,
		`INSERT INTO shares(id, volume_id, type, link_id, creator, address_id, address_key_id, key, passphrase, passphrase_sig, created, editors_can_share) VALUES
			('root','v1',1,'l0','c@x','a','k','k','p','p',0,0), ('dr','vd',1,'ld','c@x','a','k','k','p','p',0,0), ('s2','v1',2,'l2','c@x','a','k','k','p','p',2,0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := AddLinkShare(cctx, q, NewLinkShare{ID: "s1", VolumeID: "v1", Type: 2, LinkID: "l1", Creator: "c@x", AddressID: "a", AddressKeyID: "k",
		Key: "K", Passphrase: "P", PassphraseSig: "S", Created: 1, PassphraseKeyPacket: "pkp", NameKeyPacket: "nkp"}); err != nil {
		t.Fatal(err)
	}
	if id, err := LinkShareOf(ctx, q, "v1", "l1", 2); err != nil || id != "s1" {
		t.Fatalf("link share: %q %v", id, err)
	}
	if id, err := LinkShareOf(ctx, q, "v1", "l1", 1); err != nil || id != "" {
		t.Fatalf("no share of that type: %q %v", id, err)
	}
	if ss, err := ActiveLinkShares(ctx, q, "v1", 2); err != nil || len(ss) != 1 || ss[0].ID != "s1" || ss[0].LinkID != "l1" {
		t.Fatalf("active shares (s2's link is trashed): %+v %v", ss, err)
	}
	if r, err := GetManagedShare(ctx, q, "s1", 2); err != nil || r.OwnerID != "own" || r.LinkType != 2 || r.LinkID != "l1" {
		t.Fatalf("managed: %+v %v", r, err)
	}
	if r, err := GetManagedShare(ctx, q, "dr", 2); err != nil || r.VolumeID != "vd" || r.LinkID != "ld" {
		t.Fatalf("a shared drive's main share has members: %+v %v", r, err)
	}
	if _, err := GetManagedShare(ctx, q, "root", 2); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a personal volume's main share has no members: %v", err)
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO members(id, share_id, user_id, address_id, email, inviter_email, permissions, key_packet, key_packet_sig, session_key_sig, created) VALUES
		('m1','s1','ed','a','ed@x','c@x',6,'kp','kps','sks',3)`); err != nil {
		t.Fatal(err)
	}
	if m, err := GetShareMembership(ctx, q, "s1", "ed"); err != nil || m.ID != "m1" || m.Permissions != 6 || m.KeyPacket != "kp" || m.Created != 3 {
		t.Fatalf("membership: %+v %v", m, err)
	}
	if err := SetEditorsCanShare(cctx, q, "s1", true); err != nil {
		t.Fatal(err)
	}
	if m, err := GetShareMembership(ctx, q, "s1", "ed"); err != nil || m.Permissions != 22 {
		t.Fatalf("editor manages access: %+v %v", m, err)
	}
	if p, err := StoredMemberPerms(ctx, q, "s1", "ed"); err != nil || p != 6 {
		t.Fatalf("stored role: %d %v", p, err)
	}
	if _, err := GetShareMembership(ctx, q, "s1", "own"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("not a member: %v", err)
	}
	if u, p, err := MemberOfShare(ctx, q, "m1", "s1"); err != nil || u != "ed" || p != 6 {
		t.Fatalf("member: %s %d %v", u, p, err)
	}
	if _, _, err := MemberOfShare(ctx, q, "m1", "s2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("member of another share: %v", err)
	}
	for _, s := range []string{
		`INSERT INTO invitations(id, share_id, inviter_email, invitee_email, invitee_user_id, invitee_address_id, permissions, key_packet, key_packet_sig, created) VALUES('i1','s1','c@x','z@x','z','a',4,'k','k',0)`,
		`INSERT INTO external_invitations(id, share_id, inviter_email, invitee_email, permissions, signature, created) VALUES('e1','s1','c@x','e@x',4,'s',0)`,
		`INSERT INTO share_urls(id, share_id, token, creator_email, permissions, flags, url_password_salt, share_password_salt, srp_verifier, srp_modulus_id, share_passphrase_key_packet, password, created)
			VALUES('u1','s1','t','c@x',4,0,'','','','','','',0)`,
		`INSERT INTO share_url_emails(share_url_id, email, created) VALUES('u1','e@x',0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if n, err := ShareAccessCount(ctx, q, "s1"); err != nil || n != 4 {
		t.Fatalf("access count: %d %v", n, err)
	}
	if err := DeleteLinkShares(cctx, q, "v1", "l1"); err != nil {
		t.Fatal(err)
	}
	for _, tbl := range []string{"shares WHERE id='s1'", "members", "invitations", "external_invitations", "share_urls", "share_url_emails"} {
		var n int
		if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+tbl).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%s left: %d %v", tbl, n, err)
		}
	}
	if id, err := LinkShareOf(ctx, q, "v1", "l0", 1); err != nil || id != "root" {
		t.Fatalf("the main share stays: %q %v", id, err)
	}
}
