package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/naifqarni/vaultdrive/internal/license"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// licenseCmd makes signing keys and signs and checks license files
// (docs/licensing.md). It runs on the vendor's machine, not the server's:
// the private key never needs to be on a server.
func licenseCmd(args []string) error {
	if len(args) == 0 {
		return errors.New("license: want keygen, issue or verify")
	}
	switch args[0] {
	case "keygen":
		return licenseKeygen(args[1:], os.Stdout)
	case "issue":
		return licenseIssue(args[1:], os.Stdout, time.Now())
	case "verify":
		return licenseVerify(args[1:], os.Stdout, time.Now())
	}
	return fmt.Errorf("license: unknown command %q (want keygen, issue or verify)", args[0])
}

func licenseKeygen(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("license keygen", flag.ContinueOnError)
	path := fs.String("out", "", "write the private signing key to this file (it must not exist)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *path == "" {
		return errors.New("license keygen: -out is required")
	}
	pub, priv, err := license.GenerateKey()
	if err != nil {
		return err
	}
	f, err := os.OpenFile(*path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintln(f, license.FormatPrivateKey(priv)); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	fmt.Fprintf(out, "Private key written to %s. Keep it offline.\nPublic key (VAULTDRIVE_LICENSE_PUBLIC_KEY, or license.BuiltinKeys in release builds):\n%s\n",
		*path, license.FormatPublicKey(pub))
	return nil
}

func licenseIssue(args []string, out io.Writer, now time.Time) error {
	fs := flag.NewFlagSet("license issue", flag.ContinueOnError)
	keyPath := fs.String("key", "", "private signing key file from license keygen")
	customer := fs.String("customer", "", "the customer's name")
	org := fs.String("org", "", "organization ID the license is for; empty for the whole server (on-premises)")
	seats := fs.Int64("seats", 0, "users the license allows; 0 for no limit")
	storage := fs.Int64("storage-gb", 0, "storage in GiB that may be shared out; 0 for no limit")
	expires := fs.String("expires", "", "last day of the license, YYYY-MM-DD (UTC); it expires at the end of that day")
	days := fs.Int("days", 0, "or: the license runs this many days from now")
	grace := fs.Int("grace-days", license.DefaultGraceDays, "days the license keeps working after it expires, before read-only")
	features := fs.String("features", "", "comma-separated features (e.g. sso,scim); empty grants all")
	id := fs.String("id", "", "license ID; default: a new random one")
	path := fs.String("out", "", "write the license file here; default: standard output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *keyPath == "" || strings.TrimSpace(*customer) == "" {
		return errors.New("license issue: -key and -customer are required")
	}
	raw, err := os.ReadFile(*keyPath)
	if err != nil {
		return err
	}
	key, err := license.ParsePrivateKey(string(raw))
	if err != nil {
		return fmt.Errorf("%s: %w", *keyPath, err)
	}
	l := license.License{ID: *id, Customer: strings.TrimSpace(*customer), Org: strings.TrimSpace(*org),
		Seats: *seats, Storage: *storage << 30, Issued: now.Unix(), GraceDays: *grace}
	if l.ID == "" {
		l.ID = "lic_" + store.NewID()
	}
	switch {
	case *expires != "" && *days != 0:
		return errors.New("license issue: give -expires or -days, not both")
	case *expires != "":
		t, err := time.Parse(time.DateOnly, *expires)
		if err != nil {
			return fmt.Errorf("-expires: want YYYY-MM-DD: %w", err)
		}
		l.Expires = t.Add(24 * time.Hour).Unix()
	case *days > 0:
		l.Expires = now.Add(time.Duration(*days) * 24 * time.Hour).Unix()
	case *days < 0:
		return errors.New("-days cannot be negative")
	}
	for _, f := range strings.Split(*features, ",") {
		if f = strings.TrimSpace(f); f != "" {
			l.Features = append(l.Features, f)
		}
	}
	tok, err := license.Sign(l, key)
	if err != nil {
		return err
	}
	text := license.File(l, tok)
	if *path == "" {
		_, err = io.WriteString(out, text)
		return err
	}
	if err := os.WriteFile(*path, []byte(text), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(out, "License %s for %s written to %s\n", l.ID, l.Customer, *path)
	return nil
}

func licenseVerify(args []string, out io.Writer, now time.Time) error {
	fs := flag.NewFlagSet("license verify", flag.ContinueOnError)
	keys := fs.String("public-key", envString("VAULTDRIVE_LICENSE_PUBLIC_KEY", ""), "public keys to check against (env VAULTDRIVE_LICENSE_PUBLIC_KEY)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("license verify: give one license file")
	}
	trusted, _, err := license.TrustedKeys(*keys)
	if err != nil {
		return err
	}
	if len(trusted) == 0 {
		return errors.New("license verify: no public key to check against (-public-key)")
	}
	raw, err := os.ReadFile(fs.Arg(0))
	if err != nil {
		return err
	}
	l, err := license.Parse(string(raw), trusted)
	if err != nil {
		return err
	}
	scope := "the whole server"
	if l.Org != "" {
		scope = "organization " + l.Org
	}
	exp := "never"
	if l.Expires > 0 {
		exp = time.Unix(l.Expires, 0).UTC().Format(time.RFC3339) + fmt.Sprintf(", grace until %s", l.GraceEnds().UTC().Format(time.DateOnly))
	}
	fmt.Fprintf(out, "Valid license %s\nCustomer: %s\nFor: %s\nSeats: %d (0 is no limit)\nStorage: %d GiB (0 is no limit)\nExpires: %s\nState now: %s\n",
		l.ID, l.Customer, scope, l.Seats, l.Storage>>30, exp, l.State(now))
	return nil
}
