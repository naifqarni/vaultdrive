package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/naifqarni/vaultdrive/internal/server"
)

// The operator commands manage the admin panel's operator accounts from the
// server itself (docs/admin.md, "Operators"). They need the database, so
// they are also the way back in when every operator is locked out.
func operatorCmd(args []string, out io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("operator: add, reset, disable, enable, list or verify-log")
	}
	sub, args := args[0], args[1:]
	if err := loadConfig(configPath(args)); err != nil {
		return err
	}
	fs := flag.NewFlagSet("operator "+sub, flag.ContinueOnError)
	fs.SetOutput(out)
	fs.String("config", "", "KEY=VALUE config file (env VAULTDRIVE_CONFIG)")
	data := fs.String("data", envString("VAULTDRIVE_DATA", "./data"), "data directory (env VAULTDRIVE_DATA)")
	db := fs.String("db", envString("VAULTDRIVE_DB", ""), "metadata database: empty for SQLite in the data directory, or a postgres:// URL (env VAULTDRIVE_DB)")
	name := fs.String("name", "", "operator name")
	if err := fs.Parse(args); err != nil {
		return err
	}
	needName := sub == "add" || sub == "reset" || sub == "disable" || sub == "enable"
	if needName && *name == "" {
		return fmt.Errorf("-name is required")
	}
	if !needName && sub != "list" && sub != "verify-log" {
		return fmt.Errorf("operator: unknown command %q", sub)
	}
	st, err := openStore(*data, *db)
	if err != nil {
		return err
	}
	defer st.Close()
	user := os.Getenv("SUDO_USER")
	if user == "" {
		user = os.Getenv("USER")
	}
	switch sub {
	case "add", "reset":
		f := server.AddOperator
		if sub == "reset" {
			f = server.ResetOperator
		}
		code, err := f(st, *name, user)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Setup code for %s (valid for 24 hours, works once):\n\n  %s\n\n", *name, code)
		fmt.Fprintln(out, "Give it to them. In the admin panel they choose Set up an account, enter it,")
		fmt.Fprintln(out, "choose a password and add the account to an authenticator app.")
	case "disable", "enable":
		if err := server.SetOperatorDisabled(st, *name, user, sub == "disable"); err != nil {
			return err
		}
		fmt.Fprintf(out, "operator %s %sd\n", *name, sub)
	case "list":
		list, err := server.ListOperators(context.Background(), st)
		if err != nil {
			return err
		}
		if len(list) == 0 {
			fmt.Fprintln(out, "no operators yet; vaultdrive operator add -name NAME makes one")
		}
		for _, o := range list {
			last := "never signed in"
			if o.LastSignIn > 0 {
				last = "last sign-in " + time.Unix(o.LastSignIn, 0).UTC().Format(time.RFC3339)
			}
			fmt.Fprintf(out, "%-24s %-9s %s\n", o.Name, o.Status, last)
		}
	case "verify-log":
		c, err := server.VerifyOperatorLog(context.Background(), st)
		if err != nil {
			return err
		}
		if !c.Intact {
			return fmt.Errorf("the operator log is broken at entry %d: %s", c.BrokenAt, c.Problem)
		}
		fmt.Fprintf(out, "operator log intact: %d entries, head %d %s\n", c.Entries, c.HeadSeq, c.HeadHash)
	}
	return nil
}
