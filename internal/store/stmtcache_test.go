package store

import (
	"strings"
	"sync"
	"testing"
)

func TestStmtCacheKeepsAndEvicts(t *testing.T) {
	calls := 0
	c := newStmtCache[string](64*10, nil) // statements up to 10 bytes kept
	upper := func(q string) string { calls++; return strings.ToUpper(q) }
	if got := c.get("select 1", upper); got != "SELECT 1" {
		t.Fatalf("got %q", got)
	}
	if got := c.get("select 1", upper); got != "SELECT 1" || calls != 1 {
		t.Fatalf("got %q after %d computes, want one compute", got, calls)
	}
	// Too long to keep: computed every time, never stored.
	long := strings.Repeat("x", 11)
	c.get(long, upper)
	c.get(long, upper)
	if calls != 3 {
		t.Fatalf("long statement computed %d times in all, want 3", calls)
	}
	if n, _ := c.stats(); n != 1 {
		t.Fatalf("%d statements kept, want 1", n)
	}
}

func TestStmtCacheLeastRecentlyUsedGoesFirst(t *testing.T) {
	c := newStmtCache[string](2*(entryOverhead+3), nil) // room for two 3-byte statements
	id := func(q string) string { return q }
	for _, q := range []string{"aaa", "bbb"} {
		c.get(q, id)
	}
	c.get("aaa", id) // aaa is now the most recent
	c.get("ccc", id) // evicts bbb
	if _, ok := c.entries["bbb"]; ok {
		t.Error("bbb kept, want it evicted as least recently used")
	}
	for _, q := range []string{"aaa", "ccc"} {
		if _, ok := c.entries[q]; !ok {
			t.Errorf("%s evicted", q)
		}
	}
}

// A list built to the length of a request's values is a new statement for
// every length. Stepping through lengths must not grow the caches past
// their budget.
func TestStmtCachesStayBounded(t *testing.T) {
	base := `SELECT id FROM links WHERE volume_id=? AND id IN (`
	for n := 1; n <= 2000; n += 2 {
		q := base + strings.TrimSuffix(strings.Repeat("?,", n), ",") + `)`
		pgQuery(q)
		scopedTablesOf(q)
	}
	for name, used := range map[string]func() (int, int){"pgCache": pgCache.stats, "tablesCache": tablesCache.stats} {
		if _, b := used(); b > 4<<20 {
			t.Errorf("%s holds %d bytes, over its 4 MiB budget", name, b)
		}
	}
	if n, _ := pgCache.stats(); n >= 1000 {
		t.Errorf("pgCache kept all %d list lengths, want the oldest dropped", n)
	}
	// The translation is still right for a list too long to keep.
	q := base + strings.TrimSuffix(strings.Repeat("?,", 40000), ",") + `)`
	if got := pgQuery(q); !strings.HasSuffix(got, ",$40000,$40001)") {
		t.Errorf("long list translated to ...%s", got[len(got)-30:])
	}
}

func TestStmtCacheConcurrent(t *testing.T) {
	c := newStmtCache(1<<12, func(v string) int { return len(v) })
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 2000 {
				q := strings.Repeat("?", (g*i)%50+1)
				if got := c.get(q, placeholders); got != placeholders(q) {
					t.Errorf("get(%q) = %q", q, got)
					return
				}
			}
		}()
	}
	wg.Wait()
	if _, b := c.stats(); b > 1<<12 {
		t.Errorf("%d bytes kept, over the budget", b)
	}
}

func TestScopedTablesOfShapes(t *testing.T) {
	for q, want := range map[string]string{
		`SELECT COUNT(*) FROM legal_holds h, volumes v WHERE v.id=?`:                   "volumes",
		`SELECT 1 FROM users u, links, shares AS s WHERE u.id=s.id`:                    "links,shares",
		`DELETE FROM office_log l USING office_rooms r WHERE l.room=r.id`:              "office_log,office_rooms",
		`DELETE FROM users USING (SELECT 1) x, links`:                                  "links",
		`SELECT * FROM users u, (SELECT 1) x, links`:                                   "links",
		`SELECT * FROM generate_series(1,2) g, links`:                                  "links",
		`SELECT * FROM users a JOIN shares b ON true, links`:                           "shares,links",
		`SELECT * FROM (links) JOIN (members m JOIN shares s ON true) ON true`:         "links,members,shares",
		`SELECT * FROM/**/links`:                                                       "links",
		"SELECT * FROM -- c\nlinks":                                                    "links",
		`SELECT * FROM users "u", links`:                                               "links",
		`SELECT * FROM public.links`:                                                   "links",
		`SELECT * FROM vaultdrive.public."Links"`:                                      "links",
		`SELECT * FROM U&"links"`:                                                      "links",
		`SELECT * FROM users$x, links`:                                                 "links",
		`TRUNCATE users, links`:                                                        "links",
		`TABLE volumes`:                                                                "volumes",
		`COPY blocks TO STDOUT`:                                                        "blocks",
		`LOCK TABLE revisions`:                                                         "revisions",
		`WITH x AS (SELECT * FROM links) SELECT * FROM x`:                              "links",
		`SELECT * FROM users WHERE name=? ORDER BY name`:                               "",
		`SELECT photo_tags_count FROM users`:                                           "",
		`INSERT INTO favorites(a) VALUES(?) ON CONFLICT(a) DO UPDATE SET a=excluded.a`: "favorites",
	} {
		if got := strings.Join(findScopedTables(q), ","); got != want {
			t.Errorf("findScopedTables(%q) = %q, want %q", q, got, want)
		}
	}
}
