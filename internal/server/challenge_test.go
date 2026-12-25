package server_test

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/server"
)

// The challenge frame renders HTML its parent sends, in the API's origin,
// which on drive.<domain>/api is Drive's own: only the web apps may embed
// it, or any site could frame it and run script as Drive.
func TestChallengeFrameOnlyForTheApps(t *testing.T) {
	c, _ := newServerCfg(t, server.Config{})
	for host, want := range map[string]string{
		"drive.example.com":      "frame-ancestors 'self' drive.example.com account.example.com calendar.example.com",
		"drive-api.example.com":  "frame-ancestors 'self' drive.example.com account.example.com calendar.example.com",
		"account.acme.test:8443": "frame-ancestors 'self' drive.acme.test:8443 account.acme.test:8443 calendar.acme.test:8443",
		"localhost:8080":         "frame-ancestors 'self'",
		"bad host;x.com":         "frame-ancestors 'self'",
	} {
		for _, v := range []string{"v4", "v5"} {
			req, _ := http.NewRequest("GET", c.base+"/api/challenge/"+v+"/html?Name=x", nil)
			req.Host = host
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(res.Body)
			res.Body.Close()
			if res.StatusCode == http.StatusBadRequest && strings.Contains(host, " ") {
				continue // Go's client or server refuses the host itself
			}
			if got := res.Header.Get("Content-Security-Policy"); got != want {
				t.Errorf("%s %s: CSP %q, want %q", host, v, got, want)
			}
			if !strings.Contains(string(body), "if (!ours(parentOrigin)) return;") {
				t.Errorf("%s: the frame does not check its parent's origin", v)
			}
		}
	}
}
