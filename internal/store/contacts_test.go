package store

import (
	"context"
	"errors"
	"testing"
)

func TestContacts(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0)`,
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u2','u2','','','',0,0)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a2','u2','Bob@Example.org',1)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	c := Contact{ID: "c1", UserID: "u1", Name: "Zed", Cards: "[]", Created: 1, Modified: 1}
	if err := PutContact(gone, q, c, []string{"zed@x.org", "bob@example.org"}, true); err != nil {
		t.Fatalf("create after cancel: %v", err)
	}
	if err := PutContact(ctx, q, Contact{ID: "c2", UserID: "u1", Name: "Amy", Cards: "[]", Created: 2, Modified: 2}, []string{"amy@x.org"}, true); err != nil {
		t.Fatal(err)
	}
	if err := PutContact(ctx, q, Contact{ID: "c1", UserID: "u2", Name: "x", Cards: "[]", Modified: 3}, nil, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update of another user's contact: %v", err)
	}
	if got, err := GetContact(ctx, q, "u1", "c1"); err != nil || got != c {
		t.Fatalf("get: %+v %v", got, err)
	}
	if _, err := GetContact(ctx, q, "u2", "c1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get of another user's contact: %v", err)
	}
	if n, err := CountContacts(ctx, q, "u1"); err != nil || n != 2 {
		t.Fatalf("count: %d %v", n, err)
	}
	if ids, err := ContactIDs(ctx, q, "u1", 1, 1); err != nil || len(ids) != 1 || ids[0] != "c1" {
		t.Fatalf("page: %v %v", ids, err)
	}
	if ids, err := ContactIDs(ctx, q, "u1", 0, 0); err != nil || len(ids) != 2 || ids[0] != "c2" {
		t.Fatalf("all: %v %v", ids, err)
	}
	emails, err := EmailsOfContact(ctx, q, "c1")
	if err != nil || len(emails) != 2 || emails[0].Email != "zed@x.org" || emails[0].Ord != 1 || emails[0].Proton || !emails[1].Proton {
		t.Fatalf("emails: %+v %v", emails, err)
	}
	if n, err := CountContactEmails(ctx, q, "u1", "BOB@example.org"); err != nil || n != 1 {
		t.Fatalf("count by address: %d %v", n, err)
	}
	if list, err := UserContactEmails(ctx, q, "u1", "", 2, 0); err != nil || len(list) != 2 || list[0].Email != "amy@x.org" {
		t.Fatalf("user emails: %+v %v", list, err)
	}
	if e, err := ContactEmailAddress(ctx, q, "u1", emails[1].ID); err != nil || e != "bob@example.org" {
		t.Fatalf("address: %q %v", e, err)
	}
	if _, err := ContactEmailAddress(ctx, q, "u2", emails[1].ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("address of another user's contact: %v", err)
	}
	if list, err := ContactAddresses(ctx, q, "u1", "c1"); err != nil || len(list) != 2 {
		t.Fatalf("contact addresses: %v %v", list, err)
	}
	if _, err := ContactAddresses(ctx, q, "u2", "c1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("addresses of another user's contact: %v", err)
	}
	// Replacing a contact replaces its address list.
	c.Name, c.Modified = "Zed Two", 9
	if err := PutContact(ctx, q, c, []string{"z2@x.org"}, false); err != nil {
		t.Fatal(err)
	}
	if emails, err := EmailsOfContact(ctx, q, "c1"); err != nil || len(emails) != 1 || emails[0].Name != "Zed Two" {
		t.Fatalf("after update: %+v %v", emails, err)
	}
	if err := DeleteContact(ctx, q, "u2", "c1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete of another user's contact: %v", err)
	}
	if err := DeleteContact(gone, q, "u1", "c1"); err != nil {
		t.Fatalf("delete after cancel: %v", err)
	}
	if emails, err := EmailsOfContact(ctx, q, "c1"); err != nil || len(emails) != 0 {
		t.Fatalf("emails after delete: %+v %v", emails, err)
	}
	if err := ClearContacts(ctx, q, "u1"); err != nil {
		t.Fatal(err)
	}
	if n, err := CountContactEmails(ctx, q, "u1", ""); err != nil || n != 0 {
		t.Fatalf("after clear: %d %v", n, err)
	}
}

func TestLabelsAndGroups(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0)`,
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u2','u2','','','',0,0)`,
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, suspended) VALUES('u3','u3','','','',0,0,1)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a1','u1','Ann@x.org',1)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a1b','u1','ann2@x.org',2)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a2','u2','bob@x.org',1)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a3','u3','cy@x.org',1)`,
		`INSERT INTO organizations(id, name, created) VALUES('o1','Org',0)`,
		`INSERT INTO org_members(id, org_id, user_id, role, state, private, created) VALUES('m1','o1','u1',2,1,0,0)`,
		`INSERT INTO org_members(id, org_id, user_id, role, state, private, created) VALUES('m2','o1','u2',1,1,0,0)`,
		`INSERT INTO org_members(id, org_id, user_id, role, state, private, created) VALUES('m3','o1','u3',1,1,0,0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	l := Label{ID: "l1", UserID: "u1", Name: "Work", Type: 1, Color: "#fff", Notify: 1}
	if err := AddLabel(ctx, q, &l); err != nil || l.Ord != 1 {
		t.Fatalf("add: %+v %v", l, err)
	}
	g := Label{ID: "g1", UserID: "u2", Name: "Team", Type: ContactGroupType, Team: 1}
	if err := AddLabel(ctx, q, &g); err != nil {
		t.Fatal(err)
	}
	if got, err := GetLabel(ctx, q, "l1"); err != nil || got != l {
		t.Fatalf("get: %+v %v", got, err)
	}
	if _, err := GetLabel(ctx, q, "none"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get missing: %v", err)
	}
	if ids, err := LabelIDs(ctx, q, "u2", 0); err != nil || len(ids) != 0 {
		t.Fatalf("label IDs leave out contact groups: %v %v", ids, err)
	}
	if taken, err := LabelNameTaken(ctx, q, "u1", 1, "Work"); err != nil || !taken {
		t.Fatalf("taken: %v %v", taken, err)
	}
	one := 0
	if err := UpdateLabel(ctx, q, "u2", "l1", LabelChange{Name: "x"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update of another user's label: %v", err)
	}
	if err := UpdateLabel(ctx, q, "u1", "l1", LabelChange{Name: "Home", Color: "#000", Notify: &one}); err != nil {
		t.Fatal(err)
	}
	if got, err := GetLabel(ctx, q, "l1"); err != nil || got.Name != "Home" || got.Notify != 0 || got.Expanded != 0 {
		t.Fatalf("after update: %+v %v", got, err)
	}
	// u1 is in u2's team by their second address, in another case.
	if err := AddGroupMember(ctx, q, "g1", "ANN2@x.org"); err != nil {
		t.Fatal(err)
	}
	if err := AddGroupMember(ctx, q, "g1", "ANN2@x.org"); err != nil {
		t.Fatalf("add twice: %v", err)
	}
	groups, err := CandidateGroups(ctx, q, "u1")
	if err != nil || len(groups) != 1 || groups[0] != (ContactGroup{ID: "g1", OwnerID: "u2", Team: true}) {
		t.Fatalf("candidate groups: %+v %v", groups, err)
	}
	if m, err := GroupMembers(ctx, q, "g1"); err != nil || len(m) != 1 {
		t.Fatalf("members: %v %v", m, err)
	}
	if err := RemoveGroupMember(ctx, q, "g1", "ANN2@x.org"); err != nil {
		t.Fatal(err)
	}
	if groups, err := CandidateGroups(ctx, q, "u1"); err != nil || len(groups) != 0 {
		t.Fatalf("after removal: %+v %v", groups, err)
	}
	col, err := Colleagues(ctx, q, "u1")
	if err != nil || len(col) != 1 || col["u2"] != "bob@x.org" {
		t.Fatalf("colleagues leave out the suspended: %v %v", col, err)
	}
	if a, err := UserAddresses(ctx, q, "u1"); err != nil || len(a) != 2 || (a[0] != "ann@x.org" && a[1] != "ann@x.org") {
		t.Fatalf("addresses: %v %v", a, err)
	}
	if id, err := AdminMemberOver(ctx, q, "u1", "u2"); err != nil || id != "m1" {
		t.Fatalf("admin: %q %v", id, err)
	}
	if _, err := AdminMemberOver(ctx, q, "u2", "u1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("not an admin: %v", err)
	}
	orgs, err := OrgContacts(ctx, q, "u1", "")
	if err != nil || len(orgs) != 1 || orgs[0].UserID != "u2" || orgs[0].Linked {
		t.Fatalf("org contacts: %+v %v", orgs, err)
	}
	if err := PutContact(ctx, q, Contact{ID: "c1", UserID: "u1", Name: "Bob", Cards: "[]"}, []string{"BOB@x.org"}, true); err != nil {
		t.Fatal(err)
	}
	if orgs, err := OrgContacts(ctx, q, "u1", ""); err != nil || len(orgs) != 0 {
		t.Fatalf("a saved contact hides the member: %+v %v", orgs, err)
	}
	if err := DeleteLabel(ctx, q, "u2", "l1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete of another user's label: %v", err)
	}
	if err := DeleteLabel(ctx, q, "u1", "l1"); err != nil {
		t.Fatal(err)
	}
}
