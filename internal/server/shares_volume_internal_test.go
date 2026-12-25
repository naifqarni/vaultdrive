package server

import (
	"fmt"
	"strings"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// queryPlan is SQLite's plan for a query, one step per line.
func queryPlan(t testing.TB, st *store.Store, query string, args ...any) string {
	t.Helper()
	rows, err := st.SystemQ("test").Query(`EXPLAIN QUERY PLAN `+query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var steps []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		steps = append(steps, detail)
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
	st, err := store.OpenURL("", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	plan := queryPlan(t, st, convertibleExternalQuery, "v")
	if !strings.Contains(plan, "USING INDEX shares_volume (volume_id=?)") || strings.Contains(plan, "SCAN s") {
		t.Fatalf("plan reads every share:\n%s", plan)
	}
}

// BenchmarkConvertibleExternal is the query over 5,000 shares in 1,000
// volumes (go test -run '^$' -bench ConvertibleExternal ./internal/server/):
// 580 µs a poll before the index, 27 µs with it, on a 4-core Xeon.
func BenchmarkConvertibleExternal(b *testing.B) {
	st, err := store.OpenURL("", b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close()
	st.DB.SetMaxOpenConns(1) // so the pragma below holds for every statement
	q := st.SystemQ("bench")
	// Volumes and shares alone: no users behind them.
	for _, stmt := range []string{`PRAGMA foreign_keys=OFF`, `DROP TRIGGER volumes_tenant_insert`} {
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
