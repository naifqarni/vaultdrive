package store

import (
	"context"
	"errors"
	"testing"
)

func TestKeysPQC(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','alice','','','',0,0), ('u2','bob','','','',0,0)`,
		`INSERT INTO session_info(uid) VALUES('s1'), ('s2')`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a1','u1','a@x',1)`,
		`INSERT INTO user_keys(id, user_id, private_key, is_primary, key_version, active) VALUES
			('k1','u1','pk4',1,4,1), ('k2','u1','pk6',0,6,1), ('k3','u1','pk6off',0,6,0)`,
		`INSERT INTO address_keys(id, address_id, private_key, public_key, token, signature, is_primary, key_version) VALUES
			('ak1','a1','apk6','pub','tok','sig',1,6)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := OpenPQUpgrade(cctx, q, "s1", 100); err != nil {
		t.Fatal(err)
	}
	if err := InheritPQUpgrade(cctx, q, "s1", "s2"); err != nil {
		t.Fatal(err)
	}
	if u, err := PQUpgradeUntil(ctx, q, "s2"); err != nil || u != 100 {
		t.Fatalf("inherited: %d %v", u, err)
	}
	if err := InheritPQUpgrade(ctx, q, "gone", "s2"); err != nil {
		t.Fatal(err)
	}
	if u, err := PQUpgradeUntil(ctx, q, "s2"); err != nil || u != 0 {
		t.Fatalf("parent gone: %d %v", u, err)
	}
	if _, err := PQUpgradeUntil(ctx, q, "s9"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no session: %v", err)
	}
	if k, err := V6UserKeys(ctx, q, "u1"); err != nil || len(k) != 1 || k[0] != "pk6" {
		t.Fatalf("v6 user keys: %v %v", k, err)
	}
	if k, err := V6AddressKeys(ctx, q, "a1"); err != nil || len(k) != 1 {
		t.Fatalf("v6 address keys: %v %v", k, err)
	}
	if n, err := V6KeyCount(ctx, q, "u1"); err != nil || n != 3 {
		t.Fatalf("v6 count: %d %v", n, err)
	}
	if n, err := V6KeyCount(ctx, q, "u2"); err != nil || n != 0 {
		t.Fatalf("v6 count, none: %d %v", n, err)
	}
	if k, err := PrimaryUserKey(ctx, q, "u1"); err != nil || k != "pk4" {
		t.Fatalf("primary: %q %v", k, err)
	}
	if _, err := PrimaryUserKey(ctx, q, "u2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no primary: %v", err)
	}
	if err := AddUserKey(cctx, q, "k4", "u1", "pkn", true, 6); err != nil {
		t.Fatal(err)
	}
	if k, err := PrimaryUserKey(ctx, q, "u1"); err != nil || k != "pkn" {
		t.Fatalf("new primary: %q %v", k, err)
	}
	if err := AddUserKey(ctx, q, "k5", "u1", "pkm", false, 4); err != nil {
		t.Fatal(err)
	}
	if k, _ := PrimaryUserKey(ctx, q, "u1"); k != "pkn" {
		t.Fatalf("a non-primary key took over: %q", k)
	}
	if err := KeepTokenBeforeUpgrade(cctx, q, "u1", "ak1"); err != nil {
		t.Fatal(err)
	}
	if ok, err := SetMemberAddressKeyToken(ctx, q, "u1", "ak1", "tok2", "sig2"); err != nil || !ok {
		t.Fatalf("set token: %v %v", ok, err)
	}
	var before, sig string
	if err := q.QueryRowContext(ctx, `SELECT token_before_upgrade, signature_before_upgrade FROM address_keys WHERE id='ak1'`).Scan(&before, &sig); err != nil ||
		before != "tok" || sig != "sig" {
		t.Fatalf("kept: %q %q %v", before, sig, err)
	}
	if err := KeepTokenBeforeUpgrade(ctx, q, "u1", "ak9"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing key: %v", err)
	}
	if err := KeepTokenBeforeUpgrade(ctx, q, "u2", "ak1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("someone else's key: %v", err)
	}
}
