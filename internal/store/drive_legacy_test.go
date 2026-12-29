package store

import (
	"context"
	"errors"
	"testing"
)

func TestDriveLegacy(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0), ('u2','u2','','','',0,0)`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified) VALUES('v1','u1','s0',1,0,0)`,
		`INSERT INTO links(id, volume_id, parent_id, type, state, name, node_key, node_passphrase, node_passphrase_sig, created, modified)
			VALUES('root','v1',NULL,1,1,'r','k','p','s',1,1), ('a','v1','root',2,1,'a','k','p','s',3,9), ('b','v1','root',1,1,'b','k','p','s',2,8),
			('c','v1','root',2,2,'c','k','p','s',1,7), ('d','v1','root',2,0,'d','k','p','s',4,6)`,
		`INSERT INTO shares(id, volume_id, link_id, type, creator, address_id, address_key_id, key, passphrase, passphrase_sig, created)
			VALUES('s0','v1','root',1,'a@x','a1','k1','k','p','s',0), ('s2','v1','b',2,'a@x','a1','k1','k','p','s',0)`,
		`INSERT INTO members(id, share_id, user_id, address_id, email, inviter_email, permissions, key_packet, key_packet_sig, session_key_sig, created)
			VALUES('m1','s2','u2','a1','e','i',4,'k','k','k',0)`,
		`INSERT INTO revisions(id, link_id, volume_id, state, created, size) VALUES('r1','a','v1',1,0,10)`,
		`INSERT INTO blocks(id, revision_id, volume_id, kind, idx, hash, size, uploaded) VALUES('t1','r1','v1',1,1,'h',1,1), ('t2','r1','v1',1,2,'h',1,0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if _, err := AnyShareURL(ctx, q, "s2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no url: %v", err)
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO share_urls(id, share_id, token, creator_email, permissions, flags, url_password_salt, share_password_salt, srp_verifier,
		srp_modulus_id, share_passphrase_key_packet, password, created, expires) VALUES('url1','s2','t','a@x',4,0,'','','','','','',5,99)`); err != nil {
		t.Fatal(err)
	}
	if u, err := AnyShareURL(ctx, q, "s2"); err != nil || u.ID != "url1" || u.Token != "t" || u.Created != 5 || u.Expires.Int64 != 99 {
		t.Fatalf("url = %#v, %v", u, err)
	}
	ids := func(p ChildPage) []string {
		t.Helper()
		ls, err := ChildLinks(ctx, q, "v1", "root", p)
		if err != nil {
			t.Fatal(err)
		}
		out := []string{}
		for _, l := range ls {
			out = append(out, l.ID)
		}
		return out
	}
	for _, c := range []struct {
		p    ChildPage
		want string
	}{
		{ChildPage{Limit: 10}, "ab"},
		{ChildPage{Limit: 10, All: true, Sort: ChildByCreated}, "cbad"},
		{ChildPage{Limit: 10, All: true, Sort: ChildByModified, Desc: true}, "abcd"},
		{ChildPage{Limit: 10, All: true, FoldersOnly: true}, "b"},
		{ChildPage{Limit: 1, Offset: 1}, "b"},
		{ChildPage{Limit: 10, Sort: "name; DROP TABLE links"}, "ab"}, // unknown sorts are seq
	} {
		got := ""
		for _, id := range ids(c.p) {
			got += id
		}
		if got != c.want {
			t.Errorf("%+v = %q, want %q", c.p, got, c.want)
		}
	}
	if ls, err := ChildLinks(ctx, q, "v1", "a", ChildPage{Limit: 10}); err != nil || ls == nil || len(ls) != 0 {
		t.Fatalf("no children = %#v, %v", ls, err)
	}
	if id, err := UploadedThumbnail(ctx, q, "r1", 1); err != nil || id != "t1" {
		t.Fatalf("thumb = %q, %v", id, err)
	}
	if _, err := UploadedThumbnail(ctx, q, "r1", 2); !errors.Is(err, ErrNotFound) {
		t.Fatalf("not uploaded: %v", err)
	}
	if id, err := MemberShareOn(ctx, q, "v1", "b", "u2"); err != nil || id != "s2" {
		t.Fatalf("member share = %q, %v", id, err)
	}
	if _, err := MemberShareOn(ctx, q, "v1", "b", "u1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("not a member: %v", err)
	}
}
