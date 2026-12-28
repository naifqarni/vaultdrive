package store

import (
	"context"
	"errors"
	"testing"
)

func TestOrgStorageTiers(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO organizations(id, created) VALUES('o1',0)`,
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, sso) VALUES('u1','u1','','','',10,0,1), ('u2','u2','','','',20,0,0)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a1b','u1','Second@x',1), ('a1a','u1','First@x',0)`,
		`INSERT INTO org_members(id, org_id, user_id, role, private, created, storage_tier, realm_storage_tier) VALUES
			('m1','o1','u1',1,0,0,'small',''), ('m2','o1','u2',1,0,0,'','big')`,
		`INSERT INTO org_members(id, org_id, role, private, created) VALUES('inv','o1',1,0,0)`,
		`INSERT INTO scim_users(id, org_id, user_name, storage_tier, created, modified) VALUES('s1','o1','second@x','Big',0,0), ('s2','o1','x@x','',0,0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if err := AddStorageTier(gone, q, "o1", StorageTier{Key: "big", Name: "Big", MaxSpace: 100, IsDefault: true}, 1); err != nil {
		t.Fatalf("tier after cancel: %v", err)
	}
	if err := AddStorageTier(ctx, q, "o1", StorageTier{Key: "small", Name: "Small", MaxSpace: 50, IsDefault: true}, 1); err != nil {
		t.Fatal(err)
	}
	list, err := StorageTiers(ctx, q, "o1")
	if err != nil || len(list) != 2 || list[0].Key != "small" || !list[0].IsDefault || list[1].IsDefault {
		t.Fatalf("tiers (one default): %+v %v", list, err)
	}
	if d, err := DefaultStorageTier(ctx, q, "o1"); err != nil || d != "small" {
		t.Fatalf("default: %q %v", d, err)
	}
	if d, err := DefaultStorageTier(ctx, q, "o2"); err != nil || d != "" {
		t.Fatalf("no default: %q %v", d, err)
	}
	if err := SetDefaultStorageTier(ctx, q, "o1", "big", true); err != nil {
		t.Fatal(err)
	}
	if d, _ := DefaultStorageTier(ctx, q, "o1"); d != "big" {
		t.Fatalf("default moved: %q", d)
	}
	if err := SetDefaultStorageTier(ctx, q, "o1", "big", false); err != nil {
		t.Fatal(err)
	}
	if d, _ := DefaultStorageTier(ctx, q, "o1"); d != "" {
		t.Fatalf("no default any more: %q", d)
	}
	if err := ResizeStorageTier(ctx, q, "o1", "big", 200, 2); err != nil {
		t.Fatal(err)
	}
	if tr, err := GetStorageTier(ctx, q, "o1", "big"); err != nil || tr.MaxSpace != 200 || tr.Name != "Big" {
		t.Fatalf("tier: %+v %v", tr, err)
	}
	if _, err := GetStorageTier(ctx, q, "o2", "big"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another organization's tier: %v", err)
	}
	if emails, err := UserEmailsInOrder(ctx, q, "u1"); err != nil || len(emails) != 2 || emails[0] != "First@x" {
		t.Fatalf("emails in order: %v %v", emails, err)
	}
	if tr, err := ProvisionedTier(ctx, q, "o1", "second@x"); err != nil || tr != "Big" {
		t.Fatalf("provisioned: %q %v", tr, err)
	}
	if tr, err := ProvisionedTier(ctx, q, "o1", "first@x"); err != nil || tr != "" {
		t.Fatalf("no entry: %q %v", tr, err)
	}
	m, err := GetMemberTierState(ctx, q, "o1", "m1")
	if err != nil || m.UserID.String != "u1" || m.Tier != "small" || !m.SSO || m.Owner {
		t.Fatalf("member state: %+v %v", m, err)
	}
	if m, err := GetMemberTierState(ctx, q, "o1", "inv"); err != nil || m.UserID.Valid || m.SSO {
		t.Fatalf("invitation state: %+v %v", m, err)
	}
	if ids, err := OrgAccountMembers(ctx, q, "o1"); err != nil || len(ids) != 2 {
		t.Fatalf("account members: %v %v", ids, err)
	}
	if c, err := TierMemberCounts(ctx, q, "o1"); err != nil || c["small"] != 1 || len(c) != 1 {
		t.Fatalf("counts: %v %v", c, err)
	}
	if n, err := MembersOnTier(ctx, q, "o1", "big"); err != nil || n != 1 {
		t.Fatalf("on big by realm: %d %v", n, err)
	}
	if names, err := ProvisionedTierNames(ctx, q, "o1"); err != nil || len(names) != 1 || names[0] != "Big" {
		t.Fatalf("provisioned names: %v %v", names, err)
	}
	if err := SetMemberTier(ctx, q, "m1", ""); err != nil {
		t.Fatal(err)
	}
	if tr, err := MemberTier(ctx, q, "m1"); err != nil || tr != "" {
		t.Fatalf("tier released: %q %v", tr, err)
	}
	if err := SetUserMaxSpace(ctx, q, "u1", 77); err != nil {
		t.Fatal(err)
	}
	if n, err := UserMaxSpace(ctx, q, "u1"); err != nil || n != 77 {
		t.Fatalf("max space: %d %v", n, err)
	}
	if err := DeleteStorageTier(ctx, q, "o1", "small"); err != nil {
		t.Fatal(err)
	}
	if _, err := GetStorageTier(ctx, q, "o1", "small"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted tier: %v", err)
	}
}
