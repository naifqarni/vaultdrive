package server_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

func ops(t *testing.T, h http.Handler, method, path string, body []byte, hdr map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// metricValue returns the value of one exposition line, or "" when absent.
func metricValue(out, series string) string {
	for _, line := range strings.Split(out, "\n") {
		if v, ok := strings.CutPrefix(line, series+" "); ok {
			return v
		}
	}
	return ""
}

func TestMonitorTrafficAndTotals(t *testing.T) {
	c, st, srv := newServerWith(t, server.Config{})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	if status, res := c.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	v, root := c.bootstrap()
	linkID, revID, code := c.createDraftFile(v, root, "report.pdf", "")
	block := randBytes(40000)
	c.uploadRevisionBlocks(v, linkID, revID, code, [][]byte{block})
	c.ok("GET", "/core/v4/users", nil)

	out := scrape(t, srv)
	if n := metricValue(out, `vaultdrive_http_request_bytes_total{route="POST /storage/blocks/{blockID}"}`); n == "" || len(n) < 5 {
		t.Errorf("block upload bytes %q, want at least %d:\n%s", n, len(block), out)
	}
	if n := metricValue(out, `vaultdrive_http_response_bytes_total{route="GET /core/v4/users"}`); n == "" || n == "0" {
		t.Errorf("response bytes of GET /core/v4/users: %q", n)
	}
	for series, want := range map[string]string{
		"vaultdrive_users":              "1",
		"vaultdrive_sessions":           "1",
		"vaultdrive_sessions_active":    "1",
		"vaultdrive_storage_used_bytes": "40000",
		"vaultdrive_stats_up":           "1",
	} {
		if got := metricValue(out, series); got != want {
			t.Errorf("%s = %q, want %s", series, got, want)
		}
	}
	if q, _ := strconv.ParseFloat(metricValue(out, "vaultdrive_storage_quota_bytes"), 64); q != 1<<30 {
		t.Errorf("quota: %q", metricValue(out, "vaultdrive_storage_quota_bytes"))
	}
	if !regexp.MustCompile(`vaultdrive_build_info\{version="[^"]+",go_version="go[^"]+",revision="[^"]*",db="[a-z]+"\} 1`).MatchString(out) {
		t.Errorf("build info missing:\n%s", out)
	}
	for _, name := range []string{"vaultdrive_go_goroutines", "vaultdrive_go_heap_bytes", "vaultdrive_start_time_seconds", "vaultdrive_data_disk_free_bytes"} {
		if v := metricValue(out, name); v == "" {
			t.Errorf("%s missing", name)
		}
	}
	// No user data in the metrics: no names, addresses or IDs.
	for _, secret := range []string{"alice", "example.test", v, root, linkID, revID} {
		if strings.Contains(out, secret) {
			t.Errorf("metrics contain %q", secret)
		}
	}

	// The same totals as JSON for the admin panel.
	h := srv.OpsHandler(server.OpsConfig{})
	rec := ops(t, h, "GET", "/stats", nil, nil)
	var stats server.Stats
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &stats) != nil {
		t.Fatalf("stats: %d %s", rec.Code, rec.Body)
	}
	if stats.Users != 1 || stats.Files != 1 || stats.Volumes != 1 || stats.StorageUsedBytes != 40000 {
		t.Fatalf("stats: %+v", stats)
	}
	if rec := ops(t, h, "GET", "/healthz", nil, nil); rec.Code != 200 {
		t.Fatalf("healthz: %d", rec.Code)
	}
	if rec := ops(t, h, "GET", "/metrics", nil, nil); !strings.Contains(rec.Body.String(), "vaultdrive_users 1") {
		t.Fatal("metrics on the operations handler")
	}
}

func TestMonitorInternalErrors(t *testing.T) {
	c, st, srv := newServerWith(t, server.Config{})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	if status, res := c.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	// A broken database: the settings route and the totals both fail.
	for _, table := range []string{"drive_settings", "share_urls"} {
		// Renamed, not dropped: row-level security policies on other tables refer to these.
		if _, err := st.SystemQ("test").Exec(`ALTER TABLE ` + table + ` RENAME TO ` + table + `_broken`); err != nil {
			t.Fatal(err)
		}
	}
	if status, _ := c.call("GET", "/drive/me/settings", nil); status != 500 {
		t.Fatalf("settings on a broken database: %d", status)
	}
	out := scrape(t, srv)
	if got := metricValue(out, `vaultdrive_internal_errors_total{route="GET /drive/me/settings"}`); got != "1" {
		t.Errorf("internal errors = %q:\n%s", got, out)
	}
	if got := metricValue(out, "vaultdrive_stats_up"); got != "0" {
		t.Errorf("stats_up on a broken database = %q", got)
	}

	h := srv.OpsHandler(server.OpsConfig{})
	if rec := ops(t, h, "GET", "/stats", nil, nil); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("stats on a broken database: %d", rec.Code)
	}
	rec := ops(t, h, "GET", "/errors", nil, nil)
	var body struct{ Errors []server.RecentError }
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Errors) != 1 || body.Errors[0].Route != "GET /drive/me/settings" || body.Errors[0].Kind != "error" ||
		body.Errors[0].RequestID == "" || !strings.Contains(body.Errors[0].Message, "drive_settings") {
		t.Fatalf("recent errors: %+v", body.Errors)
	}
	if got := srv.RecentErrors(); len(got) != 1 {
		t.Fatalf("RecentErrors: %+v", got)
	}
}

const testAlert = `{"version":"4","status":"firing","alerts":[
 {"status":"firing","labels":{"alertname":"VaultdriveDown","severity":"critical"},
  "annotations":{"summary":"vaultdrive is not answering","description":"Prometheus could not scrape it for 2 minutes."},
  "startsAt":"2026-12-10T10:00:00Z"},
 {"status":"resolved","labels":{"alertname":"DiskAlmostFull","severity":"warning"},
  "annotations":{"summary":"Disk almost full"},"startsAt":"2026-12-10T09:00:00Z","endsAt":"2026-12-10T09:30:00Z"}]}`

func TestAlertWebhook(t *testing.T) {
	mails := make(fakeMailer, 4)
	_, _, srv := newServerWith(t, server.Config{Mailer: mails, BrandName: "Vault"})
	h := srv.OpsHandler(server.OpsConfig{AlertEmail: "ops@example.test", AlertToken: "s3cret"})

	if rec := ops(t, h, "POST", "/alerts", []byte(testAlert), nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token: %d", rec.Code)
	}
	if rec := ops(t, h, "POST", "/alerts", []byte(testAlert), map[string]string{"Authorization": "Bearer wrong"}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token: %d", rec.Code)
	}
	auth := map[string]string{"Authorization": "Bearer s3cret"}
	if rec := ops(t, h, "POST", "/alerts", []byte("{"), auth); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad payload: %d", rec.Code)
	}
	if rec := ops(t, h, "POST", "/alerts", []byte(`{"alerts":[]}`), auth); rec.Code != http.StatusNoContent {
		t.Fatalf("empty payload: %d", rec.Code)
	}
	if rec := ops(t, h, "POST", "/alerts", []byte(testAlert), auth); rec.Code != http.StatusAccepted {
		t.Fatalf("alert: %d %s", rec.Code, rec.Body)
	}
	m := mails.next(t)
	if m.to != "ops@example.test" || m.subject != "[Vault] Firing (1): VaultdriveDown, DiskAlmostFull" {
		t.Fatalf("alert mail: %q %q", m.to, m.subject)
	}
	for _, want := range []string{"FIRING: VaultdriveDown (critical)", "vaultdrive is not answering", "RESOLVED: DiskAlmostFull", "Ended Thu, 10 Dec 2026 09:30:00 UTC"} {
		if !strings.Contains(m.body, want) {
			t.Errorf("alert mail lacks %q:\n%s", want, m.body)
		}
	}

	// Without a recipient the alert is only logged, and accepted so that
	// Alertmanager does not retry it forever.
	h = srv.OpsHandler(server.OpsConfig{})
	if rec := ops(t, h, "POST", "/alerts", []byte(testAlert), nil); rec.Code != http.StatusAccepted {
		t.Fatalf("alert without recipient: %d", rec.Code)
	}
	mails.none(t)
}

// TestMonitoringConfigNamesRealMetrics checks that every vaultdrive metric
// the alert rules and the dashboard use exists, so renaming a metric cannot
// silently turn an alert off.
func TestMonitoringConfigNamesRealMetrics(t *testing.T) {
	// BackupDir turns on the backup gauge the alerts watch, and key
	// transparency in the clients the CT log list's.
	_, _, srv := newServerWith(t, server.Config{BackupDir: t.TempDir(), KTDomain: ktTestDomain, KTACME: newTestACME(t).config(), KTCTLogListURL: "off"})
	out := scrape(t, srv)
	exists := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		if name, ok := strings.CutPrefix(line, "# TYPE "); ok {
			exists[strings.Fields(name)[0]] = true
		}
	}
	dir := filepath.Join("..", "..", "deploy", "monitoring")
	var files []string
	filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && (strings.HasSuffix(path, ".yml") || strings.HasSuffix(path, ".json")) {
			files = append(files, path)
		}
		return nil
	})
	if len(files) < 3 {
		t.Fatalf("monitoring config files: %v", files)
	}
	name := regexp.MustCompile(`vaultdrive_[a-z_]+`)
	used := 0
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range name.FindAllString(string(b), -1) {
			used++
			base := n
			for _, suf := range []string{"_bucket", "_sum", "_count"} {
				if b, ok := strings.CutSuffix(n, suf); ok && exists[b] {
					base = b
				}
			}
			if !exists[base] {
				t.Errorf("%s uses %s, which the server does not export", f, n)
			}
		}
	}
	if used < 10 {
		t.Fatalf("only %d metric references found", used)
	}
}
