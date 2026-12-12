package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestLicenseCommands(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "signing.key")
	var out bytes.Buffer
	if err := licenseKeygen([]string{"-out", keyPath}, &out); err != nil {
		t.Fatal(err)
	}
	pub := regexp.MustCompile(`ed25519:[A-Za-z0-9+/=]+`).FindString(out.String())
	if pub == "" {
		t.Fatalf("keygen output: %s", out.String())
	}
	if fi, err := os.Stat(keyPath); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("key file: %v %v", fi, err)
	}
	if err := licenseKeygen([]string{"-out", keyPath}, &out); err == nil {
		t.Fatal("keygen overwrote a key")
	}

	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	lic := filepath.Join(dir, "acme.license")
	args := []string{"-key", keyPath, "-customer", "Acme", "-seats", "25", "-storage-gb", "500", "-expires", "2027-12-31", "-features", "sso, scim", "-out", lic}
	if err := licenseIssue(args, &out, now); err != nil {
		t.Fatal(err)
	}
	text, _ := os.ReadFile(lic)
	if !strings.Contains(string(text), "# Seats: 25") || !strings.Contains(string(text), "# Expires: 2028-01-01") {
		t.Fatalf("license file:\n%s", text)
	}
	out.Reset()
	if err := licenseVerify([]string{"-public-key", pub, lic}, &out, now); err != nil {
		t.Fatal(err)
	}
	if s := out.String(); !strings.Contains(s, "Customer: Acme") || !strings.Contains(s, "Seats: 25") || !strings.Contains(s, "Storage: 500 GiB") || !strings.Contains(s, "State now: active") {
		t.Fatalf("verify: %s", s)
	}
	// Grace, then read-only.
	out.Reset()
	licenseVerify([]string{"-public-key", pub, lic}, &out, time.Date(2028, 1, 15, 0, 0, 0, 0, time.UTC))
	if !strings.Contains(out.String(), "State now: grace") {
		t.Fatalf("in grace: %s", out.String())
	}
	out.Reset()
	licenseVerify([]string{"-public-key", pub, lic}, &out, time.Date(2028, 3, 1, 0, 0, 0, 0, time.UTC))
	if !strings.Contains(out.String(), "State now: read_only") {
		t.Fatalf("after grace: %s", out.String())
	}

	// Another key, an edited file, and bad arguments fail.
	other := filepath.Join(dir, "other.key")
	out.Reset()
	licenseKeygen([]string{"-out", other}, &out)
	otherPub := regexp.MustCompile(`ed25519:[A-Za-z0-9+/=]+`).FindString(out.String())
	if err := licenseVerify([]string{"-public-key", otherPub, lic}, &out, now); err == nil {
		t.Fatal("verified with the wrong key")
	}
	edited := filepath.Join(dir, "edited.license")
	os.WriteFile(edited, []byte(strings.Replace(string(text), "VDL1.e", "VDL1.f", 1)), 0o644)
	if err := licenseVerify([]string{"-public-key", pub, edited}, &out, now); err == nil {
		t.Fatal("verified an edited license")
	}
	for _, bad := range [][]string{
		{"-key", keyPath},
		{"-key", keyPath, "-customer", "A", "-days", "10", "-expires", "2027-01-01"},
		{"-key", keyPath, "-customer", "A", "-expires", "31/12/2027"},
		{"-key", keyPath, "-customer", "A", "-seats", "-1"},
		{"-key", lic, "-customer", "A"},
	} {
		if err := licenseIssue(bad, &out, now); err == nil {
			t.Fatalf("issued with %v", bad)
		}
	}
	if err := licenseCmd(nil); err == nil {
		t.Fatal("no subcommand")
	}
}
