// Package backup copies everything a vaultdrive server keeps into a
// directory, checks such a copy, and puts one back on a fresh server.
//
// A snapshot is a directory holding:
//
//   - database/: one file per table, its rows in Postgres's COPY text
//     format, gzipped (TABLE.copy.gz). Every table is read in one
//     repeatable-read, read-only transaction, so they are one consistent
//     point in time. The server's own secrets (the keys that sign storage
//     and session tokens, TOTP seeds, identity provider client secrets) are
//     rows in it, sealed with the secrets key, which the backup leaves out
//     (store/secrets.go); every account's locked keys are rows in it too.
//   - blocks.jsonl: the uploaded blocks the rows name (ID, where the data is
//     stored, size, hash), read in the same transaction.
//   - the encrypted blocks themselves, in a block directory (by default
//     blocks/ inside the snapshot; a backup set shares one block directory
//     between its snapshots, see set.go). Blocks are written once under
//     their ID and never changed, so a block already in the directory is
//     not copied again.
//   - config.env, a copy of the server's config file, when it runs with
//     one, without VAULTDRIVE_SECRETS_KEY.
//   - manifest.json, written last: what the snapshot holds, with each
//     file's SHA-256. A directory without it is not a finished snapshot.
//
// A snapshot restores into a server at the same schema version.
// docs/backup-restore.md is the operator's runbook.
package backup

import (
	"bufio"
	"context"
	"crypto/sha256"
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

// File and directory names inside a snapshot.
const (
	DatabaseDir   = "database"
	BlockListName = "blocks.jsonl"
	ManifestName  = "manifest.json"
	ConfigName    = "config.env"
)

// FormatVersion is the snapshot format this package writes and reads.
const FormatVersion = 2

// Manifest describes a finished snapshot.
type Manifest struct {
	Format        int       `json:"format"`
	Created       time.Time `json:"created"`
	SchemaVersion int64     `json:"schema_version"` // the database's newest schema change
	// Tables are the database's tables, in the order they were written.
	Tables []Table `json:"tables"`
	// BlockList is the SHA-256 of BlockListName.
	BlockList string `json:"block_list_sha256"`
	// Blocks is the block directory, relative to the snapshot directory.
	Blocks     string `json:"blocks"`
	BlockCount int64  `json:"block_count"` // uploaded blocks the rows name
	BlockBytes int64  `json:"block_bytes"`
	// Missing counts blocks the rows name that were gone from the block
	// store when they were copied: deleted after the database was read.
	// MissingIDs lists the first of them.
	Missing    int      `json:"missing_blocks"`
	MissingIDs []string `json:"missing_block_ids,omitempty"`
	// Config is ConfigName when the server's config file was copied.
	Config string `json:"config,omitempty"`
	// ConfigSHA256 is the config copy's SHA-256, so the signature covers it.
	ConfigSHA256 string `json:"config_sha256,omitempty"`
	// Signature is a tag over the rest of the manifest made with the
	// server's secrets key (store.SecretsKeys.Sign), so that a backup
	// someone edited, files and checksums alike, is refused by restore.
	Signature string `json:"signature"`
}

// signPurpose keeps a manifest's signature from being any other tag the
// secrets key makes.
const signPurpose = "backup manifest"

// signedBytes is what the signature covers: the manifest without it.
func (m *Manifest) signedBytes() ([]byte, error) {
	c := *m
	c.Signature = ""
	return json.Marshal(&c)
}

// CheckSignature reports whether the manifest was signed with one of keys.
func (m *Manifest) CheckSignature(keys *store.SecretsKeys) error {
	b, err := m.signedBytes()
	if err != nil {
		return err
	}
	if err := keys.CheckSignature(signPurpose, m.Signature, b); err != nil {
		return fmt.Errorf("the backup's manifest: %w: it was not made by a server with this secrets key, or it was changed since", err)
	}
	return nil
}

// Table is one table of a snapshot.
type Table struct {
	Name    string   `json:"name"`
	Columns []string `json:"columns"`
	Rows    int64    `json:"rows"`
	Bytes   int64    `json:"bytes"`  // its rows' size, uncompressed
	SHA256  string   `json:"sha256"` // of its file
}

// Rows maps each table to its row count.
func (m *Manifest) Rows() map[string]int64 {
	out := make(map[string]int64, len(m.Tables))
	for _, t := range m.Tables {
		out[t.Name] = t.Rows
	}
	return out
}

// Options change what Snapshot writes.
type Options struct {
	// BlocksDir is where blocks are copied; dir/blocks when empty.
	BlocksDir string
	// ConfigFile, when set, is copied into the snapshot as config.env.
	ConfigFile string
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
	keys := st.SecretsKeys()
	if keys == nil {
		return nil, errors.New("backup: the server has no secrets key to sign the backup with (DATA/secrets.key, VAULTDRIVE_SECRETS_KEY_FILE or VAULTDRIVE_SECRETS_KEY)")
	}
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
	// keys), so it is written in a directory only the owner can open, and
	// its files are owner-only: dir may be an existing, looser directory.
	work, err := os.MkdirTemp(dir, ".snapshot-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(work)
	m := &Manifest{Format: FormatVersion, Created: time.Now().UTC()}
	blocks, err := exportDatabase(ctx, st, work, m)
	if err != nil {
		return nil, fmt.Errorf("backup: copy database: %w", err)
	}
	if err := os.RemoveAll(filepath.Join(dir, DatabaseDir)); err != nil {
		return nil, err
	}
	for _, name := range []string{DatabaseDir, BlockListName} {
		if err := os.Rename(filepath.Join(work, name), filepath.Join(dir, name)); err != nil {
			return nil, err
		}
	}

	dst, err := blobstore.NewDir(blocksDir)
	if err != nil {
		return nil, err
	}
	copied, missing, err := copyBlocks(ctx, blocks, src, dst, opt.Workers)
	if err != nil {
		return nil, fmt.Errorf("backup: copy blocks: %w", err)
	}
	for _, b := range blocks {
		m.BlockCount++
		m.BlockBytes += b.Size
	}
	sort.Strings(missing)
	m.Missing = len(missing)
	m.MissingIDs = missing[:min(len(missing), 100)]
	if m.Missing > 0 {
		opt.log().Warn("backup: blocks deleted while the backup ran are not in it", "missing", m.Missing)
	}
	if m.Blocks, err = filepath.Rel(dir, blocksDir); err != nil {
		return nil, err
	}
	m.Blocks = filepath.ToSlash(m.Blocks)
	if opt.ConfigFile != "" {
		if err := copyConfig(opt.ConfigFile, filepath.Join(dir, ConfigName)); err != nil {
			return nil, fmt.Errorf("backup: copy config file: %w", err)
		}
		m.Config = ConfigName
		if m.ConfigSHA256, err = fileSHA256(filepath.Join(dir, ConfigName)); err != nil {
			return nil, err
		}
	} else {
		os.Remove(filepath.Join(dir, ConfigName))
	}
	signed, err := m.signedBytes()
	if err != nil {
		return nil, err
	}
	if m.Signature, err = keys.Sign(signPurpose, signed); err != nil {
		return nil, err
	}
	if err := writeJSON(filepath.Join(dir, ManifestName), m); err != nil {
		return nil, err
	}
	opt.log().Info("backup written", "dir", dir, "schema_version", m.SchemaVersion,
		"tables", len(m.Tables), "blocks", m.BlockCount, "blocks_copied", copied, "bytes", m.BlockBytes)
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
	if m.Format != FormatVersion {
		return nil, fmt.Errorf("%s is backup format %d, and this vaultdrive reads format %d only", dir, m.Format, FormatVersion)
	}
	if err := m.check(); err != nil {
		return nil, fmt.Errorf("%s: %w", ManifestName, err)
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

// block is one uploaded block a snapshot's rows name, as BlockListName
// holds it: one JSON object a line.
type block struct {
	ID   string `json:"id"`
	Key  string `json:"key"` // where its data is stored: the storage key, or else the ID
	Size int64  `json:"size"`
	Hash string `json:"hash"`
}

// readBlockList reads the snapshot's block list, checking it against the
// manifest.
func readBlockList(dir string, m *Manifest) ([]block, error) {
	path := filepath.Join(dir, BlockListName)
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h := sha256.New()
	sc := bufio.NewScanner(io.TeeReader(f, h))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	var out []block
	for sc.Scan() {
		var b block
		dec := json.NewDecoder(strings.NewReader(sc.Text()))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&b); err != nil {
			return nil, fmt.Errorf("%s line %d: %w", path, len(out)+1, err)
		}
		if !plainBlockKey(b.Key) || b.ID == "" {
			return nil, fmt.Errorf("backup: block %q has a storage key that is not a plain name: %q", b.ID, b.Key)
		}
		out = append(out, b)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if sum := hex.EncodeToString(h.Sum(nil)); sum != m.BlockList {
		return nil, fmt.Errorf("%s does not match its manifest (SHA-256 %s, manifest %s): the backup is damaged", path, sum, m.BlockList)
	}
	return out, nil
}

// plainBlockKey reports whether a storage key is one file name, as the
// server makes them (an ID, or an ID and a random suffix). The block
// directories join it to their path, so a key from a backup that someone
// edited must not climb out of them.
func plainBlockKey(key string) bool {
	return key != "" && key != "." && key != ".." && !strings.ContainsAny(key, "/\\\x00\n\r\t")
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
					missing = append(missing, b.ID)
				case err != nil:
					if firstErr == nil {
						firstErr = fmt.Errorf("block %s: %w", b.ID, err)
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
	if have, err := dst.Open(ctx, b.Key); err == nil {
		size := have.Size()
		have.Close()
		if size == b.Size {
			return false, nil
		}
	}
	in, err := src.Open(ctx, b.Key)
	if err != nil {
		return false, err
	}
	defer in.Close()
	return true, dst.Put(ctx, b.Key, in, in.Size())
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
