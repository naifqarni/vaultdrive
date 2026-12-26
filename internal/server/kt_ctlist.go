package server

import (
	"context"
	"crypto/rsa"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/naifqarni/vaultdrive/internal/kt"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// The Certificate Transparency log list the web clients check epoch
// certificates against (docs/key-transparency.md, "The CT log list").
//
// The clients compile in a list and turn key transparency off, without a
// word to anyone, 70 days after it was made. Like Chrome's component
// updater, the server keeps Google's current list, signed by Google, and
// serves it at /kt/ct-log-list; the patched clients
// (web/scripts/key-transparency.mjs) check Google's signature themselves and
// use it when it is newer than their own. So a deployed build keeps
// verifying for as long as the server keeps its list fresh, and the server
// cannot make up a list. The list comes from Google every 12 hours
// (VAULTDRIVE_KT_CT_LOG_LIST_URL, a mirror or "off"), or by hand with
// "vaultdrive kt ct-log-list import" on a server that cannot reach Google.
// Its age is a metric with alerts long before the clients' cutoff, and the
// operator panel shows it.

// DefaultKTCTLogListURL is where Google publishes log_list.json and
// log_list.sig.
const DefaultKTCTLogListURL = "https://www.gstatic.com/ct/log_list/v3/"

// ktCTListStale is the age from which the list is called stale: the
// operator panel warns and the log says so. The alert (deploy/monitoring)
// fires at the same age, 40 days before the clients' cutoff.
const ktCTListStale = 30 * 24 * time.Hour

const (
	ktCTListFetchEvery = 12 * time.Hour
	ktCTListRetry      = time.Hour
	ktCTListReload     = 5 * time.Minute
)

// googleCTLogListKey is Google's key, parsed once. Tests replace it.
var googleCTLogListKey = func() *rsa.PublicKey {
	k, err := kt.ParseCTLogListKey(kt.GoogleCTLogListKey)
	if err != nil {
		panic(err)
	}
	return k
}()

// ktCTList is the stored list. Nil until there is one.
type ktCTList struct {
	list, sig []byte
	info      kt.CTLogList
	stored    time.Time
	source    string
}

type ktCTListState struct {
	mu     sync.Mutex
	cur    *ktCTList
	url    string    // "" when fetching is off
	warned time.Time // the last warning in the log
	last   struct {
		at  time.Time
		err error
	}
}

// ktCTListURL checks the KTCTLogListURL setting: the directory that holds
// log_list.json and log_list.sig, or "off". The signature is what makes a
// list trusted, so a mirror may be on plain HTTP inside a network.
func ktCTListURL(v string) (string, error) {
	switch v {
	case "":
		return DefaultKTCTLogListURL, nil
	case "off":
		return "", nil
	}
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return "", fmt.Errorf("key transparency: the CT log list URL must be an http(s) directory URL or off, not %q", v)
	}
	if !strings.HasSuffix(u.Path, "/") {
		u.Path += "/"
	}
	return u.String(), nil
}

// ktCTListOn says whether the server looks after a list: only when the
// clients verify keys.
func (s *Server) ktCTListOn() bool { return s.ktClients != ktClientsOff }

// loadKTCTList reads the stored list into memory.
func (s *Server) loadKTCTList(ctx context.Context) error {
	cur, err := readKTCTList(s.st.With(store.System(ctx, "key transparency CT log list")))
	if err != nil {
		return err
	}
	s.ktCT.mu.Lock()
	s.ktCT.cur = cur
	s.ktCT.mu.Unlock()
	return nil
}

type ktCTQuerier interface {
	QueryRow(query string, args ...any) *sql.Row
}

func readKTCTList(q ktCTQuerier) (*ktCTList, error) {
	var list, sig, source string
	var stored int64
	err := q.QueryRow(`SELECT list, signature, stored, source FROM kt_ct_log_list WHERE id=1`).Scan(&list, &sig, &stored, &source)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rawSig, err := base64.StdEncoding.DecodeString(sig)
	if err != nil {
		return nil, fmt.Errorf("kt: stored CT log list signature: %w", err)
	}
	// Checked again, so a row changed in the database is not served.
	info, err := kt.VerifyCTLogList(googleCTLogListKey, []byte(list), rawSig)
	if err != nil {
		return nil, fmt.Errorf("kt: stored CT log list: %w", err)
	}
	return &ktCTList{list: []byte(list), sig: rawSig, info: info, stored: time.Unix(stored, 0), source: source}, nil
}

// errKTCTListOlder is a list no newer than the one stored. Lists only go
// forward, so a replayed old list cannot shorten the clients' lead.
var errKTCTListOlder = errors.New("the CT log list is not newer than the one stored")

// storeKTCTList verifies a list and keeps it when it is newer than the
// stored one.
func storeKTCTList(ctx context.Context, st *store.Store, list, sig []byte, source string, now time.Time) (kt.CTLogList, error) {
	info, err := kt.VerifyCTLogList(googleCTLogListKey, list, sig)
	if err != nil {
		return info, err
	}
	err = st.TxContext(store.System(ctx, "key transparency CT log list"), func(tx *sql.Tx) error {
		var ts int64
		err := tx.QueryRow(`SELECT list_time FROM kt_ct_log_list WHERE id=1`).Scan(&ts)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			_, err = tx.Exec(`INSERT INTO kt_ct_log_list(id, list, signature, list_time, version, stored, source) VALUES(1,?,?,?,?,?,?)`,
				string(list), base64.StdEncoding.EncodeToString(sig), info.Timestamp.Unix(), info.Version, now.Unix(), source)
			return err
		case err != nil:
			return err
		case info.Timestamp.Unix() <= ts:
			return errKTCTListOlder
		}
		_, err = tx.Exec(`UPDATE kt_ct_log_list SET list=?, signature=?, list_time=?, version=?, stored=?, source=? WHERE id=1`,
			string(list), base64.StdEncoding.EncodeToString(sig), info.Timestamp.Unix(), info.Version, now.Unix(), source)
		return err
	})
	return info, err
}

// ImportKTCTLogList keeps a CT log list copied in by hand (log_list.json and
// log_list.sig from https://www.gstatic.com/ct/log_list/v3/), for a server
// that cannot reach Google. Running servers pick it up within 5 minutes.
func ImportKTCTLogList(st *store.Store, list, sig []byte) (kt.CTLogList, error) {
	return storeKTCTList(context.Background(), st, list, sig, "import", time.Now())
}

// KTCTLogListStatus is the stored list, if any.
func KTCTLogListStatus(st *store.Store) (info kt.CTLogList, stored time.Time, source string, ok bool, err error) {
	cur, err := readKTCTList(st.With(store.System(context.Background(), "key transparency CT log list")))
	if err != nil || cur == nil {
		return kt.CTLogList{}, time.Time{}, "", false, err
	}
	return cur.info, cur.stored, cur.source, true, nil
}

var ktCTListHTTP = &http.Client{Timeout: 30 * time.Second}

// fetchKTCTList gets Google's list and signature and keeps them when newer.
func (s *Server) fetchKTCTList(ctx context.Context) (kt.CTLogList, error) {
	get := func(name string, limit int64) ([]byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.ktCT.url+name, nil)
		if err != nil {
			return nil, err
		}
		res, err := ktCTListHTTP.Do(req)
		if err != nil {
			return nil, err
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("%s: HTTP %d", name, res.StatusCode)
		}
		b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
		if err != nil {
			return nil, err
		}
		if int64(len(b)) > limit {
			return nil, fmt.Errorf("%s: too large", name)
		}
		return b, nil
	}
	var lastErr error
	// The two can straddle an update of the list: try again once.
	for range 2 {
		list, err := get("log_list.json", kt.MaxCTLogList)
		if err != nil {
			return kt.CTLogList{}, err
		}
		sig, err := get("log_list.sig", kt.MaxCTLogListSignature)
		if err != nil {
			return kt.CTLogList{}, err
		}
		info, err := storeKTCTList(ctx, s.st, list, sig, "fetch", s.now())
		if err == nil || errors.Is(err, errKTCTListOlder) {
			return info, nil
		}
		lastErr = err
	}
	return kt.CTLogList{}, lastErr
}

// RunKTCTLogList keeps the CT log list fresh until ctx ends: it reloads the
// stored list every 5 minutes (another replica or the import command may
// have stored a newer one) and fetches Google's every 12 hours, an hour
// after a failure.
func (s *Server) RunKTCTLogList(ctx context.Context) {
	if !s.ktCTListOn() {
		return
	}
	t := time.NewTicker(ktCTListReload)
	defer t.Stop()
	var nextFetch time.Time
	for {
		if s.ktCT.url != "" && !s.now().Before(nextFetch) {
			info, err := s.fetchKTCTList(ctx)
			s.ktCT.mu.Lock()
			s.ktCT.last.at, s.ktCT.last.err = s.now(), err
			s.ktCT.mu.Unlock()
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				s.m.ktCTFetches.With("error").Inc()
				s.log.Error("key transparency: CT log list not fetched", "url", s.ktCT.url, "err", err, "retry_in", ktCTListRetry)
				nextFetch = s.now().Add(ktCTListRetry)
			} else {
				s.m.ktCTFetches.With("ok").Inc()
				s.log.Debug("key transparency: CT log list fetched", "timestamp", info.Timestamp)
				nextFetch = s.now().Add(ktCTListFetchEvery)
			}
		}
		if err := s.loadKTCTList(ctx); err != nil && ctx.Err() == nil {
			s.log.Error("key transparency: CT log list", "err", err)
		}
		s.warnKTCTList()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// ktCTStatus is what the operator panel shows.
func (s *Server) ktCTStatus() J {
	if !s.ktCTListOn() {
		return nil
	}
	s.ktCT.mu.Lock()
	cur, last := s.ktCT.cur, s.ktCT.last
	s.ktCT.mu.Unlock()
	out := J{"Clients": s.ktClients, "Fetch": s.ktCT.url != ""}
	if !last.at.IsZero() {
		out["LastFetch"] = last.at.Unix()
		if last.err != nil {
			out["LastFetchError"] = last.err.Error()
		}
	}
	if cur == nil {
		out["Stale"] = true
		return out
	}
	out["ListTime"] = cur.info.Timestamp.Unix()
	out["Version"] = cur.info.Version
	out["Cutoff"] = cur.info.Expires().Unix()
	out["Stale"] = s.now().Sub(cur.info.Timestamp) > ktCTListStale
	return out
}

// warnKTCTList logs when the list is stale or missing, at most once a day.
func (s *Server) warnKTCTList() {
	s.ktCT.mu.Lock()
	cur := s.ktCT.cur
	due := s.now().Sub(s.ktCT.warned) >= 24*time.Hour
	if due {
		s.ktCT.warned = s.now()
	}
	s.ktCT.mu.Unlock()
	if !due {
		return
	}
	switch {
	case cur == nil:
		s.log.Warn("key transparency: the server has no CT log list, so the web clients use the one built into them and turn key transparency off 70 days after it was made; see docs/key-transparency.md, \"The CT log list\"")
	case s.now().Sub(cur.info.Timestamp) > ktCTListStale:
		s.log.Warn("key transparency: the CT log list is old; the web clients turn key transparency off at the cutoff unless a newer one is fetched or imported (docs/key-transparency.md)",
			"list_time", cur.info.Timestamp, "cutoff", cur.info.Expires())
	default:
		s.ktCT.mu.Lock()
		s.ktCT.warned = time.Time{}
		s.ktCT.mu.Unlock()
	}
}

func (s *Server) ktCTListRoutes() {
	serve := s.wrap("GET /kt/ct-log-list", false, s.getKTCTList)
	s.mux.HandleFunc("GET /kt/ct-log-list", func(w http.ResponseWriter, r *http.Request) {
		// Every page load asks for the list (about 140 KB). A browser that
		// already holds the current one gets an empty 304 instead.
		if etag := s.ktCTETag(); etag != "" && etagMatches(r.Header.Get("If-None-Match"), etag) {
			if err := s.allowAnon(r); err != nil {
				s.writeErr(w, r, err)
				return
			}
			w.Header().Set("ETag", etag)
			w.Header().Set("Cache-Control", ktCTCacheControl)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		serve(w, r)
	})
}

// getKTCTList serves the stored list and Google's signature, both as
// base64 of the exact bytes Google signed. Anyone may read it: it is
// Google's public list.
func (s *Server) getKTCTList(c *ctx) (J, error) {
	s.ktCT.mu.Lock()
	cur := s.ktCT.cur
	s.ktCT.mu.Unlock()
	if !s.ktCTListOn() || cur == nil {
		return nil, errf(http.StatusNotFound, codeNotExists, "No CT log list")
	}
	c.w.Header().Set("Cache-Control", ktCTCacheControl)
	c.w.Header().Set("ETag", cur.etag())
	return J{
		"LogList":          base64.StdEncoding.EncodeToString(cur.list),
		"Signature":        base64.StdEncoding.EncodeToString(cur.sig),
		"LogListTimestamp": cur.info.Timestamp.Format(time.RFC3339),
		"Version":          cur.info.Version,
	}, nil
}

// ktCTCacheControl lets browsers keep the list for an hour and then ask
// again with If-None-Match. The list is public and signed by Google, so a
// shared cache may keep it too; the client checks the signature whatever
// it gets.
const ktCTCacheControl = "public, max-age=3600, must-revalidate"

// etag names this list and signature: a new list from Google, or an
// import, changes it.
func (l *ktCTList) etag() string {
	h := sha256.New()
	h.Write(l.list)
	h.Write([]byte{0})
	h.Write(l.sig)
	return `"` + hex.EncodeToString(h.Sum(nil)[:16]) + `"`
}

// ktCTETag is the current list's ETag, "" when none is served.
func (s *Server) ktCTETag() string {
	s.ktCT.mu.Lock()
	cur := s.ktCT.cur
	s.ktCT.mu.Unlock()
	if !s.ktCTListOn() || cur == nil {
		return ""
	}
	return cur.etag()
}

// etagMatches reports whether an If-None-Match header names etag
// (RFC 9110 13.1.2: weak comparison, a list, or "*").
func etagMatches(header, etag string) bool {
	for _, t := range strings.Split(header, ",") {
		t = strings.TrimPrefix(strings.TrimSpace(t), "W/")
		if t == "*" || t == etag {
			return true
		}
	}
	return false
}
