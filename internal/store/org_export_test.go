package store

import (
	"context"
	"slices"
	"testing"
)

func TestOrgExport(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','exp-a','','','',0,5), ('u2','exp-b','','','',0,5), ('u3','exp-c','','','',0,5)`,
		`INSERT INTO organizations(id, name, created) VALUES('o1','one',0), ('o2','two',0)`,
		`INSERT INTO org_members(id, org_id, user_id, role, private, created) VALUES('m1','o1','u1',2,0,0), ('m2','o1','u2',1,0,0), ('m3','o2','u3',1,0,0), ('m4','o1',NULL,1,0,0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	cols, err := TableColumns(ctx, q)
	if err != nil || !slices.Contains(cols["org_members"], "org_id") || len(cols["users"]) == 0 {
		t.Fatalf("columns = %v, %v", cols["org_members"], err)
	}
	users, err := OrgAccounts(ctx, q, "o1")
	slices.Sort(users)
	if err != nil || !slices.Equal(users, []string{"u1", "u2"}) {
		t.Fatalf("accounts = %v, %v", users, err)
	}
	if users, err := OrgAccounts(ctx, q, "none"); err != nil || len(users) != 0 {
		t.Fatalf("no accounts = %v, %v", users, err)
	}
	got := map[string][]string{}
	if err := OrgExportIDs(ctx, q, "o1", func(set, id string) { got[set] = append(got[set], id) }); err != nil {
		t.Fatal(err)
	}
	slices.Sort(got["member"])
	if !slices.Equal(got["member"], []string{"m1", "m2", "m4"}) || len(got["calendar"]) != 0 {
		t.Fatalf("ids = %v", got)
	}
	var seen []string
	err = EachRowWhereIn(ctx, q, "org_members", "org_id", []any{"o1", "o2"}, func(names []string, vals []any) error {
		i := slices.Index(names, "id")
		seen = append(seen, vals[i].(string))
		return nil
	})
	slices.Sort(seen)
	if err != nil || !slices.Equal(seen, []string{"m1", "m2", "m3", "m4"}) {
		t.Fatalf("rows = %v, %v", seen, err)
	}
	if err := EachRowWhereIn(ctx, q, "org_members", "org_id", nil, func([]string, []any) error { t.Fatal("called"); return nil }); err != nil {
		t.Fatal(err)
	}
	many := make([]any, 1201)
	for i := range many {
		many[i] = "x"
	}
	many[1200] = "o2"
	n := 0
	if err := EachRowWhereIn(ctx, q, "org_members", "org_id", many, func([]string, []any) error { n++; return nil }); err != nil || n != 1 {
		t.Fatalf("batched = %d, %v", n, err)
	}
}

func TestDetachLostBlocks(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	if _, err := q.ExecContext(ctx, `INSERT INTO blocks(id,revision_id,volume_id,kind,idx,enc_signature,signature_email,verifier) VALUES('b1','gone','v',0,3,'','',''), ('b2','','v',0,4,'','','')`); err != nil {
		t.Fatal(err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := DetachLostBlocks(cctx, q); err != nil {
		t.Fatal(err)
	}
	var rev string
	var idx int
	if err := q.QueryRowContext(ctx, `SELECT revision_id, idx FROM blocks WHERE id='b1'`).Scan(&rev, &idx); err != nil || rev != "" || idx >= 0 {
		t.Fatalf("b1 = %q %d %v", rev, idx, err)
	}
	if err := q.QueryRowContext(ctx, `SELECT idx FROM blocks WHERE id='b2'`).Scan(&idx); err != nil || idx != 4 {
		t.Fatalf("b2 = %d %v", idx, err)
	}
}
