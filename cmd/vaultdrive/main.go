// Command vaultdrive runs the end-to-end encrypted drive server.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/blobstore"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

const usage = `Usage:
  vaultdrive serve       [-config FILE] [-data DIR] [-db URL] [-blocks URL]
                         [-listen ADDR] [-public-url URL]
                         [-allow-signup] [-signup-quota-gb N] [-domain DOMAIN]
                         [-max-folder-children N] [-max-folder-depth N]
                         [-draft-ttl DURATION] [-gc-interval DURATION]
  vaultdrive user add    [-config FILE] [-data DIR] [-db URL] -name NAME -email EMAIL [-quota-gb N]
  vaultdrive backup      [-config FILE] [-data DIR] -out DIR
  vaultdrive healthcheck [-url URL]

Every flag can also be set with an environment variable named VAULTDRIVE_
plus the flag name in capitals with dashes as underscores (-public-url is
VAULTDRIVE_PUBLIC_URL), or in a KEY=VALUE config file named by -config or
VAULTDRIVE_CONFIG. Flags win over the environment, and the environment wins
over the file.

Storage (both default to files in the data directory; see docs/storage.md):
  -db       metadata database: empty for SQLite in DIR/drive.db, or a
            postgres:// URL.
  -blocks   encrypted file blocks: empty for DIR/blocks, a directory, or an
            S3-compatible bucket as
            s3://BUCKET/PREFIX?endpoint=HOST:PORT&region=R&path-style=1&insecure=1&create=1
            with credentials in VAULTDRIVE_S3_ACCESS_KEY_ID and
            VAULTDRIVE_S3_SECRET_ACCESS_KEY (or the usual AWS sources).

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
	case os.Args[1] == "backup":
		err = backup(os.Args[2:])
	case os.Args[1] == "healthcheck":
		err = healthcheck(os.Args[2:])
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
	if err := loadConfig(configPath(args)); err != nil {
		return err
	}
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	fs.String("config", "", "KEY=VALUE config file (env VAULTDRIVE_CONFIG)")
	data := fs.String("data", envString("VAULTDRIVE_DATA", "./data"), "data directory (env VAULTDRIVE_DATA)")
	db := fs.String("db", envString("VAULTDRIVE_DB", ""), "metadata database: empty for SQLite in the data directory, or a postgres:// URL (env VAULTDRIVE_DB)")
	blocks := fs.String("blocks", envString("VAULTDRIVE_BLOCKS", ""), "block store: empty for the data directory, a directory, or s3://BUCKET/PREFIX?endpoint=... (env VAULTDRIVE_BLOCKS)")
	listen := fs.String("listen", envString("VAULTDRIVE_LISTEN", "127.0.0.1:8080"), "listen address (env VAULTDRIVE_LISTEN)")
	publicURL := fs.String("public-url", envString("VAULTDRIVE_PUBLIC_URL", ""), "external base URL, e.g. https://drive.example.com (env VAULTDRIVE_PUBLIC_URL; default: taken from each request)")
	allowSignup := fs.Bool("allow-signup", envBool("VAULTDRIVE_ALLOW_SIGNUP", false), "let anyone who can reach the server create an account (env VAULTDRIVE_ALLOW_SIGNUP)")
	signupQuota := fs.Int64("signup-quota-gb", envInt("VAULTDRIVE_SIGNUP_QUOTA_GB", 5), "storage quota of a signed-up account in GiB (env VAULTDRIVE_SIGNUP_QUOTA_GB)")
	domain := fs.String("domain", envString("VAULTDRIVE_DOMAIN", ""), "domain of new addresses (env VAULTDRIVE_DOMAIN; default: the server's host name)")
	maxChildren := fs.Int("max-folder-children", int(envInt("VAULTDRIVE_MAX_FOLDER_CHILDREN", 0)), "most items one folder may hold (env VAULTDRIVE_MAX_FOLDER_CHILDREN; default 100000)")
	maxDepth := fs.Int("max-folder-depth", int(envInt("VAULTDRIVE_MAX_FOLDER_DEPTH", 0)), "deepest a file or folder may be nested (env VAULTDRIVE_MAX_FOLDER_DEPTH; default 100)")
	draftTTL := fs.Duration("draft-ttl", envDuration("VAULTDRIVE_DRAFT_TTL", server.DefaultDraftTTL), "delete upload drafts after this long without block activity (env VAULTDRIVE_DRAFT_TTL)")
	gcInterval := fs.Duration("gc-interval", envDuration("VAULTDRIVE_GC_INTERVAL", 10*time.Minute), "how often to clean up abandoned drafts and blocks (env VAULTDRIVE_GC_INTERVAL; 0 turns it off)")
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
	log.Info("listening", "addr", *listen, "data", *data, "db", st.Dialect, "blocks", fmt.Sprintf("%T", bs), "public_url", *publicURL, "allow_signup", *allowSignup)
	hs := &http.Server{Addr: *listen, Handler: srv, ReadHeaderTimeout: 30 * time.Second}

	// Stop cleanly on SIGTERM (docker stop) so the database is closed
	// after in-flight requests finish.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *gcInterval > 0 {
		go srv.RunGC(ctx, *gcInterval)
	}
	errc := make(chan error, 1)
	go func() { errc <- hs.ListenAndServe() }()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	log.Info("shutting down")
	sctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := hs.Shutdown(sctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// healthcheck asks a running server for its ping route. It exists so that
// the container image, which has no shell or curl, can have a HEALTHCHECK.
func healthcheck(args []string) error {
	fs := flag.NewFlagSet("healthcheck", flag.ExitOnError)
	def := "http://" + envString("VAULTDRIVE_LISTEN", "127.0.0.1:8080")
	def = strings.Replace(def, "://0.0.0.0:", "://127.0.0.1:", 1)
	def = strings.Replace(def, "://:", "://127.0.0.1:", 1)
	url := fs.String("url", def, "base URL of the server to check")
	fs.Parse(args)
	cl := &http.Client{Timeout: 5 * time.Second}
	resp, err := cl.Get(strings.TrimRight(*url, "/") + "/tests/ping")
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("ping answered %s", resp.Status)
	}
	return nil
}

func userAdd(args []string) error {
	if err := loadConfig(configPath(args)); err != nil {
		return err
	}
	fs := flag.NewFlagSet("user add", flag.ExitOnError)
	fs.String("config", "", "KEY=VALUE config file (env VAULTDRIVE_CONFIG)")
	data := fs.String("data", envString("VAULTDRIVE_DATA", "./data"), "data directory (env VAULTDRIVE_DATA)")
	db := fs.String("db", envString("VAULTDRIVE_DB", ""), "metadata database: empty for SQLite in the data directory, or a postgres:// URL (env VAULTDRIVE_DB)")
	name := fs.String("name", "", "login name")
	email := fs.String("email", "", "email address")
	quota := fs.Int64("quota-gb", envInt("VAULTDRIVE_QUOTA_GB", 100), "storage quota in GiB (env VAULTDRIVE_QUOTA_GB)")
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
