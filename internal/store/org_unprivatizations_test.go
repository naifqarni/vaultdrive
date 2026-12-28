package store

import (
	"context"
	"errors"
	"testing"
)

func TestOrgUnprivatizations(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO organizations(id, created, private_key, token, fingerprint_signature) VALUES('o1',0,'okey','otok','fp')`,
		`INSERT INTO organizations(id, created) VALUES('o2',0)`,
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0), ('u2','u2','','','',0,0)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a1b','u1','second@x',2), ('a1a','u1','first@x',1), ('a2','u2','two@x',1)`,
		`INSERT INTO org_members(id, org_id, user_id, role, private, created) VALUES('m1','o1','u1',1,1,0), ('m2','o1','u2',1,0,0)`,
		`INSERT INTO user_keys(id, user_id, private_key, is_primary, active) VALUES('k1','u1','pk1',1,1), ('k1old','u1','pk0',0,0), ('k2','u2','pk2',1,1)`,
		`INSERT INTO address_keys(id, address_id, private_key, public_key, token, signature, is_primary) VALUES('ak1','a1a','pk','pub','t1','s',1), ('ak2','a2','pk','pub','t2','s',1)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if e, err := FirstAddressEmail(ctx, q, "u1"); err != nil || e != "first@x" {
		t.Fatalf("first address: %q %v", e, err)
	}
	if e, err := FirstAddressEmail(ctx, q, "nope"); err != nil || e != "" {
		t.Fatalf("no address: %q %v", e, err)
	}
	for org, want := range map[string]bool{"o1": true, "o2": false, "nope": false} {
		if has, err := OrgHasKey(ctx, q, org); err != nil || has != want {
			t.Fatalf("%s has key %v, want %v (%v)", org, has, want, err)
		}
	}
	if _, ok, err := GetUnprivatization(ctx, q, "m1"); err != nil || ok {
		t.Fatalf("no request yet: %v %v", ok, err)
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	req := UnprivatizationRequest{MemberID: "m1", State: 1, AdminEmail: "admin@x", InvitationEmail: "first@x", InvitationData: "d", Signature: "s"}
	if err := PutUnprivatizationRequest(gone, q, req, 1); err != nil {
		t.Fatalf("request after cancel: %v", err)
	}
	if err := AnswerUnprivatization(ctx, q, "m1", 2, `["k"]`, "act"); err != nil {
		t.Fatal(err)
	}
	if u, ok, err := GetUnprivatization(ctx, q, "m1"); err != nil || !ok || u.State != 2 || u.PrivateKeys.String != `["k"]` || u.ActivationToken.String != "act" {
		t.Fatalf("answered: %+v %v %v", u, ok, err)
	}
	req.InvitationData = "d2"
	if err := PutUnprivatizationRequest(ctx, q, req, 2); err != nil {
		t.Fatal(err)
	}
	if u, _, err := GetUnprivatization(ctx, q, "m1"); err != nil || u.State != 1 || u.PrivateKeys.Valid || u.ActivationToken.Valid || u.InvitationData.String != "d2" {
		t.Fatalf("a new request clears the answer: %+v %v", u, err)
	}
	if k, fp, err := OrgKeyAndFingerprint(ctx, q, "o1"); err != nil || k.String != "okey" || fp.String != "fp" {
		t.Fatalf("org key: %v %v %v", k, fp, err)
	}
	if n, err := ActiveUserKeyCount(ctx, q, "u1"); err != nil || n != 1 {
		t.Fatalf("active keys: %d %v", n, err)
	}
	if keys, err := ActiveUserKeys(ctx, q, "u1"); err != nil || len(keys) != 1 || keys[0].ID != "k1" {
		t.Fatalf("active keys: %+v %v", keys, err)
	}
	if err := DeclineUnprivatization(ctx, q, "m2"); err != nil {
		t.Fatal(err)
	}
	if err := PutUnprivatizationRequest(ctx, q, UnprivatizationRequest{MemberID: "m2", State: 1}, 1); err != nil {
		t.Fatal(err)
	}
	if err := DeclineUnprivatization(ctx, q, "m2"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := GetUnprivatization(ctx, q, "m2"); !ok {
		t.Fatal("a managed member declined a request")
	}
	if err := DeclineUnprivatization(ctx, q, "m1"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := GetUnprivatization(ctx, q, "m1"); ok {
		t.Fatal("a private member could not decline")
	}
	if n, err := MissingOrgKeyCopies(ctx, q, "u2"); err != nil || n != 1 {
		t.Fatalf("missing copies: %d %v", n, err)
	}
	if made, err := MakePrivateIfNoOrgCopies(ctx, q, "m2", "u2"); err != nil || !made {
		t.Fatalf("made private: %v %v", made, err)
	}
	if err := SetMemberPrivate(ctx, q, "m2", 0); err != nil {
		t.Fatal(err)
	}
	for _, tok := range []string{"a", "b"} {
		if err := PutOrgMemberKey(ctx, q, "k2", "opk", tok); err != nil {
			t.Fatal(err)
		}
	}
	if n, _ := MissingOrgKeyCopies(ctx, q, "u2"); n != 0 {
		t.Fatalf("copies still missing: %d", n)
	}
	if made, err := MakePrivateIfNoOrgCopies(ctx, q, "m2", "u2"); err != nil || made {
		t.Fatalf("made private though the organization holds a copy: %v %v", made, err)
	}
	if tok, err := UserAddressKeyToken(ctx, q, "u1", "ak1"); err != nil || tok.String != "t1" {
		t.Fatalf("token: %v %v", tok, err)
	}
	if _, err := UserAddressKeyToken(ctx, q, "u1", "ak2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("someone else's address key: %v", err)
	}
	if err := SetAddressKeyToken(ctx, q, "ak1", "t1b"); err != nil {
		t.Fatal(err)
	}
	if tok, _ := UserAddressKeyToken(ctx, q, "u1", "ak1"); tok.String != "t1b" {
		t.Fatalf("token not replaced: %v", tok)
	}
	if tok, err := PasswordlessOrgToken(ctx, q, "o1"); err != nil || tok != "otok" {
		t.Fatalf("passwordless token: %q %v", tok, err)
	}
	if _, err := PasswordlessOrgToken(ctx, q, "o2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no token: %v", err)
	}
	if err := DeleteUnprivatization(ctx, q, "m2"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := GetUnprivatization(ctx, q, "m2"); ok {
		t.Fatal("request not deleted")
	}
}
