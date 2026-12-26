package server

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/store"
	"github.com/naifqarni/vaultdrive/internal/store/pgtest"
)

// queryPlan is Postgres's plan for a query, with sequential scans priced
// out, so a query that has no index to use still shows "Seq Scan".
func queryPlan(t testing.TB, st *store.Store, query string, args ...any) string {
	t.Helper()
	tx, err := st.DB.BeginTx(store.System(context.Background(), "test: query plan"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`SET LOCAL enable_seqscan = off`); err != nil {
		t.Fatal(err)
	}
	rows, err := tx.Query(`EXPLAIN `+query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var steps []string
	for rows.Next() {
		var step string
		if err := rows.Scan(&step); err != nil {
			t.Fatal(err)
		}
		steps = append(steps, step)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(steps, "\n")
}

// Every volume event poll runs convertibleExternalQuery. It must find the
// volume's shares by index: it used to read every share on the server
// (docs/performance.md, "A first customer's organization").
func TestVolumePollFindsSharesByIndex(t *testing.T) {
	st := pgtest.Open(t)
	plan := queryPlan(t, st, convertibleExternalQuery, "v")
	if !strings.Contains(plan, "shares_volume") || strings.Contains(plan, "Seq Scan on shares") {
		t.Fatalf("plan reads every share:\n%s", plan)
	}
}

// BenchmarkConvertibleExternal is the query over 5,000 shares in 1,000
// volumes (go test -run '^$' -bench ConvertibleExternal ./internal/server/):
// 580 µs a poll before the index, 27 µs with it, on a 4-core Xeon.
func BenchmarkConvertibleExternal(b *testing.B) {
	st := pgtest.Open(b)
	st.DB.SetMaxOpenConns(1) // so the setting below holds for every statement
	q := st.SystemQ("bench")
	// Volumes and shares alone: no users behind them, so no foreign key
	// checks or triggers (the test database's owner is a superuser).
	for _, stmt := range []string{`SET session_replication_role = replica`} {
		if _, err := q.Exec(stmt); err != nil {
			b.Fatal(err)
		}
	}
	for i := range 5000 {
		v := fmt.Sprintf("vol-%04d", i%1000)
		if i < 1000 {
			if _, err := q.Exec(`INSERT INTO volumes(id,user_id,state,share_id,created,modified,tenant_id) VALUES(?,?,1,'',0,0,'t')`, v, "user-"+v); err != nil {
				b.Fatal(err)
			}
		}
		if _, err := q.Exec(`INSERT INTO shares(id,volume_id,type,link_id,creator,address_id,address_key_id,key,passphrase,passphrase_sig,created)
			VALUES(?,?,2,?,'c','a','k','k','p','s',0)`, fmt.Sprintf("share-%05d", i), v, fmt.Sprintf("link-%05d", i)); err != nil {
			b.Fatal(err)
		}
	}
	b.ResetTimer()
	for b.Loop() {
		rows, err := q.Query(convertibleExternalQuery, "vol-0500")
		if err != nil {
			b.Fatal(err)
		}
		for rows.Next() {
		}
		if err := rows.Err(); err != nil {
			b.Fatal(err)
		}
		rows.Close()
	}
}
