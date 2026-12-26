package server_test

import (
	"crypto/sha256"
	"encoding/base64"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/server"
)

// frameAncestors is the frame-ancestors directive of a response's policy.
func frameAncestors(res *http.Response) string {
	for _, d := range strings.Split(res.Header.Get("Content-Security-Policy"), ";") {
		if d = strings.TrimSpace(d); strings.HasPrefix(d, "frame-ancestors ") {
			return d
		}
	}
	return ""
}

// The frame runs its own script alone: the HTML its parent sends cannot add one.
func TestChallengeFrameRunsOnlyItsScript(t *testing.T) {
	c, _ := newServerCfg(t, server.Config{})
	res, err := http.Get(c.base + "/api/challenge/v4/html")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	page := string(body)
	script := page[strings.Index(page, "<script>")+len("<script>") : strings.LastIndex(page, "</script>")]
	sum := sha256.Sum256([]byte(script))
	csp := res.Header.Get("Content-Security-Policy")
	if want := "script-src 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "';"; !strings.Contains(csp, want) {
		t.Errorf("CSP %q lacks %q", csp, want)
	}
	for _, d := range []string{"object-src 'none'", "base-uri 'none'"} {
		if !strings.Contains(csp, d) {
			t.Errorf("CSP %q lacks %q", csp, d)
		}
	}
	if strings.Count(page, "<script>") != 1 {
		t.Errorf("the frame has %d scripts that run; the policy allows one", strings.Count(page, "<script>"))
	}
}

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
		"drive.localhost:8080":   "frame-ancestors 'self' drive.localhost:8080 account.localhost:8080 calendar.localhost:8080",
		// A host whose first label is not an app's: its "siblings" are not
		// ours (drive.duckdns.org is anyone's; drive.com is someone else's).
		"vault.duckdns.org": "frame-ancestors 'self'",
		"example.com":       "frame-ancestors 'self'",
		"drive.com":         "frame-ancestors 'self'",
		"bad host;x.com":    "frame-ancestors 'self'",
		// An app host right under a public suffix: account.duckdns.org and
		// calendar.co.uk are whoever registers them.
		"drive.duckdns.org":     "frame-ancestors 'self'",
		"drive-api.duckdns.org": "frame-ancestors 'self'",
		"drive.co.uk":           "frame-ancestors 'self'",
		"drive.github.io:8443":  "frame-ancestors 'self'",
		"drive.vault.co.uk":     "frame-ancestors 'self' drive.vault.co.uk account.vault.co.uk calendar.vault.co.uk",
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
			if got := frameAncestors(res); got != want {
				t.Errorf("%s %s: CSP %q, want %q", host, v, got, want)
			}
			if strings.HasPrefix(want, "frame-ancestors 'self' ") {
				apps := strings.Fields(strings.TrimPrefix(want, "frame-ancestors 'self' "))
				if !strings.Contains(string(body), `<script type="application/json" id="apps">["`+strings.Join(apps, `","`)+`"]</script>`) {
					t.Errorf("%s %s: the frame's own list of parents is not %v", host, v, apps)
				}
			} else if !strings.Contains(string(body), `<script type="application/json" id="apps">null</script>`) {
				t.Errorf("%s %s: the frame accepts parents other than its own origin", host, v)
			}
			if !strings.Contains(string(body), "if (!ours(parentOrigin)) return;") {
				t.Errorf("%s: the frame does not check its parent's origin", v)
			}
		}
	}
}

// A server whose own domain is a public suffix's subdomain space, such as
// one configured as duckdns.org, still frames its apps: the configured
// domain is ours whatever the list says.
func TestChallengeFramePublicSuffixConfigured(t *testing.T) {
	c, _ := newServerCfg(t, server.Config{Domain: "duckdns.org"})
	req, _ := http.NewRequest("GET", c.base+"/api/challenge/v4/html", nil)
	req.Host = "drive.duckdns.org"
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	want := "frame-ancestors 'self' drive.duckdns.org account.duckdns.org calendar.duckdns.org"
	if got := frameAncestors(res); got != want {
		t.Fatalf("CSP %q, want %q", got, want)
	}
}

// The configured address domain's apex hosts the API in some deployments:
// its apps are under it. Unconfigured, an apex host gets only 'self'.
func TestChallengeFrameConfiguredDomain(t *testing.T) {
	c, _ := newServerCfg(t, server.Config{Domain: "example.com"})
	for host, want := range map[string]string{
		"example.com":       "frame-ancestors 'self' drive.example.com account.example.com calendar.example.com",
		"vault.example.com": "frame-ancestors 'self'",
		"other.com":         "frame-ancestors 'self'",
	} {
		req, _ := http.NewRequest("GET", c.base+"/api/challenge/v4/html", nil)
		req.Host = host
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if got := frameAncestors(res); got != want {
			t.Errorf("%s: CSP %q, want %q", host, got, want)
		}
	}
}
