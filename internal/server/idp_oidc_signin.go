package server

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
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

const (
	ssoMatchDomain = "domain"
	ssoMatchRealm  = "realm"
)

// realmMatchDomain is what the domain column holds for a provider matched
// by realm: unique per organization, and never an email domain (a '#' is
// refused in any domain we are given), so no address's domain finds it.
func realmMatchDomain(orgID string) string { return "#realm:" + orgID }

func fromStoreSSO(sp store.SSOProvider) ssoProvider {
	p := ssoProvider{orgID: sp.OrgID, domain: sp.Domain, issuer: sp.Issuer, clientID: sp.ClientID, sealedSecret: sp.SealedSecret,
		enabled: sp.Enabled, required: sp.Required, orgSet: sp.OrgSet}
	if sp.MatchBy == ssoMatchRealm {
		p.byRealm, p.domain, p.realmDomains = true, "", strings.Fields(sp.RealmDomains)
	}
	return p
}

// ssoProviderOf reads an organization's identity provider; with
// enabledOnly, only one that is turned on. None is sql.ErrNoRows.
func ssoProviderOf(ctx context.Context, q store.Querier, orgID string, enabledOnly bool) (ssoProvider, error) {
	sp, err := store.SSOProviderOf(ctx, q, orgID, enabledOnly)
	if errors.Is(err, store.ErrNotFound) {
		return ssoProvider{}, sql.ErrNoRows
	}
	return fromStoreSSO(sp), err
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
	return store.RealmListsDomain(context.TODO(), q, orgID, domain)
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
	sp, err := store.SSOProviderByDomain(context.TODO(), q, strings.ToLower(domain))
	if errors.Is(err, store.ErrNotFound) {
		return ssoProvider{}, false, nil
	}
	return fromStoreSSO(sp), err == nil, err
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
	return store.ActiveNonOwnerMember(context.TODO(), q, p.orgID, userID)
}

// ssoHidesPassword reports whether ssoInfo answers a password account as it
// answers a name nobody has: the organization requires single sign-on and the
// account is one of its members other than the owner, in any state, with the
// typed address or one of its own on the provider's domain. Only the answer
// depends on it; who may sign in is ssoConverts's (ssoUser).
func ssoHidesPassword(q querier, p ssoProvider, userID, email string) (bool, error) {
	if !p.required || p.byRealm {
		return false, nil
	}
	if member, err := store.NonOwnerMember(context.TODO(), q, p.orgID, userID); err != nil || !member {
		return false, err
	}
	if onProviderDomain(p, email) {
		return true, nil
	}
	emails, err := store.UserEmails(context.TODO(), q, userID)
	if err != nil {
		return false, err
	}
	for _, e := range emails {
		if onProviderDomain(p, e) {
			return true, nil
		}
	}
	return false, nil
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
// that asks for a password sign-in anyway. authInfo answers such a name as an
// unknown one, so the refusal says nothing about who is a member.
func (s *Server) passwordRefusedBySSO(q querier, userID string) (bool, error) {
	sp, err := store.RequiredSSOProviderOfMember(context.TODO(), q, userID)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	p := fromStoreSSO(sp)
	if sso, err := isSSO(q, userID); err != nil || sso || p.byRealm {
		return false, err // nothing to refuse: it has no password, or the provider moves none (ssoConverts)
	}
	emails, err := store.UserEmails(context.TODO(), q, userID)
	if err != nil {
		return false, err
	}
	for _, email := range emails {
		if onProviderDomain(p, email) {
			return true, nil
		}
	}
	return false, nil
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
	userID, sso, err := store.AccountByNameOrAddress(c.Context(), c.db(), email)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if err == nil {
		// An account that does not sign in on this host (another
		// organization's, on an organization's own address) is answered as a
		// name nobody has, as at the password challenge (loginHostRefusal).
		if ok, herr := s.mayUseHost(c.r, userID); herr != nil {
			return nil, herr
		} else if !ok {
			err = store.ErrNotFound
		}
	}
	if err == nil && !sso {
		// A member who must use single sign-on is sent to the provider like
		// a name nobody has, so the answer does not tell the organization's
		// members apart: by the address typed or by the account's own when a
		// bare name was typed, and in any state (a disabled or invited member
		// too; the callback, ssoUser, still refuses those). Only the owner and
		// addresses off the provider's domain still get a password challenge.
		hidden, err := ssoHidesPassword(c.db(), p, userID, email)
		if err != nil {
			return nil, err
		}
		if !hidden {
			return none()
		}
	}
	guest := ""
	if s.authenticateGuest(c) {
		guest = c.uid
	}
	token := newToken()
	if err := store.AddSSOLogin(c.Context(), c.db(), hashToken(token), p.orgID, email, guest, s.now().Add(ssoLoginTTL).Unix()); err != nil {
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
	var has, required bool
	if ok {
		var err error
		if has, required, err = store.OrgSSOState(c.Context(), c.db(), org); err != nil {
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
		json.NewEncoder(c.w).Encode(J{"SSO": has, "Required": required})
		return
	}
	if !has {
		s.ssoFail(c, http.StatusNotFound, "This organization has no company sign-in.")
		return
	}
	token := newToken()
	// No address: the provider names the person. The marker tells the
	// callback to hand the answer back in this tab.
	if err := store.AddSSOLogin(c.Context(), c.db(), hashToken(token), org, "", ssoRedirectFlow, s.now().Add(ssoLoginTTL).Unix()); err != nil {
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
	ch, err := store.GetSSOChallenge(c.Context(), c.db(), hash)
	orgID, email := ch.OrgID, ch.Email
	if errors.Is(err, store.ErrNotFound) || (err == nil && (ch.Expires < s.now().Unix() || ch.Started)) {
		s.ssoFail(c, http.StatusBadRequest, "This sign-in link has expired or was already used.")
		return
	}
	if err != nil {
		s.writeErr(c.w, c.r, err)
		return
	}
	p, err := ssoProviderOf(c.Context(), c.db(), orgID, true)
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
	started, err := store.StartSSOLogin(c.Context(), c.db(), hash, store.SSOStart{StateHash: hashToken(state), Nonce: nonce, Verifier: verifier,
		Origin: origin, BrowserHash: hashToken(browser)})
	if err != nil {
		s.writeErr(c.w, c.r, err)
		return
	}
	if !started {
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
	pending, err := store.SSOLoginByState(c.Context(), c.db(), stateHash)
	orgID, nonce, verifier, origin, guest, browserHash := pending.OrgID, pending.Nonce, pending.Verifier, pending.Origin, pending.Guest, pending.BrowserHash
	if errors.Is(err, store.ErrNotFound) || (err == nil && (pending.Expires < s.now().Unix() || pending.Answered)) {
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
		if err := store.DeleteSSOLoginByState(c.Context(), c.db(), stateHash); err != nil {
			s.log.Warn("single sign-on: refused sign-in not removed", "err", err) // it expires anyway
		}
		s.ssoFail(c, http.StatusForbidden, "The identity provider did not sign you in ("+e+").")
		return
	}
	p, err := ssoProviderOf(c.Context(), c.db(), orgID, true)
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
		answered, err := store.AnswerSSOLogin(context.TODO(), tx, stateHash, hashToken(token), userID, s.now().Add(ssoLoginTTL).Unix())
		if err != nil {
			return err
		}
		if !answered {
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
	userID, sso, err := store.SSOAccountByAddress(context.TODO(), tx, email)
	if err == nil {
		state, err := store.OrgMemberState(context.TODO(), tx, p.orgID, userID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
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
	if !errors.Is(err, store.ErrNotFound) {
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
	if err := store.SetMemberTier(context.TODO(), tx, memberID, tier.key); err != nil {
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
	id, err := store.GetOrgIdentity(context.TODO(), tx, orgID)
	if err != nil {
		return "", "", err
	}
	orgKey, fpSig, fpAddr := id.PrivateKey, id.FingerprintSignature, id.FingerprintSignatureAddress
	if !orgKey.Valid || !fpSig.Valid || !fpAddr.Valid {
		return "", "", errf(http.StatusForbidden, codeNotAllowed, "The organization is not ready for new members yet: an administrator has to set up its key and identity first.")
	}
	taken, err := store.LoginNameTaken(context.TODO(), tx, email)
	if err != nil {
		return "", "", err
	}
	if taken {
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
	if err := store.CreateSSOAccount(context.TODO(), tx, store.NewSSOAccount{UserID: userID, MemberID: memberID, OrgID: orgID, Email: email,
		DisplayName: name, SRPSalt: salt, SRPVerifier: verifier, MaxSpace: maxSpace, Role: memberRoleMember}, now); err != nil {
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
	if err := store.AddMemberAddress(context.TODO(), tx, store.NewID(), userID, email, 1, !vouched); err != nil {
		return "", "", err
	}
	// No invitation to check: the provider vouches for them. The browser
	// still checks the organization's identity against this address.
	if err := store.AddSSOUnprivatization(context.TODO(), tx, memberID, unprivPending, fpAddr.String, email, now); err != nil {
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
	ans, err := store.SSOLoginByResponse(c.Context(), c.db(), hash)
	userID, expires, browserHash, guest := ans.UserID, ans.Expires, ans.BrowserHash, ans.Guest
	if errors.Is(err, store.ErrNotFound) {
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
	took, err := store.TakeSSOLogin(c.Context(), c.db(), hash)
	if err != nil {
		return nil, err
	}
	if !took || !userID.Valid || expires < s.now().Unix() {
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
	converted, err := store.SSOConverted(c.Context(), c.db(), userID.String)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) { // it signed in a moment ago: a 500, not a 2501
			err = fmt.Errorf("single sign-on: account %s vanished after sign-in: %w", userID.String, sql.ErrNoRows)
		}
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
	if err := store.ConvertToSSO(context.TODO(), tx, userID, salt, verifier); err != nil {
		return err
	}
	return appendAuditTx(tx, auditRecord{tenant: orgID, user: userID, action: "sso.member_converted", target: "user=" + userID})
}

// pruneSSOLogins removes sign-ins nobody finished.
func (s *Server) pruneSSOLogins() error {
	return store.PruneSSOLogins(context.Background(), s.st.DB, s.now().Add(-time.Hour).Unix())
}
