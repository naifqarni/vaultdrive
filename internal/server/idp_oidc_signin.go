package server

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Sign-in through an organization's identity provider, over OpenID Connect
// (docs/inventory/sso.md, section 1). The web client needs no change for
// it: it sees a challenge token, a tab that goes to the provider and comes
// back, and a response token it trades for a session.
//
//  1. POST /auth/v4/info with an address on a provider's domain answers
//     {SSOChallengeToken}.
//  2. The client opens GET /auth/sso/{challenge}. The server sends the
//     browser to the provider.
//  3. The provider sends it back to GET /auth/sso/callback. The server
//     checks the provider's answer, finds or creates the account, and sends
//     the browser to the Account app's /sso/login with a response token.
//  4. POST /core/v4/auth with {SSOResponseToken} starts the session.
//
// After that the client unlocks the keys with its device (auth_devices.go).

const (
	ssoLoginTTL = 10 * time.Minute

	codeSSONotAvailable = 8100 // no provider for this address
)

type ssoProvider struct {
	orgID, domain    string
	issuer, clientID string
	// sealedSecret is the client secret as stored, sealed with the
	// secrets key (store.SealSSOClientSecret); ssoCallback opens it for
	// the token request only.
	sealedSecret string
	enabled      bool
	// required: accounts on the domain that have a password are moved to
	// the provider too (ssoConverts).
	required bool
	// orgSet: the issuer was set by the organization's administrator, not
	// the operator, so the server reaches it at public addresses only.
	orgSet bool
	// byRealm: the provider is matched by the organization's web address,
	// not by an email domain (match_by 'realm'); domain is then empty, and
	// verified addresses on realmDomains sign in (ssoAddressAllowed).
	byRealm      bool
	realmDomains []string
}

const ssoProviderColumns = `org_id, domain, issuer, client_id, client_secret, enabled, required, org_set, match_by, realm_domains`

const (
	ssoMatchDomain = "domain"
	ssoMatchRealm  = "realm"
)

// realmMatchDomain is what the domain column holds for a provider matched
// by realm: unique per organization, and never an email domain (a '#' is
// refused in any domain we are given), so no address's domain finds it.
func realmMatchDomain(orgID string) string { return "#realm:" + orgID }

func scanSSOProvider(row interface{ Scan(...any) error }) (ssoProvider, error) {
	var p ssoProvider
	var match, domains string
	err := row.Scan(&p.orgID, &p.domain, &p.issuer, &p.clientID, &p.sealedSecret, &p.enabled, &p.required, &p.orgSet, &match, &domains)
	if match == ssoMatchRealm {
		p.byRealm, p.domain, p.realmDomains = true, "", strings.Fields(domains)
	}
	return p, err
}

// onProviderDomain reports whether an address is on one of the email
// domains the provider signs in.
func onProviderDomain(p ssoProvider, email string) bool {
	_, domain, ok := cutLastAt(email)
	if !ok {
		return false
	}
	if p.byRealm {
		for _, d := range p.realmDomains {
			if strings.EqualFold(domain, d) {
				return true
			}
		}
		return false
	}
	return strings.EqualFold(domain, p.domain)
}

// ssoAddressAllowed reports whether a provider may vouch for an address
// that is new here. A provider matched by email domain vouches for its
// domain alone. One matched by realm vouches for the domains the operator
// listed for it, except a domain that another organization claims (by its
// provider's domain or its custom domain, or a domain above it:
// domainClaimedByOther): that organization, not this realm, speaks for
// those addresses.
func ssoAddressAllowed(q querier, p ssoProvider, email string) (bool, error) {
	_, domain, ok := cutLastAt(email)
	if !ok || !onProviderDomain(p, email) {
		return false, nil
	}
	if !p.byRealm {
		return true, nil
	}
	claimed, err := domainClaimedByOther(q, domain, p.orgID)
	return !claimed && err == nil, err
}

// parseRealmDomains reads the email domains of a provider matched by
// realm: one to twenty, space or comma separated. ok is false for a bad list.
func parseRealmDomains(list string) (domains []string, ok bool) {
	seen := map[string]bool{}
	for _, d := range strings.FieldsFunc(strings.ToLower(list), func(r rune) bool { return r == ' ' || r == ',' || r == '\n' || r == '\t' }) {
		if !validEmailDomain(d) {
			return nil, false
		}
		if !seen[d] {
			seen[d] = true
			domains = append(domains, d)
		}
	}
	return domains, len(domains) > 0 && len(domains) <= 20
}

func validRealmDomains(list string) bool { _, ok := parseRealmDomains(list); return ok }

// realmDomainsFree refuses email domains for a provider matched by realm
// that another organization claims (domainClaimedByOther).
func realmDomainsFree(q querier, orgID string, domains []string) error {
	for _, d := range domains {
		claimed, err := domainClaimedByOther(q, d, orgID)
		if err != nil {
			return err
		}
		if claimed {
			return adminErr(http.StatusConflict, "Another organization signs in addresses on "+d)
		}
	}
	return nil
}

// domainListedByRealm reports whether another organization's provider
// matched by realm lists an email domain: an organization taking that
// domain by domain would cut off that organization's new members.
func domainListedByRealm(q querier, orgID, domain string) (bool, error) {
	var n int
	err := q.QueryRow(`SELECT COUNT(*) FROM sso_providers WHERE org_id<>? AND match_by='realm' AND (' ' || realm_domains || ' ') COLLATE "C" ILIKE ?`,
		orgID, "% "+domain+" %").Scan(&n)
	return n > 0, err
}

// validEmailDomain checks a domain the operator gives for sign-in.
func validEmailDomain(domain string) bool {
	return len(domain) <= 253 && emailDomainRe.MatchString(domain)
}

// emailDomainRe: lower-case ASCII labels (internationalized domains in
// their xn-- form), at least two.
var emailDomainRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)

// ssoProviderFor finds the enabled provider for an email address's domain.
func ssoProviderFor(q querier, email string) (ssoProvider, bool, error) {
	_, domain, ok := cutLastAt(strings.TrimSpace(email))
	if !ok {
		return ssoProvider{}, false, nil
	}
	p, err := scanSSOProvider(q.QueryRow(`SELECT `+ssoProviderColumns+` FROM sso_providers WHERE domain=? AND enabled=1 AND match_by='domain'`, strings.ToLower(domain)))
	if errors.Is(err, sql.ErrNoRows) {
		return p, false, nil
	}
	return p, err == nil, err
}

// ssoConverts reports whether an account that signs in with a password is
// moved to the provider: the organization requires single sign-on, the
// account is one of its members with an address on the provider's domain,
// and it is not the organization's owner, who keeps a password so that a
// broken provider cannot lock the organization out.
func ssoConverts(q querier, p ssoProvider, userID, email string) (bool, error) {
	// A provider matched by realm moves no password account: its domains
	// may be shared ones, whose addresses the realm cannot prove.
	if !p.required || p.byRealm || !onProviderDomain(p, email) {
		return false, nil
	}
	var member int
	err := q.QueryRow(`SELECT COUNT(*) FROM org_members WHERE org_id=? AND user_id=? AND state=1 AND owner=0`, p.orgID, userID).Scan(&member)
	return member > 0, err
}

// oidcContext is ctx for the requests to p's provider: limited to public
// addresses when the organization's administrator set it, unless the
// operator allows private ones (Config.OIDCAllowPrivate).
func (s *Server) oidcContext(ctx context.Context, p ssoProvider) context.Context {
	if p.orgSet && !s.cfg.OIDCAllowPrivate {
		return oidcPublicOnly(ctx)
	}
	return ctx
}

// passwordRefusedBySSO reports whether an account's password no longer
// signs it in because its organization requires single sign-on. The web
// client is sent to the provider before it gets here; this is for a client
// that asks for a password sign-in anyway.
func (s *Server) passwordRefusedBySSO(q querier, userID string) (bool, error) {
	p, err := scanSSOProvider(q.QueryRow(`SELECT `+ssoProviderColumns+` FROM sso_providers
		WHERE enabled=1 AND required=1 AND org_id IN (SELECT org_id FROM org_members WHERE user_id=? AND state=1 AND owner=0)`, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if sso, err := isSSO(q, userID); err != nil || sso || p.byRealm {
		return false, err // nothing to refuse: it has no password, or the provider moves none (ssoConverts)
	}
	rows, err := q.Query(`SELECT email FROM addresses WHERE user_id=?`, userID)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var email string
		if err := rows.Scan(&email); err != nil {
			return false, err
		}
		if onProviderDomain(p, email) {
			return true, nil
		}
	}
	return false, rows.Err()
}

func (s *Server) ssoRoutes() {
	s.anonRawRoute("GET /auth/sso/callback", s.ssoCallback)
	s.anonRawRoute("GET /auth/sso/{token}", s.ssoStart)
	s.anonRawRoute("GET /auth/sso/org", s.ssoOrgStart)
	s.rawRoute("POST /auth/sso/backchannel-logout", s.limitBackchannel(s.ssoBackchannelLogout))
}

// anonRawRoute is rawRoute for a route anyone may open: each request is
// charged to its client address, as the API's routes without a session are
// (allowAnon), so the routes that look up providers and challenges, and
// reach identity providers, cannot be called without limit.
//
// The sign-in page's question whether to show its "Sign in with single
// sign-on" button (GET /auth/sso/org?check=1) is not charged: it reads the
// verified hosts the server keeps in memory and, on an organization's own
// host, one indexed row, and never reaches a provider. Charged, an address
// over its allowance (a busy office behind one address, or someone using up
// that address's allowance on purpose) would lose the button, and members of
// an organization that requires single sign-on would see only a password
// form that refuses them.
func (s *Server) anonRawRoute(pattern string, h func(c *ctx)) {
	s.rawRoute(pattern, func(c *ctx) {
		if pattern == "GET /auth/sso/org" && c.r.URL.Query().Get("check") == "1" {
			h(c)
			return
		}
		if err := s.allowAnon(c.r); err != nil {
			s.writeErr(c.w, c.r, err)
			return
		}
		h(c)
	})
}

// backchannelRate is how many back-channel logouts one address may send per
// minute. Identity providers send one per session they end, all from their
// own address, and a refused logout leaves a session open, so it is well
// above the browser routes' allowance.
const backchannelRate = 1200

// limitBackchannel limits back-channel logouts per client address. A
// refusal is 429 with Retry-After, which a provider can act on.
func (s *Server) limitBackchannel(h func(c *ctx)) func(c *ctx) {
	l := newLimiter(backchannelRate)
	return func(c *ctx) {
		if ok, wait := l.take(s.clientIP(c.r), time.Now()); !ok {
			s.m.rateLimited.With("backchannel").Inc()
			c.w.Header().Set("Content-Type", "application/json")
			c.w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
			c.w.WriteHeader(http.StatusTooManyRequests)
			json.NewEncoder(c.w).Encode(J{"error": "temporarily_unavailable", "error_description": "too many requests"})
			return
		}
		h(c)
	}
}

// rawRoute registers a route a browser navigates to: no JSON, no session.
func (s *Server) rawRoute(pattern string, h func(c *ctx)) {
	s.routes = append(s.routes, pattern)
	s.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		if s.OnSuccess == nil {
			h(&ctx{s: s, w: w, r: r})
			return
		}
		sw := &statusWriter{ResponseWriter: w}
		h(&ctx{s: s, w: sw, r: r})
		if sw.status < 400 {
			s.OnSuccess(pattern)
		}
	})
}

// ssoInfo answers POST /auth/v4/info for an address that signs in through
// a provider. It returns nil, nil for one that signs in with a password.
func (s *Server) ssoInfo(c *ctx, username, intent string) (J, error) {
	email := strings.ToLower(strings.TrimSpace(username))
	none := func() (J, error) {
		if intent == "SSO" {
			return nil, errf(http.StatusUnprocessableEntity, codeSSONotAvailable, "Single sign-on is not set up for this email address. Sign in with your password instead")
		}
		return nil, nil
	}
	p, ok, err := s.ssoProviderOnHost(c, email)
	if err != nil {
		return nil, err
	}
	if !ok {
		return none()
	}
	// An account that already signs in with a password keeps doing so: the
	// organization's own administrator must not be locked out by turning
	// the provider on. That changes for members when the organization
	// requires single sign-on.
	var userID string
	var sso bool
	err = c.db().QueryRowContext(c.Context(), `SELECT id, sso FROM users WHERE name=?1
		UNION ALL SELECT u.id, u.sso FROM addresses a JOIN users u ON u.id=a.user_id WHERE a.email=?1 LIMIT 1`, email).Scan(&userID, &sso)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err == nil && !sso {
		converts, err := ssoConverts(c.db(), p, userID, email)
		if err != nil {
			return nil, err
		}
		if !converts {
			return none()
		}
	}
	guest := ""
	if s.authenticateGuest(c) {
		guest = c.uid
	}
	token := newToken()
	if _, err := c.db().ExecContext(c.Context(), `INSERT INTO sso_logins(challenge_hash,org_id,email,guest_uid,expires) VALUES(?,?,?,?,?)`,
		hashToken(token), p.orgID, email, guest, s.now().Add(ssoLoginTTL).Unix()); err != nil {
		return nil, err
	}
	return J{"SSOChallengeToken": token}, nil
}

// requestOrigin is the origin the browser used to reach this request: the
// provider has to send it back to the same one, and so does the last
// redirect, because the tab that opened this one only listens to its own
// origin.
func (c *ctx) requestOrigin() string {
	scheme := "http"
	if c.r.TLS != nil || strings.HasPrefix(c.s.cfg.PublicURL, "https://") {
		scheme = "https"
	}
	if p := c.r.Header.Get("X-Forwarded-Proto"); p == "https" || p == "http" {
		scheme = p
	}
	// The Host header is the client's to choose. Use it only when it names
	// one of this server's own hosts or a verified organization domain;
	// otherwise the provider's redirect, and the response token after it,
	// could be sent to a host the client picked.
	host := hostName(c.r.Host)
	if c.s.cfg.PublicURL != "" && !c.s.isOwnHost(host) {
		if _, _, ok := c.s.hostOrgBase(c.r); !ok {
			return strings.TrimRight(c.s.cfg.PublicURL, "/")
		}
	}
	// Without a public URL, the same rule as serverBaseURL.
	if c.s.cfg.PublicURL == "" && !c.s.requestHostAllowed(c.r) {
		return scheme + "://" + c.s.fallbackHost(c.r)
	}
	return scheme + "://" + c.s.linkHost(c.r)
}

// ssoBrowserCookie holds a random value that ties a sign-in to the browser
// that started it (sso_logins.browser_hash). It is sent back with the
// provider's redirect to the callback, a top-level navigation (SameSite
// Lax), and with the Account app's POST /core/v4/auth on the same origin.
const ssoBrowserCookie = "sso-browser"

// ssoBrowser is this browser's value, set in its cookie if it has none
// yet. A browser keeps one value, so that sign-ins in two tabs do not undo
// each other.
func (c *ctx) ssoBrowser() string {
	if ck, err := c.r.Cookie(ssoBrowserCookie); err == nil && len(ck.Value) == 43 {
		if _, err := base64.RawURLEncoding.DecodeString(ck.Value); err == nil {
			return ck.Value
		}
	}
	v := newToken()
	http.SetCookie(c.w, &http.Cookie{Name: ssoBrowserCookie, Value: v, Path: "/api/", HttpOnly: true, Secure: c.secure(),
		SameSite: http.SameSiteLaxMode})
	return v
}

// fromSSOBrowser reports whether the request comes from the browser whose
// cookie value hashes to want.
func (c *ctx) fromSSOBrowser(want string) bool {
	ck, err := c.r.Cookie(ssoBrowserCookie)
	if err != nil || ck.Value == "" || want == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(hashToken(ck.Value)), []byte(want)) == 1
}

func ssoRedirectURI(origin string) string { return origin + "/api/auth/sso/callback" }

// ssoFail shows the person in the provider tab what went wrong. The tab was
// opened by the sign-in page, which is still there behind it.
func (s *Server) ssoFail(c *ctx, status int, msg string) {
	c.w.Header().Set("Content-Type", "text/html; charset=utf-8")
	c.w.Header().Set("Cache-Control", "no-store")
	c.w.WriteHeader(status)
	esc := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace
	page := `<!DOCTYPE html><meta charset="utf-8"><title>Sign-in failed</title>` +
		`<body style="font-family:system-ui,sans-serif;max-width:32rem;margin:4rem auto;padding:0 1rem">` +
		`<h1 style="font-size:1.25rem">Sign-in failed</h1><p>` + esc(msg) + `</p><p>Close this tab and try again.</p>`
	if u := c.orgSignInURL(); u != "" {
		page += `<p><a href="` + esc(u) + `">Back to sign-in</a></p>`
	}
	c.w.Write([]byte(page))
}

// orgSignInURL is the sign-in page of the organization whose own address
// this request came to, "" elsewhere. A sign-in started from that page's
// "Sign in with single sign-on" button (ssoOrgStart) runs in the page's own
// tab, so a failure has no page behind it to go back to. Every visitor gets
// the same link, so it says nothing about any account, and it stays on the
// organization's own address.
func (c *ctx) orgSignInURL() string {
	base, ok := c.orgBaseURL()
	if !ok {
		return ""
	}
	return appURLFrom(base, "account") + "/login"
}

// ssoOrgStart serves GET /api/auth/sso/org on an organization's own host:
// its sign-in page sends the browser here, which goes straight on to the
// organization's provider, in the same tab, without asking for an address
// first. The answer comes back to the Account app as a redirect sign-in.
func (s *Server) ssoOrgStart(c *ctx) {
	org, ok := s.hostOrg(c.r)
	var n, required int
	if ok {
		if err := c.db().QueryRowContext(c.Context(), `SELECT COUNT(*), COALESCE(MAX(required),0) FROM sso_providers WHERE org_id=? AND enabled=1`, org).Scan(&n, &required); err != nil {
			s.writeErr(c.w, c.r, err)
			return
		}
	}
	// ?check=1: does this address have one, and does the organization
	// require it? The sign-in page asks, to show its "Sign in with single
	// sign-on" button (web/scripts/org-signin.mjs). Both are the
	// organization's, the same for every visitor: nothing about an account.
	if c.r.URL.Query().Get("check") == "1" {
		c.w.Header().Set("Content-Type", "application/json")
		c.w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(c.w).Encode(J{"SSO": n > 0, "Required": n > 0 && required != 0})
		return
	}
	if n == 0 {
		s.ssoFail(c, http.StatusNotFound, "This organization has no company sign-in.")
		return
	}
	token := newToken()
	// No address: the provider names the person. The marker tells the
	// callback to hand the answer back in this tab.
	if _, err := c.db().ExecContext(c.Context(), `INSERT INTO sso_logins(challenge_hash,org_id,email,guest_uid,expires) VALUES(?,?,'',?,?)`,
		hashToken(token), org, ssoRedirectFlow, s.now().Add(ssoLoginTTL).Unix()); err != nil {
		s.writeErr(c.w, c.r, err)
		return
	}
	s.ssoStartToken(c, token)
}

// ssoRedirectFlow marks, in sso_logins.guest_uid, a sign-in that started
// with ssoOrgStart: there is no tab waiting for the answer.
const ssoRedirectFlow = "redirect"

// ssoStart sends the browser to the provider.
func (s *Server) ssoStart(c *ctx) {
	s.ssoStartToken(c, c.r.PathValue("token"))
}

func (s *Server) ssoStartToken(c *ctx, challenge string) {
	hash := hashToken(challenge)
	var orgID, email string
	var expires int64
	var started sql.NullString
	err := c.db().QueryRowContext(c.Context(), `SELECT org_id, email, expires, state_hash FROM sso_logins WHERE challenge_hash=?`, hash).
		Scan(&orgID, &email, &expires, &started)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (expires < s.now().Unix() || started.Valid)) {
		s.ssoFail(c, http.StatusBadRequest, "This sign-in link has expired or was already used.")
		return
	}
	if err != nil {
		s.writeErr(c.w, c.r, err)
		return
	}
	p, err := scanSSOProvider(c.db().QueryRowContext(c.Context(), `SELECT `+ssoProviderColumns+` FROM sso_providers WHERE org_id=? AND enabled=1`, orgID))
	if errors.Is(err, sql.ErrNoRows) {
		s.ssoFail(c, http.StatusBadRequest, "Single sign-on was turned off for this organization.")
		return
	}
	if err != nil {
		s.writeErr(c.w, c.r, err)
		return
	}
	meta, err := s.oidc.discover(s.oidcContext(c.Context(), p), p.issuer)
	if err != nil {
		s.log.Error("single sign-on: provider unreachable", "org", orgID, "err", err)
		s.ssoFail(c, http.StatusBadGateway, "The organization's identity provider could not be reached. Try again in a moment, or tell your administrator.")
		return
	}
	state, nonce, verifier, origin := newToken(), newToken(), newToken(), c.requestOrigin()
	browser := c.ssoBrowser()
	res, err := c.db().ExecContext(c.Context(), `UPDATE sso_logins SET state_hash=?, nonce=?, verifier=?, origin=?, browser_hash=? WHERE challenge_hash=? AND state_hash IS NULL`,
		hashToken(state), nonce, verifier, origin, hashToken(browser), hash)
	if err != nil {
		s.writeErr(c.w, c.r, err)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		s.ssoFail(c, http.StatusBadRequest, "This sign-in link has expired or was already used.")
		return
	}
	u, _ := url.Parse(meta.AuthorizationEndpoint)
	q := u.Query()
	for k, v := range map[string]string{
		"response_type": "code", "client_id": p.clientID, "redirect_uri": ssoRedirectURI(origin), "scope": "openid email profile",
		"state": state, "nonce": nonce, "code_challenge": pkceChallenge(verifier), "code_challenge_method": "S256", "login_hint": email,
	} {
		if v != "" {
			q.Set(k, v)
		}
	}
	u.RawQuery = q.Encode()
	c.w.Header().Set("Cache-Control", "no-store")
	http.Redirect(c.w, c.r, u.String(), http.StatusFound)
}

// ssoCallback takes the provider's answer, and hands the browser back to
// the Account app with a response token.
func (s *Server) ssoCallback(c *ctx) {
	q := c.r.URL.Query()
	state := q.Get("state")
	if state == "" {
		s.ssoFail(c, http.StatusBadRequest, "The identity provider's answer is incomplete.")
		return
	}
	stateHash := hashToken(state)
	var orgID, nonce, verifier, origin, guest, browserHash string
	var expires int64
	var done sql.NullString
	err := c.db().QueryRowContext(c.Context(), `SELECT org_id, nonce, verifier, origin, guest_uid, expires, response_hash, browser_hash FROM sso_logins WHERE state_hash=?`, stateHash).
		Scan(&orgID, &nonce, &verifier, &origin, &guest, &expires, &done, &browserHash)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (expires < s.now().Unix() || done.Valid)) {
		s.ssoFail(c, http.StatusBadRequest, "This sign-in has expired or was already used.")
		return
	}
	if err != nil {
		s.writeErr(c.w, c.r, err)
		return
	}
	// The answer is taken only in the browser that went to the provider: a
	// link to this callback with someone else's code and state must not
	// sign this browser in to their account.
	if !c.fromSSOBrowser(browserHash) {
		s.m.signIns.With("sso_rejected").Inc()
		s.ssoFail(c, http.StatusBadRequest, "This sign-in was started in another browser. Start it again here.")
		return
	}
	if e := q.Get("error"); e != "" {
		c.db().ExecContext(c.Context(), `DELETE FROM sso_logins WHERE state_hash=?`, stateHash)
		s.ssoFail(c, http.StatusForbidden, "The identity provider did not sign you in ("+e+").")
		return
	}
	p, err := scanSSOProvider(c.db().QueryRowContext(c.Context(), `SELECT `+ssoProviderColumns+` FROM sso_providers WHERE org_id=? AND enabled=1`, orgID))
	if errors.Is(err, sql.ErrNoRows) {
		s.ssoFail(c, http.StatusBadRequest, "Single sign-on was turned off for this organization.")
		return
	}
	if err != nil {
		s.writeErr(c.w, c.r, err)
		return
	}
	clientSecret, err := s.st.OpenString(store.SealSSOClientSecret, p.orgID, p.sealedSecret)
	if err != nil {
		s.writeErr(c.w, c.r, err)
		return
	}
	claims, err := s.oidc.exchange(s.oidcContext(c.Context(), p), p, clientSecret, q.Get("code"), verifier, ssoRedirectURI(origin), nonce, s.now())
	if err != nil {
		s.log.Error("single sign-on: provider answer rejected", "org", orgID, "err", err)
		s.m.signIns.With("sso_rejected").Inc()
		s.ssoFail(c, http.StatusForbidden, "The identity provider's answer could not be verified. Tell your administrator.")
		return
	}
	email := strings.ToLower(strings.TrimSpace(claims.Email))
	allowed, err := ssoAddressAllowed(s.st.DB, p, email)
	if err != nil {
		s.writeErr(c.w, c.r, err)
		return
	}
	if !allowed || !claims.emailVerified() {
		s.m.signIns.With("sso_rejected").Inc()
		msg := "The identity provider did not confirm an email address on " + p.domain + " for you. Tell your administrator."
		if p.byRealm {
			msg = "The identity provider did not confirm an email address this organization may sign in. Tell your administrator."
		}
		s.ssoFail(c, http.StatusForbidden, msg)
		return
	}
	token := newToken()
	var userID string
	// The sign-in happens in the organization that set up the provider.
	err = s.st.TxContext(store.WithScope(c.Context(), store.TenantScope(p.orgID)), func(tx *sql.Tx) error {
		var err error
		if userID, err = s.ssoUser(tx, p, email, claims.Name); err != nil {
			return err
		}
		// For back-channel logout, which names the person by subject only.
		if err := recordSSOSubject(tx, p.orgID, claims.Subject, userID); err != nil {
			return err
		}
		res, err := tx.Exec(`UPDATE sso_logins SET response_hash=?, user_id=?, expires=? WHERE state_hash=? AND response_hash IS NULL`,
			hashToken(token), userID, s.now().Add(ssoLoginTTL).Unix(), stateHash)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errf(http.StatusBadRequest, codeNotAllowed, "This sign-in has expired or was already used.")
		}
		return nil
	})
	if err != nil {
		var ae *apiError
		if errors.As(err, &ae) {
			s.m.signIns.With("sso_rejected").Inc()
			s.ssoFail(c, ae.Status, ae.Message)
			return
		}
		s.writeErr(c.w, c.r, err)
		return
	}
	// The client only treats the answer as its own when it carries a UID.
	// It is the browser's session from before the sign-in when there was
	// one; the session itself starts with the response token.
	c.w.Header().Set("Cache-Control", "no-store")
	c.w.Header().Set("Referrer-Policy", "no-referrer")
	if guest == ssoRedirectFlow {
		// Started from the organization's sign-in page in this tab: the
		// Account app signs in here (ExternalSSOConsumer, flow=redirect).
		http.Redirect(c.w, c.r, origin+"/sso/login?flow=redirect#token="+url.QueryEscape(token), http.StatusFound)
		return
	}
	if guest == "" {
		guest = newToken()
	}
	http.Redirect(c.w, c.r, origin+"/sso/login#token="+url.QueryEscape(token)+"&uid="+url.QueryEscape(guest), http.StatusFound)
}

// ssoUser finds the account the provider vouched for, or creates it in the
// provider's organization the first time they sign in.
func (s *Server) ssoUser(tx *sql.Tx, p ssoProvider, email, name string) (string, error) {
	// Its accounts are suspended already; this keeps the provider from
	// making a new one, or moving a password account to it, meanwhile.
	if off, err := orgSuspended(tx, p.orgID); err != nil || off {
		if err == nil {
			err = errOrgSuspended
		}
		return "", err
	}
	var userID string
	var sso bool
	err := tx.QueryRow(`SELECT u.id, u.sso FROM users u WHERE u.id IN (SELECT user_id FROM addresses WHERE email=?)`, email).Scan(&userID, &sso)
	if err == nil {
		var state int
		err := tx.QueryRow(`SELECT state FROM org_members WHERE org_id=? AND user_id=?`, p.orgID, userID).Scan(&state)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
		if err == nil && state == memberStateDisabled {
			return "", errf(http.StatusForbidden, codeAccountSuspended, errMemberDisabled.Message+".")
		}
		if err != nil || state != memberStateEnabled {
			return "", errf(http.StatusForbidden, codeNotAllowed, "This account signs in with its password, not through the identity provider.")
		}
		if !sso {
			converts, err := ssoConverts(tx, p, userID, email)
			if err != nil {
				return "", err
			}
			if !converts {
				return "", errf(http.StatusForbidden, codeNotAllowed, "This account signs in with its password, not through the identity provider.")
			}
			if err := s.convertToSSO(tx, p.orgID, userID); err != nil {
				return "", err
			}
		}
		return userID, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	// New here. Everything below is read under the organization's lock,
	// which SCIM changes and tier changes take too: a deactivation or a
	// tier change that commits meanwhile is seen.
	if err := store.Lock(tx, "org:"+p.orgID); err != nil {
		return "", err
	}
	if off, err := orgSuspended(tx, p.orgID); err != nil || off {
		if err == nil {
			err = errOrgSuspended
		}
		return "", err
	}
	// With provisioning on, the provider decides who gets an account
	// (idp_scim.go), and names them.
	if provisioned, err := scimAllowsNewMember(tx, p.orgID, email); err != nil {
		return "", err
	} else if provisioned != "" {
		name = provisioned
	}
	// The storage tier the provider chose, or the default (org_storage_tiers.go).
	maxSpace := s.cfg.SignupQuota
	tier, onTier, err := tierForNewMember(tx, p.orgID, email)
	if err != nil {
		return "", err
	}
	if onTier {
		maxSpace = tier.maxSpace
	}
	if err := s.checkOrgCapacity(tx, p.orgID, maxSpace, ""); err != nil {
		var ae *apiError
		if errors.As(err, &ae) {
			return "", errf(http.StatusForbidden, codeNotAllowed, "The organization has no room for another member. Tell your administrator.")
		}
		return "", err
	}
	userID, memberID, err := s.provisionSSOMember(tx, p.orgID, email, name, maxSpace, "")
	if err != nil || !onTier {
		return userID, err
	}
	if _, err := tx.Exec(`UPDATE org_members SET storage_tier=? WHERE id=?`, tier.key, memberID); err != nil {
		return "", err
	}
	return userID, appendAuditTx(tx, auditRecord{tenant: p.orgID, user: userID, action: "storage.tier_applied",
		target: "member=" + memberID + ",tier=" + tier.key + ",max_space=" + strconv.FormatInt(maxSpace, 10) + ",previous=0"})
}

// provisionSSOMember makes the account of a person who signs in through the
// organization's provider. Their keys are made in their browser at their
// first sign-in, with a copy for the organization, which needs its key and
// a signed identity for the browser to check. actor is who added them; empty
// means they did, by signing in. The caller checks the organization's room.
func (s *Server) provisionSSOMember(tx *sql.Tx, orgID, email, name string, maxSpace int64, actor string) (userID, memberID string, err error) {
	var orgKey, fpSig, fpAddr sql.NullString
	if err := tx.QueryRow(`SELECT private_key, fingerprint_signature, fingerprint_signature_address FROM organizations WHERE id=?`, orgID).
		Scan(&orgKey, &fpSig, &fpAddr); err != nil {
		return "", "", err
	}
	if !orgKey.Valid || !fpSig.Valid || !fpAddr.Valid {
		return "", "", errf(http.StatusForbidden, codeNotAllowed, "The organization is not ready for new members yet: an administrator has to set up its key and identity first.")
	}
	var taken int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM users WHERE name=?`, email).Scan(&taken); err != nil {
		return "", "", err
	}
	if taken > 0 {
		return "", "", errf(http.StatusForbidden, codeNotAllowed, "Another account already uses this address as its name.")
	}
	name = strings.TrimSpace(name)
	if name == "" || len(name) > maxMemberNameLength {
		name, _, _ = strings.Cut(email, "@")
	}
	userID = store.NewID()
	memberID, now := store.NewID(), store.Now()
	if actor == "" {
		actor = userID
	}
	// No password, ever: a random verifier nobody can sign in with.
	salt, verifier := make([]byte, 10), make([]byte, 256)
	rand.Read(salt)
	rand.Read(verifier)
	verifier[255] = 0
	if _, err := tx.Exec(`INSERT INTO users(id,name,display_name,srp_salt,srp_verifier,key_salt,max_space,created,sso) VALUES(?,?,?,?,?,'',?,?,1)`,
		userID, email, name, salt, verifier, maxSpace, now); err != nil {
		return "", "", err
	}
	if _, err := tx.Exec(`INSERT INTO org_members(id,org_id,user_id,role,private,state,owner,max_vpn,max_ai,max_lumo,temporary_password,created)
		VALUES(?,?,?,?,0,1,0,0,0,0,0,?)`, memberID, orgID, userID, memberRoleMember, now); err != nil {
		return "", "", err
	}
	// An address on a domain the operator did not give this organization
	// (a shared one, such as gmail.com, that a realm matched by realm
	// vouches for) may belong to someone else: it stands for the account
	// only inside the organization (addresses.unvouched), so only a
	// vouched one claims its canonical spelling.
	vouched := s.addressVouched(tx, orgID, email)
	if vouched {
		if err := s.checkAddressFree(tx, email); err != nil {
			return "", "", err
		}
	}
	if _, err := tx.Exec(`INSERT INTO addresses(id,user_id,email,ord,unvouched) VALUES(?,?,?,1,?)`, store.NewID(), userID, email,
		boolInt(!vouched)); err != nil {
		return "", "", err
	}
	// No invitation to check: the provider vouches for them. The browser
	// still checks the organization's identity against this address.
	if _, err := tx.Exec(`INSERT INTO org_unprivatizations(member_id,state,admin_email,invitation_email,private_intent,created) VALUES(?,?,?,?,0,?)`,
		memberID, unprivPending, fpAddr.String, email, now); err != nil {
		return "", "", err
	}
	if err := appendAuditTx(tx, auditRecord{tenant: orgID, at: now, user: actor, action: "sso.member_created", target: "member=" + memberID}); err != nil {
		return "", "", err
	}
	return userID, memberID, s.notifyOrg(tx, orgID)
}

// ssoLogin answers POST /core/v4/auth with a response token.
func (s *Server) ssoLogin(c *ctx, token string, persistent bool) (J, error) {
	invalid := errf(http.StatusUnprocessableEntity, codeWrongCredentials, "This sign-in has expired. Please try again")
	hash := hashToken(token)
	var userID sql.NullString
	var expires int64
	var browserHash, guest string
	err := c.db().QueryRowContext(c.Context(), `SELECT user_id, expires, browser_hash, guest_uid FROM sso_logins WHERE response_hash=?`, hash).Scan(&userID, &expires, &browserHash, &guest)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, invalid
	}
	if err != nil {
		return nil, err
	}
	// Only the client that signed in at the provider starts the session: a
	// response token sent to someone else signs nobody in. That client is
	// the browser with the cookie, or the session that asked for the
	// challenge (an app whose web view went to the provider sends its own
	// session, not the web view's cookies).
	if !c.fromSSOBrowser(browserHash) && (guest == "" || guest == ssoRedirectFlow || !s.authenticateGuest(c) || c.uid != guest) {
		return nil, invalid
	}
	// One use, whoever gets there first.
	res, err := c.db().ExecContext(c.Context(), `DELETE FROM sso_logins WHERE response_hash=?`, hash)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 || !userID.Valid || expires < s.now().Unix() {
		return nil, invalid
	}
	if sso, err := isSSO(c.db(), userID.String); errors.Is(err, sql.ErrNoRows) || (err == nil && !sso) {
		return nil, invalid
	} else if err != nil {
		return nil, err
	}
	if ok, err := s.mayUseHost(c.r, userID.String); err != nil {
		return nil, err
	} else if !ok {
		return nil, invalid
	}
	out, _, err := s.startSession(c, userID.String, persistent)
	if err != nil {
		return nil, err
	}
	s.m.signIns.With("sso").Inc()
	// The provider is the whole sign-in: no second factor of ours on top.
	out["2FA"] = J{"Enabled": 0, "FIDO2": nil, "TOTP": 0}
	out["TwoFactor"] = 0
	out["SSOBackupPasswordDisabled"] = false
	var converted bool
	if err := c.db().QueryRowContext(c.Context(), `SELECT sso_converted FROM users WHERE id=?`, userID.String).Scan(&converted); err != nil {
		return nil, err
	}
	out["FirstLoginAfterConversion"] = converted
	return out, nil
}

// convertToSSO moves a member who had a password to the provider, because
// their organization requires it. The password stops signing them in: its
// verifier is replaced by one nobody can use. Their keys do not change, so
// the old password still opens them, as the backup password the web client
// asks for on a new browser.
func (s *Server) convertToSSO(tx *sql.Tx, orgID, userID string) error {
	salt, verifier := make([]byte, 10), make([]byte, 256)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	if _, err := rand.Read(verifier); err != nil {
		return err
	}
	verifier[255] = 0
	if _, err := tx.Exec(`UPDATE users SET sso=1, sso_converted=1, srp_salt=?, srp_verifier=? WHERE id=?`, salt, verifier, userID); err != nil {
		return err
	}
	return appendAuditTx(tx, auditRecord{tenant: orgID, user: userID, action: "sso.member_converted", target: "user=" + userID})
}

// pruneSSOLogins removes sign-ins nobody finished.
func (s *Server) pruneSSOLogins() error {
	_, err := s.st.DB.Exec(`DELETE FROM sso_logins WHERE expires<?`, s.now().Add(-time.Hour).Unix())
	return err
}
