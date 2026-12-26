package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"sort"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// secretsCmd looks after the secrets key that seals the server's secrets in
// the database (internal/store/secrets.go, docs/backup-restore.md):
//
//   - status: the keys this server has and how many values each sealed.
//   - rotate: with the key file, puts a new key first in it and re-seals
//     every value with it; with VAULTDRIVE_SECRETS_KEY, re-seals every value
//     with the first key listed (put a new one first). Older keys stay
//     listed, so older backups still open; drop one by hand once no backup
//     needs it.
//   - new-key: prints a fresh key for VAULTDRIVE_SECRETS_KEY.
func secretsCmd(args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: vaultdrive secrets status|rotate|new-key")
	}
	if args[0] == "new-key" {
		k, err := store.NewSecretsKey()
		if err != nil {
			return err
		}
		fmt.Fprintln(out, k)
		return nil
	}
	if args[0] != "status" && args[0] != "rotate" {
		return fmt.Errorf("vaultdrive secrets: unknown command %q (status, rotate or new-key)", args[0])
	}
	if err := loadConfig(configPath(args[1:])); err != nil {
		return err
	}
	fs := flag.NewFlagSet("secrets "+args[0], flag.ExitOnError)
	fs.String("config", "", "KEY=VALUE config file (env VAULTDRIVE_CONFIG)")
	data := fs.String("data", envString("VAULTDRIVE_DATA", "./data"), "data directory (env VAULTDRIVE_DATA)")
	db := fs.String("db", envString("VAULTDRIVE_DB", ""), "metadata database: empty for SQLite in the data directory, or a postgres:// URL (env VAULTDRIVE_DB)")
	fs.Parse(args[1:])
	st, err := openStore(*data, *db)
	if err != nil {
		return err
	}
	defer st.Close()
	src := secretsKeySource(*data)
	ctx := context.Background()
	if st.SecretsKeys() == nil {
		return fmt.Errorf("no secrets key: %s does not exist and VAULTDRIVE_SECRETS_KEY is not set (the server makes the key file on its first start)", src.Path())
	}
	if args[0] == "rotate" {
		if path := src.Path(); path != "" {
			keys, err := store.AddSecretsKeyToFile(path)
			if err != nil {
				return fmt.Errorf("secrets key %s: %w", path, err)
			}
			st.SetSecretsKeys(keys)
			fmt.Fprintf(out, "new key %s added first to %s\n", keys.CurrentID(), path)
		}
		n, err := st.RotateSecrets(ctx)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "re-sealed %d values with key %s\n", n, st.SecretsKeys().CurrentID())
		fmt.Fprintln(out, "copy the key file (or VAULTDRIVE_SECRETS_KEY) to every server on this database before starting them, and keep a copy away from the backups")
	}
	counts, err := st.SecretsStatus(ctx)
	if err != nil {
		return err
	}
	keys := st.SecretsKeys()
	fmt.Fprintf(out, "keys (%s): ", keys.Source)
	for i, id := range keys.IDs() {
		if i > 0 {
			fmt.Fprint(out, ", ")
		}
		fmt.Fprint(out, id)
		if i == 0 {
			fmt.Fprint(out, " (current)")
		}
	}
	fmt.Fprintln(out)
	ids := make([]string, 0, len(counts))
	for id := range counts {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		switch {
		case id == "":
			fmt.Fprintf(out, "in clear: %d values (the server seals them when it starts)\n", counts[id])
		case !keys.Has(id):
			fmt.Fprintf(out, "sealed with key %s, which is missing: %d values\n", id, counts[id])
		default:
			fmt.Fprintf(out, "sealed with key %s: %d values\n", id, counts[id])
		}
	}
	return nil
}
