package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/backup"
	"github.com/naifqarni/vaultdrive/internal/blobstore"
)

// backupCmd writes a consistent copy of everything the server keeps (the
// database, SQLite or Postgres, and the blocks it names, on disk or in S3)
// while the server keeps running. With -out it writes one backup to a
// directory, replacing the database and copying only new blocks when run
// again; with -dir it adds a dated snapshot to a backup set and deletes the
// ones its retention does not keep, as the server's -backup-dir schedule
// does. See internal/backup and docs/backup-restore.md.
func backupCmd(args []string) error {
	if err := loadConfig(configPath(args)); err != nil {
		return err
	}
	fset := flag.NewFlagSet("backup", flag.ExitOnError)
	fset.String("config", "", "KEY=VALUE config file (env VAULTDRIVE_CONFIG); copied into the backup")
	data := fset.String("data", envString("VAULTDRIVE_DATA", "./data"), "data directory (env VAULTDRIVE_DATA)")
	db := fset.String("db", envString("VAULTDRIVE_DB", ""), "metadata database: empty for SQLite in the data directory, or a postgres:// URL (env VAULTDRIVE_DB)")
	blocks := fset.String("blocks", envString("VAULTDRIVE_BLOCKS", ""), "block store (env VAULTDRIVE_BLOCKS)")
	out := fset.String("out", "", "write one backup to this directory")
	dir := fset.String("dir", "", "add a dated snapshot to the backup set in this directory and prune it")
	dbOnly := fset.Bool("database-only", false, "with -out: copy the database and no blocks, to move the server to another database on the same blocks (docs/storage.md)")
	keep := fset.Int("keep", int(envInt("VAULTDRIVE_BACKUP_KEEP", 7)), "with -dir: newest snapshots to keep (env VAULTDRIVE_BACKUP_KEEP)")
	weekly := fset.Int("keep-weekly", int(envInt("VAULTDRIVE_BACKUP_KEEP_WEEKLY", 4)), "with -dir: also keep the newest snapshot of this many earlier weeks, -1 for none (env VAULTDRIVE_BACKUP_KEEP_WEEKLY)")
	fset.Parse(args)
	if (*out == "") == (*dir == "") {
		return errors.New("backup: give either -out DIR (one backup) or -dir DIR (a backup set)")
	}
	if *dbOnly && *out == "" {
		return errors.New("backup: -database-only goes with -out: a backup set must hold its blocks")
	}
	st, err := openStore(*data, *db)
	if err != nil {
		return err
	}
	defer st.Close()
	bs, err := blobstore.Open(*blocks, *data)
	if err != nil {
		return err
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx := context.Background()
	var m *backup.Manifest
	where := *out
	if *out != "" {
		m, err = backup.Snapshot(ctx, st, bs, *out, backup.Options{ConfigFile: configPath(args), Log: log, DatabaseOnly: *dbOnly})
	} else {
		where, m, err = backup.RunSet(ctx, st, bs, backup.SetConfig{
			Dir: *dir, Keep: *keep, KeepWeekly: *weekly, ConfigFile: configPath(args), Log: log,
		})
	}
	if err != nil {
		return err
	}
	fmt.Printf("backup written to %s (%s, schema version %d, %d blocks, %d bytes)\n", where, m.Source, m.SchemaVersion, m.BlockCount, m.BlockBytes)
	if m.Missing > 0 {
		fmt.Printf("%d blocks were deleted while the backup ran and are not in it\n", m.Missing)
	}
	return nil
}

// restoreCmd puts a backup into a fresh server: the database named by
// -data/-db and the block store named by -blocks. -from is a backup
// directory or a backup set (its newest snapshot). The server must be
// stopped.
func restoreCmd(args []string) error {
	if err := loadConfig(configPath(args)); err != nil {
		return err
	}
	fset := flag.NewFlagSet("restore", flag.ExitOnError)
	fset.String("config", "", "KEY=VALUE config file (env VAULTDRIVE_CONFIG)")
	data := fset.String("data", envString("VAULTDRIVE_DATA", "./data"), "data directory to restore into (env VAULTDRIVE_DATA)")
	db := fset.String("db", envString("VAULTDRIVE_DB", ""), "database to restore into: empty for SQLite in the data directory, or a postgres:// URL (env VAULTDRIVE_DB)")
	blocks := fset.String("blocks", envString("VAULTDRIVE_BLOCKS", ""), "block store to restore into (env VAULTDRIVE_BLOCKS)")
	from := fset.String("from", "", "backup directory, or backup set (its newest snapshot)")
	replace := fset.Bool("replace", false, "overwrite a database that already has accounts")
	allowMissing := fset.Bool("allow-missing", false, "restore even when blocks the backup needs are missing")
	fset.Parse(args)
	if *from == "" {
		return errors.New("restore: -from is required")
	}
	snap, err := backup.Resolve(*from)
	if err != nil {
		return err
	}
	st, err := openStore(*data, *db)
	if err != nil {
		return err
	}
	defer st.Close()
	bs, err := blobstore.Open(*blocks, *data)
	if err != nil {
		return err
	}
	rep, err := backup.Restore(context.Background(), snap, st, bs, backup.RestoreOptions{
		Replace: *replace, AllowMissing: *allowMissing, Log: slog.New(slog.NewTextHandler(os.Stderr, nil)),
	})
	if err != nil {
		return err
	}
	fmt.Printf("restored %s (taken %s from %s) into %s: %d accounts, %d blocks (%d copied), schema version %d\n",
		snap, rep.Manifest.Created.Format("2006-01-02 15:04 MST"), rep.Manifest.Source, st.Dialect,
		rep.Tables["users"], rep.Blocks, rep.BlocksCopied, rep.SchemaVersion)
	if len(rep.Missing) > 0 {
		fmt.Printf("%d blocks were not in the backup; the files they belong to cannot be read\n", len(rep.Missing))
	}
	if rep.Manifest.Config != "" {
		fmt.Printf("the server's config file is in %s/%s\n", snap, rep.Manifest.Config)
	}
	// The audit signing key is never in a backup (docs/backup-restore.md).
	var keyID string
	if err := st.DB.QueryRow(`SELECT COALESCE(MAX(key_id),'') FROM audit_signing_key`).Scan(&keyID); err == nil && keyID != "" {
		keyPath := envString("VAULTDRIVE_AUDIT_SIGNING_KEY", filepath.Join(*data, "audit-signing.key"))
		if _, err := os.Stat(keyPath); errors.Is(err, fs.ErrNotExist) {
			fmt.Printf("put the audit signing key (key %s) at %s before starting the server: backups leave it out\n", keyID, keyPath)
		}
	}
	// So is the secrets key (internal/store/secrets.go).
	if sealed, ids, err := st.HasSealedSecrets(context.Background()); err == nil && sealed && st.SecretsKeys() == nil {
		src := secretsKeySource(*data)
		fmt.Printf("put the secrets key (key %s) at %s, or set VAULTDRIVE_SECRETS_KEY, before starting the server: backups leave it out\n",
			strings.Join(ids, ", "), src.Path())
	} else if err == nil && sealed {
		for _, id := range ids {
			if !st.SecretsKeys().Has(id) {
				fmt.Printf("the secrets key %s (%s) is not the one the backup's secrets are sealed with (key %s): put that one in its place before starting the server\n",
					st.SecretsKeys().CurrentID(), st.SecretsKeys().Source, strings.Join(ids, ", "))
				break
			}
		}
	}
	return nil
}

// verifyBackupCmd checks a backup without restoring it.
func verifyBackupCmd(args []string) error {
	fset := flag.NewFlagSet("verify-backup", flag.ExitOnError)
	from := fset.String("from", "", "backup directory, or backup set (its newest snapshot)")
	deep := fset.Bool("deep", false, "read every block and check its hash, not only its size")
	fset.Parse(args)
	if *from == "" {
		return errors.New("verify-backup: -from is required")
	}
	snap, err := backup.Resolve(*from)
	if err != nil {
		return err
	}
	rep, err := backup.Verify(context.Background(), snap, *deep)
	if rep != nil && rep.Manifest.DatabaseOnly && err == nil {
		m := rep.Manifest
		fmt.Printf("%s: taken %s from %s, schema version %d, %d accounts; database only: its %d blocks are not in it and were not checked (restore checks they are in the block store)\n",
			snap, m.Created.Format("2006-01-02 15:04 MST"), m.Source, rep.SchemaVersion, rep.Tables["users"], rep.Blocks)
		fmt.Println("ok: the database")
		return nil
	}
	if rep != nil {
		m := rep.Manifest
		fmt.Printf("%s: taken %s from %s, schema version %d, %d accounts, %d blocks, %d missing, %d damaged\n",
			snap, m.Created.Format("2006-01-02 15:04 MST"), m.Source, rep.SchemaVersion, rep.Tables["users"],
			rep.Blocks, len(rep.Missing), len(rep.Corrupt))
		if len(rep.Missing) > 0 && err == nil {
			fmt.Printf("the missing blocks were deleted while the backup ran: %s\n", strings.Join(rep.Missing[:min(len(rep.Missing), 5)], ", "))
		}
	}
	if err != nil {
		return err
	}
	fmt.Println("ok")
	return nil
}
