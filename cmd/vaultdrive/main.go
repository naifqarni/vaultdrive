// Command vaultdrive runs the end-to-end encrypted drive server.
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/blobstore"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

const usage = `Usage:
  vaultdrive serve    [-data DIR] [-db URL] [-blocks URL] [-listen ADDR] [-public-url URL]
                      [-allow-signup] [-signup-quota-gb N] [-domain DOMAIN]
                      [-draft-ttl DURATION] [-gc-interval DURATION]
  vaultdrive user add [-data DIR] [-db URL] -name NAME -email EMAIL [-quota-gb N]

Storage (both default to files in the data directory):
  -db       metadata database: empty for SQLite in DIR/drive.db, or a
            postgres:// URL. Default: $VAULTDRIVE_DB.
  -blocks   encrypted file blocks: empty for DIR/blocks, a directory, or an
            S3-compatible bucket as
            s3://BUCKET/PREFIX?endpoint=HOST:PORT&region=R&path-style=1&insecure=1&create=1
            with credentials in VAULTDRIVE_S3_ACCESS_KEY_ID and
            VAULTDRIVE_S3_SECRET_ACCESS_KEY (or the usual AWS sources).
            Default: $VAULTDRIVE_BLOCKS.

"user add" reads the password from the VAULTDRIVE_PASSWORD environment
variable, or from standard input when it is not set.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	var err error
	switch {
	case os.Args[1] == "serve":
		err = serve(os.Args[2:])
	case os.Args[1] == "user" && len(os.Args) > 2 && os.Args[2] == "add":
		err = userAdd(os.Args[3:])
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func openStore(dir, db string) (*store.Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return store.OpenURL(db, dir)
}

func serve(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	data := fs.String("data", "./data", "data directory")
	db := fs.String("db", os.Getenv("VAULTDRIVE_DB"), "metadata database: empty for SQLite in the data directory, or a postgres:// URL")
	blocks := fs.String("blocks", os.Getenv("VAULTDRIVE_BLOCKS"), "block store: empty for the data directory, a directory, or s3://BUCKET/PREFIX?endpoint=...")
	listen := fs.String("listen", "127.0.0.1:8080", "listen address")
	publicURL := fs.String("public-url", "", "external base URL, e.g. https://drive.example.com (default: taken from each request)")
	allowSignup := fs.Bool("allow-signup", false, "let anyone who can reach the server create an account")
	signupQuota := fs.Int64("signup-quota-gb", 5, "storage quota of a signed-up account in GiB")
	domain := fs.String("domain", "", "domain of new addresses (default: the server's host name)")
	maxChildren := fs.Int("max-folder-children", 0, "most items one folder may hold (default 100000)")
	maxDepth := fs.Int("max-folder-depth", 0, "deepest a file or folder may be nested (default 100)")
	draftTTL := fs.Duration("draft-ttl", server.DefaultDraftTTL, "delete upload drafts after this long without block activity")
	gcInterval := fs.Duration("gc-interval", 10*time.Minute, "how often to clean up abandoned drafts and blocks")
	fs.Parse(args)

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
	srv, err := server.New(server.Config{
		DataDir: *data, Blocks: bs, PublicURL: *publicURL, Logger: log,
		AllowSignup: *allowSignup, SignupQuota: *signupQuota << 30, Domain: *domain,
		MaxFolderChildren: *maxChildren, MaxFolderDepth: *maxDepth,
		DraftTTL: *draftTTL,
	}, st)
	if err != nil {
		return err
	}
	if *gcInterval > 0 {
		go srv.RunGC(context.Background(), *gcInterval)
	}
	log.Info("listening", "addr", *listen, "data", *data, "db", st.Dialect, "blocks", fmt.Sprintf("%T", bs))
	hs := &http.Server{Addr: *listen, Handler: srv, ReadHeaderTimeout: 30 * time.Second}
	return hs.ListenAndServe()
}

func userAdd(args []string) error {
	fs := flag.NewFlagSet("user add", flag.ExitOnError)
	data := fs.String("data", "./data", "data directory")
	db := fs.String("db", os.Getenv("VAULTDRIVE_DB"), "metadata database: empty for SQLite in the data directory, or a postgres:// URL")
	name := fs.String("name", "", "login name")
	email := fs.String("email", "", "email address")
	quota := fs.Int64("quota-gb", 100, "storage quota in GiB")
	fs.Parse(args)

	password := os.Getenv("VAULTDRIVE_PASSWORD")
	if password == "" {
		fmt.Fprint(os.Stderr, "Password: ")
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return fmt.Errorf("read password: %w", err)
		}
		password = strings.TrimRight(line, "\r\n")
	}
	st, err := openStore(*data, *db)
	if err != nil {
		return err
	}
	defer st.Close()
	id, err := account.Create(st, account.Params{Name: *name, Email: *email, Password: []byte(password), MaxSpace: *quota << 30})
	if err != nil {
		return err
	}
	fmt.Println("created user", id)
	return nil
}
