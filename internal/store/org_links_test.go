package store

import (
	"context"
	"errors"
	"testing"
)

func TestOrgLinks(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO organizations(id, created, private_key, external_sharing, public_links) VALUES('o1',0,'k',1,0), ('o2',0,'',0,1)`,
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, tenant_id, guest_of) VALUES
			('u1','u1','','','',0,0,'o1',''), ('u2','u2','','','',0,0,'o2',''), ('g2','g2','','','',0,0,'o2','o9')`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified, tenant_id) VALUES('v1','u1','s1',1,0,0,'o1')`,
		`INSERT INTO shares(id, volume_id, type, link_id, creator, address_id, address_key_id, key, passphrase, passphrase_sig, created) VALUES
			('s1','v1',1,'l','c','a','k','k','p','p',0)`,
		`INSERT INTO members(id, share_id, user_id, address_id, email, inviter_email, permissions, key_packet, key_packet_sig, session_key_sig, created) VALUES
			('m1','s1','u2','a','u2@x','i',4,'k','k','s',0), ('m2','s1','g2','a','g2@x','i',4,'k','k','s',0)`,
		`INSERT INTO invitations(id, share_id, inviter_email, invitee_email, invitee_user_id, invitee_address_id, permissions, key_packet, key_packet_sig, created) VALUES
			('i1','s1','i','u2@x','u2','a',4,'k','k',0), ('i2','s1','i','g2@x','g2','a',4,'k','k',0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if tn, err := TenantOf(ctx, q, "u2"); err != nil || tn != "o2" {
		t.Fatalf("tenant: %q %v", tn, err)
	}
	if ok, err := IsRealOrg(ctx, q, "o1"); err != nil || !ok {
		t.Fatalf("o1 real: %v %v", ok, err)
	}
	if ok, err := IsRealOrg(ctx, q, "o2"); err != nil || ok {
		t.Fatalf("o2 not real: %v %v", ok, err)
	}
	if p, err := ExternalSharing(ctx, q, "o1"); err != nil || p != 1 {
		t.Fatalf("sharing: %d %v", p, err)
	}
	if _, err := ExternalSharing(ctx, q, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing sharing: %v", err)
	}
	if on, err := PublicLinks(ctx, q, "o2"); err != nil || !on {
		t.Fatalf("links: %v %v", on, err)
	}
	if _, err := PublicLinks(ctx, q, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing links: %v", err)
	}

	// A request, accepted by code.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := AddOrgLinkRequest(cctx, q, "L1", "o1", "h", 0, 10, 100); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := PendingOrgLinkByCode(ctx, q, "h", 0, 100); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired code: %v", err)
	}
	id, from, created, err := PendingOrgLinkByCode(ctx, q, "h", 0, 50)
	if err != nil || id != "L1" || from != "o1" || created != 10 {
		t.Fatalf("by code: %s %s %d %v", id, from, created, err)
	}
	if ok, _ := OrgsLinked(ctx, q, "o1", "o2", 1); ok {
		t.Fatal("linked before accept")
	}
	if err := AcceptOrgLink(cctx, q, "L1", "o2", 0, 1, 60); err != nil {
		t.Fatal(err)
	}
	// A second accept of the same link, as one racing the first would be,
	// changes nothing.
	if err := AcceptOrgLink(ctx, q, "L1", "o3", 0, 1, 70); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second accept: %v", err)
	}
	if ok, err := OrgsLinked(ctx, q, "o2", "o1", 1); err != nil || !ok {
		t.Fatalf("linked: %v %v", ok, err)
	}
	if _, _, _, err := PendingOrgLinkByCode(ctx, q, "h", 0, 50); !errors.Is(err, ErrNotFound) {
		t.Fatalf("code used twice: %v", err)
	}
	links, err := OrgLinks(ctx, q, "o2", 1, 1000)
	if err != nil || len(links) != 1 || links[0].A != "o1" || links[0].B != "o2" || links[0].Accepted != 60 {
		t.Fatalf("links: %+v %v", links, err)
	}
	if _, _, _, err := OrgLinkOf(ctx, q, "L1", "o3"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("someone else's link: %v", err)
	}
	if a, b, state, err := OrgLinkOf(ctx, q, "L1", "o1"); err != nil || a != "o1" || b != "o2" || state != 1 {
		t.Fatalf("link of: %s %s %d %v", a, b, state, err)
	}

	// Access across the link: not guests.
	ms, err := MembersAcross(ctx, q, "o1", "o2")
	if err != nil || len(ms) != 1 || ms[0].ID != "m1" || ms[0].UserID != "u2" {
		t.Fatalf("members across: %+v %v", ms, err)
	}
	if err := DeleteShareMember(cctx, q, "m1"); err != nil {
		t.Fatal(err)
	}
	inv, err := InviteesAcross(ctx, q, "o1", "o2")
	if err != nil || len(inv) != 1 || inv[0] != "u2" {
		t.Fatalf("invitees: %v %v", inv, err)
	}
	if n, err := DeleteShareInvitationsAcross(cctx, q, "o1", "o2"); err != nil || n != 1 {
		t.Fatalf("delete invitations: %d %v", n, err)
	}
	var left int
	if err := q.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM members) + (SELECT COUNT(*) FROM invitations)`).Scan(&left); err != nil || left != 2 {
		t.Fatalf("guest rows kept: %d %v", left, err)
	}
	if err := DeleteOrgLink(cctx, q, "L1"); err != nil {
		t.Fatal(err)
	}
	if err := SetExternalSharing(cctx, q, "o1", 2); err != nil {
		t.Fatal(err)
	}
	if err := SetPublicLinks(cctx, q, "o1", 1); err != nil {
		t.Fatal(err)
	}
	if p, _ := ExternalSharing(ctx, q, "o1"); p != 2 {
		t.Fatalf("sharing now %d", p)
	}
}

func TestOrgLinksOneActivePerPair(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	if _, err := q.ExecContext(ctx, `INSERT INTO org_links(id,org_a,org_b,code_hash,state,created,expires) VALUES('L1','o1','o2',NULL,2,0,0), ('L2','o2','','h2',1,0,0)`); err != nil {
		t.Fatal(err)
	}
	// Another active link between the same two, either way round, is refused.
	_, err := q.ExecContext(ctx, `INSERT INTO org_links(id,org_a,org_b,state,created,expires) VALUES('L3','o2','o1',2,0,0)`)
	if !IsUniqueViolation(err) {
		t.Fatalf("second active link: %v", err)
	}
	if err := AcceptOrgLink(ctx, q, "L2", "o1", 1, 2, 5); !IsUniqueViolation(err) {
		t.Fatalf("accepting a second link: %v", err)
	}
}
