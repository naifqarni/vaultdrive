// Command loadtest drives a vaultdrive server with simulated clients and
// reports throughput and latency per operation (docs/architecture.md,
// section 10).
//
// Each simulated client signs in once and then loops over a weighted mix
// of what the web client does: polling core and volume events, listing a
// folder, reading the user, creating folders and uploading small files.
// With -inprocess (the default) it starts its own server on a fresh SQLite
// database, so a run needs nothing but the repository:
//
//	go run ./tools/loadtest -clients 200 -duration 60s
//
// With -url it targets a running server; the users must then exist with
// the -password given (create them with "vaultdrive user add").
package main

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"math"
	mrand "math/rand/v2"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime/pprof"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ProtonMail/go-srp"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

type J = map[string]any

func main() {
	clients := flag.Int("clients", 50, "simulated clients, each its own user")
	duration := flag.Duration("duration", 30*time.Second, "how long to run the mix after signing in")
	think := flag.Duration("think", 0, "pause between one client's operations (0: as fast as possible)")
	url := flag.String("url", "", "target server; empty starts one in-process")
	password := flag.String("password", "loadtest password", "password of the load-test users")
	prefix := flag.String("prefix", "load", "user names are PREFIX0, PREFIX1, ...")
	db := flag.String("db", "", "metadata database of the in-process server: empty for SQLite, or a postgres:// URL")
	maxP99 := flag.Duration("max-p99", 0, "fail when any operation's p99 exceeds this (0: report only)")
	maxErrors := flag.Int("max-errors", -1, "fail when more requests than this failed (-1: report only)")
	jsonOut := flag.String("json", "", "also write the report as JSON to this file")
	mdOut := flag.String("markdown", "", "also write the report as a Markdown table to this file (appended, for $GITHUB_STEP_SUMMARY)")
	flag.Parse()

	base := *url
	if base == "" {
		var stop func()
		var err error
		base, stop, err = startServer(*clients, *prefix, *password, *db)
		if err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		defer stop()
	}
	rep, err := run(base, *clients, *duration, *think, *prefix, *password)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	rep.print(os.Stdout)
	if err := rep.writeFiles(*jsonOut, *mdOut); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	failed := false
	if bad := rep.over(*maxP99); *maxP99 > 0 && len(bad) > 0 {
		fmt.Fprintf(os.Stderr, "p99 over %v: %s\n", *maxP99, strings.Join(bad, ", "))
		failed = true
	}
	if n := rep.errors(); *maxErrors >= 0 && n > *maxErrors {
		fmt.Fprintf(os.Stderr, "%d requests failed (at most %d allowed)\n", n, *maxErrors)
		failed = true
	}
	if failed {
		os.Exit(1)
	}
	if rep.errors() > 0 {
		os.Exit(1)
	}
}

// startServer starts an in-process server with n users.
func startServer(n int, prefix, password, db string) (string, func(), error) {
	dir, err := os.MkdirTemp("", "vaultdrive-load-")
	if err != nil {
		return "", nil, err
	}
	st, err := store.OpenURL(db, dir)
	if err != nil {
		return "", nil, err
	}
	srv, err := server.New(server.Config{DataDir: dir, AnonRateLimit: -1, SessionRateLimit: -1, TenantRateLimit: -1,
		Logger: logger()}, st)
	if err != nil {
		return "", nil, err
	}
	// Creating accounts runs bcrypt and key generation; do it in parallel.
	errc := make(chan error, n)
	sem := make(chan struct{}, 8)
	for i := range n {
		sem <- struct{}{}
		go func() {
			defer func() { <-sem }()
			name := fmt.Sprintf("%s%d", prefix, i)
			_, err := account.Create(st, account.Params{Name: name, Email: name + "@load.test", Password: []byte(password), MaxSpace: 1 << 30})
			errc <- err
		}()
	}
	for range n {
		if err := <-errc; err != nil {
			return "", nil, err
		}
	}
	hs := httptest.NewServer(srv)
	return hs.URL, func() {
		hs.Close()
		if st.Dialect == "postgres" {
			fmt.Printf("transactions retried after a serialization failure: %d\n", st.TxRetries.Load())
		}
		st.Close()
		os.RemoveAll(dir)
	}, nil
}

// op is one kind of operation in the mix, with its weight.
type op struct {
	name   string
	weight int
	do     func(c *client) error
}

var mix = []op{
	{"poll core events", 35, func(c *client) error { return c.ok("GET", "/core/v4/events/"+c.coreEvent, nil, nil) }},
	{"poll volume events", 35, func(c *client) error {
		return c.ok("GET", "/drive/v2/volumes/"+c.volume+"/events/"+c.volEvent, nil, nil)
	}},
	{"list folder", 12, func(c *client) error {
		var out struct{ LinkIDs []string }
		if err := c.ok("GET", "/drive/v2/volumes/"+c.volume+"/folders/"+c.root+"/children", nil, &out); err != nil {
			return err
		}
		if len(out.LinkIDs) > 0 {
			ids := out.LinkIDs[:min(len(out.LinkIDs), 50)]
			return c.ok("POST", "/drive/v2/volumes/"+c.volume+"/links", J{"LinkIDs": ids}, nil)
		}
		return nil
	}},
	{"get user", 8, func(c *client) error { return c.ok("GET", "/core/v4/users", nil, nil) }},
	{"create folder", 5, func(c *client) error {
		n := c.next()
		return c.ok("POST", "/drive/v2/volumes/"+c.volume+"/folders", J{
			"ParentLinkID": c.root, "NodeKey": "k", "NodeHashKey": "hk", "NodePassphrase": "p", "NodePassphraseSignature": "s",
			"SignatureEmail": c.email, "Name": "enc:f" + n, "Hash": "hash:f" + n}, nil)
	}},
	{"upload small file", 5, func(c *client) error { return c.smallFile() }},
}

type client struct {
	hc                  *http.Client
	base, uid, tok      string
	email               string
	volume, root        string
	coreEvent, volEvent string
	seq                 int
	id                  int
}

func (c *client) next() string { c.seq++; return fmt.Sprintf("%d-%d", c.id, c.seq) }

// call sends a request; out, when not nil, receives the JSON answer.
func (c *client) do(method, path string, body io.Reader, ctype string, out any) error {
	req, err := http.NewRequest(method, c.base+path, body)
	if err != nil {
		return err
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	if c.uid != "" {
		req.Header.Set("x-pm-uid", c.uid)
		req.Header.Set("Authorization", "Bearer "+c.tok)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	var env struct{ Code int }
	json.Unmarshal(raw, &env)
	if resp.StatusCode != 200 || (env.Code != 1000 && env.Code != 1001) {
		return fmt.Errorf("%s %s: %d %s", method, path, resp.StatusCode, bytes.TrimSpace(raw[:min(len(raw), 200)]))
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

func (c *client) ok(method, path string, body J, out any) error {
	var rd io.Reader
	ctype := ""
	if body != nil {
		b, _ := json.Marshal(body)
		rd, ctype = bytes.NewReader(b), "application/json"
	}
	return c.do(method, path, rd, ctype, out)
}

func (c *client) login(name, password string) error {
	var info struct {
		Version                                    int
		Salt, Modulus, ServerEphemeral, SRPSession string
	}
	if err := c.ok("POST", "/core/v4/auth/info", J{"Username": name}, &info); err != nil {
		return err
	}
	auth, err := srp.NewAuth(info.Version, name, []byte(password), info.Salt, info.Modulus, info.ServerEphemeral)
	if err != nil {
		return err
	}
	proofs, err := auth.GenerateProofs(2048)
	if err != nil {
		return err
	}
	var res struct{ UID, AccessToken string }
	if err := c.ok("POST", "/core/v4/auth", J{"Username": name, "SRPSession": info.SRPSession,
		"ClientEphemeral": base64.StdEncoding.EncodeToString(proofs.ClientEphemeral),
		"ClientProof":     base64.StdEncoding.EncodeToString(proofs.ClientProof)}, &res); err != nil {
		return err
	}
	c.uid, c.tok = res.UID, res.AccessToken
	return nil
}

// setup signs in and creates the volume, as the web client does on first use.
func (c *client) setup(name, password string) error {
	if err := c.login(name, password); err != nil {
		return err
	}
	var addrs struct {
		Addresses []struct {
			ID, Email string
			Keys      []struct{ ID string }
		}
	}
	if err := c.ok("GET", "/core/v4/addresses", nil, &addrs); err != nil {
		return err
	}
	if len(addrs.Addresses) == 0 || len(addrs.Addresses[0].Keys) == 0 {
		return errors.New("user has no address key")
	}
	a := addrs.Addresses[0]
	c.email = a.Email
	var vol struct{ Volume struct{ ID string } }
	if err := c.ok("POST", "/drive/volumes", J{"AddressID": a.ID, "AddressKeyID": a.Keys[0].ID,
		"ShareKey": "sk", "SharePassphrase": "sp", "SharePassphraseSignature": "sps",
		"FolderName": "root", "FolderKey": "rk", "FolderPassphrase": "rp", "FolderPassphraseSignature": "rps", "FolderHashKey": "rhk"}, &vol); err != nil {
		return err
	}
	var my struct {
		Link struct{ Link struct{ LinkID string } }
	}
	if err := c.ok("GET", "/drive/v2/shares/my-files", nil, &my); err != nil {
		return err
	}
	c.volume, c.root = vol.Volume.ID, my.Link.Link.LinkID
	var ev struct{ EventID string }
	if err := c.ok("GET", "/core/v4/events/latest", nil, &ev); err != nil {
		return err
	}
	c.coreEvent = ev.EventID
	if err := c.ok("GET", "/drive/volumes/"+c.volume+"/events/latest", nil, &ev); err != nil {
		return err
	}
	c.volEvent = ev.EventID
	return nil
}

func (c *client) smallFile() error {
	n := c.next()
	ckp := random(64)
	block := random(4096 + mrand.IntN(60000))
	tok := make([]byte, 32)
	for i := range tok {
		tok[i] = ckp[32+i] ^ block[i]
	}
	meta := J{"ParentLinkID": c.root, "Name": "enc:s" + n, "NameHash": "hash:s" + n, "NodePassphrase": "p", "NodePassphraseSignature": "s",
		"SignatureEmail": c.email, "NodeKey": "k", "MIMEType": "application/octet-stream", "ContentKeyPacket": base64.StdEncoding.EncodeToString(ckp),
		"ContentKeyPacketSignature": "cks", "ManifestSignature": "m", "ContentBlockEncSignature": "es",
		"ContentBlockVerificationToken": base64.StdEncoding.EncodeToString(tok), "XAttr": "x", "ChecksumVerified": true}
	buf := &bytes.Buffer{}
	mw := multipart.NewWriter(buf)
	fw, _ := mw.CreateFormFile("Metadata", "Metadata")
	json.NewEncoder(fw).Encode(meta)
	fw, _ = mw.CreateFormFile("ContentBlock", "ContentBlock")
	fw.Write(block)
	mw.Close()
	return c.do("POST", "/drive/v2/volumes/"+c.volume+"/files/small", buf, mw.FormDataContentType(), nil)
}

func random(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}

// report collects latencies per operation.
type report struct {
	mu       sync.Mutex
	lat      map[string][]time.Duration
	errs     map[string]int
	firstErr map[string]string
	elapsed  time.Duration
	clients  int
	setup    time.Duration
}

func (r *report) add(name string, d time.Duration, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lat[name] = append(r.lat[name], d)
	if err != nil {
		r.errs[name]++
		if r.firstErr[name] == "" {
			r.firstErr[name] = err.Error()
		}
	}
}

func pct(ds []time.Duration, p float64) time.Duration {
	if len(ds) == 0 {
		return 0
	}
	return ds[int(math.Ceil(p*float64(len(ds))))-1]
}

func (r *report) errors() int {
	n := 0
	for _, e := range r.errs {
		n += e
	}
	return n
}

func (r *report) over(limit time.Duration) []string {
	var bad []string
	for name, ds := range r.lat {
		sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
		if pct(ds, 0.99) > limit {
			bad = append(bad, name)
		}
	}
	sort.Strings(bad)
	return bad
}

func (r *report) print(w io.Writer) {
	total := 0
	names := make([]string, 0, len(r.lat))
	for name, ds := range r.lat {
		names = append(names, name)
		total += len(ds)
	}
	sort.Strings(names)
	fmt.Fprintf(w, "%d clients, setup %v, mix %v: %d requests, %.0f req/s, %d errors\n\n",
		r.clients, r.setup.Round(time.Millisecond), r.elapsed.Round(time.Millisecond), total, float64(total)/r.elapsed.Seconds(), r.errors())
	fmt.Fprintf(w, "%-20s %8s %8s %9s %9s %9s %9s %7s\n", "operation", "count", "req/s", "p50", "p95", "p99", "max", "errors")
	for _, name := range names {
		ds := r.lat[name]
		sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
		fmt.Fprintf(w, "%-20s %8d %8.1f %9v %9v %9v %9v %7d\n", name, len(ds), float64(len(ds))/r.elapsed.Seconds(),
			pct(ds, .5).Round(10*time.Microsecond), pct(ds, .95).Round(10*time.Microsecond), pct(ds, .99).Round(10*time.Microsecond),
			ds[len(ds)-1].Round(10*time.Microsecond), r.errs[name])
	}
	for _, name := range names {
		if e := r.firstErr[name]; e != "" {
			fmt.Fprintf(w, "first error in %s: %s\n", name, e)
		}
	}
}

func run(base string, n int, duration, think time.Duration, prefix, password string) (*report, error) {
	tr := &http.Transport{MaxIdleConns: n * 2, MaxIdleConnsPerHost: n * 2}
	rep := &report{lat: map[string][]time.Duration{}, errs: map[string]int{}, firstErr: map[string]string{}, clients: n}
	clients := make([]*client, n)
	start := time.Now()
	errc := make(chan error, n)
	sem := make(chan struct{}, 16)
	for i := range n {
		clients[i] = &client{hc: &http.Client{Transport: tr, Timeout: 60 * time.Second}, base: base, id: i}
		sem <- struct{}{}
		go func() {
			defer func() { <-sem }()
			errc <- clients[i].setup(fmt.Sprintf("%s%d", prefix, i), password)
		}()
	}
	for range n {
		if err := <-errc; err != nil {
			return nil, fmt.Errorf("setup: %w", err)
		}
	}
	rep.setup = time.Since(start)

	if path := os.Getenv("LOADTEST_CPUPROFILE"); path != "" {
		if f, err := os.Create(path); err == nil {
			pprof.StartCPUProfile(f)
			defer func() { pprof.StopCPUProfile(); f.Close() }()
		}
	}
	weights := 0
	for _, o := range mix {
		weights += o.weight
	}
	var stop atomic.Bool
	var wg sync.WaitGroup
	start = time.Now()
	for _, c := range clients {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !stop.Load() {
				pick := mrand.IntN(weights)
				o := mix[0]
				for _, x := range mix {
					if pick < x.weight {
						o = x
						break
					}
					pick -= x.weight
				}
				t0 := time.Now()
				err := o.do(c)
				rep.add(o.name, time.Since(t0), err)
				if think > 0 {
					time.Sleep(think)
				}
			}
		}()
	}
	time.Sleep(duration)
	if path := os.Getenv("LOADTEST_GOROUTINES"); path != "" {
		if f, err := os.Create(path); err == nil {
			pprof.Lookup("goroutine").WriteTo(f, 2)
			f.Close()
		}
	}
	stop.Store(true)
	wg.Wait()
	rep.elapsed = time.Since(start)
	return rep, nil
}

// logger discards the server's log unless LOADTEST_LOG is set, when errors
// go to standard error.
func logger() *slog.Logger {
	if os.Getenv("LOADTEST_LOG") == "" {
		return slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
}
