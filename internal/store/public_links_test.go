package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestPublicLinks(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, suspended, closed_org) VALUES
			('u1','owner','','','',0,1,0,''), ('u2','maker','','','',0,2,1,''), ('u3','deleted-u3','','','',0,3,0,'o9'), ('u4','off','','','',0,4,0,'')`,
		`INSERT INTO organizations(id, name, created) VALUES('o1','Acme',0)`,
		`INSERT INTO org_members(id, org_id, user_id, role, state, private, created) VALUES('m4','o1','u4',1,0,1,0)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a1','u1','Owner@X.test',1), ('a2','u2','maker@x.test',1), ('a4','u4','off@x.test',1)`,
		`INSERT INTO volumes(id, user_id, state, share_id, created, modified, tenant_id) VALUES('v1','u1',1,'s0',0,0,'t1'), ('v3','u3',1,'s3',0,0,'t3'), ('v4','u4',1,'s4',0,0,'t4')`,
		`INSERT INTO links(id, volume_id, parent_id, type, state, name, node_key, node_passphrase, node_passphrase_sig, created, modified) VALUES
			('root','v1',NULL,1,1,'','','','',0,0), ('f','v1','root',1,1,'','','','',0,0), ('x','v1','f',2,1,'','','','',0,0),
			('gone','v1','f',2,2,'','','','',0,0), ('l3','v3',NULL,1,1,'','','','',0,0), ('l4','v4',NULL,1,1,'','','','',0,0)`,
		`INSERT INTO shares(id, volume_id, type, link_id, creator, address_id, address_key_id, key, passphrase, passphrase_sig, created) VALUES
			('s0','v1',1,'root','','','','k0','p0','',0), ('s1','v1',3,'x','','','','k1','p1','',0), ('s2','v1',3,'gone','','','','k2','p2','',0),
			('s3','v3',3,'l3','','','','','','',0), ('s4','v4',3,'l4','','','','','','',0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	if has, err := ShareHasURL(ctx, q, "s1"); err != nil || has {
		t.Fatalf("none yet: %v %v", has, err)
	}
	u := &ShareURL{ID: "url1", ShareID: "s1", Token: "tok1", CreatorEmail: "owner@x.test", Permissions: 4, Flags: 2,
		URLPasswordSalt: "us", SharePasswordSalt: "ss", Verifier: "v", ModulusID: "m", KeyPacket: "kp", Password: "pw",
		Name: sql.NullString{String: "N", Valid: true}, MaxAccesses: 2, Expires: sql.NullInt64{Int64: 99, Valid: true}}
	if err := AddShareURL(ctx, q, u, 10); err != nil {
		t.Fatal(err)
	}
	if err := AddShareURL(ctx, q, &ShareURL{ID: "url2", ShareID: "s2", Token: "tok2", Permissions: 4}, 11); err != nil {
		t.Fatal(err)
	}
	if err := AddShareURL(ctx, q, &ShareURL{ID: "url3", ShareID: "s1", Token: "tok1", Permissions: 4}, 12); err == nil {
		t.Fatal("token used twice")
	}
	if has, err := ShareHasURL(ctx, q, "s1"); err != nil || !has {
		t.Fatalf("has: %v %v", has, err)
	}
	got, err := ShareURLByToken(ctx, q, "tok1")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != "url1" || got.CreatorEmail != "owner@x.test" || got.Flags != 2 || got.Verifier != "v" || got.KeyPacket != "kp" ||
		got.Name.String != "N" || got.MaxAccesses != 2 || got.Expires.Int64 != 99 || got.Created != 10 || got.LastAccess.Valid ||
		got.VolumeID != "v1" || got.LinkID != "x" || got.ShareKey != "k1" || got.SharePassphrase != "p1" {
		t.Fatalf("read back: %+v", got)
	}
	if got, err := ShareURLByID(ctx, q, "url2"); err != nil || got.Token != "tok2" || got.Name.Valid || got.Expires.Valid {
		t.Fatalf("by id: %+v %v", got, err)
	}
	if _, err := ShareURLOfShare(ctx, q, "url1", "s2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other share: %v", err)
	}
	if _, err := ShareURLOfShare(ctx, q, "url1", "s1"); err != nil {
		t.Fatal(err)
	}
	for _, f := range []func() (*ShareURL, error){
		func() (*ShareURL, error) { return ShareURLByToken(ctx, q, "nope") },
		func() (*ShareURL, error) { return ShareURLByID(ctx, q, "nope") },
	} {
		if _, err := f(); !errors.Is(err, ErrNotFound) {
			t.Fatalf("missing: %v", err)
		}
	}
	if l, err := ShareURLsOfShare(ctx, q, "s1"); err != nil || len(l) != 1 || l[0].ID != "url1" {
		t.Fatalf("of share: %v %v", l, err)
	}
	if l, err := ShareURLsOfVolume(ctx, q, "v1"); err != nil || len(l) != 1 || l[0].ID != "url1" {
		t.Fatalf("of volume, active items only: %v %v", l, err)
	}

	u.Permissions, u.Flags, u.MaxAccesses, u.Verifier, u.Name, u.Expires = 6, 3, 0, "v2", sql.NullString{}, sql.NullInt64{}
	if err := UpdateShareURL(ctx, q, u); err != nil {
		t.Fatal(err)
	}
	if got, err := ShareURLByID(ctx, q, "url1"); err != nil || got.Permissions != 6 || got.Flags != 3 || got.Verifier != "v2" ||
		got.Name.Valid || got.Expires.Valid || got.Token != "tok1" || got.Created != 10 {
		t.Fatalf("updated: %+v %v", got, err)
	}
	if err := UpdateShareURL(ctx, q, &ShareURL{ID: "nope"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update missing: %v", err)
	}

	// Access counting and sessions.
	u.MaxAccesses = 2
	if err := UpdateShareURL(ctx, q, u); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if ok, err := CountLinkAccess(ctx, q, "url1", 50); err != nil || !ok {
			t.Fatalf("access %d: %v %v", i, ok, err)
		}
	}
	if ok, err := CountLinkAccess(ctx, q, "url1", 51); err != nil || ok {
		t.Fatalf("past the limit: %v %v", ok, err)
	}
	if got, _ := ShareURLByID(ctx, q, "url1"); got.NumAccesses != 2 || got.LastAccess.Int64 != 50 {
		t.Fatalf("counted: %+v", got)
	}
	for i := 0; i < 3; i++ {
		if ok, err := CountLinkAccess(ctx, q, "url2", 1); err != nil || !ok {
			t.Fatalf("no limit: %v %v", ok, err)
		}
	}
	if ok, err := CountLinkAccess(ctx, q, "nope", 1); err != nil || ok {
		t.Fatalf("no link: %v %v", ok, err)
	}
	if err := AddPublicSession(ctx, q, "old", "url1", "h0", 5, "", 1); err != nil {
		t.Fatal(err)
	}
	if err := AddPublicSession(ctx, q, "p1", "url1", "h1", 100, "a@x.test", 10); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := PublicSession(ctx, q, "old"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired sessions go: %v", err)
	}
	if id, h, exp, err := PublicSession(ctx, q, "p1"); err != nil || id != "url1" || h != "h1" || exp != 100 {
		t.Fatalf("session: %q %q %d %v", id, h, exp, err)
	}
	if err := AddPublicSession(ctx, q, "p2", "url2", "h2", 100, "", 10); err != nil {
		t.Fatal(err)
	}
	if err := EndLinkSessions(ctx, q, "url1"); err != nil {
		t.Fatal(err)
	}
	if id, _, _, err := PublicSession(ctx, q, "p1"); err != nil || id != "" {
		t.Fatalf("ended: %q %v", id, err)
	}
	if id, _, _, _ := PublicSession(ctx, q, "p2"); id != "url2" {
		t.Fatalf("other link's session: %q", id)
	}

	// Whether the item opens.
	open := func(link, creator string) *LinkOpenState {
		t.Helper()
		s, err := GetLinkOpenState(ctx, q, link, creator, 0)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	// Triggers give a volume its owner's tenant.
	t1, err := VolumeTenant(ctx, q, "v1")
	if err != nil || t1 == "" {
		t.Fatalf("tenant: %q %v", t1, err)
	}
	t4, err := VolumeTenant(ctx, q, "v4")
	if err != nil || t4 == "" {
		t.Fatalf("tenant: %q %v", t4, err)
	}
	if s := open("x", "owner@x.test"); s.State != 1 || s.HolderOff || s.CreatorOff || s.Tenant != t1 {
		t.Fatalf("open: %+v", s)
	}
	if s := open("gone", "owner@x.test"); s.State != 2 {
		t.Fatalf("state: %+v", s)
	}
	if s := open("x", "MAKER@x.test"); !s.CreatorOff || s.HolderOff {
		t.Fatalf("suspended creator, in any case: %+v", s)
	}
	if s := open("x", "nobody@x.test"); s.CreatorOff {
		t.Fatalf("unknown creator: %+v", s)
	}
	if s := open("l3", ""); !s.HolderOff || s.Tenant != "o9" {
		t.Fatalf("closed holder, its closing org's policy: %+v", s)
	}
	if s := open("l4", "off@x.test"); !s.HolderOff || !s.CreatorOff || s.Tenant != t4 {
		t.Fatalf("disabled member: %+v", s)
	}
	if s, err := GetLinkOpenState(ctx, q, "l4", "", 1); err != nil || s.HolderOff {
		t.Fatalf("disabled state is the caller's: %+v %v", s, err)
	}
	if _, err := GetLinkOpenState(ctx, q, "nope", "", 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no item: %v", err)
	}
	if v, l, err := ShareItem(ctx, q, "s1"); err != nil || v != "v1" || l != "x" {
		t.Fatalf("share item: %q %q %v", v, l, err)
	}
	if _, _, err := ShareItem(ctx, q, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no share: %v", err)
	}
	if _, err := VolumeTenant(ctx, q, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no volume: %v", err)
	}

	// Deleting a link takes what hangs off it, and only that.
	for _, s := range []string{
		`INSERT INTO share_url_emails(share_url_id, email, created) VALUES('url1','a@x.test',0), ('url2','a@x.test',0)`,
		`INSERT INTO share_url_codes(share_url_id, email, code_hash, expires) VALUES('url1','a@x.test','h',0), ('url2','a@x.test','h',0)`,
		`INSERT INTO share_url_grants(token_hash, share_url_id, email, expires) VALUES('g1','url1','a@x.test',0), ('g2','url2','a@x.test',0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	if err := DeleteShareURL(ctx, q, "s2", "url1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete through another share: %v", err)
	}
	count := func(sql string) int {
		t.Helper()
		var n int
		if err := q.QueryRowContext(ctx, sql).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	const left = `SELECT (SELECT COUNT(*) FROM share_url_emails WHERE share_url_id='url1') + (SELECT COUNT(*) FROM share_url_codes WHERE share_url_id='url1')
		+ (SELECT COUNT(*) FROM share_url_grants WHERE share_url_id='url1')`
	if n := count(left); n != 3 {
		t.Fatalf("another share's delete took rows: %d", n)
	}
	if err := DeleteShareURL(ctx, q, "s1", "url1"); err != nil {
		t.Fatal(err)
	}
	if n := count(left); n != 0 {
		t.Fatalf("left behind: %d", n)
	}
	if _, err := ShareURLByID(ctx, q, "url1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted: %v", err)
	}
	if n := count(`SELECT COUNT(*) FROM share_url_grants WHERE share_url_id='url2'`); n != 1 {
		t.Fatalf("other link untouched: %d", n)
	}
	if err := DeleteShareURL(ctx, q, "s1", "url1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("twice: %v", err)
	}
}
