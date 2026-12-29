package store

import (
	"context"
	"testing"
)

func TestSignup(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	// Writes go through even when the request has gone away.
	if err := AddSignupUser(cctx, q, SignupUser{ID: "u1", Name: "alice", DisplayName: "alice", Salt: []byte("s"), Verifier: []byte("v"), MaxSpace: 5, Created: 1}); err != nil {
		t.Fatal(err)
	}
	if err := AddSignupUser(ctx, q, SignupUser{ID: "u2", Name: "bob@x.test", DisplayName: "bob", Salt: []byte("s"), Verifier: []byte("v"), Created: 1}); err != nil {
		t.Fatal(err)
	}
	if err := AddSignupUser(ctx, q, SignupUser{ID: "u3", Name: "alice", Salt: []byte{}, Verifier: []byte{}}); !IsUniqueViolation(err) {
		t.Fatalf("same name again: %v", err)
	}
	var salt string
	var space int64
	if err := q.QueryRowContext(ctx, `SELECT key_salt, max_space FROM users WHERE id='u1'`).Scan(&salt, &space); err != nil || salt != "" || space != 5 {
		t.Fatalf("stored user: %q %d %v", salt, space, err)
	}
	var names []string
	if err := EachPlainUserName(ctx, q, func(n string) bool { names = append(names, n); return true }); err != nil || len(names) != 1 || names[0] != "alice" {
		t.Fatalf("plain names: %v %v", names, err)
	}
	calls := 0
	if err := AddSignupUser(ctx, q, SignupUser{ID: "u4", Name: "carol", Salt: []byte{}, Verifier: []byte{}}); err != nil {
		t.Fatal(err)
	}
	if err := EachPlainUserName(ctx, q, func(string) bool { calls++; return false }); err != nil || calls != 1 {
		t.Fatalf("stop early: %d %v", calls, err)
	}

	if name, n, err := UserNameAndAddressCount(ctx, q, "u1"); err != nil || name != "alice" || n != 0 {
		t.Fatalf("before address: %q %d %v", name, n, err)
	}
	if err := AddFirstAddress(cctx, q, "a1", "u1", "alice@x.test"); err != nil {
		t.Fatal(err)
	}
	if name, n, err := UserNameAndAddressCount(ctx, q, "u1"); err != nil || name != "alice" || n != 1 {
		t.Fatalf("after address: %q %d %v", name, n, err)
	}
	if _, _, err := UserNameAndAddressCount(ctx, q, "nobody"); err == nil {
		t.Fatal("no such account")
	}
	if ok, err := AddressTaken(ctx, q, "alice@x.test"); err != nil || !ok {
		t.Fatalf("taken: %v %v", ok, err)
	}
	if ok, err := AddressTaken(ctx, q, "carol@x.test"); err != nil || ok {
		t.Fatalf("free address: %v %v", ok, err)
	}

	if n, err := AddressKeyVersionCount(ctx, q, "a1", 4); err != nil || n != 0 {
		t.Fatalf("no keys: %d %v", n, err)
	}
	for _, k := range []NewAddressKey{
		{ID: "k1", AddressID: "a1", PrivateKey: "p", PublicKey: "pub", Token: "t", Signature: "s", Primary: 1, Version: 4},
		{ID: "k2", AddressID: "a1", PrivateKey: "p", PublicKey: "pub", Token: "t", Signature: "s", Primary: 1, Version: 6},
	} {
		if err := AddAddressKey(cctx, q, k); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := AddressKeyVersionCount(ctx, q, "a1", 4); err != nil || n != 1 {
		t.Fatalf("v4 keys: %d %v", n, err)
	}
	if err := ClearPrimaryAddressKey(cctx, q, "a1", 4); err != nil {
		t.Fatal(err)
	}
	var p4, p6 int
	if err := q.QueryRowContext(ctx, `SELECT (SELECT is_primary FROM address_keys WHERE id='k1'), (SELECT is_primary FROM address_keys WHERE id='k2')`).Scan(&p4, &p6); err != nil || p4 != 0 || p6 != 1 {
		t.Fatalf("only the v4 primary is cleared: %d %d %v", p4, p6, err)
	}

	for _, s := range []string{
		`INSERT INTO organizations(id, name, created) VALUES('o1','Acme',0), ('o3','Solo',0)`,
		`INSERT INTO org_members(id, org_id, user_id, role, private, created) VALUES('m1','o1','u1',1,0,0), ('m3','o3','u4',1,1,0), ('m4','o1','u2',1,0,0)`,
		`INSERT INTO org_unprivatizations(member_id, state, admin_email, invitation_email, created) VALUES('m1',2,'','',0), ('m4',1,'','',0), ('m3',2,'','',0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	if managed, ready, err := ManagedKeySetup(ctx, q, "u1", 2); err != nil || managed != 1 || ready != 1 {
		t.Fatalf("u1: %d %d %v", managed, ready, err)
	}
	if managed, ready, err := ManagedKeySetup(ctx, q, "u2", 2); err != nil || managed != 1 || ready != 0 {
		t.Fatalf("u2: %d %d %v", managed, ready, err)
	}
	if managed, ready, err := ManagedKeySetup(ctx, q, "u4", 2); err != nil || managed != 0 || ready != 0 {
		t.Fatalf("u4: %d %d %v", managed, ready, err)
	}
}
