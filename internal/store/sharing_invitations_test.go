package store

import (
	"context"
	"errors"
	"testing"
)

func TestSharingInvitations(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES
			('own','own','','','',0,0), ('inv','inv','','','',0,0)`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified) VALUES('v1','own','root',1,0,0)`,
		`INSERT INTO links(id, volume_id, parent_id, type, state, name, node_key, node_passphrase, node_passphrase_sig, created, modified, mime) VALUES
			('l0','v1',NULL,1,1,'n','k','p','s',0,0,NULL), ('l1','v1','l0',2,1,'file','k','p','s',0,0,'text/plain'), ('l2','v1','l0',1,2,'n','k','p','s',0,0,NULL)`,
		`INSERT INTO shares(id, volume_id, type, link_id, creator, address_id, address_key_id, key, passphrase, passphrase_sig, created, name_key_packet) VALUES
			('root','v1',1,'l0','c@x','a','k','k','p','p',0,NULL), ('s1','v1',2,'l1','c@x','a','k','SK','PP','p',1,'nkp'), ('s2','v1',2,'l2','c@x','a','k','k','p','p',2,NULL)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	for i, id := range []string{"i1", "i2"} {
		share := []string{"s1", "s2"}[i]
		if err := AddShareInvitation(cctx, q, NewShareInvitation{ID: id, ShareID: share, InviterEmail: "c@x", InviteeEmail: "inv@x",
			InviteeUserID: "inv", InviteeAddressID: "ia", Permissions: 4, KeyPacket: "kp", KeyPacketSig: "kps", Created: int64(10 + i)}); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := ShareAccessOf(ctx, q, "s1", "inv"); err != nil || n != 1 {
		t.Fatalf("access of: %d %v", n, err)
	}
	if is, err := ShareInvitations(ctx, q, "s1"); err != nil || len(is) != 1 || is[0].ID != "i1" || is[0].KeyPacket != "kp" || is[0].Created != 10 {
		t.Fatalf("invitations: %+v %v", is, err)
	}
	if p, err := ShareInvitationPerms(ctx, q, "i1", "s1"); err != nil || p != 4 {
		t.Fatalf("perms: %d %v", p, err)
	}
	if _, err := ShareInvitationPerms(ctx, q, "i1", "s2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other share: %v", err)
	}
	if err := SetShareInvitationPerms(cctx, q, "i1", "s1", 6); err != nil {
		t.Fatal(err)
	}
	if err := SetShareInvitationPerms(cctx, q, "i1", "s2", 6); !errors.Is(err, ErrNotFound) {
		t.Fatalf("set on other share: %v", err)
	}
	if u, err := ShareInvitee(ctx, q, "i1", "s1"); err != nil || u != "inv" {
		t.Fatalf("invitee: %q %v", u, err)
	}
	if ps, err := InvitationsFor(ctx, q, "inv"); err != nil || len(ps) != 2 || ps[0].ID != "i1" || ps[0].VolumeID != "v1" || ps[0].LinkType != 2 {
		t.Fatalf("pending: %+v %v", ps, err)
	}
	if ps, err := InvitationsOnLink(ctx, q, "inv", "v1", "l1"); err != nil || len(ps) != 1 || ps[0].ShareID != "s1" {
		t.Fatalf("on link: %+v %v", ps, err)
	}
	d, err := GetInvitationDetail(ctx, q, "i1", "inv")
	if err != nil || d.Permissions != 6 || d.ShareKey != "SK" || d.Passphrase != "PP" || d.NameKeyPacket.String != "nkp" || d.MIME.String != "text/plain" || d.Name != "file" {
		t.Fatalf("detail: %+v %v", d, err)
	}
	if _, err := GetInvitationDetail(ctx, q, "i1", "own"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("someone else's invitation: %v", err)
	}
	a, err := GetInvitationToAccept(ctx, q, "i1", "inv")
	if err != nil || a.ShareID != "s1" || a.InviteeAddressID != "ia" || a.Permissions != 6 {
		t.Fatalf("to accept: %+v %v", a, err)
	}
	if err := AddShareMember(cctx, q, NewShareMember{ID: "m1", ShareID: "s1", UserID: "inv", AddressID: "ia", Email: "inv@x", InviterEmail: "c@x",
		Permissions: a.Permissions, KeyPacket: "kp", KeyPacketSig: "kps", SessionKeySig: "sks", Created: 20}); err != nil {
		t.Fatal(err)
	}
	if err := DeleteInvitationByID(cctx, q, "i1"); err != nil {
		t.Fatal(err)
	}
	if ms, err := ShareMemberList(ctx, q, "s1"); err != nil || len(ms) != 1 || ms[0].SessionKeySig != "sks" || ms[0].Permissions != 6 {
		t.Fatalf("members: %+v %v", ms, err)
	}
	if ws, err := SharedWith(ctx, q, "inv"); err != nil || len(ws) != 1 || ws[0].ShareID != "s1" || ws[0].LinkType != 2 {
		t.Fatalf("shared with: %+v %v", ws, err)
	}
	if id, err := MemberShareOnLink(ctx, q, "l1", "inv"); err != nil || id != "s1" {
		t.Fatalf("member share: %q %v", id, err)
	}
	if s, r, err := VolumeRootShare(ctx, q, "v1"); err != nil || s != "root" || r != "l0" {
		t.Fatalf("root share: %s %s %v", s, r, err)
	}
	if e, err := ShareMemberEmail(ctx, q, "m1", "s1"); err != nil || e != "inv@x" {
		t.Fatalf("email: %q %v", e, err)
	}
	if e, err := ShareMemberEmail(ctx, q, "m1", "s2"); err != nil || e != "" {
		t.Fatalf("no such member: %q %v", e, err)
	}
	if err := DeleteInvitationOf(cctx, q, "i2", "own"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("not the invitee: %v", err)
	}
	if err := DeleteInvitationOf(cctx, q, "i2", "inv"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteShareExternalInvitation(cctx, q, "none", "s1"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteShareInvitation(cctx, q, "none", "s1"); err != nil {
		t.Fatal(err)
	}
	if err := RemoveShareMember(cctx, q, "m1", "s2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("remove from other share: %v", err)
	}
	if err := RemoveShareMember(cctx, q, "m1", "s1"); err != nil {
		t.Fatal(err)
	}
}
