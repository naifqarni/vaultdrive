package server_test

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/server"
)

// ctTestList is a CT log list in Google's v3 form, made at ts.
func ctTestList(ts time.Time, version string) []byte {
	return fmt.Appendf(nil, `{"version":%q,"log_list_timestamp":%q,"operators":[{"name":"Google","email":["x@example.test"],`+
		`"logs":[{"description":"Test log","log_id":"1219ENGn9XfCx+lf1wC/+YLJM1pl4dCzAXMXwMjFaXc=","key":"MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAE","url":"https://ct.example.test/","mmd":86400,"state":{"usable":{"timestamp":"2024-09-30T22:19:27Z"}}}],`+
		`"tiled_logs":[]}]}`, version, ts.UTC().Format(time.RFC3339))
}

func ctSign(t *testing.T, k *rsa.PrivateKey, list []byte) []byte {
	t.Helper()
	sum := sha256.Sum256(list)
	sig, err := rsa.SignPKCS1v15(rand.Reader, k, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return sig
}

// ctMirror serves log_list.json and log_list.sig, as Google does.
type ctMirror struct {
	mu        sync.Mutex
	list, sig []byte
	down      bool
}

func (m *ctMirror) set(list, sig []byte) {
	m.mu.Lock()
	m.list, m.sig = list, sig
	m.mu.Unlock()
}

func (m *ctMirror) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case m.down:
		http.Error(w, "down", http.StatusServiceUnavailable)
	case r.URL.Path == "/ct/log_list.json":
		w.Write(m.list)
	case r.URL.Path == "/ct/log_list.sig":
		w.Write(m.sig)
	default:
		http.NotFound(w, r)
	}
}

func TestKeyTransparencyCTLogList(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	defer server.SetCTLogListKey(&key.PublicKey)()
	mirror := &ctMirror{}
	ts := httptest.NewServer(mirror)
	defer ts.Close()

	now := time.Now().UTC().Truncate(time.Second)
	a := newTestACME(t)
	c, st, srv := newServerWith(t, server.Config{KTDomain: ktTestDomain, KTACME: a.config(), KTCTLogListURL: ts.URL + "/ct"})
	ctx := context.Background()

	// No list yet: nothing to serve, and the panel says so.
	if status, res := c.call("GET", "/kt/ct-log-list", nil); status != 404 || res["Code"] != 2501.0 {
		t.Fatalf("no list: %d %v", status, res)
	}
	if s := srv.KTCTStatus(); s["Stale"] != true || s["Fetch"] != true || s["Clients"] != "log" {
		t.Fatalf("status without a list: %v", s)
	}

	// Google's list: fetched, verified and served byte for byte.
	list1 := ctTestList(now.Add(-48*time.Hour), "1.0")
	mirror.set(list1, ctSign(t, key, list1))
	if err := srv.FetchKTCTLogList(ctx); err != nil {
		t.Fatal(err)
	}
	res := c.ok("GET", "/kt/ct-log-list", nil)
	if got, _ := base64.StdEncoding.DecodeString(res["LogList"].(string)); string(got) != string(list1) {
		t.Fatalf("served list: %q", got)
	}
	sig, _ := base64.StdEncoding.DecodeString(res["Signature"].(string))
	sum := sha256.Sum256(list1)
	if rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, sum[:], sig) != nil {
		t.Fatal("served signature does not verify")
	}
	if res["LogListTimestamp"] != now.Add(-48*time.Hour).Format(time.RFC3339) || res["Version"] != "1.0" {
		t.Fatalf("served: %v", res)
	}
	s := srv.KTCTStatus()
	if s["Stale"] != false || s["ListTime"] != now.Add(-48*time.Hour).Unix() || s["Cutoff"] != now.Add(-48*time.Hour+70*24*time.Hour).Unix() {
		t.Fatalf("status: %v", s)
	}
	// Anyone may read it, signed in or not.
	if status, _ := (&client{t: t, base: c.base}).call("GET", "/kt/ct-log-list", nil); status != 200 {
		t.Fatalf("signed out: %d", status)
	}

	// A browser holding this list gets an empty 304, and a new list
	// gets a new ETag.
	anon := &client{t: t, base: c.base}
	_, hdr, _ := anon.callRaw("GET", "/kt/ct-log-list", nil, nil)
	etag := hdr.Get("ETag")
	if etag == "" || !strings.HasPrefix(hdr.Get("Cache-Control"), "public, max-age=") {
		t.Fatalf("caching headers: %v", hdr)
	}
	if status, h2, body := anon.callRaw("GET", "/kt/ct-log-list", nil, map[string]string{"If-None-Match": "W/" + etag}); status != 304 || len(body) != 0 || h2.Get("ETag") != etag {
		t.Fatalf("revalidate: %d %v %q", status, h2, body)
	}
	if status, _, _ := anon.callRaw("GET", "/kt/ct-log-list", nil, map[string]string{"If-None-Match": `"other"`}); status != 200 {
		t.Fatalf("other etag: %d", status)
	}

	// The metric the alerts read.
	rec := httptest.NewRecorder()
	srv.MetricsHandler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	if want := fmt.Sprintf("vaultdrive_kt_ct_log_list_timestamp_seconds %d", now.Add(-48*time.Hour).Unix()); !strings.Contains(rec.Body.String(), want) &&
		!strings.Contains(rec.Body.String(), fmt.Sprintf("vaultdrive_kt_ct_log_list_timestamp_seconds %g", float64(now.Add(-48*time.Hour).Unix()))) {
		t.Fatalf("metrics lack %q", want)
	}

	// A list someone made up, or changed, is refused and the stored one stays.
	forged := ctTestList(now, "6.6")
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	for name, pair := range map[string][2][]byte{
		"signed by another key": {forged, ctSign(t, other, forged)},
		"changed after signing": {forged, ctSign(t, key, list1)},
		"no signature":          {forged, nil},
	} {
		mirror.set(pair[0], pair[1])
		if err := srv.FetchKTCTLogList(ctx); err == nil {
			t.Errorf("%s: fetched", name)
		}
	}
	// A list in the wrong shape, even signed.
	bad := []byte(`{"version":"2","log_list_timestamp":"` + now.Format(time.RFC3339) + `","operators":[{"name":"x","logs":[{"log_id":"short","key":"AA=="}],"tiled_logs":[]}]}`)
	mirror.set(bad, ctSign(t, key, bad))
	if err := srv.FetchKTCTLogList(ctx); err == nil {
		t.Error("malformed list: fetched")
	}
	if res := c.ok("GET", "/kt/ct-log-list", nil); res["Version"] != "1.0" {
		t.Fatalf("after refused lists: %v", res)
	}

	// An older list (a replay) does not replace a newer one; a newer one does.
	old := ctTestList(now.Add(-30*24*time.Hour), "0.9")
	mirror.set(old, ctSign(t, key, old))
	if err := srv.FetchKTCTLogList(ctx); err != nil {
		t.Fatal(err)
	}
	if res := c.ok("GET", "/kt/ct-log-list", nil); res["Version"] != "1.0" {
		t.Fatalf("older list replaced the newer: %v", res)
	}
	list2 := ctTestList(now.Add(-time.Hour), "1.1")
	mirror.set(list2, ctSign(t, key, list2))
	if err := srv.FetchKTCTLogList(ctx); err != nil {
		t.Fatal(err)
	}
	if res := c.ok("GET", "/kt/ct-log-list", nil); res["Version"] != "1.1" {
		t.Fatalf("newer list: %v", res)
	}
	if status, _, _ := anon.callRaw("GET", "/kt/ct-log-list", nil, map[string]string{"If-None-Match": etag}); status != 200 {
		t.Fatalf("old etag after a new list: %d", status)
	}

	// The import command, for a server that cannot reach Google.
	if _, err := server.ImportKTCTLogList(st, forged, ctSign(t, other, forged)); err == nil {
		t.Error("import of a forged list: accepted")
	}
	list3 := ctTestList(now.Add(-time.Minute), "1.2")
	info, err := server.ImportKTCTLogList(st, list3, ctSign(t, key, list3))
	if err != nil || info.Version != "1.2" {
		t.Fatalf("import: %v %v", info, err)
	}
	if _, err := server.ImportKTCTLogList(st, list2, ctSign(t, key, list2)); err == nil {
		t.Error("import of an older list: accepted")
	}
	if info, _, source, ok, err := server.KTCTLogListStatus(st); err != nil || !ok || info.Version != "1.2" || source != "import" {
		t.Fatalf("status: %v %s %v %v", info, source, ok, err)
	}
	if err := srv.ReloadKTCTLogList(ctx); err != nil {
		t.Fatal(err)
	}
	if res := c.ok("GET", "/kt/ct-log-list", nil); res["Version"] != "1.2" {
		t.Fatalf("after import: %v", res)
	}

	// A row changed in the database is not served.
	if _, err := st.DB.Exec(`UPDATE kt_ct_log_list SET list=?`, string(forged)); err != nil {
		t.Fatal(err)
	}
	if err := srv.ReloadKTCTLogList(ctx); err == nil {
		t.Error("changed row: loaded")
	}
}

func TestKeyTransparencyCTLogListStale(t *testing.T) {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	defer server.SetCTLogListKey(&key.PublicKey)()
	st := openTestStore(t, t.TempDir())
	old := ctTestList(time.Now().Add(-40*24*time.Hour), "1")
	if _, err := server.ImportKTCTLogList(st, old, ctSign(t, key, old)); err != nil {
		t.Fatal(err)
	}
	// A server whose clients verify, with fetching off (air-gapped): the
	// stale list shows in the panel's status.
	a := newTestACME(t)
	srv, err := server.New(testConfig(t, server.Config{DataDir: t.TempDir(), KTDomain: ktTestDomain, KTACME: a.config(), KTCTLogListURL: "off"}), st)
	if err != nil {
		t.Fatal(err)
	}
	if s := srv.KTCTStatus(); s["Stale"] != true || s["Fetch"] != false || s["Version"] != "1" {
		t.Fatalf("stale: %v", s)
	}
}

func TestKeyTransparencyCTLogListOff(t *testing.T) {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	defer server.SetCTLogListKey(&key.PublicKey)()
	// Without key transparency in the clients there is nothing to serve,
	// even with a list stored, and no status.
	c, st, srv := newServerWith(t, server.Config{})
	list := ctTestList(time.Now(), "1")
	if _, err := server.ImportKTCTLogList(st, list, ctSign(t, key, list)); err != nil {
		t.Fatal(err)
	}
	if status, _ := c.call("GET", "/kt/ct-log-list", nil); status != 404 {
		t.Fatalf("clients off: %d", status)
	}
	if s := srv.KTCTStatus(); s != nil {
		t.Fatalf("clients off: status %v", s)
	}
	// The setting takes an http(s) directory or off.
	for _, v := range []string{"ftp://x/", "https://", "https://user@x/", "https://x/?a=b", "not a url"} {
		if _, err := server.New(testConfig(t, server.Config{DataDir: t.TempDir(), KTCTLogListURL: v}), openTestStore(t, t.TempDir())); err == nil {
			t.Errorf("%q: accepted", v)
		}
	}
}

// The fetch loop fetches the list as soon as it starts.
func TestKeyTransparencyCTLogListRun(t *testing.T) {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	defer server.SetCTLogListKey(&key.PublicKey)()
	list := ctTestList(time.Now(), "7")
	mirror := &ctMirror{}
	mirror.set(list, ctSign(t, key, list))
	ts := httptest.NewServer(mirror)
	defer ts.Close()
	a := newTestACME(t)
	c, _, srv := newServerWith(t, server.Config{KTDomain: ktTestDomain, KTACME: a.config(), KTCTLogListURL: ts.URL + "/ct/"})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { srv.RunKTCTLogList(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		status, res := c.call("GET", "/kt/ct-log-list", nil)
		if status == 200 && res["Version"] == "7" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the loop did not fetch: %d %v", status, res)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
