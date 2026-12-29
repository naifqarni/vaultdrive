package store

import (
	"context"
	"errors"
	"testing"
)

func TestOperatorOrgOffboard(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	for _, s := range []string{
		`INSERT INTO organizations(id, name, created, suspended) VALUES('o1','Acme',0,1), ('o2','Beta',0,0)`,
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','a','','','',0,0), ('u2','b','','','',0,0), ('u3','c','','','',0,0)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a1','u1','first@x',1), ('a1b','u1','second@x',2), ('a2','u2','member@x',1), ('a3','u3','other@x',1)`,
		`INSERT INTO org_members(id, org_id, user_id, role, private, created) VALUES('m1','o1','u1',2,1,0), ('m2','o1','u2',1,1,0), ('m3','o2','u3',2,1,0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := OrgDeletionState(ctx, q, "nobody"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no org: %v", err)
	}
	if at, susp, err := OrgDeletionState(ctx, q, "o1"); err != nil || at != 0 || !susp {
		t.Fatalf("before: %d %v %v", at, susp, err)
	}
	// Writes go through even when the request has gone away.
	if err := ScheduleOrgDeletion(cctx, q, "o1", 100, 10, "op", true); err != nil {
		t.Fatal(err)
	}
	if err := ScheduleOrgDeletion(ctx, q, "o2", 200, 10, "op", false); err != nil {
		t.Fatal(err)
	}
	if at, was, err := OrgDeletionSchedule(ctx, q, "o1"); err != nil || at != 100 || !was {
		t.Fatalf("scheduled: %d %v %v", at, was, err)
	}
	if ids, err := OrgsDueForDeletion(ctx, q, 99); err != nil || len(ids) != 0 {
		t.Fatalf("none due: %v %v", ids, err)
	}
	if ids, err := OrgsDueForDeletion(ctx, q, 300); err != nil || len(ids) != 2 || ids[0] != "o1" || ids[1] != "o2" {
		t.Fatalf("due, soonest first: %v %v", ids, err)
	}
	if err := SetOrgDeletionError(cctx, q, "o2", "legal hold"); err != nil {
		t.Fatal(err)
	}
	var msg, by string
	if err := q.QueryRowContext(ctx, `SELECT delete_error, delete_by FROM organizations WHERE id='o2'`).Scan(&msg, &by); err != nil || msg != "legal hold" || by != "op" {
		t.Fatalf("error kept: %q %q %v", msg, by, err)
	}
	if err := CancelOrgDeletion(cctx, q, "o2"); err != nil {
		t.Fatal(err)
	}
	if at, was, err := OrgDeletionSchedule(ctx, q, "o2"); err != nil || at != 0 || was {
		t.Fatalf("cancelled: %d %v %v", at, was, err)
	}
	if err := q.QueryRowContext(ctx, `SELECT delete_error, delete_by FROM organizations WHERE id='o2'`).Scan(&msg, &by); err != nil || msg != "" || by != "" {
		t.Fatalf("cancel clears: %q %q %v", msg, by, err)
	}
	if ids, err := OrgsDueForDeletion(ctx, q, 300); err != nil || len(ids) != 1 {
		t.Fatalf("one due after cancel: %v %v", ids, err)
	}
	if emails, err := OrgOwnerEmails(ctx, q, "o1", 2); err != nil || len(emails) != 1 || emails[0] != "first@x" {
		t.Fatalf("owners' first addresses: %v %v", emails, err)
	}
	if _, _, _, err := OrgRealmClient(ctx, q, "o1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no realm: %v", err)
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO org_realms(org_id, realm, created, attached, kc_client_id) VALUES('o1','acme',0,1,'cid')`); err != nil {
		t.Fatal(err)
	}
	if realm, attached, cid, err := OrgRealmClient(ctx, q, "o1"); err != nil || realm != "acme" || !attached || cid != "cid" {
		t.Fatalf("realm: %q %v %q %v", realm, attached, cid, err)
	}
	if v, err := SchemaVersion(ctx, q); err != nil || v == 0 {
		t.Fatalf("schema version: %d %v", v, err)
	}
}
