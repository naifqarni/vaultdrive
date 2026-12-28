package server

import (
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Custom domains per organization (docs/admin.md, "Custom domains").
//
// An organization can have its own base domain, such as acme.com, under
// which its people use the apps: drive.acme.com, account.acme.com,
// docs.acme.com, docs-rts.acme.com... Proton's web apps find each other by
// replacing the first label of their host (appURLFrom), so one base domain
// is all it takes. The operator sets the domain in the admin panel, the
// customer points the hosts at this server, and a DNS check marks it
// verified; only verified domains are used.
//
// On its hosts:
//   - only the organization's own accounts sign in (mayUseHost);
//   - a name typed on the sign-in page goes to the organization's identity
//     provider, if it has one, unless it is a password account
//     (ssoProviderOnHost); the page's "Sign in with single sign-on" button
//     goes there without a name (ssoOrgStart);
//   - absolute URLs and mail links use the organization's hosts (baseURL).
//
// Caddy gets certificates for the hosts on demand, after asking
// GET /internal/tls/ask whether a host is one of ours.

// DomainResolver looks up host names for the DNS check of custom domains.
// *net.Resolver is one.
type DomainResolver interface {
	LookupHost(ctx context.Context, host string) ([]string, error)
	LookupCNAME(ctx context.Context, host string) (string, error)
}

const (
	// orgHostsTTL is how long a node uses its list of verified domains
	// before reading it again; a change made on another node shows up here
	// within this time.
	orgHostsTTL = 30 * time.Second
	// dnsCheckTimeout bounds the whole DNS check.
	dnsCheckTimeout = 10 * time.Second
)

// orgHostLabels are the first labels of the hosts an organization's base
// domain serves: the apps and the hosts they load from. Any other label
// under the base is not ours, so it gets no certificate and no
// organization.
var orgHostLabels = map[string]bool{
	"drive": true, "account": true, "docs": true, "docs-rts": true, "docs-editor": true,
	"sheets": true, "photos": true, "calendar": true, "mail": true, "contacts": true,
	"pass": true, "vpn": true, "wallet": true, "lumo": true,
	"drive-api": true, "account-api": true, "docs-api": true, "calendar-api": true,
	"office": true, // the office editor, web/office
}

// customerHosts are the app hosts an organization's base domain needs in
// DNS and a certificate for: the ones the web stack serves (deploy/web).
var customerHosts = []string{"drive", "account", "calendar", "docs", "docs-editor", "docs-rts", "office",
	"drive-api", "account-api", "calendar-api", "docs-api"}

// certTimeout bounds the certificate check of one domain's hosts.
const certTimeout = 5 * time.Second

// certExpiry dials host:443 and returns when its certificate expires. The
// certificate must be valid for host from the system's roots.
func certExpiry(ctx context.Context, host string) (time.Time, error) {
	d := &tls.Dialer{Config: &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}}
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, "443"))
	if err != nil {
		var v *tls.CertificateVerificationError
		if errors.As(err, &v) {
			return time.Time{}, errors.New("its certificate is not valid for it")
		}
		return time.Time{}, errors.New("it does not answer over HTTPS")
	}
	defer conn.Close()
	certs := conn.(*tls.Conn).ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return time.Time{}, errors.New("it sent no certificate")
	}
	return certs[0].NotAfter, nil
}

// certStatus checks the certificates of a verified domain's hosts at once.
// State is "valid" when every host has one, "missing" when some do not.
func (s *Server) certStatus(ctx context.Context, base string) J {
	check := s.cfg.CertCheck
	if check == nil {
		check = certExpiry
	}
	ctx, cancel := context.WithTimeout(ctx, certTimeout)
	defer cancel()
	type result struct {
		host string
		exp  time.Time
		err  error
	}
	out := make([]result, len(customerHosts))
	var wg sync.WaitGroup
	for i, l := range customerHosts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			h := l + "." + base
			exp, err := check(ctx, h)
			out[i] = result{h, exp, err}
		}()
	}
	wg.Wait()
	missing, problems := []string{}, []string{}
	var first time.Time
	for _, r := range out {
		if r.err != nil {
			missing = append(missing, r.host)
			problems = append(problems, r.host+": "+r.err.Error())
			continue
		}
		if first.IsZero() || r.exp.Before(first) {
			first = r.exp
		}
	}
	state := "valid"
	if len(missing) > 0 {
		state = "missing"
	}
	res := J{"State": state, "Missing": missing, "Problems": problems, "Expires": int64(0)}
	if !first.IsZero() {
		res["Expires"] = first.Unix()
	}
	return res
}

// orgHostCache is this node's copy of the verified domains, so that
// matching a request's host costs no query (baseURL runs inside
// transactions too). It is refreshed before a request when it is older
// than orgHostsTTL, and at once after the operator changes a domain.
type orgHostCache struct {
	mu      sync.Mutex
	loaded  time.Time
	loading bool
	byBase  map[string]string  // verified base domain -> organization ID
	home    map[string]orgHome // organization ID -> its address's state (org_home.go)
}

func (h *orgHostCache) get() map[string]string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.byBase
}

// refreshIfStale reloads the verified domains when they are older than
// orgHostsTTL. Only one request reloads them; the others use what is there.
func (s *Server) refreshOrgHostsIfStale(ctx context.Context) {
	h := &s.orgHosts
	h.mu.Lock()
	if h.loading || time.Since(h.loaded) < orgHostsTTL {
		h.mu.Unlock()
		return
	}
	h.loading = true
	h.mu.Unlock()
	s.reloadOrgHosts(ctx)
}

func (s *Server) reloadOrgHosts(ctx context.Context) {
	h := &s.orgHosts
	m, err := s.loadOrgHosts(ctx)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.loading = false
	if err != nil {
		s.log.Error("custom domains: cannot read them", "err", err)
		return // keep the old list; try again at the next request
	}
	h.byBase, h.home, h.loaded = m.byBase, m.home, time.Now()
}

type orgHosts struct {
	byBase map[string]string
	home   map[string]orgHome
}

func (s *Server) loadOrgHosts(ctx context.Context) (orgHosts, error) {
	m := orgHosts{byBase: map[string]string{}, home: map[string]orgHome{}}
	rows, err := s.st.DB.QueryContext(context.WithoutCancel(ctx), `SELECT domain, org_id, home_used, main_until FROM org_domains WHERE verified=1`)
	if err != nil {
		return m, err
	}
	defer rows.Close()
	for rows.Next() {
		var d, org string
		var h orgHome
		if err := rows.Scan(&d, &org, &h.used, &h.mainUntil); err != nil {
			return m, err
		}
		m.byBase[d] = org
		m.home[org] = h
	}
	return m, rows.Err()
}

// hostName is the lower-case host of a Host header or URL host, without its
// port or a final dot.
func hostName(hostport string) string {
	h := hostport
	if host, _, err := net.SplitHostPort(hostport); err == nil {
		h = host
	}
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), ".")
}

// hostOrg is the organization whose verified base domain the request's
// host is, or is one app host of (<label>.<base>). Like baseURL and
// requestOrigin it reads the Host header, which the proxy in front passes
// on unchanged.
func (s *Server) hostOrg(r *http.Request) (orgID string, ok bool) {
	orgID, _, ok = s.hostOrgBase(r)
	return orgID, ok
}

// hostOrgBase is hostOrg with the base domain that matched.
func (s *Server) hostOrgBase(r *http.Request) (orgID, base string, ok bool) {
	m := s.orgHosts.get()
	if len(m) == 0 {
		return "", "", false
	}
	host := hostName(r.Host)
	if org, found := m[host]; found {
		return org, host, true
	}
	if label, parent, found := strings.Cut(host, "."); found && orgHostLabels[label] {
		if org, found := m[parent]; found {
			return org, parent, true
		}
	}
	return "", "", false
}

// mayUseHost reports whether userID may sign in on the host the request
// came to: on an organization's own address only the organization's own
// accounts, and elsewhere every account but those of an organization whose
// own address works (orgHomeOnly).
func (s *Server) mayUseHost(r *http.Request, userID string) (bool, error) {
	var tenant string
	err := s.st.DB.QueryRowContext(r.Context(), `SELECT tenant_id FROM users WHERE id=?`, userID).Scan(&tenant)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return s.tenantMayUseHost(r, tenant), nil
}

// tenantMayUseHost is mayUseHost for an account of the organization tenant
// ("" for a personal account).
func (s *Server) tenantMayUseHost(r *http.Request, tenant string) bool {
	if org, ok := s.hostOrg(r); ok {
		return tenant == org
	}
	return !s.orgHomeOnly(tenant)
}

// loginHostRefusal decides what POST /auth/v4/info answers for an account
// that may not sign in on this host: the same answer as for an unknown name
// (hide). It used to point the account to its own organization's sign-in
// page, which told anyone who typed an address on this host that it is an
// account of another organization, and which one (docs/isolation.md).
func (s *Server) loginHostRefusal(c *ctx, userID string) (hide bool, err error) {
	ok, err := s.mayUseHost(c.r, userID)
	if err != nil || ok {
		return false, err
	}
	return true, nil
}

// ssoProviderOnHost is the identity provider a sign-in on this request's
// host goes to. On an organization's custom domain it is that
// organization's provider, whatever the name typed, and never another
// organization's; elsewhere it is the provider of the address's domain.
func (s *Server) ssoProviderOnHost(c *ctx, email string) (ssoProvider, bool, error) {
	org, onOrgHost := s.hostOrg(c.r)
	if onOrgHost {
		p, err := scanSSOProvider(c.db().QueryRowContext(c.Context(), `SELECT `+ssoProviderColumns+` FROM sso_providers WHERE org_id=? AND enabled=1`, org))
		if err == nil {
			return p, true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return p, false, err
		}
	}
	p, ok, err := ssoProviderFor(c.db(), email)
	if ok && onOrgHost && p.orgID != org {
		return ssoProvider{}, false, nil
	}
	// An organization with its own web address signs in there only: its
	// email domain may be a public one (gmail.com) that must not send every
	// such address on the server's main host to its provider.
	if ok && !onOrgHost {
		var n int
		if err := c.db().QueryRowContext(c.Context(), `SELECT COUNT(*) FROM org_domains WHERE org_id=? AND verified=1`, p.orgID).Scan(&n); err != nil {
			return ssoProvider{}, false, err
		}
		if n > 0 {
			return ssoProvider{}, false, nil
		}
	}
	return p, ok, err
}

func (c *ctx) orgScheme() string {
	scheme := "http"
	if c.r.TLS != nil || strings.HasPrefix(c.s.cfg.PublicURL, "https://") {
		scheme = "https"
	}
	if p := c.r.Header.Get("X-Forwarded-Proto"); p == "https" || p == "http" {
		scheme = p
	}
	return scheme
}

// orgBaseURL is baseURL on an organization's custom domain: the host the
// request came to, or the Drive host for the bare base domain.
func (c *ctx) orgBaseURL() (string, bool) {
	_, base, ok := c.s.hostOrgBase(c.r)
	if !ok {
		return "", false
	}
	host := c.s.linkHost(c.r)
	if hostName(host) == base {
		host = "drive." + host
	}
	return c.orgScheme() + "://" + host, true
}

// ownHost is the host of the server's public URL, empty without one.
func (s *Server) ownHost() string {
	if s.cfg.PublicURL == "" {
		return ""
	}
	return hostName(hostOnly(s.cfg.PublicURL))
}

// ownHosts reports whether host is one of the server's own: its public
// host, or a sibling app host of it (account.example.com next to
// drive.example.com).
func (s *Server) isOwnHost(host string) bool {
	own := s.ownHost()
	if own == "" {
		return false
	}
	if host == own {
		return true
	}
	label, parent, _ := strings.Cut(host, ".")
	return orgHostLabels[label] && parent == ownParent(own)
}

// reservedSubdomain reports names under the server's own domain that cannot
// be a customer's: the apps' hosts and the services usually next to them.
func reservedSubdomain(label string) bool {
	if orgHostLabels[label] || reservedRealm(label) {
		return true
	}
	switch label {
	case "www", "sso", "auth", "chat", "monitor", "status", "admin", "api", "cloud", "old", "share",
		"calendar-api", "docs-editor-api", "mx", "smtp", "imap", "ns1", "ns2", "static", "cdn", "help", "support":
		return true
	}
	return false
}

// customerParent is the domain customers' web addresses go under:
// Config.CustomerDomain, or else the server's own app domain (example.com
// for drive.example.com), or "" when it has none.
func (s *Server) customerParent() string {
	if d := strings.Trim(strings.ToLower(strings.TrimSpace(s.cfg.CustomerDomain)), "."); d != "" {
		return d
	}
	return ownParent(s.ownHost())
}

// plainNetErr says in words what went wrong reaching a host, without the
// resolver's or the dialer's internals.
func plainNetErr(err error) string {
	var dns *net.DNSError
	var op *net.OpError
	switch {
	case errors.As(err, &dns) && dns.IsNotFound:
		return "no DNS record for it"
	case errors.As(err, &dns) && dns.IsTimeout, errors.Is(err, context.DeadlineExceeded):
		return "the lookup timed out"
	case errors.As(err, &dns):
		return "the DNS lookup failed"
	case errors.As(err, &op):
		return "it does not answer"
	}
	return err.Error()
}

// ownParent is the domain the server's app hosts share: own without its
// first label, when it has three labels or more (see appURLFrom).
func ownParent(own string) string {
	if strings.Count(own, ".") < 2 {
		return ""
	}
	_, parent, _ := strings.Cut(own, ".")
	return parent
}

// validBaseDomain checks the syntax of a base domain: two labels or more,
// letters, digits and hyphens, not an IP address.
func validBaseDomain(d string) bool {
	if len(d) > 240 { // room for the longest app label in front
		return false
	}
	labels := strings.Split(d, ".")
	if len(labels) < 2 {
		return false
	}
	for _, l := range labels {
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return false
		}
		for _, r := range l {
			if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
				return false
			}
		}
	}
	tld := labels[len(labels)-1]
	return strings.Trim(tld, "0123456789") != ""
}

func (s *Server) resolver() DomainResolver {
	if s.cfg.Resolver != nil {
		return s.cfg.Resolver
	}
	return net.DefaultResolver
}

// checkOrgDomain looks up drive.<base> and account.<base> and checks that
// they are this server: a CNAME to its public host, or the same addresses.
// It returns what is wrong, or nil.
func (s *Server) checkOrgDomain(ctx context.Context, base string) error {
	own := s.ownHost()
	if own == "" {
		return errors.New("the server has no public URL (VAULTDRIVE_PUBLIC_URL), so there is nothing to compare the domain with")
	}
	ctx, cancel := context.WithTimeout(ctx, dnsCheckTimeout)
	defer cancel()
	res := s.resolver()
	want, err := lookupAddrs(ctx, res, own)
	if err != nil {
		return fmt.Errorf("this server's own host %s does not resolve: %s", own, plainNetErr(err))
	}
	for _, app := range []string{"drive", "account"} {
		host := app + "." + base
		if cname, err := res.LookupCNAME(ctx, host); err == nil && hostName(cname) == own {
			continue
		}
		got, err := lookupAddrs(ctx, res, host)
		if err != nil {
			return fmt.Errorf("%s does not resolve yet: %s", host, plainNetErr(err))
		}
		for _, a := range got {
			if !slices.Contains(want, a) {
				return fmt.Errorf("%s points at %s, not at this server (%s is %s)", host, strings.Join(got, ", "), own, strings.Join(want, ", "))
			}
		}
	}
	return nil
}

// lookupAddrs resolves host to its addresses in a canonical form.
func lookupAddrs(ctx context.Context, res DomainResolver, host string) ([]string, error) {
	raw, err := res.LookupHost(ctx, host)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, a := range raw {
		if ip, err := netip.ParseAddr(a); err == nil {
			a = ip.Unmap().String()
		}
		out = append(out, a)
	}
	if len(out) == 0 {
		return nil, errors.New("no addresses")
	}
	return out, nil
}

func (s *Server) orgDomainRoutes() {
	s.rawRoute("GET /internal/tls/ask", s.tlsAsk)
}

// tlsAsk answers Caddy's on-demand TLS question: may it get a certificate
// for this host? Yes for the server's own hosts and the app hosts of a
// verified custom domain; no for anything else, so a stranger cannot make it
// ask for certificates for names that are not ours. Only the proxy asks:
// the route is not forwarded from outside (deploy/Caddyfile), and a request
// that came through a proxy is refused.
func (s *Server) tlsAsk(c *ctx) {
	c.w.Header().Set("Cache-Control", "no-store")
	if strings.HasPrefix(c.r.RequestURI, "/api/") || c.r.Header.Get("X-Forwarded-For") != "" {
		http.NotFound(c.w, c.r)
		return
	}
	host := hostName(c.r.URL.Query().Get("domain"))
	ok, err := s.tlsHostAllowed(c.Context(), host)
	if err != nil {
		s.log.Error("on-demand TLS: cannot check a host", "host", host, "err", err)
		http.Error(c.w, "internal error", http.StatusInternalServerError)
		return
	}
	if !ok {
		http.NotFound(c.w, c.r)
		return
	}
	c.w.Write([]byte("ok\n"))
}

func (s *Server) tlsHostAllowed(ctx context.Context, host string) (bool, error) {
	if host == "" {
		return false, nil
	}
	if s.isOwnHost(host) {
		return true, nil
	}
	cands := []any{host, host}
	if label, parent, ok := strings.Cut(host, "."); ok && orgHostLabels[label] {
		cands[1] = parent
	}
	var n int
	err := s.st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM org_domains WHERE verified=1 AND (domain=? OR domain=?)`, cands...).Scan(&n)
	return n > 0, err
}

// ---- The operator's admin panel (operator_panel.go) ----

func (a *adminAPI) domainRoutes(mux *adminMux) {
	a.handle(mux, "GET /api/organizations/{id}/domain", a.orgDomain)
	a.handle(mux, "PUT /api/organizations/{id}/domain", a.setOrgDomain)
	a.handle(mux, "DELETE /api/organizations/{id}/domain", a.deleteOrgDomain)
	a.handle(mux, "POST /api/organizations/{id}/domain/check", a.checkOrgDomain)
	a.handle(mux, "PUT /api/organizations/{id}/domain/main-address", a.allowMainAddress)
	a.handle(mux, "DELETE /api/organizations/{id}/domain/main-address", a.closeMainAddress)
	a.handle(mux, "DELETE /api/organizations/{id}/domain/home-used", a.resetHomeUsed)
	a.handle(mux, "GET /api/domains", a.listDomains)
}

// listDomains lists every organization's domain and the hosts it needs a
// certificate for (ListDomains).
func (a *adminAPI) listDomains(r *http.Request) (any, error) {
	list, err := ListDomains(r.Context(), a.s.st)
	if err != nil {
		return nil, err
	}
	return J{"Domains": list}, nil
}

// DomainEntry is one organization's web address, as the script that issues
// certificates reads it (deploy/proxy/customer-certs.sh).
type DomainEntry struct {
	OrganizationID string
	Organization   string
	Domain         string
	Verified       bool
	Hosts          []string
}

// ListDomains lists every organization's domain and the hosts it needs a
// certificate for, for the script that issues them. The script reads it
// with "vaultdrive domains list -json" on the server itself, which needs
// no operator credential, or from GET /api/domains with an operator's API
// token. It holds names only: no keys, people or settings.
func ListDomains(ctx context.Context, st *store.Store) ([]DomainEntry, error) {
	rows, err := st.SystemQ("certificate list").QueryContext(ctx, `SELECT d.org_id, COALESCE(o.name,''), d.domain, d.verified FROM org_domains d
		JOIN organizations o ON o.id=d.org_id ORDER BY d.domain`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []DomainEntry{}
	for rows.Next() {
		var e DomainEntry
		if err := rows.Scan(&e.OrganizationID, &e.Organization, &e.Domain, &e.Verified); err != nil {
			return nil, err
		}
		e.Hosts = []string{}
		for _, l := range customerHosts {
			e.Hosts = append(e.Hosts, l+"."+e.Domain)
		}
		list = append(list, e)
	}
	return list, rows.Err()
}

// orgDomain shows an organization's custom domain and what the customer
// has to point at the server.
func (a *adminAPI) orgDomain(r *http.Request) (any, error) {
	id := r.PathValue("id")
	var found int
	if err := a.s.st.DB.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM organizations WHERE id=?`, id).Scan(&found); err != nil {
		return nil, err
	}
	if found == 0 {
		return nil, adminErr(http.StatusNotFound, "No such organization")
	}
	out := J{"Domain": nil, "Target": a.s.ownHost(), "CustomerParent": a.s.customerParent()}
	var d string
	var verified bool
	var checked, created, homeUsed, mainUntil int64
	var checkErr string
	err := a.s.st.DB.QueryRowContext(r.Context(), `SELECT domain, verified, checked, check_error, created, home_used, main_until FROM org_domains WHERE org_id=?`, id).
		Scan(&d, &verified, &checked, &checkErr, &created, &homeUsed, &mainUntil)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	scheme := "http"
	if a.s.cfg.PublicURL == "" || strings.HasPrefix(a.s.cfg.PublicURL, "https://") {
		scheme = "https"
	}
	hosts := []string{}
	for _, l := range customerHosts {
		hosts = append(hosts, l+"."+d)
	}
	parent := a.s.customerParent()
	dom := J{"Domain": d, "Verified": verified, "CheckTime": checked, "CheckError": checkErr, "CreateTime": created,
		"Hosts": hosts, "SignInURL": scheme + "://account." + d + "/", "DriveURL": scheme + "://drive." + d + "/",
		"SSOCallbackURL": ssoRedirectURI(scheme + "://account." + d),
		// Ours: a name under the server's own domain, which our DNS and
		// certificates cover; otherwise the customer's own domain.
		"Ours": parent != "" && strings.HasSuffix(d, "."+parent), "Certificate": nil,
		// Where its accounts sign in (org_home.go): HomeUsed is when the
		// address was first used, MainUntil the end of the operator's leave
		// to use the main address, HomeOnly whether the main address is
		// closed to them now.
		"HomeUsed": homeUsed, "MainUntil": mainUntil, "HomeOnly": verified && homeUsed != 0 && a.s.now().Unix() >= mainUntil}
	if verified && r.URL.Query().Get("certificate") != "0" {
		dom["Certificate"] = a.s.certStatus(r.Context(), d)
	}
	out["Domain"] = dom
	out["CustomerParent"] = parent
	return out, nil
}

// setOrgDomain sets an organization's base domain. A new domain starts
// unverified: it is used once the DNS check passes.
func (a *adminAPI) setOrgDomain(r *http.Request) (any, error) {
	id := r.PathValue("id")
	var req struct{ Domain string }
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4096)).Decode(&req); err != nil {
		return nil, adminErr(http.StatusBadRequest, "Invalid request")
	}
	domain, err := a.assignOrgDomain(r.Context(), id, req.Domain)
	if err != nil {
		return nil, err
	}
	a.record(r, id, "operator.org_domain", "organization="+id+",domain="+domain)
	return a.orgDomain(r)
}

// normOrgDomain checks a domain the operator gives an organization and
// returns it in its plain form.
func (a *adminAPI) normOrgDomain(raw string) (string, error) {
	domain := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), ".")
	if !validBaseDomain(domain) {
		return "", adminErr(http.StatusBadRequest, "Domain must be a domain name such as acme.com or acme.example.com, without drive. or https://")
	}
	if own := a.s.ownHost(); own != "" {
		if domain == own || strings.HasSuffix(own, "."+domain) || a.s.isOwnHost(domain) {
			return "", adminErr(http.StatusBadRequest, "That domain is the server's own; give the organization a domain of its own, or a subdomain such as acme."+orDefault(ownParent(own), own))
		}
		// A customer's subdomain of ours, such as acme.example.com: not a
		// name the server or its neighbours use.
		for _, parent := range []string{ownParent(own), a.s.customerParent()} {
			if label, rest, _ := strings.Cut(domain, "."); parent != "" && rest == parent && reservedSubdomain(label) {
				return "", adminErr(http.StatusBadRequest, label+"."+parent+" is reserved; choose another name for the organization")
			}
		}
	}
	return domain, nil
}

// assignOrgDomain sets an organization's domain. A new domain starts
// unverified; a name under the server's own domain (customerParent), which
// our DNS already covers, is checked at once, so it works right away.
func (a *adminAPI) assignOrgDomain(ctx context.Context, id, raw string) (string, error) {
	domain, err := a.normOrgDomain(raw)
	if err != nil {
		return "", err
	}
	err = a.s.st.TxContext(ctx, func(tx *sql.Tx) error {
		var found int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM organizations WHERE id=?`, id).Scan(&found); err != nil {
			return err
		}
		if found == 0 {
			return adminErr(http.StatusNotFound, "No such organization")
		}
		rows, err := tx.Query(`SELECT domain FROM org_domains WHERE org_id<>?`, id)
		if err != nil {
			return err
		}
		var others []string
		for rows.Next() {
			var d string
			if err := rows.Scan(&d); err != nil {
				rows.Close()
				return err
			}
			others = append(others, d)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, o := range others {
			if o == domain || strings.HasSuffix(domain, "."+o) || strings.HasSuffix(o, "."+domain) {
				return adminErr(http.StatusConflict, "Another organization already uses "+o)
			}
		}
		// The same domain again keeps its check; another one starts over.
		_, err = tx.Exec(`INSERT INTO org_domains(org_id,domain,verified,checked,check_error,created) VALUES(?,?,0,0,'',?)
			ON CONFLICT(org_id) DO UPDATE SET verified=CASE WHEN org_domains.domain=excluded.domain THEN org_domains.verified ELSE 0 END,
			checked=CASE WHEN org_domains.domain=excluded.domain THEN org_domains.checked ELSE 0 END,
			check_error=CASE WHEN org_domains.domain=excluded.domain THEN org_domains.check_error ELSE '' END,
			home_used=CASE WHEN org_domains.domain=excluded.domain THEN org_domains.home_used ELSE 0 END,
			main_until=CASE WHEN org_domains.domain=excluded.domain THEN org_domains.main_until ELSE 0 END,
			domain=excluded.domain`, id, domain, store.Now())
		return err
	})
	if err != nil {
		return "", err
	}
	a.s.reloadOrgHosts(ctx)
	a.s.announceCacheDrop(cacheHosts, "")
	if parent := a.s.customerParent(); parent != "" && strings.HasSuffix(domain, "."+parent) {
		if _, _, _, err := a.s.verifyOrgDomain(ctx, id); err != nil {
			return "", err
		}
	}
	return domain, nil
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// deleteOrgDomain removes the domain. Its hosts stop working at once; the
// organization's people sign in on the server's main host again.
func (a *adminAPI) deleteOrgDomain(r *http.Request) (any, error) {
	id := r.PathValue("id")
	res, err := a.s.st.DB.ExecContext(r.Context(), `DELETE FROM org_domains WHERE org_id=?`, id)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, adminErr(http.StatusNotFound, "This organization has no custom domain")
	}
	a.s.reloadOrgHosts(r.Context())
	a.s.announceCacheDrop(cacheHosts, "")
	a.s.refreshRealmClient(r.Context(), id)
	a.record(r, id, "operator.org_domain_removed", "organization="+id)
	return J{}, nil
}

// checkOrgDomain runs the DNS check and stores its result. A domain that
// stops pointing here stops being used.
func (a *adminAPI) checkOrgDomain(r *http.Request) (any, error) {
	id := r.PathValue("id")
	domain, verified, _, err := a.s.verifyOrgDomain(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, adminErr(http.StatusNotFound, "This organization has no custom domain")
	}
	if err != nil {
		return nil, err
	}
	result := "verified"
	if !verified {
		result = "failed"
	}
	a.record(r, id, "operator.org_domain_check", "organization="+id+",domain="+domain+",result="+result)
	return a.orgDomain(r)
}

// verifyOrgDomain runs the DNS check of an organization's domain and stores
// its result. When the domain becomes verified, or stops being so, the
// organization's realm in our single sign-on gets its sign-in addresses
// again (idp_realm.go).
func (s *Server) verifyOrgDomain(ctx context.Context, orgID string) (domain string, verified bool, problem string, err error) {
	var was bool
	if err = s.st.DB.QueryRowContext(ctx, `SELECT domain, verified FROM org_domains WHERE org_id=?`, orgID).Scan(&domain, &was); err != nil {
		return
	}
	if cerr := s.checkOrgDomain(ctx, domain); cerr != nil {
		problem = cerr.Error()
	}
	verified = problem == ""
	if _, err = s.st.DB.ExecContext(ctx, `UPDATE org_domains SET verified=?, checked=?, check_error=? WHERE org_id=? AND domain=?`,
		boolInt(verified), store.Now(), problem, orgID, domain); err != nil {
		return
	}
	s.reloadOrgHosts(ctx)
	if verified != was {
		s.announceCacheDrop(cacheHosts, "")
		s.refreshRealmClient(ctx, orgID)
	}
	return
}

// Domains waiting for their DNS are checked again on their own, so the
// customer's records take effect without the operator coming back.
const (
	domainRecheckEvery = 5 * time.Minute
	domainRecheckFor   = 7 * 24 * time.Hour
)

// CheckPendingDomains checks again the unverified domains set in the last
// week whose last check is older than a few minutes.
func (s *Server) CheckPendingDomains(ctx context.Context) {
	now := s.now()
	rows, err := s.st.DB.QueryContext(ctx, `SELECT org_id FROM org_domains WHERE verified=0 AND created>? AND checked<?`,
		now.Add(-domainRecheckFor).Unix(), now.Add(-domainRecheckEvery).Unix())
	if err != nil {
		s.log.Error("custom domains: listing domains to check", "err", err)
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		s.log.Error("custom domains: listing domains to check", "err", err)
		return
	}
	for _, id := range ids {
		domain, verified, _, err := s.verifyOrgDomain(ctx, id)
		if err != nil {
			s.log.Error("custom domains: check", "org", id, "err", err)
			continue
		}
		if verified {
			s.log.Info("custom domains: verified", "org", id, "domain", domain)
			s.appendAudit(ctx, auditRecord{tenant: id, user: "operator", action: "operator.org_domain_check",
				target: "organization=" + id + ",domain=" + domain + ",result=verified,automatic=true"})
		}
	}
}

// RunDomainChecks runs CheckPendingDomains every minute until ctx ends.
func (s *Server) RunDomainChecks(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		s.exclusive(ctx, "domain-checks", s.CheckPendingDomains)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
