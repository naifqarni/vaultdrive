package store

import (
	"context"
	"errors"
	"sort"
	"testing"
)

func TestOrgDetach(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO organizations(id, created, private_key) VALUES('o1',0,'okey')`,
		`INSERT INTO organizations(id, created) VALUES('o2',0)`,
		`INSERT INTO org_domains(org_id, domain, created, verified) VALUES('o1','Corp.x',0,1), ('o2','other.x',0,0)`,
		`INSERT INTO sso_providers(org_id, domain, issuer, client_id, client_secret, created) VALUES('o1','sso.x','i','c','s',0)`,
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','Me@home.x','','','',0,0), ('u2','u2','','','',0,0)`,
		`INSERT INTO addresses(id, user_id, email, ord, unvouched) VALUES('a0','u1','me@home.x',1,0), ('a1','u1','me@corp.x',2,0),
			('a2','u1','guest:o1:me@x',3,0), ('a3','u1','left:old:me@x',4,0), ('a4','u1','out@else.x',5,1), ('b1','u2','b@x',1,0)`,
		`INSERT INTO address_keys(id, address_id, private_key, public_key, token, signature, is_primary) VALUES
			('k0','a0','pk','pub','t0','s',1), ('k1','a1','pk','pub','t1','s',1), ('kb','b1','pk','pub','tb','s',1)`,
		`INSERT INTO org_address_keys(key_id, org_signature) VALUES('k1','sig'), ('kb','sig')`,
		`INSERT INTO user_keys(id, user_id, private_key, is_primary) VALUES('uk1','u1','pk',1), ('ukb','u2','pk',1)`,
		`INSERT INTO org_member_keys(key_id, org_private_key, org_token) VALUES('uk1','opk','t'), ('ukb','opk','t')`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	d, err := OrgSignInDomains(ctx, q, "o1")
	sort.Strings(d)
	if err != nil || len(d) != 2 || d[0] != "Corp.x" || d[1] != "sso.x" {
		t.Fatalf("domains: %v %v", d, err)
	}
	addrs, err := DetachableAddresses(ctx, q, "u1")
	if err != nil || len(addrs) != 2 {
		t.Fatalf("detachable: %+v %v", addrs, err)
	}
	for _, a := range addrs {
		if ok := a.ID == "a1" || (a.ID == "a4" && a.Unvouched); !ok {
			t.Fatalf("not detachable: %+v", a)
		}
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if err := DetachAddress(gone, q, "a1", "left:a1:me@corp.x"); err != nil {
		t.Fatalf("detach after cancel: %v", err)
	}
	var email string
	var ord, unvouched int
	if err := q.QueryRowContext(ctx, `SELECT email, ord, unvouched FROM addresses WHERE id='a1'`).Scan(&email, &ord, &unvouched); err != nil ||
		email != "left:a1:me@corp.x" || ord != 100002 || unvouched != 1 {
		t.Fatalf("detached: %q %d %d %v", email, ord, unvouched, err)
	}
	if k, err := OrgPrivateKey(ctx, q, "o1"); err != nil || k.String != "okey" {
		t.Fatalf("org key: %v %v", k, err)
	}
	if k, err := OrgPrivateKey(ctx, q, "o2"); err != nil || k.Valid {
		t.Fatalf("no key: %v %v", k, err)
	}
	if _, err := OrgPrivateKey(ctx, q, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no organization: %v", err)
	}
	toks, err := UserAddressKeyTokens(ctx, q, "u1")
	if err != nil || len(toks) != 2 {
		t.Fatalf("tokens (not someone else's): %+v %v", toks, err)
	}
	if err := ReplaceAddressKey(ctx, q, "k0", "pk2", "t0b", "s2"); err != nil {
		t.Fatal(err)
	}
	var pk, tok, sig string
	if err := q.QueryRowContext(ctx, `SELECT private_key, token, signature FROM address_keys WHERE id='k0'`).Scan(&pk, &tok, &sig); err != nil ||
		pk != "pk2" || tok != "t0b" || sig != "s2" {
		t.Fatalf("replaced: %q %q %q %v", pk, tok, sig, err)
	}
	if err := DropOrgKeyCopies(ctx, q, "u1"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := q.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM org_member_keys) + (SELECT COUNT(*) FROM org_address_keys)`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("copies left: %d, want only the other account's 2 (%v)", n, err)
	}
}
