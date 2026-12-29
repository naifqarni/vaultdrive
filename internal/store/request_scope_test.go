package store

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func TestRequestScope(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, tenant_id) VALUES('u1','u1','','','',0,0,'t1'), ('u2','u2','','','',0,0,'t2'), ('u3','u3','','','',0,0,'t3')`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified, tenant_id) VALUES('v1','u1','s1',1,0,0,'t1'), ('v2','u2','s2',1,0,0,'t2'), ('v3','u3','s3',1,0,0,'t3')`,
		`INSERT INTO shares(id, volume_id, link_id, type, creator, address_id, address_key_id, key, passphrase, passphrase_sig, created) VALUES
			('s1','v1','l','1','c','a','k','k','p','s',0), ('s2','v2','l','1','c','a','k','k','p','s',0), ('s3','v3','l','1','c','a','k','k','p','s',0)`,
		`INSERT INTO share_urls(id, share_id, token, creator_email, permissions, flags, url_password_salt, share_password_salt, srp_verifier, srp_modulus_id, password, share_passphrase_key_packet, created)
			VALUES('url2','s2','TOKEN','c',4,0,'','','','','','',0)`,
		`INSERT INTO members(id, share_id, user_id, address_id, email, inviter_email, permissions, key_packet, key_packet_sig, session_key_sig, created)
			VALUES('m1','s2','u1','a','e','i',4,'k','k','k',0), ('m0','s1','u1','a','e','i',4,'k','k','k',0)`,
		`INSERT INTO invitations(id, share_id, inviter_email, invitee_email, invitee_user_id, invitee_address_id, permissions, key_packet, key_packet_sig, created)
			VALUES('i1','s3','i','e','u1','a',4,'k','k',0)`,
		`INSERT INTO sessions(uid,user_id,access_hash,refresh_hash,access_expires,created) VALUES('ses','u1','','',0,1)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if tn, err := ShareURLTenant(ctx, q, "url2"); err != nil || tn != "t2" {
		t.Fatalf("link tenant: %s %v", tn, err)
	}
	if _, err := ShareURLTenant(ctx, q, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing link: %v", err)
	}
	got, err := SharedTenants(ctx, q, "u1", "t1")
	slices.Sort(got)
	if err != nil || !slices.Equal(got, []string{"t2", "t3"}) {
		t.Fatalf("shared tenants: %v %v", got, err)
	}
	if got, err := SharedTenants(ctx, q, "u2", "t2"); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("no shares: %v %v", got, err)
	}
	for uid, want := range map[string]bool{"ses": true, "nope": false} {
		if ok, err := SessionExists(ctx, q, uid); err != nil || ok != want {
			t.Fatalf("session %s: %v %v", uid, ok, err)
		}
	}
}
