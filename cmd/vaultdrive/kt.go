package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/naifqarni/vaultdrive/internal/kt"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// ktCTLogListCmd shows or imports the CT log list that the server serves to
// the web clients (internal/server/kt_ctlist.go, docs/key-transparency.md):
// the way to keep key transparency on for a server that cannot reach Google.
func ktCTLogListCmd(args []string, out io.Writer) error {
	if len(args) == 0 || (args[0] != "status" && args[0] != "import") {
		return fmt.Errorf("kt ct-log-list: status or import")
	}
	sub, args := args[0], args[1:]
	if err := loadConfig(configPath(args)); err != nil {
		return err
	}
	fs := flag.NewFlagSet("kt ct-log-list "+sub, flag.ContinueOnError)
	fs.SetOutput(out)
	fs.String("config", "", "KEY=VALUE config file (env VAULTDRIVE_CONFIG)")
	data := fs.String("data", envString("VAULTDRIVE_DATA", "./data"), "data directory (env VAULTDRIVE_DATA)")
	db := fs.String("db", envString("VAULTDRIVE_DB", ""), "metadata database: empty for SQLite in the data directory, or a postgres:// URL (env VAULTDRIVE_DB)")
	listPath := fs.String("list", "", "log_list.json, from https://www.gstatic.com/ct/log_list/v3/")
	sigPath := fs.String("sig", "", "log_list.sig, from the same place")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if sub == "import" && (*listPath == "" || *sigPath == "") {
		return fmt.Errorf("-list and -sig are required")
	}
	var list, sig []byte
	if sub == "import" {
		var err error
		if list, err = readCapped(*listPath, kt.MaxCTLogList); err != nil {
			return err
		}
		if sig, err = readCapped(*sigPath, kt.MaxCTLogListSignature); err != nil {
			return err
		}
	}
	st, err := openStore(*data, *db)
	if err != nil {
		return err
	}
	defer st.Close()
	if sub == "import" {
		info, err := server.ImportKTCTLogList(st, list, sig)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "imported CT log list %s of %s; the web clients use it until %s (running servers pick it up within 5 minutes)\n",
			info.Version, info.Timestamp.Format(time.RFC3339), info.Expires().Format(time.RFC3339))
		return nil
	}
	info, stored, source, ok, err := server.KTCTLogListStatus(st)
	if err != nil {
		return err
	}
	if !ok {
		fmt.Fprintln(out, "no CT log list: the web clients use the one built into them, and turn key transparency off 70 days after it was made")
		return nil
	}
	left := time.Until(info.Expires()).Round(time.Hour)
	fmt.Fprintf(out, "CT log list %s of %s (%s, stored %s)\nthe web clients use it until %s (%s from now)\n",
		info.Version, info.Timestamp.Format(time.RFC3339), source, stored.UTC().Format(time.RFC3339),
		info.Expires().Format(time.RFC3339), left)
	return nil
}

func readCapped(path string, limit int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, err
	}
	if len(b) > limit {
		return nil, fmt.Errorf("%s: too large", path)
	}
	return b, nil
}
