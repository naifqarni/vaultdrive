package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/naifqarni/vaultdrive/internal/blobstore"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// mirrorConfig holds the flags of a mirrored block store (docs/storage.md).
type mirrorConfig struct {
	spec     *string
	degraded *bool
}

func mirrorFlags(fs *flag.FlagSet) mirrorConfig {
	return mirrorConfig{
		spec: fs.String("blocks-mirror", envString("VAULTDRIVE_BLOCKS_MIRROR", ""),
			"a second block store that keeps a copy of every block, read when the first fails: a directory or s3://... as for -blocks, with credentials in VAULTDRIVE_S3_MIRROR_* (env VAULTDRIVE_BLOCKS_MIRROR)"),
		degraded: fs.Bool("blocks-mirror-degraded-writes", envBool("VAULTDRIVE_BLOCKS_MIRROR_DEGRADED_WRITES", false),
			"with -blocks-mirror, accept uploads that only one store took while the other is down; the sync copies them later (env VAULTDRIVE_BLOCKS_MIRROR_DEGRADED_WRITES)"),
	}
}

func (c mirrorConfig) open(spec, dataDir string, log *slog.Logger) (blobstore.Store, error) {
	return blobstore.OpenMirrored(spec, *c.spec, dataDir, blobstore.MirrorOptions{DegradedWrites: *c.degraded, Logger: log})
}

// blocksSync copies blocks that one store of a mirrored block store lacks
// from the other, and with -verify replaces copies that fail their hash.
func blocksSync(args []string) error {
	if err := loadConfig(configPath(args)); err != nil {
		return err
	}
	fs := flag.NewFlagSet("blocks sync", flag.ExitOnError)
	fs.String("config", "", "KEY=VALUE config file (env VAULTDRIVE_CONFIG)")
	data := fs.String("data", envString("VAULTDRIVE_DATA", "./data"), "data directory (env VAULTDRIVE_DATA)")
	db := fs.String("db", envString("VAULTDRIVE_DB", ""), "metadata database: empty for SQLite in the data directory, or a postgres:// URL (env VAULTDRIVE_DB)")
	blocks := fs.String("blocks", envString("VAULTDRIVE_BLOCKS", ""), "block store, as for serve (env VAULTDRIVE_BLOCKS)")
	mirror := mirrorFlags(fs)
	verify := fs.Bool("verify", false, "read every copy of every block and replace copies that do not match the block's hash")
	dryRun := fs.Bool("dry-run", false, "only report what would be copied")
	fs.Parse(args)
	if *mirror.spec == "" {
		return errors.New("-blocks-mirror (or VAULTDRIVE_BLOCKS_MIRROR) is required: there is nothing to sync without a mirror")
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	bs, err := mirror.open(*blocks, *data, log)
	if err != nil {
		return err
	}
	m := bs.(*blobstore.Mirror)
	st, err := openStore(*data, *db)
	if err != nil {
		return err
	}
	defer st.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	stats, err := server.SyncMirror(ctx, st, m, blobstore.RepairOptions{Verify: *verify, DryRun: *dryRun}, log)
	fmt.Println(stats)
	if err != nil {
		return err
	}
	if stats.Lost+stats.Conflict > 0 {
		return fmt.Errorf("%d blocks lost and %d conflicting: see the log above", stats.Lost, stats.Conflict)
	}
	return nil
}
