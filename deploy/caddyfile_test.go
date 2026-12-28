package deploy

import (
	"bufio"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store/pgtest"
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
	st := pgtest.Open(t)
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
	for _, page := range []string{"/", "/login", "/urls/abc", "/index.html", "/u/0/", "/trash", "/shared-urls", "/photos", "/devices", "/assets/app.js", "/office/vol/link", "/assets/office/editor.html", "/help", "/help/", "/help/ar/staff/sharing/", "/help/assets/help.css"} {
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

// snippet returns a Caddyfile snippet's block, "(name) {" to its closing brace.
func snippet(t *testing.T, file, name string) string {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	start := strings.Index(text, "("+name+") {")
	if start < 0 {
		t.Fatalf("%s has no (%s) snippet", file, name)
	}
	depth := 0
	for i := start; i < len(text); i++ {
		switch text[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return text[start : i+1]
			}
		}
	}
	t.Fatalf("%s: (%s) is not closed", file, name)
	return ""
}

// The office editor's headers (web/office/README.md, "Security") are the same everywhere it is
// served, and keep their essentials: nothing loaded from or sent to another host, no plugins'
// or analytics' hosts, and a frame-ancestors list.
func TestOfficeEditorHeadersAreTheSameEverywhere(t *testing.T) {
	want := snippet(t, "../web/Caddyfile", "office_headers")
	for _, file := range []string{"Caddyfile", "proxy/Caddyfile"} {
		if got := snippet(t, file, "office_headers"); got != want {
			t.Errorf("%s: (office_headers) differs from web/Caddyfile's:\n%s\nwant:\n%s", file, got, want)
		}
	}
	if got := snippet(t, "proxy/Caddyfile", "drive_frames"); got != snippet(t, "../web/Caddyfile", "drive_frames") {
		t.Errorf("proxy/Caddyfile: (drive_frames) differs from web/Caddyfile's")
	}
	for _, directive := range []string{
		"default-src 'none'", "connect-src 'self' blob: data:", "img-src 'self' blob: data:",
		"font-src 'self' blob: data:", "frame-src 'self' blob:", "worker-src 'self' blob:",
		"object-src 'none'", "form-action 'none'", "base-uri 'none'", "frame-ancestors 'self' {args[0]}",
	} {
		if !strings.Contains(want, directive) {
			t.Errorf("(office_headers) lacks %q", directive)
		}
	}
	csp := want[strings.Index(want, "Content-Security-Policy"):]
	csp = csp[:strings.Index(csp, "\n")]
	for _, field := range strings.Fields(csp) {
		if strings.Contains(field, "://") || strings.HasPrefix(field, "https:") || strings.HasPrefix(field, "http:") || strings.HasPrefix(field, "*") {
			t.Errorf("(office_headers) allows another host: %q", field)
		}
	}
	// The editor page carries the same policy in a <meta>, for servers that send none.
	page, err := os.ReadFile("../web/office/editor.html")
	if err != nil {
		t.Fatal(err)
	}
	meta := strings.TrimSuffix(strings.SplitN(strings.SplitN(csp, `"`, 2)[1], "; frame-ancestors", 2)[0], `"`)
	if !strings.Contains(string(page), `content="`+meta+`"`) {
		t.Errorf("web/office/editor.html: its <meta> policy differs from (office_headers):\n%s", meta)
	}
}

// Every site that serves the editor's files sends those headers with them.
func TestOfficeEditorFilesGetTheirHeaders(t *testing.T) {
	for _, file := range []string{"Caddyfile", "proxy/Caddyfile", "../web/Caddyfile"} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(string(b), "\n")
		for i, line := range lines {
			handle := strings.Contains(line, "handle /assets/office/*") || strings.Contains(line, "handle @officefiles")
			if !handle {
				continue
			}
			if !strings.Contains(strings.Join(lines[i+1:min(i+3, len(lines))], "\n"), "import office_headers") {
				t.Errorf("%s:%d: %q is not followed by `import office_headers`", file, i+1, strings.TrimSpace(line))
			}
		}
	}
}

// Caddy 2.10 and newer (built with Go 1.24+) negotiate the hybrid
// post-quantum key exchange X25519MLKEM768 by default; checked by hand with a
// Go client that offers only X25519MLKEM768 against Caddy 2.11.2. Keep the
// images on 2.10 or newer, and keep any `curves` override offering it
// (docs/crypto-cnsa.md, "Transport").
func TestCaddyOffersPostQuantumTLS(t *testing.T) {
	images := regexp.MustCompile(`(?m)^\s*(?:image:|FROM)\s+caddy:([0-9][^\s]*)`)
	for _, file := range []string{"compose.yaml", "proxy/compose.yaml", "../web/Dockerfile"} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range images.FindAllStringSubmatch(string(b), -1) {
			tag, _, _ := strings.Cut(m[1], "@") // caddy:2.11@sha256:... is pinned by digest
			v := strings.SplitN(strings.TrimSuffix(tag, "-alpine"), ".", 3)
			major, _ := strconv.Atoi(v[0])
			minor := 99 // caddy:2 follows the newest 2.x
			if len(v) > 1 {
				minor, _ = strconv.Atoi(v[1])
			}
			if major < 2 || (major == 2 && minor < 10) {
				t.Errorf("%s: caddy:%s predates post-quantum TLS by default (2.10)", file, m[1])
			}
		}
	}
	for _, file := range []string{"Caddyfile", "proxy/Caddyfile", "../web/Caddyfile"} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(b), "\n") {
			f := strings.Fields(line)
			if len(f) > 0 && f[0] == "curves" && !slices.Contains(f, "x25519mlkem768") {
				t.Errorf("%s: %q drops x25519mlkem768", file, strings.TrimSpace(line))
			}
		}
	}
}

// The help pages (web/help) are served on the Drive host at /help/ by every Caddyfile, with the
// same headers, and before the app's page fallback: /help/... must never answer with Drive's
// index.html, and a missing guide is a 404.
func TestHelpPagesAreServedEverywhere(t *testing.T) {
	headers := snippet(t, "../web/Caddyfile", "help_headers")
	pages := snippet(t, "../web/Caddyfile", "help_pages")
	roots := map[string]string{"../web/Caddyfile": "/srv/apps", "Caddyfile": "/srv/web", "proxy/Caddyfile": "/srv/web"}
	for file, root := range roots {
		if file != "../web/Caddyfile" {
			if got := snippet(t, file, "help_headers"); got != headers {
				t.Errorf("%s: (help_headers) differs from web/Caddyfile's:\n%s\nwant:\n%s", file, got, headers)
			}
			if got := snippet(t, file, "help_pages"); got != pages {
				t.Errorf("%s: (help_pages) differs from web/Caddyfile's:\n%s\nwant:\n%s", file, got, pages)
			}
		}
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		text := string(b)
		imp := "import help_pages " + root + "\n"
		at := strings.Index(text, imp)
		if at < 0 || strings.Count(text, "import help_pages ") != 1 {
			t.Errorf("%s: want exactly one %q", file, strings.TrimSpace(imp))
			continue
		}
		// The Drive app's page fallback comes after it, in the same route.
		route := strings.LastIndex(text[:at], "route {")
		if route < 0 || strings.Contains(text[route:at], "/index.html") || !strings.Contains(text[at:], "try_files {path} /index.html") {
			t.Errorf("%s: %q must come before the Drive page fallback, in its route", file, strings.TrimSpace(imp))
		}
		if api := strings.Index(text, "handle @api {"); api < 0 || api > at {
			t.Errorf("%s: the help pages must come after the API's handle", file)
		}
	}
	for _, want := range []string{"redir /help /help/ 308", "handle /help/* {", "root * {args[0]}", "import help_headers", "file_server"} {
		if !strings.Contains(pages, want) {
			t.Errorf("(help_pages) lacks %q", want)
		}
	}
	if strings.Contains(pages, "try_files") {
		t.Error("(help_pages) must not fall back to another page: a missing guide is a 404")
	}
	csp := headers[strings.Index(headers, "Content-Security-Policy"):]
	csp = csp[:strings.Index(csp, "\n")]
	for _, directive := range []string{"default-src 'none'", "style-src 'self'", "font-src 'self'", "img-src 'self'", "base-uri 'none'", "form-action 'none'", "frame-ancestors 'none'"} {
		if !strings.Contains(csp, directive) {
			t.Errorf("(help_headers) lacks %q", directive)
		}
	}
	for _, field := range strings.Fields(csp) {
		if strings.Contains(field, "://") || strings.HasPrefix(field, "http") || strings.HasPrefix(field, "*") || strings.Contains(field, "unsafe") || strings.Contains(field, "script-src") {
			t.Errorf("(help_headers) allows more than its own files: %q", field)
		}
	}
	for _, want := range []string{`X-Content-Type-Options "nosniff"`, `Referrer-Policy "no-referrer"`} {
		if !strings.Contains(headers, want) {
			t.Errorf("(help_headers) lacks %s", want)
		}
	}
	// Only an asset that exists is cached for long: a 404 under /help/assets/ (a page asking for
	// an asset another replica has not got yet, mid-upgrade) must be revalidated, not kept.
	for _, want := range []string{"@helpassets {\n\t\tpath /help/assets/*\n\t\tfile\n\t}", "@helppages not {\n\t\tpath /help/assets/*\n\t\tfile\n\t}", `header @helppages Cache-Control "no-cache"`} {
		if !strings.Contains(headers, want) {
			t.Errorf("(help_headers) lacks %q", want)
		}
	}
	docker, err := os.ReadFile("../web/Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"RUN node web/help/build.mjs --strict", "COPY --from=help /src/web/help/dist /srv/apps/help"} {
		if !strings.Contains(string(docker), want) {
			t.Errorf("web/Dockerfile lacks %q", want)
		}
	}
}

// The web apps' own headers (docs/security/README.md, G9; docs/security/web-headers.md) are the
// same in every Caddyfile and reach every app: HSTS, no sniffing, a browsing context group of
// their own, and a script policy (TestAppPolicy).
func TestAppHeadersEverywhere(t *testing.T) {
	want := snippet(t, "../web/Caddyfile", "app_headers")
	for _, s := range []string{`Strict-Transport-Security "max-age=31536000"`, `X-Content-Type-Options "nosniff"`,
		`Referrer-Policy "strict-origin-when-cross-origin"`, `Cross-Origin-Opener-Policy "same-origin"`,
		`Cross-Origin-Resource-Policy "same-site"`, `Permissions-Policy "camera=(), microphone=(), geolocation=()`,
		"header @appsibling +Content-Security-Policy", "header @appalone +Content-Security-Policy",
		// The fonts' CORS for the challenge frame (tools/drill/font-cors-test.sh runs it in Caddy).
		"@fontsibling expression `path('*.woff2', '*.woff', '*.ttf', '*.otf') && ",
		"{re.fonthost.1} + {re.fonthost.2} == {re.fontorigin.1} + {re.fontorigin.2}`",
		`header @fontsibling Access-Control-Allow-Origin "{http.request.header.Origin}"`, "header @fontfiles +Vary Origin"} {
		if !strings.Contains(want, s) {
			t.Errorf("(app_headers) lacks %q", s)
		}
	}
	for _, file := range []string{"Caddyfile", "proxy/Caddyfile"} {
		if got := snippet(t, file, "app_headers"); got != want {
			t.Errorf("%s: (app_headers) differs from web/Caddyfile's:\n%s\nwant:\n%s", file, got, want)
		}
	}
	// Where it is imported: the snippets that serve the apps.
	for file, snippets := range map[string][]string{
		"../web/Caddyfile": {"drive_site", "app", "office_site"},
		"Caddyfile":        {"vaultdrive_site"},
	} {
		for _, name := range snippets {
			if !strings.Contains(snippet(t, file, name), "\timport app_headers\n") {
				t.Errorf("%s: (%s) does not import app_headers", file, name)
			}
		}
	}
	b, err := os.ReadFile("proxy/Caddyfile")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), ":80 {\n\tencode zstd gzip\n\timport app_headers\n") {
		t.Error("proxy/Caddyfile: the :80 site does not import app_headers")
	}
	// drive_frames adds its frame-src (+), so that neither policy replaces the other.
	if !strings.Contains(snippet(t, "../web/Caddyfile", "drive_frames"), "+Content-Security-Policy") {
		t.Error("(drive_frames) replaces the apps' policy instead of adding to it")
	}
}

// Only an app or API host (drive.x, drive-api.x) has app siblings that may frame it: a host
// whose first label is not ours (vault.duckdns.org, example.com) gets frame-ancestors 'self'
// alone, or whoever registers drive.duckdns.org or drive.com could frame its pages, the API's
// challenge frame among them, and run script in our origin.
func TestAppHeadersSiblingsOnlyOfAppHosts(t *testing.T) {
	text := snippet(t, "../web/Caddyfile", "app_headers")
	find := func(prefix string) *regexp.Regexp {
		for _, line := range strings.Split(text, "\n") {
			if rest, ok := strings.CutPrefix(strings.TrimSpace(line), prefix); ok {
				return regexp.MustCompile(rest)
			}
		}
		t.Fatalf("(app_headers) has no %q line", prefix)
		return nil
	}
	// Organizations' API hosts (drive-api.acme.com) get them as the main domain's do.
	web, err := os.ReadFile("../web/Caddyfile")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(web), "\thandle {\n\t\timport api\n\t}") {
		t.Error("web/Caddyfile: a catch-all handle serves the API without app_headers")
	}
	sibling := find("@appsibling header_regexp appbase Host ")
	alone := find("@appalone not header_regexp Host ")
	for host, base := range map[string]string{
		"drive.example.com":      "example.com",
		"drive-api.example.com":  "example.com",
		"account.acme.test:8443": "acme.test",
		"docs-rts.example.com":   "example.com",
		"drive.localhost:8080":   "localhost",
		"vault.duckdns.org":      "",
		"example.com":            "",
		"drive.com":              "",
		"localhost":              "",
		"evildrive.example.com":  "",
	} {
		m := sibling.FindStringSubmatch(host)
		got := ""
		if m != nil {
			got = m[1]
		}
		if got != base {
			t.Errorf("%s: app siblings under %q, want %q", host, got, base)
		}
		if alone.MatchString(host) == (base == "") {
			t.Errorf("%s: 'self'-only policy %v, want %v", host, !alone.MatchString(host), base == "")
		}
	}
}

// Every upstream to vaultdrive hands it exactly one client address, the one Caddy resolved
// through its own trusted_proxies (header_up X-Forwarded-For {client_ip}). vaultdrive believes
// X-Forwarded-For only from the Caddy container (VAULTDRIVE_TRUSTED_PROXIES=caddy / web) and
// takes the last address in it; behind a front proxy Caddy would otherwise append the front
// proxy's address, and every client would share its rate limits and sign-in lockout.
func TestCaddyPassesOneClientAddressToVaultdrive(t *testing.T) {
	for _, file := range []string{"Caddyfile", "proxy/Caddyfile", "../web/Caddyfile"} {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(string(data), "\n")
		upstreams := 0
		for i, line := range lines {
			f := strings.Fields(line)
			if len(f) == 0 || (f[0] != "reverse_proxy" && f[0] != "forward_auth") || !strings.Contains(line, "vaultdrive:8080") {
				continue
			}
			upstreams++
			if f[len(f)-1] != "{" {
				t.Errorf("%s:%d: %q has no block with header_up X-Forwarded-For {client_ip}", file, i+1, strings.TrimSpace(line))
				continue
			}
			found := false
			for depth, j := 1, i+1; j < len(lines) && depth > 0; j++ {
				s := strings.TrimSpace(lines[j])
				if depth == 1 && strings.Join(strings.Fields(s), " ") == "header_up X-Forwarded-For {client_ip}" {
					found = true
				}
				// Placeholders ({client_ip}) open and close on the same line.
				depth += strings.Count(s, "{") - strings.Count(s, "}")
			}
			if !found {
				t.Errorf("%s:%d: %q does not set header_up X-Forwarded-For {client_ip}", file, i+1, strings.TrimSpace(line))
			}
		}
		if upstreams == 0 {
			t.Errorf("%s: no upstream to vaultdrive found", file)
		}
	}
	proxy, err := os.ReadFile("proxy/Caddyfile")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(proxy), "\t\ttrusted_proxies_strict\n") {
		t.Error("proxy/Caddyfile: trusted_proxies without trusted_proxies_strict lets a client choose its address with its own X-Forwarded-For")
	}
}

// appPolicies are the apps' two policies in web/Caddyfile: for a host with app siblings, and for one alone.
func appPolicies(t *testing.T) (sibling, alone map[string][]string) {
	t.Helper()
	text := snippet(t, "../web/Caddyfile", "app_headers")
	parse := func(prefix string) map[string][]string {
		i := strings.Index(text, prefix)
		if i < 0 {
			t.Fatalf("(app_headers) has no %q", prefix)
		}
		line := text[i+len(prefix):]
		line = line[:strings.Index(line, `"`)]
		out := map[string][]string{}
		for _, d := range strings.Split(line, ";") {
			f := strings.Fields(d)
			if len(f) == 0 {
				continue
			}
			if _, dup := out[f[0]]; dup {
				t.Errorf("%s names %s twice", prefix, f[0])
			}
			out[f[0]] = f[1:]
		}
		return out
	}
	return parse(`header @appsibling +Content-Security-Policy "`), parse(`header @appalone +Content-Security-Policy "`)
}

// The apps' Content-Security-Policy: their own scripts and WebAssembly only, inline scripts by
// hash alone, <object> for blob: alone, no other host to send data to, and the same policy on every host but
// for the app hosts it may frame and be framed by.
func TestAppPolicy(t *testing.T) {
	sibling, alone := appPolicies(t)
	exact := map[string]string{
		"default-src": "'self'",
		"style-src":   "'self' 'unsafe-inline'",
		"img-src":     "'self' blob: data:",
		"media-src":   "'self' blob: data:",
		"connect-src": "'self' blob: data:",
		"worker-src":  "'self' blob:",
		"object-src":  "blob:",
		"base-uri":    "'self'",
		"form-action": "'self'",
	}
	for name, p := range map[string]map[string][]string{"@appsibling": sibling, "@appalone": alone} {
		for d, want := range exact {
			if got := strings.Join(p[d], " "); got != want {
				t.Errorf("%s: %s is %q, want %q", name, d, got, want)
			}
		}
		script := p["script-src"]
		if len(script) < 2 || script[0] != "'self'" || script[1] != "'wasm-unsafe-eval'" {
			t.Errorf("%s: script-src %v does not start with 'self' 'wasm-unsafe-eval'", name, script)
		}
		for _, s := range script[2:] {
			if !strings.HasPrefix(s, "'sha256-") {
				t.Errorf("%s: script-src allows %s; only hashes may be added", name, s)
			}
		}
		for d, sources := range p {
			for _, s := range sources {
				if s == "*" || s == "'unsafe-eval'" || s == "https:" || s == "http:" || strings.Contains(s, "://") ||
					(s == "'unsafe-inline'" && d != "style-src") || (strings.HasPrefix(s, "*") && d != "frame-src") {
					t.Errorf("%s: %s allows %s", name, d, s)
				}
			}
		}
		if strings.Join(p["frame-src"], " ") != strings.Join(p["child-src"], " ") {
			t.Errorf("%s: child-src (older browsers' frame-src) differs from frame-src", name)
		}
		if p["frame-src"][0] != "'self'" || p["frame-ancestors"][0] != "'self'" {
			t.Errorf("%s: frame-src or frame-ancestors does not start with 'self'", name)
		}
	}
	// The same policy on both, but for the apps' own hosts.
	for d := range sibling {
		if d == "frame-src" || d == "child-src" || d == "frame-ancestors" || d == "font-src" {
			continue
		}
		if strings.Join(sibling[d], " ") != strings.Join(alone[d], " ") {
			t.Errorf("%s differs between @appsibling and @appalone", d)
		}
	}
	if len(sibling) != len(alone) {
		t.Errorf("@appsibling has %d directives, @appalone %d", len(sibling), len(alone))
	}
	b := "{re.appbase.1}{re.appbase.2}"
	if got := strings.Join(alone["frame-ancestors"], " "); got != "'self'" {
		t.Errorf("@appalone: frame-ancestors %q, want 'self' alone", got)
	}
	if got := strings.Join(alone["font-src"], " "); got != "'self' data:" {
		t.Errorf("@appalone: font-src %q, want 'self' data:", got)
	}
	if got, want := strings.Join(sibling["font-src"], " "), "'self' data: drive."+b+" account."+b+" calendar."+b; got != want {
		t.Errorf("@appsibling: font-src %q, want %q", got, want)
	}
	if got := strings.Join(alone["frame-src"], " "); got != "'self' blob: data:" {
		t.Errorf("@appalone: frame-src %q, want 'self' blob: data:", got)
	}
	if got, want := strings.Join(sibling["frame-ancestors"], " "), "'self' drive."+b+" account."+b+" calendar."+b; got != want {
		t.Errorf("@appsibling: frame-ancestors %q, want %q", got, want)
	}
	for _, s := range sibling["frame-src"][3:] {
		if !strings.HasSuffix(s, "."+b) || strings.HasPrefix(s, "*") {
			t.Errorf("@appsibling: frame-src allows %s, not one of the apps' own hosts", s)
		}
	}
}

// The pages with a policy of their own replace the apps' (Caddy's header without +), so the two
// do not add up to a looser or a broken one.
func TestOwnPoliciesReplaceTheApps(t *testing.T) {
	for _, file := range []string{"../web/Caddyfile", "Caddyfile", "proxy/Caddyfile"} {
		for _, name := range []string{"office_headers", "help_headers"} {
			if !strings.Contains(snippet(t, file, name), "\t\tContent-Security-Policy \"") {
				t.Errorf("%s: (%s) adds to the apps' policy instead of replacing it", file, name)
			}
		}
	}
}

// The fonts' CORS header (app_headers' @fontsibling) goes only to an app or API host under the
// font host's own domain and port: the challenge frame on <app>-api.<d> loads the app's fonts.
// The expression's two patterns are checked here as Caddy reads them (Go's regexp);
// tools/drill/font-cors-test.sh runs the whole matcher in Caddy.
func TestFontCORSOnlyForSiblings(t *testing.T) {
	text := snippet(t, "../web/Caddyfile", "app_headers")
	m := regexp.MustCompile(`header_regexp\('fonthost', 'Host', '([^']+)'\) && header_regexp\('fontorigin', 'Origin', '([^']+)'\)`).FindStringSubmatch(text)
	if m == nil {
		t.Fatal("(app_headers) has no @fontsibling Host and Origin patterns")
	}
	host, origin := regexp.MustCompile(m[1]), regexp.MustCompile(m[2])
	allowed := func(h, o string) bool {
		hm, om := host.FindStringSubmatch(h), origin.FindStringSubmatch(o)
		return hm != nil && om != nil && hm[1]+hm[2] == om[1]+om[2]
	}
	for _, c := range []struct {
		host, origin string
		want         bool
	}{
		{"account.example.com", "https://account-api.example.com", true},
		{"drive.acme.example.com", "https://drive-api.acme.example.com", true},
		{"calendar.localhost:8443", "http://calendar-api.localhost:8443", true},
		{"account.example.com", "https://account.example.com", true},
		{"account.example.com", "https://account-api.evil.com", false},
		{"account.example.com", "https://account-api.example.com.evil.com", false},
		{"account.example.com", "https://evil-api.example.com", false},
		{"account.example.com", "https://docs-api.example.com", false},
		{"account.localhost:8443", "http://account-api.localhost:9443", false},
		{"vault.example.com", "https://drive-api.example.com", false},
		{"account-api.example.com", "https://account-api.example.com", false},
		{"account.example.com", "null", false},
	} {
		if got := allowed(c.host, c.origin); got != c.want {
			t.Errorf("Host %s, Origin %s: CORS %v, want %v", c.host, c.origin, got, c.want)
		}
	}
}

// The office editor runs ONLYOFFICE with 'unsafe-inline' and 'unsafe-eval' on decrypted files,
// so it is served on Drive's own origin only where an operator turned that on for a host with
// no office.<domain>, and never on drive.<domain> (web/office/README.md, "Security"). Every
// same-origin copy goes through office_same_origin, which is the same in both files that have
// one, and web/Caddyfile, whose Drive hosts are all drive.<domain>, has none.
func TestOfficeEditorNotOnDrivesOriginByDefault(t *testing.T) {
	want := snippet(t, "Caddyfile", "office_same_origin")
	if got := snippet(t, "proxy/Caddyfile", "office_same_origin"); got != want {
		t.Errorf("proxy/Caddyfile: (office_same_origin) differs from deploy/Caddyfile's:\n%s\nwant:\n%s", got, want)
	}
	for _, need := range []string{
		"\"{$VAULTDRIVE_OFFICE_SAME_ORIGIN:off}\" != \"on\"",
		"header_regexp Host (?i)^drive\\.",
	} {
		if !strings.Contains(want, need) {
			t.Errorf("(office_same_origin) lacks %q", need)
		}
	}
	if strings.Count(want, "respond @") != 2 || strings.Count(want, " 404") != 2 {
		t.Errorf("(office_same_origin) must answer 404 to both its matchers:\n%s", want)
	}
	for _, file := range []string{"Caddyfile", "proxy/Caddyfile", "../web/Caddyfile"} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(string(b), "\n")
		for i, line := range lines {
			if !strings.Contains(line, `import office_headers "'self'"`) {
				continue
			}
			if file == "../web/Caddyfile" {
				t.Errorf("%s:%d: serves the office editor on Drive's own origin", file, i+1)
				continue
			}
			if i+1 >= len(lines) || strings.TrimSpace(lines[i+1]) != "import office_same_origin" {
				t.Errorf("%s:%d: the editor on Drive's own origin is not gated by `import office_same_origin`", file, i+1)
			}
		}
	}
}
