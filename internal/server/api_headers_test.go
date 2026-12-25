package server_test

import (
	"net/http"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/server"
)

// API answers are not kept by caches and are never sniffed as another type.
func TestAPIAnswersAreNotCached(t *testing.T) {
	c, _ := newServerCfg(t, server.Config{})
	checked := 0
	for _, path := range []string{"/api/core/v4/users", "/api/tests/ping", "/api/core/v4/auth/info"} {
		res, err := http.Get(c.base + path)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.Header.Get("Content-Type") != "application/json" {
			continue
		}
		checked++
		if got := res.Header.Get("Cache-Control"); got != "no-store" {
			t.Errorf("%s: Cache-Control %q", path, got)
		}
		if got := res.Header.Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("%s: X-Content-Type-Options %q", path, got)
		}
	}
	if checked == 0 {
		t.Fatal("no JSON answer checked")
	}
}
