package store

import (
	"context"
	"errors"
	"testing"
)

func TestOrgAdminMisc(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO organizations(id, created, settings) VALUES('o1',0,'{"a":1}'), ('o2',0,'{}')`,
		`INSERT INTO users(id, name, display_name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES
			('u1','u1','Ann Lee','','','',0,0), ('u2','u2','','','','',0,0), ('u3','u3','Ann Other','','','',0,0)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a1','u1','ann@x',1), ('a2','u2','bob_1@x',1), ('a3','u3','ann3@x',1)`,
		`INSERT INTO org_members(id, org_id, user_id, role, private, created) VALUES('m1','o1','u1',1,0,0), ('m2','o1','u2',1,0,0), ('m3','o2','u3',1,0,0)`,
		`INSERT INTO sessions(uid, user_id, access_hash, refresh_hash, access_expires, created) VALUES('p','u1','h1','r1',0,111), ('c','u2','h2','r2',0,999)`,
		`INSERT INTO session_info(uid) VALUES('p'), ('c')`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if err := MarkSessionByAdmin(gone, q, "c", "p", "u1"); err != nil {
		t.Fatalf("mark after cancel: %v", err)
	}
	if err := InheritSessionCreated(ctx, q, "c", "p"); err != nil {
		t.Fatal(err)
	}
	if err := SetSessionScopeUntil(ctx, q, "c", 500); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM session_info i JOIN sessions s ON s.uid=i.uid
		WHERE i.uid='c' AND i.parent_uid='p' AND i.by_admin=1 AND i.admin_user_id='u1' AND i.scope_until=500 AND s.created=111`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("admin session: %d %v", n, err)
	}
	if list, err := SearchOrgMembers(ctx, q, "o1", "%ann%", 20); err != nil || len(list) != 1 || list[0].ID != "m1" || list[0].Name != "Ann Lee" {
		t.Fatalf("search: %+v %v", list, err)
	}
	if list, err := SearchOrgMembers(ctx, q, "o1", `%b\_1%`, 20); err != nil || len(list) != 1 || list[0].Name != "u2" {
		t.Fatalf("escaped search, name falls back to login: %+v %v", list, err)
	}
	if list, err := SearchOrgMembers(ctx, q, "o1", "%", 1); err != nil || len(list) != 1 {
		t.Fatalf("limit: %+v %v", list, err)
	}
	if ok, err := IsOrgMember(ctx, q, "o1", "m3"); err != nil || ok {
		t.Fatalf("member of another organization: %v %v", ok, err)
	}
	if ok, err := IsOrgMember(ctx, q, "o1", "m2"); err != nil || !ok {
		t.Fatalf("member: %v %v", ok, err)
	}
	if raw, err := OrgSettings(ctx, q, "o1"); err != nil || raw != `{"a":1}` {
		t.Fatalf("settings: %q %v", raw, err)
	}
	if _, err := OrgSettings(ctx, q, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing organization: %v", err)
	}
	if err := SetOrgSettings(ctx, q, "o1", `{"b":2}`); err != nil {
		t.Fatal(err)
	}
	if raw, _ := OrgSettings(ctx, q, "o1"); raw != `{"b":2}` {
		t.Fatalf("settings not stored: %q", raw)
	}
	if err := SetOrgLogo(ctx, q, "o1", "L1", []byte("png")); err != nil {
		t.Fatal(err)
	}
	if img, err := OrgLogo(ctx, q, "o1", "L1"); err != nil || string(img) != "png" {
		t.Fatalf("logo: %q %v", img, err)
	}
	if _, err := OrgLogo(ctx, q, "o2", "L1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another organization's logo: %v", err)
	}
	if _, err := OrgLogo(ctx, q, "o1", "old"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("old logo id: %v", err)
	}
	if err := ClearOrgLogo(ctx, q, "o1"); err != nil {
		t.Fatal(err)
	}
	if _, err := OrgLogo(ctx, q, "o1", "L1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cleared logo: %v", err)
	}
}
