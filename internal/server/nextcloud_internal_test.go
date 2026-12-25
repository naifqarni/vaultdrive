package server

import (
	"net/netip"
	"testing"
)

// A server the person typed in names a sign-in page on its own host only;
// the operator's own server may name another, and nothing but a web
// address ever passes.
func TestNCSafeLoginURL(t *testing.T) {
	for _, tc := range []struct {
		login, base string
		typed, want bool
	}{
		{"https://cloud.example.com/login/v2/flow/a", "https://cloud.example.com", true, true},
		{"https://CLOUD.example.com/login", "https://cloud.example.com/nc", true, true},
		{"https://evil.example/login", "https://cloud.example.com", true, false},
		{"https://cloud.example.com.evil.example/login", "https://cloud.example.com", true, false},
		{"https://cloud.example.com/login", "http://10.0.0.5", false, true},
		{"http://cloud.example.com/login", "https://cloud.example.com", true, false},
		{"javascript:alert(1)", "https://cloud.example.com", false, false},
	} {
		if got := ncSafeLoginURL(tc.login, tc.base, tc.typed); got != tc.want {
			t.Errorf("ncSafeLoginURL(%q, %q, %v) = %v", tc.login, tc.base, tc.typed, got)
		}
	}
}

// Typed-in paths are joined as text: an escaped ? or # would cut the
// relayed path off.
func TestNCNormalizePlainPath(t *testing.T) {
	for raw, ok := range map[string]bool{
		"cloud.example.com":                              true,
		"https://cloud.example.com/nc/":                  true,
		"https://cloud.example.com/admin%23":             false,
		"https://cloud.example.com/a%3Fb":                false,
		"https://cloud.example.com/a%25b":                false,
		"https://cloud.example.com/a%20b":                false,
		"https://cloud.example.com/index.php/apps/files": true,
	} {
		if _, _, err := ncNormalize(raw); (err == nil) != ok {
			t.Errorf("ncNormalize(%q): err %v", raw, err)
		}
	}
}

// With private networks allowed, this machine, link-local (cloud metadata)
// and unspecified addresses stay out of reach.
func TestLANAddr(t *testing.T) {
	for a, want := range map[string]bool{
		"10.0.0.5": true, "192.168.1.2": true, "fd00::1": true, "8.8.8.8": true, "100.100.100.200": false, "0.1.2.3": false, "64:ff9b::7f00:1": false, "fd00:ec2::254": false,
		"127.0.0.1": false, "::1": false, "169.254.169.254": false, "fe80::1": false, "0.0.0.0": false, "::": false, "224.0.0.1": false,
	} {
		if got := lanAddr(netip.MustParseAddr(a)); got != want {
			t.Errorf("lanAddr(%s) = %v", a, got)
		}
	}
}
