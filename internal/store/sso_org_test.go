package store

import (
	"context"
	"errors"
	"testing"
)

func TestSSOOrg(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO organizations(id, name, created) VALUES('o1','one',0)`,
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, tenant_id, sso) VALUES
			('u1','owner','','','',0,0,'o1',0), ('u2','pw','','','',0,0,'o1',0), ('u3','sso','','','',0,0,'o1',1),
			('u4','other','','','',0,0,'o1',0), ('u5','wild','','','',0,0,'o1',0)`,
		`INSERT INTO org_members(id, org_id, user_id, role, private, created, owner, state) VALUES
			('m1','o1','u1',2,0,0,1,1), ('m2','o1','u2',1,0,0,0,1), ('m3','o1','u3',1,0,0,0,1), ('m4','o1','u4',1,0,0,0,1), ('m5','o1','u5',1,0,0,0,1)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a1','u1','o@Corp.X',1), ('a2','u2','P@CORP.X',1), ('a3','u3','S@corp.x',1),
			('a4','u4','x@other.x',1), ('a5','u5','w@corpZx',1)`,
		`INSERT INTO sessions(uid,user_id,access_hash,refresh_hash,access_expires,created) VALUES
			('s1','u1','','',0,1), ('s2','u2','','',0,1), ('s3','u3','','',0,1), ('s4','u4','','',0,1), ('s5','u5','','',0,1), ('s6','u2','','',0,2)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if n, err := SSOMemberCount(ctx, q, "o1"); err != nil || n != 1 {
		t.Fatalf("members: %d %v", n, err)
	}
	if err := SetSSOSettings(ctx, q, "o1", SSOSettings{Issuer: "i"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no provider: %v", err)
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO sso_providers(org_id, domain, issuer, client_id, client_secret, created) VALUES('o1','corp.x','i','c','s',0)`); err != nil {
		t.Fatal(err)
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if err := SetSSOSettings(gone, q, "o1", SSOSettings{Issuer: "i2", ClientID: "c2", Secret: "sealed", Enabled: true, Required: true}); err != nil {
		t.Fatalf("set after cancel: %v", err)
	}
	var issuer, secret string
	var enabled, required, orgSet int
	if err := q.QueryRowContext(ctx, `SELECT issuer, client_secret, enabled, required, org_set FROM sso_providers WHERE org_id='o1'`).
		Scan(&issuer, &secret, &enabled, &required, &orgSet); err != nil || issuer != "i2" || secret != "sealed" || enabled != 1 || required != 1 || orgSet != 0 {
		t.Fatalf("settings: %s %s %d %d %d %v", issuer, secret, enabled, required, orgSet, err)
	}
	// "corp_x" must not match "corpZx" through LIKE's _.
	if err := EndPasswordSessions(gone, q, "o1", "CORP.X"); err != nil {
		t.Fatalf("end after cancel: %v", err)
	}
	if err := EndPasswordSessions(ctx, q, "o1", "corp_x"); err != nil {
		t.Fatal(err)
	}
	left, err := strings1(ctx, q, `SELECT uid FROM sessions ORDER BY uid`)
	if err != nil || len(left) != 4 || left[0] != "s1" || left[1] != "s3" || left[2] != "s4" || left[3] != "s5" {
		t.Fatalf("sessions left: %v %v", left, err)
	}

	if _, err := SSOSubjectUser(ctx, q, "o1", "sub"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no subject: %v", err)
	}
	if err := RecordSSOSubject(gone, q, "o1", "sub", "u2", 5); err != nil {
		t.Fatalf("record after cancel: %v", err)
	}
	if err := RecordSSOSubject(ctx, q, "o1", "sub", "u3", 6); err != nil {
		t.Fatal(err)
	}
	if u, err := SSOSubjectUser(ctx, q, "o1", "sub"); err != nil || u != "u3" {
		t.Fatalf("subject: %s %v", u, err)
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO session_forks(selector, expires, user_id) VALUES('f3', 99, 'u3'), ('f2', 99, 'u2')`); err != nil {
		t.Fatal(err)
	}
	if n, err := EndUserSessions(gone, q, "u3"); err != nil || n != 1 {
		t.Fatalf("end user sessions: %d %v", n, err)
	}
	if n, err := EndUserSessions(ctx, q, "u3"); err != nil || n != 0 {
		t.Fatalf("again: %d %v", n, err)
	}
	if forks, err := strings1(ctx, q, `SELECT selector FROM session_forks ORDER BY selector`); err != nil || len(forks) != 1 || forks[0] != "f2" {
		t.Fatalf("forks left: %v %v", forks, err)
	}

	list, err := RealmTierMembers(ctx, q, "o1")
	if err != nil || len(list) != 1 || list[0] != (RealmTierMember{"m3", "S@corp.x", ""}) {
		t.Fatalf("tier members: %+v %v", list, err)
	}
	if n, err := RealmTieredMembers(ctx, q, "o1"); err != nil || n != 0 {
		t.Fatalf("tiered: %d %v", n, err)
	}
	if err := SetRealmStorageTier(gone, q, "m3", "big"); err != nil {
		t.Fatal(err)
	}
	if n, err := RealmTieredMembers(ctx, q, "o1"); err != nil || n != 1 {
		t.Fatalf("tiered after set: %d %v", n, err)
	}
}

func TestOrgKeyReady(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	if _, err := q.ExecContext(ctx, `INSERT INTO organizations(id, name, created, private_key, fingerprint_signature) VALUES('o1','one',0,NULL,NULL), ('o2','two',0,'k',NULL), ('o3','three',0,'k','f')`); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]bool{"o1": false, "o2": false, "o3": true} {
		if got, err := OrgKeyReady(ctx, q, id); err != nil || got != want {
			t.Fatalf("%s: %v %v", id, got, err)
		}
	}
	if _, err := OrgKeyReady(ctx, q, "o9"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
}
