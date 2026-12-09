// Command vaultdrive runs the end-to-end encrypted drive server.
package main

import (
	"bufio"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

const usage = `Usage:
  vaultdrive serve    [-data DIR] [-listen ADDR] [-public-url URL]
                      [-allow-signup] [-signup-quota-gb N] [-domain DOMAIN]
                      [-session-recovery-delay DURATION]
  vaultdrive user add [-data DIR] -name NAME -email EMAIL [-quota-gb N]
  vaultdrive user disable-2fa [-data DIR] -name NAME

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
	case os.Args[1] == "user" && len(os.Args) > 2 && os.Args[2] == "disable-2fa":
		err = userDisable2FA(os.Args[3:])
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func openStore(dir string) (*store.Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return store.Open(dir)
}

func serve(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	data := fs.String("data", "./data", "data directory")
	listen := fs.String("listen", "127.0.0.1:8080", "listen address")
	publicURL := fs.String("public-url", "", "external base URL, e.g. https://drive.example.com (default: taken from each request)")
	allowSignup := fs.Bool("allow-signup", false, "let anyone who can reach the server create an account")
	signupQuota := fs.Int64("signup-quota-gb", 5, "storage quota of a signed-up account in GiB")
	domain := fs.String("domain", "", "domain of new addresses (default: the server's host name)")
	recoveryDelay := fs.Duration("session-recovery-delay", 72*time.Hour, "wait before a signed-in session that started account recovery may set a new password")
	fs.Parse(args)

	st, err := openStore(*data)
	if err != nil {
		return err
	}
	defer st.Close()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	srv, err := server.New(server.Config{
		DataDir: *data, PublicURL: *publicURL, Logger: log,
		AllowSignup: *allowSignup, SignupQuota: *signupQuota << 30, Domain: *domain,
		SessionRecoveryDelay: *recoveryDelay,
	}, st)
	if err != nil {
		return err
	}
	log.Info("listening", "addr", *listen, "data", *data)
	hs := &http.Server{Addr: *listen, Handler: srv, ReadHeaderTimeout: 30 * time.Second}
	return hs.ListenAndServe()
}

func userAdd(args []string) error {
	fs := flag.NewFlagSet("user add", flag.ExitOnError)
	data := fs.String("data", "./data", "data directory")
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
	st, err := openStore(*data)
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

// userDisable2FA removes every second factor of a user who lost theirs.
func userDisable2FA(args []string) error {
	fs := flag.NewFlagSet("user disable-2fa", flag.ExitOnError)
	data := fs.String("data", "./data", "data directory")
	name := fs.String("name", "", "login name")
	fs.Parse(args)
	if *name == "" {
		return fmt.Errorf("-name is required")
	}
	st, err := openStore(*data)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := server.DisableTwoFactor(st, *name); err != nil {
		return err
	}
	fmt.Println("two-factor authentication disabled for", *name)
	return nil
}
