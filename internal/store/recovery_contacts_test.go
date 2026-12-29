package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestRecoveryContacts(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, guest_of) VALUES
			('u1','alice','','','',0,0,''), ('u2','bob','','','',0,0,''), ('u3','carol','','','',0,0,'u1')`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a1','u1','a@x',1), ('a2','u2','b@x',1)`,
		`INSERT INTO address_keys(id, address_id, private_key, public_key, token, signature, is_primary) VALUES
			('ak1','a1','p','pub1','','',1), ('ak2','a1','p','pub2','','',0), ('ak9','a2','p','pub9','','',1)`,
		`INSERT INTO inactive_address_keys(key_id, by_reset) VALUES('ak9',0)`,
		`INSERT INTO user_keys(id, user_id, private_key, is_primary, active) VALUES('k1','u1','pk1',1,1), ('k0','u1','pk0',0,0)`,
		`INSERT INTO organizations(id, name, created) VALUES('o1','Acme',0)`,
		`INSERT INTO org_members(id, org_id, user_id, role, state, private, created) VALUES('m1','o1','u1',2,1,1,0), ('m2','o1','u2',1,0,1,0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	if c, err := GetContactStanding(ctx, q, "u2"); err != nil || c.UnfitMemberships != 1 {
		t.Fatalf("disabled member: %+v %v", c, err)
	}
	if c, err := GetContactStanding(ctx, q, "u3"); err != nil || c.GuestOf != "u1" || c.UnfitMemberships != 0 {
		t.Fatalf("guest: %+v %v", c, err)
	}
	if _, err := GetContactStanding(ctx, q, "u9"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no account: %v", err)
	}
	if o, err := MembershipOrg(ctx, q, "u1"); err != nil || o != "o1" {
		t.Fatalf("org: %q %v", o, err)
	}
	if _, err := MembershipOrg(ctx, q, "u3"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no org: %v", err)
	}
	if ok, _ := EnabledMemberOf(ctx, q, "u2", "o1"); ok {
		t.Fatal("disabled member counts")
	}
	if ok, err := EnabledMemberOf(ctx, q, "u1", "o1"); err != nil || !ok {
		t.Fatalf("enabled member: %v %v", ok, err)
	}
	if k, err := ActivePrimaryAddressKeyOf(ctx, q, "u1", "a1"); err != nil || k != "ak1" {
		t.Fatalf("primary key: %q %v", k, err)
	}
	if _, err := ActivePrimaryAddressKeyOf(ctx, q, "u2", "a2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("inactive primary: %v", err)
	}
	if _, err := ActivePrimaryAddressKeyOf(ctx, q, "u2", "a1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("someone else's address: %v", err)
	}
	if k, err := ActiveUserKeyOf(ctx, q, "u1", "k1"); err != nil || k != "pk1" {
		t.Fatalf("active key: %q %v", k, err)
	}
	if _, err := ActiveUserKeyOf(ctx, q, "u1", "k0"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("inactive key: %v", err)
	}
	if ok, err := InactiveUserKeyOf(ctx, q, "u1", "k0"); err != nil || !ok {
		t.Fatalf("locked key: %v %v", ok, err)
	}
	if ok, _ := InactiveUserKeyOf(ctx, q, "u2", "k0"); ok {
		t.Fatal("someone else's locked key")
	}
	if pubs, err := ActiveAddressPublicKeys(ctx, q, "a2"); err != nil || len(pubs) != 0 {
		t.Fatalf("no active keys: %v %v", pubs, err)
	}
	if e, err := AddressEmailByID(ctx, q, "a2"); err != nil || e != "b@x" {
		t.Fatalf("email: %q %v", e, err)
	}
	if e, err := AddressEmailOf(ctx, q, "a9"); err != nil || e != "" {
		t.Fatalf("no address: %q %v", e, err)
	}

	add := func(a *DelegatedAccess) (bool, string) {
		t.Helper()
		var ok bool
		var why string
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		if err := st.TxContext(ctx, func(tx *sql.Tx) error {
			var err error
			ok, why, err = AddAccess(cctx, tx, a, 2)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return ok, why
	}
	acc := &DelegatedAccess{ID: "d1", Source: "u1", SourceAddress: "a1", SignatureKey: "ak1", Target: "u2", TargetAddress: "a2",
		TargetEmail: "b@x", Types: 1, State: 1, UserKeyToken: "tok", UserKeys: "[]", Created: 1}
	if ok, why := add(acc); !ok {
		t.Fatalf("first: %s", why)
	}
	acc.ID = "d2"
	if ok, why := add(acc); ok || why != "exists" {
		t.Fatalf("same contact: %v %s", ok, why)
	}
	acc.ID, acc.Target = "d2", "u3"
	if ok, _ := add(acc); !ok {
		t.Fatal("second contact refused")
	}
	acc.ID, acc.Target = "d3", "u9"
	if ok, why := add(acc); ok || why != "max" {
		t.Fatalf("over the limit: %v %s", ok, why)
	}
	if a, err := GetAccess(ctx, q, "d1", "u2", AccessContact); err != nil || a.Source != "u1" || a.RecoveryToken.Valid {
		t.Fatalf("contact's access: %+v %v", a, err)
	}
	if _, err := GetAccess(ctx, q, "d1", "u2", AccessOwner); !errors.Is(err, ErrNotFound) {
		t.Fatalf("wrong side: %v", err)
	}
	if list, err := Accesses(ctx, q, "u1", AccessOwner); err != nil || len(list) != 2 {
		t.Fatalf("owner's accesses: %v %v", list, err)
	}
	if on, _ := OnAccess(ctx, q, "d1", "u3", AccessContact); on {
		t.Fatal("not this access's contact")
	}
	// Ask for help, answer, and the owner's renewal ends it.
	if ok, err := AskAccess(ctx, q, "d1", "u2", 1, 2, 5); err != nil || ok {
		t.Fatalf("the contact asked: %v %v", ok, err)
	}
	if ok, err := AskAccess(ctx, q, "d1", "u1", 1, 2, 5); err != nil || !ok {
		t.Fatalf("ask: %v %v", ok, err)
	}
	if ok, _ := SetRecoveryToken(ctx, q, "d1", "u1", "rt", 2, 6); ok {
		t.Fatal("the owner answered for the contact")
	}
	if ok, err := SetRecoveryToken(ctx, q, "d1", "u2", "rt", 2, 6); err != nil || !ok {
		t.Fatalf("answer: %v %v", ok, err)
	}
	if ok, _ := SetRecoveryToken(ctx, q, "d1", "u2", "rt2", 2, 7); ok {
		t.Fatal("answered twice")
	}
	if ok, _ := RenewAccess(ctx, q, &DelegatedAccess{ID: "d1", Source: "u1", UserKeys: "[1]"}, 1, 1, 8); ok {
		t.Fatal("renewed from the wrong state")
	}
	if ok, err := RenewAccess(ctx, q, &DelegatedAccess{ID: "d1", Source: "u1", SourceAddress: "a1", UserKeys: "[1]"}, 2, 1, 8); err != nil || !ok {
		t.Fatalf("renew: %v %v", ok, err)
	}
	if a, _ := GetAccess(ctx, q, "d1", "u1", AccessOwner); a.State != 1 || a.RecoveryToken.Valid || a.RecoverableTime.Valid || a.UserKeys != "[1]" {
		t.Fatalf("after renewal: %+v", a)
	}
	if ok, err := AskAccess(ctx, q, "d1", "u1", 1, 2, 9); err != nil || !ok {
		t.Fatalf("ask again: %v %v", ok, err)
	}
	if ok, _ := ResetAccess(ctx, q, "d1", "u9", 2, 1, 9); ok {
		t.Fatal("a stranger reset it")
	}
	if ok, err := ResetAccess(ctx, q, "d1", "u2", 2, 1, 9); err != nil || !ok {
		t.Fatalf("the contact declines: %v %v", ok, err)
	}
	if err := ForceAccessState(ctx, q, "d1", 0, 9); err != nil {
		t.Fatal(err)
	}
	if ok, _ := DeleteAccess(ctx, q, "d1", "u9"); ok {
		t.Fatal("a stranger deleted it")
	}
	if ok, err := DeleteAccess(ctx, q, "d1", "u2"); err != nil || !ok {
		t.Fatalf("contact deletes: %v %v", ok, err)
	}
}
