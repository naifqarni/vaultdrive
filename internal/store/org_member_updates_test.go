package store

import (
	"context"
	"testing"
)

func TestOrgMemberUpdates(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO organizations(id, created) VALUES('o1',0)`,
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','a@x','','v','',0,0), ('u2','b@x','','v','',0,0)`,
		`INSERT INTO org_members(id, org_id, user_id, role, private, created) VALUES('m1','o1','u1',1,0,0), ('m2','o1','u2',1,0,0)`,
		`INSERT INTO org_members(id, org_id, role, private, created) VALUES('inv','o1',1,0,0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	for _, u := range []string{"1", "2"} {
		for _, s := range []string{
			`INSERT INTO sessions(uid, user_id, access_hash, refresh_hash, access_expires, created) VALUES('s` + u + `','u` + u + `','h` + u + `','r` + u + `',0,0)`,
			`INSERT INTO addresses(id, user_id, email, ord) VALUES('a` + u + `','u` + u + `','e` + u + `@x',1)`,
			`INSERT INTO address_keys(id, address_id, private_key, public_key, token, signature, is_primary) VALUES('ak` + u + `','a` + u + `','pk','pub','t','s',1)`,
			`INSERT INTO org_address_keys(key_id, org_signature) VALUES('ak` + u + `','sig')`,
			`INSERT INTO user_keys(id, user_id, private_key, is_primary) VALUES('k` + u + `','u` + u + `','pk',1)`,
			`INSERT INTO org_member_keys(key_id, org_private_key, org_token) VALUES('k` + u + `','opk','tok')`,
			`INSERT INTO mnemonics(user_id, status) VALUES('u` + u + `',1)`,
			`INSERT INTO org_role_assignments(member_id, role_id, created) VALUES('m` + u + `','r',0)`,
			`INSERT INTO org_invited_members(member_id) VALUES('m` + u + `')`,
		} {
			if _, err := q.ExecContext(ctx, s); err != nil {
				t.Fatalf("%s: %v", s, err)
			}
		}
	}
	count := func(s string) int {
		t.Helper()
		var n int
		if err := q.QueryRowContext(ctx, s).Scan(&n); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
		return n
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if err := CloseMemberAccount(gone, q, "o1", "u1"); err != nil {
		t.Fatalf("close after cancel: %v", err)
	}
	for _, s := range []string{`sessions`, `addresses`, `address_keys`, `org_address_keys`, `org_member_keys`, `mnemonics`} {
		if n := count(`SELECT COUNT(*) FROM ` + s); n != 1 {
			t.Fatalf("%s: %d rows left, want only the other account's", s, n)
		}
	}
	if n := count(`SELECT COUNT(*) FROM users WHERE id='u1' AND name='deleted-u1' AND closed_org='o1' AND srp_verifier=decode(repeat('00',256),'hex')`); n != 1 {
		t.Fatal("closed account still signs in")
	}
	if n := count(`SELECT COUNT(*) FROM users WHERE id='u2' AND name='b@x'`); n != 1 {
		t.Fatal("other account changed")
	}
	if err := ForgetMemberRecords(ctx, q, "m1"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteOrgMember(ctx, q, "m1"); err != nil {
		t.Fatal(err)
	}
	if err := LeaveOrg(ctx, q, "m2"); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{`org_members WHERE user_id IS NOT NULL`, `org_role_assignments`, `org_invited_members`} {
		if n := count(`SELECT COUNT(*) FROM ` + s); n != 0 {
			t.Fatalf("%s: %d left", s, n)
		}
	}
	if err := SetMemberLimit(ctx, q, "inv", LimitAI, 3); err != nil {
		t.Fatal(err)
	}
	if err := SetMemberLimit(ctx, q, "inv", "role", 2); err == nil {
		t.Fatal("any column could be set")
	}
	if err := SetInviteMaxSpace(ctx, q, "inv", 99); err != nil {
		t.Fatal(err)
	}
	if err := SetOrgMemberState(ctx, q, "inv", 0); err != nil {
		t.Fatal(err)
	}
	if err := MakeAdmin(ctx, q, "inv", 2); err != nil {
		t.Fatal(err)
	}
	if n := count(`SELECT COUNT(*) FROM org_members WHERE id='inv' AND max_ai=3 AND invite_max_space=99 AND state=0 AND role=2 AND org_key_state=2`); n != 1 {
		t.Fatal("member changes not stored")
	}
	if err := SetDisplayName(ctx, q, "u2", "Bee"); err != nil {
		t.Fatal(err)
	}
	if n := count(`SELECT COUNT(*) FROM users WHERE id='u2' AND display_name='Bee'`); n != 1 {
		t.Fatal("display name")
	}
}
