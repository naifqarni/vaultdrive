// Package backup copies everything a vaultdrive server keeps into a
// directory, checks such a copy, and puts one back on a fresh server.
//
// A snapshot is a directory holding:
//
//   - drive.db: the metadata as a SQLite database, whichever database the
//     server runs on. On SQLite it is a VACUUM INTO copy; on Postgres every
//     table is read in one repeatable-read transaction and written into a
//     new SQLite database made by the same migrations. The server's own
//     secrets (the keys that sign storage and session tokens, TOTP seeds,
//     identity provider client secrets) are rows in it, sealed with the
//     secrets key, which the backup leaves out (store/secrets.go); every
//     account's locked keys are rows in it too.
//   - the encrypted blocks that its rows name, in a block directory (by
//     default blocks/ inside the snapshot; a backup set shares one block
//     directory between its snapshots, see set.go). Blocks are written once
//     under their ID and never changed, so a block already in the directory
//     is not copied again.
//   - config.env, a copy of the server's config file, when it runs with
//     one, without VAULTDRIVE_SECRETS_KEY.
//   - manifest.json, written last: what the snapshot holds and the SHA-256
//     of drive.db. A directory without it is not a finished snapshot.
//
// Because the format does not depend on the backend, a snapshot of a SQLite
// server can be restored onto Postgres and the other way round, and a
// snapshot made by an older vaultdrive is migrated as it is restored.
// docs/backup-restore.md is the operator's runbook.
package backup

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/naifqarni/vaultdrive/internal/blobstore"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// File names inside a snapshot.
const (
	DBName       = "drive.db"
	ManifestName = "manifest.json"
	ConfigName   = "config.env"
)

// FormatVersion is the snapshot format this package writes. Restore refuses
// a newer one.
const FormatVersion = 1

// Manifest describes a finished snapshot.
type Manifest struct {
	Format        int       `json:"format"`
	Created       time.Time `json:"created"`
	Source        string    `json:"source"`         // the database it was taken from: sqlite or postgres
	SchemaVersion int64     `json:"schema_version"` // newest migration in drive.db
	DBSHA256      string    `json:"db_sha256"`
	// Blocks is the block directory, relative to the snapshot directory.
	Blocks string `json:"blocks"`
	// DatabaseOnly marks a snapshot without blocks (Options.DatabaseOnly):
	// it restores only into a block store that already holds them.
	DatabaseOnly bool  `json:"database_only,omitempty"`
	BlockCount   int64 `json:"block_count"` // uploaded blocks the rows name
	BlockBytes   int64 `json:"block_bytes"`
	// Missing counts blocks the rows name that were gone from the block
	// store when they were copied: deleted after the database was read.
	// MissingIDs lists the first of them.
	Missing    int      `json:"missing_blocks"`
	MissingIDs []string `json:"missing_block_ids,omitempty"`
	// Config is ConfigName when the server's config file was copied.
	Config string           `json:"config,omitempty"`
	Tables map[string]int64 `json:"tables"` // rows per table
}

// errInconsistentDatabaseOnly refuses a manifest that says it holds the
// database only but names a block directory: Snapshot never writes one, so
// it was edited, and believing it would skip checking blocks that are there.
var errInconsistentDatabaseOnly = errors.New("backup: the manifest says database only but names a block directory; it was not written by vaultdrive backup")

// Options change what Snapshot writes.
type Options struct {
	// BlocksDir is where blocks are copied; dir/blocks when empty.
	BlocksDir string
	// ConfigFile, when set, is copied into the snapshot as config.env.
	ConfigFile string
	// DatabaseOnly copies the database and no blocks: for moving a server
	// to another database while its blocks stay where they are (the move
	// from SQLite to Postgres), on a machine without room for a second copy
	// of them. Restore then checks that the block store it writes to holds
	// every block, and copies none.
	DatabaseOnly bool
	// Workers copy blocks in parallel; 8 when zero.
	Workers int
	Log     *slog.Logger
}

func (o *Options) log() *slog.Logger {
	if o.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return o.Log
}

// Snapshot writes a consistent copy of st and the blocks it names in src to
// dir, while the server keeps running. Running it again into the same
// directory replaces the database and copies only new blocks.
func Snapshot(ctx context.Context, st *store.Store, src blobstore.Store, dir string, opt Options) (*Manifest, error) {
	// A backup copies every organization's data.
	ctx = store.System(ctx, "backup")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	blocksDir := opt.BlocksDir
	if blocksDir == "" {
		blocksDir = filepath.Join(dir, "blocks")
	}
	// A rerun into the same directory must not leave the old manifest
	// describing the new database.
	if err := os.Remove(filepath.Join(dir, ManifestName)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	// The copy holds every server-side secret in the database (second
	// factor secrets, identity provider client secrets, the server's own
	// keys), so it is written in a directory only the owner can open and
	// made owner-only before it takes its place: SQLite creates files
	// readable by everyone, and dir may be an existing, looser directory.
	work, err := os.MkdirTemp(dir, ".snapshot-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(work)
	tmp := filepath.Join(work, DBName)
	switch st.Dialect {
	case "sqlite":
		if _, err := st.DB.ExecContext(ctx, "VACUUM INTO ?", tmp); err != nil {
			return nil, fmt.Errorf("backup: copy database: %w", err)
		}
	case "postgres":
		if err := exportPostgres(ctx, st, tmp); err != nil {
			return nil, fmt.Errorf("backup: copy database: %w", err)
		}
	default:
		return nil, fmt.Errorf("backup: unknown database %q", st.Dialect)
	}
	// A previous copy's WAL files must not be replayed over the new one.
	for _, suffix := range []string{"-wal", "-shm"} {
		os.Remove(filepath.Join(dir, DBName+suffix))
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(dir, DBName)
	if err := os.Rename(tmp, dbPath); err != nil {
		return nil, err
	}

	snap, err := openSnapshotDB(dbPath)
	if err != nil {
		return nil, err
	}
	defer snap.Close()
	m := &Manifest{Format: FormatVersion, Created: time.Now().UTC(), Source: st.Dialect}
	if m.SchemaVersion, err = snapshotVersion(snap); err != nil {
		return nil, err
	}
	if m.Tables, err = countRows(snap); err != nil {
		return nil, err
	}
	blocks, err := listBlocks(snap)
	if err != nil {
		return nil, err
	}
	var copied int
	var missing []string
	if opt.DatabaseOnly {
		m.DatabaseOnly = true
	} else {
		dst, err := blobstore.NewDir(blocksDir)
		if err != nil {
			return nil, err
		}
		if copied, missing, err = copyBlocks(ctx, blocks, src, dst, opt.Workers); err != nil {
			return nil, fmt.Errorf("backup: copy blocks: %w", err)
		}
	}
	for _, b := range blocks {
		m.BlockCount++
		m.BlockBytes += b.size
	}
	sort.Strings(missing)
	m.Missing = len(missing)
	m.MissingIDs = missing[:min(len(missing), 100)]
	if m.Missing > 0 {
		opt.log().Warn("backup: blocks deleted while the backup ran are not in it", "missing", m.Missing)
	}
	if !m.DatabaseOnly {
		if m.Blocks, err = filepath.Rel(dir, blocksDir); err != nil {
			return nil, err
		}
		m.Blocks = filepath.ToSlash(m.Blocks)
	}
	if opt.ConfigFile != "" {
		if err := copyConfig(opt.ConfigFile, filepath.Join(dir, ConfigName)); err != nil {
			return nil, fmt.Errorf("backup: copy config file: %w", err)
		}
		m.Config = ConfigName
	} else {
		os.Remove(filepath.Join(dir, ConfigName))
	}
	if m.DBSHA256, err = fileSHA256(dbPath); err != nil {
		return nil, err
	}
	if err := writeJSON(filepath.Join(dir, ManifestName), m); err != nil {
		return nil, err
	}
	opt.log().Info("backup written", "dir", dir, "source", m.Source, "schema_version", m.SchemaVersion,
		"blocks", m.BlockCount, "blocks_copied", copied, "bytes", m.BlockBytes)
	return m, nil
}

// ReadManifest reads the manifest of the snapshot in dir.
func ReadManifest(dir string) (*Manifest, error) {
	b, err := os.ReadFile(filepath.Join(dir, ManifestName))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%s is not a finished backup: it has no %s", dir, ManifestName)
		}
		return nil, err
	}
	var m Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("%s: %w", ManifestName, err)
	}
	if m.Format > FormatVersion {
		return nil, fmt.Errorf("backup format %d is newer than this vaultdrive knows (%d): restore it with a newer vaultdrive", m.Format, FormatVersion)
	}
	return &m, nil
}

// BlocksDir is the block directory of the snapshot in dir.
func (m *Manifest) BlocksDir(dir string) string {
	if m.Blocks == "" {
		return filepath.Join(dir, "blocks")
	}
	return filepath.Join(dir, filepath.FromSlash(m.Blocks))
}

// block is one uploaded block a snapshot's rows name.
type block struct {
	id   string
	key  string // where its data is stored: the storage key, or else the ID
	size int64
	hash string
}

// storageKeyColumn is the column naming where a block's data is stored
// (migration 20261211210000), or the block ID in snapshots made before it.
func storageKeyColumn(db *sql.DB) string {
	var n int
	if db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('blocks') WHERE name='storage_key'`).Scan(&n) == nil && n == 1 {
		return "CASE WHEN storage_key<>'' THEN storage_key ELSE id END"
	}
	return "id"
}

func listBlocks(db *sql.DB) ([]block, error) {
	rows, err := db.Query(`SELECT id, ` + storageKeyColumn(db) + `, size, hash FROM blocks WHERE uploaded=1 ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []block
	for rows.Next() {
		var b block
		if err := rows.Scan(&b.id, &b.key, &b.size, &b.hash); err != nil {
			return nil, err
		}
		if !plainBlockKey(b.key) {
			return nil, fmt.Errorf("backup: block %q has a storage key that is not a plain name: %q", b.id, b.key)
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// plainBlockKey reports whether a storage key is one file name, as the
// server makes them (an ID, or an ID and a random suffix). The block
// directories join it to their path, so a key from a backup that someone
// edited must not climb out of them.
func plainBlockKey(key string) bool {
	return key != "" && key != "." && key != ".." && !strings.ContainsAny(key, "/\\\x00")
}

// copyBlocks copies blocks from src to dst, skipping those dst already holds
// with the right size. It returns how many it copied and the IDs src no
// longer had.
func copyBlocks(ctx context.Context, blocks []block, src, dst blobstore.Store, workers int) (int, []string, error) {
	if workers <= 0 {
		workers = 8
	}
	var (
		mu       sync.Mutex
		copied   int
		missing  []string
		firstErr error
		wg       sync.WaitGroup
	)
	work := make(chan block)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for b := range work {
				ok, err := copyBlock(ctx, b, src, dst)
				mu.Lock()
				switch {
				case errors.Is(err, blobstore.ErrNotExist):
					missing = append(missing, b.id)
				case err != nil:
					if firstErr == nil {
						firstErr = fmt.Errorf("block %s: %w", b.id, err)
					}
				case ok:
					copied++
				}
				mu.Unlock()
			}
		}()
	}
	for _, b := range blocks {
		mu.Lock()
		failed := firstErr != nil
		mu.Unlock()
		if failed || ctx.Err() != nil {
			break
		}
		work <- b
	}
	close(work)
	wg.Wait()
	if firstErr == nil {
		firstErr = ctx.Err()
	}
	return copied, missing, firstErr
}

// copyBlock copies one block, reporting false when dst already had it.
func copyBlock(ctx context.Context, b block, src, dst blobstore.Store) (bool, error) {
	if have, err := dst.Open(ctx, b.key); err == nil {
		size := have.Size()
		have.Close()
		if size == b.size {
			return false, nil
		}
	}
	in, err := src.Open(ctx, b.key)
	if err != nil {
		return false, err
	}
	defer in.Close()
	return true, dst.Put(ctx, b.key, in, in.Size())
}

// openSnapshotDB opens a snapshot's database without changing it.
func openSnapshotDB(path string) (*sql.DB, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(10000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

func snapshotVersion(db *sql.DB) (int64, error) {
	var v sql.NullInt64
	if err := db.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&v); err != nil {
		return 0, fmt.Errorf("backup: schema version: %w", err)
	}
	return v.Int64, nil
}

// sqliteTables lists the tables of a SQLite database that hold server data:
// all but SQLite's own and the migration bookkeeping.
func sqliteTables(q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, ctx context.Context) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type='table'
		AND name NOT LIKE 'sqlite\_%' ESCAPE '\' AND name<>'schema_migrations' ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func countRows(db *sql.DB) (map[string]int64, error) {
	tables, err := sqliteTables(db, context.Background())
	if err != nil {
		return nil, err
	}
	out := map[string]int64{}
	for _, t := range tables {
		var n int64
		if err := db.QueryRow(`SELECT COUNT(*) FROM ` + quote(t)).Scan(&n); err != nil {
			return nil, err
		}
		out[t] = n
	}
	return out, nil
}

func quote(name string) string { return `"` + strings.ReplaceAll(name, `"`, `""`) + `"` }

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// leftOutSettings are config file settings a backup leaves out: the keys
// that must not travel with the database (docs/backup-restore.md).
var leftOutSettings = []string{"VAULTDRIVE_SECRETS_KEY"}

// copyConfig copies the config file, which may hold secrets, readable by
// its owner only, with the lines of leftOutSettings replaced by a comment.
func copyConfig(src, dst string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	lines := strings.Split(string(b), "\n")
	for i, line := range lines {
		key, _, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(key), "export "))
		if ok && slices.Contains(leftOutSettings, key) {
			lines[i] = "# " + key + " left out of the backup: keep it separately"
		}
	}
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, []byte(strings.Join(lines, "\n")), 0o600); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}
