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
// the -password given (create them with -create-users, or "vaultdrive user
// add").
//
// -scenario picks what the clients do (scenarios.go): the web client's mix
// above ("web", the default), or one path at a time: SRP sign-in, block
// upload and download, sharing, office co-editing; or
// "active", people at a human pace; or "org", one organization's busiest
// hour (org.go). -levels runs the scenario at several
// client counts and prints the curve.
package main

import (
	"bytes"
	"crypto/rand"
	"database/sql"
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
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ProtonMail/go-srp"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/blobstore"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

type J = map[string]any

// loadTestSecretsKey seals the in-process server's secrets. Load tests only:
// it is public.
const loadTestSecretsKey = "bG9hZC10ZXN0IHNlY3JldHMga2V5LCBwdWJsaWMhISE="

func main() {
	clients := flag.Int("clients", 50, "simulated clients, each its own user")
	duration := flag.Duration("duration", 30*time.Second, "how long to run the mix after signing in")
	think := flag.Duration("think", 0, "pause between one client's operations (0: as fast as possible)")
	url := flag.String("url", "", "target server; empty starts one in-process")
	password := flag.String("password", "loadtest password", "password of the load-test users")
	prefix := flag.String("prefix", "load", "user names are PREFIX0, PREFIX1, ...")
	db := flag.String("db", "", "metadata database of the in-process server: empty for SQLite, or a postgres:// URL")
	maxP99 := flag.Duration("max-p99", 0, "fail when any operation's p99 exceeds this (0: report only)")
	sloSpec := flag.String("slo", "", "fail when an operation's p95 is over its service level: \"default\" (docs/performance.md) or pattern=p95,... (first match applies, - exempts)")
	maxErrors := flag.Int("max-errors", 0, "fail when more requests than this failed (-1: report only)")
	jsonOut := flag.String("json", "", "also write the report as JSON to this file")
	mdOut := flag.String("markdown", "", "also write the report as a Markdown table to this file (appended, for $GITHUB_STEP_SUMMARY)")
	blocksSpec := flag.String("blocks", "", "block store of the in-process server (or, with -create-users, unused): empty for the data directory, or s3://...")
	mirrorSpec := flag.String("blocks-mirror", "", "second block store of the in-process server, mirroring the first (docs/storage.md): a directory, s3://..., or \"data\" for a directory next to the database")
	flag.StringVar(&opts.scenario, "scenario", "web", "what clients do: web, signin, blocks, share, office, active or org (see scenarios.go, org.go)")
	levels := flag.String("levels", "", "comma-separated client counts to run one after another (default: -clients)")
	flag.IntVar(&opts.fileMiB, "file-mib", 16, "blocks: size of each uploaded file in MiB, in 4 MiB blocks")
	flag.IntVar(&opts.roomSize, "room-size", 5, "office: editors per file")
	flag.Float64Var(&opts.officeRate, "office-rate", 2, "office: edits each editor sends per second")
	create := flag.Int("create-users", 0, "create this many users in -db (with -data) and exit, for a run against -url")
	data := flag.String("data", "", "with -create-users: the server's data directory (for SQLite)")
	speed := flag.Float64("speed", 1, "active, org: each client acts this many times faster than one person, so it stands for this many people")
	oneOrg := flag.Bool("org", false, "make the users members of one organization (always on for -scenario org)")
	flag.Float64Var(&orgOpts.active, "active", 0.3, "org: share of the members working at once (the rest only have the apps open)")
	flag.Float64Var(&orgOpts.editors, "editors", 0.1, "org: share of the members editing in Docs, in rooms of -room-size")
	flag.DurationVar(&orgOpts.poll, "poll", 30*time.Second, "org: how often each open tab polls its event loops")
	flag.DurationVar(&orgOpts.rush, "rush", 15*time.Minute, "org: each member signs in about once in this long (the morning rush)")
	flag.DurationVar(&orgOpts.docsTick, "docs-every", 2*time.Second, "org: how often a Docs editor sends an update")
	flag.Float64Var(&orgOpts.minMiB, "min-mib", 1, "org: smallest uploaded file in MiB")
	flag.Float64Var(&orgOpts.maxMiB, "max-mib", 50, "org: largest uploaded file in MiB (sizes are log-uniform)")
	flag.IntVar(&orgOpts.folders, "seed-folders", 4, "org: folders each member has at the start")
	flag.IntVar(&orgOpts.files, "seed-files", 100, "org: small files each member has at the start, spread over the folders")
	flag.IntVar(&orgOpts.events, "seed-events", 20, "org: meetings in each member's calendar this week")
	flag.BoolVar(&orgOpts.nat, "nat", false, "org: every member comes from one address, as from behind an office's NAT (default: one address each)")
	watch := flag.String("watch-pid", "", "comma-separated process IDs (the server, the database) whose CPU and peak memory to report for each run (Linux)")
	watchCPUs := flag.String("watch-cpus", "", "comma-separated CPU numbers whose busy time to report for each run, e.g. the cores taskset pins the server and database to (Linux)")
	watchDir := flag.String("watch-dir", "", "a directory (the server's data directory) whose growth to report for each run")
	watchDB := flag.Bool("watch-db", false, "with -url and a postgres:// -db: report the database's growth and its most connections for each run")
	rateLimits := flag.Bool("rate-limits", false, "keep the in-process server's default rate limits (default: off, since every client comes from one address)")
	flag.Parse()

	if opts.scenario == "org" {
		*oneOrg = true
		orgOpts.speed = *speed
	}
	if *create > 0 {
		st, err := store.OpenURL(*db, *data)
		if err == nil {
			// The server's secrets key, to open the secrets it sealed.
			var keys *store.SecretsKeys
			keys, _, err = store.LoadSecretsKeys(store.SecretsKeySource{
				Env: os.Getenv("VAULTDRIVE_SECRETS_KEY"), File: os.Getenv("VAULTDRIVE_SECRETS_KEY_FILE"), DataDir: *data}, false)
			if keys != nil {
				st.SetSecretsKeys(keys)
			}
			if errors.Is(err, store.ErrNoSecretsKey) {
				err = nil
			}
		}
		if err == nil {
			err = createUsers(st, *create, *prefix, *password)
			if err == nil && *oneOrg {
				err = joinOneOrg(st, *prefix, *create)
			}
			st.Close()
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		return
	}
	counts := []int{*clients}
	if *levels != "" {
		counts = nil
		for _, f := range strings.Split(*levels, ",") {
			var n int
			if _, err := fmt.Sscan(strings.TrimSpace(f), &n); err != nil || n < 1 {
				fmt.Fprintln(os.Stderr, "error: bad -levels")
				os.Exit(1)
			}
			counts = append(counts, n)
		}
	}
	most := slices.Max(counts)
	if opts.scenario == "share" || opts.scenario == "office" || opts.scenario == "org" {
		most = max(most, 2)
	}
	sc, ok := scenarios[opts.scenario]
	if !ok {
		fmt.Fprintln(os.Stderr, "error: unknown -scenario", opts.scenario)
		os.Exit(1)
	}
	if sc.pace > 0 && *speed > 0 {
		sc.pace = time.Duration(float64(sc.pace) / *speed)
	}

	slos, err := parseSLOs(*sloSpec)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}

	base := *url
	if base == "" {
		var stop func()
		var err error
		base, stop, err = startServer(most, *prefix, *password, *db, *blocksSpec, *mirrorSpec, *oneOrg, *rateLimits)
		if err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		defer stop()
	}
	all, setup, err := signIn(base, most, *prefix, *password)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	if sc.prepare != nil {
		if err := sc.prepare(all); err != nil {
			fmt.Fprintln(os.Stderr, "error: prepare:", err)
			os.Exit(1)
		}
	}
	var wdb *sql.DB
	if *watchDB && *url != "" && strings.HasPrefix(*db, "postgres") {
		st, err := store.OpenURL(*db, "")
		if err != nil {
			fmt.Fprintln(os.Stderr, "error: -watch-db:", err)
			os.Exit(1)
		}
		defer st.Close()
		wdb = st.DB
	}
	failed := false
	var curve []*report
	for _, n := range counts {
		w := startWatch(*watch, *watchCPUs, *watchDir, wdb)
		rep := run(sc, all[:n], *duration, *think)
		w.end()
		rep.setup = setup
		rep.print(os.Stdout)
		w.print(os.Stdout)
		fmt.Println()
		// The JSON file holds the last level; the Markdown file gets each.
		if err := rep.writeFiles(*jsonOut, *mdOut); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		curve = append(curve, rep)
		if bad := rep.over(*maxP99); *maxP99 > 0 && len(bad) > 0 {
			fmt.Fprintf(os.Stderr, "p99 over %v: %s\n", *maxP99, strings.Join(bad, ", "))
			failed = true
		}
		if bad := rep.missedSLOs(slos); len(bad) > 0 {
			fmt.Fprintf(os.Stderr, "service levels missed: %s\n", strings.Join(bad, "; "))
			failed = true
		}
		if n := rep.errors(); *maxErrors >= 0 && n > *maxErrors {
			fmt.Fprintf(os.Stderr, "%d requests failed (at most %d allowed)\n", n, *maxErrors)
			failed = true
		}
	}
	if len(curve) > 1 {
		printCurve(os.Stdout, curve)
	}
	if failed {
		os.Exit(1)
	}
}

// createUsers makes n users in parallel: account creation runs bcrypt and
// key generation.
func createUsers(st *store.Store, n int, prefix, password string) error {
	errc := make(chan error, n)
	sem := make(chan struct{}, 8)
	for i := range n {
		sem <- struct{}{}
		go func() {
			defer func() { <-sem }()
			name := fmt.Sprintf("%s%d", prefix, i)
			_, err := account.Create(st, account.Params{Name: name, Email: name + "@load.test", Password: []byte(password), MaxSpace: 1 << 40})
			errc <- err
		}()
	}
	for range n {
		if err := <-errc; err != nil {
			return err
		}
	}
	return nil
}

// startServer starts an in-process server with n users.
func startServer(n int, prefix, password, db, blocksSpec, mirrorSpec string, oneOrg, rateLimits bool) (string, func(), error) {
	dir, err := os.MkdirTemp("", "vaultdrive-load-")
	if err != nil {
		return "", nil, err
	}
	st, err := store.OpenURL(db, dir)
	if err != nil {
		return "", nil, err
	}
	if mirrorSpec == "data" {
		mirrorSpec = dir + "/blocks-mirror"
	}
	blocks, err := blobstore.OpenMirrored(blocksSpec, mirrorSpec, dir, blobstore.MirrorOptions{Logger: logger()})
	if err != nil {
		return "", nil, err
	}
	// Each run has a fresh data directory, so a database kept from an
	// earlier run (-db postgres://...) has audit chains signed with a key
	// that is gone; a load test starts a new one.
	// The secrets key is fixed for the same reason: a kept database's
	// sealed secrets open in the next run.
	cfg := server.Config{DataDir: dir, Blocks: blocks, AnonRateLimit: -1, SessionRateLimit: -1, TenantRateLimit: -1,
		AuditAcceptNewKey: true, SecretsKey: loadTestSecretsKey, Logger: logger()}
	if rateLimits {
		cfg.AnonRateLimit, cfg.SessionRateLimit, cfg.TenantRateLimit = 0, 0, 0
	}
	srv, err := server.New(cfg, st)
	if err != nil {
		return "", nil, err
	}
	if err := createUsers(st, n, prefix, password); err != nil {
		return "", nil, err
	}
	if oneOrg {
		if err := joinOneOrg(st, prefix, n); err != nil {
			return "", nil, fmt.Errorf("organization: %w", err)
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

var webMix = []op{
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
	addressID           string
	seq                 int
	id                  int
	name, password      string
	// file is a small file of this client's, for the office scenario.
	file string
	// up and down count block bytes moved, for the blocks scenario.
	up, down *atomic.Int64
	// partner is the client this one shares with.
	partner *client
	// rec records a part of an operation (scenarios.go).
	rec func(name string, d time.Duration, err error)
	mu  sync.Mutex
	// files are the files this client uploaded (active scenario).
	files []*file
	// addr, when set, is the address this client's requests come from,
	// sent as X-Forwarded-For (the server trusts it from loopback).
	addr string
	// org holds what the org scenario set up for this client (org.go).
	org *orgState
}

func (c *client) setAddr(req *http.Request) {
	if c.addr != "" {
		req.Header.Set("X-Forwarded-For", c.addr)
	}
}

// runID keeps names unique across runs against the same server.
var runID = base64.RawURLEncoding.EncodeToString(random(6))

func (c *client) next() string { c.seq++; return fmt.Sprintf("%s-%d-%d", runID, c.id, c.seq) }

// call sends a request; out, when not nil, receives the JSON answer.
func (c *client) do(method, path string, body io.Reader, ctype string, out any) error {
	req, err := http.NewRequest(method, c.base+path, body)
	if err != nil {
		return err
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	c.setAddr(req)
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
	auth, err := srpAuth(info.Version, name, password, info.Salt, info.Modulus, info.ServerEphemeral)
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

// The client's half of SRP hashes the password with bcrypt and checks the
// modulus signature, which costs the load generator more CPU than the
// server's half costs the server. Both depend only on the user, salt and
// modulus, so they are done once per user and reused: what is measured is
// the server.
var (
	srpMu    sync.Mutex
	srpCache = map[string]*srp.Auth{}
)

func srpAuth(version int, name, password, salt, modulus, ephemeral string) (*srp.Auth, error) {
	key := fmt.Sprint(version, "\x00", name, "\x00", salt, "\x00", modulus)
	srpMu.Lock()
	cached := srpCache[key]
	srpMu.Unlock()
	if cached == nil {
		a, err := srp.NewAuth(version, name, []byte(password), salt, modulus, ephemeral)
		if err != nil {
			return nil, err
		}
		srpMu.Lock()
		srpCache[key] = a
		srpMu.Unlock()
		return a, nil
	}
	eph, err := base64.StdEncoding.DecodeString(ephemeral)
	if err != nil {
		return nil, err
	}
	return &srp.Auth{Modulus: cached.Modulus, HashedPassword: cached.HashedPassword, Version: cached.Version, ServerEphemeral: eph}, nil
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
	c.addressID = a.ID
	var vol struct{ Volume struct{ ID string } }
	if err := c.ok("POST", "/drive/volumes", J{"AddressID": a.ID, "AddressKeyID": a.Keys[0].ID,
		"ShareKey": "sk", "SharePassphrase": "sp", "SharePassphraseSignature": "sps",
		"FolderName": "root", "FolderKey": "rk", "FolderPassphrase": "rp", "FolderPassphraseSignature": "rps", "FolderHashKey": "rhk"}, &vol); err != nil {
		// A run against a server that earlier runs used: the volume exists.
		var vols struct{ Volumes []struct{ VolumeID string } }
		if err2 := c.ok("GET", "/drive/volumes", nil, &vols); err2 != nil || len(vols.Volumes) == 0 {
			return err
		}
		vol.Volume.ID = vols.Volumes[0].VolumeID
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
	_, err := c.smallFileID()
	return err
}

// smallFileID uploads a small file and returns its link ID.
func (c *client) smallFileID() (string, error) {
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
	var out struct{ LinkID string }
	err := c.do("POST", "/drive/v2/volumes/"+c.volume+"/files/small", buf, mw.FormDataContentType(), &out)
	return out.LinkID, err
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
	scenario string
	// up and down are block bytes moved (blocks scenario).
	up, down int64
}

// slowLog, from LOADTEST_SLOW (a duration), prints every operation slower
// than that with the time it ended, to line stalls up with the server's log.
var slowLog, _ = time.ParseDuration(os.Getenv("LOADTEST_SLOW"))

func (r *report) add(name string, d time.Duration, err error) {
	if slowLog > 0 && d > slowLog {
		fmt.Fprintf(os.Stderr, "slow: %s %s %v\n", time.Now().UTC().Format("15:04:05.000"), name, d.Round(time.Millisecond))
	}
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
	fmt.Fprintf(w, "%s, %d clients, setup %v, mix %v: %d operations, %.0f ops/s, %d errors\n",
		r.scenario, r.clients, r.setup.Round(time.Millisecond), r.elapsed.Round(time.Millisecond), total, float64(total)/r.elapsed.Seconds(), r.errors())
	if r.up+r.down > 0 {
		fmt.Fprintf(w, "blocks: %.1f MiB/s up, %.1f MiB/s down\n", float64(r.up)/(1<<20)/r.elapsed.Seconds(), float64(r.down)/(1<<20)/r.elapsed.Seconds())
	}
	fmt.Fprintln(w)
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

// signIn signs n clients in and sets up their volumes.
func signIn(base string, n int, prefix, password string) ([]*client, time.Duration, error) {
	tr := &http.Transport{MaxIdleConns: n * 2, MaxIdleConnsPerHost: n * 2}
	clients := make([]*client, n)
	start := time.Now()
	errc := make(chan error, n)
	sem := make(chan struct{}, 16)
	var up, down atomic.Int64
	for i := range n {
		name := fmt.Sprintf("%s%d", prefix, i)
		clients[i] = &client{hc: &http.Client{Transport: tr, Timeout: 120 * time.Second}, base: base, id: i,
			name: name, password: password, up: &up, down: &down, addr: clientAddr(i)}
		sem <- struct{}{}
		go func() {
			defer func() { <-sem }()
			errc <- clients[i].setup(name, password)
		}()
	}
	for range n {
		if err := <-errc; err != nil {
			return nil, 0, fmt.Errorf("setup: %w", err)
		}
	}
	for i, c := range clients {
		c.partner = clients[(i+1)%n]
	}
	return clients, time.Since(start), nil
}

// run runs a scenario with the given clients for the duration.
func run(sc scenario, clients []*client, duration, think time.Duration) *report {
	rep := &report{lat: map[string][]time.Duration{}, errs: map[string]int{}, firstErr: map[string]string{},
		clients: len(clients), scenario: sc.name}
	up0, down0 := clients[0].up.Load(), clients[0].down.Load()
	for _, c := range clients {
		c.rec = rep.add
	}
	if path := os.Getenv("LOADTEST_CPUPROFILE"); path != "" {
		if f, err := os.Create(path); err == nil {
			pprof.StartCPUProfile(f)
			defer func() { pprof.StopCPUProfile(); f.Close() }()
		}
	}
	var stop atomic.Bool
	var wg sync.WaitGroup
	start := time.Now()
	if sc.run != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sc.run(clients, rep, &stop)
		}()
	} else {
		weights := 0
		for _, o := range sc.mix {
			weights += o.weight
		}
		for _, c := range clients {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if sc.pace > 0 {
					// Spread the first operations over one pause.
					time.Sleep(time.Duration(mrand.Int64N(int64(sc.pace))))
				}
				for !stop.Load() {
					pick := mrand.IntN(weights)
					o := sc.mix[0]
					for _, x := range sc.mix {
						if pick < x.weight {
							o = x
							break
						}
						pick -= x.weight
					}
					t0 := time.Now()
					err := o.do(c)
					rep.add(o.name, time.Since(t0), err)
					switch {
					case sc.pace > 0:
						// People: exponential pauses with the given mean,
						// cut short when the run ends.
						d := time.Duration(mrand.ExpFloat64() * float64(sc.pace))
						for d > 0 && !stop.Load() {
							step := min(d, time.Second)
							time.Sleep(step)
							d -= step
						}
					case think > 0:
						time.Sleep(think)
					}
				}
			}()
		}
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
	rep.up, rep.down = clients[0].up.Load()-up0, clients[0].down.Load()-down0
	return rep
}

// printCurve prints one line per client count: throughput and the slowest
// operation's latency percentiles.
func printCurve(w io.Writer, curve []*report) {
	fmt.Fprintf(w, "%s curve\n%8s %9s %9s %9s %9s %9s %7s\n", curve[0].scenario, "clients", "ops/s", "MiB/s", "p50", "p95", "p99", "errors")
	for _, r := range curve {
		var all []time.Duration
		for _, ds := range r.lat {
			all = append(all, ds...)
		}
		sort.Slice(all, func(i, j int) bool { return all[i] < all[j] })
		fmt.Fprintf(w, "%8d %9.0f %9.1f %9v %9v %9v %7d\n", r.clients, float64(len(all))/r.elapsed.Seconds(),
			float64(r.up+r.down)/(1<<20)/r.elapsed.Seconds(),
			pct(all, .5).Round(100*time.Microsecond), pct(all, .95).Round(100*time.Microsecond), pct(all, .99).Round(100*time.Microsecond), r.errors())
	}
}

// logger discards the server's log unless LOADTEST_LOG is set, when errors
// go to standard error.
func logger() *slog.Logger {
	if os.Getenv("LOADTEST_LOG") == "" {
		return slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
}
