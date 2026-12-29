package store

import (
	"context"
	"errors"
	"testing"
)

func TestSSORealms(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, sso, suspended, scim_suspended) VALUES
			('u1','owner','','','',0,1,1,0,0), ('u2','bob','','','',0,2,1,1,1), ('u3','carol','','','',0,3,1,1,0), ('u4','dan','','','',0,4,0,0,0)`,
		`INSERT INTO organizations(id, name, created) VALUES('o1','Acme',0), ('o2','Other',0)`,
		`INSERT INTO org_members(id, org_id, user_id, role, state, private, created, owner, admin_by_idp) VALUES
			('m1','o1','u1',2,1,1,0,1,1), ('m2','o1','u2',1,1,1,0,0,1), ('m3','o1','u3',1,1,1,0,0,0), ('m4','o1','u4',1,1,1,0,0,0)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a1','u1','owner@acme.test',1), ('a2','u2','bob@acme.test',1),
			('a3','u3','carol@acme.test',1), ('a4','u4','dan@acme.test',1), ('a5','u1','other@acme.test',2)`,
		`INSERT INTO labels(id, user_id, name, type, color, ord, notify, expanded, sticky, realm_group) VALUES
			('l1','u1','Team','2','#fff',1,0,0,0,'o1:/eng'), ('l2','u1','Team','2','#fff',2,0,0,0,'o10:/eng'), ('l3','u1','Mine','2','#fff',3,0,0,0,'')`,
		`INSERT INTO org_role_assignments(member_id, role_id, created) VALUES('m2','user-admin',0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := GetOrgRealm(ctx, q, "o1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("none yet: %v", err)
	}
	if has, err := OrgHasSingleSignOn(ctx, q, "o1"); err != nil || has {
		t.Fatalf("none yet: %v %v", has, err)
	}
	if e, err := OwnerPrimaryAddress(ctx, q, "o1"); err != nil || e != "owner@acme.test" {
		t.Fatalf("owner: %q %v", e, err)
	}
	if e, err := OwnerPrimaryAddress(ctx, q, "o2"); err != nil || e != "" {
		t.Fatalf("no owner: %q %v", e, err)
	}
	if err := AddOrgRealm(ctx, q, NewOrgRealm{OrgID: "o1", Realm: "acme"}, 5); err != nil {
		t.Fatal(err)
	}
	if err := AddSSOProvider(ctx, q, SSOProvider{OrgID: "o1", Domain: "acme.test", Issuer: "https://kc/realms/acme", ClientID: "drive",
		SealedSecret: "sealed", Required: true}, 5); err != nil {
		t.Fatal(err)
	}
	if p, err := SSOProviderOf(ctx, q, "o1", true); err != nil || p.MatchBy != "domain" || !p.Required || p.OrgSet || p.SealedSecret != "sealed" {
		t.Fatalf("provider: %+v %v", p, err)
	}
	if err := AddOrgRealm(ctx, q, NewOrgRealm{OrgID: "o2", Realm: "acme"}, 6); !IsUniqueViolation(err) {
		t.Fatalf("a realm another organization has: %v", err)
	}
	if err := AddOrgRealm(ctx, q, NewOrgRealm{OrgID: "o2", Realm: "Theirs", Attached: true, AdminGroup: "admins", KCClientID: "uuid"}, 6); err != nil {
		t.Fatal(err)
	}
	if err := AddSSOProvider(ctx, q, SSOProvider{OrgID: "o2", Domain: "#realm:o2", Issuer: "https://kc/realms/Theirs", ClientID: "drive",
		SealedSecret: "s2", MatchBy: "realm", RealmDomains: "gmail.com"}, 6); err != nil {
		t.Fatal(err)
	}
	if err := AddSSOProvider(ctx, q, SSOProvider{OrgID: "o2", Domain: "x.test", Issuer: "i", ClientID: "c", SealedSecret: "s"}, 6); !IsUniqueViolation(err) {
		t.Fatalf("a second provider: %v", err)
	}
	r, err := GetOrgRealm(ctx, q, "o2")
	if err != nil || r.Realm != "Theirs" || !r.Attached || r.AdminGroup != "admins" || r.KCClientID != "uuid" || r.Created != 6 {
		t.Fatalf("attached: %+v %v", r, err)
	}
	if has, err := OrgHasSingleSignOn(ctx, q, "o1"); err != nil || !has {
		t.Fatalf("has: %v %v", has, err)
	}
	for _, c := range []struct {
		realm, domain string
		anyCase, want bool
	}{{"acme", "", false, true}, {"ACME", "", false, false}, {"theirs", "", true, true}, {"new", "acme.test", false, true}, {"new", "new.test", true, false}} {
		if ok, err := RealmOrDomainTaken(ctx, q, c.realm, c.domain, c.anyCase); err != nil || ok != c.want {
			t.Fatalf("taken %+v: %v %v", c, ok, err)
		}
	}

	if c, err := GetRealmCounts(ctx, q, "o1"); err != nil || c.Members != 3 || c.Deactivated != 1 || c.GroupAdmins != 2 || c.Teams != 1 {
		t.Fatalf("counts: %+v %v", c, err)
	}
	members, err := RealmMembers(ctx, q, "o1")
	if err != nil || len(members) != 2 {
		t.Fatalf("members (single sign-on, not the owner): %+v %v", members, err)
	}
	for _, m := range members {
		if (m.UserID == "u2" && (!m.Suspended || !m.ByIdP || m.Email != "bob@acme.test")) || (m.UserID == "u3" && (!m.Suspended || m.ByIdP)) {
			t.Fatalf("member: %+v", m)
		}
	}
	if err := ReactivateUser(ctx, q, "u2"); err != nil {
		t.Fatal(err)
	}
	var susp, scim int
	if err := q.QueryRowContext(ctx, `SELECT suspended, scim_suspended FROM users WHERE id='u2'`).Scan(&susp, &scim); err != nil || susp != 0 || scim != 0 {
		t.Fatalf("reactivated: %d %d %v", susp, scim, err)
	}

	// Groups.
	if err := SetRealmGroup(ctx, q, "o1", "user_admin_group", "/admins"); err != nil {
		t.Fatal(err)
	}
	if err := SetRealmGroup(ctx, q, "o1", "realm; DROP TABLE users", "x"); err == nil {
		t.Fatal("a column that is no realm group is refused")
	}
	if ok, err := RealmHasRoleGroups(ctx, q, "o1"); err != nil || !ok {
		t.Fatalf("role groups: %v %v", ok, err)
	}
	if err := SetRealmGroup(ctx, q, "o1", "team_group", "/teams"); err != nil {
		t.Fatal(err)
	}
	if r, _ := GetOrgRealm(ctx, q, "o1"); r.UserAdminGroup != "/admins" || r.TeamGroup != "/teams" {
		t.Fatalf("groups: %+v", r)
	}
	if err := ReleaseIdPAdminsOfRole(ctx, q, "o1", "user-admin"); err != nil {
		t.Fatal(err)
	}
	if c, _ := GetRealmCounts(ctx, q, "o1"); c.GroupAdmins != 1 {
		t.Fatalf("released by role: %+v", c)
	}
	if err := SetRealmGroup(ctx, q, "o1", "user_admin_group", ""); err != nil {
		t.Fatal(err)
	}
	if ok, err := RealmHasRoleGroups(ctx, q, "o1"); err != nil || ok {
		t.Fatalf("no role groups left (a team group gives none): %v %v", ok, err)
	}
	if err := ReleaseIdPAdmins(ctx, q, "o1"); err != nil {
		t.Fatal(err)
	}
	if c, _ := GetRealmCounts(ctx, q, "o1"); c.GroupAdmins != 0 {
		t.Fatalf("released: %+v", c)
	}

	// Sync bookkeeping, the list, and removal.
	if err := SetRealmSyncError(ctx, q, "o1", "broken"); err != nil {
		t.Fatal(err)
	}
	if r, _ := GetOrgRealm(ctx, q, "o1"); r.SyncError != "broken" || r.Synced != 0 {
		t.Fatalf("sync error: %+v", r)
	}
	if err := SetRealmSynced(ctx, q, "o1", 99, ""); err != nil {
		t.Fatal(err)
	}
	if r, _ := GetOrgRealm(ctx, q, "o1"); r.SyncError != "" || r.Synced != 99 {
		t.Fatalf("synced: %+v", r)
	}
	if list, err := OrgRealms(ctx, q); err != nil || len(list) != 2 || list[0] != (RealmOfOrg{"o1", "acme"}) || list[1].OrgID != "o2" {
		t.Fatalf("realms: %+v %v", list, err)
	}
	for _, s := range []string{
		`INSERT INTO sso_logins(challenge_hash, org_id, email, expires) VALUES('h','o1','',9)`,
		`INSERT INTO sso_subjects(org_id, subject, user_id, seen) VALUES('o1','sub','u2',1), ('o2','sub','u4',1)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	if err := DeleteOrgSingleSignOn(ctx, q, "o1"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		table string
		want  int
	}{{"sso_logins", 0}, {"sso_providers", 1}, {"sso_subjects", 1}, {"org_realms", 1}} {
		var n int
		if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+c.table).Scan(&n); err != nil || n != c.want {
			t.Fatalf("after removal, %s: %d %v", c.table, n, err)
		}
	}
}
