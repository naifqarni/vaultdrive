package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// openStore opens the metadata database, creating the data directory if
// needed, and migrates its schema. db is a postgres:// URL. Each migration
// runs in its own transaction; back the database up before upgrading
// (docs/backup-restore.md).
//
// The store gets the secrets key (VAULTDRIVE_SECRETS_KEY, or the key file)
// when there is one. On a database no server has used yet, a command
// makes the default key file the way serve would (firstSecretsKey).
func openStore(dir, db string) (*store.Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	keys, _, err := store.LoadSecretsKeys(secretsKeySource(dir), false)
	if err != nil && !errors.Is(err, store.ErrNoSecretsKey) {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	st, err := store.OpenURL(db, dir)
	if err != nil {
		return nil, err
	}
	if keys == nil {
		if keys, err = firstSecretsKey(st, dir); err != nil {
			st.Close()
			return nil, err
		}
	}
	if keys != nil {
		st.SetSecretsKeys(keys)
	}
	return st, nil
}

// firstSecretsKey makes the default key file DATA/secrets.key, as serve does
// on its first start, for a command run on a database that no server has
// tied to a key yet: "user add" before the first "serve" must seal the new
// account's VRF key (account.LoadVRFKey). Only when no key is configured at
// all (no VAULTDRIVE_SECRETS_KEY or VAULTDRIVE_SECRETS_KEY_FILE) and the
// database has no key check row: a database a server has already used keeps
// failing without its key, rather than getting a second one. CheckSecrets
// then writes the check row and refuses if anything in the database was
// sealed with another key, and the new file is removed again.
func firstSecretsKey(st *store.Store, dir string) (*store.SecretsKeys, error) {
	src := secretsKeySource(dir)
	if src.Env != "" || src.File != "" {
		return nil, nil
	}
	ctx := context.Background()
	checked, err := st.SecretsKeyChecked(ctx)
	if err != nil || checked {
		return nil, err
	}
	keys, created, err := store.LoadSecretsKeys(src, true)
	if err != nil {
		return nil, err
	}
	st.SetSecretsKeys(keys)
	if err := st.CheckSecrets(ctx); err != nil {
		st.SetSecretsKeys(nil)
		if created {
			_ = os.Remove(src.Path())
		}
		return nil, err
	}
	if created {
		fmt.Fprintf(os.Stderr, "made a new secrets key in %s: keep a copy apart from your backups (docs/backup-restore.md)\n", src.Path())
	}
	return keys, nil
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

// migrate shows the schema version, and with -apply brings it up to date
// (serve and every other command do that by themselves on start).
func migrate(args []string) error {
	if err := loadConfig(configPath(args)); err != nil {
		return err
	}
	fset := flag.NewFlagSet("migrate", flag.ExitOnError)
	fset.String("config", "", "KEY=VALUE config file (env VAULTDRIVE_CONFIG)")
	data := fset.String("data", envString("VAULTDRIVE_DATA", "./data"), "data directory (env VAULTDRIVE_DATA)")
	db := fset.String("db", envString("VAULTDRIVE_DB", ""), "metadata database: a postgres:// URL (env VAULTDRIVE_DB)")
	apply := fset.Bool("apply", false, "apply pending migrations instead of only listing them (take a backup first)")
	fset.Parse(args)

	all, err := store.Migrations()
	if err != nil {
		return err
	}
	if !*apply {
		// Look without changing anything: a read-only open runs no migration.
		if *db == "" {
			return errors.New("migrate: no database: set VAULTDRIVE_DB to the Postgres URL")
		}
		st, err := store.OpenPostgresReadOnly(*db)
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
