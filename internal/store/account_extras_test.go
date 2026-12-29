package store

import (
	"context"
	"errors"
	"testing"
)

func TestAccountExtras(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES
			('u1','a@x.test','','','',0,0), ('u2','bob','','','',0,0)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a1','u1','a@x',1), ('a2','u1','b@x',2), ('a3','u1','c@x',3), ('a9','u2','z@x',1)`,
		`INSERT INTO user_keys(id, user_id, private_key, is_primary, active, old_key_salt) VALUES
			('k1','u1','pk1',1,1,''), ('k0','u1','pk0',0,0,'old'), ('k9','u2','pk9',1,0,'')`,
		`INSERT INTO address_keys(id, address_id, private_key, public_key, token, signature, is_primary) VALUES
			('ak1','a1','p','pub1','','',1), ('ak2','a1','p','pub2','','',0), ('ak3','a2','p','pub3','','',1), ('ak9','a9','p','pub9','','',1)`,
		`INSERT INTO inactive_address_keys(key_id, by_reset) VALUES('ak1',1), ('ak2',0), ('ak9',1)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if ok, err := HasAddress(ctx, q, "u1", "a1"); err != nil || !ok {
		t.Fatalf("own address: %v %v", ok, err)
	}
	if ok, _ := HasAddress(ctx, q, "u1", "a9"); ok {
		t.Fatal("someone else's address")
	}
	name, sig := "Alice", "-- A"
	if err := SetAddressSettings(cctx, q, "a1", &name, nil); err != nil {
		t.Fatal(err)
	}
	if err := SetAddressSettings(cctx, q, "a1", nil, &sig); err != nil {
		t.Fatal(err)
	}
	var dn, sg string
	if err := q.QueryRowContext(ctx, `SELECT display_name, signature FROM address_settings WHERE address_id='a1'`).Scan(&dn, &sg); err != nil || dn != name || sg != sig {
		t.Fatalf("address settings: %q %q %v", dn, sg, err)
	}
	if pk, a, err := OwnUserKey(ctx, q, "u1", "k0"); err != nil || pk != "pk0" || a != 0 {
		t.Fatalf("own key: %s %d %v", pk, a, err)
	}
	if _, _, err := OwnUserKey(ctx, q, "u1", "k9"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("someone else's key: %v", err)
	}
	if err := ReactivateUserKey(cctx, q, "u1", "k9", "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("reactivated someone else's key: %v", err)
	}
	if err := ReactivateUserKey(cctx, q, "u1", "k1", "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("reactivated an active key: %v", err)
	}
	if err := ReactivateUserKey(cctx, q, "u1", "k0", "new"); err != nil {
		t.Fatal(err)
	}
	if pk, a, _ := OwnUserKey(ctx, q, "u1", "k0"); pk != "new" || a != 1 {
		t.Fatalf("reactivated: %s %d", pk, a)
	}
	off, err := AddressKeysOffByReset(ctx, q, "u1")
	if err != nil || len(off) != 1 || off[0] != (ResetAddressKey{"ak1", "a1", "pub1"}) {
		t.Fatalf("off by reset: %v %v", off, err)
	}
	if _, _, err := VerifiedEpoch(ctx, q, "a1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no epoch: %v", err)
	}
	for _, d := range []string{"d1", "d2"} {
		if err := SetVerifiedEpoch(cctx, q, "a1", d, "s"+d); err != nil {
			t.Fatal(err)
		}
	}
	if d, s, err := VerifiedEpoch(ctx, q, "a1"); err != nil || d != "d2" || s != "sd2" {
		t.Fatalf("epoch: %s %s %v", d, s, err)
	}
	if _, err := UserSettingsData(ctx, q, "u1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no settings: %v", err)
	}
	for _, d := range []string{`{"a":1}`, `{"a":2}`} {
		if err := SaveUserSettingsData(cctx, q, "u1", d); err != nil {
			t.Fatal(err)
		}
	}
	if d, err := UserSettingsData(ctx, q, "u1"); err != nil || d != `{"a":2}` {
		t.Fatalf("settings: %s %v", d, err)
	}
	if err := SetUserName(cctx, q, "u1", "alice"); err != nil {
		t.Fatal(err)
	}
	if n, _ := UserName(ctx, q, "u1"); n != "alice" {
		t.Fatalf("name: %s", n)
	}
	if n, err := AddressKeyCount(ctx, q, "u1", "a1"); err != nil || n != 2 {
		t.Fatalf("key count: %d %v", n, err)
	}
	if n, _ := AddressKeyCount(ctx, q, "u1", "a9"); n != 0 {
		t.Fatalf("someone else's address keys: %d", n)
	}
	order := func() []string {
		ids, err := strings1(ctx, q, `SELECT id FROM addresses WHERE user_id='u1' ORDER BY ord`)
		if err != nil {
			t.Fatal(err)
		}
		return ids
	}
	try := func(ids ...string) bool {
		tx, err := st.DB.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		ok, err := OrderAddresses(ctx, tx, "u1", ids)
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
		} else if err := tx.Rollback(); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !try("a3", "a1", "a2") {
		t.Fatal("refused a full list")
	}
	if got := order(); got[0] != "a3" || got[1] != "a1" || got[2] != "a2" {
		t.Fatalf("order: %v", got)
	}
	for _, bad := range [][]string{{"a1", "a2"}, {"a1", "a2", "a2"}, {"a2", "a2", "a1"}, {"a1", "a2", "a9"}} {
		if try(bad...) {
			t.Fatalf("accepted %v", bad)
		}
	}
	if got := order(); got[0] != "a3" || got[1] != "a1" || got[2] != "a2" {
		t.Fatalf("order changed by a refused list: %v", got)
	}
	if !try("a1", "a2", "a3") {
		t.Fatal("refused a second order")
	}
	// A negative place (left by the old reorder) doesn't block a new order.
	if _, err := q.ExecContext(ctx, `UPDATE addresses SET ord=-3 WHERE id='a3'`); err != nil {
		t.Fatal(err)
	}
	if !try("a2", "a3", "a1") {
		t.Fatal("refused a full list over a negative place")
	}
	var ords []string
	if ords, err = strings1(ctx, q, `SELECT id || ':' || ord FROM addresses WHERE user_id='u1' ORDER BY ord`); err != nil ||
		len(ords) != 3 || ords[0] != "a2:1" || ords[1] != "a3:2" || ords[2] != "a1:3" {
		t.Fatalf("places: %v %v", ords, err)
	}
}
