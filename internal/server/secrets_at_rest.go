package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// openSecrets gives the store its secrets key (store/secrets.go) and seals
// the secrets still in clear, before anything reads them.
//
// With no key set and no key file, a new key file is made in the data
// directory (mode 0600), as the audit signing key is, unless the database
// already holds sealed values: then the key that sealed them is missing
// (a restore without it, or a second server not given the first one's
// key), and making another would only hide that, so the server refuses to
// start and says which key it needs.
func openSecrets(cfg Config, st *store.Store) error {
	ctx := context.Background()
	src := store.SecretsKeySource{Env: cfg.SecretsKey, File: cfg.SecretsKeyFile, DataDir: cfg.DataDir}
	if st.SecretsKeys() == nil {
		keys, _, err := store.LoadSecretsKeys(src, false)
		created := false
		if errors.Is(err, store.ErrNoSecretsKey) {
			sealed, ids, serr := st.HasSealedSecrets(ctx)
			if serr != nil {
				return serr
			}
			where := src.Path()
			if where == "" {
				return errors.New("secrets key: set VAULTDRIVE_SECRETS_KEY or a data directory to keep the key file in")
			}
			if sealed {
				return fmt.Errorf("secrets key: %s is missing, but the database holds secrets sealed with key %s; "+
					"put that key file there (backups leave it out: it is kept separately, see docs/backup-restore.md) "+
					"or set VAULTDRIVE_SECRETS_KEY", where, strings.Join(ids, ", "))
			}
			keys, created, err = store.LoadSecretsKeys(src, true)
		}
		if err != nil {
			return err
		}
		st.SetSecretsKeys(keys)
		if created {
			cfg.Logger.Info("secrets key: made a new one; keep a copy away from the database and its backups, which leave it out",
				"path", keys.Source, "key", keys.CurrentID())
		}
	}
	if path := src.Path(); path != "" {
		if fi, err := os.Stat(path); err == nil && fi.Mode().Perm()&0o077 != 0 {
			cfg.Logger.Warn("secrets key: others can read the key file; it should be mode 0600", "path", path, "mode", fi.Mode().Perm().String())
		}
	}
	n, err := st.SealSecrets(ctx)
	if err != nil {
		return err
	}
	if n > 0 {
		cfg.Logger.Info("secrets key: sealed secrets that were in clear", "values", n, "key", st.SecretsKeys().CurrentID())
	}
	return nil
}
