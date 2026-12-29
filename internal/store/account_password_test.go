package store

import (
	"context"
	"errors"
	"testing"
)

func TestAccountPasswordAndAddressKeys(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES
			('u1','alice','','','',0,42), ('u2','bob','','','',0,0)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a1','u1','a@x',0), ('a9','u2','b@x',0)`,
		`INSERT INTO address_keys(id, address_id, private_key, public_key, token, signature, is_primary) VALUES
			('k1','a1','p1','pub1','tok','sig',1), ('k2','a1','p2','pub2','','',0), ('k9','a9','p9','pub9','t9','s9',1)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := GrantPasswordScope(cctx, q, "s1", 100); err != nil {
		t.Fatal(err)
	}
	if err := GrantPasswordScope(cctx, q, "s1", 200); err != nil {
		t.Fatal(err)
	}
	if u, err := SessionScopeUntil(ctx, q, "s1"); err != nil || u != 200 {
		t.Fatalf("scope: %d %v", u, err)
	}
	if err := GrantTwoFactorScope(ctx, q, "s1", 200); err != nil {
		t.Fatal(err)
	}
	if err := LockSession(cctx, q, "s1"); err != nil {
		t.Fatal(err)
	}
	if u, _ := SessionScopeUntil(ctx, q, "s1"); u != 0 {
		t.Fatalf("password scope kept: %d", u)
	}
	if _, err := TwoFactorScopeUntil(ctx, q, "s1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second-factor scope kept: %v", err)
	}
	if err := SetSRPVerifier(cctx, q, "u1", []byte("s"), []byte("v")); err != nil {
		t.Fatal(err)
	}
	if s, v, err := UserSRP(ctx, q, "u1"); err != nil || string(s) != "s" || string(v) != "v" {
		t.Fatalf("srp: %q %q %v", s, v, err)
	}
	if c, err := UserCreated(ctx, q, "u1"); err != nil || c != 42 {
		t.Fatalf("created: %d %v", c, err)
	}
	if a, p, err := OwnAddressKey(ctx, q, "u1", "k1"); err != nil || a != "a1" || p != "pub1" {
		t.Fatalf("own key: %s %s %v", a, p, err)
	}
	if _, _, err := OwnAddressKey(ctx, q, "u1", "k9"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("someone else's key: %v", err)
	}
	if tok, err := OwnAddressKeyToken(ctx, q, "u1", "k2"); err != nil || tok != "" {
		t.Fatalf("token: %q %v", tok, err)
	}
	if _, err := OwnAddressKeyToken(ctx, q, "u1", "k9"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("someone else's token: %v", err)
	}
	if m, err := AddressKeyPrimaries(ctx, q, "u1", "a1"); err != nil || len(m) != 2 || !m["k1"] || m["k2"] {
		t.Fatalf("primaries: %v %v", m, err)
	}
	if m, _ := AddressKeyPrimaries(ctx, q, "u1", "a9"); len(m) != 0 {
		t.Fatalf("someone else's address: %v", m)
	}
	for _, active := range []bool{false, false, true, true} {
		if err := SetAddressKeyActive(cctx, q, "k2", active); err != nil {
			t.Fatal(err)
		}
		var n int
		if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM inactive_address_keys WHERE key_id='k2'`).Scan(&n); err != nil || (n == 1) == active {
			t.Fatalf("active=%v: %d %v", active, n, err)
		}
	}
	if err := RelockAddressKey(cctx, q, "u1", "k9", "x", "y", "z"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("relocked someone else's key: %v", err)
	}
	if err := RelockTokenlessAddressKey(cctx, q, "u1", "k1", "x", "y", "z"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("replaced a token as tokenless: %v", err)
	}
	if err := RelockTokenlessAddressKey(cctx, q, "u1", "k2", "np", "nt", "ns"); err != nil {
		t.Fatal(err)
	}
	if err := RelockTokenlessAddressKey(cctx, q, "u1", "k2", "x", "y", "z"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("tokenless twice: %v", err)
	}
	if err := RelockAddressKey(cctx, q, "u1", "k2", "np", "nt", "ns"); err != nil {
		t.Fatal(err)
	}
	var pk, tok string
	if err := q.QueryRowContext(ctx, `SELECT private_key, token FROM address_keys WHERE id='k2'`).Scan(&pk, &tok); err != nil || pk != "np" || tok != "nt" {
		t.Fatalf("relocked: %s %s %v", pk, tok, err)
	}
	if err := q.QueryRowContext(ctx, `SELECT private_key FROM address_keys WHERE id='k9'`).Scan(&pk); err != nil || pk != "p9" {
		t.Fatalf("someone else's key changed: %s %v", pk, err)
	}
}
