package store

import (
	"context"
	"errors"
	"testing"
)

func TestAccountDelete(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','test-a','','','',0,5), ('u2','Test-b','','','',0,5), ('u3','test-c','','','',0,50)`,
		`INSERT INTO organizations(id, name, created) VALUES('o1','one',0)`,
		`INSERT INTO org_members(id, org_id, user_id, role, private, created) VALUES('m1','o1','u1',2,0,0), ('m2','o1','u2',1,0,0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if org, member, err := AccountMembership(ctx, q, "u1"); err != nil || org != "o1" || member != "m1" {
		t.Fatalf("membership = %s %s %v", org, member, err)
	}
	if _, _, err := AccountMembership(ctx, q, "u3"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no membership: %v", err)
	}
	if n, err := OtherMemberCount(ctx, q, "o1", "m1"); err != nil || n != 1 {
		t.Fatalf("others = %d, %v", n, err)
	}
	if n, err := AccountMembershipCount(ctx, q, "u3"); err != nil || n != 0 {
		t.Fatalf("memberships = %d, %v", n, err)
	}
	if names, err := UserNamesLike(ctx, q, `test-%`, 10); err != nil || len(names) != 2 {
		t.Fatalf("names = %v, %v", names, err)
	}
	if names, err := UserNamesLike(ctx, q, `none%`, 10); err != nil || names == nil || len(names) != 0 {
		t.Fatalf("no names = %#v, %v", names, err)
	}
	if ids, err := OwnedIDs(ctx, q, `SELECT id FROM users WHERE id=? UNION SELECT user_id FROM org_members WHERE user_id=?`, "u1"); err != nil || len(ids) != 1 {
		t.Fatalf("owned = %v, %v", ids, err)
	}

	// Deletes go through even when the request has ended.
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if err := DeleteAccountOrgKeyCopies(gone, q, "u1"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteOrganizationRows(gone, q, "o1"); err != nil {
		t.Fatal(err)
	}
	if n, _ := AccountMembershipCount(ctx, q, "u2"); n != 0 {
		t.Fatal("membership left after deleting the organization")
	}
	if err := DeleteWhereIn(gone, q, "users", "id", []any{"u1", "u2"}); err != nil {
		t.Fatal(err)
	}
	if err := DeleteWhereIn(gone, q, "users", "id", nil); err != nil {
		t.Fatal(err)
	}
	if err := DeleteUserRow(gone, q, "u3"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("users left = %d, %v", n, err)
	}

	if _, err := q.ExecContext(ctx, `INSERT INTO organizations(id, name, created) VALUES('o2','two',0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u4','d','','','',0,0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO org_members(id, org_id, user_id, role, private, created) VALUES('m4','o2','u4',2,0,0)`); err != nil {
		t.Fatal(err)
	}
	if err := DeleteSoleMemberOrganization(gone, q, "o2", "m4"); err != nil {
		t.Fatal(err)
	}
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM organizations`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("organizations left = %d, %v", n, err)
	}
}
