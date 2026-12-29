package store

import (
	"context"
	"testing"
)

func TestOutsideAccess(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO organizations(id, created) VALUES('o1',0), ('o2',0)`,
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, tenant_id, guest_of) VALUES
			('a1','a1','','','',0,0,'o1',''), ('x','x','','','',0,0,'o2',''), ('g','g','','','',0,0,'o1','o1')`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified) VALUES('v1','a1','s1',1,0,0), ('v2','x','s2',1,0,0)`,
		`INSERT INTO shares(id, volume_id, type, link_id, creator, address_id, address_key_id, key, passphrase, passphrase_sig, created) VALUES
			('s1','v1',1,'l1','c@x','a','k','k','p','p',1), ('s2','v2',1,'l2','c@x','a','k','k','p','p',2)`,
		`INSERT INTO members(id, share_id, user_id, address_id, email, inviter_email, permissions, key_packet, key_packet_sig, session_key_sig, created) VALUES
			('mx','s1','x','a','x@x','i',6,'k','k','s',1), ('ma','s1','a1','a','a1@x','i',22,'k','k','s',2),
			('mg','s1','g','a','g@x','i',4,'k','k','s',3), ('in','s2','a1','a','a1@x','i',6,'k','k','s',4)`,
		`INSERT INTO invitations(id, share_id, inviter_email, invitee_email, invitee_user_id, invitee_address_id, permissions, key_packet, key_packet_sig, created) VALUES
			('ix','s1','i','x@x','x','a',4,'k','k',0)`,
		`INSERT INTO external_invitations(id, share_id, inviter_email, invitee_email, permissions, signature, created) VALUES
			('ex','s1','i','e@x',4,'s',0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	ids := func(ms []OutsideMember) (out []string) {
		for _, m := range ms {
			out = append(out, m.ID)
		}
		return out
	}
	// Nobody outside: the outsider, the guest and o1's member on o2's share.
	ms, inv, ext, err := OutsideAccess(ctx, q, "o1", 2, 2)
	if err != nil || len(ms) != 3 || len(inv) != 1 || inv[0] != "ix" || len(ext) != 1 || ext[0] != "ex" {
		t.Fatalf("nobody outside: %v %v %v %v", ids(ms), inv, ext, err)
	}
	for _, m := range ms {
		if m.ID == "ma" {
			t.Fatal("the organization's own member on its own share is not outside access")
		}
		if m.ID == "in" && (m.ShareID != "s2" || m.UserID != "a1" || m.Email != "a1@x") {
			t.Fatalf("member row: %+v", m)
		}
	}
	// Linked organizations only, with o2 linked: only the guest and the email invitation.
	if _, err := q.ExecContext(ctx, `INSERT INTO org_links(id,org_a,org_b,state,created,expires) VALUES('L','o2','o1',2,0,0)`); err != nil {
		t.Fatal(err)
	}
	ms, inv, ext, err = OutsideAccess(ctx, q, "o1", 1, 2)
	if err != nil || len(ms) != 1 || ms[0].ID != "mg" || len(inv) != 0 || len(ext) != 1 {
		t.Fatalf("linked only: %v %v %v %v", ids(ms), inv, ext, err)
	}
	// Anyone: nothing.
	if ms, inv, ext, err = OutsideAccess(ctx, q, "o1", 0, 2); err != nil || len(ms)+len(inv)+len(ext) != 0 {
		t.Fatalf("anyone: %v %v %v %v", ids(ms), inv, ext, err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := DeleteInvitationByID(cctx, q, "ix"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteExternalInvitationByID(cctx, q, "ex"); err != nil {
		t.Fatal(err)
	}
	if _, inv, ext, err = OutsideAccess(ctx, q, "o1", 2, 2); err != nil || len(inv)+len(ext) != 0 {
		t.Fatalf("after deletes: %v %v %v", inv, ext, err)
	}
}
