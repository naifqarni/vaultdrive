package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/server"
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
	fs := flag.NewFlagSet("domains list", flag.ContinueOnError)
	fs.SetOutput(out)
	fs.String("config", "", "KEY=VALUE config file (env VAULTDRIVE_CONFIG)")
	data := fs.String("data", envString("VAULTDRIVE_DATA", "./data"), "data directory (env VAULTDRIVE_DATA)")
	db := fs.String("db", envString("VAULTDRIVE_DB", ""), "metadata database: empty for SQLite in the data directory, or a postgres:// URL (env VAULTDRIVE_DB)")
	asJSON := fs.Bool("json", false, `print {"Domains": [...]}, as GET /api/domains answers`)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("domains list: unexpected %q", fs.Arg(0))
	}
	st, err := openStore(*data, *db)
	if err != nil {
		return err
	}
	defer st.Close()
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
