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
// when there is one; only serve and "user add" (openStoreMakingKey) make a new key file.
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
	if keys != nil {
		st.SetSecretsKeys(keys)
	}
	return st, nil
}

// openStoreMakingKey is openStore for "user add", which may run before the
// first "serve" and
// must seal what they make (an account's VRF key, account.LoadVRFKey). With
// no key configured at all it makes DATA/secrets.key on the terms serve's
// first start uses (server.openSecrets): only while the database holds no
// value sealed with any key and no server has tied a key to it (the key
// check row). Otherwise the store is as openStore left it, and a value that
// needs sealing fails with the key it lacks named. The file is never
// removed again: once made, another process on the same data directory may
// already be sealing with it.
func openStoreMakingKey(dir, db string) (*store.Store, error) {
	st, err := openStore(dir, db)
	if err != nil || st.SecretsKeys() != nil {
		return st, err
	}
	src := secretsKeySource(dir)
	if src.Env != "" || src.File != "" {
		return st, nil
	}
	ctx := context.Background()
	if checked, err := st.SecretsKeyChecked(ctx); err != nil || checked {
		if err != nil {
			st.Close()
			return nil, err
		}
		return st, nil
	}
	if sealed, _, err := st.HasSealedSecrets(ctx); err != nil || sealed {
		if err != nil {
			st.Close()
			return nil, err
		}
		return st, nil
	}
	keys, created, err := store.LoadSecretsKeys(src, true)
	if err != nil {
		st.Close()
		return nil, err
	}
	st.SetSecretsKeys(keys)
	if created {
		fmt.Fprintf(os.Stderr, "made a new secrets key in %s for this database, as the first \"serve\" would. "+
			"If the server is to get its key from VAULTDRIVE_SECRETS_KEY or VAULTDRIVE_SECRETS_KEY_FILE, set it here too. "+
			"Keep a copy of the key apart from the backups, which leave it out (docs/backup-restore.md)\n", src.Path())
	}
	if err := st.CheckSecrets(ctx); err != nil {
		st.Close()
		return nil, err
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
