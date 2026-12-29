package store

import (
	"context"
	"errors"
	"testing"
)

func TestKeyLists(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','alice','','','',0,0)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a1','u1','a@x',1), ('a2','u1','b@x',2)`,
		`INSERT INTO address_keys(id, address_id, private_key, public_key, token, signature, is_primary, key_version, flags) VALUES
			('k1','a1','p','pub1','','',1,3,3), ('k2','a1','p','pub2','','',0,3,1)`,
		`INSERT INTO inactive_address_keys(key_id, by_reset) VALUES('k2',0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	keys, err := SKLKeys(ctx, q, "a1")
	if err != nil || len(keys) != 2 {
		t.Fatalf("keys: %v %v", keys, err)
	}
	for _, k := range keys {
		if (k.ID == "k1") != (k.Primary && k.Active && k.Flags == 3) || k.Version != 3 {
			t.Fatalf("key: %+v", k)
		}
	}
	if n, err := AddressKeysOn(ctx, q, "a2"); err != nil || n != 0 {
		t.Fatalf("no keys: %d %v", n, err)
	}
	if _, err := LatestSKL(ctx, q, "a1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no list: %v", err)
	}
	if rev, err := LatestSKLRevision(ctx, q, "a1"); err != nil || rev != 0 {
		t.Fatalf("no revision: %d %v", rev, err)
	}
	if e, err := NextKTEpoch(ctx, q); err != nil || e != 1 {
		t.Fatalf("epoch: %d %v", e, err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	for i, sig := range []string{"s1", "s2", "s3"} {
		if err := AddSKL(cctx, q, "a1", int64(i+1), "d", sig, 1, 0); err != nil {
			t.Fatal(err)
		}
	}
	if rev, err := LatestSKLRevision(ctx, q, "a1"); err != nil || rev != 3 {
		t.Fatalf("revision: %d %v", rev, err)
	}
	if l, err := LatestSKL(ctx, q, "a1"); err != nil || l.Revision != 3 || l.Signature != "s3" || !l.ExpectedMinEpoch.Valid || l.MinEpoch.Valid {
		t.Fatalf("latest: %+v %v", l, err)
	}
	if ls, err := SKLsAfter(ctx, q, "a1", 1, 1); err != nil || len(ls) != 1 || ls[0].Revision != 2 {
		t.Fatalf("after: %v %v", ls, err)
	}
	if used, err := SKLSignatureUsed(ctx, q, "a1", "s2"); err != nil || !used {
		t.Fatalf("used: %v %v", used, err)
	}
	if used, _ := SKLSignatureUsed(ctx, q, "a2", "s2"); used {
		t.Fatal("other address")
	}
	if err := SetSKLSignature(cctx, q, "a1", 3, "s4"); err != nil {
		t.Fatal(err)
	}
	if l, err := SKLAt(ctx, q, "a1", 3); err != nil || l.Signature != "s4" {
		t.Fatalf("at: %+v %v", l, err)
	}
	if err := SetSKLSignature(ctx, q, "a1", 9, "s5"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing revision: %v", err)
	}
	if _, err := SKLAt(ctx, q, "a2", 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing list: %v", err)
	}
}
