package store

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPgQuery(t *testing.T) {
	for _, c := range [][2]string{
		{`SELECT a FROM t WHERE x=? AND y=?`, `SELECT a FROM t WHERE x=$1 AND y=$2`},
		{`SELECT a FROM t WHERE x=?1 OR y=?1 LIMIT ?2`, `SELECT a FROM t WHERE x=$1 OR y=$1 LIMIT $2`},
		{`SELECT '?', "a?" FROM t -- what?
WHERE x=?`, `SELECT '?', "a?" FROM t -- what?
WHERE x=$1`},
		{`INSERT OR IGNORE INTO t(a) VALUES(?)`, `INSERT INTO t(a) VALUES($1) ON CONFLICT DO NOTHING`},
		{`UPDATE t SET a=MAX(t.a, excluded.a), b=MIN(b,c), n=(SELECT MAX(x) FROM u)`, `UPDATE t SET a=GREATEST(t.a, excluded.a), b=LEAST(b,c), n=(SELECT MAX(x) FROM u)`},
		{`SELECT 1 FROM r WHERE MAX(r.created, COALESCE(a.at, 0)) < ? AND max (x) > MIN(MAX(1,2), (3))`,
			`SELECT 1 FROM r WHERE GREATEST(r.created, COALESCE(a.at, 0)) < $1 AND max (x) > LEAST(GREATEST(1,2), (3))`},
		{`SELECT MAX(',') , xmax(a,b)`, `SELECT MAX(',') , xmax(a,b)`},
		{`SELECT 1 WHERE lower(a) LIKE ? ESCAPE '\' OR b NOT like ?`, `SELECT 1 WHERE lower(a) COLLATE "C" ILIKE $1 ESCAPE '\' OR b COLLATE "C" NOT ILIKE $2`},
		{`SELECT 1`, `SELECT 1`},
	} {
		if got := pgQuery(c[0]); got != c[1] {
			t.Errorf("pgQuery(%q)\n got %q\nwant %q", c[0], got, c[1])
		}
	}
	for q, want := range map[string]string{
		`INSERT OR REPLACE INTO meta(k, v) VALUES(?,?)`:              `INSERT INTO meta(k, v) VALUES($1,$2) ON CONFLICT(k) DO UPDATE SET v=excluded.v`,
		`INSERT OR REPLACE INTO photo_tags(link_id,tag) VALUES(?,?)`: `INSERT INTO photo_tags(link_id,tag) VALUES($1,$2) ON CONFLICT(link_id, tag) DO NOTHING`,
	} {
		if got := pgQuery(q); got != want {
			t.Errorf("pgQuery(%q)\n got %q\nwant %q", q, got, want)
		}
	}
	for _, q := range []string{`INSERT OR REPLACE INTO meta VALUES(?,?)`, `INSERT OR REPLACE INTO nosuch(a) VALUES(?)`} {
		if got := pgQuery(q); !strings.Contains(got, "::int") {
			t.Errorf("%q translated to %q", q, got)
		}
	}
}

func TestOpenURL(t *testing.T) {
	if _, err := OpenURL("", t.TempDir()); err == nil || !strings.Contains(err.Error(), "VAULTDRIVE_DB") {
		t.Fatalf("no database: %v", err)
	}
	if _, err := OpenURL("mysql://x", t.TempDir()); err == nil {
		t.Fatal("unknown database accepted")
	}
	if _, err := OpenURL("postgres://user@127.0.0.1:1/none?connect_timeout=1", ""); err == nil {
		t.Fatal("unreachable Postgres accepted")
	}
}

// TestPostgresReopen opens the schema twice in the database named by
// VAULTDRIVE_TEST_POSTGRES: a restart must find everything in place.
func TestPostgresReopen(t *testing.T) {
	dsn := os.Getenv("VAULTDRIVE_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("VAULTDRIVE_TEST_POSTGRES is not set")
	}
	st, err := OpenPostgres(dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SystemQ("test: make a schema").Exec(`CREATE SCHEMA IF NOT EXISTS reopen_test`); err != nil {
		t.Fatal(err)
	}
	st.Close()
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	scoped := dsn + sep + "search_path=reopen_test"
	defer func() {
		if st, err := OpenPostgres(dsn); err == nil {
			st.SystemQ("test: drop the schema").Exec(`DROP SCHEMA reopen_test CASCADE`)
			st.Close()
		}
	}()
	keys := testKeys(t, newKey(t))
	for i := 0; i < 2; i++ {
		st, err := OpenPostgres(scoped)
		if err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
		all, err := Migrations()
		if err != nil {
			t.Fatal(err)
		}
		if v, err := st.Version(); err != nil || v != all[len(all)-1].Version {
			t.Fatalf("schema version %d of %d: %v", v, len(all), err)
		}
		if p, err := st.Pending(); err != nil || len(p) != 0 {
			t.Fatalf("pending after open: %v %v", p, err)
		}
		st.SetSecretsKeys(keys)
		a, err := st.Secret("x")
		if err != nil {
			t.Fatal(err)
		}
		b, err := st.Secret("x")
		if err != nil || string(a) != string(b) {
			t.Fatal("secret changed", err)
		}
		var n int
		if err := st.DB.QueryRow(`SELECT COUNT(*) FROM users WHERE name=? AND 1=?`, "X", true).Scan(&n); err != nil {
			t.Fatal(err)
		}
		var x, y int
		var z bool
		if err := st.DB.QueryRow(`SELECT 1=1, 1=2, 2>1`).Scan(&x, &y, &z); err != nil || x != 1 || y != 0 || !z {
			t.Fatalf("boolean columns: %d %d %v %v", x, y, z, err)
		}
		st.Close()
	}
}

// Transactions that lock different keys run at the same time; transactions
// that lock the same key run one after the other.
func TestPostgresTransactionLocks(t *testing.T) {
	dsn := os.Getenv("VAULTDRIVE_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("VAULTDRIVE_TEST_POSTGRES is not set")
	}
	st, err := OpenPostgres(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	// Two transactions, each holding its lock until the other has started:
	// with different keys both finish; with the same key the second waits.
	run := func(k1, k2 string) (overlapped bool) {
		started := make(chan struct{}, 2)
		release := make(chan struct{})
		var wg sync.WaitGroup
		var inside atomic.Int32
		var maxInside atomic.Int32
		for _, k := range []string{k1, k2} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				err := st.TxContext(WithLocks(context.Background(), k), func(tx *sql.Tx) error {
					n := inside.Add(1)
					for {
						m := maxInside.Load()
						if n <= m || maxInside.CompareAndSwap(m, n) {
							break
						}
					}
					started <- struct{}{}
					select {
					case <-release:
					case <-time.After(300 * time.Millisecond):
					}
					inside.Add(-1)
					return nil
				})
				if err != nil {
					t.Error(err)
				}
			}()
		}
		<-started
		select {
		case <-started:
		case <-time.After(200 * time.Millisecond):
		}
		close(release)
		wg.Wait()
		return maxInside.Load() == 2
	}
	if !run("volume:a", "volume:b") {
		t.Error("transactions on different volumes did not run at the same time")
	}
	if run("volume:a", "volume:a") {
		t.Error("transactions on the same volume ran at the same time")
	}
}
