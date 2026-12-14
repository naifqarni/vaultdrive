package deploy

import (
	"os"
	"strings"
	"testing"
)

// The human verification page (verify.<domain>) posts a verified sign-up code
// to whatever page frames it, so it must never be framed, and its host
// forwards only the two API routes it calls.
func TestVerifyPageIsLockedDown(t *testing.T) {
	const start = "(verify_headers) {"
	snippets := map[string]string{}
	for file, root := range map[string]string{
		"../web/Caddyfile": "root * /srv/apps/verify",
		"proxy/Caddyfile":  "root * /srv/web/verify",
	} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		text := string(b)
		_, rest, ok := strings.Cut(text, start)
		if !ok {
			t.Fatalf("%s has no %s snippet", file, start)
		}
		snippet, _, _ := strings.Cut(rest, "\n}\n")
		snippets[file] = snippet
		for _, want := range []string{"default-src 'none'", "script-src 'self';", "connect-src 'self';", "frame-ancestors 'none'", "X-Frame-Options \"DENY\"", "Referrer-Policy \"no-referrer\"", "Cross-Origin-Opener-Policy \"same-origin\"", "header @verify_nostore Cache-Control \"no-store\""} {
			if !strings.Contains(snippet, want) {
				t.Errorf("%s: verify_headers lacks %q", file, want)
			}
		}
		at := strings.Index(text, root)
		if at < 0 {
			t.Fatalf("%s does not serve the verify app (%q)", file, root)
		}
		// The block from where the headers are imported to the app's root.
		from := strings.LastIndex(text[:at], "import verify_headers")
		if from < 0 {
			t.Fatalf("%s: the verify site does not import verify_headers", file)
		}
		site := text[from:at]
		for _, want := range []string{
			"method POST", "path /api/core/v4/users/code\n",
			"method PUT", "path /api/core/v4/users/check\n",
			"@otherapi path /api /api/* /internal-api /internal-api/*", "respond @otherapi 404",
		} {
			if !strings.Contains(site, want) {
				t.Errorf("%s: the verify site lacks %q", file, want)
			}
		}
	}
	if snippets["../web/Caddyfile"] != snippets["proxy/Caddyfile"] {
		t.Error("verify_headers differs between web/Caddyfile and deploy/proxy/Caddyfile")
	}
}
