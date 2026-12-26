package main

import (
	"os"
	"strings"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/store"
)

func TestMigrateCommand(t *testing.T) {
	data, db := t.TempDir(), testPostgresURL(t)
	st, err := openStore(data, db)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	out := captureStdout(t, func() {
		if err := migrate([]string{"-data", data, "-db", db}); err != nil {
			t.Fatal(err)
		}
	})
	all, _ := store.Migrations()
	if !strings.Contains(out, "schema version") || strings.Contains(out, "pending") {
		t.Fatalf("migrate output %q (%d migrations)", out, len(all))
	}
	if err := migrate([]string{"-data", data, "-db", db, "-apply"}); err != nil {
		t.Fatal(err)
	}
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stdout
	os.Stdout = w
	fn()
	os.Stdout = orig
	w.Close()
	b := make([]byte, 4096)
	n, _ := r.Read(b)
	return string(b[:n])
}
