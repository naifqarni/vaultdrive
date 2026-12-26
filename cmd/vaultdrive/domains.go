package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// domainsList prints every organization's web address and its hosts, for
// the script that issues their certificates (deploy/proxy/customer-certs.sh).
// It reads the database on the server itself, as the other maintenance
// commands do, so the script needs no operator account or token: whoever
// can run it can already read the database. It prints names only.
func domainsList(args []string, out io.Writer) error {
	if err := loadConfig(configPath(args)); err != nil {
		return err
	}
	flags := flag.NewFlagSet("domains list", flag.ContinueOnError)
	flags.SetOutput(out)
	flags.String("config", "", "KEY=VALUE config file (env VAULTDRIVE_CONFIG)")
	data := flags.String("data", envString("VAULTDRIVE_DATA", "./data"), "data directory (env VAULTDRIVE_DATA)")
	db := flags.String("db", envString("VAULTDRIVE_DB", ""), "metadata database: empty for SQLite in the data directory, or a postgres:// URL (env VAULTDRIVE_DB)")
	asJSON := flags.Bool("json", false, `print {"Domains": [...]}, as GET /api/domains answers`)
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("domains list: unexpected %q", flags.Arg(0))
	}
	// Read only: a list must never make a database where none is (a wrong
	// -data would then list nothing, quietly), nor migrate the server's
	// database before the server does.
	var st *store.Store
	var err error
	if strings.HasPrefix(*db, "postgres://") || strings.HasPrefix(*db, "postgresql://") {
		st, err = store.OpenPostgresReadOnly(*db)
	} else if *db == "" || *db == "sqlite" {
		st, err = store.OpenReadOnly(*data)
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("domains list: no database in %s (set -data, VAULTDRIVE_DATA or -config)", *data)
		}
	} else {
		return fmt.Errorf("domains list: -db must be empty, sqlite or a postgres:// URL")
	}
	if err != nil {
		return err
	}
	defer st.Close()
	if pending, err := st.Pending(); err != nil {
		return err
	} else if len(pending) > 0 {
		return fmt.Errorf("domains list: the database is %d migrations behind this binary; start the server with it first", len(pending))
	}
	list, err := server.ListDomains(context.Background(), st)
	if err != nil {
		return err
	}
	if *asJSON {
		return json.NewEncoder(out).Encode(map[string]any{"Domains": list})
	}
	if len(list) == 0 {
		fmt.Fprintln(out, "no organization has a web address")
	}
	for _, d := range list {
		state := "waiting for DNS"
		if d.Verified {
			state = "verified"
		}
		fmt.Fprintf(out, "%s\t%s\t%s\t%s\n", d.Domain, state, d.Organization, strings.Join(d.Hosts, " "))
	}
	return nil
}
