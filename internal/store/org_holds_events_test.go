package store

import (
	"context"
	"errors"
	"testing"
)

func TestOrgHolds(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO organizations(id, created) VALUES('o1',0), ('o2',0)`,
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, tenant_id) VALUES('u1','u1','','','',0,0,'o1'), ('u2','u2','','','',0,0,'o2')`,
		`INSERT INTO org_members(id, org_id, user_id, role, private, state, owner, created) VALUES('m1','o1','u1',1,1,1,0,0)`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified) VALUES('v1','u1','s1',1,0,0), ('v2','u2','s2',1,0,0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if held, err := UserHeld(ctx, q, "u1"); err != nil || held {
		t.Fatalf("no hold yet: %v %v", held, err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := PlaceLegalHold(cctx, q, "h1", "o1", "case", "u1", 10, "admin"); err != nil {
		t.Fatal(err)
	}
	if err := PlaceLegalHold(cctx, q, "h2", "o2", "all", "", 20, "admin"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		vol  string
		want bool
	}{{"v1", true}, {"v2", true}} {
		if held, err := VolumeHeld(ctx, q, c.vol); err != nil || held != c.want {
			t.Fatalf("%s held: %v %v", c.vol, held, err)
		}
	}
	if held, _ := UserHeld(ctx, q, "u2"); !held {
		t.Fatal("u2 under its organization's hold")
	}
	if orgs, err := HeldOrganizations(ctx, q); err != nil || len(orgs) != 2 {
		t.Fatalf("held orgs: %v %v", orgs, err)
	}
	if n, err := ActiveHoldCount(ctx, q, "o1"); err != nil || n != 1 {
		t.Fatalf("count: %d %v", n, err)
	}
	if _, err := ReleaseLegalHold(cctx, q, "h1", "o2", 30, "admin"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another organization's hold: %v", err)
	}
	h, err := ReleaseLegalHold(cctx, q, "h1", "o1", 30, "admin")
	if err != nil || h.Name != "case" || h.MemberUserID != "u1" || h.MemberID != "m1" || !h.Released || h.ReleasedAt != 30 {
		t.Fatalf("release: %+v %v", h, err)
	}
	if _, err := ReleaseLegalHold(cctx, q, "h1", "o1", 40, "admin"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("released twice: %v", err)
	}
	if held, _ := UserHeld(ctx, q, "u1"); held {
		t.Fatal("u1 still held")
	}
	hs, err := OrgLegalHolds(ctx, q, "o1")
	if err != nil || len(hs) != 1 || !hs[0].Released {
		t.Fatalf("holds: %+v %v", hs, err)
	}
}

func TestOrgEvents(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO organizations(id, created) VALUES('o1',0)`,
		`INSERT INTO users(id, name, display_name, srp_salt, srp_verifier, key_salt, max_space, created, tenant_id) VALUES('u1','u1','Ann','','','',0,0,'o1'), ('u9','u9','Out','','','',0,0,'o9')`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a1','u1','ann@x',1)`,
		`INSERT INTO org_members(id, org_id, user_id, role, private, state, owner, created) VALUES('m1','o1','u1',1,1,1,0,0)`,
		`INSERT INTO org_members(id, org_id, role, private, state, owner, created, invite_email) VALUES('m2','o1',1,1,1,0,0,'new@x')`,
		`INSERT INTO audit_events(tenant_id, time, actor_user, action, target, client_ip, actor_outside) VALUES
			('o1',10,'u1','member.add','id=m2','1.1.1.1',0), ('o1',20,'u9','organization.rename','name=Acme','2.2.2.2',0),
			('o1',30,'','member.remove','id=m9','',0), ('o2',40,'','member.add','id=x','',0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	all := []string{"member.add", "member.remove", "organization.rename"}
	ev, total, err := OrgEvents(ctx, q, OrgEventFilter{OrgID: "o1", Actions: all, Limit: 10})
	if err != nil || total != 3 || len(ev) != 3 || ev[0].At != 30 || ev[1].IP != "" || ev[1].Display != "Out" || ev[2].IP != "1.1.1.1" || ev[2].Email != "ann@x" || ev[2].Display != "Ann" {
		t.Fatalf("all: %+v %d %v", ev, total, err)
	}
	start, end := int64(15), int64(35)
	if ev, total, _ := OrgEvents(ctx, q, OrgEventFilter{OrgID: "o1", Actions: all, Start: &start, End: &end, Asc: true, Limit: 1}); total != 2 || len(ev) != 1 || ev[0].At != 20 {
		t.Fatalf("range: %+v %d", ev, total)
	}
	if _, total, _ := OrgEvents(ctx, q, OrgEventFilter{OrgID: "o1", Actions: []string{"member.add"}}); total != 1 {
		t.Fatalf("one action: %d", total)
	}
	if _, total, _ := OrgEvents(ctx, q, OrgEventFilter{OrgID: "o1", Actions: all, Email: "ann@x"}); total != 1 {
		t.Fatalf("by email: %d", total)
	}
	// Search matches the detail, or the address of the member it is about.
	if ev, total, _ := OrgEvents(ctx, q, OrgEventFilter{OrgID: "o1", Actions: all, Search: "%new@%", Limit: 5}); total != 1 || ev[0].Target != "id=m2" {
		t.Fatalf("search by member address: %+v %d", ev, total)
	}
	if _, total, _ := OrgEvents(ctx, q, OrgEventFilter{OrgID: "o1", Actions: all, MembersOnly: true, MemberEmails: []string{"ann@x"}, IP: "1.1.1.1"}); total != 1 {
		t.Fatalf("members and IP: %d", total)
	}
	if _, total, _ := OrgEvents(ctx, q, OrgEventFilter{OrgID: "o1", Actions: all, MembersOnly: true, MemberEmails: []string{"someone@else"}}); total != 0 {
		t.Fatalf("not a member: %d", total)
	}
	if _, total, _ := OrgEvents(ctx, q, OrgEventFilter{OrgID: "o1", Actions: all, MembersOnly: true}); total != 0 {
		t.Fatalf("members only, no addresses: %d", total)
	}
	if e, err := OrgMemberShownEmail(ctx, q, "o1", "m2"); err != nil || e != "new@x" {
		t.Fatalf("shown email: %q %v", e, err)
	}
	if _, err := OrgMemberShownEmail(ctx, q, "o2", "m1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other org: %v", err)
	}
}
