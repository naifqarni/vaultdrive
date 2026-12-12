package deploy

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The landing page for organizations (web/landing) is served by web/Caddyfile
// under a strict content security policy: it may load only its own files, and
// every text it shows in English has an Arabic version.

const landingDir = "../web/landing"

func readLanding(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(landingDir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestLandingPageLoadsOnlyItsOwnFiles(t *testing.T) {
	html := readLanding(t, "index.html")
	css := readLanding(t, "landing.css")
	js := readLanding(t, "landing.js")
	ref := regexp.MustCompile(`(?:src|href)="([^"#][^"]*)"`)
	for _, m := range ref.FindAllStringSubmatch(html, -1) {
		if strings.Contains(m[1], ":") || strings.HasPrefix(m[1], "/") {
			t.Errorf("index.html loads %q: the page may load only its own files", m[1])
			continue
		}
		if _, err := os.Stat(filepath.Join(landingDir, m[1])); err != nil {
			t.Errorf("index.html refers to %q, which is not in web/landing", m[1])
		}
	}
	if regexp.MustCompile(`url\((?:["']?)(?:https?:)?//`).MatchString(css) {
		t.Error("landing.css loads something from another host")
	}
	if strings.Contains(html, " style=") || strings.Contains(html, "<style") {
		t.Error("index.html has inline styles, which the page's style-src 'self' blocks")
	}
	if regexp.MustCompile(`<script>|\son[a-z]+="`).MatchString(html) {
		t.Error("index.html has inline script, which the page's script-src 'self' blocks")
	}
	for _, call := range []string{"fetch(", "XMLHttpRequest", "WebSocket", "eval("} {
		if strings.Contains(js, call) {
			t.Errorf("landing.js uses %s: the page sends nothing anywhere", call)
		}
	}
}

func TestLandingPageHasArabicForEveryText(t *testing.T) {
	html := readLanding(t, "index.html")
	js := readLanding(t, "landing.js")
	keys := regexp.MustCompile(`data-i18n(?:-aria)?="([^"]+)"`).FindAllStringSubmatch(html, -1)
	if len(keys) < 50 {
		t.Fatalf("found only %d translatable texts in index.html", len(keys))
	}
	for _, k := range keys {
		if !strings.Contains(js, "'"+k[1]+"': ") {
			t.Errorf("text %q has no Arabic version in landing.js", k[1])
		}
	}
}

func TestLandingPageIsServed(t *testing.T) {
	caddy, err := os.ReadFile("../web/Caddyfile")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"root * /srv/apps/landing", "templates @page", "{$VAULTDRIVE_LANDING_HOSTS:", "Content-Security-Policy \"default-src 'none'; script-src 'self'; style-src 'self';"} {
		if !strings.Contains(string(caddy), want) {
			t.Errorf("web/Caddyfile does not contain %q", want)
		}
	}
	docker, err := os.ReadFile("../web/Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(docker), "COPY web/landing /srv/apps/landing") {
		t.Error("web/Dockerfile does not copy web/landing into the image")
	}
	// The templates fill in these two; the script must treat them as unset when they are not filled in.
	html := readLanding(t, "index.html")
	for _, v := range []string{"VAULTDRIVE_CONTACT_EMAIL", "VAULTDRIVE_APPS_DOMAIN"} {
		if !strings.Contains(html, "{{env `"+v+"`}}") {
			t.Errorf("index.html does not take %s from the templates", v)
		}
	}
}
