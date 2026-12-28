package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Network allow-lists of organizations (docs/org-networks.md).
//
// An organization's administrator lists the networks (CIDR ranges) its
// people may reach the server from. Once it is on, every signed-in request
// of a member, from any client, and every block upload or download made
// with a member's storage token, comes from one of them or is refused.
// Guests of the organization are left out unless the list says otherwise,
// since they work from their own networks. Public links are not touched:
// they carry no account.
//
// An administrator cannot save a list that leaves out the address they are
// saving it from, so a typo does not lock everyone out; the server operator
// can still turn a list off from the admin panel.

const (
	maxOrgNetworks     = 100
	networkPolicyTTL   = 10 * time.Second
	networkRefusalGap  = time.Minute // one audit entry per account and address per minute
	codeNetworkRefused = 2011
)

type networkPolicy struct {
	enabled       bool
	includeGuests bool
	prefixes      []netip.Prefix
}

func (p networkPolicy) allows(a netip.Addr) bool {
	for _, pr := range p.prefixes {
		if pr.Contains(a) {
			return true
		}
	}
	return false
}

type networkCache struct {
	mu       sync.Mutex
	policies map[string]networkCacheEntry
	refused  map[string]time.Time // account and address -> last audited refusal
}

type networkCacheEntry struct {
	p      networkPolicy
	loaded time.Time
}

// networkPolicyOf is the tenant's policy, from a cache that lives a few
// seconds, so a check costs no query on most requests.
func (s *Server) networkPolicyOf(ctx context.Context, tenant string) (networkPolicy, error) {
	nc := &s.networks
	nc.mu.Lock()
	if e, ok := nc.policies[tenant]; ok && time.Since(e.loaded) < networkPolicyTTL {
		nc.mu.Unlock()
		return e.p, nil
	}
	nc.mu.Unlock()
	p, err := s.loadNetworkPolicy(ctx, s.st.DB, tenant)
	if err != nil {
		return p, err
	}
	nc.mu.Lock()
	if nc.policies == nil {
		nc.policies = map[string]networkCacheEntry{}
	}
	nc.policies[tenant] = networkCacheEntry{p, time.Now()}
	nc.mu.Unlock()
	return p, nil
}

// forgetNetworkPolicy drops the organization's allow-list here and on
// every other server (cache_sync.go).
func (s *Server) forgetNetworkPolicy(tenant string) {
	s.dropNetworkPolicy(tenant)
	s.announceCacheDrop(cacheNetwork, tenant)
}

func (s *Server) dropNetworkPolicy(tenant string) {
	s.networks.mu.Lock()
	delete(s.networks.policies, tenant)
	s.networks.mu.Unlock()
}

type queryRowContexter interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (s *Server) loadNetworkPolicy(ctx context.Context, q queryRowContexter, tenant string) (networkPolicy, error) {
	var p networkPolicy
	var enabled, guests int
	var raw string
	err := q.QueryRowContext(ctx, `SELECT enabled, include_guests, networks FROM org_network_policies WHERE org_id=?`, tenant).
		Scan(&enabled, &guests, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	var list []orgNetwork
	json.Unmarshal([]byte(raw), &list)
	for _, n := range list {
		if pr, err := netip.ParsePrefix(n.CIDR); err == nil {
			p.prefixes = append(p.prefixes, pr)
		}
	}
	p.enabled, p.includeGuests = enabled == 1, guests == 1
	return p, nil
}

var errNetworkRefused = errf(http.StatusForbidden, codeNetworkRefused,
	"Your organization only allows access from its own networks. Connect from an allowed network, or ask your administrator")

// checkNetwork refuses a signed-in request of an account whose
// organization does not allow the address it comes from.
func (s *Server) checkNetwork(r *http.Request, userID, tenant string) error {
	if tenant == "" || tenant == userID { // an account on its own
		return nil
	}
	p, err := s.networkPolicyOf(r.Context(), tenant)
	if err != nil || !p.enabled {
		return err
	}
	addr, ok := s.clientAddr(r)
	if ok && p.allows(addr) {
		return nil
	}
	if !p.includeGuests {
		var guestOf string
		if err := s.st.DB.QueryRowContext(r.Context(), `SELECT guest_of FROM users WHERE id=?`, userID).Scan(&guestOf); ignoreNoRows(err) != nil {
			return err
		}
		if guestOf != "" {
			return nil
		}
	}
	s.auditNetworkRefusal(r, userID, tenant, addr)
	return errNetworkRefused
}

// storageNetworkCheck applies checkNetwork to the session a storage token
// was issued to. Public-link sessions have no account and pass. A database
// error refuses the transfer rather than let it through.
func (s *Server) storageNetworkCheck(r *http.Request, uid string) error {
	var userID, tenant string
	err := s.st.DB.QueryRowContext(r.Context(), `SELECT s.user_id, u.tenant_id FROM sessions s JOIN users u ON u.id=s.user_id WHERE s.uid=?`, uid).
		Scan(&userID, &tenant)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.checkNetwork(r, userID, tenant)
}

func (s *Server) auditNetworkRefusal(r *http.Request, userID, tenant string, addr netip.Addr) {
	key := userID + "|" + addr.String()
	nc := &s.networks
	nc.mu.Lock()
	if nc.refused == nil {
		nc.refused = map[string]time.Time{}
	}
	if at, ok := nc.refused[key]; ok && time.Since(at) < networkRefusalGap {
		nc.mu.Unlock()
		return
	}
	if len(nc.refused) > 10000 {
		clear(nc.refused)
	}
	nc.refused[key] = time.Now()
	nc.mu.Unlock()
	ctx := context.WithoutCancel(r.Context())
	s.appendAudit(ctx, auditRecord{tenant: tenant, user: userID, action: "auth.network_refused", target: "ip=" + addr.String(), ip: s.clientIP(r)})
}

type orgNetwork struct {
	CIDR  string
	Label string `json:",omitempty"`
}

func (s *Server) orgNetworkRoutes() {
	s.handle("GET /core/v4/organizations/networks", true, s.getOrgNetworks)
	s.handle("PUT /core/v4/organizations/networks", true, s.putOrgNetworks)
}

func (s *Server) orgNetworksJSON(c *ctx, orgID string) (J, error) {
	var enabled, guests int
	var raw string
	var updated int64
	err := s.st.DB.QueryRowContext(c.Context(), `SELECT enabled, include_guests, networks, updated FROM org_network_policies WHERE org_id=?`, orgID).
		Scan(&enabled, &guests, &raw, &updated)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	list := []orgNetwork{}
	if raw != "" {
		json.Unmarshal([]byte(raw), &list)
	}
	ip := ""
	if a, ok := s.clientAddr(c.r); ok {
		ip = a.String()
	}
	return J{"Networks": J{"Enabled": enabled, "IncludeGuests": guests, "Networks": list, "UpdateTime": updated, "YourIP": ip}}, nil
}

// getOrgNetworks serves GET /core/v4/organizations/networks.
func (s *Server) getOrgNetworks(c *ctx) (J, error) {
	org, err := c.requireOrgAdminFor("account.security_policy.read")
	if err != nil {
		return nil, err
	}
	return s.orgNetworksJSON(c, org.id)
}

// parseNetworks checks and normalizes a list: each entry is a CIDR range
// or a single address, at most maxOrgNetworks, no repeats.
func parseNetworks(in []orgNetwork) ([]orgNetwork, []netip.Prefix, error) {
	if len(in) > maxOrgNetworks {
		return nil, nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "At most 100 networks")
	}
	var out []orgNetwork
	var prefixes []netip.Prefix
	seen := map[netip.Prefix]bool{}
	for _, n := range in {
		v := strings.TrimSpace(n.CIDR)
		p, err := netip.ParsePrefix(v)
		if err != nil {
			a, aerr := netip.ParseAddr(v)
			if aerr != nil {
				return nil, nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Not a network: "+v)
			}
			p = netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen())
		}
		p = p.Masked()
		if p.Addr().Is4In6() {
			return nil, nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Write IPv4 networks as IPv4: "+v)
		}
		if p.Bits() == 0 {
			return nil, nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "A network that holds every address allows everyone: "+v)
		}
		if seen[p] {
			continue
		}
		seen[p] = true
		label := strings.TrimSpace(n.Label)
		if len(label) > 100 {
			label = label[:100]
		}
		out = append(out, orgNetwork{CIDR: p.String(), Label: label})
		prefixes = append(prefixes, p)
	}
	return out, prefixes, nil
}

// putOrgNetworks serves PUT /core/v4/organizations/networks with Enabled
// (0 or 1), IncludeGuests (0 or 1) and Networks [{CIDR, Label}].
func (s *Server) putOrgNetworks(c *ctx) (J, error) {
	org, err := c.requireOrgAdminFor("account.security_policy.update")
	if err != nil {
		return nil, err
	}
	var req struct {
		Enabled, IncludeGuests int
		Networks               []orgNetwork
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.Enabled != 0 && req.Enabled != 1 || req.IncludeGuests != 0 && req.IncludeGuests != 1 {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Enabled and IncludeGuests are 0 or 1")
	}
	list, prefixes, err := parseNetworks(req.Networks)
	if err != nil {
		return nil, err
	}
	if req.Enabled == 1 {
		if len(list) == 0 {
			return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Add at least one network before turning the list on")
		}
		addr, ok := s.clientAddr(c.r)
		if !ok || !(networkPolicy{prefixes: prefixes}).allows(addr) {
			return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed,
				"Your current address ("+addr.String()+") is not in the list. Add it, or you would lose access yourself")
		}
	}
	raw, _ := json.Marshal(list)
	if _, err := s.st.DB.ExecContext(c.Context(), `INSERT INTO org_network_policies(org_id,enabled,include_guests,networks,updated,updated_by) VALUES(?,?,?,?,?,?)
		ON CONFLICT(org_id) DO UPDATE SET enabled=excluded.enabled, include_guests=excluded.include_guests, networks=excluded.networks,
		updated=excluded.updated, updated_by=excluded.updated_by`, org.id, req.Enabled, req.IncludeGuests, string(raw), store.Now(), c.userID); err != nil {
		return nil, err
	}
	s.forgetNetworkPolicy(org.id)
	return s.orgNetworksJSON(c, org.id)
}

// adminOrgNetworks lets the operator read and turn off an organization's
// list (an administrator who locked themselves out).
func (a *adminAPI) orgNetworks(r *http.Request) (any, error) {
	id := r.PathValue("id")
	var enabled, guests int
	var raw string
	err := a.s.st.DB.QueryRowContext(r.Context(), `SELECT enabled, include_guests, networks FROM org_network_policies WHERE org_id=?`, id).
		Scan(&enabled, &guests, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return J{"Enabled": 0, "IncludeGuests": 0, "Networks": []orgNetwork{}}, nil
	}
	if err != nil {
		return nil, err
	}
	list := []orgNetwork{}
	json.Unmarshal([]byte(raw), &list)
	return J{"Enabled": enabled, "IncludeGuests": guests, "Networks": list}, nil
}

// disableOrgNetworks turns an organization's list off, keeping it, for
// an organization that locked itself out: DELETE with the operator's
// Password and Code (confirmOperator). Its administrators are emailed.
func (a *adminAPI) disableOrgNetworks(r *http.Request) (any, error) {
	var req operatorConfirm
	if err := decodeConfirm(r, &req); err != nil {
		return nil, err
	}
	if err := a.confirmOperator(r, req); err != nil {
		return nil, err
	}
	id := r.PathValue("id")
	res, err := a.s.st.DB.ExecContext(r.Context(), `UPDATE org_network_policies SET enabled=0, updated=?, updated_by=? WHERE org_id=? AND enabled=1`,
		store.Now(), "operator", id)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, &adminError{http.StatusNotFound, "This organization's network list is not on"}
	}
	a.s.forgetNetworkPolicy(id)
	a.record(r, id, "operator.org_networks_off", "")
	a.s.notifyNetworksOff(context.WithoutCancel(r.Context()), id)
	return J{"Enabled": 0}, nil
}

// notifyNetworksOff emails an organization's administrators that the
// operator turned its list off.
func (s *Server) notifyNetworksOff(ctx context.Context, orgID string) {
	if s.cfg.Mailer == nil {
		return
	}
	admins, err := queryStrings(ctx, s.st.DB, `SELECT a.email FROM org_members m JOIN addresses a ON a.user_id=m.user_id
		WHERE m.org_id=? AND m.role=? AND m.state=? AND a.ord=(SELECT MIN(ord) FROM addresses b WHERE b.user_id=m.user_id)`,
		orgID, memberRoleAdmin, memberStateEnabled)
	if err != nil {
		s.log.Error("network list: administrator addresses", "org", orgID, "err", err)
		return
	}
	var name string
	s.st.DB.QueryRowContext(ctx, `SELECT name FROM organizations WHERE id=?`, orgID).Scan(&name)
	if name == "" {
		name = orgID
	}
	base := s.orgSiteURLOrServer(ctx, orgID)
	link := appURLFrom(base, "account")
	now := s.now()
	for _, addr := range admins {
		addr = publicEmail(addr)
		if !s.outsideAddress(addr, base) {
			continue
		}
		subject, body := orgNetworksOffMail(s.mailLang(s.st.DB, addr, ""), s.brand(), name, now, link)
		s.queueMail(mailNetworksOff, addr, subject, body)
	}
}
