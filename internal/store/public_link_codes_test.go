package store

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

func TestPublicLinkCodes(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, closed_org) VALUES
			('u1','owner','','','',0,1,''), ('u2','deleted-u2','','','',0,2,'o9'), ('u3','carol','','','',0,3,'')`,
		`INSERT INTO volumes(id, user_id, state, share_id, created, modified) VALUES('v1','u1',1,'s1',0,0), ('v2','u2',1,'s2',0,0)`,
		`INSERT INTO shares(id, volume_id, type, link_id, creator, address_id, address_key_id, key, passphrase, passphrase_sig, created) VALUES
			('s1','v1',3,'l1','','','','','','',0), ('s2','v2',3,'l2','','','','','','',0)`,
		`INSERT INTO share_urls(id, share_id, token, creator_email, permissions, flags, url_password_salt, share_password_salt, srp_verifier,
			srp_modulus_id, share_passphrase_key_packet, password, created, code_window, code_sends, code_fails) VALUES
			('url1','s1','tok1','',4,0,'','','','','','',0, 100, 3, 2), ('url2','s1','tok2','',4,0,'','','','','','',0, 0, 0, 0)`,
		`INSERT INTO public_sessions(uid, share_url_id, access_hash, expires, email) VALUES
			('p1','url1','h1',50,'a@x.test'), ('p2','url1','h2',50,'b@x.test'), ('p3','url1','h3',50,''), ('p4','url2','h4',50,'b@x.test')`,
		`INSERT INTO addresses(id, user_id, email, ord, unvouched) VALUES('a1','u3','A@X.test',1,0), ('a2','u1','b@x.test',1,1)`,
		`INSERT INTO org_domains(org_id, domain, created, verified) VALUES('o1','acme.test',0,1), ('o3','pending.test',0,0)`,
		`INSERT INTO sso_providers(org_id, domain, issuer, client_id, client_secret, created) VALUES('o1','sso.test','i','c','',0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	if tenant, err := LinkTenantOfShare(ctx, q, "s2"); err != nil || tenant != "o9" {
		t.Fatalf("closed account's tenant: %q %v", tenant, err)
	}
	if _, err := LinkTenantOfShare(ctx, q, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no share: %v", err)
	}
	if owner, err := VolumeOwner(ctx, q, "v1"); err != nil || owner != "u1" {
		t.Fatalf("owner: %q %v", owner, err)
	}
	if _, err := VolumeOwner(ctx, q, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no volume: %v", err)
	}

	// The list.
	if e, err := LinkEmails(ctx, q, "url1"); err != nil || e == nil || len(e) != 0 {
		t.Fatalf("open link: %v %v", e, err)
	}
	if r, err := LinkRestricted(ctx, q, "url1"); err != nil || r {
		t.Fatalf("open link restricted: %v %v", r, err)
	}
	if err := ReplaceLinkEmails(ctx, q, "url1", []string{"a@x.test", "b@x.test"}, 7); err != nil {
		t.Fatal(err)
	}
	if e, err := LinkEmails(ctx, q, "url1"); err != nil || !reflect.DeepEqual(e, []string{"a@x.test", "b@x.test"}) {
		t.Fatalf("list: %v %v", e, err)
	}
	if r, err := LinkRestricted(ctx, q, "url1"); err != nil || !r {
		t.Fatalf("restricted: %v %v", r, err)
	}
	if n, w, err := LinkDailyCount(ctx, q, LinkCounterOf("url1"), CodeSends); err != nil || n != 0 || w != 0 {
		t.Fatalf("saving starts the counts over: %d %d %v", n, w, err)
	}

	// Codes and grants.
	for _, e := range []string{"a@x.test", "b@x.test"} {
		if err := PutLinkCode(ctx, q, "url1", e, "hash-"+e, 100); err != nil {
			t.Fatal(err)
		}
		if err := AddLinkGrant(ctx, q, "g-"+e, "url1", e, 100, 10); err != nil {
			t.Fatal(err)
		}
	}
	if err := AddLinkGrant(ctx, q, "g-old", "url2", "z@x.test", 5, 1); err != nil {
		t.Fatal(err)
	}
	if err := AddLinkGrant(ctx, q, "g-new", "url2", "z@x.test", 50, 10); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM share_url_grants WHERE token_hash='g-old'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("expired grants go: %d %v", n, err)
	}
	if e, err := LinkGrantEmail(ctx, q, "g-a@x.test", "url1", 100); err != nil || e != "a@x.test" {
		t.Fatalf("grant: %q %v", e, err)
	}
	for name, c := range map[string]struct {
		tok, url string
		now      int64
	}{"expired": {"g-a@x.test", "url1", 101}, "other link": {"g-a@x.test", "url2", 1}, "not listed": {"g-new", "url2", 1}} {
		if _, err := LinkGrantEmail(ctx, q, c.tok, c.url, c.now); !errors.Is(err, ErrNotFound) {
			t.Fatalf("grant %s: %v", name, err)
		}
	}

	// Tries.
	for i := 0; i < 2; i++ {
		if ok, err := TakeLinkCodeTry(ctx, q, "url1", "a@x.test", 2, 100); err != nil || !ok {
			t.Fatalf("try %d: %v %v", i, ok, err)
		}
	}
	if ok, err := TakeLinkCodeTry(ctx, q, "url1", "a@x.test", 2, 100); err != nil || ok {
		t.Fatalf("tries spent: %v %v", ok, err)
	}
	if ok, err := TakeLinkCodeTry(ctx, q, "url1", "b@x.test", 2, 101); err != nil || ok {
		t.Fatalf("expired: %v %v", ok, err)
	}
	if ok, err := TakeLinkCodeTry(ctx, q, "url1", "c@x.test", 2, 1); err != nil || ok {
		t.Fatalf("none: %v %v", ok, err)
	}
	if err := DeleteSpentLinkCode(ctx, q, "url1", "a@x.test", 2, 100); err != nil {
		t.Fatal(err)
	}
	if _, err := LinkCodeHash(ctx, q, "url1", "a@x.test"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("spent code goes: %v", err)
	}
	if err := DeleteSpentLinkCode(ctx, q, "url1", "b@x.test", 2, 99); err != nil {
		t.Fatal(err)
	}
	if h, err := LinkCodeHash(ctx, q, "url1", "b@x.test"); err != nil || h != "hash-b@x.test" {
		t.Fatalf("live code stays: %q %v", h, err)
	}
	if err := PutLinkCode(ctx, q, "url1", "b@x.test", "hash2", 200); err != nil {
		t.Fatal(err)
	}
	if err := SpendLinkCode(ctx, q, "url1", "b@x.test", "hash-b@x.test"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("replaced code: %v", err)
	}
	if err := SpendLinkCode(ctx, q, "url1", "b@x.test", "hash2"); err != nil {
		t.Fatal(err)
	}
	if err := SpendLinkCode(ctx, q, "url1", "b@x.test", "hash2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("spent twice: %v", err)
	}
	if err := PutLinkCode(ctx, q, "url1", "a@x.test", "h", 100); err != nil {
		t.Fatal(err)
	}
	if err := DeleteLinkCode(ctx, q, "url1", "a@x.test"); err != nil {
		t.Fatal(err)
	}
	if _, err := LinkCodeHash(ctx, q, "url1", "a@x.test"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted code: %v", err)
	}

	// Taking an address off.
	if err := PutLinkCode(ctx, q, "url1", "a@x.test", "h", 100); err != nil {
		t.Fatal(err)
	}
	if err := PutLinkCode(ctx, q, "url1", "b@x.test", "h", 100); err != nil {
		t.Fatal(err)
	}
	if err := ForgetLinkEmailsBut(ctx, q, "url1", []string{"a@x.test"}); err != nil {
		t.Fatal(err)
	}
	if err := EndLinkSessionsBut(ctx, q, "url1", []string{"a@x.test"}); err != nil {
		t.Fatal(err)
	}
	count := func(sql string) int {
		t.Helper()
		var n int
		if err := q.QueryRowContext(ctx, sql).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(`SELECT COUNT(*) FROM share_url_codes WHERE share_url_id='url1'`); n != 1 {
		t.Fatalf("codes kept: %d", n)
	}
	if n := count(`SELECT COUNT(*) FROM share_url_grants WHERE share_url_id='url1' AND email='a@x.test'`); n != 1 {
		t.Fatalf("kept grant: %d", n)
	}
	if n := count(`SELECT COUNT(*) FROM share_url_grants WHERE share_url_id='url1'`); n != 1 {
		t.Fatalf("dropped grant: %d", n)
	}
	if n := count(`SELECT COUNT(*) FROM public_sessions WHERE share_url_id='url1'`); n != 1 {
		t.Fatalf("sessions kept: %d", n)
	}
	if n := count(`SELECT COUNT(*) FROM public_sessions WHERE uid IN ('p2','p3') AND share_url_id=''`); n != 2 {
		t.Fatalf("sessions ended (off the list, and opened before it): %d", n)
	}
	if n := count(`SELECT COUNT(*) FROM share_url_grants WHERE share_url_id='url2'`); n != 1 {
		t.Fatalf("another link untouched: %d", n)
	}
	if n := count(`SELECT COUNT(*) FROM public_sessions WHERE uid='p4' AND share_url_id='url2'`); n != 1 {
		t.Fatalf("another link's session untouched: %d", n)
	}
	// Lifting: everything goes.
	if err := ForgetLinkEmailsBut(ctx, q, "url1", nil); err != nil {
		t.Fatal(err)
	}
	if n := count(`SELECT (SELECT COUNT(*) FROM share_url_codes WHERE share_url_id='url1') + (SELECT COUNT(*) FROM share_url_grants WHERE share_url_id='url1')`); n != 0 {
		t.Fatalf("lifted: %d", n)
	}

	// Signed-in users and vouched domains.
	if ok, err := UserHoldsLinkEmail(ctx, q, "u3", "url1"); err != nil || !ok {
		t.Fatalf("listed address in any case: %v %v", ok, err)
	}
	if ok, err := UserHoldsLinkEmail(ctx, q, "u1", "url1"); err != nil || ok {
		t.Fatalf("unvouched address: %v %v", ok, err)
	}
	if ok, err := UserHoldsLinkEmail(ctx, q, "u3", "url2"); err != nil || ok {
		t.Fatalf("other link: %v %v", ok, err)
	}
	for d, want := range map[string]bool{"acme.test": true, "sso.test": true, "pending.test": false, "else.test": false} {
		if ok, err := OrgVouchesDomain(ctx, q, "o1", d); err != nil || ok != want {
			t.Fatalf("domain %s: %v %v", d, ok, err)
		}
	}
	if ok, err := OrgVouchesDomain(ctx, q, "o3", "pending.test"); err != nil || ok {
		t.Fatalf("unverified domain: %v %v", ok, err)
	}
	if ok, err := OrgVouchesDomain(ctx, q, "o2", "acme.test"); err != nil || ok {
		t.Fatalf("other org's domain: %v %v", ok, err)
	}
	if h, exp, err := LinkSessionAccess(ctx, q, "p1", "url1"); err != nil || h != "h1" || exp != 50 {
		t.Fatalf("session: %q %d %v", h, exp, err)
	}
	if _, _, err := LinkSessionAccess(ctx, q, "p4", "url1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other link's session: %v", err)
	}

	// Daily counts.
	link, addr := LinkCounterOf("url1"), AddressCounterOf("url1", "a@x.test")
	for i := 1; i <= 2; i++ {
		if ok, n, err := AddLinkDaily(ctx, q, link, CodeFails, 2, 1000, 900); err != nil || !ok || n != i {
			t.Fatalf("add %d: %v %d %v", i, ok, n, err)
		}
	}
	if ok, n, err := AddLinkDaily(ctx, q, link, CodeFails, 2, 1000, 900); err != nil || ok || n != 0 {
		t.Fatalf("at the cap: %v %d %v", ok, n, err)
	}
	if n, w, err := LinkDailyCount(ctx, q, link, CodeFails); err != nil || n != 2 || w != 1000 {
		t.Fatalf("count: %d %d %v", n, w, err)
	}
	if ok, n, err := AddLinkDaily(ctx, q, link, CodeSends, 5, 1000, 900); err != nil || !ok || n != 1 {
		t.Fatalf("other count in the same window: %v %d %v", ok, n, err)
	}
	if err := ReleaseLinkFail(ctx, q, link); err != nil {
		t.Fatal(err)
	}
	if n, _, err := LinkDailyCount(ctx, q, link, CodeFails); err != nil || n != 1 {
		t.Fatalf("released: %d %v", n, err)
	}
	// A new window starts the count, and the other one, over.
	if ok, n, err := AddLinkDaily(ctx, q, link, CodeFails, 2, 2000, 1000); err != nil || !ok || n != 1 {
		t.Fatalf("new window: %v %d %v", ok, n, err)
	}
	if n, w, err := LinkDailyCount(ctx, q, link, CodeSends); err != nil || n != 0 || w != 2000 {
		t.Fatalf("other count reset: %d %d %v", n, w, err)
	}
	if ok, n, err := AddLinkDaily(ctx, q, addr, CodeSends, 1, 1000, 900); err != nil || !ok || n != 1 {
		t.Fatalf("address: %v %d %v", ok, n, err)
	}
	if ok, _, err := AddLinkDaily(ctx, q, addr, CodeSends, 1, 1000, 900); err != nil || ok {
		t.Fatalf("address at cap: %v %v", ok, err)
	}
	if ok, n, err := AddLinkDaily(ctx, q, AddressCounterOf("url1", "nobody@x.test"), CodeSends, 1, 1000, 900); err != nil || !ok || n != 0 {
		t.Fatalf("unlisted address counts as added: %v %d %v", ok, n, err)
	}
	if _, _, err := LinkDailyCount(ctx, q, AddressCounterOf("url1", "nobody@x.test"), CodeSends); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no row: %v", err)
	}
	if _, _, err := AddLinkDaily(ctx, q, link, CodeCount("password; --"), 1, 1, 1); err == nil {
		t.Fatal("unknown count accepted")
	}
	if _, _, err := LinkDailyCount(ctx, q, link, CodeCount("id")); err == nil {
		t.Fatal("unknown count read")
	}
	if _, _, err := AddLinkDaily(ctx, q, LinkCounter{}, CodeFails, 1, 1, 1); err == nil {
		t.Fatal("empty counter accepted")
	}
	if err := ReleaseLinkFail(ctx, q, LinkCounter{}); err == nil {
		t.Fatal("empty counter released")
	}
	if n, _, err := LinkDailyCount(ctx, q, LinkCounterOf("url2"), CodeFails); err != nil || n != 0 {
		t.Fatalf("other link's count untouched: %d %v", n, err)
	}
}
