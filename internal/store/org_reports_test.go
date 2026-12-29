package store

import (
	"context"
	"errors"
	"testing"
)

func TestOrgReportsAndLookups(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO organizations(id, created, max_space, max_members) VALUES('o1',0,100,5)`,
		`INSERT INTO users(id, name, display_name, srp_salt, srp_verifier, key_salt, max_space, created, tenant_id, sso) VALUES
			('u1','u1','Una','','','',50,0,'o1',1), ('x','x','','','','',0,0,'o2',0)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a2','u1','b@o1',2), ('a1','u1','a@o1',1), ('ax','x','x@out',1)`,
		`INSERT INTO org_members(id, org_id, user_id, role, private, state, owner, created) VALUES('m1','o1','u1',2,1,1,1,1)`,
		`INSERT INTO org_members(id, org_id, role, private, state, owner, created, invite_email, invite_max_space) VALUES('m2','o1',1,0,0,0,2,'new@o1',7)`,
		`INSERT INTO sessions(uid, user_id, access_hash, refresh_hash, access_expires, created, rotated_at) VALUES('s1','u1','h','r',0,10,20), ('s2','u1','h2','r2',0,15,0)`,
		`INSERT INTO totp(user_id, secret) VALUES('u1','x')`,
		`INSERT INTO org_domains(org_id, domain, created, verified) VALUES('o1','o1.example',0,1), ('o3','lapsed.example',0,0)`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified) VALUES('v1','u1','s1',1,0,0)`,
		`INSERT INTO shares(id, volume_id, type, link_id, creator, address_id, address_key_id, key, passphrase, passphrase_sig, created) VALUES('sh','v1',1,'l1','a@o1','a','k','k','p','p',1)`,
		`INSERT INTO share_urls(id, share_id, token, creator_email, permissions, flags, url_password_salt, share_password_salt, srp_verifier, srp_modulus_id, share_passphrase_key_packet, password, created, num_accesses)
			VALUES('url','sh','t','a@o1',4,1,'','','','','','',3,9)`,
		`INSERT INTO members(id, share_id, user_id, address_id, email, inviter_email, permissions, key_packet, key_packet_sig, session_key_sig, created) VALUES
			('mo','sh','x','ax','x@out','a@o1',4,'k','k','s',4), ('mi','sh','u1','a1','A@o1','a@o1',22,'k','k','s',5)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	ms, err := MemberReport(ctx, q, "o1", 10)
	if err != nil || len(ms) != 2 {
		t.Fatalf("members: %+v %v", ms, err)
	}
	if m := ms[0]; m.MemberID != "m1" || m.Display != "Una" || m.Email != "a@o1" || m.MaxSpace != 50 || m.Sessions != 2 ||
		m.LastActive != 15 || m.Rotated != 20 || m.TOTP != 1 || !m.SSO || m.Role != 2 {
		t.Fatalf("member: %+v", m)
	}
	if m := ms[1]; m.Name != "new@o1" || m.Email != "new@o1" || m.MaxSpace != 7 || m.Sessions != 0 || m.SSO {
		t.Fatalf("invited member: %+v", m)
	}
	if ms, err := MemberReport(ctx, q, "o1", 1); err != nil || len(ms) != 1 {
		t.Fatalf("limit: %v %v", len(ms), err)
	}
	rs, err := SharingReport(ctx, q, "o1", 10)
	if err != nil || len(rs) != 2 || rs[0].Kind != "public_link" || !rs[0].CustomPassword || rs[0].Accesses != 9 ||
		rs[1].Kind != "member_outside" || rs[1].Recipient != "x@out" {
		t.Fatalf("sharing: %+v %v", rs, err)
	}
	if mx, mm, err := OrgLimits(ctx, q, "o1"); err != nil || mx != 100 || mm != 5 {
		t.Fatalf("limits: %d %d %v", mx, mm, err)
	}
	if _, _, err := OrgLimits(ctx, q, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no org: %v", err)
	}
	if d, err := OrgVerifiedDomain(ctx, q, "o1"); err != nil || d != "o1.example" {
		t.Fatalf("domain: %q %v", d, err)
	}
	if d, err := OrgVerifiedDomain(ctx, q, "o2"); err != nil || d != "" {
		t.Fatalf("no domain: %q %v", d, err)
	}
	if d, err := OrgVerifiedDomain(ctx, q, "o3"); err != nil || d != "" {
		t.Fatalf("unverified domain used: %q %v", d, err)
	}
	if id, err := SSOAddressOf(ctx, q, "u1", "a@o1"); err != nil || id != "a1" {
		t.Fatalf("sso address: %q %v", id, err)
	}
	if id, err := SSOAddressOf(ctx, q, "x", "x@out"); err != nil || id != "" {
		t.Fatalf("not sso: %q %v", id, err)
	}
}
