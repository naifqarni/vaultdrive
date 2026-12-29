package store

import (
	"context"
	"errors"
	"testing"
)

func TestOrgDomains(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := q.ExecContext(ctx, `INSERT INTO organizations(id, name, created) VALUES('o1','Acme',0), ('o2','Beta',0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := GetOrgDomain(ctx, q, "o1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no domain: %v", err)
	}
	if err := DeleteOrgDomain(ctx, q, "o1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete none: %v", err)
	}
	// Writes go through even when the request has gone away.
	if err := SetOrgDomain(cctx, q, "o1", "acme.test", 10); err != nil {
		t.Fatal(err)
	}
	if err := SetOrgDomain(ctx, q, "o2", "beta.test", 20); err != nil {
		t.Fatal(err)
	}
	if others, err := OtherOrgDomains(ctx, q, "o1"); err != nil || len(others) != 1 || others[0] != "beta.test" {
		t.Fatalf("others: %v %v", others, err)
	}
	if ids, err := PendingDomainOrgs(ctx, q, 5, 1); err != nil || len(ids) != 2 {
		t.Fatalf("pending: %v %v", ids, err)
	}
	if err := SetOrgDomainCheck(cctx, q, "o1", "acme.test", true, 30, ""); err != nil {
		t.Fatal(err)
	}
	if err := SetOrgDomainCheck(ctx, q, "o2", "beta.test", false, 30, "no CNAME"); err != nil {
		t.Fatal(err)
	}
	// A check of an address the organization no longer has changes nothing.
	if err := SetOrgDomainCheck(ctx, q, "o2", "old.test", true, 31, ""); err != nil {
		t.Fatal(err)
	}
	if ids, err := PendingDomainOrgs(ctx, q, 5, 31); err != nil || len(ids) != 1 || ids[0] != "o2" {
		t.Fatalf("pending after checks: %v %v", ids, err)
	}
	if ids, err := PendingDomainOrgs(ctx, q, 25, 31); err != nil || len(ids) != 0 {
		t.Fatalf("too old: %v %v", ids, err)
	}
	if _, err := q.ExecContext(ctx, `UPDATE org_domains SET home_used=40, main_until=50 WHERE org_id='o1'`); err != nil {
		t.Fatal(err)
	}
	d, err := GetOrgDomain(ctx, q, "o1")
	if err != nil || d.Domain != "acme.test" || !d.Verified || d.Checked != 30 || d.Created != 10 || d.HomeUsed != 40 || d.MainUntil != 50 || d.CheckError != "" {
		t.Fatalf("o1: %+v %v", d, err)
	}
	if d, err := GetOrgDomain(ctx, q, "o2"); err != nil || d.Verified || d.CheckError != "no CNAME" {
		t.Fatalf("o2: %+v %v", d, err)
	}
	if hosts, err := VerifiedOrgHosts(ctx, q); err != nil || len(hosts) != 1 || hosts[0] != (OrgHost{Domain: "acme.test", OrgID: "o1", HomeUsed: 40, MainUntil: 50}) {
		t.Fatalf("hosts: %+v %v", hosts, err)
	}
	if ok, err := OrgHasVerifiedDomain(ctx, q, "o1"); err != nil || !ok {
		t.Fatalf("o1 verified: %v %v", ok, err)
	}
	if ok, err := OrgHasVerifiedDomain(ctx, q, "o2"); err != nil || ok {
		t.Fatalf("o2 not verified: %v %v", ok, err)
	}
	if ok, err := IsVerifiedDomain(ctx, q, "drive.acme.test", "acme.test"); err != nil || !ok {
		t.Fatalf("app host: %v %v", ok, err)
	}
	if ok, err := IsVerifiedDomain(ctx, q, "beta.test", "beta.test"); err != nil || ok {
		t.Fatalf("unverified host: %v %v", ok, err)
	}
	list, err := DomainList(ctx, q)
	if err != nil || len(list) != 2 || list[0] != (DomainListEntry{OrgID: "o1", OrgName: "Acme", Domain: "acme.test", Verified: true}) || list[1].Domain != "beta.test" || list[1].Verified {
		t.Fatalf("list: %+v %v", list, err)
	}

	// The same address again keeps its state; another one starts over.
	if err := SetOrgDomain(ctx, q, "o1", "acme.test", 60); err != nil {
		t.Fatal(err)
	}
	if d, _ := GetOrgDomain(ctx, q, "o1"); !d.Verified || d.HomeUsed != 40 || d.Created != 10 {
		t.Fatalf("same again: %+v", d)
	}
	if err := SetOrgDomain(ctx, q, "o1", "acme2.test", 70); err != nil {
		t.Fatal(err)
	}
	if d, _ := GetOrgDomain(ctx, q, "o1"); d.Domain != "acme2.test" || d.Verified || d.Checked != 0 || d.HomeUsed != 0 || d.MainUntil != 0 {
		t.Fatalf("another: %+v", d)
	}
	if err := DeleteOrgDomain(cctx, q, "o1"); err != nil {
		t.Fatal(err)
	}
	if _, err := GetOrgDomain(ctx, q, "o1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted: %v", err)
	}
	if list, err := DomainList(ctx, q); err != nil || len(list) != 1 {
		t.Fatalf("list after delete: %+v %v", list, err)
	}
}

func TestOrgHomeUsed(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','home-a','','','',0,5)`,
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, guest_of) VALUES('g1','home-g','','','',0,5,'o1')`,
		`INSERT INTO org_domains(org_id, domain, verified, checked, check_error, created) VALUES('o1','one.example',1,0,'',0), ('o2','two.example',0,0,'',0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	used := func(org string) (n int64) {
		t.Helper()
		if err := q.QueryRowContext(ctx, `SELECT home_used FROM org_domains WHERE org_id=?`, org).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	// A guest, a missing account and an unverified address don't count.
	for _, c := range [][2]string{{"o1", "g1"}, {"o1", "nobody"}, {"o2", "u1"}} {
		if ok, err := MarkOrgHomeUsed(cctx, q, c[0], c[1], 7); err != nil || ok {
			t.Fatalf("%v = %v, %v", c, ok, err)
		}
	}
	if used("o1") != 0 || used("o2") != 0 {
		t.Fatal("marked too early")
	}
	if ok, err := MarkOrgHomeUsed(cctx, q, "o1", "u1", 7); err != nil || !ok || used("o1") != 7 {
		t.Fatalf("first use = %v, %v", ok, err)
	}
	if ok, err := MarkOrgHomeUsed(ctx, q, "o1", "u1", 9); err != nil || ok || used("o1") != 7 {
		t.Fatalf("second use = %v, %v", ok, err)
	}
	if err := SetOrgMainUntil(cctx, q, "o1", 100); err != nil {
		t.Fatal(err)
	}
	var until int64
	if err := q.QueryRowContext(ctx, `SELECT main_until FROM org_domains WHERE org_id='o1'`).Scan(&until); err != nil || until != 100 {
		t.Fatalf("until = %d, %v", until, err)
	}
	if err := SetOrgMainUntil(ctx, q, "none", 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no address: %v", err)
	}
	if err := ResetOrgHomeUsed(cctx, q, "o1"); err != nil || used("o1") != 0 {
		t.Fatalf("reset: %v", err)
	}
	if err := ResetOrgHomeUsed(ctx, q, "none"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("reset none: %v", err)
	}
}
