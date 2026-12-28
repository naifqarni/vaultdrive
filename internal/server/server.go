// Package server implements the HTTP API.
package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ProtonMail/go-srp"

	"github.com/naifqarni/vaultdrive/internal/auditchain"
	"github.com/naifqarni/vaultdrive/internal/blobstore"
	"github.com/naifqarni/vaultdrive/internal/keycloak"
	"github.com/naifqarni/vaultdrive/internal/mail"
	"github.com/naifqarni/vaultdrive/internal/officerelay"
	"github.com/naifqarni/vaultdrive/internal/rts"
	"github.com/naifqarni/vaultdrive/internal/sms"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// API result codes shared with the clients.
const (
	codeOK                  = 1000
	codeOKMany              = 1001
	codeInvalidRequirements = 2000
	codeInvalidValue        = 2001
	codeNotAllowed          = 2011
	codeAlreadyExists       = 2500
	codeNotDraft            = 2511 // commit reached a revision that is no longer a draft
	codeNotExists           = 2501
	codeNotAllowedToGrant   = 2026 // also "wrong password" on public links
	codeTooManyAttempts     = 2028
	codeEventCursorExpired  = 2061
	codeInsufficientQuota   = 200002 // "insufficient space": the code web and Android show as storage full
	codeVerificationFailed  = 200501
	codeWrongCredentials    = 8002
	codeInvalidSession      = 10013
)

// Config holds the server settings.
type Config struct {
	DataDir string
	// Blocks keeps the encrypted file blocks; DataDir/blocks on the local
	// disk when nil.
	Blocks    blobstore.Store
	PublicURL string // external base URL; derived from each request when empty
	Logger    *slog.Logger

	// KTDomain turns on key transparency epoch certificates: each epoch
	// gets a publicly trusted certificate under this domain over ACME
	// (kt_certs.go, docs/key-transparency.md). Empty leaves epochs without
	// certificates, which the clients cannot verify.
	KTDomain string
	// KTACME says where and how the certificates are got.
	KTACME KTACMEConfig
	// KTClients is what the web clients do with key transparency (needs
	// KTDomain): "off", "log" (they verify keys and log what fails) or
	// "warn" (they also warn the user); empty is "warn" with a KT domain
	// and "off" without (kt_clients.go).
	KTClients string
	// KTCTLogListURL is where the server gets Google's CT log list
	// (log_list.json and log_list.sig) to serve to the web clients:
	// empty for Google's, a mirror's directory, or "off" to import it by
	// hand only (kt_ctlist.go).
	KTCTLogListURL string
	// OIDCAllowPrivate lets an organization's administrator set an identity
	// provider on a private network or this machine. Without it, only a
	// provider the operator set may be at such an address (idp_oidc_client.go).
	OIDCAllowPrivate bool
	// SourceURL is where users get the source of the running version, as
	// section 13 of the GNU AGPL asks (GET /source redirects there). An
	// https URL; {version} is replaced by the release. Empty is
	// DefaultSourceURL. A modified build must point it at its own source.
	SourceURL string
	// CalendarFetchPrivate lets calendars subscribed by URL be fetched from
	// a private-network address (calendar_subscriptions.go).
	CalendarFetchPrivate bool

	// NextcloudURL is the Nextcloud server people move their files from by
	// default (nextcloud.go, docs/nextcloud-migration.md); without it each
	// person types theirs in. NextcloudAllowPrivate lets a typed-in address
	// be on a private network, for a Nextcloud on the same LAN.
	NextcloudURL          string
	NextcloudAllowPrivate bool
	// NextcloudUpstreams maps a Nextcloud host name people type in to where
	// the server reaches it instead, e.g. "cloud.example.com" to
	// "http://nextcloud:80" for a Nextcloud only reachable over a VPN.
	NextcloudUpstreams map[string]string
	// NextcloudDemoLogin and NextcloudDemoPassword name a demo account on the
	// default Nextcloud server, shown to everyone on the welcome screen so
	// they can try the move. For demonstrations only.
	NextcloudDemoLogin, NextcloudDemoPassword string

	// AllowSignup lets anyone who can reach the server create an account.
	AllowSignup bool
	SignupQuota int64  // storage quota of a signed-up account, in bytes
	Domain      string // domain of new addresses; the request host when empty

	// SessionRecoveryDelay is how long a signed-in session must wait after
	// starting account recovery before it may set a new password. Zero
	// means the default of 72 hours.
	SessionRecoveryDelay time.Duration

	// Folder limits answered with 200300 and 200301; zero means the default.
	MaxFolderChildren int
	MaxFolderDepth    int

	// DraftTTL is how long a draft may go without block activity before the
	// garbage collector deletes it (rule 7.10). Zero means 3 hours.
	DraftTTL time.Duration
	// MaxBlockBuffers caps how many uploaded blocks are held in memory at
	// once (each up to 8 MiB); further uploads wait. 0 means 64.
	MaxBlockBuffers int
	// TrustedProxies are the networks whose X-Forwarded-For header names the
	// client address used by the per-address limits, the organization
	// network allow-lists and the audit log. Nil, with no TrustedProxyHosts,
	// means DefaultTrustedProxies (loopback); an empty list trusts no proxy.
	TrustedProxies []netip.Prefix
	// TrustedProxyHosts are host names of trusted proxies, such as a proxy
	// container whose address Docker assigns. They are resolved again
	// regularly (limit_client.go, proxyHosts).
	TrustedProxyHosts []string
	// AdminTrustedProxies are the proxies whose X-Forwarded-For the admin
	// listener believes, for the operator log and its sign-in limits.
	// Empty, the default, it believes none: the admin listener normally has
	// no proxy in front of it, and the public proxy, or another container
	// on its network, must not be able to choose the address it records.
	AdminTrustedProxies []netip.Prefix
	// AdminPasswordOnly lets operators set up and sign in to the admin panel
	// without an authenticator code: for development servers only. Off, the
	// default, every operator needs the code, and sessions and API tokens
	// signed in without one stop working (operator_signin.go).
	AdminPasswordOnly bool
	// AnonRateLimit is how many requests without a session one client
	// address may send per minute. Zero means 120; negative turns it off.
	AnonRateLimit int
	// SharedAddresses are addresses that many people share (an office's
	// NAT, a VPN's exit): each has its people's allowances of requests
	// without a session and of failed sign-ins, together (limit_client.go).
	SharedAddresses []SharedAddress
	// SessionMaxAge is how long a session can be kept alive by refreshing
	// it. Zero means 180 days.
	SessionMaxAge time.Duration
	// TwoFactorGrace is how long a member that an organization's two-factor
	// requirement covers may go on without a second factor, from when the
	// requirement was set or they joined (org_2fa_enforce.go). Zero means
	// 14 days; negative means none.
	TwoFactorGrace time.Duration
	// SessionRateLimit is how many requests one signed-in session may send
	// per minute, with bursts of half that. Zero means 1200; negative turns
	// it off.
	SessionRateLimit int
	// TenantRateLimit is how many requests all sessions of one tenant (an
	// organization, or an account outside one) may send per minute to this
	// node, with bursts of half that. Zero means 30,000; negative turns it
	// off.
	TenantRateLimit int
	// RealtimeRecheck is how often an open Docs or office editor connection
	// checks that its user may still open the file (realtime_access.go);
	// 30 seconds when zero.
	RealtimeRecheck time.Duration
	// SessionIdleTimeout ends a session that has not refreshed for this
	// long. Zero means 90 days.
	SessionIdleTimeout time.Duration
	// OrgSessionMaxAge and OrgSessionIdleTimeout are the session lifetime
	// and idle timeout of organizations' members while their administrator
	// has not set their own (org_sessions.go). Zero means 24 hours and 1
	// hour; negative leaves the server's limits.
	OrgSessionMaxAge      time.Duration
	OrgSessionIdleTimeout time.Duration
	// OrgAdminMaxAge and OrgAdminIdleTimeout are the same for
	// organizations' administrators. Zero means 12 hours and 15 minutes;
	// negative leaves the members' rule. An administrator's rule is never
	// longer than the members'.
	OrgAdminMaxAge      time.Duration
	OrgAdminIdleTimeout time.Duration
	// MaxLinks caps the files and folders (trashed and draft included) on
	// one user's volumes. Zero means 1,000,000.
	MaxLinks int

	// CryptoProfile is the post-quantum profile of new keys: "standard"
	// (ML-KEM-768 + X25519, ML-DSA-65 + Ed25519) or "cnsa" (ML-KEM-1024 +
	// P-521, ML-DSA-87 + P-521). Empty means standard. Organizations may
	// choose their own (crypto_profile.go).
	CryptoProfile string

	// Plan is the plan every account is subscribed to (see org_plan.go). Empty
	// means DefaultPlan; "free" turns plans and organizations off.
	Plan string
	// PlanMaxMembers is how many members one organization may have. Zero
	// means 100.
	PlanMaxMembers int64
	// OrgMaxSpace is the storage, in bytes, an organization shares out
	// among its members. Zero means 10 TiB.
	OrgMaxSpace int64
	// MemberAddresses is how admins name new users: "email" (or empty) for
	// any email address, such as a work address, and "domain" for an
	// address on Domain. Only "domain" lets admins make users private,
	// because the Account app ties both choices to the same plan feature.
	MemberAddresses string
	// InvitedUsers is whether users invited by email are "private" (or
	// empty: their keys stay their own, so admins cannot read their files)
	// or "managed" (the organization gets a copy of their key, unless the
	// admin made them private).
	InvitedUsers string

	// Keycloak, when set, is our own single sign-on service: the operator
	// gives each hosted customer a realm there (idp_realm.go).
	Keycloak *keycloak.Client

	// Mailer sends invitation emails (see notify.go); nil sends none.
	Mailer mail.Sender
	// EmailReset offers password reset by email, with a Mailer
	// (account_reset_email.go). Off by default while a reset can't yet
	// unlock the old files.
	EmailReset bool
	// SMS sends text messages (internal/sms): codes to verify a recovery
	// phone, and with SMSReset password reset codes. nil sends none.
	SMS sms.Sender
	// SMSReset offers password reset by text message, with SMS
	// (account_reset_sms.go). Off by default.
	SMSReset bool
	// SMSMaxPerHour caps the text messages the whole server sends per hour,
	// against SMS pumping; 0 means 100.
	SMSMaxPerHour int
	// SMSAllowedPrefixes, when set, are the only number prefixes ("+966")
	// text messages go to (sms.ParseCountries).
	SMSAllowedPrefixes []string
	// BrandName is the product name used in emails; empty means FSS.
	BrandName string
	// MailLanguage is the language of emails to people whose own choice is
	// not known (mail_lang.go): "en" (the default) or "ar".
	MailLanguage string

	// AccessLog writes one log line per request (docs/architecture.md,
	// section 4).
	AccessLog bool

	// BackupDir is the backup set the server's scheduled backups go to
	// (internal/backup), when they are on. It only feeds the backup metrics;
	// cmd/vaultdrive runs the schedule.
	BackupDir string

	// AuditRetention and ActivityRetention are how long audit events and
	// activity entries are kept (audit_retention.go). Zero means a year; negative keeps
	// them forever.
	AuditRetention    time.Duration
	ActivityRetention time.Duration

	// AuditSigningKey is the file holding the Ed25519 key that signs the
	// heads of the audit log's hash chains (audit_sign.go): a PEM PKCS #8
	// private key. Empty means DataDir/audit-signing.key, made on first
	// start. Keep it out of the database: the key is what a database-only
	// attacker lacks. Servers that share one database must share this key.
	AuditSigningKey string
	// SecretsKey is the key-encryption keyring that seals the secrets the
	// database keeps (the server's own keys, TOTP seeds, identity provider
	// client secrets): base64 keys of 32 bytes, comma-separated, the
	// current one first (VAULTDRIVE_SECRETS_KEY). Empty means the key file:
	// SecretsKeyFile, or DataDir/secrets.key, made on first start. Keep it
	// out of the database and its backups, as the audit signing key
	// (secrets_at_rest.go, store/secrets.go).
	SecretsKey     string
	SecretsKeyFile string
	// AuditTrustedKeys are more public keys (comma-separated base64) whose
	// signatures verify, such as the key used before a rotation.
	AuditTrustedKeys string
	// AuditAcceptNewKey lets the server make a new audit signing key although
	// the database holds chains signed before: after the old key was lost,
	// or on a second server that should have been given the first one's key.
	AuditAcceptNewKey bool
	// AuditAdopt lets this start adopt audit chains whose start is not
	// signed (retention anchors from before signing), although this server
	// adopted once already or chains are signed: for a database restored
	// from before the upgrade.
	AuditAdopt bool
	// AuditAcceptRollback names chains (comma-separated TENANT:SEQ:HASH, the
	// head this server saw signed: its number and the first 12 hex digits of
	// its hash, as the server logs the setting) that went back from it, and
	// whose loss the operator accepts, after restoring a database backup or
	// losing commits in a crash. The acceptance is recorded in the chain.
	AuditAcceptRollback string
	// AuditCheckRate is the least time between two checks of one
	// organization's audit log against signed heads it kept (POST). Zero
	// means ten seconds; negative turns this and the ration of plain checks
	// (GET and the export: 30 at once, then one every six seconds) off.
	AuditCheckRate time.Duration
	// AuditCheckpointInterval is how often the signed head of each audit
	// chain is kept as a checkpoint. Zero means an hour.
	AuditCheckpointInterval time.Duration
	// EventRetention is how long sync events are kept (retention.go). Zero
	// means 90 days; negative keeps them forever.
	EventRetention time.Duration

	// Now is the clock of the garbage collector and of upload activity.
	// Tests replace it; nil means time.Now.
	Now func() time.Time

	// Resolver answers the DNS check of organizations' custom domains
	// (org_domains.go). Nil means net.DefaultResolver.
	Resolver DomainResolver
	// CustomerDomain is the domain customers' web addresses go under
	// (acme.<CustomerDomain>, whose people use drive.acme.<CustomerDomain>).
	// Empty means the server's own app domain.
	CustomerDomain string
	// CertCheck dials a customer host over TLS and returns when its
	// certificate expires, for the operator panel's certificate status. nil
	// uses a real TLS connection to the host's port 443.
	CertCheck func(ctx context.Context, host string) (time.Time, error)
}

// Server is the API server.
type Server struct {
	// The audit log's signing key, the keys that verify it, the witness of
	// signed heads outside the database, and the verification cache
	// (audit_sign.go).
	auditSigner    *auditchain.Signer
	auditKeys      auditchain.Keys
	auditWitness   *AuditWitness
	auditVerify    auditVerifyCache
	auditAdoptedAt atomic.Int64 // audit_sign.go, closeAuditAdoption

	cfg    Config
	st     *store.Store
	blocks blobstore.Store
	// mirrorSync is what the last periodic sync of a mirrored block
	// store found (mirror_sync.go).
	mirrorSync mirrorSyncState
	log        *slog.Logger
	mux        *http.ServeMux
	secret     []byte
	m          *metrics
	// kt holds the key transparency VRF key and trees (kt_epochs.go).
	kt ktState
	// ktCerts gets epoch certificates; nil without a KT domain (kt_certs.go).
	ktCerts *ktCerts
	// ktClients is the web clients' key transparency mode (kt_clients.go).
	ktClients string
	// ktCT is the CT log list served to the web clients (kt_ctlist.go).
	ktCT ktCTListState
	// oidc caches identity providers' metadata (idp_oidc_client.go).
	oidc oidcCache
	// orgHosts holds the verified custom domains (org_domains.go).
	orgHosts orgHostCache
	// networks caches organizations' network allow-lists (org_networks.go).
	networks networkCache
	// sessionKey derives refreshed session tokens (session_tokens.go).
	sessionKey []byte
	// sessionLimiter holds the per-session request buckets (limit_session.go).
	sessionLimiter *limiter
	// mailSendLimiter holds the per-user buckets for sending email to the
	// outside (mail_send.go).
	mailSendLimiter *limiter
	// tenantLimiter holds the per-tenant request buckets (limit_session.go).
	tenantLimiter *limiter

	// Proton Docs: the real-time relay and the key of its connection tokens.
	rts        *rts.Hub
	docsSecret []byte
	// Office co-editing: the relay and the key of its connection tokens
	// (office.go).
	office       *officerelay.Hub
	officeSecret []byte

	routes []string
	// adminPatterns are the operator console's routes (AdminRoutes).
	adminPatterns []string
	// sessionPolicies caches organizations' session rules (org_sessions.go).
	sessionPolicies sessionPolicyCache
	// stats and errs feed the operations listener (operator_monitor.go).
	stats statsCache
	errs  errorRing
	// OnSuccess, when set, is called with the route pattern of every request
	// that was answered successfully. Tests use it to measure coverage.
	OnSuccess func(pattern string)

	mu sync.Mutex
	// signInLockSlots caps the connections held by sign-in locks across
	// servers (lockSignIns).
	signInLockSlots chan struct{}
	srp             map[string]*srpSession
	// srpPruned is when expired SRP challenges were last removed.
	srpPruned time.Time
	// retentionRan is when the retention run last started (retention.go).
	retentionRan time.Time
	// sweepRan is when the collector's last full sweep started (gc.go).
	sweepRan time.Time
	// fails holds the failed sign-in counters (limit_srp.go), anon the
	// anonymous rate-limit buckets (limit_client.go); each has its own locks.
	fails *failTable
	anon  *anonTable
	// proxyHosts holds the addresses of Config.TrustedProxyHosts.
	proxyHosts *proxyHosts
	// twoFAFails counts wrong second factors per session.
	twoFAFails map[string]*failCount
	// usedChallenges holds WebAuthn challenges that were already answered,
	// until they expire.
	usedChallenges map[string]time.Time
	// emailCodes holds sign-up email verification codes by address
	// (email_verify.go).
	emailCodes map[string]*emailCode
	// phoneCodes holds the codes that verify a recovery phone, by account,
	// and smsHour the server's text messages this hour (account_reset_sms.go).
	phoneCodes    map[string]*phoneCode
	smsHour       smsBudget
	smsVerifyHour smsBudget
	// blockBuffers holds a token per block held in memory (files.go).
	blockBuffers chan struct{}
	// answered keeps recently accepted or rejected invitations readable for
	// a moment (see invitation_answered.go).
	answered answeredInvitations
	// twoFactorRefused is when a request of each account was last refused
	// under its organization's two-factor requirement and written to the
	// audit log (org_2fa_enforce.go).
	twoFactorRefused twoFactorRefusals
}

type srpSession struct {
	server  *srp.Server
	user    string // user ID, empty for an unknown login name
	name    string
	expires time.Time
	// mnemonic marks a challenge for the recovery phrase verifier, which
	// only the recovery phrase routes accept.
	mnemonic bool
}

type failCount struct {
	n     int
	since time.Time
	// limit is the most attempts the counter's key allows (failTable): a
	// counter at it is not dropped to make room.
	limit int
}

// J is a JSON object.
type J = map[string]any

type apiError struct {
	Status  int
	Code    int
	Message string
	Details any
}

func (e *apiError) Error() string { return e.Message }

func errf(status, code int, msg string) *apiError {
	return &apiError{Status: status, Code: code, Message: msg}
}

var (
	errNotFound = errf(http.StatusUnprocessableEntity, codeNotExists, "Not found")
	errBadInput = errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid request")
	// errStorageGone answers block URLs whose token expired or whose block
	// is unknown: the clients only re-request a URL on a real HTTP 404.
	errStorageGone = errf(http.StatusNotFound, codeNotExists, "Block URL expired")
)

// New creates a server on top of an open store.
func New(cfg Config, st *store.Store) (*Server, error) {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if !validSourceURL(cfg.SourceURL) {
		return nil, fmt.Errorf("source URL %q: want an absolute https URL", cfg.SourceURL)
	}
	if err := openSecrets(cfg, st); err != nil {
		return nil, err
	}
	secret, err := st.Secret("storage-token-key")
	if err != nil {
		return nil, err
	}
	blocks := cfg.Blocks
	if blocks == nil {
		if blocks, err = blobstore.NewDir(filepath.Join(cfg.DataDir, "blocks")); err != nil {
			return nil, err
		}
	}
	s := &Server{
		cfg: cfg, st: st, blocks: blocks, log: cfg.Logger, mux: http.NewServeMux(), secret: secret,
		srp: map[string]*srpSession{}, fails: newFailTable(), anon: newAnonTable(maxBuckets),
		twoFAFails: map[string]*failCount{}, usedChallenges: map[string]time.Time{},
		proxyHosts:      newProxyHosts(cfg.TrustedProxyHosts),
		signInLockSlots: make(chan struct{}, signInLockConns),
	}
	if s.sessionKey, err = st.Secret("session-token-key"); err != nil {
		return nil, err
	}
	if err := s.openAuditChain(); err != nil {
		return nil, err
	}
	// The key transparency VRF key, loaded now so that the transactions
	// that check new addresses against it never write the secret.
	if _, err := s.ktVRF(); err != nil {
		return nil, err
	}
	if s.ktCerts, err = newKTCerts(s, cfg.KTDomain, cfg.KTACME); err != nil {
		return nil, err
	}
	if s.ktClients, err = ktClientMode(cfg.KTClients, s.ktCerts != nil); err != nil {
		return nil, err
	}
	if s.ktCT.url, err = ktCTListURL(cfg.KTCTLogListURL); err != nil {
		return nil, err
	}
	if s.ktCTListOn() {
		if err := s.loadKTCTList(context.Background()); err != nil {
			s.log.Error("key transparency: CT log list", "err", err)
		}
	}
	n := cfg.MaxBlockBuffers
	if n <= 0 {
		n = defaultBlockBuffers
	}
	s.blockBuffers = make(chan struct{}, n)
	s.m = newMetrics(s)
	switch {
	case cfg.SessionRateLimit == 0:
		s.sessionLimiter = newLimiter(defaultSessionRate)
	case cfg.SessionRateLimit > 0:
		s.sessionLimiter = newLimiter(cfg.SessionRateLimit)
	}
	switch {
	case cfg.TenantRateLimit == 0:
		s.tenantLimiter = newLimiter(defaultTenantRate)
	case cfg.TenantRateLimit > 0:
		s.tenantLimiter = newLimiter(cfg.TenantRateLimit)
	}
	s.mailSendLimiter = newLimiter(defaultMailSendRate)
	s.registerRoutes()
	if cfg.PublicURL == "" {
		s.log.Warn("no public URL set: block and public-link URLs are built from each request's Host header when it is loopback, the address domain or a verified organization domain; set VAULTDRIVE_PUBLIC_URL in production")
		if cfg.AllowSignup && cfg.Domain == "" {
			s.log.Warn("sign-up is on but no address domain is set: visitors cannot create addresses until VAULTDRIVE_DOMAIN or VAULTDRIVE_PUBLIC_URL is set")
		}
	}
	return s, nil
}

// ServeHTTP makes Server an http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.observe(w, r, s.serve)
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	// A handler bug answers this request with an internal error and is
	// logged with its stack, instead of dropping the connection.
	defer func() {
		p := recover()
		if p == nil {
			return
		}
		if p == http.ErrAbortHandler { //nolint:errorlint // a sentinel passed to panic, not a returned error
			panic(p)
		}
		s.m.panics.With(routeLabel(r)).Inc()
		s.recordError(r, "panic", fmt.Sprint(p))
		s.log.Error("handler panic", "request_id", requestID(r), "method", r.Method, "route", routeLabel(r), "path", redactPath(r.URL.Path), "panic", p, "stack", string(debug.Stack()))
		writeJSON(w, http.StatusInternalServerError, J{"Code": 0, "Error": "Internal error"})
	}()
	// The certificate authority checking that this server holds a name
	// under the KT domain (kt_certs.go).
	if s.ktCerts != nil && s.ktCerts.serveChallenge(w, r) {
		return
	}
	// Web clients reach the API under /api; native clients use the root.
	if strings.HasPrefix(r.URL.Path, "/api/") {
		r.URL.Path = strings.TrimPrefix(r.URL.Path, "/api")
	}
	w.Header().Set("Date", time.Now().UTC().Format(http.TimeFormat))
	s.refreshOrgHostsIfStale(r.Context())
	if m := reCalendarFeed.FindStringSubmatch(r.URL.Path); m != nil {
		s.calendarFeed(w, r, m[1])
		return
	}
	s.mux.ServeHTTP(w, r)
}

type ctx struct {
	s      *Server
	w      http.ResponseWriter
	r      *http.Request
	userID string
	uid    string
	// tenantID is the signed-in user's tenant: their organization, or the
	// user themselves outside one (docs/architecture.md, section 3a).
	tenantID string
	// publicURL is the share URL a public-link session was opened for. It is
	// set instead of userID for anonymous visitors of a public link.
	publicURL string
	// serverProof is the SRP server proof of a password proof the request
	// carried inline; it is returned as ServerProof.
	serverProof string
	// dataTenant is the tenant that owns the volume or share an audited
	// drive route acts on, read before the handler runs (audit.go).
	dataTenant string
	// limit is the signed-in session's limit kind, "" for a full session
	// (account_2fa.go, org_2fa_enforce.go).
	limit string
	// heldMails are the emails about held event invitations an events/sync
	// sends once it is committed (calendar_held_invites.go).
	heldMails []heldMail
}

// Context is the request's context: it ends when the client goes away or
// the server shuts down. Pass it to every database call (QueryContext,
// ExecContext, TxContext) so abandoned work stops.
func (c *ctx) Context() context.Context {
	if f := rescopeOf(c.r.Context()); f != nil && f.Swap(false) {
		c.rescope()
	}
	return c.r.Context()
}

// db runs statements with the request's organization scope (scope.go in
// package store). Like *sql.DB, its methods without a context argument go
// on when the client leaves.
func (c *ctx) db() store.Q { return c.s.st.With(c.Context()) }

// bg is the request's context without its cancellation: it keeps the
// organization scope, for transactions that must finish even when the
// client goes away.
func (c *ctx) bg() context.Context { return context.WithoutCancel(c.Context()) }

type handler func(c *ctx) (J, error)

// handle registers a JSON endpoint. Authenticated endpoints require a valid session.
func (s *Server) handle(pattern string, auth bool, h handler) {
	s.mux.HandleFunc(pattern, s.wrap(pattern, auth, h))
}

// handlePublic registers an endpoint for visitors of a public link. Signed-in
// users may call it too; their own rights then apply.
func (s *Server) handlePublic(pattern string, h handler) {
	s.mux.HandleFunc(pattern, s.wrapWith(pattern, s.authenticateAny, h))
}

// wrap builds the HTTP handler for a JSON endpoint without registering it.
// It is used directly for routes that Go's router cannot tell apart (see
// dispatch).
func (s *Server) wrap(pattern string, auth bool, h handler) http.HandlerFunc {
	var check func(*ctx) error
	if auth {
		check = s.authenticate
	}
	return s.wrapWith(pattern, check, h)
}

func (s *Server) wrapWith(pattern string, check func(*ctx) error, h handler) http.HandlerFunc {
	s.routes = append(s.routes, pattern)
	return func(w http.ResponseWriter, r *http.Request) {
		c := &ctx{s: s, w: w, r: r}
		defer func() { infoOf(r).userID = c.userID }()
		if check == nil {
			if err := s.allowAnon(r); err != nil {
				s.writeErr(w, r, err)
				return
			}
		}
		if check != nil {
			if err := check(c); err != nil {
				s.writeErr(w, r, err)
				return
			}
			if err := s.allowSession(c); err != nil {
				s.writeErr(w, r, err)
				return
			}
			if err := s.allowTenant(c); err != nil {
				s.writeErr(w, r, err)
				return
			}
			c.r = c.r.WithContext(store.WithLocks(c.r.Context(), requestLocks(c)...))
			if err := s.scopeRequest(c); err != nil {
				s.writeErr(w, r, err)
				return
			}
		}
		if check != nil {
			c.dataTenant = s.auditDataTenant(c, pattern)
		}
		res, err := h(c)
		if err != nil {
			var rf *auditedRefusal
			if errors.As(err, &rf) {
				s.auditEvent(c, rf.tenant, rf.action, rf.target)
			}
			s.writeErr(w, r, err)
			return
		}
		if res == nil {
			res = J{}
		}
		if _, ok := res["Code"]; !ok {
			res["Code"] = codeOK
		}
		if _, ok := res["ServerProof"]; !ok && c.serverProof != "" {
			res["ServerProof"] = c.serverProof
		}
		ri := infoOf(r)
		if code, ok := res["Code"].(int); ok {
			ri.code = code
		}
		s.audit(c, pattern, res)
		s.recordSessionClient(c, res)
		if s.OnSuccess != nil {
			s.OnSuccess(pattern)
		}
		writeJSON(w, http.StatusOK, res)
	}
}

// dispatch registers one router pattern of the form ".../{a}/{b}" that serves
// several API routes the standard router considers ambiguous, such as
// "/x/{id}/members" and "/x/invitations/{id}". Each entry maps a literal
// value of either segment to the handler; the literal wins over the wildcard.
type alt struct {
	first, second string // literal for one segment, "" for a wildcard
	param         string // name of the wildcard segment as the handler reads it
	h             http.HandlerFunc
}

func (s *Server) dispatch(pattern string, alts []alt) {
	s.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		a, b := r.PathValue("a"), r.PathValue("b")
		for _, x := range alts {
			if x.first != "" && x.first == a {
				r.SetPathValue(x.param, b)
				x.h(w, r)
				return
			}
		}
		for _, x := range alts {
			if x.second != "" && x.second == b {
				r.SetPathValue(x.param, a)
				x.h(w, r)
				return
			}
		}
		writeJSON(w, http.StatusNotFound, J{"Code": codeNotExists, "Error": "Unknown endpoint"})
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("X-Content-Type-Options", "nosniff")
	// Answers carry the account's keys, salts, names and settings: kept by
	// no cache, the browser's included, unless the handler says otherwise.
	if h.Get("Cache-Control") == "" {
		h.Set("Cache-Control", "no-store")
	}
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func (s *Server) writeErr(w http.ResponseWriter, r *http.Request, err error) {
	var ae *apiError
	if errors.Is(err, store.ErrNotFound) && !errors.As(err, &ae) {
		err = errNotFound // a store method's missing row: 2501, in one place
	}
	if errors.Is(err, context.Canceled) && r.Context().Err() != nil && !errors.As(err, &ae) {
		// The client went away mid-read: nobody reads the answer, and it
		// is not the server's error.
		infoOf(r).code = 0
		writeJSON(w, 499, J{"Code": 0, "Error": "Request cancelled"})
		return
	}
	if !errors.As(err, &ae) {
		s.log.Error("internal error", "request_id", requestID(r), "method", r.Method, "route", routeLabel(r), "path", redactPath(r.URL.Path), "err", err)
		s.m.internalErrors.With(routeLabel(r)).Inc()
		s.recordError(r, "error", err.Error())
		ae = errf(http.StatusInternalServerError, 0, "Internal error")
	}
	infoOf(r).code = ae.Code
	body := J{"Code": ae.Code, "Error": ae.Message}
	if ae.Details != nil {
		body["Details"] = ae.Details
	}
	writeJSON(w, ae.Status, body)
}

// body decodes the JSON request body into v.
func (c *ctx) body(v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(c.w, c.r.Body, 8<<20))
	if err := dec.Decode(v); err != nil {
		return errBadInput
	}
	return checkLengths(v)
}

// baseURL is the externally visible base URL of this server: the
// organization's own host when the request came on its custom domain
// (org_domains.go), else the server's.
func (c *ctx) baseURL() string {
	if u, ok := c.orgBaseURL(); ok {
		return u
	}
	return c.serverBaseURL()
}

// serverBaseURL is the server's own base URL, whatever host the request used.
// Without a public URL it is the request's host, if that is one the server
// may be reached at (requestHostAllowed); otherwise the configured domain,
// else the address the connection came to. The Host header is the client's
// to choose: an anonymous client could otherwise have the server mail a
// genuine message linking to a host of its own (security review
// 2026-12-25, F6).
func (c *ctx) serverBaseURL() string {
	if c.s.cfg.PublicURL != "" {
		return strings.TrimRight(c.s.cfg.PublicURL, "/")
	}
	scheme := "http"
	if c.r.TLS != nil {
		scheme = "https"
	}
	if p := c.r.Header.Get("X-Forwarded-Proto"); p == "https" || p == "http" {
		scheme = p
	}
	if c.s.requestHostAllowed(c.r) {
		return scheme + "://" + c.s.linkHost(c.r)
	}
	return scheme + "://" + c.s.fallbackHost(c.r)
}

// linkHost is the request's host as links name it: its name, and its port
// only when that is one the server is reached at (the listener's, or the
// port of the public URL or of the configured domain). The Host header is
// the client's: an allowed name with a port of the client's choosing
// (account.example.com:1) would otherwise go into mailed links.
//
// Loopback hosts (localhost, *.localhost, 127.0.0.0/8, ::1) keep their
// port: they name the reader's own computer (RFC 6761), so the port sends
// nobody to another host, and a server run behind a local proxy on another
// port (the browser test rig at 127.0.0.1:4173, a developer's machine)
// needs it in the block and link URLs it hands out. The port must be a
// plain number. A deployment reached through a public name sets
// -public-url, which serverBaseURL uses before any Host header.
func (s *Server) linkHost(r *http.Request) string {
	name := hostName(r.Host)
	if strings.Contains(name, ":") && !strings.HasPrefix(name, "[") {
		name = "[" + name + "]"
	}
	_, port, err := net.SplitHostPort(r.Host)
	if err != nil || port == "" {
		return name
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
		return name
	}
	ok := isLoopbackName(name)
	if a, isAddr := r.Context().Value(http.LocalAddrContextKey).(net.Addr); isAddr && a != nil {
		if _, p, err := net.SplitHostPort(a.String()); err == nil && p == port {
			ok = true
		}
	}
	if u, err := url.Parse(s.cfg.PublicURL); err == nil && s.cfg.PublicURL != "" && u.Port() == port {
		ok = true
	}
	if _, p, err := net.SplitHostPort(s.cfg.Domain); err == nil && p == port {
		ok = true
	}
	if !ok {
		return name
	}
	return net.JoinHostPort(strings.Trim(name, "[]"), port)
}

// requestHostAllowed reports whether, with no public URL set, the request's
// Host may go into links: loopback (a server tried out on its own machine),
// the configured address domain or one of its app hosts (drive., account.
// and the others of orgHostLabels), or a verified organization domain.
func (s *Server) requestHostAllowed(r *http.Request) bool {
	host := hostName(r.Host)
	if host == "" {
		return false
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	if a, err := netip.ParseAddr(host); err == nil && a.IsLoopback() {
		return true
	}
	if d := hostName(s.cfg.Domain); d != "" {
		if host == d {
			return true
		}
		if label, parent, _ := strings.Cut(host, "."); orgHostLabels[label] && parent == d {
			return true
		}
	}
	_, _, ok := s.hostOrgBase(r)
	return ok
}

// fallbackHost is the host links use when the request's is not allowed:
// the configured domain, else the server's own address the connection came
// to, which the client cannot choose.
func (s *Server) fallbackHost(r *http.Request) string {
	if d := hostName(s.cfg.Domain); d != "" {
		return d
	}
	if a, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr); ok && a != nil {
		if ap, err := netip.ParseAddrPort(a.String()); err == nil {
			return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port()).String()
		}
	}
	return "localhost"
}

// Storage tokens authorise uploads or downloads of one block. They carry an
// expiry time and the session that asked for them, under an HMAC, so no token
// state is kept. A token stops working when it expires or when its session
// ends (sign-out, revocation, or a public link that was revoked).
const (
	storageGetTTL = time.Hour
	storagePutTTL = 2 * time.Hour
)

func (s *Server) storageToken(c *ctx, op, blockID string) string {
	ttl := storageGetTTL
	if op == "put" {
		ttl = storagePutTTL
	}
	head := make([]byte, 9, 9+len(c.uid)+sha256.Size)
	binary.BigEndian.PutUint64(head, uint64(time.Now().Add(ttl).Unix()))
	head[8] = byte(len(c.uid))
	head = append(head, c.uid...)
	return base64.RawURLEncoding.EncodeToString(append(head, s.storageMAC(op, blockID, head)...))
}

func (s *Server) storageMAC(op, blockID string, head []byte) []byte {
	m := hmac.New(sha256.New, s.secret)
	m.Write([]byte(op))
	m.Write([]byte{0})
	m.Write([]byte(blockID))
	m.Write([]byte{0})
	m.Write(head)
	return m.Sum(nil)
}

// checkStorageToken admits a block transfer: nil, errStorageGone for a
// token that is bad, expired or of an ended session (clients ask for a
// fresh URL on 404), or the organization's network refusal (403).
func (s *Server) checkStorageToken(r *http.Request, op, blockID, token string) error {
	uid, ok := s.verifyStorageToken(op, blockID, token)
	if !ok || !s.sessionAlive(uid) {
		return errStorageGone
	}
	return s.storageNetworkCheck(r, uid)
}

// verifyStorageToken checks a token's MAC and expiry and returns the session
// it was issued to.
func (s *Server) verifyStorageToken(op, blockID, token string) (string, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(raw) < 9+sha256.Size {
		return "", false
	}
	n := int(raw[8])
	if len(raw) != 9+n+sha256.Size {
		return "", false
	}
	head, mac := raw[:9+n], raw[9+n:]
	if int64(binary.BigEndian.Uint64(head[:8])) < time.Now().Unix() || !hmac.Equal(mac, s.storageMAC(op, blockID, head)) {
		return "", false
	}
	return string(head[9:]), true
}

// sessionAlive reports whether a signed-in session, or a public-link session
// whose link has not been revoked, still exists.
func (s *Server) sessionAlive(uid string) bool {
	if uid == "" {
		return false
	}
	var n int
	if err := s.st.DB.QueryRow(`SELECT COUNT(*) FROM sessions WHERE uid=?`, uid).Scan(&n); err != nil {
		return false // the database failed: not proven alive
	}
	if n > 0 {
		return true
	}
	var urlID string
	var expires int64
	if err := s.st.DB.QueryRow(`SELECT share_url_id, expires FROM public_sessions WHERE uid=?`, uid).Scan(&urlID, &expires); err != nil ||
		urlID == "" || expires < store.Now() {
		return false
	}
	_, err := s.activeURLIn(s.st.SystemQ("live editing: is the public link still usable"), urlID)
	return err == nil
}

// Blocks returns the store that holds the encrypted file blocks.
func (s *Server) Blocks() blobstore.Store { return s.blocks }

// deleteBlock removes stored block data, logging failures: the caller is
// already cleaning up after another error or a deleted file.
func (s *Server) deleteBlock(id string) {
	if err := s.blocks.Delete(context.Background(), id); err != nil {
		s.log.Error("remove block", "id", id, "err", err)
	}
}

// Routes lists the "METHOD /path" patterns of all JSON endpoints.
func (s *Server) Routes() []string { return s.routes }

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		s.log.Warn("unimplemented endpoint", "method", r.Method, "path", redactPath(r.URL.Path))
		writeJSON(w, http.StatusNotFound, J{"Code": codeNotExists, "Error": "Unknown endpoint"})
	})
	s.healthRoutes()
	s.sourceRoutes()
	s.handle("GET /tests/ping", false, func(c *ctx) (J, error) { return J{}, nil })
	s.handle("GET /core/v4/tests/ping", false, func(c *ctx) (J, error) { return J{}, nil })
	s.coreRoutes()
	s.ssoRoutes()
	s.webBootstrapRoutes()
	s.driveRoutes()
	s.fileRoutes()
	s.sharingRoutes()
	s.activityRoutes()  // a vaultdrive extension, see activity.go
	s.watermarkRoutes() // a vaultdrive extension, see watermark.go
	s.nextcloudRoutes() // a vaultdrive extension, see nextcloud.go
	s.favoriteRoutes()  // a vaultdrive extension, see favorites.go
	s.deviceRoutes()
	s.publicRoutes()
	s.legacyRoutes()
	s.compatRoutes()
	s.publicExtraRoutes()
	s.documentRoutes()
	s.extraRoutes()
	s.accountExtraRoutes()
	s.registerForgotUsername()
	s.contactGroupRoutes()
	s.planRoutes()
	s.organizationRoutes()
	s.orgVolumeRoutes()
	s.shareSuccessionRoutes() // a vaultdrive extension, see org_share_succession.go
	s.orgEventRoutes()
	s.orgHoldRoutes()
	s.orgNetworkRoutes()
	s.orgSessionRoutes()
	s.orgSessionLimitRoutes()
	s.orgReportRoutes()
	s.orgSSORoutes()
	s.scimRoutes()
	s.storageTierRoutes()
	s.miscRoutes()
	s.photoRoutes()
	s.docsRoutes()
	s.officeRoutes() // a vaultdrive extension, see office.go
	s.mailSendRoutes()
	s.webSharedRoutes()
	s.challengeRoutes()
	s.addressKeyMaintenanceRoutes()
	s.signedKeyListRoutes()
	s.refusedWebRoutes()
	s.recoveryContactRoutes() // data recovery contacts, see recovery_contacts.go
	s.ktRoutes()
	s.ktClientRoutes()
	s.ktCTListRoutes()
	s.orgDomainRoutes()
	s.calendarRoutes() // Proton Calendar, see calendar.go
}

// requestLocks names what a signed-in request's transactions lock first
// (store.TxContext): the user, so one user's concurrent writes run one
// after the other, and the volume the route names.
// Drive writes also lock their volume when they read a link (lockVolume).
func requestLocks(c *ctx) []string {
	var keys []string
	if c.userID != "" {
		keys = append(keys, "user:"+c.userID)
	}
	if v := c.r.PathValue("volumeID"); v != "" {
		keys = append(keys, "volume:"+v)
	}
	return keys
}

// isLoopbackName reports whether a link host name (as linkHost holds it,
// IPv6 in brackets) is the reader's own computer.
func isLoopbackName(name string) bool {
	if name == "localhost" || strings.HasSuffix(name, ".localhost") {
		return true
	}
	a, err := netip.ParseAddr(strings.Trim(name, "[]"))
	return err == nil && a.Unmap().IsLoopback()
}
