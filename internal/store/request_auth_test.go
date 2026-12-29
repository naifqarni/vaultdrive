package store

import (
	"context"
	"errors"
	"testing"
)

func TestRequestAuthAndAccountCore(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, display_name, sso) VALUES
			('u1','alice','','','salt1',1000,5,'Alice',1), ('u2','bob','','','salt2',2000,6,'',0)`,
		`INSERT INTO organizations(id, name, created, settings) VALUES('o1','Acme',0,'{"x":1}')`,
		`INSERT INTO org_members(id, org_id, user_id, role, state, private, created, two_factor_grace_from) VALUES('m1','o1','u1',2,1,1,7,8)`,
		`INSERT INTO sessions(uid, user_id, access_hash, refresh_hash, access_expires, created, last_seen) VALUES('s1','u1','ah','rh',99,3,4)`,
		`INSERT INTO session_info(uid, limit_pending, by_admin) VALUES('s1',1,1)`,
		`INSERT INTO session_limits(uid, kind) VALUES('s1','2fa')`,
		`INSERT INTO guest_sessions(uid, access_hash, refresh_hash, access_expires, created) VALUES('g1','a','r',1,1)`,
		`INSERT INTO user_keys(id, user_id, private_key, is_primary, active, old_key_salt) VALUES
			('k1','u1','pk1',1,1,''), ('k0','u1','pk0',0,0,'oldsalt')`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a2','u1','b@x',2), ('a1','u1','a@x',1)`,
		`INSERT INTO address_settings(address_id, display_name, signature) VALUES('a1','Al','sig')`,
		`INSERT INTO address_keys(id, address_id, private_key, public_key, token, signature, is_primary, flags) VALUES
			('ak1','a1','p1','pub1','t1','s1',1,3), ('ak2','a1','p2','pub2','t2','s2',0,1)`,
		`INSERT INTO inactive_address_keys(key_id, by_reset) VALUES('ak2',0)`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified, max_space, org_id) VALUES
			('v1','u1','s',1,0,0,0,''), ('v2','u1','s',1,0,0,500,'o1')`,
		`INSERT INTO volume_usage(volume_id, bytes) VALUES('v1',10), ('v2',20)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	r, err := GetRequestSession(ctx, q, "s1", 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	if r.UserID != "u1" || r.TenantID != "o1" || r.Tokens.AccessHash != "ah" || r.Tokens.AccessExpires != 99 || r.Created != 3 || r.LastSeen != 4 ||
		r.Limit != "2fa" || r.MemberState != 1 || r.Held != 1 || r.ByAdmin != 1 {
		t.Fatalf("session: %+v", r)
	}
	if p := r.Policy; !p.SSO || p.Role != 2 || p.MemberCreated != 7 || p.GraceFrom != 8 || p.OrgSettings != `{"x":1}` {
		t.Fatalf("policy: %+v", p)
	}
	if _, err := q.ExecContext(ctx, `UPDATE org_members SET state=0 WHERE id='m1'`); err != nil {
		t.Fatal(err)
	}
	if r, _ := GetRequestSession(ctx, q, "s1", 0, 1); r.MemberState != 0 || r.Policy.Role != 0 || r.Policy.OrgSettings != "" {
		t.Fatalf("disabled member: %+v", r)
	}
	if _, err := GetRequestSession(ctx, q, "g1", 0, 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("guest session: %v", err)
	}
	if p, err := GetTwoFactorPolicy(ctx, q, "u2"); err != nil || p.SSO || p.Role != 0 {
		t.Fatalf("u2 policy: %+v %v", p, err)
	}
	if _, err := GetTwoFactorPolicy(ctx, q, "u9"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no user: %v", err)
	}
	if ok, _ := IsGuestSession(ctx, q, "g1"); !ok {
		t.Fatal("g1 is a guest session")
	}
	if ok, _ := IsGuestSession(ctx, q, "s1"); ok {
		t.Fatal("s1 is not")
	}
	if tn, err := SessionTenant(ctx, q, "s1"); err != nil || tn != "o1" {
		t.Fatalf("tenant: %q %v", tn, err)
	}
	if _, err := SessionTenant(ctx, q, "g1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("tenant of a guest: %v", err)
	}

	if p, err := GetUserProfile(ctx, q, "u1"); err != nil || p.Name != "alice" || p.DisplayName != "Alice" || p.MaxSpace != 1000 || !p.SSO {
		t.Fatalf("profile: %+v %v", p, err)
	}
	if _, err := GetUserProfile(ctx, q, "u9"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no profile: %v", err)
	}
	if ks, err := AccountUserKeys(ctx, q, "u1"); err != nil || len(ks) != 2 || ks[0].ID != "k1" || ks[1].Active != 0 {
		t.Fatalf("user keys: %+v %v", ks, err)
	}
	salt, ks, err := KeySalts(ctx, q, "u1")
	if err != nil || salt != "salt1" || len(ks) != 2 || ks[1].OldSalt != "oldsalt" {
		t.Fatalf("salts: %q %+v %v", salt, ks, err)
	}
	if _, _, err := KeySalts(ctx, q, "u9"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no salts: %v", err)
	}
	if n, err := UsedSpace(ctx, q, "u1"); err != nil || n != 10 {
		t.Fatalf("used: %d %v", n, err)
	}
	if used, most, err := VolumeSpace(ctx, q, "v1"); err != nil || used != 10 || most != 1000 {
		t.Fatalf("own volume: %d %d %v", used, most, err)
	}
	if used, most, err := VolumeSpace(ctx, q, "v2"); err != nil || used != 20 || most != 500 {
		t.Fatalf("org volume: %d %d %v", used, most, err)
	}
	if _, _, err := VolumeSpace(ctx, q, "v9"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no volume: %v", err)
	}
	addrs, err := AccountAddresses(ctx, q, "u1")
	if err != nil || len(addrs) != 2 || addrs[0].ID != "a1" || addrs[1].ID != "a2" {
		t.Fatalf("addresses: %+v %v", addrs, err)
	}
	if a := addrs[0]; a.DisplayName != "Al" || len(a.Keys) != 2 || a.Keys[0].ID != "ak1" || !a.Keys[0].Active || a.Keys[1].Active || a.Keys[1].Flags != 1 {
		t.Fatalf("a1: %+v", a)
	}
	if len(addrs[1].Keys) != 0 || addrs[1].DisplayName != "" {
		t.Fatalf("a2: %+v", addrs[1])
	}
	if pubs, err := AddressPublicKeysOf(ctx, q, "a1"); err != nil || len(pubs) != 2 || pubs[0].PublicKey != "pub1" || pubs[1].Active {
		t.Fatalf("public keys: %+v %v", pubs, err)
	}
}
