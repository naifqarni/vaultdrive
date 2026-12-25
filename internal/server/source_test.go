package server_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// GET /source offers the source of the running version (GNU AGPL section 13).
func TestSourceRedirect(t *testing.T) {
	for _, tc := range []struct{ name, cfg, want string }{
		{"default", "", "https://github.com/naifqarni/vaultdrive/tree/main"},
		{"own repository", "https://git.example.com/fork/-/tree/{version}", "https://git.example.com/fork/-/tree/main"},
		{"no version", "https://example.com/source.tar.gz", "https://example.com/source.tar.gz"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, srv := newServerWith(t, server.Config{SourceURL: tc.cfg})
			for _, path := range []string{"/source", "/api/source"} {
				rec := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodGet, path, nil)
				srv.ServeHTTP(rec, req)
				if rec.Code != http.StatusFound {
					t.Fatalf("GET %s: status %d, want 302", path, rec.Code)
				}
				if got := rec.Header().Get("Location"); got != tc.want {
					t.Errorf("GET %s: Location %q, want %q", path, got, tc.want)
				}
			}
		})
	}
}

func TestSourceURLMustBeHTTPS(t *testing.T) {
	for _, bad := range []string{"http://example.com/src", "/relative", "javascript:alert(1)", "https://user@example.com/x", "https:///nohost"} {
		dir := t.TempDir()
		st, err := store.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := server.New(server.Config{DataDir: dir, SourceURL: bad}, st); err == nil {
			t.Errorf("SourceURL %q accepted", bad)
		}
		st.Close()
	}
}
