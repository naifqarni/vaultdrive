package store

import (
	"context"
	"errors"
	"testing"
)

func TestOrgOrganizations(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',5,0), ('u2','u2','','','',0,0)`,
		`INSERT INTO addresses(id, user_id, email, ord, unvouched) VALUES('a1','u1','a@x',1,0), ('a2','u1','b@x',2,0)`,
		`INSERT INTO password_reset_codes(user_id, code_hash, created, expires) VALUES('u1','c',0,9999999999)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if _, err := FindOrgMembership(ctx, q, "u1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no org yet: %v", err)
	}
	created, err := CreateOwnOrg(ctx, q, "o1", "m1", "u1", 2, 1, 7)
	if err != nil || !created {
		t.Fatalf("create: %v %v", created, err)
	}
	// A second request for the same user makes nothing and leaves no org behind.
	created, err = CreateOwnOrg(ctx, q, "o2", "m2", "u1", 2, 1, 8)
	if err != nil || created {
		t.Fatalf("second create: %v %v", created, err)
	}
	var n int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM organizations WHERE id='o2'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("o2 left behind: %d %v", n, err)
	}
	m, err := FindOrgMembership(ctx, q, "u1")
	if err != nil || m.OrgID != "o1" || m.MemberID != "m1" || m.Role != 2 || !m.Owner || m.Created != 7 || m.State != 1 || m.Private != 1 {
		t.Fatalf("membership: %+v %v", m, err)
	}
	if err := SetOrgName(ctx, q, "o1", "Acme"); err != nil {
		t.Fatal(err)
	}
	name, hasKey, err := OrgNameAndKey(ctx, q, "o1")
	if err != nil || name != "Acme" || hasKey {
		t.Fatalf("name: %q %v %v", name, hasKey, err)
	}
	if _, _, err := OrgNameAndKey(ctx, q, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing org: %v", err)
	}
	if n, err := OrgAddressCount(ctx, q, "o1"); err != nil || n != 2 {
		t.Fatalf("addresses: %d %v", n, err)
	}
	if n, err := OrgUsedSpace(ctx, q, "o1"); err != nil || n != 0 {
		t.Fatalf("used: %d %v", n, err)
	}
	k, err := GetOrgKeyInfo(ctx, q, "o1")
	if err != nil || k.PrivateKey.Valid || !k.Passwordless { // new organizations start passwordless
		t.Fatalf("key: %+v %v", k, err)
	}
	if _, err := GetOrgKeyInfo(ctx, q, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing key: %v", err)
	}
	if _, err := GetMemberKeyCopy(ctx, q, "m1"); err != nil {
		t.Fatal(err)
	}
	if _, err := GetMemberKeyCopy(ctx, q, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing copy: %v", err)
	}
	if others, err := OrgWithOthers(ctx, q, "o1"); err != nil || others {
		t.Fatalf("solo org: %v %v", others, err)
	}
	if _, err := q.ExecContext(ctx, `UPDATE organizations SET private_key='k' WHERE id='o1'`); err != nil {
		t.Fatal(err)
	}
	if others, err := OrgWithOthers(ctx, q, "o1"); err != nil || !others {
		t.Fatalf("keyed org: %v %v", others, err)
	}
	r, err := GetOrgSettingsRow(ctx, q, "o1")
	if err != nil || r.LogoID.Valid {
		t.Fatalf("settings: %+v %v", r, err)
	}
	if u, err := OrgAccountUsers(ctx, q, "o1"); err != nil || len(u) != 1 || u[0] != "u1" {
		t.Fatalf("users: %v %v", u, err)
	}
	// Writes still run after the request is cancelled.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := VoidOrgResetCodes(cctx, q, "o1"); err != nil {
		t.Fatal(err)
	}
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM password_reset_codes`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("codes left: %d %v", n, err)
	}
	if err := KeepGuestTenant(cctx, q, "u2"); err != nil {
		t.Fatal(err)
	}
}
