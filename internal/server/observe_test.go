package server_test

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// syncBuffer is a log sink safe for the server's goroutines.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func scrape(t *testing.T, srv *server.Server) string {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.MetricsHandler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain; version=0.0.4") {
		t.Fatalf("metrics content type %q", ct)
	}
	return rec.Body.String()
}

func header(t *testing.T, url string, hdr map[string]string) http.Header {
	_, h := get(t, url, hdr)
	return h
}

// get sends a GET and returns the status and the response headers.
func get(t *testing.T, url string, hdr map[string]string) (int, http.Header) {
	t.Helper()
	req, _ := http.NewRequest("GET", url, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, resp.Header
}

func TestRequestIDAndAccessLog(t *testing.T) {
	var logs syncBuffer
	c, st, _ := newServerWith(t, server.Config{AccessLog: true, Logger: slog.New(slog.NewJSONHandler(&logs, nil))})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 30}); err != nil {
		t.Fatal(err)
	}

	// A new ID is made for every request.
	_, h := get(t, c.base+"/tests/ping", nil)
	id := h.Get("X-Request-ID")
	if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(id) {
		t.Fatalf("request ID %q", id)
	}
	if other := header(t, c.base+"/tests/ping", nil).Get("X-Request-ID"); other == id {
		t.Fatal("two requests got the same ID")
	}
	// The test client connects from loopback, a trusted proxy, so a valid
	// incoming ID is kept and an invalid one replaced.
	if got := header(t, c.base+"/tests/ping", map[string]string{"X-Request-ID": "edge-123"}).Get("X-Request-ID"); got != "edge-123" {
		t.Fatalf("trusted request ID not kept: %q", got)
	}
	if got := header(t, c.base+"/tests/ping", map[string]string{"X-Request-ID": "bad id\""}).Get("X-Request-ID"); got == "bad id\"" {
		t.Fatal("invalid request ID kept")
	}

	// The access log names the route pattern, never the raw path, and the
	// user of a signed-in request.
	if status, res := c.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	c.ok("GET", "/core/v4/users", nil)
	c.call("GET", "/drive/shares/does-not-exist", nil)
	// A route the server lacks is named, with IDs, tokens and addresses taken out.
	c.call("GET", "/core/v4/no-such-route/aB3xYz9QwErTy-12/alice@example.test/v4", nil)
	out := logs.String()
	if !strings.Contains(out, `"route":"unmatched"`) || !strings.Contains(out, `"path":"/core/v4/no-such-route/{}/{}/v4"`) {
		t.Errorf("access log lacks the redacted unmatched path:\n%s", out)
	}
	if strings.Contains(out, "aB3xYz9") || strings.Contains(out, "alice@example.test") {
		t.Errorf("access log contains an ID or address from an unmatched path:\n%s", out)
	}
	for _, want := range []string{
		`"route":"GET /tests/ping"`, `"request_id":"edge-123"`,
		`"route":"GET /core/v4/users","status":200,"code":1000`,
		`"route":"POST /core/v4/auth"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("access log lacks %s:\n%s", want, out)
		}
	}
	if strings.Contains(out, "does-not-exist") {
		t.Error("access log contains a raw path")
	}
	if !regexp.MustCompile(`"route":"GET /core/v4/users"[^\n]*"user_id":"[^"]+"`).MatchString(out) {
		t.Error("access log lacks the user of a signed-in request")
	}
}

func TestAccessLogOff(t *testing.T) {
	var logs syncBuffer
	c, _, _ := newServerWith(t, server.Config{Logger: slog.New(slog.NewJSONHandler(&logs, nil))})
	get(t, c.base+"/tests/ping", nil)
	if strings.Contains(logs.String(), `"msg":"request"`) {
		t.Fatal("access log written while off")
	}
}

func TestMetrics(t *testing.T) {
	c, st, srv := newServerWith(t, server.Config{})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	if status, _ := c.login("alice", "wrong"); status == 200 {
		t.Fatal("wrong password accepted")
	}
	status, res := c.login("alice", "correct horse")
	if status != 200 {
		t.Fatalf("login: %v", res)
	}
	c.ok("GET", "/core/v4/users", nil)
	c.ok("GET", "/core/v4/users", nil)
	c.call("GET", "/no/such/route", nil)
	refresh := res["RefreshToken"].(string)
	c.tok = c.ok("POST", "/auth/v4/refresh", J{"UID": c.uid, "RefreshToken": refresh, "ResponseType": "token", "GrantType": "refresh_token"})["AccessToken"].(string)
	c.call("POST", "/auth/v4/refresh", J{"UID": c.uid, "RefreshToken": "nope"})

	out := scrape(t, srv)
	for _, want := range []string{
		`vaultdrive_http_requests_total{route="GET /core/v4/users",status="2xx",code="1000"} 2`,
		`vaultdrive_http_requests_total{route="unmatched",status="4xx",code="0"} 1`,
		`vaultdrive_http_request_duration_seconds_count{route="GET /core/v4/users"} 2`,
		`vaultdrive_auth_logins_total{result="ok"} 1`,
		`vaultdrive_auth_logins_total{result="wrong"} 1`,
		`vaultdrive_auth_refreshes_total{result="ok"} 1`,
		`vaultdrive_auth_refreshes_total{result="invalid"} 1`,
		"vaultdrive_http_in_flight 0",
		"# TYPE vaultdrive_db_open_connections gauge",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("metrics lack %s", want)
		}
	}
	c.ok("DELETE", "/core/v4/auth", nil)
	if out := scrape(t, srv); !strings.Contains(out, `vaultdrive_sessions_ended_total{reason="signout"} 1`) {
		t.Error("sign-out not counted")
	}
}

func TestHealthAndReadiness(t *testing.T) {
	c, st, _ := newServerWith(t, server.Config{})
	for _, p := range []string{"/healthz", "/readyz", "/api/healthz"} {
		if code, _ := get(t, c.base+p, nil); code != 200 {
			t.Errorf("%s: %d", p, code)
		}
	}
	st.DB.Close()
	if code, _ := get(t, c.base+"/readyz", nil); code != http.StatusServiceUnavailable {
		t.Errorf("readyz with a closed database: %d", code)
	}
	if code, _ := get(t, c.base+"/healthz", nil); code != 200 {
		t.Errorf("healthz with a closed database: %d", code)
	}
}
