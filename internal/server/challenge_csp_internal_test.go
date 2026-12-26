package server

import (
	"os"
	"strings"
	"testing"
)

// The web apps' policy (app_headers in every Caddyfile) reaches the challenge frame too, since
// Caddy sends it with the API's answers: it must allow the frame's script by its hash.
func TestChallengeScriptHashInAppPolicy(t *testing.T) {
	if !strings.HasPrefix(challengeScriptHash, "sha256-") || len(challengeScriptHash) != len("sha256-")+44 {
		t.Fatalf("challengeScriptHash %q is not a sha256 source", challengeScriptHash)
	}
	for _, file := range []string{"../../web/Caddyfile", "../../deploy/Caddyfile", "../../deploy/proxy/Caddyfile"} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		text := string(b)
		i := strings.Index(text, "(app_headers) {")
		if i < 0 {
			t.Fatalf("%s: no (app_headers)", file)
		}
		block := text[i : i+strings.Index(text[i:], "\n}")]
		if n := strings.Count(block, "script-src "); n != 2 {
			t.Fatalf("%s: (app_headers) has %d script-src directives, want 2", file, n)
		}
		if got := strings.Count(block, "'"+challengeScriptHash+"'"); got != 2 {
			t.Errorf("%s: (app_headers) allows the challenge frame's script ('%s') in %d of its 2 policies", file, challengeScriptHash, got)
		}
	}
}
