package store

import (
	"context"
	"errors"
	"testing"
)

func TestAccountLogs(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, tenant_id) VALUES
			('u1','alice','','','',0,0,'t1'), ('u2','bob','','','',0,0,'t1'), ('u3','carol','','','',0,0,'t1'), ('u4','dan','','','',0,0,'t1')`,
		`INSERT INTO audit_events(id, tenant_id, time, actor_user, actor_session, action, client_ip) VALUES
			(1,'o1',10,'u1','s1','auth.login','1.1.1.1'),
			(2,'o1',11,'u1','s1','auth.second_factor',''),
			(3,'o1',12,'u1','s2','auth.login','2.2.2.2'),
			(4,'o1',13,'u1','','drive.upload',''),
			(5,'o1',14,'u2','s9','auth.login',''),
			(6,'t2',15,'u1','s3','auth.login','')`,
		`INSERT INTO user_settings(user_id, data) VALUES('u1','{"Email":{"Value":"A@x.test"}}'), ('u2','{"Email":{"Value":"b@y.test"}}')`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a1','u3','a@x.test',1), ('a2','u2','z@x.test',1)`,
		`INSERT INTO organizations(id, name, created) VALUES('o1','Acme',0)`,
		`INSERT INTO org_members(id, org_id, user_id, role, state, owner, private, created) VALUES
			('m1','o1','u1',2,1,1,0,1), ('m2','o1','u2',2,1,0,0,2), ('m3','o1','u3',2,0,0,0,3), ('m4','o1','u4',1,1,0,0,4)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	// Joining the organization made it the accounts' tenant.
	actions := []string{"auth.login", "auth.second_factor"}
	total, logs, err := AuthLogs(ctx, q, "u1", 0, actions, 10, 0)
	if err != nil || total != 3 || len(logs) != 3 {
		t.Fatalf("logs: %d %v %v", total, logs, err)
	}
	if logs[0].Time != 12 || logs[0].TwoFactor || logs[2].Time != 10 || !logs[2].TwoFactor || logs[2].IP != "1.1.1.1" {
		t.Fatalf("entries: %+v", logs)
	}
	if total, logs, err = AuthLogs(ctx, q, "u1", 2, actions, 1, 0); err != nil || total != 1 || len(logs) != 1 || logs[0].Time != 12 {
		t.Fatalf("since: %d %v %v", total, logs, err)
	}
	if total, logs, err = AuthLogs(ctx, q, "u1", 0, actions, 1, 1); err != nil || total != 3 || len(logs) != 1 || logs[0].Time != 11 {
		t.Fatalf("page: %d %v %v", total, logs, err)
	}
	if last, err := LastAuditEventOf(ctx, q, "u1"); err != nil || last != 6 {
		t.Fatalf("last: %d %v", last, err)
	}
	if last, err := LastAuditEventOf(ctx, q, "u9"); err != nil || last != 0 {
		t.Fatalf("none: %d %v", last, err)
	}
	rows, err := SettingsContaining(ctx, q, "%a@x.test%")
	if err != nil || len(rows) != 1 || rows[0].UserID != "u1" {
		t.Fatalf("settings: %v %v", rows, err)
	}
	if owners, err := AddressOwners(ctx, q, "a@x.test"); err != nil || len(owners) != 1 || owners[0] != "u3" {
		t.Fatalf("owners: %v %v", owners, err)
	}
	admins, err := EnabledOrgAdminsExcept(ctx, q, "o1", 2, 1, "u2")
	if err != nil || len(admins) != 1 || admins[0] != "u1" {
		t.Fatalf("admins: %v %v", admins, err)
	}
	if _, err := OrgName(ctx, q, "o9"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing org: %v", err)
	}
}
