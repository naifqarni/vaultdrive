package main

import (
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// openStore opens the metadata database, creating the data directory if
// needed, and migrates its schema. db is empty for SQLite in dir, or a
// postgres:// URL.
//
// Before a SQLite database that already holds data is migrated, a copy of
// it is written to dir/migration-backups, so an upgrade that goes wrong can
// be undone by putting the copy back as drive.db. Postgres is migrated in
// place, each migration in its own transaction; back it up with pg_dump
// before upgrading (docs/storage.md).
//
// The store gets the secrets key (VAULTDRIVE_SECRETS_KEY, or the key file)
// when there is one; only serve makes a new key file.
func openStore(dir, db string) (*store.Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	keys, _, err := store.LoadSecretsKeys(secretsKeySource(dir), false)
	if err != nil && !errors.Is(err, store.ErrNoSecretsKey) {
		return nil, err
	}
	var st *store.Store
	if db != "" {
		st, err = store.OpenURL(db, dir)
	} else {
		st, err = store.OpenWith(dir, store.Options{BeforeMigrate: func(s *store.Store, pending []store.Migration) error {
			_, err := backupBeforeMigrate(s, dir, pending)
			return err
		}})
	}
	if err != nil {
		return nil, err
	}
	if keys != nil {
		st.SetSecretsKeys(keys)
	}
	return st, nil
}

// secretsKeySource is where the secrets key comes from: the environment
// variable, the key file it names, or DATA/secrets.key.
func secretsKeySource(dir string) store.SecretsKeySource {
	return store.SecretsKeySource{
		Env:     envString("VAULTDRIVE_SECRETS_KEY", ""),
		File:    envString("VAULTDRIVE_SECRETS_KEY_FILE", ""),
		DataDir: dir,
	}
}

// backupBeforeMigrate copies the database (one consistent snapshot, with
// VACUUM INTO) to dir/migration-backups/drive-v<from>-<time>.db and returns
// the path.
func backupBeforeMigrate(s *store.Store, dir string, pending []store.Migration) (string, error) {
	from, err := s.Version()
	if err != nil {
		return "", err
	}
	to := pending[len(pending)-1].Version
	bdir := filepath.Join(dir, "migration-backups")
	if err := os.MkdirAll(bdir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(bdir, fmt.Sprintf("drive-v%d-%s.db", from, time.Now().UTC().Format("20060102T150405Z")))
	if _, err := s.DB.Exec("VACUUM INTO ?", path); err != nil {
		os.Remove(path)
		return "", fmt.Errorf("back up the database before migrating it: %w", err)
	}
	fmt.Fprintf(os.Stderr, "vaultdrive: database schema v%d -> v%d; copy of the old database written to %s\n", from, to, path)
	return path, nil
}

// migrate shows the schema version, and with -apply brings it up to date
// (serve and every other command do that by themselves on start).
func migrate(args []string) error {
	if err := loadConfig(configPath(args)); err != nil {
		return err
	}
	fset := flag.NewFlagSet("migrate", flag.ExitOnError)
	fset.String("config", "", "KEY=VALUE config file (env VAULTDRIVE_CONFIG)")
	data := fset.String("data", envString("VAULTDRIVE_DATA", "./data"), "data directory (env VAULTDRIVE_DATA)")
	db := fset.String("db", envString("VAULTDRIVE_DB", ""), "metadata database: empty for SQLite in the data directory, or a postgres:// URL (env VAULTDRIVE_DB)")
	apply := fset.Bool("apply", false, "apply pending migrations (after a backup copy) instead of only listing them")
	fset.Parse(args)

	all, err := store.Migrations()
	if err != nil {
		return err
	}
	if !*apply {
		// Look without changing anything: a read-only open runs no migration.
		var st *store.Store
		if *db != "" {
			st, err = store.OpenPostgresReadOnly(*db)
		} else {
			st, err = store.OpenReadOnly(*data)
		}
		if err != nil {
			return err
		}
		defer st.Close()
		v, err := st.Version()
		if err != nil {
			return err
		}
		pending, err := st.Pending()
		if err != nil {
			return err
		}
		fmt.Printf("schema version %d: %d of %d migrations applied\n", v, len(all)-len(pending), len(all))
		for _, m := range pending {
			fmt.Printf("pending: %s\n", m.File())
		}
		return nil
	}
	st, err := openStore(*data, *db)
	if err != nil {
		return err
	}
	defer st.Close()
	v, err := st.Version()
	if err != nil {
		return err
	}
	fmt.Printf("schema version %d: all %d migrations applied\n", v, len(all))
	return nil
}

// sqliteMovedName is what serve renames DATA/drive.db to once the server
// runs on Postgres with the accounts moved: the copy to go back to, which
// no later start looks at again.
const sqliteMovedName = "drive.db.before-postgres"

// refuseSQLiteLeftBehind stops serve from starting on Postgres while the
// data directory still holds a SQLite database with more accounts than
// Postgres has: a server whose configuration was switched to Postgres
// before its data was moved, which would show every user an empty server.
// Once Postgres has at least as many accounts, drive.db is renamed to
// sqliteMovedName, so the check runs until the move is done and never
// after. Any error reading drive.db refuses too. Restore and the other
// commands are not stopped, so the data can be moved (docs/storage.md,
// "Moving from SQLite to Postgres").
func refuseSQLiteLeftBehind(dir string, st *store.Store) error {
	if st.Dialect != "postgres" {
		return nil
	}
	path := filepath.Join(dir, "drive.db")
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	var inPostgres int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&inPostgres); err != nil {
		return fmt.Errorf("count the accounts in Postgres: %w", err)
	}
	inSQLite, err := sqliteAccounts(dir)
	if err != nil {
		return fmt.Errorf("%s is there but cannot be read (%w): move it away if it is not this server's data", path, err)
	}
	if inPostgres < inSQLite {
		return fmt.Errorf("the Postgres database holds %d accounts, but %s holds %d: move them into Postgres first "+
			"(vaultdrive backup, then vaultdrive restore with VAULTDRIVE_DB set; docs/storage.md, \"Moving from SQLite to Postgres\"), "+
			"or rename %s if this server is meant to start without them", inPostgres, path, inSQLite, path)
	}
	moved := filepath.Join(dir, sqliteMovedName)
	if _, err := os.Lstat(moved); err == nil {
		moved += "." + time.Now().UTC().Format("20060102T150405Z")
	}
	// The write-ahead log first: drive.db must never be set aside without it.
	for _, suffix := range []string{"-wal", "-shm", ""} {
		if err := os.Rename(path+suffix, moved+suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("set %s aside: %w", path+suffix, err)
		}
	}
	slog.Info("the accounts are in Postgres: the old SQLite database is set aside, to go back to before anyone uses the server", "path", moved)
	return nil
}

// sqliteAccounts counts the accounts in DATA/drive.db, read-only. A file
// without a users table holds none.
func sqliteAccounts(dir string) (int, error) {
	old, err := store.OpenReadOnly(dir)
	if err != nil {
		return 0, err
	}
	defer old.Close()
	var n int
	err = old.DB.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n)
	if err != nil && strings.Contains(err.Error(), "no such table: users") {
		return 0, nil
	}
	return n, err
}
