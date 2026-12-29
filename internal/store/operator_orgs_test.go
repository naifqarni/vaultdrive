package store

import (
	"context"
	"errors"
	"testing"
)

func TestOperatorOrgs(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES
			('u1','alice','','','',100,1), ('u2','bob','','','',0,2), ('u3','solo','','','',50,3)`,
		`INSERT INTO organizations(id, name, created, max_space, max_members) VALUES('o1','Acme',5,1000,10), ('o2','Beta',6,0,0), ('o3','',0,0,0)`,
		`INSERT INTO org_members(id, org_id, user_id, role, state, private, created, owner) VALUES
			('m1','o1','u1',2,1,1,0,1), ('m2','o1','u2',1,0,1,0,0), ('m3','o3','u3',2,1,1,0,1)`,
		`INSERT INTO org_members(id, org_id, user_id, role, state, private, created, invite_max_space) VALUES ('m4','o1',NULL,1,0,1,0,30)`,
		`UPDATE users SET suspended=1 WHERE id='u2'`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a1','u1','alice@acme.test',1)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	if ok, err := OrgExists(ctx, q, "o1"); err != nil || !ok {
		t.Fatalf("exists: %v %v", ok, err)
	}
	if ok, err := OrgExists(ctx, q, "o9"); err != nil || ok {
		t.Fatalf("missing: %v %v", ok, err)
	}
	if m, a, err := OrgSeatUse(ctx, q, "o1"); err != nil || m != 3 || a != 130 {
		t.Fatalf("seat use: %d %d %v", m, a, err)
	}
	if err := SetOrgLimits(ctx, q, "o2", 500, 5); err != nil {
		t.Fatal(err)
	}
	orgs, total, err := OperatorOrgs(ctx, q, "", "", 10, 0)
	if err != nil || total != 2 || len(orgs) != 2 || orgs[0].ID != "o2" || orgs[0].MaxSpace != 500 || orgs[0].MaxMembers != 5 {
		t.Fatalf("list (personal organizations left out, newest first): %+v %d %v", orgs, total, err)
	}
	o := orgs[1]
	if o.Members != 2 || o.Invited != 1 || o.SuspendedMembers != 1 || o.Allocated != 100 || o.Owner != "alice@acme.test" || o.Suspended {
		t.Fatalf("Acme: %+v", o)
	}
	if orgs, total, _ := OperatorOrgs(ctx, q, "acm", "%acm%", 10, 0); total != 1 || orgs[0].ID != "o1" {
		t.Fatalf("by name: %+v %d", orgs, total)
	}
	if orgs, total, _ := OperatorOrgs(ctx, q, "o2", "%o2%", 10, 0); total != 1 || orgs[0].ID != "o2" {
		t.Fatalf("by ID: %+v %d", orgs, total)
	}
	if orgs, _, _ := OperatorOrgs(ctx, q, "", "", 1, 1); len(orgs) != 1 || orgs[0].ID != "o1" {
		t.Fatalf("second page: %+v", orgs)
	}

	// Identity providers.
	if _, _, ok, err := SSOProviderSecret(ctx, q, "o1"); err != nil || ok {
		t.Fatalf("none yet: %v %v", ok, err)
	}
	p := SSOProvider{OrgID: "o1", Domain: "acme.test", Issuer: "https://idp", ClientID: "c", SealedSecret: "sealed", Enabled: true, Required: true, MatchBy: "domain"}
	if err := PutSSOProvider(ctx, q, p, 7); err != nil {
		t.Fatal(err)
	}
	if _, err := q.ExecContext(ctx, `UPDATE sso_providers SET org_set=1`); err != nil {
		t.Fatal(err)
	}
	if sec, req, ok, err := SSOProviderSecret(ctx, q, "o1"); err != nil || !ok || sec != "sealed" || !req {
		t.Fatalf("stored: %q %v %v %v", sec, req, ok, err)
	}
	if taken, err := SSODomainTaken(ctx, q, "acme.test", "o2"); err != nil || !taken {
		t.Fatalf("taken for another: %v %v", taken, err)
	}
	if taken, err := SSODomainTaken(ctx, q, "acme.test", "o1"); err != nil || taken {
		t.Fatalf("its own: %v %v", taken, err)
	}
	p.Issuer, p.Required = "https://idp2", false
	if err := PutSSOProvider(ctx, q, p, 8); err != nil {
		t.Fatal(err)
	}
	var issuer string
	var orgSet, required int
	if err := q.QueryRowContext(ctx, `SELECT issuer, org_set, required FROM sso_providers WHERE org_id='o1'`).Scan(&issuer, &orgSet, &required); err != nil ||
		issuer != "https://idp2" || orgSet != 0 || required != 0 {
		t.Fatalf("replaced: %q %d %d %v", issuer, orgSet, required, err)
	}
	p2 := p
	p2.OrgID = "o2"
	if err := PutSSOProvider(ctx, q, p2, 9); !IsUniqueViolation(err) {
		t.Fatalf("same domain for another organization: %v", err)
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO sso_logins(challenge_hash, org_id, email, expires) VALUES('h','o1','a@acme.test',99)`); err != nil {
		t.Fatal(err)
	}
	if err := DeleteSSOProvider(ctx, q, "o1"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM sso_logins`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("sign-ins in progress go: %d %v", n, err)
	}
	if err := DeleteSSOProvider(ctx, q, "o1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("none left: %v", err)
	}

	// Sign-up.
	if v, ok, err := OperatorSetting(ctx, q, "signup_mode"); err != nil || ok || v != "" {
		t.Fatalf("unset: %q %v %v", v, ok, err)
	}
	for _, m := range []string{"invite", "closed"} {
		if err := SetOperatorSetting(ctx, q, "signup_mode", m); err != nil {
			t.Fatal(err)
		}
	}
	if v, ok, err := OperatorSetting(ctx, q, "signup_mode"); err != nil || !ok || v != "closed" {
		t.Fatalf("set twice: %q %v %v", v, ok, err)
	}
	for _, i := range []SignupInvite{{"@acme.test", 1}, {"bob@x.test", 2}, {"bob@x.test", 3}} {
		if err := AddSignupInvite(ctx, q, i.Pattern, i.Created); err != nil {
			t.Fatal(err)
		}
	}
	list, err := SignupInvites(ctx, q)
	if err != nil || len(list) != 2 || list[0].Pattern != "bob@x.test" || list[0].Created != 2 {
		t.Fatalf("invites (one per pattern, newest first): %+v %v", list, err)
	}
	for _, c := range []struct {
		addr, dom string
		want      bool
	}{{"bob@x.test", "@x.test", true}, {"eve@acme.test", "@acme.test", true}, {"eve@x.test", "@x.test", false}} {
		if ok, err := SignupInvited(ctx, q, c.addr, c.dom); err != nil || ok != c.want {
			t.Fatalf("invited %s: %v %v", c.addr, ok, err)
		}
	}
	if err := DeleteSignupInvite(ctx, q, "bob@x.test"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteSignupInvite(ctx, q, "bob@x.test"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("taken back twice: %v", err)
	}
}
