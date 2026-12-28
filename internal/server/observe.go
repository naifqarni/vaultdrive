package server

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/naifqarni/vaultdrive/internal/backup"
	"github.com/naifqarni/vaultdrive/internal/obs"
)

// The request pipeline's observability (docs/architecture.md, section 4):
// every request gets a request ID, is counted and timed per route pattern,
// and is optionally written to an access log.

// metrics are the server's Prometheus metrics.
type metrics struct {
	reg      *obs.Registry
	requests *obs.CounterVec   // route, status class, API code
	duration *obs.HistogramVec // route
	inFlight *obs.Gauge
	// Session lifecycle. A rise in refresh failures or sessions ended for
	// reasons other than sign-out is what a logout bug looks like.
	signIns       *obs.CounterVec // result
	refreshes     *obs.CounterVec // result
	sessionsEnded *obs.CounterVec // reason
	// signInLockFallbacks counts sign-ins decided under this server's lock
	// only (lockSignIns).
	signInLockFallbacks *obs.CounterVec
	rateLimited         *obs.CounterVec // limit
	// Traffic and failures (operator_monitor.go).
	reqBytes       *obs.CounterVec // route
	respBytes      *obs.CounterVec // route
	internalErrors *obs.CounterVec // route
	panics         *obs.CounterVec // route
	gcRuns         *obs.CounterVec // result
	gcLastSuccess  *obs.Gauge
	retained       *obs.CounterVec // table
	mail           *obs.CounterVec // kind, result
	backupRuns     *obs.CounterVec // result
	ktCTFetches    *obs.CounterVec // result
}

func newMetrics(s *Server) *metrics {
	reg := obs.NewRegistry()
	m := &metrics{
		reg: reg,
		requests: reg.NewCounterVec("vaultdrive_http_requests_total",
			"HTTP requests by route pattern, status class and API result code.", "route", "status", "code"),
		duration: reg.NewHistogramVec("vaultdrive_http_request_duration_seconds",
			"Time to answer an HTTP request, by route pattern.", obs.DefaultLatencyBuckets, "route"),
		inFlight: reg.NewGauge("vaultdrive_http_in_flight", "HTTP requests being served."),
		signIns: reg.NewCounterVec("vaultdrive_auth_logins_total",
			"SRP sign-ins by result (ok, wrong, limited).", "result"),
		refreshes: reg.NewCounterVec("vaultdrive_auth_refreshes_total",
			"Session refreshes by result (ok, invalid, expired).", "result"),
		rateLimited: reg.NewCounterVec("vaultdrive_rate_limited_total",
			"Requests refused by a rate limit, by limit (session).", "limit"),
		sessionsEnded: reg.NewCounterVec("vaultdrive_sessions_ended_total",
			"Sessions ended, by reason (signout, revoked, expired, other).", "reason"),
		signInLockFallbacks: reg.NewCounterVec("vaultdrive_signin_lock_fallbacks_total",
			"Sign-ins decided without the lock across servers, by reason (timeout, error).", "reason"),
	}
	reg.NewGaugeFunc("vaultdrive_db_open_connections", "Open database connections.", func() float64 {
		return float64(s.st.DB.Stats().OpenConnections)
	})
	reg.NewGaugeFunc("vaultdrive_db_in_use_connections", "Database connections in use.", func() float64 {
		return float64(s.st.DB.Stats().InUse)
	})
	reg.NewGaugeFunc("vaultdrive_db_wait_seconds_total", "Total time spent waiting for a database connection.", func() float64 {
		return s.st.DB.Stats().WaitDuration.Seconds()
	})
	reg.NewGaugeFunc("vaultdrive_db_tx_retries_total", "Transactions run again after a serialization failure (Postgres).", func() float64 {
		return float64(s.st.TxRetries.Load())
	})
	m.reqBytes = reg.NewCounterVec("vaultdrive_http_request_bytes_total",
		"Request body bytes read, by route pattern. Block uploads are POST /storage/blocks/{blockID}.", "route")
	m.respBytes = reg.NewCounterVec("vaultdrive_http_response_bytes_total",
		"Response body bytes written, by route pattern. Block downloads are GET /storage/blocks/{blockID}.", "route")
	m.internalErrors = reg.NewCounterVec("vaultdrive_internal_errors_total",
		"Requests answered with an internal error (a bug or a failing database or block store), by route pattern.", "route")
	m.panics = reg.NewCounterVec("vaultdrive_http_panics_total",
		"Handler panics recovered, by route pattern.", "route")
	m.gcRuns = reg.NewCounterVec("vaultdrive_gc_runs_total",
		"Garbage collection runs by result (ok, error).", "result")
	m.gcLastSuccess = reg.NewGauge("vaultdrive_gc_last_success_timestamp_seconds",
		"Unix time of the last garbage collection run that succeeded; 0 before the first.")
	m.retained = reg.NewCounterVec("vaultdrive_retention_deleted_total",
		"Rows deleted by the retention run, by table (expired counts codes, grants, join tokens and leases together).", "table")
	m.mail = reg.NewCounterVec("vaultdrive_mail_total",
		"Emails by kind and result (sent, retry, gave_up).", "kind", "result")
	m.backupRuns = reg.NewCounterVec("vaultdrive_backup_runs_total",
		"Scheduled backup runs by result (ok, error).", "result")
	if dir := s.cfg.BackupDir; dir != "" {
		// Read from the backup set, so it survives restarts and counts a
		// backup taken by hand with "vaultdrive backup -dir" too.
		reg.NewGaugeFunc("vaultdrive_backup_last_success_timestamp_seconds",
			"Unix time the newest finished snapshot in the backup set was taken; 0 when there is none.", func() float64 {
				t := backup.Latest(dir)
				if t.IsZero() {
					return 0
				}
				return float64(t.Unix())
			})
	}
	m.ktCTFetches = reg.NewCounterVec("vaultdrive_kt_ct_log_list_fetches_total",
		"Fetches of Google's CT log list for the web clients' key transparency, by result (ok, error).", "result")
	if s.ktCTListOn() {
		reg.NewGaugeFunc("vaultdrive_kt_ct_log_list_timestamp_seconds",
			"Unix time Google made the CT log list the server serves to the web clients, 0 when it has none. The clients turn key transparency off 70 days after it.", func() float64 {
				s.ktCT.mu.Lock()
				defer s.ktCT.mu.Unlock()
				if s.ktCT.cur == nil {
					return 0
				}
				return float64(s.ktCT.cur.info.Timestamp.Unix())
			})
	}
	s.registerMonitorMetrics(reg)
	s.registerMirrorMetrics(reg)
	return m
}

// BackupDone records the end of a scheduled backup run (backup.Schedule).
func (s *Server) BackupDone(err error) {
	if err != nil {
		s.m.backupRuns.With("error").Inc()
		return
	}
	s.m.backupRuns.With("ok").Inc()
}

// MetricsHandler serves the Prometheus metrics. cmd/vaultdrive serves it on
// its own listener (-metrics-addr), never on the public API.
func (s *Server) MetricsHandler() http.Handler { return s.m.reg.Handler() }

// reqInfo is filled in while a request is served and read by the access log
// and the metrics when it is done.
type reqInfo struct {
	id     string
	userID string
	code   int // API result code; 0 when the route answers no JSON
}

type reqInfoKey struct{}

func infoOf(r *http.Request) *reqInfo {
	if ri, ok := r.Context().Value(reqInfoKey{}).(*reqInfo); ok {
		return ri
	}
	return &reqInfo{}
}

// requestID returns the ID of a request, for log lines.
func requestID(r *http.Request) string { return obs.RequestID(r.Context()) }

// statusWriter records the status and size of a response. It passes
// Flush and Hijack through, which block downloads and the Docs WebSocket
// need.
type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(b)
	w.bytes += int64(n)
	return n, err
}

func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if h, ok := w.ResponseWriter.(http.Hijacker); ok {
		if w.status == 0 {
			w.status = http.StatusSwitchingProtocols
		}
		return h.Hijack()
	}
	return nil, nil, errors.New("hijacking not supported")
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// redactPath is a request path for the log: segments that could be an ID, a
// token, an email address or other user data become {}, and the path is cut
// at 200 bytes, so a route can be named without logging what it was called on.
func redactPath(p string) string {
	if len(p) > 200 {
		p = p[:200]
	}
	segs := strings.Split(p, "/")
	for i, seg := range segs {
		plain := len(seg) <= 24
		for _, ch := range seg {
			if (ch < 'a' || ch > 'z') && ch != '-' && ch != '_' {
				plain = false
				break
			}
		}
		// Version segments (v4) and lower-case words stay; the rest goes.
		if !plain && !versionSeg.MatchString(seg) {
			segs[i] = "{}"
		}
	}
	return strings.Join(segs, "/")
}

var versionSeg = regexp.MustCompile(`^v[0-9]{1,2}$`)

// routeLabel is the metrics label of a request: its route pattern, never its
// path, so that no file, share or user ID reaches the metrics.
func routeLabel(r *http.Request) string {
	if r.Pattern == "" || r.Pattern == "/" {
		return "unmatched"
	}
	return r.Pattern
}

// countingBody counts the bytes a handler reads from a request body.
type countingBody struct {
	io.ReadCloser
	n int64
}

func (b *countingBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.n += int64(n)
	return n, err
}

// peerTrusted reports whether the direct peer of a request is a trusted
// proxy, whose X-Request-ID is reused.
func (s *Server) peerTrusted(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	a, err := netip.ParseAddr(host)
	return err == nil && s.trusted(a.Unmap())
}

// observe runs next with a request ID, metrics and the access log.
func (s *Server) observe(w http.ResponseWriter, r *http.Request, next func(http.ResponseWriter, *http.Request)) {
	start := time.Now()
	id := r.Header.Get("X-Request-ID")
	if !s.peerTrusted(r) || !obs.ValidRequestID(id) {
		id = obs.NewRequestID()
	}
	ri := &reqInfo{id: id}
	ctx := context.WithValue(obs.WithRequestID(r.Context(), id), reqInfoKey{}, ri)
	r = r.WithContext(ctx)
	w.Header().Set("X-Request-ID", id)
	sw := &statusWriter{ResponseWriter: w}
	var body *countingBody
	if r.Body != nil && r.Body != http.NoBody {
		body = &countingBody{ReadCloser: r.Body}
		r.Body = body
	}

	s.m.inFlight.Add(1)
	defer func() {
		s.m.inFlight.Add(-1)
		route := routeLabel(r)
		status := sw.status
		if status == 0 {
			status = http.StatusOK
		}
		d := time.Since(start)
		s.m.requests.With(route, strconv.Itoa(status/100)+"xx", strconv.Itoa(ri.code)).Inc()
		s.m.duration.With(route).Observe(d.Seconds())
		if body != nil && body.n > 0 {
			s.m.reqBytes.With(route).Add(uint64(body.n))
		}
		if sw.bytes > 0 {
			s.m.respBytes.With(route).Add(uint64(sw.bytes))
		}
		if s.cfg.AccessLog {
			attrs := []any{"request_id", id, "method", r.Method, "route", route,
				"status", status, "code", ri.code, "duration_ms", float64(d.Microseconds()) / 1000,
				"bytes", sw.bytes, "user_id", ri.userID, "ip", s.clientIP(r)}
			if route == "unmatched" {
				// Which route a client asked for that the server lacks, with
				// anything that looks like an ID or token taken out.
				attrs = append(attrs, "path", redactPath(r.URL.Path))
			}
			s.log.Info("request", attrs...)
		}
	}()
	next(sw, r)
}

// healthRoutes registers the load balancer's probes. They are not API
// routes, so they stay out of the route list and the coverage table.
func (s *Server) healthRoutes() {
	ok := func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Write([]byte("ok\n"))
	}
	// healthz: the process is up and serving.
	s.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { ok(w) })
	// readyz: the process can reach its database, so it may take traffic.
	s.mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := s.st.DB.PingContext(ctx); err != nil {
			s.log.Warn("not ready", "request_id", requestID(r), "err", err)
			http.Error(w, "database unreachable", http.StatusServiceUnavailable)
			return
		}
		ok(w)
	})
}
