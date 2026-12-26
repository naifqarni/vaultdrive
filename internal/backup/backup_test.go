package backup

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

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
	st.SetSecretsKeys(testKeys)
	return st
}

// testKeys is the secrets key the test stores sign their backups with.
var testKeys = func() *store.SecretsKeys {
	k, err := store.ParseSecretsKeys(base64.StdEncoding.EncodeToString(make([]byte, 32)), "test")
	if err != nil {
		panic(err)
	}
	return k
}()

// resign writes an edited manifest with a valid signature, as someone with
// the secrets key could.
func resign(t *testing.T, dir string, m *Manifest) {
	t.Helper()
	b, err := m.signedBytes()
	if err != nil {
		t.Fatal(err)
	}
	if m.Signature, err = testKeys.Sign(signPurpose, b); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(filepath.Join(dir, ManifestName), m); err != nil {
		t.Fatal(err)
	}
}

func newDir(t *testing.T) *blobstore.Dir {
	t.Helper()
	d, err := blobstore.NewDir(filepath.Join(t.TempDir(), "blocks"))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

type sampleColumn struct {
	name, typ string
	notNull   bool
	key       bool
}

// fillEveryTable puts rows into every table: each column gets a value of
// its type, and every text key the same value, so foreign keys between the
// rows hold. A few rows per table, with NULLs and odd text, check that
// values survive the trip unchanged.
func fillEveryTable(t *testing.T, st *store.Store) {
	t.Helper()
	ctx := store.System(context.Background(), "test")
	err := st.PostgresTx(ctx, pgx.TxOptions{}, func(tx pgx.Tx) error {
		tables, err := schemaTables(ctx, tx)
		if err != nil {
			return err
		}
		// Tables are filled in name order, so parents may come after
		// children: the keys are checked once all rows are in.
		fks, err := dropForeignKeys(ctx, tx)
		if err != nil {
			return err
		}
		for _, tbl := range tables {
			rows, err := tx.Query(ctx, `SELECT c.column_name, c.data_type, c.is_nullable = 'NO',
				EXISTS(SELECT 1 FROM information_schema.key_column_usage k JOIN information_schema.table_constraints tc
					ON tc.constraint_name = k.constraint_name AND tc.table_schema = k.table_schema
					WHERE k.table_schema = c.table_schema AND k.table_name = c.table_name AND k.column_name = c.column_name
					AND tc.constraint_type = 'PRIMARY KEY')
				FROM information_schema.columns c
				WHERE c.table_schema = current_schema() AND c.table_name = $1 AND c.is_identity = 'NO' AND c.is_generated = 'NEVER'
				ORDER BY c.ordinal_position`, tbl.name)
			if err != nil {
				return err
			}
			cols, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (sampleColumn, error) {
				var c sampleColumn
				err := r.Scan(&c.name, &c.typ, &c.notNull, &c.key)
				return c, err
			})
			if err != nil {
				return err
			}
			for row := range 3 {
				names := make([]string, len(cols))
				vals := make([]any, len(cols))
				marks := make([]string, len(cols))
				for i, c := range cols {
					names[i], vals[i], marks[i] = c.name, sampleValue(c, row), fmt.Sprintf("$%d", i+1)
				}
				if _, err := tx.Exec(ctx, `SAVEPOINT r`); err != nil {
					return err
				}
				q := `INSERT INTO ` + quote(tbl.name) + `(` + quotedList(names) + `) VALUES(` + strings.Join(marks, ",") + `) ON CONFLICT DO NOTHING`
				if _, err := tx.Exec(ctx, q, vals...); err != nil {
					// A CHECK constraint the generic values do not meet: keep
					// the rows that did go in.
					t.Logf("table %s row %d: %v", tbl.name, row, err)
					if _, err := tx.Exec(ctx, `ROLLBACK TO SAVEPOINT r`); err != nil {
						return err
					}
				}
			}
		}
		for _, fk := range fks {
			if _, err := tx.Exec(ctx, `ALTER TABLE `+fk.table+` ADD CONSTRAINT `+quote(fk.name)+` `+fk.def); err != nil {
				return fmt.Errorf("sample rows break foreign key %s on %s: %w", fk.name, fk.table, err)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// sampleValue is row's value for column c. Row 0 is the one every key
// points at; the others differ in their key columns.
func sampleValue(c sampleColumn, row int) any {
	keyLike := c.key || strings.HasSuffix(c.name, "_id") || c.name == "id"
	switch c.typ {
	case "bigint", "integer", "smallint":
		if keyLike {
			return int64(row + 1)
		}
		return int64(1700000000 + row)
	case "bytea":
		return []byte{0, 1, 2, 255, byte(row)}
	case "double precision", "real", "numeric":
		return 1.5
	case "boolean":
		return row%2 == 0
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
		return "Ünïcode ‘quotes’ \"double\" ?, $1, a tab\there, a backslash \\N and a\nnewline"
	}
	return "v"
}

// dump reads every table file of a snapshot, its rows sorted.
func dump(t *testing.T, dir string) map[string][]string {
	t.Helper()
	m, err := ReadManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	for _, tbl := range m.Tables {
		r, check, closeFn, err := openTable(dir, tbl)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		if err == nil {
			err = check()
		}
		closeFn()
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
		if len(b) == 0 {
			lines = nil
		}
		sort.Strings(lines)
		out[tbl.Name] = lines
	}
	return out
}

// TestRoundTripEveryTable backs up a database with rows in every table,
// restores it into an empty one, backs that up again and checks that every
// row came back unchanged.
func TestRoundTripEveryTable(t *testing.T) {
	ctx := context.Background()
	src := openPostgres(t)
	fillEveryTable(t, src)
	snap := t.TempDir()
	m, err := Snapshot(ctx, src, newDir(t), snap, Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := dump(t, snap)
	filled := 0
	for _, rows := range want {
		if len(rows) > 0 {
			filled++
		}
	}
	if filled < 50 {
		t.Fatalf("only %d tables have rows", filled)
	}
	if m.Rows()["users"] == 0 {
		t.Fatal("no users in the manifest")
	}
	dst := openPostgres(t)
	if _, err := Restore(ctx, snap, dst, newDir(t), RestoreOptions{Keys: testKeys}); err != nil {
		t.Fatal(err)
	}
	again := t.TempDir()
	if _, err := Snapshot(ctx, dst, newDir(t), again, Options{}); err != nil {
		t.Fatal(err)
	}
	got := dump(t, again)
	if len(got) != len(want) {
		t.Fatalf("%d tables after the round trip, want %d", len(got), len(want))
	}
	for tbl, rows := range want {
		if !reflect.DeepEqual(got[tbl], rows) {
			t.Errorf("table %s after the round trip:\n got %q\nwant %q", tbl, got[tbl], rows)
		}
	}
	// The identities moved past the restored rows: a new row gets a new
	// rowid.
	var highest, next int64
	q := dst.SystemQ("test")
	if err := q.QueryRow(`SELECT COALESCE(MAX(rowid), 0) FROM users`).Scan(&highest); err != nil {
		t.Fatal(err)
	}
	if err := dst.DB.QueryRowContext(store.System(ctx, "test"), `SELECT nextval(pg_get_serial_sequence('users', 'rowid'))`).Scan(&next); err != nil {
		t.Fatal(err)
	}
	if next <= highest {
		t.Fatalf("users' rowid sequence at %d after restoring rows up to %d", next, highest)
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
	src := openPostgres(t)
	bs := newDir(t)
	putBlock(t, src, bs, "block-a", []byte("ciphertext a"))
	putBlock(t, src, bs, "block-b", []byte("ciphertext b"))
	// A row whose block is gone (deleted after the database was read) is
	// recorded in the manifest, not an error.
	if _, err := src.SystemQ("test").Exec(`INSERT INTO blocks(id, revision_id, volume_id, kind, idx, size, uploaded) VALUES('gone', 'r', 'v', 0, 1, 5, 1)`); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(t.TempDir(), "vaultdrive.env")
	os.WriteFile(cfg, []byte("VAULTDRIVE_SMTP_PASSWORD=secret\nexport VAULTDRIVE_SECRETS_KEY = c2VjcmV0c2tleQ==\n"), 0o600)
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
	if b, _ := os.ReadFile(filepath.Join(snap, ConfigName)); !strings.Contains(string(b), "VAULTDRIVE_SMTP_PASSWORD=secret") || strings.Contains(string(b), "c2VjcmV0c2tleQ") {
		t.Fatalf("config copy:\n%s", b)
	}
	rep, err := Verify(ctx, snap, true, testKeys)
	if err != nil || len(rep.Missing) != 1 {
		t.Fatalf("verify: %+v %v", rep, err)
	}
	// The config copy is covered too.
	cfgCopy, _ := os.ReadFile(filepath.Join(snap, ConfigName))
	os.WriteFile(filepath.Join(snap, ConfigName), append(cfgCopy, []byte("VAULTDRIVE_BLOCKS=s3://evil\n")...), 0o600)
	if _, err := Verify(ctx, snap, false, testKeys); err == nil || !strings.Contains(err.Error(), ConfigName) {
		t.Fatalf("verify of a changed config copy: %v", err)
	}
	os.WriteFile(filepath.Join(snap, ConfigName), cfgCopy, 0o600)

	// A second run copies nothing new.
	if _, err := Snapshot(ctx, src, bs, snap, Options{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(snap, ConfigName)); !os.IsNotExist(err) {
		t.Fatal("config copy left from the run before")
	}

	dst := openPostgres(t)
	dbs := newDir(t)
	rep, err = Restore(ctx, snap, dst, dbs, RestoreOptions{Keys: testKeys})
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
	if _, err := Verify(ctx, snap, false, testKeys); err != nil {
		t.Fatalf("same-size change failed the quick check: %v", err)
	}
	if rep, err := Verify(ctx, snap, true, testKeys); err == nil || len(rep.Corrupt) != 1 {
		t.Fatalf("deep verify of a changed block: %+v %v", rep, err)
	}
	os.Remove(bdir.Path("block-b"))
	other := openPostgres(t)
	if _, err := Restore(ctx, snap, other, newDir(t), RestoreOptions{Keys: testKeys}); err == nil || !strings.Contains(err.Error(), "allow-missing") {
		t.Fatalf("restore without a block: %v", err)
	}
	if _, err := Restore(ctx, snap, other, newDir(t), RestoreOptions{AllowMissing: true, Keys: testKeys}); err != nil {
		t.Fatalf("restore with -allow-missing: %v", err)
	}
	f, _ := os.OpenFile(tablePath(snap, "users"), os.O_WRONLY|os.O_APPEND, 0)
	f.Write([]byte("x"))
	f.Close()
	if _, err := Verify(ctx, snap, false, testKeys); err == nil || !strings.Contains(err.Error(), "manifest") {
		t.Fatalf("verify of a changed database: %v", err)
	}
	if _, err := Restore(ctx, snap, other, newDir(t), RestoreOptions{Replace: true, Keys: testKeys}); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Fatalf("restore of a changed database: %v", err)
	}
}

func TestBackupSetRetention(t *testing.T) {
	ctx := context.Background()
	src := openPostgres(t)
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
	if _, err := Verify(ctx, second, true, testKeys); err != nil {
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
	os.WriteFile(filepath.Join(set, "snapshots", "20261210T030000Z", ManifestName), []byte(`{"format":2}`), 0o600)
	got, err := Resolve(set)
	if err != nil || filepath.Base(got) != "20261210T030000Z" {
		t.Fatalf("resolve: %q %v", got, err)
	}
	for _, format := range []string{"1", "99"} {
		os.WriteFile(filepath.Join(set, "snapshots", "20261210T030000Z", ManifestName), []byte(`{"format":`+format+`}`), 0o600)
		if _, err := ReadManifest(got); err == nil || !strings.Contains(err.Error(), "reads format 2 only") {
			t.Fatalf("format %s: %v", format, err)
		}
	}
}

func TestRestoreRefusesOtherSchema(t *testing.T) {
	ctx := context.Background()
	src := openPostgres(t)
	snap := t.TempDir()
	if _, err := Snapshot(ctx, src, newDir(t), snap, Options{}); err != nil {
		t.Fatal(err)
	}
	// Pretend another vaultdrive took it.
	m, _ := ReadManifest(snap)
	m.SchemaVersion++
	resign(t, snap, m)
	dst := openPostgres(t)
	if _, err := Restore(ctx, snap, dst, newDir(t), RestoreOptions{Keys: testKeys}); err == nil || !strings.Contains(err.Error(), "schema version") {
		t.Fatalf("restore of another schema: %v", err)
	}
	// A column the target does not have.
	m.SchemaVersion--
	for i := range m.Tables {
		if m.Tables[i].Name == "users" {
			m.Tables[i].Columns = append(m.Tables[i].Columns, "extra")
		}
	}
	resign(t, snap, m)
	if _, err := Restore(ctx, snap, dst, newDir(t), RestoreOptions{Keys: testKeys}); err == nil || !strings.Contains(err.Error(), "columns") {
		t.Fatalf("restore with another column: %v", err)
	}
}

// The snapshot's files hold every server-side secret (TOTP secrets,
// identity provider client secrets, the session and storage URL keys):
// they must be readable by their owner only, even in a directory that
// already existed with looser permissions.
func TestSnapshotDatabaseIsPrivate(t *testing.T) {
	st := openPostgres(t)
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
	for _, p := range []string{DatabaseDir, tablePath(dir, "users"), BlockListName} {
		if !filepath.IsAbs(p) {
			p = filepath.Join(dir, p)
		}
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if perm := fi.Mode().Perm(); perm&0o077 != 0 {
			t.Fatalf("%s mode %o, want no access for group or others", p, perm)
		}
	}
}

// A block's storage key names a file in the block directory. A backup is
// not trusted to keep it to one: a key with a path in it would make restore
// read and write files outside the block directories. Nor is a manifest
// trusted with the names it puts into paths and statements.
func TestBackupRefusesEditedNames(t *testing.T) {
	ctx := context.Background()
	st := openPostgres(t)
	snap := t.TempDir()
	if _, err := Snapshot(ctx, st, newDir(t), snap, Options{}); err != nil {
		t.Fatal(err)
	}
	m, _ := ReadManifest(snap)
	for _, key := range []string{"../../../tmp/evil", "a/b", `a\b`, "..", "a\tb"} {
		line, _ := json.Marshal(block{ID: "blk", Key: key, Size: 1})
		os.WriteFile(filepath.Join(snap, BlockListName), append(line, '\n'), 0o600)
		sum, _ := fileSHA256(filepath.Join(snap, BlockListName))
		m.BlockList = sum
		if _, err := readBlockList(snap, m); err == nil {
			t.Fatalf("the block list's storage key %q was accepted", key)
		}
	}
	for _, blocks := range []string{"../../../etc", "/tmp/blocks", "", "snapshots/../../x"} {
		edited := *m
		edited.Blocks = blocks
		writeJSON(filepath.Join(snap, ManifestName), &edited)
		if _, err := ReadManifest(snap); err == nil {
			t.Fatalf("the block directory %q was accepted", blocks)
		}
	}
	// A table file that unpacks to more than the manifest says is not read
	// past it.
	edited := *m
	edited.Tables = slices.Clone(m.Tables)
	shrunk := false
	for i := range edited.Tables {
		if edited.Tables[i].Bytes > 0 && !shrunk {
			edited.Tables[i].Bytes--
			shrunk = true
		}
	}
	if !shrunk {
		t.Fatal("no table has rows")
	}
	resign(t, snap, &edited)
	if _, err := Verify(ctx, snap, false, testKeys); err == nil || !strings.Contains(err.Error(), "bytes") {
		t.Fatalf("verify of a table larger than its manifest: %v", err)
	}
	for _, name := range []string{"../users", "Users", `users"; DROP TABLE x; --`, ""} {
		edited := *m
		edited.Tables = slices.Clone(m.Tables)
		edited.Tables[0].Name = name
		writeJSON(filepath.Join(snap, ManifestName), &edited)
		if _, err := ReadManifest(snap); err == nil {
			t.Fatalf("the table name %q was accepted", name)
		}
		edited.Tables[0].Name = m.Tables[0].Name
		edited.Tables[0].Columns = []string{name}
		writeJSON(filepath.Join(snap, ManifestName), &edited)
		if _, err := ReadManifest(snap); err == nil {
			t.Fatalf("the column name %q was accepted", name)
		}
	}
}

// Pruning keeps the blocks a kept snapshot needs by their storage key.
func TestReferencedBlocksUseStorageKeys(t *testing.T) {
	ctx := context.Background()
	st := openPostgres(t)
	q := st.SystemQ("test")
	for _, r := range []struct{ id, key string }{{"a", ""}, {"b", "b.k1"}} {
		if _, err := q.Exec(`INSERT INTO blocks(id, revision_id, volume_id, kind, idx, size, uploaded, storage_key) VALUES(?, ?, 'v', 0, 1, 1, 1, ?)`, r.id, "r"+r.id, r.key); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := q.Exec(`INSERT INTO blocks(id, revision_id, volume_id, kind, idx, size, uploaded, storage_key) VALUES('c', 'r', 'v', 0, 2, 1, 0, 'c.k2')`); err != nil {
		t.Fatal(err)
	}
	snap := t.TempDir()
	if _, err := Snapshot(ctx, st, newDir(t), snap, Options{}); err != nil {
		t.Fatal(err)
	}
	need := map[string]bool{}
	if err := referencedBlocks(snap, need); err != nil {
		t.Fatal(err)
	}
	if len(need) != 2 || !need["a"] || !need["b.k1"] {
		t.Fatalf("need %v", need)
	}
}

// An edited manifest is refused unless it carries a signature made with the
// server's secrets key; one made with another key is refused too.
func TestBackupSignature(t *testing.T) {
	ctx := context.Background()
	st := openPostgres(t)
	snap := t.TempDir()
	m, err := Snapshot(ctx, st, newDir(t), snap, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(m.Signature, "vdmac:1:") {
		t.Fatalf("signature %q", m.Signature)
	}
	if rep, err := Verify(ctx, snap, false, nil); err != nil || !rep.Unsigned {
		t.Fatalf("verify without a key: %+v %v", rep, err)
	}
	other, _ := store.ParseSecretsKeys(base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef")), "other")
	if _, err := Verify(ctx, snap, false, other); err == nil || !strings.Contains(err.Error(), "does not hold") {
		t.Fatalf("verify with another key: %v", err)
	}
	dst := openPostgres(t)
	if _, err := Restore(ctx, snap, dst, newDir(t), RestoreOptions{}); err == nil || !strings.Contains(err.Error(), "secrets key") {
		t.Fatalf("restore without a key: %v", err)
	}
	if _, err := Restore(ctx, snap, dst, newDir(t), RestoreOptions{Keys: other}); err == nil {
		t.Fatal("restore checked with another key")
	}
	// Rows and checksums rewritten to agree, without the key.
	m.Created = m.Created.Add(time.Second)
	writeJSON(filepath.Join(snap, ManifestName), m)
	if _, err := Verify(ctx, snap, false, testKeys); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("verify of an edited manifest: %v", err)
	}
	if _, err := Restore(ctx, snap, dst, newDir(t), RestoreOptions{Keys: testKeys}); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("restore of an edited manifest: %v", err)
	}
	// A store with no secrets key does not back up.
	st.SetSecretsKeys(nil)
	if _, err := Snapshot(ctx, st, newDir(t), t.TempDir(), Options{}); err == nil {
		t.Fatal("backed up without a key to sign with")
	}
}

// A snapshot in an older format stays in the set: new snapshots are still
// taken and pruned, and no block is deleted while it is there.
func TestBackupSetWithUnreadableSnapshot(t *testing.T) {
	ctx := context.Background()
	src := openPostgres(t)
	bs := newDir(t)
	set := t.TempDir()
	old := filepath.Join(set, "snapshots", "20261201T030000Z")
	os.MkdirAll(old, 0o700)
	os.WriteFile(filepath.Join(old, ManifestName), []byte(`{"format":1}`), 0o600)
	pool, _ := blobstore.NewDir(filepath.Join(set, "blocks"))
	pool.Put(ctx, "old-block", strings.NewReader("x"), 1)
	var first string
	for i := range 2 {
		dir, _, err := RunSet(ctx, src, bs, SetConfig{Dir: set, Keep: 1, KeepWeekly: -1})
		if err != nil {
			t.Fatalf("run %d: %v", i, err)
		}
		if i == 0 {
			first = dir
		}
		time.Sleep(1100 * time.Millisecond)
	}
	if _, err := os.Stat(old); err != nil {
		t.Fatal("the unreadable snapshot was deleted")
	}
	if _, err := os.Stat(first); !os.IsNotExist(err) {
		t.Fatal("the older readable snapshot was not pruned")
	}
	if _, err := os.Stat(pool.Path("old-block")); err != nil {
		t.Fatal("a block was deleted while an unreadable snapshot is in the set")
	}
	if Latest(set).IsZero() {
		t.Fatal("Latest found no snapshot")
	}
}
