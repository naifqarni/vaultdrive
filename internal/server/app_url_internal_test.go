package server

import "testing"

// Links in emails name each app by its host label; a server reached by IP
// address keeps its address.
func TestAppURLFromKeepsIPAddresses(t *testing.T) {
	for _, c := range []struct{ base, want string }{
		{"https://drive.example.com", "https://account.example.com"},
		{"http://drive.vaultdrive.localhost:4188", "http://account.vaultdrive.localhost:4188"},
		{"http://192.168.1.5:8080", "http://192.168.1.5:8080"},
		{"http://127.0.0.1:4188/", "http://127.0.0.1:4188"},
		{"http://[::1]:8080", "http://[::1]:8080"},
	} {
		if got := appURLFrom(c.base, "account"); got != c.want {
			t.Errorf("appURLFrom(%q) = %q, want %q", c.base, got, c.want)
		}
	}
}
