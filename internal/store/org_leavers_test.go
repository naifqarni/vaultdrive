package store

import (
	"context"
	"errors"
	"testing"
)

func TestOrgLeavers(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	const owner, pending = 64, 0
	for _, s := range []string{
		// o1 has the leaver u1, an admin u2 and a colleague u3; x is outside.
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES
			('u1','u1','','','',0,0), ('u2','u2','','','',0,0), ('u3','u3','','','',0,0), ('x','x','','','',0,0)`,
		`INSERT INTO organizations(id, created) VALUES('o1',0)`,
		`INSERT INTO org_members(id, org_id, user_id, role, private, created) VALUES('om1','o1','u1',2,0,0), ('om2','o1','u2',2,0,0), ('om3','o1','u3',1,0,0)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a1','u1','U1@x',0), ('a2','u2','u2@x',0), ('a3','u3','u3@x',0), ('ax','x','x@x',0)`,
		`INSERT INTO address_keys(id, address_id, private_key, public_key, token, signature, is_primary, key_version) VALUES
			('k2old','a2','','','','',1,1), ('k2','a2','','','','',1,2)`,
		// d1 is a shared drive u1 holds; cv is u3's own volume; xv is outside.
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified, org_id) VALUES('d1','u1','sd1',1,1,0,'o1'), ('d2','u1','sd2',1,2,0,'o1')`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified) VALUES('cv','u3','scv',1,1,0), ('xv','x','sxv',1,1,0), ('own','u1','sown',1,1,0)`,
		`INSERT INTO shares(id, volume_id, type, link_id, creator, address_id, address_key_id, key, passphrase, passphrase_sig, created) VALUES
			('sd1','d1',1,'r1','U1@x','a1','k1','k','pass1','s',0), ('sd1b','d1',2,'f1','U1@x','a1','k1','k','p','s',0),
			('sd2','d2',1,'r2','U1@x','a1','k1','k','p','s',0),
			('scv','cv',2,'c1','u3@x','a3','k3','k','p','s',0), ('sxv','xv',2,'x1','x@x','ax','kx','k','p','s',0),
			('sown','own',1,'o1','U1@x','a1','k1','k','p','s',0)`,
		`INSERT INTO members(id, share_id, user_id, address_id, email, inviter_email, permissions, key_packet, key_packet_sig, session_key_sig, created) VALUES
			('m2','sd1','u2','a2','u2@x','U1@x',22,'kp2','','',5),
			('m2b','sd1b','u2','a2','u2@x','U1@x',4,'','','',6),
			('m3','sd1','u3','a3','u3@x','U1@x',22,'','','',1),
			('mc','scv','u1','a1','U1@x','u3@x',4,'','','',7),
			('mx','sxv','u1','a1','U1@x','x@x',4,'','','',8)`,
		`INSERT INTO invitations(id, share_id, inviter_email, invitee_email, invitee_user_id, invitee_address_id, permissions, key_packet, key_packet_sig, created) VALUES
			('i1','scv','u3@x','U1@x','u1','a1',4,'','',0), ('i2','sxv','x@x','U1@x','u1','a1',4,'','',0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	held, err := HeldOrgVolumes(ctx, q, "o1", "u1")
	if err != nil || len(held) != 2 || held[0].ID != "d1" || held[0].ShareID != "sd1" {
		t.Fatalf("held: %+v %v", held, err)
	}
	h, err := VolumeHeir(ctx, q, "o1", 2, "sd1", "u1")
	if err != nil || h.UserID != "u2" || h.MemberID != "m2" || h.KeyID != "k2" || h.KeyPacket != "kp2" {
		t.Fatalf("heir: %+v %v", h, err)
	}
	if _, err := VolumeHeir(ctx, q, "o1", 2, "sd2", "u1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no heir: %v", err)
	}
	if p, err := SharePassphrase(ctx, q, "sd1"); err != nil || p != "pass1" {
		t.Fatalf("passphrase: %q %v", p, err)
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if err := HandOverVolume(gone, q, held[0], h, "pass2", 9); err != nil {
		t.Fatalf("hand over after cancel: %v", err)
	}
	if v, _ := GetOrgVolume(ctx, q, "d1", "o1"); v.Holder != "u2" {
		t.Fatalf("new holder: %+v", v)
	}
	if _, err := MemberPermissions(ctx, q, "sd1", "u2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the heir's membership goes: %v", err)
	}
	if _, err := MemberPermissions(ctx, q, "sd1b", "u2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the heir's other memberships of the drive go: %v", err)
	}
	if _, err := MemberPermissions(ctx, q, "sd1", "u3"); err != nil {
		t.Fatalf("other members stay: %v", err)
	}
	if p, _ := SharePassphrase(ctx, q, "sd1"); p != "pass2" {
		t.Fatalf("passphrase: %q", p)
	}
	ms, err := LeaverMemberships(ctx, q, "o1", "u1")
	if err != nil || len(ms) != 1 || ms[0].ID != "mc" || ms[0].Email != "U1@x" {
		t.Fatalf("memberships staying with o1: %+v %v", ms, err)
	}
	if err := DeleteMember(ctx, q, "mc"); err != nil {
		t.Fatal(err)
	}
	if n, err := DeleteLeaverInvitations(ctx, q, "o1", "u1"); err != nil || n != 1 {
		t.Fatalf("invitations: %d %v", n, err)
	}
	if _, err := MemberPermissions(ctx, q, "sxv", "u1"); err != nil {
		t.Fatalf("a share outside the organization stays: %v", err)
	}
	for _, s := range []string{
		`INSERT INTO share_urls(id, share_id, token, creator_email, permissions, flags, url_password_salt, share_password_salt, srp_verifier,
			srp_modulus_id, share_passphrase_key_packet, password, created) VALUES
			('l1','scv','t1','u1@X',4,0,'','','','','','',1), ('l2','sxv','t2','U1@x',4,0,'','','','','','',2),
			('l3','scv','t3','u3@x',4,0,'','','','','','',3), ('l4','sown','t4','u3@x',4,0,'','','','','','',4)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	links, err := LeaverPublicLinks(ctx, q, "o1", "u1")
	if err != nil || len(links) != 1 || links[0].ID != "l1" || links[0].VolumeID != "cv" || links[0].LinkID != "c1" {
		t.Fatalf("leaver's links: %+v %v", links, err)
	}
	if own, err := OwnVolumePublicLinks(ctx, q, "u1"); err != nil || len(own) != 1 || own[0].ID != "l4" {
		t.Fatalf("own volume links: %+v %v", own, err)
	}
	// Calendars: u3 owns cal3 and shared it with u1; x owns calx.
	for _, s := range []string{
		`INSERT INTO calendars(id, owner_user_id, created) VALUES('cal3','u3',0), ('calx','x',0), ('cal1','u1',0)`,
		`INSERT INTO calendar_members(id, calendar_id, user_id, address_id, email, permissions, created) VALUES
			('c3o','cal3','u3','a3','u3@x',64,0), ('c3m','cal3','u1','a1','U1@x',4,1),
			('cxo','calx','x','ax','x@x',64,0), ('cxm','calx','u1','a1','U1@x',4,2)`,
		`INSERT INTO calendar_invitations(id, calendar_id, inviter_member_id, inviter_address_id, inviter_email, invitee_email, invitee_user_id,
			invitee_address_id, permissions, passphrase_id, passphrase, create_time, expiration_time) VALUES
			('ci3','cal3','c3o','a3','u3@x','U1@x','u1','a1',4,'','',0,0), ('cix','calx','cxo','ax','x@x','U1@x','u1','a1',4,'','',0,0)`,
		`INSERT INTO calendar_shared_events(shared_event_id, organizer_event_id, organizer_calendar_id) VALUES('se3','e3','cal3'), ('sex','ex','calx')`,
		`INSERT INTO calendar_held_invites(id, shared_event_id, invitee_user_id, invitee_address_id, sender_user_id, address_key_packet, created, expires) VALUES
			('h3','se3','u1','a1','u3','',0,0), ('hx','sex','u1','a1','x','',0,0)`,
		`INSERT INTO calendar_urls(id, calendar_id, access_level, cache_key_salt, cache_key_hash, encrypted_cache_key, create_time) VALUES
			('cu1','cal1',0,'','','',1), ('cu3','cal3',0,'','','',2)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	cm, err := ColleagueCalendarMemberships(ctx, q, "o1", "u1", owner)
	if err != nil || len(cm) != 1 || cm[0].ID != "c3m" {
		t.Fatalf("colleagues' calendars: %+v %v", cm, err)
	}
	if err := WithdrawColleagueCalendarInvites(ctx, q, "o1", "u1", owner, pending); err != nil {
		t.Fatal(err)
	}
	var invites, heldInvites []string
	if invites, err = strings1(ctx, q, `SELECT id FROM calendar_invitations ORDER BY id`); err != nil || len(invites) != 1 || invites[0] != "cix" {
		t.Fatalf("invitations left: %v %v", invites, err)
	}
	if heldInvites, err = strings1(ctx, q, `SELECT id FROM calendar_held_invites ORDER BY id`); err != nil || len(heldInvites) != 1 || heldInvites[0] != "hx" {
		t.Fatalf("held invitations left: %v %v", heldInvites, err)
	}
	if all, err := UserCalendarMemberships(ctx, q, "u1"); err != nil || len(all) != 2 {
		t.Fatalf("all memberships: %+v %v", all, err)
	}
	if err := DeleteUserCalendarInvites(ctx, q, "u1"); err != nil {
		t.Fatal(err)
	}
	if left, _ := strings1(ctx, q, `SELECT id FROM calendar_invitations UNION ALL SELECT id FROM calendar_held_invites`); len(left) != 0 {
		t.Fatalf("all invitations go: %v", left)
	}
	if urls, err := OwnedCalendarURLs(ctx, q, "u1"); err != nil || len(urls) != 1 || urls[0].ID != "cu1" {
		t.Fatalf("owned calendar links: %+v %v", urls, err)
	}
}
