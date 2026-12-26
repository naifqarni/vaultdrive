package backup

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/blobstore"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// openPostgres gives the test its own schema in VAULTDRIVE_TEST_POSTGRES, or
// skips it when that is unset (the backends CI job sets it).
func openPostgres(t *testing.T) *store.Store {
	t.Helper()
	dsn := os.Getenv("VAULTDRIVE_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("VAULTDRIVE_TEST_POSTGRES is not set")
	}
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Close() })
	var b [8]byte
	rand.Read(b[:])
	schema := "t_" + hex.EncodeToString(b[:])
	if _, err := admin.Exec(`CREATE SCHEMA ` + schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Exec(`DROP SCHEMA ` + schema + ` CASCADE`) })
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	st, err := store.OpenPostgres(u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func openSQLite(t *testing.T) (*store.Store, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st, dir
}

func newDir(t *testing.T) *blobstore.Dir {
	t.Helper()
	d, err := blobstore.NewDir(filepath.Join(t.TempDir(), "blocks"))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// fillEveryTable puts rows into every table of a SQLite store: each column
// gets a value of its declared type, and every text key the same value, so
// foreign keys between the rows hold. A few rows per table, with NULLs and
// odd text, check that values survive the trip through Postgres unchanged.
func fillEveryTable(t *testing.T, st *store.Store) {
	t.Helper()
	ctx := context.Background()
	// Tables are filled in name order, so parents may come after children:
	// the keys are checked once all rows are in.
	conn, err := st.DB.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys=OFF`); err != nil {
		t.Fatal(err)
	}
	defer conn.ExecContext(ctx, `PRAGMA foreign_keys=ON`)
	tables, err := sqliteTables(conn, ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, tbl := range tables {
		cols, _, err := sqliteColumns(ctx, conn, tbl)
		if err != nil {
			t.Fatal(err)
		}
		for row := range 3 {
			names := make([]string, len(cols))
			vals := make([]any, len(cols))
			for i, c := range cols {
				names[i] = c.name
				vals[i] = sampleValue(c, row)
			}
			q := `INSERT OR IGNORE INTO ` + quote(tbl) + `(` + quotedList(names) + `) VALUES(` + placeholderList(len(names)) + `)`
			if _, err := conn.ExecContext(ctx, q, vals...); err != nil {
				// A CHECK constraint the generic values do not meet: keep the
				// rows that did go in.
				t.Logf("table %s row %d: %v", tbl, row, err)
			}
		}
	}
	rows, err := conn.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var table, parent string
		var rowid sql.NullInt64
		var fk int
		rows.Scan(&table, &rowid, &parent, &fk)
		t.Fatalf("sample rows break a foreign key: %s row %d -> %s", table, rowid.Int64, parent)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}

// sampleValue is row's value for column c. Row 0 is the one every key
// points at; the others differ in their key columns.
func sampleValue(c column, row int) any {
	typ := strings.ToUpper(c.typ)
	keyLike := c.pk > 0 || strings.HasSuffix(c.name, "_id") || c.name == "id"
	switch {
	case strings.Contains(typ, "INT"):
		if keyLike {
			return int64(row + 1)
		}
		return int64(1700000000 + row)
	case strings.Contains(typ, "BLOB"):
		return []byte{0, 1, 2, 255, byte(row)}
	case strings.Contains(typ, "REAL"):
		return 1.5
	}
	if keyLike {
		if row == 0 {
			return "k"
		}
		return fmt.Sprintf("k%d", row)
	}
	switch row {
	case 1:
		if !c.notNull {
			return nil
		}
		return "w"
	case 2:
		return "Ünïcode ‘quotes’ \"double\" ?, $1 and a\nnewline"
	}
	return "v"
}

// dump reads every table of a SQLite database, rows in rowid order.
func dump(t *testing.T, path string) map[string][][]any {
	t.Helper()
	db, err := openSnapshotDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	tables, err := sqliteTables(db, ctx)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][][]any{}
	for _, tbl := range tables {
		rows, err := db.Query(`SELECT rowid, * FROM ` + quote(tbl) + ` ORDER BY rowid`)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			out[tbl] = append(out[tbl], vals)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
	}
	return out
}

// TestRoundTripEveryTable backs up a database with rows in every table,
// restores it onto SQLite (and Postgres, when one is configured), backs the
// restored database up again and checks that every row came back
// unchanged.
func TestRoundTripEveryTable(t *testing.T) {
	ctx := context.Background()
	src, _ := openSQLite(t)
	fillEveryTable(t, src)
	snap := t.TempDir()
	m, err := Snapshot(ctx, src, newDir(t), snap, Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := dump(t, filepath.Join(snap, DBName))
	if len(want) < 50 {
		t.Fatalf("only %d tables have rows", len(want))
	}
	if m.Tables["users"] == 0 {
		t.Fatal("no users in the manifest")
	}

	for _, target := range []struct {
		name string
		open func(t *testing.T) *store.Store
	}{
		{"sqlite", func(t *testing.T) *store.Store { st, _ := openSQLite(t); return st }},
		{"postgres", openPostgres},
	} {
		t.Run(target.name, func(t *testing.T) {
			dst := target.open(t)
			if _, err := Restore(ctx, snap, dst, newDir(t), RestoreOptions{}); err != nil {
				t.Fatal(err)
			}
			again := t.TempDir()
			if _, err := Snapshot(ctx, dst, newDir(t), again, Options{}); err != nil {
				t.Fatal(err)
			}
			got := dump(t, filepath.Join(again, DBName))
			for tbl, rows := range want {
				if !reflect.DeepEqual(got[tbl], rows) {
					t.Errorf("table %s after the round trip:\n got %v\nwant %v", tbl, got[tbl], rows)
				}
			}
		})
	}
}

// putBlock stores a block in bs and adds its row, as an upload does.
func putBlock(t *testing.T, st *store.Store, bs blobstore.Store, id string, data []byte) {
	t.Helper()
	if err := bs.Put(context.Background(), id, strings.NewReader(string(data)), int64(len(data))); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if _, err := st.SystemQ("test").Exec(`INSERT INTO blocks(id, revision_id, volume_id, kind, idx, hash, size, uploaded) VALUES(?, ?, 'v', 0, 1, ?, ?, 1)`,
		id, "rev-"+id, base64.StdEncoding.EncodeToString(sum[:]), len(data)); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotVerifyAndRestoreBlocks(t *testing.T) {
	ctx := context.Background()
	src, _ := openSQLite(t)
	bs := newDir(t)
	putBlock(t, src, bs, "block-a", []byte("ciphertext a"))
	putBlock(t, src, bs, "block-b", []byte("ciphertext b"))
	// A row whose block is gone (deleted after the database was read) is
	// recorded in the manifest, not an error.
	if _, err := src.SystemQ("test").Exec(`INSERT INTO blocks(id, revision_id, volume_id, kind, idx, size, uploaded) VALUES('gone', 'r', 'v', 0, 1, 5, 1)`); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(t.TempDir(), "vaultdrive.env")
	os.WriteFile(cfg, []byte("VAULTDRIVE_ADMIN_TOKEN=secret\nexport VAULTDRIVE_SECRETS_KEY = c2VjcmV0c2tleQ==\n"), 0o600)
	snap := t.TempDir()
	m, err := Snapshot(ctx, src, bs, snap, Options{ConfigFile: cfg})
	if err != nil {
		t.Fatal(err)
	}
	if m.BlockCount != 3 || m.Missing != 1 || m.MissingIDs[0] != "gone" || m.Config != ConfigName {
		t.Fatalf("manifest: %+v", m)
	}
	if info, err := os.Stat(filepath.Join(snap, ConfigName)); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("config copy: %v %v", info, err)
	}
	// The secrets key never goes into a backup (store/secrets.go).
	if b, _ := os.ReadFile(filepath.Join(snap, ConfigName)); !strings.Contains(string(b), "VAULTDRIVE_ADMIN_TOKEN=secret") || strings.Contains(string(b), "c2VjcmV0c2tleQ") {
		t.Fatalf("config copy:\n%s", b)
	}
	rep, err := Verify(ctx, snap, true)
	if err != nil || len(rep.Missing) != 1 {
		t.Fatalf("verify: %+v %v", rep, err)
	}

	// A second run copies nothing new.
	if _, err := Snapshot(ctx, src, bs, snap, Options{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(snap, ConfigName)); !os.IsNotExist(err) {
		t.Fatal("config copy left from the run before")
	}

	dst, _ := openSQLite(t)
	dbs := newDir(t)
	rep, err = Restore(ctx, snap, dst, dbs, RestoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.BlocksCopied != 2 || len(rep.Missing) != 1 {
		t.Fatalf("restore: %+v", rep)
	}
	obj, err := dbs.Open(ctx, "block-a")
	if err != nil {
		t.Fatal(err)
	}
	obj.Close()

	// Damage is found: a changed block fails the deep check, a block that
	// disappeared from the backup stops a restore, a changed database stops
	// both.
	bdir, _ := blobstore.NewDir(m.BlocksDir(snap))
	os.WriteFile(bdir.Path("block-a"), []byte("ciphertext A"), 0o600)
	if _, err := Verify(ctx, snap, false); err != nil {
		t.Fatalf("same-size change failed the quick check: %v", err)
	}
	if rep, err := Verify(ctx, snap, true); err == nil || len(rep.Corrupt) != 1 {
		t.Fatalf("deep verify of a changed block: %+v %v", rep, err)
	}
	os.Remove(bdir.Path("block-b"))
	other, _ := openSQLite(t)
	if _, err := Restore(ctx, snap, other, newDir(t), RestoreOptions{}); err == nil || !strings.Contains(err.Error(), "allow-missing") {
		t.Fatalf("restore without a block: %v", err)
	}
	if _, err := Restore(ctx, snap, other, newDir(t), RestoreOptions{AllowMissing: true}); err != nil {
		t.Fatalf("restore with -allow-missing: %v", err)
	}
	f, _ := os.OpenFile(filepath.Join(snap, DBName), os.O_WRONLY|os.O_APPEND, 0)
	f.Write([]byte("x"))
	f.Close()
	if _, err := Verify(ctx, snap, false); err == nil || !strings.Contains(err.Error(), "manifest") {
		t.Fatalf("verify of a changed database: %v", err)
	}
	if _, err := Restore(ctx, snap, other, newDir(t), RestoreOptions{Replace: true}); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Fatalf("restore of a changed database: %v", err)
	}
}

func TestBackupSetRetention(t *testing.T) {
	ctx := context.Background()
	src, _ := openSQLite(t)
	bs := newDir(t)
	set := t.TempDir()
	putBlock(t, src, bs, "kept", []byte("kept"))
	putBlock(t, src, bs, "dropped", []byte("dropped"))
	first, _, err := RunSet(ctx, src, bs, SetConfig{Dir: set, Keep: 1, KeepWeekly: -1})
	if err != nil {
		t.Fatal(err)
	}
	// The file is deleted; once the only snapshot that had it is pruned, its
	// block leaves the set too.
	src.SystemQ("test").Exec(`DELETE FROM blocks WHERE id='dropped'`)
	bs.Delete(ctx, "dropped")
	time.Sleep(1100 * time.Millisecond) // snapshot names have one-second resolution
	second, _, err := RunSet(ctx, src, bs, SetConfig{Dir: set, Keep: 1, KeepWeekly: -1})
	if err != nil {
		t.Fatal(err)
	}
	snaps, _ := Snapshots(set)
	if len(snaps) != 1 || filepath.Join(set, "snapshots", snaps[0]) != second {
		t.Fatalf("snapshots after pruning: %v", snaps)
	}
	if _, err := os.Stat(first); !os.IsNotExist(err) {
		t.Fatal("the older snapshot was kept")
	}
	pool, _ := blobstore.NewDir(filepath.Join(set, "blocks"))
	if _, err := os.Stat(pool.Path("dropped")); !os.IsNotExist(err) {
		t.Fatal("a block no snapshot needs was kept")
	}
	if _, err := os.Stat(pool.Path("kept")); err != nil {
		t.Fatal("a block the snapshot needs was deleted")
	}
	if latest, _ := os.ReadFile(filepath.Join(set, "LATEST")); strings.TrimSpace(string(latest)) != snaps[0] {
		t.Fatalf("LATEST = %q", latest)
	}
	if Latest(set).IsZero() {
		t.Fatal("Latest found no snapshot")
	}
	if _, err := Verify(ctx, second, true); err != nil {
		t.Fatal(err)
	}

	// A held lock stops a second run.
	os.WriteFile(filepath.Join(set, ".lock"), []byte("1"), 0o600)
	if _, _, err := RunSet(ctx, src, bs, SetConfig{Dir: set}); err == nil {
		t.Fatal("ran while another run held the lock")
	}
	time.Sleep(1100 * time.Millisecond)
	old := time.Now().Add(-25 * time.Hour)
	os.Chtimes(filepath.Join(set, ".lock"), old, old)
	if _, _, err := RunSet(ctx, src, bs, SetConfig{Dir: set}); err != nil {
		t.Fatalf("a stale lock was not taken over: %v", err)
	}
}

func TestKeepSnapshots(t *testing.T) {
	// One snapshot a day from 2026-11-01 (a Sunday) to 2026-12-10.
	var names []string
	for d := time.Date(2026, 12, 10, 3, 0, 0, 0, time.UTC); !d.Before(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)); d = d.AddDate(0, 0, -1) {
		names = append(names, d.Format(snapshotLayout))
	}
	kept := keepSnapshots(names, 7, 4)
	if len(kept) != 11 {
		t.Fatalf("kept %d snapshots: %v", len(kept), kept)
	}
	for _, n := range names[:7] {
		if !kept[n] {
			t.Fatalf("recent snapshot %s dropped", n)
		}
	}
	// The weekly ones are the newest of each earlier week: Sundays, the last
	// day of an ISO week.
	for _, n := range []string{"20261129T030000Z", "20261122T030000Z", "20261115T030000Z", "20261108T030000Z"} {
		if !kept[n] {
			t.Fatalf("weekly snapshot %s dropped: %v", n, kept)
		}
	}
	if k := keepSnapshots(names, 2, 0); len(k) != 2 {
		t.Fatalf("no weekly: %v", k)
	}
}

func TestResolve(t *testing.T) {
	if _, err := Resolve(t.TempDir()); err == nil {
		t.Fatal("an empty directory resolved")
	}
	set := t.TempDir()
	os.MkdirAll(filepath.Join(set, "snapshots", "20261210T030000Z"), 0o700)
	os.MkdirAll(filepath.Join(set, "snapshots", "20261211T030000Z"), 0o700) // unfinished: no manifest
	os.WriteFile(filepath.Join(set, "snapshots", "20261210T030000Z", ManifestName), []byte(`{"format":1}`), 0o600)
	got, err := Resolve(set)
	if err != nil || filepath.Base(got) != "20261210T030000Z" {
		t.Fatalf("resolve: %q %v", got, err)
	}
	os.WriteFile(filepath.Join(set, "snapshots", "20261210T030000Z", ManifestName), []byte(`{"format":99}`), 0o600)
	if _, err := ReadManifest(got); err == nil || !strings.Contains(err.Error(), "newer") {
		t.Fatalf("future format: %v", err)
	}
}

func TestRestoreRefusesNewerSchema(t *testing.T) {
	ctx := context.Background()
	src, _ := openSQLite(t)
	snap := t.TempDir()
	if _, err := Snapshot(ctx, src, newDir(t), snap, Options{}); err != nil {
		t.Fatal(err)
	}
	// Pretend a newer vaultdrive took it.
	db, err := sql.Open("sqlite", "file:"+filepath.Join(snap, DBName))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO schema_migrations(version, name, applied) VALUES(99991231000000, 'future', 0)`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	m, _ := ReadManifest(snap)
	m.DBSHA256, _ = fileSHA256(filepath.Join(snap, DBName))
	writeJSON(filepath.Join(snap, ManifestName), m)
	dst, _ := openSQLite(t)
	if _, err := Restore(ctx, snap, dst, newDir(t), RestoreOptions{}); err == nil || !strings.Contains(err.Error(), "does not know") {
		t.Fatalf("restore of a newer schema: %v", err)
	}
}

// The snapshot's database holds every server-side secret (TOTP secrets,
// identity provider client secrets, the session and storage URL keys):
// it must be readable by its owner only, even in a directory that already
// existed with looser permissions.
func TestSnapshotDatabaseIsPrivate(t *testing.T) {
	st, _ := openSQLite(t)
	dir := filepath.Join(t.TempDir(), "out")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Snapshot(context.Background(), st, newDir(t), dir, Options{}); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(dir, DBName))
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); perm&0o077 != 0 {
		t.Fatalf("snapshot database mode %o, want no access for group or others", perm)
	}
}

// A block's storage key names a file in the block directory. A backup's
// database is not trusted to keep it to one: a key with a path in it would
// make restore read and write files outside the block directories.
func TestListBlocksRefusesPathKeys(t *testing.T) {
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "x.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE blocks(id TEXT, storage_key TEXT, size INTEGER, hash TEXT, uploaded INTEGER)`); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"../../../tmp/evil", "a/b", `a\b`, ".."} {
		if _, err := db.Exec(`DELETE FROM blocks`); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO blocks VALUES('blk', ?, 1, '', 1)`, key); err != nil {
			t.Fatal(err)
		}
		if _, err := listBlocks(db); err == nil {
			t.Fatalf("listBlocks accepted the storage key %q", key)
		}
	}
	if _, err := db.Exec(`UPDATE blocks SET storage_key='blk.0123abcd'`); err != nil {
		t.Fatal(err)
	}
	if bs, err := listBlocks(db); err != nil || len(bs) != 1 {
		t.Fatalf("listBlocks: %v %v", bs, err)
	}
}
