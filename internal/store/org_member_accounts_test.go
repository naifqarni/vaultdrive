package store

import (
	"context"
	"errors"
	"testing"
)

func TestOrgMemberAccounts(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	if _, err := q.ExecContext(ctx, `INSERT INTO organizations(id, created) VALUES('o1',0)`); err != nil {
		t.Fatal(err)
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	m := NewMemberAccount{MemberID: "m1", UserID: "u1", OrgID: "o1", DisplayName: "Sam", SRPSalt: []byte("s"), SRPVerifier: []byte("v"),
		MaxSpace: 10, Role: 1, MaxVPN: 2, TemporaryPassword: true}
	if err := CreateMemberAccount(gone, q, m, 5); err != nil {
		t.Fatalf("create after cancel: %v", err)
	}
	var name string
	var temp, state int
	if err := q.QueryRowContext(ctx, `SELECT u.name, m.temporary_password, m.state FROM users u JOIN org_members m ON m.user_id=u.id WHERE u.id='u1'`).Scan(&name, &temp, &state); err != nil ||
		name != "member-m1" || temp != 1 || state != 1 {
		t.Fatalf("account: %q %d %d %v", name, temp, state, err)
	}
	if taken, err := LoginNameTaken(ctx, q, "member-m1"); err != nil || !taken {
		t.Fatalf("taken: %v %v", taken, err)
	}
	if taken, err := LoginNameTaken(ctx, q, "a@x"); err != nil || taken {
		t.Fatalf("free: %v %v", taken, err)
	}
	if ord, err := NextAddressOrd(ctx, q, "u1"); err != nil || ord != 1 {
		t.Fatalf("first ord: %d %v", ord, err)
	}
	if err := AddMemberAddress(ctx, q, "a1", "u1", "a@x", 1, true); err != nil {
		t.Fatal(err)
	}
	if err := AddMemberAddress(ctx, q, "a2", "u1", "a@x", 2, false); !IsUniqueViolation(err) {
		t.Fatalf("taken email: %v", err)
	}
	if err := AddMemberAddress(ctx, q, "a2", "u1", "b@x", 2, false); err != nil {
		t.Fatal(err)
	}
	if ord, err := NextAddressOrd(ctx, q, "u1"); err != nil || ord != 3 {
		t.Fatalf("next ord: %d %v", ord, err)
	}
	if err := RenameLogin(ctx, q, "u1", "a@x", "member-other"); err != nil {
		t.Fatal(err)
	}
	if err := RenameLogin(ctx, q, "u1", "a@x", "member-m1"); err != nil {
		t.Fatal(err)
	}
	if err := q.QueryRowContext(ctx, `SELECT name FROM users WHERE id='u1'`).Scan(&name); err != nil || name != "a@x" {
		t.Fatalf("login renamed only from the placeholder: %q %v", name, err)
	}
	for id, ord := range map[string]int{"a2": 1, "a1": 2} {
		if err := SetAddressOrd(ctx, q, "u1", id, ord); err != nil {
			t.Fatal(err)
		}
	}
	if err := SetAddressOrd(ctx, q, "u2", "a1", 2); !errors.Is(err, ErrNotFound) {
		t.Fatalf("someone else's address: %v", err)
	}
	if ids, _ := UserAddressIDsInOrder(ctx, q, "u1"); len(ids) != 2 || ids[0] != "a2" {
		t.Fatalf("order: %v", ids)
	}
	if n, err := UserKeyCount(ctx, q, "u1"); err != nil || n != 0 {
		t.Fatalf("no keys: %d %v", n, err)
	}
	if err := AddMemberUserKey(ctx, q, "k1", "u1", "pk", "opk", "otok"); err != nil {
		t.Fatal(err)
	}
	if keys, err := MemberUserKeys(ctx, q, "u1"); err != nil || len(keys) != 1 || keys[0].Primary != 1 || keys[0].OrgToken.String != "otok" {
		t.Fatalf("key: %+v %v", keys, err)
	}
	if p, err := MemberPrivate(ctx, q, "m1"); err != nil || p != 0 {
		t.Fatalf("private: %d %v", p, err)
	}
	if _, err := MemberPrivate(ctx, q, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing member: %v", err)
	}
	if err := SetKeySalt(ctx, q, "u1", "salt"); err != nil {
		t.Fatal(err)
	}
	if err := SetSRPVerifier(ctx, q, "u1", []byte("s2"), []byte("v2")); err != nil {
		t.Fatal(err)
	}
	var ks string
	var v []byte
	if err := q.QueryRowContext(ctx, `SELECT key_salt, srp_verifier FROM users WHERE id='u1'`).Scan(&ks, &v); err != nil || ks != "salt" || string(v) != "v2" {
		t.Fatalf("salt and verifier: %q %q %v", ks, v, err)
	}
	if err := AddOrgAddressSignature(ctx, q, "ak1", "sig"); err != nil {
		t.Fatal(err)
	}
	if s, err := OrgAddressSignature(ctx, q, "ak1"); err != nil || s != "sig" {
		t.Fatalf("signature: %q %v", s, err)
	}
}
