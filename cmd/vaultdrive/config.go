package main

import (
	"bufio"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/naifqarni/vaultdrive/internal/server"
)

// Settings come from, in order of precedence: command-line flags, environment
// variables, a config file, and the built-in defaults. The config file is a
// list of KEY=VALUE lines using the same names as the environment variables,
// so one file works for both a plain install and docker compose's env_file.

// configKeys are the names the config file may set. Anything else is an
// error, so that a typo does not silently fall back to a default. Every setting
// the server reads is here (TestEverySettingIsKnownAndDocumented), except
// VAULTDRIVE_CONFIG and VAULTDRIVE_PASSWORD, which a config file may not set.
var configKeys = map[string]bool{
	"VAULTDRIVE_AUDIT_SIGNING_KEY":                true,
	"VAULTDRIVE_AUDIT_TRUSTED_KEYS":               true,
	"VAULTDRIVE_SECRETS_KEY":                      true,
	"VAULTDRIVE_SECRETS_KEY_FILE":                 true,
	"VAULTDRIVE_AUDIT_ACCEPT_ROLLBACK":            true,
	"VAULTDRIVE_AUDIT_CHECKPOINT_INTERVAL":        true,
	"VAULTDRIVE_BACKUP_DIR":                       true,
	"VAULTDRIVE_BACKUP_INTERVAL":                  true,
	"VAULTDRIVE_BACKUP_KEEP":                      true,
	"VAULTDRIVE_BACKUP_KEEP_WEEKLY":               true,
	"VAULTDRIVE_EVENT_RETENTION":                  true,
	"VAULTDRIVE_OIDC_ALLOW_PRIVATE":               true,
	"VAULTDRIVE_SOURCE_URL":                       true,
	"VAULTDRIVE_CALENDAR_FETCH_PRIVATE":           true,
	"VAULTDRIVE_TWO_FACTOR_GRACE":                 true,
	"VAULTDRIVE_DATA":                             true,
	"VAULTDRIVE_LISTEN":                           true,
	"VAULTDRIVE_PUBLIC_URL":                       true,
	"VAULTDRIVE_ALLOW_SIGNUP":                     true,
	"VAULTDRIVE_SIGNUP_QUOTA_GB":                  true,
	"VAULTDRIVE_DOMAIN":                           true,
	"VAULTDRIVE_QUOTA_GB":                         true,
	"VAULTDRIVE_MAX_FOLDER_CHILDREN":              true,
	"VAULTDRIVE_MAX_FOLDER_DEPTH":                 true,
	"VAULTDRIVE_DRAFT_TTL":                        true,
	"VAULTDRIVE_GC_INTERVAL":                      true,
	"VAULTDRIVE_KT_EPOCH_INTERVAL":                true,
	"VAULTDRIVE_KT_DOMAIN":                        true,
	"VAULTDRIVE_KT_CLIENTS":                       true,
	"VAULTDRIVE_KT_CT_LOG_LIST_URL":               true,
	"VAULTDRIVE_KT_ACME_ISSUER":                   true,
	"VAULTDRIVE_KT_ACME_DIRECTORY":                true,
	"VAULTDRIVE_KT_ACME_EMAIL":                    true,
	"VAULTDRIVE_KT_ACME_EAB_KID":                  true,
	"VAULTDRIVE_KT_ACME_EAB_HMAC":                 true,
	"VAULTDRIVE_TRUSTED_PROXIES":                  true,
	"VAULTDRIVE_RATE_LIMIT":                       true,
	"VAULTDRIVE_SHARED_ADDRESSES":                 true,
	"VAULTDRIVE_SESSION_MAX_AGE":                  true,
	"VAULTDRIVE_ORG_SESSION_MAX_AGE":              true,
	"VAULTDRIVE_ORG_SESSION_IDLE_TIMEOUT":         true,
	"VAULTDRIVE_ORG_ADMIN_SESSION_MAX_AGE":        true,
	"VAULTDRIVE_ORG_ADMIN_SESSION_IDLE_TIMEOUT":   true,
	"VAULTDRIVE_MAX_LINKS":                        true,
	"VAULTDRIVE_SESSION_RECOVERY_DELAY":           true,
	"VAULTDRIVE_PLAN":                             true,
	"VAULTDRIVE_PLAN_MAX_MEMBERS":                 true,
	"VAULTDRIVE_ORG_QUOTA_GB":                     true,
	"VAULTDRIVE_SMTP_HOST":                        true,
	"VAULTDRIVE_SMTP_PORT":                        true,
	"VAULTDRIVE_SMTP_USERNAME":                    true,
	"VAULTDRIVE_SMTP_PASSWORD":                    true,
	"VAULTDRIVE_SMTP_FROM":                        true,
	"VAULTDRIVE_SMTP_REPLY_TO":                    true,
	"VAULTDRIVE_MAIL_LANGUAGE":                    true,
	"VAULTDRIVE_SMTP_SECURITY":                    true,
	"VAULTDRIVE_EMAIL_PASSWORD_RESET":             true,
	"VAULTDRIVE_SMS_PROVIDER":                     true,
	"VAULTDRIVE_SMS_TWILIO_ACCOUNT_SID":           true,
	"VAULTDRIVE_SMS_TWILIO_AUTH_TOKEN":            true,
	"VAULTDRIVE_SMS_TWILIO_FROM":                  true,
	"VAULTDRIVE_SMS_TWILIO_MESSAGING_SERVICE_SID": true,
	"VAULTDRIVE_SMS_WEBHOOK_URL":                  true,
	"VAULTDRIVE_SMS_WEBHOOK_SECRET":               true,
	"VAULTDRIVE_SMS_PASSWORD_RESET":               true,
	"VAULTDRIVE_SMS_MAX_PER_HOUR":                 true,
	"VAULTDRIVE_SMS_ALLOWED_COUNTRIES":            true,
	"VAULTDRIVE_BRAND_NAME":                       true,
	"VAULTDRIVE_ADMIN_ADDR":                       true,
	"VAULTDRIVE_ADMIN_TRUSTED_PROXIES":            true,
	"VAULTDRIVE_ADMIN_PASSWORD_ONLY":              true,
	"VAULTDRIVE_ADMIN_TOKEN":                      true,
	"VAULTDRIVE_DB":                               true,
	"VAULTDRIVE_BLOCKS":                           true,
	"VAULTDRIVE_S3_ACCESS_KEY_ID":                 true,
	"VAULTDRIVE_S3_SECRET_ACCESS_KEY":             true,
	"VAULTDRIVE_AUDIT_RETENTION":                  true,
	"VAULTDRIVE_ACTIVITY_RETENTION":               true,
	"VAULTDRIVE_TENANT_RATE_LIMIT":                true,
	"VAULTDRIVE_SESSION_RATE_LIMIT":               true,
	"VAULTDRIVE_MEMBER_ADDRESSES":                 true,
	"VAULTDRIVE_INVITED_USERS":                    true,
	"VAULTDRIVE_NEXTCLOUD_URL":                    true,
	"VAULTDRIVE_NEXTCLOUD_UPSTREAMS":              true,
	"VAULTDRIVE_NEXTCLOUD_ALLOW_PRIVATE":          true,
	"VAULTDRIVE_NEXTCLOUD_DEMO_LOGIN":             true,
	"VAULTDRIVE_NEXTCLOUD_DEMO_PASSWORD":          true,
	"VAULTDRIVE_LOG_FORMAT":                       true,
	"VAULTDRIVE_ACCESS_LOG":                       true,
	"VAULTDRIVE_METRICS_ADDR":                     true,
	"VAULTDRIVE_ALERT_EMAIL":                      true,
	"VAULTDRIVE_ALERT_TOKEN":                      true,
	"VAULTDRIVE_ADMIN_HOST":                       true, // used by the Caddyfile, ignored by the server
	"VAULTDRIVE_HOST":                             true, // used by the Caddyfile, ignored by the server
	"POSTGRES_PASSWORD":                           true, // used by the compose stack's postgres container, ignored by the server
	"VAULTDRIVE_APPS_DOMAIN":                      true, // used by web/Caddyfile, ignored by the server
	"VAULTDRIVE_DOCS_RTS_HOST":                    true, // used by the Caddyfile, ignored by the server
	"VAULTDRIVE_LANDING_HOSTS":                    true, // used by web/Caddyfile, ignored by the server
	"VAULTDRIVE_CONTACT_EMAIL":                    true, // used by web/Caddyfile (the landing page), ignored by the server
	"VAULTDRIVE_KEYCLOAK_URL":                     true,
	"VAULTDRIVE_KEYCLOAK_PUBLIC_URL":              true,
	"VAULTDRIVE_KEYCLOAK_CLIENT_ID":               true,
	"VAULTDRIVE_KEYCLOAK_CLIENT_SECRET":           true,
	"VAULTDRIVE_KEYCLOAK_LOGIN_THEME":             true,
	"VAULTDRIVE_CRYPTO_PROFILE":                   true,
	"VAULTDRIVE_CUSTOMER_DOMAIN":                  true,
	"VAULTDRIVE_BLOCKS_MIRROR":                    true,
	"VAULTDRIVE_BLOCKS_MIRROR_DEGRADED_WRITES":    true,
	"VAULTDRIVE_BLOCKS_MIRROR_SYNC":               true,
	"VAULTDRIVE_S3_MIRROR_ACCESS_KEY_ID":          true,
	"VAULTDRIVE_S3_MIRROR_SECRET_ACCESS_KEY":      true,
}

// configPath returns the config file named by -config in args, or by
// VAULTDRIVE_CONFIG. It looks at args before flag parsing so that the file
// can supply the flags' defaults.
func configPath(args []string) string {
	for i, a := range args {
		a = strings.TrimPrefix(a, "-")
		a = strings.TrimPrefix(a, "-")
		if v, ok := strings.CutPrefix(a, "config="); ok {
			return v
		}
		if a == "config" && i+1 < len(args) {
			return args[i+1]
		}
	}
	return os.Getenv("VAULTDRIVE_CONFIG")
}

// loadConfig reads a KEY=VALUE file and sets each variable that is not
// already set in the environment.
// retiredPrefixes name the settings of features that were taken out
// (chat, licensing). A config file that still sets them is accepted
// with a warning.
var retiredPrefixes = []string{"VAULTDRIVE_CHAT_", "VAULTDRIVE_LICENSE_"}

func retiredKey(key string) bool {
	for _, p := range retiredPrefixes {
		if strings.HasPrefix(key, p) {
			return true
		}
	}
	return false
}

func loadConfig(path string) error {
	if path == "" {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(strings.TrimPrefix(key, "export "))
		if !ok || key == "" {
			return fmt.Errorf("config %s:%d: expected KEY=VALUE", path, n)
		}
		if retiredKey(key) {
			// A setting of a feature this version no longer has: an old
			// config file still starts the server.
			fmt.Fprintf(os.Stderr, "config %s:%d: %s is no longer used, ignored\n", path, n, key)
			continue
		}
		if !configKeys[key] {
			return fmt.Errorf("config %s:%d: unknown setting %s", path, n, key)
		}
		val = strings.TrimSpace(val)
		if len(val) >= 2 && (val[0] == '"' || val[0] == '\'') && val[len(val)-1] == val[0] {
			val = val[1 : len(val)-1]
		}
		if _, set := os.LookupEnv(key); !set {
			os.Setenv(key, val)
		}
	}
	return sc.Err()
}

func envString(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}

func envBool(key string, def bool) bool {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %s=%q is not true or false\n", key, v)
			os.Exit(2)
		}
		return b
	}
	return def
}

func envInt(key string, def int64) int64 {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %s=%q is not a whole number\n", key, v)
			os.Exit(2)
		}
		return n
	}
	return def
}

func envDuration(key string, def time.Duration) time.Duration {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %s=%q is not a duration such as 10m or 24h\n", key, v)
			os.Exit(2)
		}
		return d
	}
	return def
}

// graceConfig turns the -two-factor-grace flag, where 0 means none, into
// server.Config.TwoFactorGrace, where 0 means the default.
func graceConfig(d time.Duration) time.Duration {
	if d <= 0 {
		return -1
	}
	return d
}

// maxSharedPeople bounds the people one shared address may stand for, so a
// typo cannot turn the per-address limits off.
const maxSharedPeople = 100000

// parseSharedAddresses reads ADDRESS=PEOPLE and NETWORK=PEOPLE entries,
// separated by commas: addresses that many people share, such as an
// office's NAT (server.Config.SharedAddresses).
func parseSharedAddresses(v string) ([]server.SharedAddress, error) {
	var out []server.SharedAddress
	for _, f := range strings.Split(v, ",") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		where, people, ok := strings.Cut(f, "=")
		n, err := strconv.Atoi(strings.TrimSpace(people))
		if !ok || err != nil || n < 1 || n > maxSharedPeople {
			return nil, fmt.Errorf("shared addresses: %q is not ADDRESS=PEOPLE, with 1 to %d people", f, maxSharedPeople)
		}
		where = strings.TrimSpace(where)
		p, err := netip.ParsePrefix(where)
		if err != nil {
			a, err2 := netip.ParseAddr(where)
			if err2 != nil {
				return nil, fmt.Errorf("shared addresses: %q is not an address or network", where)
			}
			p = netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen())
		}
		if p.Addr().Is4In6() {
			// ::ffff:a.b.c.d/N would never match: client addresses are
			// unmapped to IPv4 before they are compared.
			if p.Bits() < 96 {
				return nil, fmt.Errorf("shared addresses: %q mixes IPv4 and IPv6 addresses", where)
			}
			p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
		}
		out = append(out, server.SharedAddress{Prefix: p.Masked(), People: n})
	}
	return out, nil
}

// parseUpstreams reads -nextcloud-upstreams: "host=URL,host=URL".
func parseUpstreams(v string) (map[string]string, error) {
	out := map[string]string{}
	for _, pair := range strings.Split(v, ",") {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			continue
		}
		host, target, ok := strings.Cut(pair, "=")
		host = strings.ToLower(strings.TrimSpace(host))
		u, err := url.Parse(strings.TrimSpace(target))
		if !ok || host == "" || strings.ContainsAny(host, "/:") || err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
			u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Trim(u.Path, "/") != "" {
			return nil, fmt.Errorf("-nextcloud-upstreams: want host=http://address, not %q", pair)
		}
		out[host] = strings.TrimRight(u.String(), "/")
	}
	return out, nil
}

// parseProxies reads a comma-separated list of networks, addresses and host
// names of trusted proxies. "default" (or nothing) keeps the built-in list,
// loopback only; "none" trusts no proxy; "private" stands for the private
// and unique local networks. A host name, such as a proxy container's
// ("caddy"), is resolved by the server and again whenever it may have
// changed. A list replaces the default: name loopback too if a proxy runs
// on the same machine.
func parseProxies(v string) ([]netip.Prefix, []string, error) {
	switch strings.TrimSpace(v) {
	case "", "default":
		return nil, nil, nil
	case "none":
		return []netip.Prefix{}, nil, nil
	}
	out := []netip.Prefix{}
	var hosts []string
	for _, f := range strings.Split(v, ",") {
		f = strings.TrimSpace(f)
		switch f {
		case "":
			continue
		case "private":
			out = append(out, server.PrivateNetworks...)
			continue
		case "loopback":
			out = append(out, server.DefaultTrustedProxies...)
			continue
		}
		if p, err := netip.ParsePrefix(f); err == nil {
			out = append(out, p.Masked())
			continue
		}
		if a, err := netip.ParseAddr(f); err == nil {
			out = append(out, netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()))
			continue
		}
		if !proxyHostName(f) {
			return nil, nil, fmt.Errorf("trusted proxies: %q is not an address, network or host name", f)
		}
		hosts = append(hosts, strings.ToLower(f))
	}
	return out, hosts, nil
}

// proxyHostName reports whether f is a DNS host name: labels of letters,
// digits and hyphens, one letter at least.
func proxyHostName(f string) bool {
	if len(f) > 253 || strings.IndexFunc(f, func(r rune) bool { return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' }) < 0 {
		return false
	}
	for _, l := range strings.Split(strings.TrimSuffix(f, "."), ".") {
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return false
		}
		for _, r := range l {
			if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '-' {
				return false
			}
		}
	}
	return true
}
