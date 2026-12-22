package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// notInConfigFile are settings read from the environment only.
var notInConfigFile = map[string]bool{
	"VAULTDRIVE_CONFIG":   true, // names the config file
	"VAULTDRIVE_PASSWORD": true, // `user add`'s password, never kept in a file
	// One start only: left in a file they would turn an audit guard off for good.
	"VAULTDRIVE_AUDIT_ACCEPT_NEW_KEY": true,
	"VAULTDRIVE_AUDIT_ADOPT":          true,
}

// settingsInSource lists every VAULTDRIVE_* name a non-test Go file of the server quotes.
func settingsInSource(t *testing.T) []string {
	t.Helper()
	re := regexp.MustCompile(`"(VAULTDRIVE_[A-Z0-9_]*[A-Z0-9])"`)
	seen := map[string]bool{}
	for _, root := range []string{".", "../../internal"} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for _, m := range re.FindAllStringSubmatch(string(b), -1) {
				if !strings.HasPrefix(m[1], "VAULTDRIVE_TEST_") {
					seen[m[1]] = true
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	var out []string
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	if len(out) < 40 {
		t.Fatalf("found only %d settings in the source; is the scan broken?", len(out))
	}
	return out
}

// Every setting the server reads can be put in a config file (so one file configures a plain
// install as well as docker compose) and has a row in docs/configuration.md, the reference
// operators install from.
func TestEverySettingIsKnownAndDocumented(t *testing.T) {
	doc, err := os.ReadFile("../../docs/configuration.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range settingsInSource(t) {
		if !configKeys[k] && !notInConfigFile[k] {
			t.Errorf("%s is read by the server but a config file may not set it: add it to configKeys", k)
		}
		if !strings.Contains(string(doc), "`"+k+"`") {
			t.Errorf("%s is not described in docs/configuration.md", k)
		}
	}
	for k := range configKeys {
		if !strings.Contains(string(doc), "`"+k+"`") {
			t.Errorf("%s (configKeys) is not described in docs/configuration.md", k)
		}
	}
}

// The example settings files only name settings the server knows.
func TestExampleSettingsFilesUseKnownKeys(t *testing.T) {
	re := regexp.MustCompile(`(?m)^#?(VAULTDRIVE_[A-Z0-9_]+)=`)
	for _, file := range []string{"../../deploy/vaultdrive.env.example"} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range re.FindAllStringSubmatch(string(b), -1) {
			if !configKeys[m[1]] {
				t.Errorf("%s: unknown setting %s", file, m[1])
			}
		}
	}
}

// A config file that still sets a removed feature's setting starts the
// server; a typo still does not.
func TestConfigIgnoresRetiredKeys(t *testing.T) {
	path := t.TempDir() + "/vd.conf"
	if err := os.WriteFile(path, []byte("VAULTDRIVE_CHAT_SECRET=x\nVAULTDRIVE_LICENSE_FILE=/x\nVAULTDRIVE_NEXTCLOUD_URL=https://nc\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := loadConfig(path); err != nil {
		t.Fatalf("retired keys: %v", err)
	}
	if _, set := os.LookupEnv("VAULTDRIVE_CHAT_SECRET"); set {
		t.Error("a retired key was set in the environment")
	}
	if err := os.WriteFile(path, []byte("VAULTDRIVE_CHATT=x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := loadConfig(path); err == nil {
		t.Error("an unknown key was accepted")
	}
}
