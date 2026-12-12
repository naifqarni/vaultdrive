package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/acme"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Key transparency epoch certificates (docs/key-transparency.md, phase 3).
//
// The clients trust an epoch only through a publicly trusted TLS
// certificate that names it:
//
//	<ChainHash[0:32]>.<ChainHash[32:64]>.<CertificateTime>.<EpochID>.1.<KT domain>
//
// Such a certificate is in the public Certificate Transparency logs, where
// the server cannot take it back or show one person another chain. With a
// KT domain set, the server gets one over ACME for every epoch before it
// publishes the epoch, answering the HTTP-01 challenges itself: the KT
// domain's names (a wildcard DNS record) must reach this server on port 80.
//
// The certificate's key is thrown away at once: the certificate is only
// ever published, never used for TLS.

// KTACMEConfig says where and how the epoch certificates are got.
type KTACMEConfig struct {
	// Issuer is "letsencrypt" (the default) or "zerossl", the two
	// authorities the clients accept.
	Issuer string
	// Directory is the ACME directory URL; empty takes the issuer's.
	Directory string
	// Email is the ACME account's contact address, optional.
	Email string
	// EABKeyID and EABHMAC are an external account binding (base64url
	// HMAC key), which ZeroSSL needs.
	EABKeyID, EABHMAC string
	// HTTPClient talks to the directory; nil is http.DefaultClient (tests
	// set one that trusts their authority).
	HTTPClient *http.Client
}

const (
	ktIssuerLetsEncrypt = 0
	ktIssuerZeroSSL     = 1

	// ktEpochChainVersion is the version the names carry (epochChainVersion
	// in the client).
	ktEpochChainVersion = 1
	// ktMaxDomain keeps the epoch's short name within the 64 characters a
	// certificate's common name allows.
	ktMaxDomain = 40
	// ktIssueTimeout bounds getting one certificate.
	ktIssueTimeout = 10 * time.Minute
	// ktLeaseFor is how long one replica may take to make an epoch with a
	// certificate before another may take over.
	ktLeaseFor = 20 * time.Minute
	// ktChallengeFor is how long a challenge answer is served.
	ktChallengeFor = 15 * time.Minute
	// ktWeeklyCap is the most certificates the server gets in 7 days. Let's
	// Encrypt allows 50 per registered domain a week; an epoch every 8 hours
	// needs 21, and the rest is left for the domain's other certificates.
	ktWeeklyCap = 30
	// ktReuseFor is how long a certificate got for an epoch that was not
	// written may be used for it again.
	ktReuseFor = time.Hour
)

var ktIssuers = map[string]struct {
	directory string
	issuer    int
}{
	"letsencrypt": {"https://acme-v02.api.letsencrypt.org/directory", ktIssuerLetsEncrypt},
	"zerossl":     {"https://acme.zerossl.com/v2/DV90", ktIssuerZeroSSL},
}

var (
	reKTLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	// reACMEToken is a challenge token: base64url, at least 128 bits
	// (RFC 8555, section 8.1).
	reACMEToken = regexp.MustCompile(`^[A-Za-z0-9_-]{22,128}$`)
)

// errKTBusy is an epoch another replica is making.
var errKTBusy = errors.New("kt: another server is making the epoch")

// ktCerts gets the epoch certificates.
type ktCerts struct {
	s      *Server
	domain string
	issuer int
	email  string
	eab    *acme.ExternalAccountBinding
	client *acme.Client
	// holder names this server in kt_lease.
	holder string

	mu         sync.Mutex
	registered bool
}

// newKTCerts checks the KT settings; nil without a KT domain.
func newKTCerts(s *Server, domain string, cfg KTACMEConfig) (*ktCerts, error) {
	if domain == "" {
		// The issuer alone may be the default the command line passes.
		if cfg != (KTACMEConfig{HTTPClient: cfg.HTTPClient, Issuer: cfg.Issuer}) || (cfg.Issuer != "" && cfg.Issuer != "letsencrypt") {
			return nil, errors.New("key transparency: the ACME settings need a KT domain")
		}
		return nil, nil
	}
	domain = strings.TrimSuffix(strings.ToLower(domain), ".")
	labels := strings.Split(domain, ".")
	if len(domain) > ktMaxDomain || len(labels) < 2 {
		return nil, fmt.Errorf("key transparency: the KT domain must be a domain name of at most %d characters", ktMaxDomain)
	}
	for _, l := range labels {
		if !reKTLabel.MatchString(l) {
			return nil, fmt.Errorf("key transparency: %q is not a domain name", domain)
		}
	}
	name := cfg.Issuer
	if name == "" {
		name = "letsencrypt"
	}
	iss, ok := ktIssuers[name]
	if !ok {
		return nil, fmt.Errorf("key transparency: unknown certificate issuer %q (letsencrypt or zerossl)", cfg.Issuer)
	}
	dir := cfg.Directory
	if dir == "" {
		dir = iss.directory
	}
	if u, err := url.Parse(dir); err != nil || u.Scheme != "https" || u.Host == "" {
		return nil, fmt.Errorf("key transparency: the ACME directory must be an https URL, not %q", dir)
	}
	k := &ktCerts{s: s, domain: domain, issuer: iss.issuer, email: cfg.Email}
	if cfg.Email != "" && (strings.ContainsAny(cfg.Email, " \t\r\n,<>") || !strings.Contains(cfg.Email, "@")) {
		return nil, fmt.Errorf("key transparency: %q is not an email address", cfg.Email)
	}
	switch {
	case cfg.EABKeyID != "" || cfg.EABHMAC != "":
		hmac, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(cfg.EABHMAC, "="))
		if err != nil || len(hmac) == 0 || cfg.EABKeyID == "" {
			return nil, errors.New("key transparency: the external account binding needs a key ID and a base64url HMAC key")
		}
		k.eab = &acme.ExternalAccountBinding{KID: cfg.EABKeyID, Key: hmac}
	case iss.issuer == ktIssuerZeroSSL:
		return nil, errors.New("key transparency: ZeroSSL needs an external account binding (EAB key ID and HMAC key)")
	}
	seed, err := s.st.Secret("kt-acme-account-key")
	if err != nil {
		return nil, err
	}
	key, err := ktAccountKey(seed)
	if err != nil {
		return nil, err
	}
	if cfg.Directory != "" && cfg.Directory != iss.directory {
		s.log.Warn("key transparency: epoch certificates come from a directory other than the issuer's; clients accept only certificates of Let's Encrypt and ZeroSSL",
			"directory", cfg.Directory, "issuer", name)
	}
	k.client = &acme.Client{Key: key, DirectoryURL: dir, HTTPClient: cfg.HTTPClient, UserAgent: "vaultdrive-kt"}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return nil, err
	}
	k.holder = hex.EncodeToString(b[:])
	return k, nil
}

// ktAccountKey derives the ACME account key from a persistent secret. A
// hash that is not a valid P-256 scalar (about one in 2^32) is hashed again.
func ktAccountKey(seed []byte) (*ecdsa.PrivateKey, error) {
	h := sha256.Sum256(append([]byte("vaultdrive kt acme account\x00"), seed...))
	for range 16 {
		if key, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), h[:]); err == nil {
			return key, nil
		}
		h = sha256.Sum256(h[:])
	}
	return nil, errors.New("key transparency: no ACME account key from the secret")
}

// ktEpochNames are an epoch's certificate names: a short one first (the
// common name, at most 64 characters), then the one the clients check.
func (k *ktCerts) names(epoch int64, chainHash string, certTime int64) []string {
	return []string{
		fmt.Sprintf("%d.%s", epoch, k.domain),
		fmt.Sprintf("%s.%s.%d.%d.%d.%s", chainHash[:32], chainHash[32:], certTime, epoch, ktEpochChainVersion, k.domain),
	}
}

// ktEpochCert is an epoch's certificate, as kt_epochs stores it.
type ktEpochCert struct {
	pem       string
	issuer    int
	certTime  int64 // seconds, as in the name
	claimedMS int64 // when the epoch is published, within the certificate
	domain    string
}

// certify gets the certificate of epoch with chainHash.
func (k *ktCerts) certify(ctx context.Context, epoch int64, chainHash string) (ktEpochCert, error) {
	if len(chainHash) != 64 {
		return ktEpochCert{}, errors.New("kt: bad chain hash")
	}
	db := k.s.st.With(ctx)
	// A certificate got for this very epoch and tree within the last hour
	// (its epoch was not written in the end) is used again.
	var c ktEpochCert
	var notBefore, notAfter int64
	err := db.QueryRow(`SELECT certificate, certificate_issuer, certificate_time, not_before, not_after, domain FROM kt_issued
		WHERE epoch_id=? AND chain_hash=? AND domain=? AND certificate<>'' AND issued_at>? ORDER BY issued_at DESC LIMIT 1`,
		epoch, chainHash, k.domain, k.s.now().Add(-ktReuseFor).Unix()).
		Scan(&c.pem, &c.issuer, &c.certTime, &notBefore, &notAfter, &c.domain)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if _, err := db.Exec(`DELETE FROM kt_issued WHERE issued_at<?`, k.s.now().Add(-30*24*time.Hour).Unix()); err != nil {
			return ktEpochCert{}, err
		}
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM kt_issued WHERE issued_at>?`, k.s.now().Add(-7*24*time.Hour).Unix()).Scan(&n); err != nil {
			return ktEpochCert{}, err
		}
		if n >= ktWeeklyCap {
			return ktEpochCert{}, fmt.Errorf("kt: %d epoch certificates in the last 7 days; waiting, to stay under the authority's limit", n)
		}
		// The lease runs from here for as long as getting a certificate
		// may take.
		if ok, err := k.lease(ctx); err != nil || !ok {
			if err == nil {
				err = errKTBusy
			}
			return ktEpochCert{}, err
		}
		c = ktEpochCert{issuer: k.issuer, certTime: k.s.now().Unix(), domain: k.domain}
		// Counted before it is asked for, so that one got but not
		// recorded (a crash, a failed write) still counts.
		id := store.NewID()
		if _, err := db.Exec(`INSERT INTO kt_issued(id, epoch_id, chain_hash, certificate, certificate_issuer, certificate_time,
			not_before, not_after, domain, issued_at) VALUES(?,?,?,'',?,?,0,0,?,?)`,
			id, epoch, chainHash, c.issuer, c.certTime, c.domain, c.certTime); err != nil {
			return ktEpochCert{}, err
		}
		chain, leaf, err := k.issue(ctx, k.names(epoch, chainHash, c.certTime))
		if err != nil {
			return ktEpochCert{}, fmt.Errorf("kt: certificate of epoch %d: %w", epoch, err)
		}
		c.pem, notBefore, notAfter = chain, leaf.NotBefore.Unix(), leaf.NotAfter.Unix()
		if _, err := db.Exec(`UPDATE kt_issued SET certificate=?, not_before=?, not_after=? WHERE id=?`,
			c.pem, notBefore, notAfter, id); err != nil {
			return ktEpochCert{}, err
		}
	case err != nil:
		return ktEpochCert{}, err
	}
	// The clients check the chain at ClaimedTime, so it must fall within
	// the certificate.
	claimed := k.s.now()
	if nb := time.Unix(notBefore, 0); claimed.Before(nb) {
		claimed = nb
	}
	if !claimed.Before(time.Unix(notAfter, 0)) {
		return ktEpochCert{}, fmt.Errorf("kt: the certificate of epoch %d has expired", epoch)
	}
	c.claimedMS = claimed.UnixMilli()
	return c, nil
}

// stillHeld checks, in the transaction that writes the epoch, that this
// server still holds the lease: one that ran out and was taken over leaves
// the epoch to the other server.
func (k *ktCerts) stillHeld(tx *sql.Tx) error {
	var holder string
	q := `SELECT holder FROM kt_lease WHERE id=1`
	if k.s.st.Dialect == "postgres" {
		// Held until the commit, so the lease cannot change hands between
		// this check and the write.
		q += ` FOR UPDATE`
	}
	if err := tx.QueryRow(q).Scan(&holder); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if holder != k.holder {
		return errKTRace
	}
	return nil
}

func (k *ktCerts) register(ctx context.Context) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.registered {
		return nil
	}
	a := &acme.Account{ExternalAccountBinding: k.eab}
	if k.email != "" {
		a.Contact = []string{"mailto:" + k.email}
	}
	if _, err := k.client.Register(ctx, a, acme.AcceptTOS); err != nil && !errors.Is(err, acme.ErrAccountAlreadyExists) {
		return fmt.Errorf("ACME account: %w", err)
	}
	k.registered = true
	return nil
}

// issue gets a certificate for names over ACME HTTP-01 and returns its
// chain (PEM, the epoch's certificate first) and the parsed certificate.
func (k *ktCerts) issue(ctx context.Context, names []string) (string, *x509.Certificate, error) {
	ctx, cancel := context.WithTimeout(ctx, ktIssueTimeout)
	defer cancel()
	if err := k.register(ctx); err != nil {
		return "", nil, err
	}
	order, err := k.client.AuthorizeOrder(ctx, acme.DomainIDs(names...))
	if err != nil {
		return "", nil, fmt.Errorf("ACME order: %w", err)
	}
	db := k.s.st.With(store.System(context.WithoutCancel(ctx), "key transparency certificates"))
	if _, err := db.Exec(`DELETE FROM kt_acme_challenges WHERE expires<?`, k.s.now().Unix()); err != nil {
		return "", nil, err
	}
	var tokens []string
	defer func() {
		for _, t := range tokens {
			if _, err := db.Exec(`DELETE FROM kt_acme_challenges WHERE token=?`, t); err != nil {
				k.s.log.Warn("key transparency: removing an ACME challenge", "err", err)
			}
		}
	}()
	for _, u := range order.AuthzURLs {
		z, err := k.client.GetAuthorization(ctx, u)
		if err != nil {
			return "", nil, fmt.Errorf("ACME authorization: %w", err)
		}
		if z.Status == acme.StatusValid {
			continue
		}
		var chal *acme.Challenge
		for _, c := range z.Challenges {
			if c.Type == "http-01" {
				chal = c
				break
			}
		}
		if chal == nil || !reACMEToken.MatchString(chal.Token) {
			return "", nil, fmt.Errorf("ACME authorization of %s has no usable http-01 challenge", z.Identifier.Value)
		}
		answer, err := k.client.HTTP01ChallengeResponse(chal.Token)
		if err != nil {
			return "", nil, err
		}
		if _, err := db.Exec(`INSERT INTO kt_acme_challenges(token, key_authorization, expires) VALUES(?,?,?)
			ON CONFLICT(token) DO UPDATE SET key_authorization=excluded.key_authorization, expires=excluded.expires`,
			chal.Token, answer, k.s.now().Add(ktChallengeFor).Unix()); err != nil {
			return "", nil, err
		}
		tokens = append(tokens, chal.Token)
		if _, err := k.client.Accept(ctx, chal); err != nil {
			return "", nil, fmt.Errorf("ACME challenge of %s: %w", z.Identifier.Value, err)
		}
		if _, err := k.client.WaitAuthorization(ctx, z.URI); err != nil {
			return "", nil, fmt.Errorf("ACME authorization of %s: %w", z.Identifier.Value, err)
		}
	}
	if order, err = k.client.WaitOrder(ctx, order.URI); err != nil {
		return "", nil, fmt.Errorf("ACME order: %w", err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", nil, err
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: names[0]}, DNSNames: names,
	}, key)
	if err != nil {
		return "", nil, err
	}
	der, _, err := k.client.CreateCertFromOrder(ctx, order, csr, true)
	if err != nil {
		return "", nil, fmt.Errorf("ACME certificate: %w", err)
	}
	// The clients verify the certificate against its issuer's (for the
	// SCTs), so the chain must carry it.
	if len(der) < 2 {
		return "", nil, errors.New("the certificate came without its issuer's")
	}
	leaf, err := x509.ParseCertificate(der[0])
	if err != nil {
		return "", nil, err
	}
	got := slices.Clone(leaf.DNSNames)
	want := slices.Clone(names)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) || !key.PublicKey.Equal(leaf.PublicKey) {
		return "", nil, errors.New("the certificate is not the one asked for")
	}
	// A blank line between the certificates: the web client splits the
	// chain on it (parseCertChain).
	var b strings.Builder
	for i, d := range der {
		if i > 0 {
			b.WriteString("\n")
		}
		if err := pem.Encode(&b, &pem.Block{Type: "CERTIFICATE", Bytes: d}); err != nil {
			return "", nil, err
		}
	}
	return b.String(), leaf, nil
}

// lease takes kt_lease for this server, or reports that another holds it.
func (k *ktCerts) lease(ctx context.Context) (bool, error) {
	now := k.s.now().Unix()
	res, err := k.s.st.With(ctx).Exec(`INSERT INTO kt_lease(id, holder, expires) VALUES(1,?,?)
		ON CONFLICT(id) DO UPDATE SET holder=excluded.holder, expires=excluded.expires
		WHERE kt_lease.expires<? OR kt_lease.holder=excluded.holder`,
		k.holder, now+int64(ktLeaseFor/time.Second), now)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (k *ktCerts) release(ctx context.Context) {
	if _, err := k.s.st.With(context.WithoutCancel(ctx)).Exec(`DELETE FROM kt_lease WHERE holder=?`, k.holder); err != nil {
		k.s.log.Warn("key transparency: releasing the epoch lease", "err", err)
	}
}

const acmeChallengePath = "/.well-known/acme-challenge/"

// serveChallenge answers the certificate authority's HTTP-01 requests for
// names under the KT domain, and reports whether it took the request.
// Requests for other hosts go on to the usual routes.
func (k *ktCerts) serveChallenge(w http.ResponseWriter, r *http.Request) bool {
	token, ok := strings.CutPrefix(r.URL.Path, acmeChallengePath)
	if !ok {
		return false
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if !strings.HasSuffix(host, "."+k.domain) {
		return false
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return true
	}
	var answer string
	var expires int64
	err := sql.ErrNoRows
	if reACMEToken.MatchString(token) {
		err = k.s.st.With(store.System(r.Context(), "key transparency ACME challenge")).
			QueryRow(`SELECT key_authorization, expires FROM kt_acme_challenges WHERE token=?`, token).Scan(&answer, &expires)
	}
	if err != nil || expires < k.s.now().Unix() {
		// Only misses count against the address, so that others behind
		// the same proxy cannot use up the authority's requests.
		if err := k.s.allowAnon(r); err != nil {
			k.s.writeErr(w, r, err)
			return true
		}
		http.NotFound(w, r)
		return true
	}
	w.Header().Set("Content-Type", "text/plain")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(answer))
	return true
}
