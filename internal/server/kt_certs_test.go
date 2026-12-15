package server_test

import (
	"context"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ProtonMail/gopenpgp/v2/crypto"
	"github.com/letsencrypt/pebble/v2/ca"
	"github.com/letsencrypt/pebble/v2/db"
	"github.com/letsencrypt/pebble/v2/va"
	"github.com/letsencrypt/pebble/v2/wfe"
	"github.com/miekg/dns"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/kt"
	"github.com/naifqarni/vaultdrive/internal/server"
)

const ktTestDomain = "kt.example.test"

// testACME is a Pebble certificate authority inside the test. It validates
// HTTP-01 for real: a DNS server sends every name to 127.0.0.1, and the
// validation goes to the vaultdrive test server's port.
type testACME struct {
	srv  *httptest.Server
	ca   *ca.CAImpl
	mu   sync.Mutex
	h    http.Handler
	down bool
	// before sees each request to the authority before it is served.
	before  func(*http.Request)
	dnsAddr string
}

func newTestACME(t *testing.T) *testACME {
	t.Setenv("PEBBLE_VA_NOSLEEP", "1")
	t.Setenv("PEBBLE_WFE_NONCEREJECT", "0")
	t.Setenv("PEBBLE_AUTHZREUSE", "0")
	a := &testACME{}
	// Pebble asks over TCP.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ds := &dns.Server{Listener: ln, Handler: dns.HandlerFunc(func(w dns.ResponseWriter, m *dns.Msg) {
		r := new(dns.Msg)
		r.SetReply(m)
		for _, q := range m.Question {
			if q.Qtype == dns.TypeA {
				r.Answer = append(r.Answer, &dns.A{
					Hdr: dns.RR_Header{Name: q.Name, Rrtype: dns.TypeA, Class: dns.ClassINET},
					A:   net.IPv4(127, 0, 0, 1),
				})
			}
		}
		_ = w.WriteMsg(r)
	})}
	go func() { _ = ds.ActivateAndServe() }()
	t.Cleanup(func() { _ = ds.Shutdown() })
	a.dnsAddr = ln.Addr().String()
	a.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		h, down, before := a.h, a.down, a.before
		a.mu.Unlock()
		if before != nil {
			before(r)
		}
		if h == nil || down {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(a.srv.Close)
	return a
}

func (a *testACME) config() server.KTACMEConfig {
	return server.KTACMEConfig{Directory: a.srv.URL + wfe.DirectoryPath, HTTPClient: a.srv.Client()}
}

// start starts the authority once the vaultdrive server is up at base.
func (a *testACME) start(t *testing.T, base string) {
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	logger := log.New(io.Discard, "", 0)
	store := db.NewMemoryStore()
	a.ca = ca.New(logger, store, "", "ecdsa", 0, 1, map[string]ca.Profile{"default": {Description: "default"}})
	v := va.New(logger, port, 0, false, a.dnsAddr, store)
	w := wfe.New(logger, store, v, a.ca, []string{"pebble.letsencrypt.org"}, false, false, 1, 1)
	a.mu.Lock()
	a.h = w.Handler()
	a.mu.Unlock()
}

func (a *testACME) setDown(down bool) {
	a.mu.Lock()
	a.down = down
	a.mu.Unlock()
}

func parseChain(t *testing.T, s string) []*x509.Certificate {
	t.Helper()
	var certs []*x509.Certificate
	rest := []byte(s)
	for {
		var b *pem.Block
		b, rest = pem.Decode(rest)
		if b == nil {
			break
		}
		c, err := x509.ParseCertificate(b.Bytes)
		if err != nil {
			t.Fatal(err)
		}
		certs = append(certs, c)
	}
	if len(certs) < 2 {
		t.Fatalf("chain of %d certificates", len(certs))
	}
	return certs
}

// checkEpochCert checks an epoch's certificate as the web client does
// (verifyEpoch): a chain to the authority's root at ClaimedTime, and the
// longest name made of the chain hash, the certificate time and the epoch.
func checkEpochCert(t *testing.T, a *testACME, e J) {
	t.Helper()
	chain := parseChain(t, e["Certificate"].(string))
	// The web client splits the chain on blank lines (parseCertChain).
	if n := len(strings.Split(e["Certificate"].(string), "-----END CERTIFICATE-----\n\n-----BEGIN CERTIFICATE-----")); n != len(chain) || n < 2 {
		t.Fatalf("epoch %v: the chain splits into %d parts, not %d", e["EpochID"], n, len(chain))
	}
	roots := x509.NewCertPool()
	roots.AddCert(a.ca.GetRootCert(0).Cert)
	inter := x509.NewCertPool()
	for _, c := range chain[1:] {
		inter.AddCert(c)
	}
	claimed := time.UnixMilli(int64(e["ClaimedTime"].(float64)))
	if _, err := chain[0].Verify(x509.VerifyOptions{Roots: roots, Intermediates: inter, CurrentTime: claimed}); err != nil {
		t.Fatalf("epoch %v: chain at ClaimedTime: %v", e["EpochID"], err)
	}
	names := chain[0].DNSNames
	if len(names) != 2 {
		t.Fatalf("names %v", names)
	}
	longest := names[0]
	if len(names[1]) > len(longest) {
		longest = names[1]
	}
	ch := e["ChainHash"].(string)
	want := fmt.Sprintf("%s.%s.%d.%d.1.%s", ch[:32], ch[32:], int64(e["CertificateTime"].(float64)), int64(e["EpochID"].(float64)), ktTestDomain)
	if longest != want {
		t.Fatalf("certificate name %q, want %q", longest, want)
	}
	if len(chain[0].Subject.CommonName) > 64 {
		t.Fatalf("common name %q", chain[0].Subject.CommonName)
	}
	if e["CertificateIssuer"] != 0.0 || e["Domain"] != ktTestDomain {
		t.Fatalf("issuer %v, domain %v", e["CertificateIssuer"], e["Domain"])
	}
}

func TestKeyTransparencyCertificates(t *testing.T) {
	a := newTestACME(t)
	c, st, srv := newServerWith(t, server.Config{KTDomain: ktTestDomain, KTACME: a.config()})
	a.start(t, c.base)
	ctx := context.Background()
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("password alice"), MaxSpace: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	if status, res := c.login("alice", "password alice"); status != 200 {
		t.Fatalf("login: %v", res)
	}

	for want := int64(1); want <= 2; want++ {
		id, err := srv.KTEpoch(ctx)
		if err != nil || id != want {
			t.Fatalf("epoch %d: %d %v", want, id, err)
		}
		checkEpochCert(t, a, c.ok("GET", fmt.Sprintf("/kt/epochs/%d", id), nil))
	}
	if e := c.ok("GET", "/kt/epochs", nil)["Epochs"].([]any); len(e) != 2 || e[0].(J)["EpochID"] != 2.0 {
		t.Fatalf("epochs %v", e)
	}
	var n int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM kt_acme_challenges`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("challenges left: %d %v", n, err)
	}

	// The authority cannot be reached: no epoch, nothing half written.
	a.setDown(true)
	if _, err := srv.KTEpoch(ctx); err == nil {
		t.Fatal("epoch without a certificate")
	}
	if e := c.ok("GET", "/kt/epochs", nil); e["Total"] != 2.0 {
		t.Fatalf("epochs after a failure: %v", e["Total"])
	}
	a.setDown(false)

	// Another server holds the lease: this one leaves the epoch to it,
	// until the lease runs out.
	if _, err := st.DB.Exec(`INSERT INTO kt_lease(id, holder, expires) VALUES(1, 'other', ?)`, time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.KTEpoch(ctx); err == nil || !strings.Contains(err.Error(), "another server") {
		t.Fatalf("epoch under another's lease: %v", err)
	}
	if _, err := st.DB.Exec(`UPDATE kt_lease SET expires=?`, time.Now().Add(-time.Minute).Unix()); err != nil {
		t.Fatal(err)
	}
	if id, err := srv.KTEpoch(ctx); err != nil || id != 3 {
		t.Fatalf("epoch after the lease ran out: %d %v", id, err)
	}
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM kt_lease`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("lease left: %d %v", n, err)
	}
	checkEpochCert(t, a, c.ok("GET", "/kt/epochs/3", nil))

	// A list whose address goes away while the certificate is being got
	// does not undo the epoch (else anyone could burn certificates).
	userKey, err := c.unlockUserKey("password alice")
	if err != nil {
		t.Fatal(err)
	}
	userKR, _ := crypto.NewKeyRing(userKey)
	addr := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)
	addrID := addr["ID"].(string)
	key := addr["Keys"].([]any)[0].(J)
	signer := v3Key(t, unlockedAddressKeys(t, c, userKR, addrID)[key["ID"].(string)])
	c.ok("POST", "/core/v4/keys/signedkeylists", J{"AddressID": addrID,
		"SignedKeyList": signedKeyListOf(t, []sklEntry{{key["PublicKey"].(string), 1, 3}}, signer)})
	var once sync.Once
	a.mu.Lock()
	a.before = func(r *http.Request) {
		if strings.Contains(r.URL.Path, "finalize") {
			once.Do(func() {
				if _, err := st.DB.Exec(`DELETE FROM signed_key_lists WHERE address_id=?`, addrID); err != nil {
					t.Error(err)
				}
			})
		}
	}
	a.mu.Unlock()
	if id, err := srv.KTEpoch(ctx); err != nil || id != 4 {
		t.Fatalf("epoch with a list deleted meanwhile: %d %v", id, err)
	}
	checkEpochCert(t, a, c.ok("GET", "/kt/epochs/4", nil))
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM signed_key_lists WHERE address_id=?`, addrID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("the list was not deleted during issuance: %d %v", n, err)
	}
	// Four epochs, and the try while the authority was down: a certificate
	// asked for counts against the weekly limit even when none came.
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM kt_issued`).Scan(&n); err != nil || n != 5 {
		t.Fatalf("certificates got: %d %v", n, err)
	}

	// The lease changes hands while the certificate is being got: the epoch
	// is left to the other server, and the next try (once the lease runs
	// out) uses the same certificate rather than asking for another.
	var once2 sync.Once
	a.mu.Lock()
	a.before = func(r *http.Request) {
		if strings.Contains(r.URL.Path, "finalize") {
			once2.Do(func() {
				if _, err := st.DB.Exec(`UPDATE kt_lease SET holder='other', expires=?`, time.Now().Add(-time.Minute).Unix()); err != nil {
					t.Error(err)
				}
			})
		}
	}
	a.mu.Unlock()
	if _, err := srv.KTEpoch(ctx); err == nil {
		t.Fatal("epoch written under another's lease")
	}
	if e := c.ok("GET", "/kt/epochs", nil); e["Total"] != 4.0 {
		t.Fatalf("epochs: %v", e["Total"])
	}
	if id, err := srv.KTEpoch(ctx); err != nil || id != 5 {
		t.Fatalf("epoch after losing the lease: %d %v", id, err)
	}
	checkEpochCert(t, a, c.ok("GET", "/kt/epochs/5", nil))
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM kt_issued`).Scan(&n); err != nil || n != 6 {
		t.Fatalf("certificates asked for after a reuse: %d %v", n, err)
	}

	// Near the weekly limit the server stops asking.
	for i := 0; i < 24; i++ {
		if _, err := st.DB.Exec(`INSERT INTO kt_issued(id, epoch_id, chain_hash, certificate, certificate_issuer, certificate_time,
			not_before, not_after, domain, issued_at) VALUES(?,?,'x','',0,0,0,0,'',?)`, fmt.Sprint("cap", i), 1000+i, time.Now().Unix()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := srv.KTEpoch(ctx); err == nil || !strings.Contains(err.Error(), "last 7 days") {
		t.Fatalf("epoch past the weekly limit: %v", err)
	}
}

func TestKeyTransparencyACMEChallenge(t *testing.T) {
	a := newTestACME(t)
	c, st, _ := newServerWith(t, server.Config{KTDomain: ktTestDomain, KTACME: a.config()})
	token := strings.Repeat("A", 22) + "_-x9"
	if _, err := st.DB.Exec(`INSERT INTO kt_acme_challenges(token, key_authorization, expires) VALUES(?,?,?), (?,?,?)`,
		token, token+".thumb", time.Now().Add(time.Hour).Unix(),
		"B"+token, "old", time.Now().Add(-time.Minute).Unix()); err != nil {
		t.Fatal(err)
	}
	get := func(method, host, path string) (int, string) {
		req, err := http.NewRequest(method, c.base+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = host
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	path := "/.well-known/acme-challenge/" + token
	for _, host := range []string{"1." + ktTestDomain, "a.b.123.1.1." + strings.ToUpper(ktTestDomain) + ".", "1." + ktTestDomain + ":80"} {
		if code, body := get("GET", host, path); code != 200 || body != token+".thumb" {
			t.Fatalf("%s: %d %q", host, code, body)
		}
	}
	for _, tc := range []struct {
		method, host, path string
		code               int
	}{
		{"GET", "1." + ktTestDomain, "/.well-known/acme-challenge/B" + token, 404}, // expired
		{"GET", "1." + ktTestDomain, "/.well-known/acme-challenge/short", 404},
		{"GET", "1." + ktTestDomain, "/.well-known/acme-challenge/" + token + "%2F..", 404},
		{"GET", "1." + ktTestDomain, "/.well-known/acme-challenge/" + strings.Repeat("C", 30), 404},
		{"POST", "1." + ktTestDomain, path, 405},
		// Not under the KT domain: the usual routes, which have none.
		{"GET", ktTestDomain, path, 404},
		{"GET", "evil" + ktTestDomain, path, 404},
		{"GET", "1." + ktTestDomain + ".attacker.test", path, 404},
		{"GET", "drive.example.test", path, 404},
		// Only at the root, not under /api.
		{"GET", "1." + ktTestDomain, "/api" + path, 404},
	} {
		if code, body := get(tc.method, tc.host, tc.path); code != tc.code || strings.Contains(body, ".thumb") {
			t.Errorf("%s %s %s: %d %q", tc.method, tc.host, tc.path, code, body)
		}
	}
}

func TestKeyTransparencyCertificateSettings(t *testing.T) {
	ok := server.KTACMEConfig{Directory: "https://acme.example.test/dir"}
	for _, tc := range []struct {
		name   string
		domain string
		cfg    server.KTACMEConfig
	}{
		{"ACME settings without a domain", "", server.KTACMEConfig{Email: "ops@example.test"}},
		{"one label", "localhost", ok},
		{"bad label", "kt_x.example.test", ok},
		{"too long", strings.Repeat("a", 30) + ".example.test", ok},
		{"plain HTTP directory", ktTestDomain, server.KTACMEConfig{Directory: "http://acme.example.test/dir"}},
		{"unknown issuer", ktTestDomain, server.KTACMEConfig{Issuer: "acme-ca"}},
		{"ZeroSSL without a binding", ktTestDomain, server.KTACMEConfig{Issuer: "zerossl"}},
		{"binding without a key", ktTestDomain, server.KTACMEConfig{EABKeyID: "kid"}},
		{"bad email", ktTestDomain, server.KTACMEConfig{Email: "a@b, c@d"}},
		{"ZeroSSL without a domain", "", server.KTACMEConfig{Issuer: "zerossl"}},
	} {
		st := openTestStore(t, t.TempDir())
		if _, err := server.New(testConfig(t, server.Config{DataDir: t.TempDir(), KTDomain: tc.domain, KTACME: tc.cfg}), st); err == nil {
			t.Errorf("%s: accepted", tc.name)
		}
	}
	// The command line's default issuer without a domain: certificates off.
	st := openTestStore(t, t.TempDir())
	if _, err := server.New(testConfig(t, server.Config{DataDir: t.TempDir(), KTACME: server.KTACMEConfig{Issuer: "letsencrypt"}}), st); err != nil {
		t.Errorf("default issuer without a domain: %v", err)
	}
	st = openTestStore(t, t.TempDir())
	if _, err := server.New(testConfig(t, server.Config{DataDir: t.TempDir(), KTDomain: "KT.Example.test.",
		KTACME: server.KTACMEConfig{Issuer: "zerossl", EABKeyID: "kid", EABHMAC: "c2VjcmV0"}}), st); err != nil {
		t.Errorf("ZeroSSL with a binding: %v", err)
	}
}

func ktClientState(t *testing.T, c *client) (config string, toggles []string, mailKT any) {
	t.Helper()
	res, err := http.Get(c.base + "/api/kt/config.js")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/javascript") {
		t.Fatalf("config.js: %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	for _, tg := range c.ok("GET", "/feature/v2/frontend", nil)["toggles"].([]any) {
		if name := tg.(J)["name"].(string); strings.HasPrefix(name, "KeyTransparency") {
			toggles = append(toggles, name)
		}
	}
	return string(b), toggles, c.ok("GET", "/mail/v4/settings", nil)["MailSettings"].(J)["KT"]
}

func TestKeyTransparencyClients(t *testing.T) {
	// Without a KT domain: the clients keep key transparency off.
	c, st, _ := newServerWith(t, server.Config{})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("password alice"), MaxSpace: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	if status, res := c.login("alice", "password alice"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	cfg, toggles, mailKT := ktClientState(t, c)
	if cfg != "window.__vaultdriveKT = null;\n" || len(toggles) != 0 || mailKT != 0.0 {
		t.Fatalf("off: %q %v %v", cfg, toggles, mailKT)
	}

	// With one: log by default, or warn.
	a := newTestACME(t)
	for _, tc := range []struct {
		mode    string
		toggles string
		mailKT  float64
	}{
		{"", "KeyTransparencyLogOnly", 0},
		{"warn", "KeyTransparencyLogOnly KeyTransparencyShowUI", 1},
		{"log", "KeyTransparencyLogOnly", 0},
	} {
		c, st, _ := newServerWith(t, server.Config{KTDomain: ktTestDomain, KTACME: a.config(), KTClients: tc.mode})
		if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("password alice"), MaxSpace: 1 << 30}); err != nil {
			t.Fatal(err)
		}
		if status, res := c.login("alice", "password alice"); status != 200 {
			t.Fatalf("login: %v", res)
		}
		seed, err := st.Secret("kt-vrf-key")
		if err != nil {
			t.Fatal(err)
		}
		vrf, err := kt.NewVRFKey(seed)
		if err != nil {
			t.Fatal(err)
		}
		cfg, toggles, mailKT := ktClientState(t, c)
		want := fmt.Sprintf("window.__vaultdriveKT = {\"domain\":%q,\"vrfKey\":%q};\n", ktTestDomain, hex.EncodeToString(vrf.Public()))
		if cfg != want || strings.Join(toggles, " ") != tc.toggles || mailKT != tc.mailKT {
			t.Fatalf("mode %q: %q %v %v", tc.mode, cfg, toggles, mailKT)
		}
	}

	// Log and warn need a KT domain; anything else is refused.
	for _, mode := range []string{"log", "warn", "on"} {
		st := openTestStore(t, t.TempDir())
		if _, err := server.New(testConfig(t, server.Config{DataDir: t.TempDir(), KTClients: mode}), st); err == nil {
			t.Errorf("clients %q without a domain: accepted", mode)
		}
	}
	st = openTestStore(t, t.TempDir())
	if _, err := server.New(testConfig(t, server.Config{DataDir: t.TempDir(), KTDomain: ktTestDomain, KTACME: a.config(), KTClients: "on"}), st); err == nil {
		t.Error("clients \"on\": accepted")
	}
}
