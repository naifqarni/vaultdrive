package store

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// testURL makes a fresh schema on VAULTDRIVE_TEST_POSTGRES for this test
// and returns a URL for it. (Package pgtest does the same with a template
// database, but it imports this package.)
func testURL(t testing.TB) string {
	t.Helper()
	dsn := os.Getenv("VAULTDRIVE_TEST_POSTGRES")
	if dsn == "" {
		t.Fatal("VAULTDRIVE_TEST_POSTGRES is not set: the tests need a Postgres server")
	}
	admin, err := OpenPostgres(dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("store_test_%d", time.Now().UnixNano())
	if _, err := admin.SystemQ("test").Exec(`CREATE SCHEMA ` + schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		admin.SystemQ("test").Exec(`DROP SCHEMA ` + schema + ` CASCADE`)
		admin.Close()
	})
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	return dsn + sep + "search_path=" + schema
}

// openTest opens a fresh store for this test, closed when it ends.
func openTest(t testing.TB) *Store {
	t.Helper()
	st, err := OpenPostgres(testURL(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}
