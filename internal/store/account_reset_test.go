package store

import (
	"context"
	"errors"
	"testing"
)

func TestAccountReset(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, tenant_id) VALUES
			('u1','alice','s','v','oldsalt',0,0,''), ('u2','bob','','','',0,0,''), ('u3','carol','','','',0,0,'')`,
		`INSERT INTO user_keys(id, user_id, private_key, is_primary, active) VALUES
			('k1','u1','pk1',1,1), ('k0','u1','pk0',0,0)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a2','u1','b@x',1), ('a1','u1','a@x',0)`,
		`INSERT INTO address_keys(id, address_id, private_key, public_key, token, signature, is_primary) VALUES
			('ak1','a1','p','p','','',1), ('ak2','a2','p','p','','',1)`,
		`INSERT INTO organizations(id, name, created, settings) VALUES('o1','Acme',0,'{"x":1}'), ('o2','Solo',0,'{}')`,
		`INSERT INTO org_members(id, org_id, user_id, role, state, private, created) VALUES
			('m1','o1','u2',2,1,1,0), ('m2','o1','u3',1,0,0,0), ('m3','o2','u1',2,1,1,0)`,
		`INSERT INTO org_unprivatizations(member_id, state, admin_email, invitation_email, created, private_keys) VALUES
			('m1',2,'','',0,'keys'), ('m2',1,'','',0,NULL)`,
		`INSERT INTO volumes(id, user_id, state, share_id, created, modified, org_id) VALUES
			('v1','u1',1,'s',0,0,''), ('v2','u1',1,'s',0,0,'o1'), ('v3','u1',2,'s',0,0,'')`,
		`INSERT INTO user_settings(user_id, data) VALUES('u1','{"a":true}')`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if r, err := GetResetStanding(ctx, q, "u1"); err != nil || r.Name != "alice" || r.Suspended != 0 {
		t.Fatalf("standing: %+v %v", r, err)
	}
	if _, err := GetResetStanding(ctx, q, "nobody"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no account: %v", err)
	}
	if n, err := DisabledMemberships(ctx, q, "u3"); err != nil || n != 1 {
		t.Fatalf("disabled: %d %v", n, err)
	}
	if n, err := ManagedMemberships(ctx, q, "u3"); err != nil || n != 1 {
		t.Fatalf("managed: %d %v", n, err)
	}
	if n, _ := ManagedMemberships(ctx, q, "u2"); n != 0 {
		t.Fatalf("private member counted as managed: %d", n)
	}
	if n, err := KeyHoldingAdminships(ctx, q, "u2", 2); err != nil || n != 1 {
		t.Fatalf("admin of an organization with others: %d %v", n, err)
	}
	if n, _ := KeyHoldingAdminships(ctx, q, "u1", 2); n != 0 {
		t.Fatalf("admin of their own one-member organization: %d", n)
	}
	if id, raw, err := MemberOrgSettings(ctx, q, "u2"); err != nil || id != "o1" || raw != `{"x":1}` {
		t.Fatalf("org settings: %s %s %v", id, raw, err)
	}
	if _, _, err := MemberOrgSettings(ctx, q, "nobody"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no org: %v", err)
	}
	if raw, err := UserSettingsData(ctx, q, "u1"); err != nil || raw != `{"a":true}` {
		t.Fatalf("settings: %s %v", raw, err)
	}
	if _, err := UserSettingsData(ctx, q, "u2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no settings: %v", err)
	}
	if s, v, err := UserSRP(ctx, q, "u1"); err != nil || string(s) != "s" || string(v) != "v" {
		t.Fatalf("srp: %q %q %v", s, v, err)
	}
	if err := SetResetCode(cctx, q, "u1", "h0", 100, 1, "email"); err != nil {
		t.Fatal(err)
	}
	if err := SetResetCode(cctx, q, "u1", "h1", 100, 2, "sms"); err != nil {
		t.Fatal(err)
	}
	if c, err := ResetCodeChannel(ctx, q, "u1"); err != nil || c != "sms" {
		t.Fatalf("channel: %s %v", c, err)
	}
	if _, _, err := TakeResetCodeTry(cctx, q, "u1", 2, 101); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired code: %v", err)
	}
	for i := 0; i < 2; i++ {
		if h, c, err := TakeResetCodeTry(cctx, q, "u1", 2, 50); err != nil || h != "h1" || c != "sms" {
			t.Fatalf("try %d: %s %s %v", i, h, c, err)
		}
	}
	if _, _, err := TakeResetCodeTry(cctx, q, "u1", 2, 50); !errors.Is(err, ErrNotFound) {
		t.Fatalf("tries used up: %v", err)
	}
	if err := GiveResetCodeTryBack(cctx, q, "u1"); err != nil {
		t.Fatal(err)
	}
	if ok, err := SpendResetCode(cctx, q, "u1", "sms", "wrong", 50, 2); err != nil || ok {
		t.Fatalf("wrong code spent: %v %v", ok, err)
	}
	if ok, err := SpendResetCode(cctx, q, "u1", "email", "h1", 50, 2); err != nil || ok {
		t.Fatalf("code spent through another channel: %v %v", ok, err)
	}
	if ok, err := SpendResetCode(cctx, q, "u1", "sms", "h1", 101, 2); err != nil || ok {
		t.Fatalf("expired code spent: %v %v", ok, err)
	}
	if ok, err := SpendResetCode(cctx, q, "u1", "sms", "h1", 50, 2); err != nil || !ok {
		t.Fatalf("spend: %v %v", ok, err)
	}
	if _, err := ResetCodeChannel(ctx, q, "u1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("spent code kept: %v", err)
	}
	if err := SetResetCode(cctx, q, "u2", "h", 100, 1, "sms"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteResetCodeOn(cctx, q, "u2", "email"); err != nil {
		t.Fatal(err)
	}
	if _, err := ResetCodeChannel(ctx, q, "u2"); err != nil {
		t.Fatalf("deleted from another channel: %v", err)
	}
	if err := DeleteResetCodeOn(cctx, q, "u2", "sms"); err != nil {
		t.Fatal(err)
	}
	if _, err := ResetCodeChannel(ctx, q, "u2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("not deleted: %v", err)
	}
	if err := ReplaceKeysForReset(cctx, q, "u1", "k2", "pk2", 4); err != nil {
		t.Fatal(err)
	}
	keys, err := ResetUserKeys(ctx, q, "u1")
	if err != nil || len(keys) != 3 || keys[0] != (ResetUserKey{"k2", "pk2", 1, 1}) {
		t.Fatalf("keys: %v %v", keys, err)
	}
	var oldSalt string
	if err := q.QueryRowContext(ctx, `SELECT COALESCE(old_key_salt,'') FROM user_keys WHERE id='k1'`).Scan(&oldSalt); err != nil || oldSalt != "oldsalt" {
		t.Fatalf("old key kept under the old salt: %q %v", oldSalt, err)
	}
	var inactive, primary int
	if err := q.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM inactive_address_keys WHERE by_reset=1),
		(SELECT COUNT(*) FROM address_keys WHERE is_primary=1)`).Scan(&inactive, &primary); err != nil || inactive != 2 || primary != 0 {
		t.Fatalf("address keys: %d inactive, %d primary, %v", inactive, primary, err)
	}
	if err := ReplaceKeysForReset(cctx, q, "u1", "k3", "pk3", 4); err != nil {
		t.Fatalf("a second reset: %v", err)
	}
	if err := ResetUnprivatizations(cctx, q, "u2", 2, 1); err != nil {
		t.Fatal(err)
	}
	var state int
	var pkeys *string
	if err := q.QueryRowContext(ctx, `SELECT state, private_keys FROM org_unprivatizations WHERE member_id='m1'`).Scan(&state, &pkeys); err != nil || state != 1 || pkeys != nil {
		t.Fatalf("unprivatization: %d %v %v", state, pkeys, err)
	}
	if err := LockPersonalVolumes(cctx, q, "u1"); err != nil {
		t.Fatal(err)
	}
	var locked []string
	locked, err = strings1(ctx, q, `SELECT id FROM volumes WHERE locked=1 ORDER BY id`)
	if err != nil || len(locked) != 1 || locked[0] != "v1" {
		t.Fatalf("locked: %v %v", locked, err)
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO sessions(uid,user_id,access_hash,refresh_hash,access_expires,created) VALUES
		('s1','u1','','',0,5), ('s2','u1','','',0,3), ('s3','u1','','',0,4)`); err != nil {
		t.Fatal(err)
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO session_info(uid, app_version, by_admin) VALUES('s1','web-a',0), ('s3','web-b',1)`); err != nil {
		t.Fatal(err)
	}
	starts, err := OwnSessionStarts(ctx, q, "u1")
	if err != nil || len(starts) != 2 || starts[0] != (SessionStart{3, ""}) || starts[1] != (SessionStart{5, "web-a"}) {
		t.Fatalf("session starts: %v %v", starts, err)
	}
}
