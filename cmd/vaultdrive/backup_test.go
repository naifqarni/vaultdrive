package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/store"
)

func TestBackupCopiesDatabaseAndBlocks(t *testing.T) {
	data, out := t.TempDir(), filepath.Join(t.TempDir(), "backup")
	st, err := openStore(data, "")
	if err != nil {
		t.Fatal(err)
	}
	id, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.com", Password: []byte("password1"), MaxSpace: 1 << 30})
	if err != nil {
		t.Fatal(err)
	}
	// Keep the source open, as a running server would.
	defer st.Close()
	block := filepath.Join(data, "blocks", "ab", "block1")
	os.MkdirAll(filepath.Dir(block), 0o700)
	os.WriteFile(block, []byte("ciphertext"), 0o600)

	if err := backup([]string{"-data", data, "-out", out}); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(out, "blocks", "ab", "block1")); err != nil || string(b) != "ciphertext" {
		t.Fatalf("block copy = %q, %v", b, err)
	}
	copyStore, err := store.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	var n int
	err = copyStore.DB.QueryRow("SELECT count(*) FROM users WHERE id = ?", id).Scan(&n)
	copyStore.Close()
	if err != nil || n != 1 {
		t.Fatalf("user in backup: n=%d err=%v", n, err)
	}

	// A second run into the same directory replaces the database and keeps
	// the blocks that are already there.
	if err := backup([]string{"-data", data, "-out", out}); err != nil {
		t.Fatal(err)
	}
}
