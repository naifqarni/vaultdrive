package backup

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"

	"github.com/naifqarni/vaultdrive/internal/blobstore"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// RestoreOptions change what Restore does.
type RestoreOptions struct {
	// Replace lets Restore overwrite a database that already has accounts.
	// Without it a target with any user is refused.
	Replace bool
	// AllowMissing restores even when blocks the snapshot needs are not in
	// its block directory (beyond those the manifest records as deleted
	// during the backup). The files those blocks belong to cannot be read.
	AllowMissing bool
	// Keys is the server's secrets key, which the backup was signed with:
	// a backup whose signature it does not check is refused.
	Keys    *store.SecretsKeys
	Workers int
	Log     *slog.Logger
}

// Report says what Restore or Verify found.
type Report struct {
	Manifest *Manifest
	// SchemaVersion is the snapshot's schema version.
	SchemaVersion int64
	Tables        map[string]int64
	Blocks        int // blocks the rows name
	BlocksCopied  int
	// Missing lists blocks the rows name that the backup does not hold.
	Missing []string
	// Corrupt lists blocks whose size or hash does not match (Verify).
	Corrupt []string
	// Unsigned is set when Verify had no secrets key, so it checked that
	// the files match the manifest but not that the manifest is the
	// server's own.
	Unsigned bool
}

// Restore puts the snapshot in dir into target, an empty server's Postgres
// database at the snapshot's schema version (as store.OpenPostgres leaves
// it), and the blocks into dst. Blocks are copied first, so the restored
// rows never name a block that is not there; the rows are written in one
// transaction, so a failed restore leaves the database as it was. The
// server must not be running on target while it runs.
func Restore(ctx context.Context, dir string, target *store.Store, dst blobstore.Store, opt RestoreOptions) (*Report, error) {
	// A restore writes every organization's rows: a named crossing
	// (store/scope.go).
	ctx = store.System(ctx, "restore")
	log := opt.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	m, err := ReadManifest(dir)
	if err != nil {
		return nil, err
	}
	if target.Dialect != "postgres" {
		return nil, errors.New("restore: backups restore into Postgres only")
	}
	if opt.Keys == nil {
		return nil, errors.New("restore: put the secrets key in place first (DATA/secrets.key, VAULTDRIVE_SECRETS_KEY_FILE or VAULTDRIVE_SECRETS_KEY): restore checks the backup's signature with it")
	}
	if err := m.CheckSignature(opt.Keys); err != nil {
		return nil, fmt.Errorf("restore: %w", err)
	}
	rep := &Report{Manifest: m, SchemaVersion: m.SchemaVersion, Tables: m.Rows()}
	tv, err := target.Version()
	if err != nil {
		return nil, err
	}
	if tv != m.SchemaVersion {
		return nil, fmt.Errorf("restore: the target database is at schema version %d and the backup at %d: restore with the vaultdrive that made the backup", tv, m.SchemaVersion)
	}
	if !opt.Replace {
		var users int
		if err := target.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&users); err != nil {
			return nil, err
		}
		if users > 0 {
			return nil, fmt.Errorf("restore: the target database already has %d accounts; restore into an empty one, or pass -replace to overwrite it", users)
		}
	}

	// Every file is checked before anything is written.
	if m.Config != "" {
		if sum, err := fileSHA256(filepath.Join(dir, m.Config)); err != nil || sum != m.ConfigSHA256 {
			return nil, fmt.Errorf("restore: %s does not match its manifest: the backup is damaged or was changed", m.Config)
		}
	}
	for _, t := range m.Tables {
		if err := checkTable(dir, t); err != nil {
			return nil, err
		}
	}
	blocks, err := readBlockList(dir, m)
	if err != nil {
		return nil, err
	}
	rep.Blocks = len(blocks)
	src, err := blobstore.NewDir(m.BlocksDir(dir))
	if err != nil {
		return nil, err
	}
	copied, missing, err := copyBlocks(ctx, blocks, src, dst, opt.Workers)
	if err != nil {
		return nil, fmt.Errorf("restore: copy blocks: %w", err)
	}
	rep.BlocksCopied, rep.Missing = copied, missing
	if unexpected := unexpectedMissing(m, missing); len(unexpected) > 0 && !opt.AllowMissing {
		return rep, fmt.Errorf("restore: %d blocks the backup needs are not in %s (first: %s); pass -allow-missing to restore without them",
			len(unexpected), m.BlocksDir(dir), unexpected[0])
	}
	if len(missing) > 0 {
		log.Warn("restore: some blocks are not in the backup; their files cannot be read", "missing", len(missing))
	}

	if err := importDatabase(ctx, dir, m, target, opt.Replace); err != nil {
		return rep, fmt.Errorf("restore: %w", err)
	}
	log.Info("restore finished", "from", dir, "taken", m.Created, "schema_version", rep.SchemaVersion,
		"blocks", rep.Blocks, "blocks_copied", rep.BlocksCopied, "missing", len(rep.Missing))
	return rep, nil
}

// unexpectedMissing is the missing blocks the manifest does not already
// record as deleted during the backup.
func unexpectedMissing(m *Manifest, missing []string) []string {
	if len(missing) <= m.Missing && len(m.MissingIDs) == m.Missing {
		var out []string
		for _, id := range missing {
			if !slices.Contains(m.MissingIDs, id) {
				out = append(out, id)
			}
		}
		return out
	}
	if len(missing) <= m.Missing {
		return nil // the manifest listed only the first; trust its count
	}
	return missing
}
