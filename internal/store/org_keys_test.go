package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestOrgKeys(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO organizations(id, created) VALUES('o1',0), ('o2',0)`,
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0), ('u2','u2','','','',0,0), ('u3','u3','','','',0,0)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a1','u1','one@x',0), ('a3','u3','three@x',0)`,
		`INSERT INTO org_members(id, org_id, user_id, role, private, created, org_key_state) VALUES
			('m1','o1','u1',2,0,0,1), ('m2','o1','u2',1,0,0,1), ('m3','o2','u3',2,0,0,1)`,
		`INSERT INTO org_members(id, org_id, role, private, created) VALUES('inv','o1',1,0,0)`,
		`INSERT INTO user_keys(id, user_id, private_key, is_primary) VALUES('k1','u1','pk',1), ('k3','u3','pk',1)`,
		`INSERT INTO org_member_keys(key_id, org_private_key, org_token) VALUES('k1','opk','old'), ('k3','opk','old')`,
		`INSERT INTO address_keys(id, address_id, private_key, public_key, token, signature, is_primary) VALUES
			('ak1','a1','pk','pub','t','s',1), ('ak3','a3','pk','pub','t','s',1)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if has, _, err := OrgKeyHeld(ctx, q, "o1"); err != nil || has {
		t.Fatalf("no key yet: %v %v", has, err)
	}
	if _, _, err := OrgKeyHeld(ctx, q, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing organization: %v", err)
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if err := SetOrgKey(gone, q, "o1", OrgKey{PrivateKey: "key", Token: "tok", Passwordless: true}); err != nil {
		t.Fatalf("key after cancel: %v", err)
	}
	if has, pl, err := OrgKeyHeld(ctx, q, "o1"); err != nil || !has || !pl {
		t.Fatalf("key set: %v %v %v", has, pl, err)
	}
	var sig, backup sql.NullString
	if err := q.QueryRowContext(ctx, `SELECT signature, backup_private_key FROM organizations WHERE id='o1'`).Scan(&sig, &backup); err != nil || sig.Valid || backup.Valid {
		t.Fatalf("empty fields stored as NULL: %v %v %v", sig, backup, err)
	}
	if tok, err := OrgToken(ctx, q, "o1"); err != nil || tok.String != "tok" {
		t.Fatalf("token: %v %v", tok, err)
	}
	if tok, err := OrgToken(ctx, q, "o2"); err != nil || tok.Valid {
		t.Fatalf("no token: %v %v", tok, err)
	}
	if err := SetOrgFingerprintSignature(ctx, q, "o1", "fp", "one@x"); err != nil {
		t.Fatal(err)
	}
	if err := SetOrgFingerprintSignature(ctx, q, "o2", "fp", "three@x"); err != nil {
		t.Fatal(err)
	}
	var fp sql.NullString
	if err := q.QueryRowContext(ctx, `SELECT fingerprint_signature FROM organizations WHERE id='o2'`).Scan(&fp); err != nil || fp.Valid {
		t.Fatalf("no fingerprint without a key: %v %v", fp, err)
	}
	if err := SetOrgKey(ctx, q, "o1", OrgKey{PrivateKey: "key2", Token: "tok2"}); err != nil {
		t.Fatal(err)
	}
	if err := q.QueryRowContext(ctx, `SELECT fingerprint_signature FROM organizations WHERE id='o1'`).Scan(&fp); err != nil || fp.Valid {
		t.Fatalf("new key clears the fingerprint: %v %v", fp, err)
	}
	if err := DropAdminKeyCopies(ctx, q, "o1", 3); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]int{"m1": 3, "m2": 0, "m3": 1} {
		if s, err := MemberKeyState(ctx, q, id); err != nil || s != want {
			t.Fatalf("%s state %d, want %d (%v)", id, s, want, err)
		}
	}
	if err := SetMemberKeyState(ctx, q, "m1", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := MemberKeyState(ctx, q, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing member: %v", err)
	}
	if err := SetMemberUserKeyToken(ctx, q, "u1", "k3", "stolen"); err != nil {
		t.Fatal(err)
	}
	if err := SetOrgMemberKeyToken(ctx, q, "o1", "k3", "stolen"); err != nil {
		t.Fatal(err)
	}
	var tok string
	if err := q.QueryRowContext(ctx, `SELECT org_token FROM org_member_keys WHERE key_id='k3'`).Scan(&tok); err != nil || tok != "old" {
		t.Fatalf("another organization's key changed: %q %v", tok, err)
	}
	if err := SetMemberUserKeyToken(ctx, q, "u1", "k1", "new"); err != nil {
		t.Fatal(err)
	}
	if err := q.QueryRowContext(ctx, `SELECT org_token FROM org_member_keys WHERE key_id='k1'`).Scan(&tok); err != nil || tok != "new" {
		t.Fatalf("own key: %q %v", tok, err)
	}
	if ours, err := SetMemberAddressKeyToken(ctx, q, "u1", "ak3", "x", "y"); err != nil || ours {
		t.Fatalf("someone else's address key: %v %v", ours, err)
	}
	if ours, err := SetMemberAddressKeyToken(ctx, q, "u1", "ak1", "x", "y"); err != nil || !ours {
		t.Fatalf("own address key: %v %v", ours, err)
	}
	for _, s := range []string{"first", "second"} {
		if err := PutOrgAddressSignature(ctx, q, "ak1", s); err != nil {
			t.Fatal(err)
		}
	}
	if err := q.QueryRowContext(ctx, `SELECT org_signature FROM org_address_keys WHERE key_id='ak1'`).Scan(&tok); err != nil || tok != "second" {
		t.Fatalf("signature replaced: %q %v", tok, err)
	}
	if e, err := OrgMemberAddressEmail(ctx, q, "o1", "a1"); err != nil || e != "one@x" {
		t.Fatalf("member address: %q %v", e, err)
	}
	if _, err := OrgMemberAddressEmail(ctx, q, "o1", "a3"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("address of another organization: %v", err)
	}
	if err := StoreAdminKeyCopy(ctx, q, "o1", AdminKeyCopy{MemberID: "m3", Token: "t", Signature: "s", State: 2}); err != nil {
		t.Fatal(err)
	}
	if s, _ := MemberKeyState(ctx, q, "m3"); s != 1 {
		t.Fatalf("member of another organization given a copy: %d", s)
	}
	if err := StoreAdminKeyCopy(ctx, q, "o1", AdminKeyCopy{MemberID: "m2", Token: "t", Signature: "s",
		SignatureEmail: sql.NullString{String: "one@x", Valid: true}, State: 2}); err != nil {
		t.Fatal(err)
	}
	var enc, sigAddr sql.NullString
	if err := q.QueryRowContext(ctx, `SELECT org_key_encryption_address_id, org_key_signature_address_id FROM org_members WHERE id='m2'`).Scan(&enc, &sigAddr); err != nil || enc.Valid || sigAddr.String != "one@x" {
		t.Fatalf("copy: %v %v %v", enc, sigAddr, err)
	}
	if uid, err := OrgMemberUserID(ctx, q, "o1", "m1"); err != nil || uid.String != "u1" {
		t.Fatalf("member account: %v %v", uid, err)
	}
	if uid, err := OrgMemberUserID(ctx, q, "o1", "inv"); err != nil || uid.Valid {
		t.Fatalf("invitation: %v %v", uid, err)
	}
	if _, err := OrgMemberUserID(ctx, q, "o1", "m3"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("member of another organization: %v", err)
	}
	if err := SetOrgBackupKey(ctx, q, "o1", "bk", "salt"); err != nil {
		t.Fatal(err)
	}
	if k, s, err := OrgBackupKey(ctx, q, "o1"); err != nil || k.String != "bk" || s.String != "salt" {
		t.Fatalf("backup: %v %v %v", k, s, err)
	}
	if k, _, err := OrgBackupKey(ctx, q, "o2"); err != nil || k.Valid {
		t.Fatalf("no backup: %v %v", k, err)
	}
}
