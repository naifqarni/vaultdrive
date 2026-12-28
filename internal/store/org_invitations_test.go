package store

import (
	"context"
	"errors"
	"testing"
)

func TestOrgInvitations(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO organizations(id, name, created) VALUES('o1','One',0), ('own','Own',0)`,
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, guest_of) VALUES
			('u1','u1','','','',0,0,''), ('u2','u2','','','',5,0,''), ('g','g','','','',0,0,'o1')`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a1','u1','Owner@X',1), ('a2','u2','bee@x',1), ('ag','g','guest:o1:gee@x',1), ('ag2','g','gee2@x',2)`,
		`INSERT INTO org_members(id, org_id, user_id, role, private, created, owner) VALUES('m1','o1','u1',2,0,0,1), ('mown','own','u2',2,1,0,1)`,
		`INSERT INTO org_role_assignments(member_id, role_id, created) VALUES('mown','r',0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if uid, err := InvitableUserID(ctx, q, "  BEE@x "); err != nil || uid != "u2" {
		t.Fatalf("invitable: %q %v", uid, err)
	}
	for _, e := range []string{"guest:o1:gee@x", "gee2@x", "nobody@x"} {
		if _, err := InvitableUserID(ctx, q, e); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s invitable: %v", e, err)
		}
	}
	if n, err := OtherOrgMembers(ctx, q, "own", "mown"); err != nil || n != 0 {
		t.Fatalf("others: %d %v", n, err)
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if err := AddInvitation(gone, q, NewInvitation{ID: "inv", OrgID: "o1", Email: "Bee@X", Role: 1, State: 4, MaxSpace: 30}, 1); err != nil {
		t.Fatalf("invite after cancel: %v", err)
	}
	if dup, err := MemberOrInvited(ctx, q, "o1", "nope", "bee@x"); err != nil || !dup {
		t.Fatalf("already invited: %v %v", dup, err)
	}
	if dup, err := MemberOrInvited(ctx, q, "o1", "u1", "x@x"); err != nil || !dup {
		t.Fatalf("already a member: %v %v", dup, err)
	}
	if dup, err := MemberOrInvited(ctx, q, "own", "u1", "bee@x"); err != nil || dup {
		t.Fatalf("not in that organization: %v %v", dup, err)
	}
	if err := EditInvitation(ctx, q, "inv", 40, 2); err != nil {
		t.Fatal(err)
	}
	list, err := PendingInvitations(ctx, q, "u2", 4, "")
	if err != nil || len(list) != 1 || list[0].ID != "inv" || list[0].OrgName != "One" || list[0].MaxSpace != 40 {
		t.Fatalf("pending: %+v %v", list, err)
	}
	if list, err := PendingInvitations(ctx, q, "u1", 4, ""); err != nil || len(list) != 0 {
		t.Fatalf("someone else's invitation: %+v %v", list, err)
	}
	if list, err := PendingInvitations(ctx, q, "u2", 4, "other"); err != nil || len(list) != 0 {
		t.Fatalf("by id: %+v %v", list, err)
	}
	if e, err := OrgOwnerEmail(ctx, q, "o1"); err != nil || e != "Owner@X" {
		t.Fatalf("owner email: %q %v", e, err)
	}
	if e, err := OrgOwnerEmail(ctx, q, "nope"); err != nil || e != "" {
		t.Fatalf("no owner: %q %v", e, err)
	}
	if n, err := ActiveOrgVolumeCount(ctx, q, "own"); err != nil || n != 0 {
		t.Fatalf("drives: %d %v", n, err)
	}
	if err := DissolveOrg(ctx, q, "own", "mown"); err != nil {
		t.Fatal(err)
	}
	if err := AcceptInvitation(ctx, q, "inv", "u2", 1, 40); err != nil {
		t.Fatal(err)
	}
	if err := AcceptInvitation(ctx, q, "inv", "u2", 1, 40); err != nil {
		t.Fatalf("accepting twice: %v", err)
	}
	var n int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM organizations WHERE id='own'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("own organization left: %d %v", n, err)
	}
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM org_role_assignments`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("roles left: %d %v", n, err)
	}
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM org_members m JOIN users u ON u.id=m.user_id
		WHERE m.id='inv' AND m.user_id='u2' AND m.private=1 AND m.invite_email IS NULL AND u.max_space=40`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("accepted: %d %v", n, err)
	}
	if j, err := JoinedByInvitation(ctx, q, "inv"); err != nil || !j {
		t.Fatalf("joined by invitation: %v %v", j, err)
	}
	if j, err := JoinedByInvitation(ctx, q, "m1"); err != nil || j {
		t.Fatalf("not invited: %v %v", j, err)
	}
}
