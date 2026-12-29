package store

import (
	"context"
	"errors"
	"testing"
)

func TestAddressKeyActions(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','a','','','',0,0), ('u2','b','','','',0,0)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a1','u1','a@x',1), ('a2','u2','b@x',1)`,
		`INSERT INTO address_keys(id, address_id, private_key, public_key, token, signature, is_primary, key_version, flags) VALUES
			('k1','a1','p','pub','','',1,4,3), ('k2','a1','p','pub','','',0,4,3), ('k6','a1','p','pub','','',1,6,3), ('k9','a2','p','pub','','',1,4,3)`,
		`INSERT INTO inactive_address_keys(key_id, by_reset) VALUES('k2',0)`,
		`INSERT INTO org_address_keys(key_id, org_signature) VALUES('k2','sig')`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	if k, err := OwnAddressKeyState(ctx, q, "u1", "k1"); err != nil || k != (AddressKeyState{AddressID: "a1", Primary: true, Active: true, Flags: 3}) {
		t.Fatalf("k1: %+v %v", k, err)
	}
	if k, err := OwnAddressKeyState(ctx, q, "u1", "k2"); err != nil || k.Primary || k.Active {
		t.Fatalf("k2: %+v %v", k, err)
	}
	if _, err := OwnAddressKeyState(ctx, q, "u1", "k9"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("someone else's key: %v", err)
	}
	// Writes go through even when the request has gone away.
	if err := MakeAddressKeyPrimary(cctx, q, "a1", "k2"); err != nil {
		t.Fatal(err)
	}
	primaries := map[string]int{}
	rows, err := q.QueryContext(ctx, `SELECT id, is_primary FROM address_keys`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		var p int
		if err := rows.Scan(&id, &p); err != nil {
			t.Fatal(err)
		}
		primaries[id] = p
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	if primaries["k1"] != 0 || primaries["k2"] != 1 || primaries["k6"] != 1 || primaries["k9"] != 1 {
		t.Fatalf("one primary per version and address: %v", primaries)
	}
	if err := SetAddressKeyFlags(cctx, q, "k1", 1); err != nil {
		t.Fatal(err)
	}
	if k, _ := OwnAddressKeyState(ctx, q, "u1", "k1"); k.Flags != 1 {
		t.Fatalf("flags: %+v", k)
	}
	if used, err := AddressKeyInUse(ctx, q, "k1"); err != nil || used {
		t.Fatalf("unused: %v %v", used, err)
	}
	for _, s := range []string{
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified) VALUES('v1','u1','s1',1,0,0)`,
		`INSERT INTO shares(id, volume_id, type, link_id, creator, address_id, address_key_id, key, passphrase, passphrase_sig, created) VALUES
			('s1','v1',1,'l1','a@x','a1','k1','','','',0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	if used, err := AddressKeyInUse(ctx, q, "k1"); err != nil || !used {
		t.Fatalf("share: %v %v", used, err)
	}
	if err := DeleteAddressKey(cctx, q, "k2"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := q.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM address_keys WHERE id='k2') + (SELECT COUNT(*) FROM inactive_address_keys WHERE key_id='k2') + (SELECT COUNT(*) FROM org_address_keys WHERE key_id='k2')`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("deleted with its marks: %d %v", n, err)
	}
}
