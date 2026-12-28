package store

import (
	"strings"
	"sync"
	"testing"
)

func TestStmtCacheKeepsAndEvicts(t *testing.T) {
	calls := 0
	c := newStmtCache[string](64*10, nil) // budget 640 bytes; statements up to 10 bytes kept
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
	c := newStmtCache[string](64*3, nil) // 192 bytes, statements up to 3 bytes
	id := func(q string) string { return q }
	for _, q := range []string{"aaa", "bbb"} {
		c.get(q, id)
	}
	c.used, c.budget = 6, 6 // room for exactly two
	c.get("aaa", id)        // aaa is now the most recent
	c.get("ccc", id)        // evicts bbb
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
