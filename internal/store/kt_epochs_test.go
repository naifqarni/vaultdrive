package store

import (
	"context"
	"errors"
	"testing"
)

func TestKTEpochs(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','alice','','','',0,1), ('u2','bob','','','',0,2)`,
		`INSERT INTO addresses(id, user_id, email, ord, unvouched) VALUES('a1','u1','a@x',1,0), ('a2','u2','b@x',1,0), ('a3','u2','guest:c@x',2,0), ('a4','u2','d@x',3,1)`,
		`INSERT INTO signed_key_lists(address_id, revision, data, signature, created) VALUES
			('a2','1','d21','s21',0), ('a1','1','d11','s11',0), ('a1','2','d12','s12',0), ('a3','1','g','g',0), ('a4','1','u','u',0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	if last, err := KTLastClaimed(ctx, q); err != nil || last.Valid {
		t.Fatalf("no epochs: %v %v", last, err)
	}
	if _, _, err := KTLatestEpoch(ctx, q); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no latest: %v", err)
	}
	if n, err := KTMaxEpoch(ctx, q); err != nil || n != 0 {
		t.Fatalf("max: %d %v", n, err)
	}
	p, err := KTPendingLists(ctx, q, "guest:%")
	if err != nil || len(p) != 3 || p[0].AddressID != "a1" || p[0].Revision != 1 || p[1].Revision != 2 || p[2].AddressID != "a2" {
		t.Fatalf("pending: %+v %v", p, err)
	}
	if _, err := KTHolder(ctx, q, "p1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no holder: %v", err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := ClaimKTIdentity(cctx, q, "p1", "a1", 1); err != nil {
		t.Fatal(err)
	}
	if err := ClaimKTIdentity(ctx, q, "p1", "a2", 1); err != nil {
		t.Fatal(err)
	}
	if h, err := KTHolder(ctx, q, "p1"); err != nil || h != "a1" {
		t.Fatalf("holder: %q %v", h, err)
	}
	if ok, err := AddressExists(ctx, q, "a1"); err != nil || !ok {
		t.Fatalf("exists: %v %v", ok, err)
	}
	if ok, _ := AddressExists(ctx, q, "a9"); ok {
		t.Fatal("no such address")
	}
	if err := AddKTEpochLists(cctx, q, 1, []KTEpochList{
		{AddressID: "a1", Revision: 1, Leaf: KTLeaf{Key: "k1", Value: "v1"}},
		{AddressID: "a1", Revision: 2, Leaf: KTLeaf{Key: "k2", Value: "v2"}},
		{AddressID: "gone", Revision: 1, Leaf: KTLeaf{Key: "k3", Value: "v3"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := AddKTEpoch(cctx, q, KTEpoch{ID: 1, TreeHash: "t", ChainHash: "c1", PrevChainHash: "c0", ClaimedTime: 10, CertificateIssuer: 2}); err != nil {
		t.Fatal(err)
	}
	var mins []string
	if mins, err = strings1(ctx, q, `SELECT address_id || ':' || revision || ':' || COALESCE(min_epoch_id::text,'-') || ':' || COALESCE(max_epoch_id::text,'-')
		FROM signed_key_lists ORDER BY address_id, revision`); err != nil {
		t.Fatal(err)
	}
	if want := "a1:1:1:1 a1:2:1:1 a2:1:-:- a3:1:-:- a4:1:-:-"; joinSpace(mins) != want {
		t.Fatalf("lists: %v", mins)
	}
	// A later epoch moves the latest list's max along, not the older one's.
	if err := AddKTEpochLists(ctx, q, 2, nil); err != nil {
		t.Fatal(err)
	}
	if mins, _ = strings1(ctx, q, `SELECT revision || ':' || max_epoch_id FROM signed_key_lists WHERE address_id='a1' ORDER BY revision`); joinSpace(mins) != "1:1 2:2" {
		t.Fatalf("max moved: %v", mins)
	}
	if err := AddKTEpoch(ctx, q, KTEpoch{ID: 2, TreeHash: "t2", ChainHash: "c2", PrevChainHash: "c1", ClaimedTime: 20}); err != nil {
		t.Fatal(err)
	}
	if id, chain, err := KTLatestEpoch(ctx, q); err != nil || id != 2 || chain != "c2" {
		t.Fatalf("latest: %d %q %v", id, chain, err)
	}
	if last, err := KTLastClaimed(ctx, q); err != nil || last.Int64 != 20 {
		t.Fatalf("claimed: %v %v", last, err)
	}
	if leaves, err := KTLeaves(ctx, q, 1); err != nil || len(leaves) != 3 {
		t.Fatalf("leaves: %v %v", leaves, err)
	}
	if k, err := KTLeafKind(ctx, q, "k1"); err != nil || k != 1 {
		t.Fatalf("kind: %d %v", k, err)
	}
	if _, err := KTLeafKind(ctx, q, "k9"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no leaf: %v", err)
	}
	if n, err := KTEpochCount(ctx, q, 1); err != nil || n != 1 {
		t.Fatalf("count: %d %v", n, err)
	}
	if es, err := KTEpochs(ctx, q, 0, 1, 1); err != nil || len(es) != 1 || es[0].ID != 1 || es[0].CertificateIssuer != 2 {
		t.Fatalf("page: %+v %v", es, err)
	}
	if _, err := GetKTEpoch(ctx, q, 9); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no epoch: %v", err)
	}
	if u, err := AddressUser(ctx, q, "a2"); err != nil || u != "u2" {
		t.Fatalf("address user: %q %v", u, err)
	}
	if _, err := AddressUser(ctx, q, "a9"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no address: %v", err)
	}
	if as, err := UserAddressEmails(ctx, q, "u2"); err != nil || len(as) != 3 {
		t.Fatalf("addresses: %v %v", as, err)
	}
}

func joinSpace(s []string) string {
	out := ""
	for i, v := range s {
		if i > 0 {
			out += " "
		}
		out += v
	}
	return out
}
