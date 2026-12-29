package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestSSOMembers(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES ('u1','alice','s','v','',0,1)`,
		`INSERT INTO organizations(id, name, created) VALUES('o1','Acme',0), ('o2','Ready',0)`,
		`UPDATE organizations SET private_key='k', fingerprint_signature='sig', fingerprint_signature_address='admin@acme.test' WHERE id='o2'`,
		`INSERT INTO org_members(id, org_id, user_id, role, state, private, created) VALUES ('m1','o1','u1',1,2,1,0)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a1','u1','alice@acme.test',1)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	if id, sso, err := SSOAccountByAddress(ctx, q, "alice@acme.test"); err != nil || id != "u1" || sso {
		t.Fatalf("by address: %q %v %v", id, sso, err)
	}
	if _, _, err := SSOAccountByAddress(ctx, q, "alice"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the name is no address: %v", err)
	}
	if s, err := OrgMemberState(ctx, q, "o1", "u1"); err != nil || s != 2 {
		t.Fatalf("state: %d %v", s, err)
	}
	if _, err := OrgMemberState(ctx, q, "o2", "u1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("not a member: %v", err)
	}
	if id, err := GetOrgIdentity(ctx, q, "o1"); err != nil || id.PrivateKey.Valid || id.FingerprintSignature.Valid {
		t.Fatalf("not set up: %+v %v", id, err)
	}
	if id, err := GetOrgIdentity(ctx, q, "o2"); err != nil || id.PrivateKey.String != "k" || id.FingerprintSignatureAddress.String != "admin@acme.test" {
		t.Fatalf("set up: %+v %v", id, err)
	}

	if _, err := GetOrgIdentity(ctx, q, "o9"); !errors.Is(err, sql.ErrNoRows) || errors.Is(err, ErrNotFound) {
		t.Fatalf("a missing organization stays a plain ErrNoRows (a 500, not a 2501): %v", err)
	}

	a := NewSSOAccount{UserID: "u2", MemberID: "m2", OrgID: "o2", Email: "bob@acme.test", DisplayName: "Bob", SRPSalt: []byte("salt"),
		SRPVerifier: []byte("verifier"), MaxSpace: 500, Role: 1}
	if err := CreateSSOAccount(ctx, q, a, 7); err != nil {
		t.Fatal(err)
	}
	if err := AddMemberAddress(ctx, q, "a2", "u2", "bob@acme.test", 1, false); err != nil {
		t.Fatal(err)
	}
	if err := AddMemberAddress(ctx, q, "a3", "u2", "bob@gmail.test", 2, true); err != nil {
		t.Fatal(err)
	}
	var unvouched int
	if err := q.QueryRowContext(ctx, `SELECT unvouched FROM addresses WHERE id='a3'`).Scan(&unvouched); err != nil || unvouched != 1 {
		t.Fatalf("unvouched: %d %v", unvouched, err)
	}
	if err := AddSSOUnprivatization(ctx, q, "m2", 0, "admin@acme.test", "bob@acme.test", 7); err != nil {
		t.Fatal(err)
	}
	var name, display string
	var sso, maxSpace int64
	if err := q.QueryRowContext(ctx, `SELECT name, display_name, sso, max_space FROM users WHERE id='u2'`).Scan(&name, &display, &sso, &maxSpace); err != nil ||
		name != "bob@acme.test" || display != "Bob" || sso != 1 || maxSpace != 500 {
		t.Fatalf("account: %q %q %d %d %v", name, display, sso, maxSpace, err)
	}
	var role, private, state, owner int
	if err := q.QueryRowContext(ctx, `SELECT role, private, state, owner FROM org_members WHERE id='m2'`).Scan(&role, &private, &state, &owner); err != nil ||
		role != 1 || private != 0 || state != 1 || owner != 0 {
		t.Fatalf("membership: %d %d %d %d %v", role, private, state, owner, err)
	}
	var admin, invited string
	var intent int
	if err := q.QueryRowContext(ctx, `SELECT admin_email, invitation_email, private_intent FROM org_unprivatizations WHERE member_id='m2'`).
		Scan(&admin, &invited, &intent); err != nil || admin != "admin@acme.test" || invited != "bob@acme.test" || intent != 0 {
		t.Fatalf("unprivatization: %q %q %d %v", admin, invited, intent, err)
	}
	if id, sso, err := SSOAccountByAddress(ctx, q, "bob@acme.test"); err != nil || id != "u2" || !sso {
		t.Fatalf("made: %q %v %v", id, sso, err)
	}
	if taken, err := LoginNameTaken(ctx, q, "bob@acme.test"); err != nil || !taken {
		t.Fatalf("name taken: %v %v", taken, err)
	}

	if err := ConvertToSSO(ctx, q, "u1", []byte("s2"), []byte("v2")); err != nil {
		t.Fatal(err)
	}
	var salt, verifier []byte
	var converted int
	if err := q.QueryRowContext(ctx, `SELECT sso, sso_converted, srp_salt, srp_verifier FROM users WHERE id='u1'`).Scan(&sso, &converted, &salt, &verifier); err != nil ||
		sso != 1 || converted != 1 || string(salt) != "s2" || string(verifier) != "v2" {
		t.Fatalf("converted: %d %d %q %q %v", sso, converted, salt, verifier, err)
	}
	if c, err := SSOConverted(ctx, q, "u1"); err != nil || !c {
		t.Fatalf("converted flag: %v %v", c, err)
	}
}
