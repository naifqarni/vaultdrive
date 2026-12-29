package store

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"testing"
)

func TestSSORealmGroups(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, sso, suspended, display_name) VALUES
			('u1','owner','','','',0,1,0,0,'Owner'), ('u2','bob','','','',0,2,1,0,'Bob'), ('u3','carol','','','',0,3,1,1,''), ('u4','dan','','','',0,4,1,0,'')`,
		`INSERT INTO organizations(id, name, created) VALUES('o1','Acme',0)`,
		`INSERT INTO org_members(id, org_id, user_id, role, state, private, created, owner, admin_by_idp, org_key_state) VALUES
			('m1','o1','u1',2,1,1,0,1,0,1), ('m2','o1','u2',2,1,1,0,0,1,1), ('m3','o1','u3',1,1,1,0,0,0,0), ('m4','o1','u4',1,0,1,0,0,0,0)`,
		`UPDATE org_members SET org_key_token='t', org_key_signature='s' WHERE id='m2'`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a1','u1','owner@acme.test',1), ('a2','u2','bob@acme.test',1),
			('a3','u3','carol@acme.test',1), ('a4','u4','dan@acme.test',1), ('a5','u2','bob2@acme.test',2)`,
		`INSERT INTO org_role_assignments(member_id, role_id, created) VALUES('m2','user-admin',5)`,
		`INSERT INTO org_realms(org_id, realm, created) VALUES('o1','acme',0)`,
		`INSERT INTO labels(id, user_id, name, type, color, ord, notify, expanded, sticky, realm_group) VALUES
			('l1','u1','Eng','2','#fff',4,0,0,0,'o1:g1'), ('l2','u1','Mine','2','#fff',5,0,0,0,''), ('l3','u1','Other','2','#fff',6,0,0,0,'o10:g1')`,
		`INSERT INTO sso_subjects(org_id, subject, user_id, seen) VALUES('o1','old','u2',1), ('o1','new','u2',2)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	// Roles.
	members, err := RealmRoleMembers(ctx, q, "o1")
	if err != nil || len(members) != 2 || members[0] != (RealmRoleMember{"m2", "u2", "bob@acme.test", 2, 1, true}) || members[1].MemberID != "m3" {
		t.Fatalf("role members (enabled, single sign-on, not the owner): %+v %v", members, err)
	}
	if ok, err := IdPHoldsRole(ctx, q, "o1", "user-admin"); err != nil || !ok {
		t.Fatalf("holds: %v %v", ok, err)
	}
	if ok, err := IdPHoldsRole(ctx, q, "o1", "security-admin"); err != nil || ok {
		t.Fatalf("holds none: %v %v", ok, err)
	}
	if m, err := GetMemberRoleState(ctx, q, "m4"); err != nil || m != (MemberRoleState{Role: 1, KeyState: 0, State: 0, ByIdP: false}) {
		t.Fatalf("state: %+v %v", m, err)
	}
	if _, err := GetMemberRoleState(ctx, q, "m9"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("gone: %v", err)
	}
	if err := DropMemberKeyCopy(ctx, q, "m2"); err != nil {
		t.Fatal(err)
	}
	var token sql.NullString
	var keyState int
	if err := q.QueryRowContext(ctx, `SELECT org_key_token, org_key_state FROM org_members WHERE id='m2'`).Scan(&token, &keyState); err != nil || token.Valid || keyState != 0 {
		t.Fatalf("key dropped: %v %d %v", token, keyState, err)
	}
	if err := ClearMemberRoles(ctx, q, "m2"); err != nil {
		t.Fatal(err)
	}
	if err := SetAdminByIdP(ctx, q, "m2", false); err != nil {
		t.Fatal(err)
	}
	if ok, _ := IdPHoldsRole(ctx, q, "o1", "user-admin"); ok {
		t.Fatal("roles cleared")
	}
	if m, _ := GetMemberRoleState(ctx, q, "m2"); m.ByIdP {
		t.Fatalf("by IdP off: %+v", m)
	}

	// The groups that answered empty.
	if seen, err := RealmEmptySeen(ctx, q, "o1"); err != nil || seen != "" {
		t.Fatalf("empty seen: %q %v", seen, err)
	}
	if err := SetRealmEmptySeen(ctx, q, "o1", "teams role:x"); err != nil {
		t.Fatal(err)
	}
	if seen, _ := RealmEmptySeen(ctx, q, "o1"); seen != "teams role:x" {
		t.Fatalf("set: %q", seen)
	}
	if _, err := RealmEmptySeen(ctx, q, "o9"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("no realm stays ErrNoRows: %v", err)
	}

	// Teams.
	if owner, err := ActiveOwner(ctx, q, "o1"); err != nil || owner != "u1" {
		t.Fatalf("owner: %q %v", owner, err)
	}
	if _, err := ActiveOwner(ctx, q, "o9"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no owner: %v", err)
	}
	if addrs, err := ActiveSSOMemberAddresses(ctx, q, "o1"); err != nil || !reflect.DeepEqual(addrs, []string{"bob@acme.test"}) {
		t.Fatalf("active single sign-on members (not suspended, enabled): %v %v", addrs, err)
	}
	if n, err := RealmTeamCount(ctx, q, "o1:"); err != nil || n != 1 {
		t.Fatalf("teams: %d %v", n, err)
	}
	if c, err := LabelNameClash(ctx, q, "u1", 2, "Mine", "o1:g2"); err != nil || !c {
		t.Fatalf("clash: %v %v", c, err)
	}
	if c, err := LabelNameClash(ctx, q, "u1", 2, "Eng", "o1:g1"); err != nil || c {
		t.Fatalf("its own team is no clash: %v %v", c, err)
	}
	l, err := RealmTeamByKey(ctx, q, "o1:g1", 2)
	if err != nil || l.ID != "l1" || l.UserID != "u1" || l.Name != "Eng" {
		t.Fatalf("by key: %+v %v", l, err)
	}
	if _, err := RealmTeamByKey(ctx, q, "o1:g2", 2); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no team: %v", err)
	}
	if err := AddRealmTeam(ctx, q, RealmTeamLabel{ID: "l4", UserID: "u1", Name: "Ops", Key: "o1:g2"}, 2, "#123"); err != nil {
		t.Fatal(err)
	}
	var ord, team, notify int
	var color, key string
	if err := q.QueryRowContext(ctx, `SELECT ord, team, notify, color, realm_group FROM labels WHERE id='l4'`).Scan(&ord, &team, &notify, &color, &key); err != nil ||
		ord != 7 || team != 1 || notify != 1 || color != "#123" || key != "o1:g2" {
		t.Fatalf("added: %d %d %d %q %q %v", ord, team, notify, color, key, err)
	}
	if err := SetGroupMembers(ctx, q, "l4", []string{"a@x", "b@x"}); err != nil {
		t.Fatal(err)
	}
	if err := SetGroupMembers(ctx, q, "l4", []string{"b@x"}); err != nil {
		t.Fatal(err)
	}
	if got, err := GroupMembers(ctx, q, "l4"); err != nil || !reflect.DeepEqual(got, []string{"b@x"}) {
		t.Fatalf("members: %v %v", got, err)
	}
	if err := SetRealmTeam(ctx, q, "l4", "u2", "Ops 2"); err != nil {
		t.Fatal(err)
	}
	all, err := RealmTeamLabels(ctx, q, "o1:")
	if err != nil || len(all) != 2 {
		t.Fatalf("labels: %+v %v", all, err)
	}
	for _, l := range all {
		if l.ID == "l4" && (l.UserID != "u2" || l.Name != "Ops 2" || l.Key != "o1:g2") {
			t.Fatalf("set: %+v", l)
		}
	}
	if err := DeleteRealmTeam(ctx, q, "l4"); err != nil {
		t.Fatal(err)
	}
	if n, err := ReleaseRealmTeams(ctx, q, "o1:"); err != nil || n != 1 {
		t.Fatalf("released: %d %v", n, err)
	}
	if n, _ := RealmTeamCount(ctx, q, "o10:"); n != 1 {
		t.Fatalf("another organization's prefix is left alone: %d", n)
	}

	// Members added and changed in Drive.
	if s, err := LatestSSOSubject(ctx, q, "o1", "u2"); err != nil || s != "new" {
		t.Fatalf("subject: %q %v", s, err)
	}
	if _, err := LatestSSOSubject(ctx, q, "o1", "u3"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no subject: %v", err)
	}
	for _, c := range []struct {
		email string
		want  bool
	}{{"bob", true}, {"bob2@acme.test", true}, {"eve@acme.test", false}} {
		if ok, err := LoginOrAddressTaken(ctx, q, c.email); err != nil || ok != c.want {
			t.Fatalf("taken %s: %v %v", c.email, ok, err)
		}
	}
	if err := SetMemberLimits(ctx, q, "m3", 1, 2, 3); err != nil {
		t.Fatal(err)
	}
	var vpn, ai, lumo int64
	if err := q.QueryRowContext(ctx, `SELECT max_vpn, max_ai, max_lumo FROM org_members WHERE id='m3'`).Scan(&vpn, &ai, &lumo); err != nil || vpn != 1 || ai != 2 || lumo != 3 {
		t.Fatalf("limits: %d %d %d %v", vpn, ai, lumo, err)
	}
	if _, err := q.ExecContext(ctx, `UPDATE users SET scim_suspended=1 WHERE id='u4'; UPDATE users SET suspended=1 WHERE id='u4'`); err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"u3", "u4"} {
		if err := LiftIdPSuspension(ctx, q, u); err != nil {
			t.Fatal(err)
		}
	}
	var s3, s4 int
	if err := q.QueryRowContext(ctx, `SELECT (SELECT suspended FROM users WHERE id='u3'), (SELECT suspended FROM users WHERE id='u4')`).Scan(&s3, &s4); err != nil || s3 != 1 || s4 != 0 {
		t.Fatalf("lifted only the provider's: %d %d %v", s3, s4, err)
	}
	if n, sso, err := DisplayNameAndSSO(ctx, q, "u3"); err != nil || n != "" || !sso {
		t.Fatalf("no display name: %q %v %v", n, sso, err)
	}
	if _, _, err := DisplayNameAndSSO(ctx, q, "u9"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("gone stays ErrNoRows: %v", err)
	}
}
