package store

import (
	"context"
	"errors"
	"testing"
)

func TestAccountRecovery(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, tenant_id) VALUES
			('u1','alice','','','',0,0,''), ('u2','bob','','','',0,0,''), ('u3','carol','','','',0,0,'')`,
		`INSERT INTO user_keys(id, user_id, private_key, is_primary, active) VALUES
			('k1','u1','pk1',1,1), ('k2','u1','pk2',0,1), ('k3','u1','old',0,0), ('k9','u2','pk9',1,1)`,
		`INSERT INTO organizations(id, name, created) VALUES('o1','Acme',0)`,
		`INSERT INTO org_members(id, org_id, user_id, role, state, private, created) VALUES
			('m1','o1','u1',1,1,0,0), ('m2','o1','u2',2,1,0,0), ('m3','o1','u3',2,0,0,0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if n, err := UserName(ctx, q, "u1"); err != nil || n != "alice" {
		t.Fatalf("name: %q %v", n, err)
	}
	if _, err := UserName(ctx, q, "nobody"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no user: %v", err)
	}
	if _, err := MnemonicStatus(ctx, q, "u1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no phrase: %v", err)
	}
	keys := []MnemonicKey{{ID: "k1", PrivateKey: "m1"}, {ID: "k2", PrivateKey: "m2"}}
	if err := ReplaceMnemonicKeys(cctx, q, "u1", keys[:1]); err != nil {
		t.Fatal(err)
	}
	if err := ReplaceMnemonicKeys(cctx, q, "u1", keys); err != nil {
		t.Fatal(err)
	}
	if err := SaveMnemonic(cctx, q, "u1", 3, "ks", []byte("s"), []byte("v")); err != nil {
		t.Fatal(err)
	}
	if got, err := MnemonicKeys(ctx, q, "u1"); err != nil || len(got) != 2 || got[0] != (MnemonicKey{"k1", "m1", "ks"}) {
		t.Fatalf("keys: %v %v", got, err)
	}
	if s, v, err := MnemonicVerifier(ctx, q, "u1", 3); err != nil || string(s) != "s" || string(v) != "v" {
		t.Fatalf("verifier: %q %q %v", s, v, err)
	}
	if _, _, err := MnemonicVerifier(ctx, q, "u1", 2); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other state: %v", err)
	}
	if err := SetMnemonicStatusIf(cctx, q, "u1", 2, 4); err != nil {
		t.Fatal(err)
	}
	if s, _ := MnemonicStatus(ctx, q, "u1"); s != 3 {
		t.Fatalf("moved from another state: %d", s)
	}
	if err := SetMnemonicStatusIf(cctx, q, "u1", 3, 4); err != nil {
		t.Fatal(err)
	}
	if s, _ := MnemonicStatus(ctx, q, "u1"); s != 4 {
		t.Fatalf("outdated: %d", s)
	}
	if err := ClearMnemonic(cctx, q, "u1", 2); err != nil {
		t.Fatal(err)
	}
	if got, _ := MnemonicKeys(ctx, q, "u1"); len(got) != 0 {
		t.Fatalf("keys kept: %v", got)
	}
	if _, _, err := MnemonicVerifier(ctx, q, "u1", 2); !errors.Is(err, ErrNotFound) {
		t.Fatalf("verifier kept: %v", err)
	}
	if o, err := ActiveUserKeyOwner(ctx, q, "k9"); err != nil || o != "u2" {
		t.Fatalf("owner: %s %v", o, err)
	}
	if _, err := ActiveUserKeyOwner(ctx, q, "k3"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("inactive key: %v", err)
	}
	if id, pk, err := PrimaryActiveUserKey(ctx, q, "u1"); err != nil || id != "k1" || pk != "pk1" {
		t.Fatalf("primary: %s %s %v", id, pk, err)
	}
	if _, _, err := PrimaryActiveUserKey(ctx, q, "u3"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no keys: %v", err)
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO totp(user_id, pending) VALUES('u1','p')`); err != nil {
		t.Fatal(err)
	}
	if n, err := SecondFactorRows(ctx, q, "u1"); err != nil || n != 1 {
		t.Fatalf("factor rows count a pending seed: %d %v", n, err)
	}
	if err := SetUserPassword(cctx, q, "u1", "nks", []byte("ns"), []byte("nv")); err != nil {
		t.Fatal(err)
	}
	var ks string
	if err := q.QueryRowContext(ctx, `SELECT key_salt FROM users WHERE id='u1'`).Scan(&ks); err != nil || ks != "nks" {
		t.Fatalf("password: %q %v", ks, err)
	}
	for _, sig := range []string{"g1", "g2"} {
		if err := SetRecoverySecret(cctx, q, "u1", RecoverySecret{KeyID: "k1", Secret: "s", Signature: sig}); err != nil {
			t.Fatal(err)
		}
	}
	if r, err := RecoverySecrets(ctx, q, "u1"); err != nil || len(r) != 1 || r[0].Signature != "g2" {
		t.Fatalf("secrets: %v %v", r, err)
	}
	if err := DeleteRecoverySecrets(cctx, q, "u1"); err != nil {
		t.Fatal(err)
	}
	if r, _ := RecoverySecrets(ctx, q, "u1"); len(r) != 0 {
		t.Fatalf("secrets kept: %v", r)
	}
	if _, err := GetSessionRecovery(ctx, q, "u1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no recovery: %v", err)
	}
	if err := StartSessionRecovery(cctx, q, "u1", 1, 10, 20, "s1"); err != nil {
		t.Fatal(err)
	}
	if err := EndSessionRecoveryIf(cctx, q, "u1", 1, 3, 2); err != nil {
		t.Fatal(err)
	}
	if err := StartSessionRecovery(cctx, q, "u1", 1, 30, 40, "s2"); err != nil {
		t.Fatal(err)
	}
	r, err := GetSessionRecovery(ctx, q, "u1")
	if err != nil || r.State != 1 || r.Reason.Valid || r.Start != 30 || r.End != 40 || r.UID != "s2" {
		t.Fatalf("restarted: %+v %v", r, err)
	}
	if err := EndSessionRecoveryIf(cctx, q, "u1", 2, 3, 5); err != nil {
		t.Fatal(err)
	}
	if r, _ := GetSessionRecovery(ctx, q, "u1"); r.State != 1 {
		t.Fatalf("ended from another state: %+v", r)
	}
	if err := EndSessionRecoveryIf(cctx, q, "u1", 1, 3, 5); err != nil {
		t.Fatal(err)
	}
	if r, _ := GetSessionRecovery(ctx, q, "u1"); r.State != 3 || r.Reason.Int64 != 5 {
		t.Fatalf("ended: %+v", r)
	}
	if err := DeleteSessionRecovery(cctx, q, "u1"); err != nil {
		t.Fatal(err)
	}
	if _, err := GetSessionRecovery(ctx, q, "u1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted: %v", err)
	}
	if id, name, err := ActiveOrgOf(ctx, q, "u1"); err != nil || id != "o1" || name != "Acme" {
		t.Fatalf("org: %s %s %v", id, name, err)
	}
	if _, _, err := ActiveOrgOf(ctx, q, "u3"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("inactive member: %v", err)
	}
	if a, err := OtherOrgAdmins(ctx, q, "o1", "u1", 5); err != nil || len(a) != 1 || a[0] != "u2" {
		t.Fatalf("admins: %v %v", a, err)
	}
	if a, _ := OtherOrgAdmins(ctx, q, "o1", "u2", 5); len(a) != 0 {
		t.Fatalf("admins besides the only one: %v", a)
	}
}
