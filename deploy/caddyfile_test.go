package deploy

import (
	"bufio"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// apiPrefixes reads the paths of the @api matcher in the Caddyfile. A path
// ending in * is a prefix; any other is an exact match, as in Caddy.
func apiPrefixes(t *testing.T) []string {
	t.Helper()
	return apiPrefixesOf(t, "Caddyfile")
}

func apiPrefixesOf(t *testing.T, file string) []string {
	t.Helper()
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) > 2 && fields[0] == "@api" && fields[1] == "path" {
			return fields[2:]
		}
	}
	t.Fatalf("no `@api path ...` line in %s", file)
	return nil
}

// web/Caddyfile (the vaultdrive-web image) serves the API on the Drive host
// with the same matcher, so the route tests above cover it too.
func TestWebCaddyfileForwardsSameRoutes(t *testing.T) {
	want := strings.Join(apiPrefixes(t), " ")
	if got := strings.Join(apiPrefixesOf(t, "../web/Caddyfile"), " "); got != want {
		t.Fatalf("web/Caddyfile @api matcher differs from deploy/Caddyfile:\n web:    %s\n deploy: %s", got, want)
	}
}

func proxied(prefixes []string, path string) bool {
	for _, p := range prefixes {
		if pre, ok := strings.CutSuffix(p, "*"); ok && strings.HasPrefix(path, pre) || p == path {
			return true
		}
	}
	return false
}

// Every route the server registers must reach it through Caddy. Without
// this, a new route would work in the tests and answer with the web
// client's index.html in production.
func TestCaddyForwardsServerRoutes(t *testing.T) {
	prefixes := apiPrefixes(t)
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := server.New(server.Config{DataDir: dir}, st)
	if err != nil {
		t.Fatal(err)
	}
	if len(srv.Routes()) == 0 {
		t.Fatal("server registered no routes")
	}
	internal := 0
	for _, r := range srv.Routes() {
		_, path, _ := strings.Cut(r, " ")
		// Routes under /internal/ are for the proxy itself (Caddy's
		// on-demand TLS question) and must not be reachable from outside.
		if strings.HasPrefix(path, "/internal/") {
			internal++
			if proxied(prefixes, path) {
				t.Errorf("internal route %q is forwarded by the @api matcher in deploy/Caddyfile", r)
			}
			continue
		}
		if !proxied(prefixes, path) {
			t.Errorf("route %q is not forwarded by the @api matcher in deploy/Caddyfile", r)
		}
		if !proxied(prefixes, "/api"+path) {
			t.Errorf("route %q is not forwarded under /api", r)
		}
	}
	if internal == 0 {
		t.Error("no /internal/ route found; the on-demand TLS check (GET /internal/tls/ask) is missing")
	}
}

// Caddy asks the server before it gets a certificate for a host it has no
// site for (organizations' custom domains), at a route it does not forward.
func TestCaddyOnDemandTLSAsksTheServer(t *testing.T) {
	b, err := os.ReadFile("Caddyfile")
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	for _, want := range []string{"ask http://vaultdrive:8080/internal/tls/ask", "https:// {", "on_demand\n", "import vaultdrive_site"} {
		if !strings.Contains(text, want) {
			t.Errorf("deploy/Caddyfile lacks %q", want)
		}
	}
	if strings.Count(text, "import vaultdrive_site") != 2 {
		t.Error("the main site and the on-demand site must serve the same snippet")
	}
}

// Every route a client is known to call should reach the server too, so that
// implementing one later needs no proxy change.
func TestCaddyForwardsInventoryRoutes(t *testing.T) {
	prefixes := apiPrefixes(t)
	files, _ := filepath.Glob("../docs/inventory/*-api.txt")
	if len(files) == 0 {
		t.Fatal("no inventory files found")
	}
	for _, file := range files {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(b), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			_, path, ok := strings.Cut(line, " ")
			if !ok || !strings.HasPrefix(path, "/") {
				continue
			}
			if !proxied(prefixes, path) {
				t.Errorf("%s: %q is not forwarded by deploy/Caddyfile", filepath.Base(file), line)
			}
		}
	}
}

// The web client's pages must not be swallowed by the API matcher.
func TestCaddyLeavesWebPagesAlone(t *testing.T) {
	prefixes := apiPrefixes(t)
	for _, page := range []string{"/", "/login", "/urls/abc", "/index.html", "/u/0/", "/trash", "/shared-urls", "/photos", "/devices", "/assets/app.js", "/office/vol/link", "/assets/office/editor.html"} {
		if proxied(prefixes, page) {
			t.Errorf("web page %q would be forwarded to the API", page)
		}
	}
}

// The behind-a-proxy Caddyfile forwards at least what the main one does.
func TestProxyCaddyfileForwardsTheSameRoutes(t *testing.T) {
	proxy := apiPrefixesOf(t, "proxy/Caddyfile")
	for _, p := range apiPrefixes(t) {
		if !slices.Contains(proxy, p) {
			t.Errorf("%q is in the @api matcher of deploy/Caddyfile but not deploy/proxy/Caddyfile", p)
		}
	}
}
