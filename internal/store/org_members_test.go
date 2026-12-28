package store

import (
	"context"
	"errors"
	"testing"
)

func TestOrgMembers(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO organizations(id, name, created) VALUES('o1','One',0), ('o2','Two',0)`,
		`INSERT INTO users(id, name, display_name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES
			('u1','u1','Owner','','','',100,0), ('u2','u2','','','','',50,0), ('u3','u3','','','','',7,0)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a1b','u1','b@x',2), ('a1a','u1','a@x',1)`,
		`INSERT INTO org_members(id, org_id, user_id, role, private, created, owner) VALUES
			('m1','o1','u1',2,0,5,1), ('m2','o1','u2',1,0,1,0), ('m3','o2','u3',2,0,0,1)`,
		`INSERT INTO org_members(id, org_id, role, private, created, invite_email, invite_max_space) VALUES('inv','o1',1,0,3,'new@x',20)`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified, org_id, max_space) VALUES('v1','u1','s1',1,0,0,'o1',1000), ('v2','u1','s2',2,0,0,'o1',5000)`,
		`INSERT INTO user_keys(id, user_id, private_key, is_primary, active) VALUES('k1','u1','pk1',1,1), ('k0','u1','pk0',0,0)`,
		`INSERT INTO org_member_keys(key_id, org_private_key, org_token) VALUES('k1','opk','otok')`,
		`INSERT INTO org_address_keys(key_id, org_signature) VALUES('ak1','sig')`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	m, err := GetOrgMember(ctx, q, "o1", "m1")
	if err != nil || m.UserID.String != "u1" || !m.Owner || m.Role != 2 || m.DisplayName.String != "Owner" || m.MaxSpace.Int64 != 100 {
		t.Fatalf("member: %+v %v", m, err)
	}
	if m, err := GetOrgMember(ctx, q, "o1", "inv"); err != nil || m.UserID.Valid || m.InviteEmail.String != "new@x" || m.InviteMaxSpace.Int64 != 20 {
		t.Fatalf("invitation: %+v %v", m, err)
	}
	if _, err := GetOrgMember(ctx, q, "o1", "m3"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("member of another organization: %v", err)
	}
	list, total, err := OrgMembers(ctx, q, "o1", "", 2, 0)
	if err != nil || total != 3 || len(list) != 2 || list[0].ID != "m1" || list[1].ID != "m2" {
		t.Fatalf("first page: %+v %d %v", list, total, err)
	}
	if list, total, err := OrgMembers(ctx, q, "o1", "", 2, 2); err != nil || total != 3 || len(list) != 1 || list[0].ID != "inv" {
		t.Fatalf("second page: %+v %d %v", list, total, err)
	}
	if list, total, err := OrgMembers(ctx, q, "o1", "m2", 500, 0); err != nil || total != 1 || len(list) != 1 || list[0].ID != "m2" {
		t.Fatalf("only the caller: %+v %d %v", list, total, err)
	}
	if r, err := OrgMemberRole(ctx, q, "o1", "m2"); err != nil || r != 1 {
		t.Fatalf("role: %d %v", r, err)
	}
	if _, err := OrgMemberRole(ctx, q, "o1", "m3"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("role in another organization: %v", err)
	}
	keys, err := MemberUserKeys(ctx, q, "u1")
	if err != nil || len(keys) != 2 || keys[0].ID != "k1" || keys[0].OrgToken.String != "otok" || keys[1].OrgPrivateKey.Valid {
		t.Fatalf("keys: %+v %v", keys, err)
	}
	if a, err := UserAddressesInOrder(ctx, q, "u1"); err != nil || len(a) != 2 || a[0].Email != "a@x" {
		t.Fatalf("addresses: %+v %v", a, err)
	}
	if ids, err := UserAddressIDsInOrder(ctx, q, "u1"); err != nil || len(ids) != 2 || ids[0] != "a1a" {
		t.Fatalf("address ids: %v %v", ids, err)
	}
	if n, c, err := OrgNameAndSize(ctx, q, "o1"); err != nil || n != "One" || c != 3 {
		t.Fatalf("name and size: %q %d %v", n, c, err)
	}
	if _, _, err := OrgNameAndSize(ctx, q, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing organization: %v", err)
	}
	if n, a, err := OrgAssignedSpace(ctx, q, "o1", ""); err != nil || n != 3 || a != 100+50+20+1000 {
		t.Fatalf("assigned: %d %d %v", n, a, err)
	}
	if n, a, err := OrgAssignedSpace(ctx, q, "o1", "m2"); err != nil || n != 2 || a != 100+20+1000 {
		t.Fatalf("assigned but m2: %d %d %v", n, a, err)
	}
	if s, err := OrgAddressSignature(ctx, q, "ak1"); err != nil || s != "sig" {
		t.Fatalf("signature: %q %v", s, err)
	}
	if _, err := OrgAddressSignature(ctx, q, "ak2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no signature: %v", err)
	}
}
