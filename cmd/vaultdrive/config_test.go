package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigPath(t *testing.T) {
	t.Setenv("VAULTDRIVE_CONFIG", "/from/env")
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"-config", "a.env"}, "a.env"},
		{[]string{"--config", "b.env", "-data", "x"}, "b.env"},
		{[]string{"-data", "x", "-config=c.env"}, "c.env"},
		{[]string{"-data", "x"}, "/from/env"},
	} {
		if got := configPath(tc.args); got != tc.want {
			t.Errorf("configPath(%q) = %q, want %q", tc.args, got, tc.want)
		}
	}
}

func TestLoadConfigPrecedence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vaultdrive.env")
	os.WriteFile(path, []byte(`# comment
VAULTDRIVE_DATA=/srv/data
export VAULTDRIVE_PUBLIC_URL="https://drive.example.com"
VAULTDRIVE_LISTEN = 0.0.0.0:9000
VAULTDRIVE_ALLOW_SIGNUP=true
`), 0o600)
	t.Setenv("VAULTDRIVE_LISTEN", "127.0.0.1:1234") // the environment wins over the file
	for _, k := range []string{"VAULTDRIVE_DATA", "VAULTDRIVE_PUBLIC_URL", "VAULTDRIVE_ALLOW_SIGNUP"} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
	if err := loadConfig(path); err != nil {
		t.Fatal(err)
	}
	if got := envString("VAULTDRIVE_DATA", "./data"); got != "/srv/data" {
		t.Errorf("data = %q", got)
	}
	if got := envString("VAULTDRIVE_PUBLIC_URL", ""); got != "https://drive.example.com" {
		t.Errorf("public url = %q (quotes should be removed)", got)
	}
	if got := envString("VAULTDRIVE_LISTEN", ""); got != "127.0.0.1:1234" {
		t.Errorf("listen = %q, the environment should win over the file", got)
	}
	if !envBool("VAULTDRIVE_ALLOW_SIGNUP", false) {
		t.Error("allow signup not read")
	}
	if got := envInt("VAULTDRIVE_SIGNUP_QUOTA_GB", 5); got != 5 {
		t.Errorf("unset quota = %d, want the default", got)
	}
}

func TestLoadConfigRejectsUnknownKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.env")
	os.WriteFile(path, []byte("VAULTDRIVE_PUBLICURL=https://x\n"), 0o600)
	err := loadConfig(path)
	if err == nil || !strings.Contains(err.Error(), "unknown setting VAULTDRIVE_PUBLICURL") {
		t.Fatalf("err = %v", err)
	}
}

// The example config shipped for docker compose must load cleanly.
func TestExampleConfigLoads(t *testing.T) {
	for _, k := range []string{"VAULTDRIVE_DATA", "VAULTDRIVE_LISTEN", "VAULTDRIVE_PUBLIC_URL", "VAULTDRIVE_HOST", "VAULTDRIVE_ALLOW_SIGNUP", "VAULTDRIVE_DOMAIN", "VAULTDRIVE_SIGNUP_QUOTA_GB", "VAULTDRIVE_QUOTA_GB", "VAULTDRIVE_DB", "POSTGRES_PASSWORD"} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
	if err := loadConfig("../../deploy/vaultdrive.env.example"); err != nil {
		t.Fatal(err)
	}
}

func TestParseProxies(t *testing.T) {
	if p, h, err := parseProxies("default"); err != nil || p != nil || h != nil {
		t.Fatalf("default: %v %v %v", p, h, err)
	}
	if p, h, err := parseProxies("none"); err != nil || p == nil || len(p) != 0 || h != nil {
		t.Fatalf("none: %v %v %v", p, h, err)
	}
	p, h, err := parseProxies("10.1.2.3, 172.18.0.0/16 ,::1")
	if err != nil || len(p) != 3 || p[0].String() != "10.1.2.3/32" || p[1].String() != "172.18.0.0/16" || p[2].String() != "::1/128" || h != nil {
		t.Fatalf("list: %v %v %v", p, h, err)
	}
	// Host names (a proxy container) and the keywords.
	p, h, err = parseProxies("caddy, loopback,private")
	if err != nil || len(h) != 1 || h[0] != "caddy" || len(p) != 6 || p[0].String() != "127.0.0.0/8" || p[2].String() != "10.0.0.0/8" {
		t.Fatalf("names: %v %v %v", p, h, err)
	}
	// Names alone still replace the default: loopback is not added.
	if p, h, err := parseProxies("vaultdrive-web"); err != nil || p == nil || len(p) != 0 || len(h) != 1 {
		t.Fatalf("one name: %v %v %v", p, h, err)
	}
	for _, bad := range []string{"10.0.0.0/33", "-caddy", "ca_ddy", "1.2.3"} {
		if _, _, err := parseProxies(bad); err == nil {
			t.Fatalf("%q was accepted", bad)
		}
	}
}

func TestParseSharedAddresses(t *testing.T) {
	got, err := parseSharedAddresses(" 203.0.113.7=400, 198.51.100.0/24=20 ,2001:db8::/48=50")
	if err != nil || len(got) != 3 {
		t.Fatalf("got %v, %v", got, err)
	}
	if got[0].Prefix.String() != "203.0.113.7/32" || got[0].People != 400 || got[1].Prefix.String() != "198.51.100.0/24" || got[2].People != 50 {
		t.Fatalf("got %v", got)
	}
	if got, err := parseSharedAddresses(""); err != nil || len(got) != 0 {
		t.Fatalf("empty: %v, %v", got, err)
	}
	if got, err := parseSharedAddresses("::ffff:203.0.113.0/120=5,::ffff:198.51.100.1=2"); err != nil || got[0].Prefix.String() != "203.0.113.0/24" || got[1].Prefix.String() != "198.51.100.1/32" {
		t.Fatalf("IPv4-mapped: %v, %v", got, err)
	}
	for _, bad := range []string{"::ffff:0.0.0.0/64=5", "203.0.113.7", "203.0.113.7=0", "203.0.113.7=many", "office=10", "203.0.113.7=1000000"} {
		if _, err := parseSharedAddresses(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestAdminAddrOnAllInterfaces(t *testing.T) {
	for addr, want := range map[string]bool{
		":8081":            true,
		"0.0.0.0:8081":     true,
		"[::]:8081":        true,
		"127.0.0.1:8081":   false,
		"172.30.81.2:8081": false,
		"localhost:8081":   false,
		"8081":             false,
	} {
		if got := adminAddrOnAllInterfaces(addr); got != want {
			t.Errorf("adminAddrOnAllInterfaces(%q) = %v, want %v", addr, got, want)
		}
	}
}
