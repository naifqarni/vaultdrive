package server

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net/http"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/naifqarni/vaultdrive/internal/obs"
)

// Monitoring (docs/monitoring.md): the operator's view of a running node.
//
// Everything here is served on the private operations listener
// (-metrics-addr), never on the public API, and carries no user data: counts
// and sums over the whole server, route patterns rather than paths, and no
// user, file or share IDs.

// Version is the server's release, set at build time with
// -ldflags "-X github.com/naifqarni/vaultdrive/internal/server.Version=v1.2.3".
var Version = "dev"

// statsMaxAge is how long a stats snapshot is reused. Counting users and
// summing storage reads whole tables, so a scrape every 15 seconds must not
// run those queries every time.
const statsMaxAge = 30 * time.Second

// Stats is a snapshot of the server's size, for dashboards and the admin
// panel. It holds totals only.
type Stats struct {
	At                time.Time `json:"at"`
	Users             int64     `json:"users"`
	Organizations     int64     `json:"organizations"`
	Sessions          int64     `json:"sessions"`
	ActiveSessions    int64     `json:"active_sessions"`
	Volumes           int64     `json:"volumes"`
	Files             int64     `json:"files"`
	StorageUsedBytes  int64     `json:"storage_used_bytes"`
	StorageQuotaBytes int64     `json:"storage_quota_bytes"`
	PublicLinks       int64     `json:"public_links"`
	// DataDiskFreeBytes and DataDiskTotalBytes describe the file system of
	// the data directory; both are 0 where it cannot be read.
	DataDiskFreeBytes  int64 `json:"data_disk_free_bytes"`
	DataDiskTotalBytes int64 `json:"data_disk_total_bytes"`
	// DatabaseBytes is the size of the database: the SQLite file's pages,
	// or Postgres's pg_database_size.
	DatabaseBytes int64 `json:"database_bytes"`
	// The mail outbox (mail_outbox.go): messages waiting to be sent, the
	// age of the oldest of them, and messages given up in the last week
	// (mailKeep) that the operator can still send again.
	MailWaiting           int64 `json:"mail_waiting"`
	MailOldestWaitingSecs int64 `json:"mail_oldest_waiting_seconds"`
	MailGaveUp            int64 `json:"mail_gave_up"`
}

// statsCache keeps the last snapshot.
type statsCache struct {
	mu    sync.Mutex
	last  Stats
	err   error     // of the last attempt
	tried time.Time // when the last attempt ran
}

// Stats returns a snapshot of the server's totals, at most statsMaxAge old.
func (s *Server) Stats(ctx context.Context) (Stats, error) {
	c := &s.stats
	c.mu.Lock()
	defer c.mu.Unlock()
	now := s.now()
	// A failure is remembered as long as a success, so that a broken
	// database is not asked a dozen times per scrape.
	if !c.tried.IsZero() && now.Sub(c.tried) < statsMaxAge {
		return c.last, c.err
	}
	c.tried = now
	st, err := s.collectStats(ctx, now)
	if err != nil {
		c.err = err
		return c.last, err
	}
	c.last, c.err = st, nil
	return st, nil
}

func (s *Server) collectStats(ctx context.Context, now time.Time) (Stats, error) {
	st := Stats{At: now}
	for _, q := range []struct {
		dst *int64
		sql string
		arg []any
	}{
		{&st.Users, `SELECT COUNT(*) FROM users`, nil},
		{&st.Organizations, `SELECT COUNT(*) FROM organizations`, nil},
		{&st.Sessions, `SELECT COUNT(*) FROM sessions`, nil},
		{&st.ActiveSessions, `SELECT COUNT(*) FROM sessions WHERE access_expires > ?`, []any{now.Unix()}},
		{&st.Volumes, `SELECT COUNT(*) FROM volumes`, nil},
		{&st.Files, `SELECT COUNT(*) FROM links WHERE type=2`, nil},
		{&st.StorageUsedBytes, `SELECT COALESCE(SUM(bytes),0) FROM volume_usage`, nil},
		{&st.StorageQuotaBytes, `SELECT COALESCE(SUM(max_space),0) FROM users`, nil},
		{&st.PublicLinks, `SELECT COUNT(*) FROM share_urls`, nil},
		{&st.MailWaiting, `SELECT COUNT(*) FROM mail_outbox WHERE state=?`, []any{mailWaiting}},
		{&st.MailOldestWaitingSecs, `SELECT COALESCE(MIN(created),0) FROM mail_outbox WHERE state=?`, []any{mailWaiting}},
		{&st.MailGaveUp, `SELECT COUNT(*) FROM mail_outbox WHERE state=?`, []any{mailGaveUp}},
		{&st.DatabaseBytes, s.databaseSizeQuery(), nil},
	} {
		if err := s.st.SystemQ("server metrics").QueryRowContext(ctx, q.sql, q.arg...).Scan(q.dst); err != nil {
			return Stats{}, fmt.Errorf("stats: %s: %w", q.sql, err)
		}
	}
	if st.MailOldestWaitingSecs > 0 {
		st.MailOldestWaitingSecs = max(0, now.Unix()-st.MailOldestWaitingSecs)
	}
	st.DataDiskFreeBytes, st.DataDiskTotalBytes = diskSpace(s.cfg.DataDir)
	return st, nil
}

// databaseSizeQuery returns the size of the database in bytes.
func (s *Server) databaseSizeQuery() string {
	if s.st.Dialect == "postgres" {
		return `SELECT pg_database_size(current_database())`
	}
	return `SELECT page_count * page_size FROM pragma_page_count(), pragma_page_size()`
}

// registerMonitorMetrics adds the totals, the Go runtime and the build to
// the registry.
func (s *Server) registerMonitorMetrics(reg *obs.Registry) {
	stat := func(f func(Stats) int64) func() float64 {
		return func() float64 {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			st, _ := s.Stats(ctx) // on error the last snapshot (or zeros) is served, and stats_up says so
			return float64(f(st))
		}
	}
	reg.NewGaugeFunc("vaultdrive_stats_up", "1 when the last totals query succeeded, 0 when it failed.", func() float64 {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := s.Stats(ctx); err != nil {
			return 0
		}
		return 1
	})
	reg.NewGaugeFunc("vaultdrive_users", "Accounts on this server.", stat(func(st Stats) int64 { return st.Users }))
	reg.NewGaugeFunc("vaultdrive_organizations", "Organizations on this server.", stat(func(st Stats) int64 { return st.Organizations }))
	reg.NewGaugeFunc("vaultdrive_sessions", "Signed-in sessions (not signed out or expired).", stat(func(st Stats) int64 { return st.Sessions }))
	reg.NewGaugeFunc("vaultdrive_sessions_active", "Sessions whose access token is still valid: clients seen recently.", stat(func(st Stats) int64 { return st.ActiveSessions }))
	reg.NewGaugeFunc("vaultdrive_volumes", "Drive and Photos volumes.", stat(func(st Stats) int64 { return st.Volumes }))
	reg.NewGaugeFunc("vaultdrive_files", "Files (not folders), all revisions counted once.", stat(func(st Stats) int64 { return st.Files }))
	reg.NewGaugeFunc("vaultdrive_public_links", "Public share links.", stat(func(st Stats) int64 { return st.PublicLinks }))
	reg.NewGaugeFunc("vaultdrive_storage_used_bytes", "Encrypted bytes stored for all users.", stat(func(st Stats) int64 { return st.StorageUsedBytes }))
	reg.NewGaugeFunc("vaultdrive_storage_quota_bytes", "Storage promised to all users: the sum of their quotas.", stat(func(st Stats) int64 { return st.StorageQuotaBytes }))
	reg.NewGaugeFunc("vaultdrive_data_disk_free_bytes", "Free bytes on the file system of the data directory.", stat(func(st Stats) int64 { return st.DataDiskFreeBytes }))
	reg.NewGaugeFunc("vaultdrive_data_disk_size_bytes", "Size of the file system of the data directory.", stat(func(st Stats) int64 { return st.DataDiskTotalBytes }))
	reg.NewGaugeFunc("vaultdrive_database_size_bytes", "Size of the database (SQLite file pages, or Postgres pg_database_size).", stat(func(st Stats) int64 { return st.DatabaseBytes }))
	reg.NewGaugeFunc("vaultdrive_mail_outbox_waiting", "Emails in the outbox waiting to be sent or tried again.", stat(func(st Stats) int64 { return st.MailWaiting }))
	reg.NewGaugeFunc("vaultdrive_mail_outbox_oldest_waiting_seconds", "Age of the oldest email waiting in the outbox, 0 when none waits.", stat(func(st Stats) int64 { return st.MailOldestWaitingSecs }))
	reg.NewGaugeFunc("vaultdrive_mail_outbox_gave_up", "Emails given up in the last 7 days, kept so the operator can send them again.", stat(func(st Stats) int64 { return st.MailGaveUp }))

	start := time.Now()
	reg.NewGaugeFunc("vaultdrive_start_time_seconds", "Unix time the process started.", func() float64 { return float64(start.Unix()) })
	reg.NewGaugeFunc("vaultdrive_go_goroutines", "Goroutines.", func() float64 { return float64(runtime.NumGoroutine()) })
	mem := func(f func(*runtime.MemStats) uint64) func() float64 {
		return func() float64 {
			var ms runtime.MemStats
			runtime.ReadMemStats(&ms)
			return float64(f(&ms))
		}
	}
	reg.NewGaugeFunc("vaultdrive_go_heap_bytes", "Bytes of allocated heap objects.", mem(func(m *runtime.MemStats) uint64 { return m.HeapAlloc }))
	reg.NewGaugeFunc("vaultdrive_go_sys_bytes", "Bytes of memory obtained from the OS.", mem(func(m *runtime.MemStats) uint64 { return m.Sys }))
	reg.NewCounterFunc("vaultdrive_go_gc_total", "Completed Go garbage collection cycles.", mem(func(m *runtime.MemStats) uint64 { return uint64(m.NumGC) }))
	reg.NewCounterFunc("vaultdrive_go_gc_pause_seconds_total", "Time the Go garbage collector stopped the world.", func() float64 {
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		return time.Duration(ms.PauseTotalNs).Seconds()
	})

	goVersion, revision := runtime.Version(), ""
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, kv := range bi.Settings {
			if kv.Key == "vcs.revision" {
				revision = kv.Value
			}
		}
	}
	db := ""
	if s.st != nil {
		db = s.st.Dialect
	}
	reg.NewInfo("vaultdrive_build_info", "The running build: release, Go version, commit and database.",
		"version", Version, "go_version", goVersion, "revision", revision, "db", db)
}

// recentErrors keeps the last internal errors and panics for the operator,
// so a spike on a dashboard can be matched to its cause without reading logs.
const recentErrorsMax = 100

// RecentError is one internal error or panic. Message is the error text,
// cut short; it names no user.
type RecentError struct {
	At        time.Time `json:"at"`
	Kind      string    `json:"kind"` // error or panic
	Route     string    `json:"route"`
	RequestID string    `json:"request_id"`
	Message   string    `json:"message"`
}

type errorRing struct {
	mu   sync.Mutex
	buf  []RecentError
	next int
}

func (s *Server) recordError(r *http.Request, kind, msg string) {
	const maxLen = 300
	if len(msg) > maxLen {
		msg = msg[:maxLen] + "…"
	}
	e := RecentError{At: s.now().UTC(), Kind: kind, Route: routeLabel(r), RequestID: requestID(r), Message: msg}
	ring := &s.errs
	ring.mu.Lock()
	defer ring.mu.Unlock()
	if len(ring.buf) < recentErrorsMax {
		ring.buf = append(ring.buf, e)
		return
	}
	ring.buf[ring.next] = e
	ring.next = (ring.next + 1) % recentErrorsMax
}

// RecentErrors returns the last internal errors and panics, newest first.
func (s *Server) RecentErrors() []RecentError {
	ring := &s.errs
	ring.mu.Lock()
	out := append([]RecentError(nil), ring.buf...)
	ring.mu.Unlock()
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	return out
}

// OpsConfig configures the operations listener.
type OpsConfig struct {
	// AlertEmail receives the alerts Alertmanager posts to /alerts. Empty
	// turns the receiver off.
	AlertEmail string
	// AlertToken, when set, must be sent by Alertmanager as a bearer token.
	AlertToken string
}

// OpsHandler serves the private operations endpoints: Prometheus metrics,
// the totals and recent errors as JSON, a health probe, and the Alertmanager
// webhook that mails alerts to the operator. cmd/vaultdrive serves it on
// -metrics-addr, never on the public API.
func (s *Server) OpsHandler(cfg OpsConfig) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", s.MetricsHandler())
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /stats", func(w http.ResponseWriter, r *http.Request) {
		st, err := s.Stats(r.Context())
		if err != nil {
			http.Error(w, "stats unavailable", http.StatusServiceUnavailable)
			return
		}
		writePlainJSON(w, st)
	})
	mux.HandleFunc("GET /errors", func(w http.ResponseWriter, r *http.Request) {
		writePlainJSON(w, J{"errors": s.RecentErrors()})
	})
	mux.HandleFunc("POST /alerts", func(w http.ResponseWriter, r *http.Request) {
		s.receiveAlerts(w, r, cfg)
	})
	return mux
}

func writePlainJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.Encode(v)
}

// alertmanagerPayload is the part of Alertmanager's webhook body (version 4)
// that the email uses.
type alertmanagerPayload struct {
	Status string `json:"status"`
	Alerts []struct {
		Status      string            `json:"status"`
		Labels      map[string]string `json:"labels"`
		Annotations map[string]string `json:"annotations"`
		StartsAt    time.Time         `json:"startsAt"`
		EndsAt      time.Time         `json:"endsAt"`
	} `json:"alerts"`
}

// receiveAlerts mails an Alertmanager notification to the operator with the
// server's own mail settings, so alerts need no second set of SMTP secrets.
func (s *Server) receiveAlerts(w http.ResponseWriter, r *http.Request, cfg OpsConfig) {
	if cfg.AlertToken != "" {
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if subtle.ConstantTimeCompare([]byte(got), []byte(cfg.AlertToken)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
	}
	var p alertmanagerPayload
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&p); err != nil {
		http.Error(w, "bad alert payload", http.StatusBadRequest)
		return
	}
	if len(p.Alerts) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if cfg.AlertEmail == "" || s.cfg.Mailer == nil {
		// Without a recipient or mail, the alert is only logged: Alertmanager
		// would otherwise retry forever.
		for _, a := range p.Alerts {
			s.log.Warn("alert", "status", a.Status, "alert", a.Labels["alertname"], "summary", a.Annotations["summary"])
		}
		w.WriteHeader(http.StatusAccepted)
		return
	}
	subject, body := alertEmail(s.brand(), p)
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := s.cfg.Mailer.Send(ctx, cfg.AlertEmail, subject, body); err != nil {
		s.log.Error("send alert email", "err", err)
		// 5xx makes Alertmanager try again.
		http.Error(w, "mail failed", http.StatusBadGateway)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// alertEmail writes the subject and plain-text body of an alert email.
func alertEmail(brand string, p alertmanagerPayload) (string, string) {
	firing := 0
	for _, a := range p.Alerts {
		if a.Status == "firing" {
			firing++
		}
	}
	names := map[string]bool{}
	var list []string
	for _, a := range p.Alerts {
		if n := a.Labels["alertname"]; n != "" && !names[n] {
			names[n] = true
			list = append(list, n)
		}
	}
	state := "Resolved"
	if firing > 0 {
		state = fmt.Sprintf("Firing (%d)", firing)
	}
	subject := fmt.Sprintf("[%s] %s: %s", brand, state, strings.Join(list, ", "))
	var b strings.Builder
	for _, a := range p.Alerts {
		fmt.Fprintf(&b, "%s: %s", strings.ToUpper(a.Status), a.Labels["alertname"])
		if sev := a.Labels["severity"]; sev != "" {
			fmt.Fprintf(&b, " (%s)", sev)
		}
		b.WriteString("\n")
		if v := a.Annotations["summary"]; v != "" {
			fmt.Fprintf(&b, "  %s\n", v)
		}
		if v := a.Annotations["description"]; v != "" {
			fmt.Fprintf(&b, "  %s\n", v)
		}
		if !a.StartsAt.IsZero() {
			fmt.Fprintf(&b, "  Since %s\n", a.StartsAt.UTC().Format(time.RFC1123))
		}
		if a.Status == "resolved" && !a.EndsAt.IsZero() {
			fmt.Fprintf(&b, "  Ended %s\n", a.EndsAt.UTC().Format(time.RFC1123))
		}
		b.WriteString("\n")
	}
	b.WriteString("Dashboards: Grafana, vaultdrive overview. Recent server errors: GET /errors on the operations listener.\n")
	return subject, b.String()
}
