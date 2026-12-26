// Command vaultdrive runs the end-to-end encrypted drive server.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/backup"
	"github.com/naifqarni/vaultdrive/internal/keycloak"
	"github.com/naifqarni/vaultdrive/internal/mail"
	"github.com/naifqarni/vaultdrive/internal/server"
)

const usage = `Usage:
  vaultdrive serve       [-config FILE] [-data DIR] [-db URL] [-blocks URL]
                         [-blocks-mirror URL] [-blocks-mirror-degraded-writes]
                         [-blocks-mirror-sync DURATION]
                         [-listen ADDR] [-public-url URL]
                         [-allow-signup] [-signup-quota-gb N] [-domain DOMAIN]
                         [-max-folder-children N] [-max-folder-depth N]
                         [-draft-ttl DURATION] [-gc-interval DURATION]
                         [-trusted-proxies LIST] [-shared-addresses LIST] [-rate-limit N] [-session-rate-limit N] [-tenant-rate-limit N]
                         [-session-max-age DURATION] [-org-session-max-age DURATION] [-org-session-idle-timeout DURATION]
                         [-two-factor-grace DURATION] [-max-links N]
                         [-session-recovery-delay DURATION] [-plan NAME]
                         [-plan-max-members N] [-org-quota-gb N]
                         [-log-format text|json] [-access-log] [-metrics-addr ADDR]
                         [-admin-addr ADDR]
                         [-backup-dir DIR] [-backup-interval DURATION]
                         [-backup-keep N] [-backup-keep-weekly N]
                         [-audit-signing-key FILE] [-audit-trusted-keys KEYS] [-audit-accept-new-key]
                         [-audit-adopt] [-audit-checkpoint-interval DURATION]
  vaultdrive user add    [-config FILE] [-data DIR] [-db URL] -name NAME -email EMAIL [-quota-gb N]
  vaultdrive user disable-2fa [-config FILE] [-data DIR] [-db URL] -name NAME
  vaultdrive user 2fa-grace [-config FILE] [-data DIR] [-db URL] -name NAME
  vaultdrive user delete [-config FILE] [-data DIR] [-db URL] -name NAME
  vaultdrive user prune  [-config FILE] [-data DIR] [-db URL] -prefix PREFIX [-older-than DURATION]
  vaultdrive audit verify [-config FILE] [-data DIR] [-db URL] [-org ID] [-checkpoint FILE]...
  vaultdrive audit verify -file EXPORT.jsonl -pubkey KEY [-checkpoint FILE]...
  vaultdrive audit pubkey [-config FILE] [-data DIR] [-audit-signing-key FILE]
  vaultdrive operator add|reset|disable|enable [-config FILE] [-data DIR] [-db URL] -name NAME
  vaultdrive operator list|verify-log [-config FILE] [-data DIR] [-db URL]
  vaultdrive domains list [-config FILE] [-data DIR] [-db URL] [-json]
  vaultdrive kt ct-log-list status [-config FILE] [-data DIR] [-db URL]
  vaultdrive kt ct-log-list import [-config FILE] [-data DIR] [-db URL] -list log_list.json -sig log_list.sig
  vaultdrive secrets status|rotate [-config FILE] [-data DIR] [-db URL]
  vaultdrive secrets new-key
  vaultdrive blocks sync [-config FILE] [-data DIR] [-db URL] [-blocks URL] -blocks-mirror URL
                         [-verify] [-dry-run]
  vaultdrive backup      [-config FILE] [-data DIR] [-db URL] [-blocks URL]
                         (-out DIR | -dir DIR [-keep N] [-keep-weekly N])
  vaultdrive restore     [-config FILE] [-data DIR] [-db URL] [-blocks URL]
                         -from DIR [-replace] [-allow-missing]
  vaultdrive verify-backup -from DIR [-deep]
  vaultdrive migrate     [-config FILE] [-data DIR] [-db URL] [-apply]
  vaultdrive mail-test   [-config FILE] -to ADDRESS
  vaultdrive healthcheck [-url URL]
                            [-expires YYYY-MM-DD | -days N] [-grace-days N] [-features LIST] [-out FILE]
  vaultdrive version

Every flag can also be set with an environment variable named VAULTDRIVE_
plus the flag name in capitals with dashes as underscores (-public-url is
VAULTDRIVE_PUBLIC_URL), or in a KEY=VALUE config file named by -config or
VAULTDRIVE_CONFIG. Flags win over the environment, and the environment wins
over the file.

Storage (both default to files in the data directory; see docs/storage.md):
  -db       metadata database: empty for SQLite in DIR/drive.db, or a
            postgres:// URL.
  -blocks   encrypted file blocks: empty for DIR/blocks, a directory, or an
            S3-compatible bucket as
            s3://BUCKET/PREFIX?endpoint=HOST:PORT&region=R&path-style=1&insecure=1&create=1
            with credentials in VAULTDRIVE_S3_ACCESS_KEY_ID and
            VAULTDRIVE_S3_SECRET_ACCESS_KEY (or the usual AWS sources).
  -blocks-mirror
            a second block store, written with every block and read when
            the first fails (RAID 1): a directory or s3:// URL as for
            -blocks, with credentials in VAULTDRIVE_S3_MIRROR_ACCESS_KEY_ID
            and VAULTDRIVE_S3_MIRROR_SECRET_ACCESS_KEY. "blocks sync"
            copies blocks that one store lacks, and with -verify replaces
            copies that fail their hash.

Mail is sent only when VAULTDRIVE_SMTP_HOST is set; the other SMTP settings
(VAULTDRIVE_SMTP_PORT, _USERNAME, _PASSWORD, _FROM, _SECURITY) and
VAULTDRIVE_BRAND_NAME are read from the environment or the config file only.

Backups (see docs/backup-restore.md): with -backup-dir the server adds a
snapshot of the database and blocks to that backup set every
-backup-interval (default 24h), keeping -backup-keep (default 7) and the
newest of -backup-keep-weekly (default 4) earlier weeks. "vaultdrive
backup" makes one by hand, "verify-backup" checks one and "restore" puts one
on a fresh server.

The operator's admin panel is served only when -admin-addr is set, on that
address. Each operator signs in with their own account (name, password and an
authenticator app code); "operator add" prints the one-time setup code of a
new account. A server that used the shared VAULTDRIVE_ADMIN_TOKEN can set up
its first operator account with it from the panel; once one account is
active the token no longer signs in. See docs/admin.md.

"domains list" prints every organization's web address and the hosts it
needs a certificate for; -json prints what GET /api/domains answers. The
certificate script (deploy/proxy/customer-certs.sh) runs it on the server,
so it needs no operator credential.

"user add" reads the password from the VAULTDRIVE_PASSWORD environment
variable, or from standard input when it is not set.

The server's own keys, TOTP seeds and identity provider client secrets are
sealed in the database with the secrets key: DATA/secrets.key (made on first
start), the file VAULTDRIVE_SECRETS_KEY_FILE names, or VAULTDRIVE_SECRETS_KEY.
Backups leave it out; keep a copy apart from them. "secrets status" shows the
keys and what each sealed, "secrets rotate" seals everything with a new key,
"secrets new-key" prints one. See
docs/backup-restore.md.

"kt ct-log-list import" stores Google's Certificate Transparency log list,
copied by hand from https://www.gstatic.com/ct/log_list/v3/ (log_list.json
and log_list.sig), on a server that cannot fetch it: the web clients turn
key transparency off 70 days after the list they use was made. The
signature is checked against Google's key. See docs/key-transparency.md.

"audit verify" checks the tamper-evident audit log: every organization's
hash chain, its signatures and the checkpoints given with -checkpoint, and
exits 1 if anything was changed. See docs/audit-integrity.md.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	var err error
	switch {
	case os.Args[1] == "serve":
		err = serve(os.Args[2:])
	case os.Args[1] == "user" && len(os.Args) > 2 && os.Args[2] == "add":
		err = userAdd(os.Args[3:])
	case os.Args[1] == "user" && len(os.Args) > 2 && os.Args[2] == "disable-2fa":
		err = userDisable2FA(os.Args[3:])
	case os.Args[1] == "user" && len(os.Args) > 2 && os.Args[2] == "2fa-grace":
		err = userTwoFactorGrace(os.Args[3:])
	case os.Args[1] == "user" && len(os.Args) > 2 && os.Args[2] == "delete":
		err = userDelete(os.Args[3:])
	case os.Args[1] == "user" && len(os.Args) > 2 && os.Args[2] == "prune":
		err = userPrune(os.Args[3:])
	case os.Args[1] == "audit" && len(os.Args) > 2 && os.Args[2] == "verify":
		err = auditVerify(os.Args[3:], os.Stdout)
	case os.Args[1] == "audit" && len(os.Args) > 2 && os.Args[2] == "pubkey":
		err = auditPubkey(os.Args[3:], os.Stdout)
	case os.Args[1] == "secrets":
		err = secretsCmd(os.Args[2:], os.Stdout)
	case os.Args[1] == "kt" && len(os.Args) > 2 && os.Args[2] == "ct-log-list":
		err = ktCTLogListCmd(os.Args[3:], os.Stdout)
	case os.Args[1] == "operator":
		err = operatorCmd(os.Args[2:], os.Stdout)
	case os.Args[1] == "domains" && len(os.Args) > 2 && os.Args[2] == "list":
		err = domainsList(os.Args[3:], os.Stdout)
	case os.Args[1] == "blocks" && len(os.Args) > 2 && os.Args[2] == "sync":
		err = blocksSync(os.Args[3:])
	case os.Args[1] == "backup":
		err = backupCmd(os.Args[2:])
	case os.Args[1] == "restore":
		err = restoreCmd(os.Args[2:])
	case os.Args[1] == "verify-backup":
		err = verifyBackupCmd(os.Args[2:])
	case os.Args[1] == "migrate":
		err = migrate(os.Args[2:])
	case os.Args[1] == "mail-test":
		err = mailTest(os.Args[2:])
	case os.Args[1] == "healthcheck":
		err = healthcheck(os.Args[2:])
	case os.Args[1] == "version" || os.Args[1] == "-version" || os.Args[1] == "--version":
		fmt.Println(server.Version)
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func serve(args []string) error {
	if err := loadConfig(configPath(args)); err != nil {
		return err
	}
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	fs.String("config", "", "KEY=VALUE config file (env VAULTDRIVE_CONFIG)")
	data := fs.String("data", envString("VAULTDRIVE_DATA", "./data"), "data directory (env VAULTDRIVE_DATA)")
	db := fs.String("db", envString("VAULTDRIVE_DB", ""), "metadata database: empty for SQLite in the data directory, or a postgres:// URL (env VAULTDRIVE_DB)")
	blocks := fs.String("blocks", envString("VAULTDRIVE_BLOCKS", ""), "block store: empty for the data directory, a directory, or s3://BUCKET/PREFIX?endpoint=... (env VAULTDRIVE_BLOCKS)")
	mirror := mirrorFlags(fs)
	mirrorSync := fs.Duration("blocks-mirror-sync", envDuration("VAULTDRIVE_BLOCKS_MIRROR_SYNC", time.Hour), "with -blocks-mirror, how often to copy blocks that one store lacks to it (env VAULTDRIVE_BLOCKS_MIRROR_SYNC; 0 turns it off)")
	listen := fs.String("listen", envString("VAULTDRIVE_LISTEN", "127.0.0.1:8080"), "listen address (env VAULTDRIVE_LISTEN)")
	publicURL := fs.String("public-url", envString("VAULTDRIVE_PUBLIC_URL", ""), "external base URL, e.g. https://drive.example.com (env VAULTDRIVE_PUBLIC_URL; default: taken from each request)")
	allowSignup := fs.Bool("allow-signup", envBool("VAULTDRIVE_ALLOW_SIGNUP", false), "let anyone who can reach the server create an account (env VAULTDRIVE_ALLOW_SIGNUP)")
	signupQuota := fs.Int64("signup-quota-gb", envInt("VAULTDRIVE_SIGNUP_QUOTA_GB", 5), "storage quota of a signed-up account in GiB (env VAULTDRIVE_SIGNUP_QUOTA_GB)")
	domain := fs.String("domain", envString("VAULTDRIVE_DOMAIN", ""), "domain of new addresses (env VAULTDRIVE_DOMAIN; default: the server's host name)")
	maxChildren := fs.Int("max-folder-children", int(envInt("VAULTDRIVE_MAX_FOLDER_CHILDREN", 0)), "most items one folder may hold (env VAULTDRIVE_MAX_FOLDER_CHILDREN; default 100000)")
	maxDepth := fs.Int("max-folder-depth", int(envInt("VAULTDRIVE_MAX_FOLDER_DEPTH", 0)), "deepest a file or folder may be nested (env VAULTDRIVE_MAX_FOLDER_DEPTH; default 100)")
	draftTTL := fs.Duration("draft-ttl", envDuration("VAULTDRIVE_DRAFT_TTL", server.DefaultDraftTTL), "delete upload drafts after this long without block activity (env VAULTDRIVE_DRAFT_TTL)")
	auditRetention := fs.Duration("audit-retention", envDuration("VAULTDRIVE_AUDIT_RETENTION", server.DefaultAuditRetention), "keep audit events this long; negative keeps them forever (env VAULTDRIVE_AUDIT_RETENTION)")
	auditKey := fs.String("audit-signing-key", envString("VAULTDRIVE_AUDIT_SIGNING_KEY", ""), "PEM Ed25519 key that signs the audit log; keep it off the database host and out of database backups (env VAULTDRIVE_AUDIT_SIGNING_KEY; default DATA/audit-signing.key, made on first start)")
	auditTrusted := fs.String("audit-trusted-keys", envString("VAULTDRIVE_AUDIT_TRUSTED_KEYS", ""), "more base64 public keys whose audit signatures verify, such as the key before a rotation (env VAULTDRIVE_AUDIT_TRUSTED_KEYS)")
	auditAdopt := fs.Bool("audit-adopt", envBool("VAULTDRIVE_AUDIT_ADOPT", false), "adopt audit chains whose start is not signed (retention from before signing) although this server adopted once already, for a database restored from before the upgrade (env VAULTDRIVE_AUDIT_ADOPT)")
	auditNewKey := fs.Bool("audit-accept-new-key", envBool("VAULTDRIVE_AUDIT_ACCEPT_NEW_KEY", false), "make a new audit signing key although the database holds chains signed by another one (env VAULTDRIVE_AUDIT_ACCEPT_NEW_KEY)")
	auditCheckpoints := fs.Duration("audit-checkpoint-interval", envDuration("VAULTDRIVE_AUDIT_CHECKPOINT_INTERVAL", time.Hour), "how often each organization's signed audit head is kept as a checkpoint (env VAULTDRIVE_AUDIT_CHECKPOINT_INTERVAL)")
	activityRetention := fs.Duration("activity-retention", envDuration("VAULTDRIVE_ACTIVITY_RETENTION", server.DefaultActivityRetention), "keep activity entries this long; negative keeps them forever (env VAULTDRIVE_ACTIVITY_RETENTION)")
	eventRetention := fs.Duration("event-retention", envDuration("VAULTDRIVE_EVENT_RETENTION", server.DefaultEventRetention), "keep sync events this long; clients further behind reload everything; negative keeps them forever (env VAULTDRIVE_EVENT_RETENTION)")
	ktDomain := fs.String("kt-domain", envString("VAULTDRIVE_KT_DOMAIN", ""), "domain under which each key transparency epoch gets a public certificate over ACME HTTP-01; its names (a wildcard DNS record) must reach this server on port 80 (env VAULTDRIVE_KT_DOMAIN; default: epochs get no certificate; docs/key-transparency.md)")
	ktClients := fs.String("kt-clients", envString("VAULTDRIVE_KT_CLIENTS", ""), "what the web clients do with key transparency: off, log (verify keys, log failures) or warn (also warn the user) (env VAULTDRIVE_KT_CLIENTS; default: log with -kt-domain, off without)")
	ktCTListURL := fs.String("kt-ct-log-list-url", envString("VAULTDRIVE_KT_CT_LOG_LIST_URL", ""), "directory with Google's CT log list (log_list.json, log_list.sig) that the server serves to the web clients so their key transparency does not switch off 70 days after the build; a mirror, or off to import it by hand with \"vaultdrive kt ct-log-list import\" (env VAULTDRIVE_KT_CT_LOG_LIST_URL; default "+server.DefaultKTCTLogListURL+")")
	ktIssuer := fs.String("kt-acme-issuer", envString("VAULTDRIVE_KT_ACME_ISSUER", "letsencrypt"), "certificate authority of the epoch certificates: letsencrypt or zerossl (env VAULTDRIVE_KT_ACME_ISSUER)")
	ktDirectory := fs.String("kt-acme-directory", envString("VAULTDRIVE_KT_ACME_DIRECTORY", ""), "ACME directory URL of the epoch certificates (env VAULTDRIVE_KT_ACME_DIRECTORY; default: the issuer's)")
	ktEmail := fs.String("kt-acme-email", envString("VAULTDRIVE_KT_ACME_EMAIL", ""), "contact address of the ACME account (env VAULTDRIVE_KT_ACME_EMAIL)")
	ktEABKeyID := fs.String("kt-acme-eab-kid", envString("VAULTDRIVE_KT_ACME_EAB_KID", ""), "ACME external account binding key ID, which ZeroSSL needs; its HMAC key goes in VAULTDRIVE_KT_ACME_EAB_HMAC (env VAULTDRIVE_KT_ACME_EAB_KID)")
	ktEpochInterval := fs.Duration("kt-epoch-interval", envDuration("VAULTDRIVE_KT_EPOCH_INTERVAL", server.KTEpochEvery), "how often to start a key transparency epoch (env VAULTDRIVE_KT_EPOCH_INTERVAL; 0 turns epochs off)")
	gcInterval := fs.Duration("gc-interval", envDuration("VAULTDRIVE_GC_INTERVAL", 10*time.Minute), "how often to clean up abandoned drafts and blocks, and (at most hourly) trim logs, dead sessions and expired codes (env VAULTDRIVE_GC_INTERVAL; 0 turns it off)")
	proxies := fs.String("trusted-proxies", envString("VAULTDRIVE_TRUSTED_PROXIES", "default"), "comma-separated addresses, networks or host names of proxies whose X-Forwarded-For is believed; \"default\" is loopback only, \"private\" the private networks, \"none\" trusts none (env VAULTDRIVE_TRUSTED_PROXIES)")
	shared := fs.String("shared-addresses", envString("VAULTDRIVE_SHARED_ADDRESSES", ""), "comma-separated ADDRESS=PEOPLE or NETWORK=PEOPLE: addresses that many people share, such as an office's NAT; each gets that many people's allowance of -rate-limit and failed sign-ins (env VAULTDRIVE_SHARED_ADDRESSES)")
	rateLimit := fs.Int("rate-limit", int(envInt("VAULTDRIVE_RATE_LIMIT", 0)), "requests per minute one address may send without a session (env VAULTDRIVE_RATE_LIMIT; default 120, -1 turns it off)")
	tenantRate := fs.Int("tenant-rate-limit", int(envInt("VAULTDRIVE_TENANT_RATE_LIMIT", 0)), "requests per minute all sessions of one organization may send to this node (env VAULTDRIVE_TENANT_RATE_LIMIT; default 30000, -1 turns it off)")
	sessionRate := fs.Int("session-rate-limit", int(envInt("VAULTDRIVE_SESSION_RATE_LIMIT", 0)), "requests per minute one signed-in session may send (env VAULTDRIVE_SESSION_RATE_LIMIT; default 1200, -1 turns it off)")
	sessionMaxAge := fs.Duration("session-max-age", envDuration("VAULTDRIVE_SESSION_MAX_AGE", 0), "sign sessions out this long after sign-in, however often they refresh (env VAULTDRIVE_SESSION_MAX_AGE; default 4320h, 180 days)")
	orgSessionMaxAge := fs.Duration("org-session-max-age", envDuration("VAULTDRIVE_ORG_SESSION_MAX_AGE", 0), "sign organizations' members out this long after sign-in unless their administrator sets another lifetime; -1s leaves the server's (env VAULTDRIVE_ORG_SESSION_MAX_AGE; default 24h)")
	orgSessionIdle := fs.Duration("org-session-idle-timeout", envDuration("VAULTDRIVE_ORG_SESSION_IDLE_TIMEOUT", 0), "sign organizations' members out after this long without a request unless their administrator sets another timeout; -1s leaves the server's (env VAULTDRIVE_ORG_SESSION_IDLE_TIMEOUT; default 1h)")
	orgAdminMaxAge := fs.Duration("org-admin-session-max-age", envDuration("VAULTDRIVE_ORG_ADMIN_SESSION_MAX_AGE", 0), "sign organizations' administrators out this long after sign-in unless the organization sets another lifetime, never later than its members; -1s leaves the members' rule (env VAULTDRIVE_ORG_ADMIN_SESSION_MAX_AGE; default 12h)")
	orgAdminIdle := fs.Duration("org-admin-session-idle-timeout", envDuration("VAULTDRIVE_ORG_ADMIN_SESSION_IDLE_TIMEOUT", 0), "sign organizations' administrators out after this long without a request unless the organization sets another timeout, never later than its members; -1s leaves the members' rule (env VAULTDRIVE_ORG_ADMIN_SESSION_IDLE_TIMEOUT; default 15m)")
	twoFactorGrace := fs.Duration("two-factor-grace", envDuration("VAULTDRIVE_TWO_FACTOR_GRACE", 14*24*time.Hour), "how long members an organization's two-factor requirement covers may go on without a second factor, from when it was set or they joined; after it they can only set one up (env VAULTDRIVE_TWO_FACTOR_GRACE; 0 enforces it at once)")
	maxLinks := fs.Int("max-links", int(envInt("VAULTDRIVE_MAX_LINKS", 0)), "most files and folders one account may have (env VAULTDRIVE_MAX_LINKS; default 1000000)")
	cryptoProfile := fs.String("crypto-profile", envString("VAULTDRIVE_CRYPTO_PROFILE", server.CryptoProfileStandard), "post-quantum profile of new keys: standard (ML-KEM-768/ML-DSA-65 with Curve25519) or cnsa (ML-KEM-1024/ML-DSA-87 with P-521) (env VAULTDRIVE_CRYPTO_PROFILE)")
	plan := fs.String("plan", envString("VAULTDRIVE_PLAN", server.DefaultPlan), "plan every account is subscribed to; \"free\" turns plans and multi-user support off (env VAULTDRIVE_PLAN)")
	planMembers := fs.Int64("plan-max-members", envInt("VAULTDRIVE_PLAN_MAX_MEMBERS", 100), "most users one organization may have (env VAULTDRIVE_PLAN_MAX_MEMBERS)")
	memberAddresses := fs.String("member-addresses", envString("VAULTDRIVE_MEMBER_ADDRESSES", "email"), "how organization admins name new users: \"email\", any email address such as a work address, or \"domain\", a new address on -domain, which also lets admins make users private (env VAULTDRIVE_MEMBER_ADDRESSES)")
	invitedUsers := fs.String("invited-users", envString("VAULTDRIVE_INVITED_USERS", "private"), "users an organization admin invites by email: \"private\", their keys stay their own and admins cannot read their files, or \"managed\", the organization gets a copy of their key (env VAULTDRIVE_INVITED_USERS)")
	orgQuota := fs.Int64("org-quota-gb", envInt("VAULTDRIVE_ORG_QUOTA_GB", 10240), "storage in GiB an organization admin can share out among its users (env VAULTDRIVE_ORG_QUOTA_GB)")
	recoveryDelay := fs.Duration("session-recovery-delay", envDuration("VAULTDRIVE_SESSION_RECOVERY_DELAY", 72*time.Hour), "wait before a signed-in session that started account recovery may set a new password (env VAULTDRIVE_SESSION_RECOVERY_DELAY)")
	nextcloudURL := fs.String("nextcloud-url", envString("VAULTDRIVE_NEXTCLOUD_URL", ""), "the Nextcloud server people move their files from, pre-filled in the migration page, e.g. https://cloud.example.com (env VAULTDRIVE_NEXTCLOUD_URL; default: each person types theirs; see docs/nextcloud-migration.md)")
	nextcloudUpstreams := fs.String("nextcloud-upstreams", envString("VAULTDRIVE_NEXTCLOUD_UPSTREAMS", ""), "comma-separated host=URL pairs: a Nextcloud host people type in, and where this server reaches it instead, e.g. cloud.example.com=http://nextcloud (env VAULTDRIVE_NEXTCLOUD_UPSTREAMS)")
	nextcloudPrivate := fs.Bool("nextcloud-allow-private", envBool("VAULTDRIVE_NEXTCLOUD_ALLOW_PRIVATE", false), "let people move from a Nextcloud they type in at a private-network address (env VAULTDRIVE_NEXTCLOUD_ALLOW_PRIVATE)")
	calendarPrivate := fs.Bool("calendar-fetch-private", envBool("VAULTDRIVE_CALENDAR_FETCH_PRIVATE", false), "let calendars subscribed by URL be fetched from a private-network address (env VAULTDRIVE_CALENDAR_FETCH_PRIVATE)")
	sourceURL := fs.String("source-url", envString("VAULTDRIVE_SOURCE_URL", ""), "where users get the source code of the running version, which GET /source and the apps' Source code links point to (GNU AGPL section 13); an https URL, {version} is replaced by the release; set it to your own repository if you run a modified build (env VAULTDRIVE_SOURCE_URL; default "+server.DefaultSourceURL+")")
	oidcPrivate := fs.Bool("oidc-allow-private", envBool("VAULTDRIVE_OIDC_ALLOW_PRIVATE", false), "let organization admins set an identity provider at a private-network or local address; providers the operator sets may always be there (env VAULTDRIVE_OIDC_ALLOW_PRIVATE)")
	logFormat := fs.String("log-format", envString("VAULTDRIVE_LOG_FORMAT", "text"), "log format, text or json (env VAULTDRIVE_LOG_FORMAT)")
	emailReset := fs.Bool("email-password-reset", envBool("VAULTDRIVE_EMAIL_PASSWORD_RESET", false), "offer password reset by email to people who turn it on; needs mail (env VAULTDRIVE_EMAIL_PASSWORD_RESET)")
	smsReset := fs.Bool("sms-password-reset", envBool("VAULTDRIVE_SMS_PASSWORD_RESET", false), "offer password reset by text message to people who turn it on; needs VAULTDRIVE_SMS_PROVIDER (env VAULTDRIVE_SMS_PASSWORD_RESET)")
	accessLog := fs.Bool("access-log", envBool("VAULTDRIVE_ACCESS_LOG", false), "log one line per request (env VAULTDRIVE_ACCESS_LOG)")
	metricsAddr := fs.String("metrics-addr", envString("VAULTDRIVE_METRICS_ADDR", ""), "serve Prometheus metrics, /stats, /errors and the Alertmanager webhook /alerts on this address, e.g. 127.0.0.1:9090; keep it off the public network (env VAULTDRIVE_METRICS_ADDR; default off; see docs/monitoring.md)")
	backupDir := fs.String("backup-dir", envString("VAULTDRIVE_BACKUP_DIR", ""), "take scheduled backups into this backup set, ideally on another disk (env VAULTDRIVE_BACKUP_DIR; default off; see docs/backup-restore.md)")
	backupInterval := fs.Duration("backup-interval", envDuration("VAULTDRIVE_BACKUP_INTERVAL", 24*time.Hour), "with -backup-dir: time between backups (env VAULTDRIVE_BACKUP_INTERVAL)")
	backupKeep := fs.Int("backup-keep", int(envInt("VAULTDRIVE_BACKUP_KEEP", 7)), "with -backup-dir: newest backups to keep (env VAULTDRIVE_BACKUP_KEEP)")
	backupWeekly := fs.Int("backup-keep-weekly", int(envInt("VAULTDRIVE_BACKUP_KEEP_WEEKLY", 4)), "with -backup-dir: also keep the newest backup of this many earlier weeks, -1 for none (env VAULTDRIVE_BACKUP_KEEP_WEEKLY)")
	adminProxies := fs.String("admin-trusted-proxies", envString("VAULTDRIVE_ADMIN_TRUSTED_PROXIES", ""), "comma-separated addresses or networks of proxies in front of the admin listener whose X-Forwarded-For it believes; by default it believes none, not even -trusted-proxies (env VAULTDRIVE_ADMIN_TRUSTED_PROXIES)")
	adminPasswordOnly := fs.Bool("admin-password-only", envBool("VAULTDRIVE_ADMIN_PASSWORD_ONLY", false), "let operators set up and sign in to the admin panel with a password alone, without an authenticator code; for development servers only, never in production (env VAULTDRIVE_ADMIN_PASSWORD_ONLY; default off)")
	adminAddr := fs.String("admin-addr", envString("VAULTDRIVE_ADMIN_ADDR", ""), "serve the operator's admin panel on this address, e.g. 127.0.0.1:8081; operators sign in with their own accounts, see vaultdrive operator (env VAULTDRIVE_ADMIN_ADDR; default off)")
	fs.Parse(args)
	log, err := newLogger(*logFormat)
	if err != nil {
		return err
	}
	if *memberAddresses != "email" && *memberAddresses != server.MemberAddressesDomain {
		return fmt.Errorf("-member-addresses must be email or domain, not %q", *memberAddresses)
	}
	if !server.ValidCryptoProfile(*cryptoProfile) {
		return fmt.Errorf("-crypto-profile must be standard or cnsa, not %q", *cryptoProfile)
	}
	if *invitedUsers != "private" && *invitedUsers != server.InvitedUsersManaged {
		return fmt.Errorf("-invited-users must be private or managed, not %q", *invitedUsers)
	}
	upstreams, err := parseUpstreams(*nextcloudUpstreams)
	if err != nil {
		return err
	}
	trusted, trustedHosts, err := parseProxies(*proxies)
	if err != nil {
		return err
	}
	adminTrusted, adminHosts, err := parseProxies(*adminProxies)
	if err != nil {
		return fmt.Errorf("-admin-trusted-proxies: %w", err)
	}
	if len(adminHosts) > 0 {
		return fmt.Errorf("-admin-trusted-proxies takes addresses and networks, not host names such as %q", adminHosts[0])
	}
	sharedAddrs, err := parseSharedAddresses(*shared)
	if err != nil {
		return err
	}
	smtpSender, err := smtpFromEnv()
	if err != nil {
		return err
	}
	var mailer mail.Sender
	if smtpSender != nil {
		mailer = smtpSender
	}
	smsCfg, err := smsFromEnv()
	if err != nil {
		return err
	}
	if *smsReset && smsCfg.sender == nil {
		return errors.New("-sms-password-reset needs a text message provider: set VAULTDRIVE_SMS_PROVIDER")
	}
	mailLang := strings.ToLower(envString("VAULTDRIVE_MAIL_LANGUAGE", "en"))
	if !slices.Contains(server.MailLanguages, mailLang) {
		return fmt.Errorf("VAULTDRIVE_MAIL_LANGUAGE is %q: use en or ar", mailLang)
	}

	st, err := openStore(*data, *db)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := refuseSQLiteLeftBehind(*data, st); err != nil {
		return err
	}
	if st.Dialect != "postgres" {
		slog.Warn("this server keeps its database in SQLite, which a coming release stops supporting: move it to Postgres (docs/storage.md, \"Moving from SQLite to Postgres\")")
	}
	if st.Dialect == "postgres" {
		var super bool
		if err := st.DB.QueryRow(`SELECT rolsuper FROM pg_roles WHERE rolname = session_user`).Scan(&super); err != nil {
			return fmt.Errorf("check the database user: %w", err)
		}
		if super {
			slog.Warn("the server signs in to Postgres as a superuser, which can step around row-level security and run programs on the database machine: give it an ordinary user (docs/storage.md, \"An ordinary database user\")")
		}
	}
	if on, why := st.RLS(); st.Dialect == "postgres" && !on {
		slog.Warn("Postgres row-level security is off; organizations are kept apart by the scope check alone", "reason", why)
	}
	bs, err := mirror.open(*blocks, *data, log)
	if err != nil {
		return err
	}
	srv, err := server.New(server.Config{
		DataDir: *data, Blocks: bs, PublicURL: *publicURL, Logger: log,
		AllowSignup: *allowSignup, SignupQuota: *signupQuota << 30, Domain: *domain,
		MaxFolderChildren: *maxChildren, MaxFolderDepth: *maxDepth,
		DraftTTL:                *draftTTL,
		AuditRetention:          *auditRetention,
		AuditSigningKey:         *auditKey,
		SecretsKey:              secretsKeySource(*data).Env,
		SecretsKeyFile:          secretsKeySource(*data).File,
		AuditTrustedKeys:        *auditTrusted,
		AuditAcceptNewKey:       *auditNewKey,
		AuditAdopt:              *auditAdopt,
		AuditAcceptRollback:     envString("VAULTDRIVE_AUDIT_ACCEPT_ROLLBACK", ""),
		AuditCheckpointInterval: *auditCheckpoints,
		ActivityRetention:       *activityRetention,
		EventRetention:          *eventRetention,
		SessionRecoveryDelay:    *recoveryDelay,
		TrustedProxies:          trusted,
		TrustedProxyHosts:       trustedHosts,
		AdminTrustedProxies:     adminTrusted,
		AdminPasswordOnly:       *adminPasswordOnly,
		AnonRateLimit:           *rateLimit,
		SharedAddresses:         sharedAddrs,
		SessionMaxAge:           *sessionMaxAge,
		OrgSessionMaxAge:        *orgSessionMaxAge,
		OrgSessionIdleTimeout:   *orgSessionIdle,
		OrgAdminMaxAge:          *orgAdminMaxAge,
		OrgAdminIdleTimeout:     *orgAdminIdle,
		TwoFactorGrace:          graceConfig(*twoFactorGrace),
		SessionRateLimit:        *sessionRate,
		TenantRateLimit:         *tenantRate,
		MaxLinks:                *maxLinks,
		Plan:                    *plan,
		CryptoProfile:           *cryptoProfile,
		PlanMaxMembers:          *planMembers,
		OrgMaxSpace:             *orgQuota << 30,
		MemberAddresses:         *memberAddresses,
		InvitedUsers:            *invitedUsers,
		Mailer:                  mailer,
		EmailReset:              *emailReset,
		SMS:                     smsCfg.sender,
		SMSReset:                *smsReset,
		SMSMaxPerHour:           smsCfg.maxPerHour,
		SMSAllowedPrefixes:      smsCfg.prefixes,
		BrandName:               envString("VAULTDRIVE_BRAND_NAME", ""),
		NextcloudURL:            *nextcloudURL,
		NextcloudAllowPrivate:   *nextcloudPrivate,
		NextcloudUpstreams:      upstreams,
		NextcloudDemoLogin:      envString("VAULTDRIVE_NEXTCLOUD_DEMO_LOGIN", ""),
		NextcloudDemoPassword:   envString("VAULTDRIVE_NEXTCLOUD_DEMO_PASSWORD", ""),
		MailLanguage:            mailLang,
		OIDCAllowPrivate:        *oidcPrivate,
		SourceURL:               *sourceURL,
		CalendarFetchPrivate:    *calendarPrivate,
		AccessLog:               *accessLog,
		KTDomain:                *ktDomain,
		KTClients:               *ktClients,
		KTCTLogListURL:          *ktCTListURL,
		KTACME: server.KTACMEConfig{
			Issuer: *ktIssuer, Directory: *ktDirectory, Email: *ktEmail,
			EABKeyID: *ktEABKeyID, EABHMAC: envString("VAULTDRIVE_KT_ACME_EAB_HMAC", ""),
		},
		BackupDir:      *backupDir,
		Keycloak:       keycloakFromEnv(smtpSender),
		CustomerDomain: envString("VAULTDRIVE_CUSTOMER_DOMAIN", ""),
	}, st)
	if err != nil {
		return err
	}
	log.Info("listening", "addr", *listen, "data", *data, "db", st.Dialect, "blocks", fmt.Sprintf("%T", bs), "public_url", *publicURL, "trusted_proxies", *proxies, "shared_addresses", *shared, "allow_signup", *allowSignup, "mail", mailer != nil, "sms", smsCfg.sender != nil)
	// No read or write timeout: block uploads and downloads can be slow.
	hs := &http.Server{Addr: *listen, Handler: srv, ReadHeaderTimeout: 30 * time.Second, IdleTimeout: 2 * time.Minute}

	// Stop cleanly on SIGTERM (docker stop) so the database is closed
	// after in-flight requests finish.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *gcInterval > 0 {
		go srv.RunGC(ctx, *gcInterval)
	}
	// Sign the heads of the audit log's hash chains and keep checkpoints
	// (internal/server/audit_sign.go).
	go srv.RunAuditChain(ctx, 2*time.Second)
	if *backupDir != "" {
		if *backupInterval <= 0 {
			return errors.New("-backup-interval must be positive")
		}
		log.Info("scheduled backups", "dir", *backupDir, "interval", *backupInterval, "keep", *backupKeep, "keep_weekly", *backupWeekly)
		go backup.Schedule(ctx, st, bs, backup.SetConfig{
			Dir: *backupDir, Keep: *backupKeep, KeepWeekly: *backupWeekly, ConfigFile: configPath(args), Log: log,
		}, *backupInterval, srv.BackupDone)
	}
	go srv.RunMirrorSync(ctx, *mirrorSync) // nothing without -blocks-mirror
	// Activity emails (internal/server/activity_mail.go); nothing without a mailer.
	go srv.RunActivityMail(ctx, time.Minute)
	// The mail outbox: messages the mail provider did not take at first (internal/server/mail_outbox.go).
	go srv.RunMail(ctx, time.Minute)
	go srv.RunCalendarSubscriptions(ctx, time.Minute)
	// Our single sign-on: keep members in step with their realms (internal/server/idp_realm.go).
	go srv.RunRealmSync(ctx, time.Minute)
	// Key transparency epochs (internal/server/kt_epochs.go).
	go srv.RunKTEpochs(ctx, *ktEpochInterval)
	// The CT log list the web clients check epoch certificates against (internal/server/kt_ctlist.go).
	go srv.RunKTCTLogList(ctx)
	// Custom domains waiting for their DNS records (internal/server/org_domains.go).
	go srv.RunDomainChecks(ctx, time.Minute)
	errc := make(chan error, 3)
	go func() { errc <- hs.ListenAndServe() }()
	var ms *http.Server
	if *metricsAddr != "" {
		ops := srv.OpsHandler(server.OpsConfig{
			AlertEmail: envString("VAULTDRIVE_ALERT_EMAIL", ""),
			AlertToken: envString("VAULTDRIVE_ALERT_TOKEN", ""),
		})
		ms = &http.Server{Addr: *metricsAddr, Handler: ops, ReadHeaderTimeout: 10 * time.Second}
		log.Info("serving metrics and operations endpoints", "addr", *metricsAddr, "alert_email", envString("VAULTDRIVE_ALERT_EMAIL", "") != "")
		go func() { errc <- ms.ListenAndServe() }()
	}
	var as *http.Server
	if *adminAddr != "" {
		h, err := srv.AdminHandler(os.Getenv("VAULTDRIVE_ADMIN_TOKEN"))
		if err != nil {
			return err
		}
		as = &http.Server{Addr: *adminAddr, Handler: h, ReadHeaderTimeout: 10 * time.Second}
		log.Info("serving the admin panel", "addr", *adminAddr)
		if adminAddrOnAllInterfaces(*adminAddr) {
			log.Warn("the admin panel listens on every interface over plain HTTP; bind it to 127.0.0.1 (or one private address) and reach it through an SSH tunnel (docs/admin.md)", "addr", *adminAddr)
		}
		go func() { errc <- as.ListenAndServe() }()
	}
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	log.Info("shutting down")
	sctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if ms != nil {
		ms.Close()
	}
	if as != nil {
		as.Close()
	}
	if err := hs.Shutdown(sctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// adminAddrOnAllInterfaces reports whether a listen address such as ":8081" or
// "0.0.0.0:8081" binds every interface rather than one address.
func adminAddrOnAllInterfaces(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsUnspecified()
}

// newLogger makes the server's logger in the given format.
func newLogger(format string) (*slog.Logger, error) {
	switch format {
	case "", "text":
		return slog.New(slog.NewTextHandler(os.Stderr, nil)), nil
	case "json":
		return slog.New(slog.NewJSONHandler(os.Stderr, nil)), nil
	}
	return nil, fmt.Errorf("unknown log format %q (want text or json)", format)
}

// healthcheck asks a running server for its ping route. It exists so that
// the container image, which has no shell or curl, can have a HEALTHCHECK.
func healthcheck(args []string) error {
	fs := flag.NewFlagSet("healthcheck", flag.ExitOnError)
	def := "http://" + envString("VAULTDRIVE_LISTEN", "127.0.0.1:8080")
	def = strings.Replace(def, "://0.0.0.0:", "://127.0.0.1:", 1)
	def = strings.Replace(def, "://:", "://127.0.0.1:", 1)
	url := fs.String("url", def, "base URL of the server to check")
	fs.Parse(args)
	cl := &http.Client{Timeout: 5 * time.Second}
	resp, err := cl.Get(strings.TrimRight(*url, "/") + "/tests/ping")
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("ping answered %s", resp.Status)
	}
	return nil
}

func userAdd(args []string) error {
	if err := loadConfig(configPath(args)); err != nil {
		return err
	}
	fs := flag.NewFlagSet("user add", flag.ExitOnError)
	fs.String("config", "", "KEY=VALUE config file (env VAULTDRIVE_CONFIG)")
	data := fs.String("data", envString("VAULTDRIVE_DATA", "./data"), "data directory (env VAULTDRIVE_DATA)")
	db := fs.String("db", envString("VAULTDRIVE_DB", ""), "metadata database: empty for SQLite in the data directory, or a postgres:// URL (env VAULTDRIVE_DB)")
	name := fs.String("name", "", "login name")
	email := fs.String("email", "", "email address")
	quota := fs.Int64("quota-gb", envInt("VAULTDRIVE_QUOTA_GB", 100), "storage quota in GiB (env VAULTDRIVE_QUOTA_GB)")
	fs.Parse(args)

	password := os.Getenv("VAULTDRIVE_PASSWORD")
	if password == "" {
		fmt.Fprint(os.Stderr, "Password: ")
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return fmt.Errorf("read password: %w", err)
		}
		password = strings.TrimRight(line, "\r\n")
	}
	st, err := openStore(*data, *db)
	if err != nil {
		return err
	}
	defer st.Close()
	id, err := account.Create(st, account.Params{Name: *name, Email: *email, Password: []byte(password), MaxSpace: *quota << 30})
	if err != nil {
		return err
	}
	fmt.Println("created user", id)
	return nil
}

// userDisable2FA removes every second factor of a user who lost theirs.
func userDisable2FA(args []string) error {
	fs := flag.NewFlagSet("user disable-2fa", flag.ExitOnError)
	data := fs.String("data", "./data", "data directory")
	db := fs.String("db", envString("VAULTDRIVE_DB", ""), "metadata database: empty for SQLite in the data directory, or a postgres:// URL (env VAULTDRIVE_DB)")
	name := fs.String("name", "", "login name")
	fs.Parse(args)
	if *name == "" {
		return fmt.Errorf("-name is required")
	}
	st, err := openStore(*data, *db)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := server.DisableTwoFactor(st, *name); err != nil {
		return err
	}
	fmt.Println("two-factor authentication disabled for", *name)
	return nil
}

// userTwoFactorGrace gives an organization member locked out by the
// organization's two-factor requirement a new grace period to set one up.
func userTwoFactorGrace(args []string) error {
	fs := flag.NewFlagSet("user 2fa-grace", flag.ExitOnError)
	data := fs.String("data", "./data", "data directory")
	db := fs.String("db", envString("VAULTDRIVE_DB", ""), "metadata database: empty for SQLite in the data directory, or a postgres:// URL (env VAULTDRIVE_DB)")
	name := fs.String("name", "", "login name")
	fs.Parse(args)
	if *name == "" {
		return fmt.Errorf("-name is required")
	}
	st, err := openStore(*data, *db)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := server.GrantTwoFactorGrace(st, *name); err != nil {
		return err
	}
	fmt.Println("new grace period to set up two-factor authentication for", *name)
	return nil
}

// userDelete removes one account and everything it owns.
func userDelete(args []string) error {
	if err := loadConfig(configPath(args)); err != nil {
		return err
	}
	fs := flag.NewFlagSet("user delete", flag.ExitOnError)
	fs.String("config", "", "KEY=VALUE config file (env VAULTDRIVE_CONFIG)")
	data := fs.String("data", envString("VAULTDRIVE_DATA", "./data"), "data directory (env VAULTDRIVE_DATA)")
	db := fs.String("db", envString("VAULTDRIVE_DB", ""), "metadata database: empty for SQLite in the data directory, or a postgres:// URL (env VAULTDRIVE_DB)")
	name := fs.String("name", "", "login name")
	fs.Parse(args)
	if *name == "" {
		return fmt.Errorf("-name is required")
	}
	st, err := openStore(*data, *db)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := server.DeleteUser(st, *name); err != nil {
		return err
	}
	fmt.Println("deleted user", *name, "(its blocks are removed by the next garbage collection)")
	return nil
}

// userPrune removes every account whose login name starts with a prefix and
// that is older than a duration: the cleanup for throwaway test accounts
// (for example ci-ios- from the iOS client test runs).
func userPrune(args []string) error {
	if err := loadConfig(configPath(args)); err != nil {
		return err
	}
	fs := flag.NewFlagSet("user prune", flag.ExitOnError)
	fs.String("config", "", "KEY=VALUE config file (env VAULTDRIVE_CONFIG)")
	data := fs.String("data", envString("VAULTDRIVE_DATA", "./data"), "data directory (env VAULTDRIVE_DATA)")
	db := fs.String("db", envString("VAULTDRIVE_DB", ""), "metadata database: empty for SQLite in the data directory, or a postgres:// URL (env VAULTDRIVE_DB)")
	prefix := fs.String("prefix", "", "delete accounts whose login name starts with this (required)")
	olderThan := fs.Duration("older-than", 24*time.Hour, "only accounts created at least this long ago")
	fs.Parse(args)
	st, err := openStore(*data, *db)
	if err != nil {
		return err
	}
	defer st.Close()
	deleted, err := server.PruneUsers(st, *prefix, *olderThan)
	for _, n := range deleted {
		fmt.Println("deleted user", n)
	}
	if err != nil {
		return err
	}
	fmt.Printf("%d accounts deleted\n", len(deleted))
	return nil
}

// keycloakFromEnv is our own single sign-on service, when it is set up:
// VAULTDRIVE_KEYCLOAK_URL and a service account of its master realm.
func keycloakFromEnv(m *mail.SMTP) *keycloak.Client {
	u := strings.TrimRight(envString("VAULTDRIVE_KEYCLOAK_URL", ""), "/")
	id, secret := envString("VAULTDRIVE_KEYCLOAK_CLIENT_ID", ""), envString("VAULTDRIVE_KEYCLOAK_CLIENT_SECRET", "")
	if u == "" || id == "" || secret == "" {
		return nil
	}
	return &keycloak.Client{URL: u, PublicURL: envString("VAULTDRIVE_KEYCLOAK_PUBLIC_URL", ""), ClientID: id, Secret: secret,
		LoginTheme: envString("VAULTDRIVE_KEYCLOAK_LOGIN_THEME", ""), SMTP: keycloakSMTP(m, envString("VAULTDRIVE_BRAND_NAME", "FSS"))}
}
