package store

import (
	"context"
	"errors"
	"testing"
)

func TestCryptoProfile(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	if _, err := OrgCryptoProfile(ctx, q, "o1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no org: %v", err)
	}
	if _, _, err := PublicLinkVolumeOwner(ctx, q, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no link: %v", err)
	}
	if _, _, err := VolumeOrgOwner(ctx, q, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no volume: %v", err)
	}
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0)`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified) VALUES('v1','u1','s0',1,0,0)`,
		`INSERT INTO links(id, volume_id, parent_id, type, state, name, node_key, node_passphrase, node_passphrase_sig, created, modified)
			VALUES('root','v1',NULL,1,1,'r','k','p','s',1,1)`,
		`INSERT INTO shares(id, volume_id, link_id, type, creator, address_id, address_key_id, key, passphrase, passphrase_sig, created)
			VALUES('s1','v1','root',2,'a@x','a1','k1','k','p','s',0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if org, owner, err := VolumeOrgOwner(ctx, q, "v1"); err != nil || org != "" || owner != "u1" {
		t.Fatalf("volume = %q %q, %v", org, owner, err)
	}
	if err := SetOrgCryptoProfile(ctx, q, "o1", "cnsa"); err != nil {
		t.Fatal(err) // no such organization: nothing changes
	}
}
