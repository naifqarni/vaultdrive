package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestAuthDevices(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO organizations(id, created) VALUES('o1',0)`,
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, sso, sso_converted, sso_temporary) VALUES
			('u1','u1@x','','','',0,0,1,1,1), ('u2','u2','','','',0,0,0,0,0)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a2','u1','b@x',2), ('a1','u1','a@x',1)`,
		`INSERT INTO org_members(id, org_id, user_id, role, private, state, owner, created) VALUES('m1','o1','u1',1,1,1,0,0)`,
		`INSERT INTO user_keys(id, user_id, private_key, is_primary, active) VALUES('k1','u1','old',1,1), ('k2','u1','gone',0,0)`,
		`INSERT INTO sessions(uid, user_id, access_hash, refresh_hash, access_expires, created) VALUES('s1','u1','h1','r1',0,0), ('s2','u1','h2','r2',0,0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	addr, err := FirstAddressID(ctx, q, "u1")
	if err != nil || addr != "a1" {
		t.Fatalf("first address: %q %v", addr, err)
	}
	if _, err := FirstAddressID(ctx, q, "u2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no address: %v", err)
	}
	tok := sql.NullString{String: "tok", Valid: true}
	for i, id := range []string{"d1", "d2"} {
		if err := AddAuthDevice(cctx, q, AuthDevice{ID: id, UserID: "u1", State: 2, Name: "n", TokenHash: "h" + id, ActivationToken: tok,
			AddressID: sql.NullString{String: addr, Valid: true}, CodeVersion: 1, Created: int64(i), LastActivity: int64(i)}, "s"+string(rune('1'+i))); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := AuthDeviceCount(ctx, q, "u1"); err != nil || n != 2 {
		t.Fatalf("count: %d %v", n, err)
	}
	if ds, err := UserAuthDevices(ctx, q, "u1"); err != nil || len(ds) != 2 || ds[0].ID != "d1" || ds[0].ActivationToken.String != "tok" {
		t.Fatalf("list: %+v %v", ds, err)
	}
	if _, err := UserAuthDevice(ctx, q, "u2", "d1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("someone else's device: %v", err)
	}
	if err := SetAuthDeviceState(cctx, q, "d1", 3); err != nil {
		t.Fatal(err)
	}
	if ms, err := OrgAuthDevicesIn(ctx, q, "o1", 3); err != nil || len(ms) != 1 || ms[0].MemberID != "m1" || ms[0].ID != "d1" || ms[0].TokenHash != "hd1" {
		t.Fatalf("pending for admins: %+v %v", ms, err)
	}
	if m, err := OrgMemberAuthDevice(ctx, q, "o1", "d1", "m1"); err != nil || m.UserID != "u1" {
		t.Fatalf("member device: %+v %v", m, err)
	}
	if _, err := OrgMemberAuthDevice(ctx, q, "o1", "d1", "other"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another member's device: %v", err)
	}
	if _, err := OrgMemberAuthDevice(ctx, q, "o2", "d1", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another organization's device: %v", err)
	}
	if err := ActivateAuthDevice(cctx, q, "d1", "secret", 1, 5); err != nil {
		t.Fatal(err)
	}
	d, err := UserAuthDevice(ctx, q, "u1", "d1")
	if err != nil || d.State != 1 || d.Secret.String != "secret" || d.ActivationToken.Valid || d.Activated != 5 {
		t.Fatalf("activated: %+v %v", d, err)
	}
	var converted, temporary int
	if err := q.QueryRowContext(ctx, `SELECT sso_converted, sso_temporary FROM users WHERE id='u1'`).Scan(&converted, &temporary); err != nil || converted != 0 {
		t.Fatalf("welcome stays: %d %v", converted, err)
	}
	if err := TouchAuthDevice(cctx, q, "d2", "s9", 7); err != nil {
		t.Fatal(err)
	}
	if id, err := SessionAuthDevice(ctx, q, "u1", "s9", 4); err != nil || id != "d2" {
		t.Fatalf("session device: %q %v", id, err)
	}
	if uid, err := AuthDeviceSession(ctx, q, "d2"); err != nil || uid != "s9" {
		t.Fatalf("device session: %q %v", uid, err)
	}
	if err := RejectAuthDevice(cctx, q, "d2", 4, 8); err != nil {
		t.Fatal(err)
	}
	if _, err := SessionAuthDevice(ctx, q, "u1", "s9", 4); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a rejected device is not the session's: %v", err)
	}
	if d, err := UserAuthDevice(ctx, q, "u1", "d2"); err != nil || d.Secret.Valid || d.ActivationToken.Valid || d.State != 4 || d.Rejected != 8 {
		t.Fatalf("rejected keeps no secret: %+v %v", d, err)
	}
	if err := SetSSOTemporary(cctx, q, "u1", false); err != nil {
		t.Fatal(err)
	}
	if err := q.QueryRowContext(ctx, `SELECT sso_temporary FROM users WHERE id='u1'`).Scan(&temporary); err != nil || temporary != 0 {
		t.Fatalf("temporary: %d %v", temporary, err)
	}
	if rs, err := NoticeRecipients(ctx, q, "u1"); err != nil || len(rs) != 3 {
		t.Fatalf("recipients (two addresses and the login): %v %v", rs, err)
	}
	if rs, err := NoticeRecipients(ctx, q, "u2"); err != nil || len(rs) != 0 {
		t.Fatalf("not sso: %v %v", rs, err)
	}
	if k, err := ActiveUserKey(ctx, q, "u1", "k1"); err != nil || k != "old" {
		t.Fatalf("key: %q %v", k, err)
	}
	if _, err := ActiveUserKey(ctx, q, "u1", "k2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("inactive key: %v", err)
	}
	if err := RelockUserKey(cctx, q, "u1", "k1", "new", 6); err != nil {
		t.Fatal(err)
	}
	if err := RelockUserKey(cctx, q, "u2", "k1", "x", 4); !errors.Is(err, ErrNotFound) {
		t.Fatalf("someone else's key: %v", err)
	}
	if uids, err := SessionsOfExcept(ctx, q, "u1", "s1"); err != nil || len(uids) != 1 || uids[0] != "s2" {
		t.Fatalf("other sessions: %v %v", uids, err)
	}
	if err := DeleteAuthDevicesOutside(cctx, q, "u1", "s9"); err != nil {
		t.Fatal(err)
	}
	if n, _ := AuthDeviceCount(ctx, q, "u1"); n != 1 {
		t.Fatalf("outside the session: %d left", n)
	}
	if err := AddAuthDevice(cctx, q, AuthDevice{ID: "d3", UserID: "u1", State: 2, Name: "n", TokenHash: "hd3", CodeVersion: 1}, "s9"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteOtherAuthDevices(cctx, q, "u1", "d2"); err != nil {
		t.Fatal(err)
	}
	if ds, _ := UserAuthDevices(ctx, q, "u1"); len(ds) != 1 || ds[0].ID != "d2" {
		t.Fatalf("other devices than d2 stay: %+v", ds)
	}
	if err := DeleteUserAuthDevice(cctx, q, "u2", "d2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete someone else's: %v", err)
	}
	if err := DeleteUserAuthDevice(cctx, q, "u1", "d2"); err != nil {
		t.Fatal(err)
	}
}
