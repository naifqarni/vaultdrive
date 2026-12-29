package store

import (
	"context"
	"testing"
)

func TestLoadLinkBatch(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	if b, err := LoadLinkBatch(ctx, q, "v1", nil, 1); err != nil || len(b.Links) != 0 || b.Thumbs == nil {
		t.Fatalf("empty = %#v, %v", b, err)
	}
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0)`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified) VALUES('v1','u1','s0',1,0,0)`,
		`INSERT INTO links(id, volume_id, parent_id, type, state, name, node_key, node_passphrase, node_passphrase_sig, created, modified)
			VALUES('root','v1',NULL,1,1,'r','k','p','s',1,1), ('x','v1','root',2,1,'x','k','p','s',1,1)`,
		`INSERT INTO revisions(id, link_id, volume_id, state, created, size) VALUES('r1','x','v1',1,0,10), ('r2','x','v1',2,0,5), ('r3','x','v1',0,0,99)`,
		`UPDATE links SET active_revision_id='r1' WHERE id='x'`,
		`INSERT INTO blocks(id, revision_id, volume_id, kind, idx, hash, size, uploaded) VALUES('t2','r1','v1',1,2,'h2',2,1), ('t1','r1','v1',1,1,'h1',1,1),
			('t3','r1','v1',1,3,'h',1,0), ('b1','r1','v1',0,1,'h',4,1)`,
		`INSERT INTO shares(id, volume_id, link_id, type, creator, address_id, address_key_id, key, passphrase, passphrase_sig, created)
			VALUES('s0','v1','root',1,'a@x','a1','k1','k','p','s',0), ('s2','v1','x',2,'a@x','a1','k1','k','p','s',0), ('s3','v1','x',3,'a@x','a1','k1','k','p','s',0)`,
		`INSERT INTO share_urls(id, share_id, token, creator_email, permissions, flags, url_password_salt, share_password_salt, srp_verifier,
			srp_modulus_id, share_passphrase_key_packet, password, created) VALUES('url1','s2','t','a@x',4,0,'','','','','','',0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	b, err := LoadLinkBatch(ctx, q, "v1", []string{"root", "x", "missing"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Links) != 2 || b.Links["x"] == nil || b.Links["missing"] != nil {
		t.Fatalf("links = %v", b.Links)
	}
	if b.ShareOf["x"] != "s2" || b.ShareOf["root"] != "s0" {
		t.Fatalf("shares = %v (lowest type first)", b.ShareOf)
	}
	if b.URLOf["s2"] != "url1" || len(b.URLOf) != 1 {
		t.Fatalf("urls = %v", b.URLOf)
	}
	if b.TotalSize["x"] != 15 || len(b.TotalSize) != 1 {
		t.Fatalf("sizes = %v (active and obsolete revisions of files)", b.TotalSize)
	}
	if b.Revisions["r1"] == nil || len(b.Revisions) != 1 {
		t.Fatalf("revisions = %v", b.Revisions)
	}
	if th := b.Thumbs["r1"]; len(th) != 2 || th[0].ID != "t1" || th[1].ID != "t2" || th[1].Hash != "h2" || th[1].Size != 2 || th[1].Type != 2 {
		t.Fatalf("thumbs = %#v (uploaded thumbnails in order)", th)
	}
	if b, err := LoadLinkBatch(ctx, q, "v2", []string{"x"}, 1); err != nil || len(b.Links) != 0 {
		t.Fatalf("another volume = %v, %v", b.Links, err)
	}
}
