package backup

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A database-only backup copies no blocks, and restores only onto a block
// store that already holds every block it names: the move from SQLite to
// Postgres on a machine without room for a second copy of the blocks.
func TestDatabaseOnlyBackup(t *testing.T) {
	ctx := context.Background()
	src, _ := openSQLite(t)
	bs := newDir(t)
	putBlock(t, src, bs, "block-a", []byte("ciphertext a"))
	putBlock(t, src, bs, "block-b", []byte("ciphertext b"))
	snap := t.TempDir()
	m, err := Snapshot(ctx, src, bs, snap, Options{DatabaseOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if !m.DatabaseOnly || m.BlockCount != 2 || m.Blocks != "" {
		t.Fatalf("manifest: %+v", m)
	}
	if _, err := os.Stat(filepath.Join(snap, "blocks")); !os.IsNotExist(err) {
		t.Fatalf("a database-only backup has a block directory: %v", err)
	}
	if _, err := Verify(ctx, snap, true); err != nil {
		t.Fatalf("verify: %v", err)
	}

	// Onto the server's own blocks: nothing copied, every row restored.
	target, _ := openSQLite(t)
	rep, err := Restore(ctx, snap, target, bs, RestoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.BlocksCopied != 0 || len(rep.Missing) != 0 || rep.Tables["blocks"] != 2 {
		t.Fatalf("restore: %+v", rep)
	}

	// Onto a store without the blocks: refused, and nothing written.
	empty, _ := openSQLite(t)
	_, err = Restore(ctx, snap, empty, newDir(t), RestoreOptions{})
	if err == nil || !strings.Contains(err.Error(), "database only") {
		t.Fatalf("restore without the blocks: %v", err)
	}
	var n int
	if err := empty.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM blocks`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("rows written by a refused restore: %d %v", n, err)
	}
}
