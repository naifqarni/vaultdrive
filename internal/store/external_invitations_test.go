package store

import (
	"context"
	"errors"
	"testing"
)

func TestExternalInvitations(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0), ('u2','u2','','','',0,0)`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified) VALUES('v1','u1','s0',1,0,0)`,
		`INSERT INTO links(id, volume_id, parent_id, type, state, name, node_key, node_passphrase, node_passphrase_sig, created, modified)
			VALUES('root','v1',NULL,1,1,'r','k','p','s',1,1)`,
		`INSERT INTO shares(id, volume_id, link_id, type, creator, address_id, address_key_id, key, passphrase, passphrase_sig, created)
			VALUES('s1','v1','root',2,'a@x','a1','k1','k','p','s',0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if tenant, err := ShareVolumeTenant(ctx, q, "s1"); err != nil || tenant == "" {
		t.Fatalf("tenant = %q, %v", tenant, err)
	}
	if ids, err := ExternalInvitationIDs(ctx, q, "s1"); err != nil || ids == nil || len(ids) != 0 {
		t.Fatalf("no invitations = %#v, %v", ids, err)
	}
	if list, err := ManagedExternalInvitations(ctx, q, "u1", 16); err != nil || list == nil || len(list) != 0 {
		t.Fatalf("no managed = %#v, %v", list, err)
	}
	if _, err := GetExternalInvitation(ctx, q, "e1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}

	// Writes go through even when the request has ended.
	gone, cancel := context.WithCancel(ctx)
	cancel()
	for i, e := range []ExternalInvitation{
		{ID: "e1", ShareID: "s1", InviterEmail: "a@x", InviteeEmail: "Dave@x", Signature: "sig", Permissions: 4, Created: 1},
		{ID: "e2", ShareID: "s1", InviterEmail: "a@x", InviteeEmail: "erin@x", Signature: "sig", Permissions: 4, Created: 2},
	} {
		if err := AddExternalInvitation(gone, q, e); err != nil {
			t.Fatalf("%d: %v", i, err)
		}
	}
	if n, err := ExternalInviteeCount(ctx, q, "s1", "dave@X"); err != nil || n != 1 {
		t.Fatalf("count = %d, %v (ignoring case)", n, err)
	}
	e, err := GetExternalInvitation(ctx, q, "e1")
	if err != nil || e.ShareID != "s1" || e.InviteeEmail != "Dave@x" || e.Signature != "sig" || e.Created != 1 {
		t.Fatalf("invitation = %+v, %v", e, err)
	}
	if err := SetExternalInvitationPerms(gone, q, "e1", 6); err != nil {
		t.Fatal(err)
	}
	if p, err := ExternalInvitationPerms(ctx, q, "e1", "s1"); err != nil || p != 6 {
		t.Fatalf("perms = %d, %v", p, err)
	}
	if _, err := ExternalInvitationPerms(ctx, q, "e1", "other"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other share: %v", err)
	}
	if ids, err := ExternalInvitationIDs(ctx, q, "s1"); err != nil || len(ids) != 2 || ids[0] != "e1" {
		t.Fatalf("ids = %v, %v", ids, err)
	}
	if list, err := ManagedExternalInvitations(ctx, q, "u1", 16); err != nil || len(list) != 2 || list[0].VolumeID != "v1" {
		t.Fatalf("managed = %+v, %v", list, err)
	}
	if list, _ := ManagedExternalInvitations(ctx, q, "u2", 16); len(list) != 0 {
		t.Fatalf("someone else manages %v", list)
	}
	if err := DeleteExternalInvitation(gone, q, "e1"); err != nil {
		t.Fatal(err)
	}
	if ids, _ := ExternalInvitationIDs(ctx, q, "s1"); len(ids) != 1 {
		t.Fatalf("after delete = %v", ids)
	}
}
