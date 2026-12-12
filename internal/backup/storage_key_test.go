package backup

import (
	"database/sql"
	"path/filepath"
	"testing"
)

// Blocks uploaded since migration 20261211210000 are stored under their
// storage key: pruning must keep them, and snapshots made before it (no
// storage_key column) still name their blocks by ID.
func TestReferencedBlocksUseStorageKeys(t *testing.T) {
	for _, withKeys := range []bool{true, false} {
		dir := t.TempDir()
		db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, DBName))
		if err != nil {
			t.Fatal(err)
		}
		schema := `CREATE TABLE blocks(id TEXT PRIMARY KEY, uploaded INTEGER, size INTEGER, hash TEXT)`
		rows := `INSERT INTO blocks VALUES('a',1,1,''),('b',1,1,''),('c',0,1,'')`
		if withKeys {
			schema = `CREATE TABLE blocks(id TEXT PRIMARY KEY, uploaded INTEGER, size INTEGER, hash TEXT, storage_key TEXT NOT NULL DEFAULT '')`
			rows = `INSERT INTO blocks VALUES('a',1,1,'',''),('b',1,1,'','b.k1'),('c',0,1,'','c.k2')`
		}
		if _, err := db.Exec(schema); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(rows); err != nil {
			t.Fatal(err)
		}
		db.Close()
		need := map[string]bool{}
		if err := referencedBlocks(dir, need); err != nil {
			t.Fatal(err)
		}
		want := map[string]bool{"a": true, "b": true}
		if withKeys {
			want = map[string]bool{"a": true, "b.k1": true}
		}
		if len(need) != len(want) || !need["a"] || (withKeys && !need["b.k1"]) || (!withKeys && !need["b"]) {
			t.Fatalf("keys %v: need %v, want %v", withKeys, need, want)
		}
	}
}
