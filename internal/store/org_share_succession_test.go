package store

import (
	"context"
	"errors"
	"testing"
)

func TestOrgShareSuccession(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO organizations(id, created) VALUES('o1',0)`,
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, tenant_id, suspended, closed_org) VALUES
			('h1','h1','','','',0,0,'o1',1,''), ('d1','deleted-d1','','','',0,0,'d1',0,'o1'), ('a1','a1','','','',0,0,'o1',0,'')`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('x2','h1','second@x',2), ('x1','h1','first@x',1)`,
		`INSERT INTO org_members(id, org_id, user_id, role, private, state, owner, created) VALUES('m1','o1','h1',1,1,1,0,0), ('m2','o1','a1',1,1,1,0,0)`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified, org_id, name) VALUES('v1','h1','s1',1,0,0,'o1','Team'), ('v2','d1','s2',1,0,0,'','')`,
		`INSERT INTO shares(id, volume_id, type, link_id, creator, address_id, address_key_id, key, passphrase, passphrase_sig, created) VALUES
			('s1','v1',1,'l1','c@x','a','k','k','p','p',1), ('s2','v2',2,'l2','c@x','a','k','k','p','p',2), ('s3','v2',1,'l3','c@x','a','k','k','p','p',3)`,
		`INSERT INTO members(id, share_id, user_id, address_id, email, inviter_email, permissions, key_packet, key_packet_sig, session_key_sig, created) VALUES
			('mm2','s1','a1','a','a1@x','i',6,'k','k','s',5), ('mm1','s1','h1','a','h1@x','i',22,'k','k','s',4)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if a, err := GetAccountStanding(ctx, q, "h1"); err != nil || !a.Suspended || a.Name != "h1" {
		t.Fatalf("standing: %+v %v", a, err)
	}
	if _, err := GetAccountStanding(ctx, q, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no user: %v", err)
	}
	if o, state, err := UserMembership(ctx, q, "a1"); err != nil || o != "o1" || state != 1 {
		t.Fatalf("membership: %s %d %v", o, state, err)
	}
	if _, _, err := UserMembership(ctx, q, "d1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no membership: %v", err)
	}
	sh, err := GetSuccessionShare(ctx, q, "s1")
	if err != nil || sh.HolderID != "h1" || sh.VolumeOrg != "o1" || sh.VolumeName != "Team" || !sh.Root || sh.Type != 1 || sh.ClosedOrg != "" {
		t.Fatalf("share: %+v %v", sh, err)
	}
	if sh, err := GetSuccessionShare(ctx, q, "s3"); err != nil || sh.Root || sh.ClosedOrg != "o1" {
		t.Fatalf("closed account's share: %+v %v", sh, err)
	}
	if _, err := GetSuccessionShare(ctx, q, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no share: %v", err)
	}
	if e, err := HolderEmail(ctx, q, "h1"); err != nil || e != "first@x" {
		t.Fatalf("holder email: %q %v", e, err)
	}
	if e, err := HolderEmail(ctx, q, "d1"); err != nil || e != "" {
		t.Fatalf("no address: %q %v", e, err)
	}
	ms, err := ShareMembers(ctx, q, "s1")
	if err != nil || len(ms) != 2 || ms[0].ID != "mm1" || ms[1].Perms != 6 {
		t.Fatalf("members: %+v %v", ms, err)
	}
	ids, err := OrphanShareCandidates(ctx, q, "o1", 1, 1)
	if err != nil || len(ids) != 2 || ids[0] != "s1" || ids[1] != "s3" {
		t.Fatalf("candidates: %v %v", ids, err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := LockShareRow(cctx, q, "s1"); err != nil {
		t.Fatal(err)
	}
	if err := SetMemberPermissions(cctx, q, "s1", "mm2", 22); err != nil {
		t.Fatal(err)
	}
	if err := SetMemberPermissions(cctx, q, "s3", "mm2", 22); !errors.Is(err, ErrNotFound) {
		t.Fatalf("member of another share: %v", err)
	}
}
