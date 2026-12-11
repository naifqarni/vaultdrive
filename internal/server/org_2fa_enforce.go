package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Enforcing an organization's two-factor requirement (docs/org-2fa.md).
//
// "Require two-factor authentication" (PUT /core/v4/organizations/require2fa)
// used to be a flag the web client read to remind people. Now the server
// holds members to it: once the grace period after the requirement was
// turned on is over, a member it covers (everyone, or administrators only)
// who has neither an authenticator app nor a security key can still sign in
// and use their account settings, to set one up, but every Drive, Calendar,
// Contacts and Mail request is refused, and so are an administrator's
// changes to the organization and the audit log. Accounts that sign in
// through the organization's identity provider are left to the provider's
// own second factor.

const (
	default2FAGraceDays = 14
	max2FAGraceDays     = 90
	twoFAPolicyTTL      = 10 * time.Second
	twoFARefusalGap     = time.Hour // one audit entry per account per hour
)

type twoFAPolicy struct {
	require   int   // 0 none, 1 administrators, 2 everyone
	enforceAt int64 // when the grace period ends
}

type twoFACache struct {
	mu       sync.Mutex
	policies map[string]twoFAEntry
	ok       map[string]time.Time // accounts last found to have a second factor, or exempt
	refused  map[string]time.Time // accounts last audited as refused
}

type twoFAEntry struct {
	p      twoFAPolicy
	loaded time.Time
}

// twoFAGraceDays is the organization's grace period, in days.
func twoFAGraceDays(stored J) int64 {
	if v, ok := stored["_TwoFactorGraceDays"].(float64); ok && v >= 0 {
		return int64(v)
	}
	return default2FAGraceDays
}

func (s *Server) load2FAPolicy(ctx context.Context, tenant string) (twoFAPolicy, error) {
	var raw string
	if err := s.st.DB.QueryRowContext(ctx, `SELECT settings FROM organizations WHERE id=?`, tenant).Scan(&raw); err != nil {
		return twoFAPolicy{}, ignoreNoRows(err)
	}
	stored := J{}
	json.Unmarshal([]byte(raw), &stored)
	req, _ := stored["_TwoFactorRequired"].(float64)
	since, ok := stored["_TwoFactorRequiredSince"].(float64)
	if req == 0 || !ok {
		return twoFAPolicy{}, nil
	}
	return twoFAPolicy{require: int(req), enforceAt: int64(since) + twoFAGraceDays(stored)*86400}, nil
}

func (s *Server) twoFAPolicyOf(ctx context.Context, tenant string) (twoFAPolicy, error) {
	tc := &s.twoFA
	tc.mu.Lock()
	if e, ok := tc.policies[tenant]; ok && time.Since(e.loaded) < twoFAPolicyTTL {
		tc.mu.Unlock()
		return e.p, nil
	}
	tc.mu.Unlock()
	p, err := s.load2FAPolicy(ctx, tenant)
	if err != nil {
		return p, err
	}
	tc.mu.Lock()
	if tc.policies == nil {
		tc.policies = map[string]twoFAEntry{}
	}
	tc.policies[tenant] = twoFAEntry{p, time.Now()}
	tc.mu.Unlock()
	return p, nil
}

func (s *Server) forget2FAPolicy(tenant string) {
	s.twoFA.mu.Lock()
	delete(s.twoFA.policies, tenant)
	// Who was let through depends on the requirement: ask again.
	s.twoFA.ok = nil
	s.twoFA.mu.Unlock()
}

// twoFAOpenPrefixes are the paths a member who still needs a second factor
// may use: signing in and out, and the account settings where it is set up.
var twoFAOpenPrefixes = []string{
	"/auth/", "/core/", "/account/", "/users/", "/keys/", "/kt/", "/feature/", "/settings/",
	"/payments/", "/domains/", "/vpn/", "/tests/", "/members/", "/v4/",
}

// twoFAClosed reports whether a request is out of reach of a member who
// needs a second factor.
func twoFAClosed(method, path string) bool {
	open := false
	for _, p := range twoFAOpenPrefixes {
		if strings.HasPrefix(path, p) {
			open = true
			break
		}
	}
	if !open {
		return true // Drive, Calendar, Contacts, Mail, roles and anything new
	}
	if strings.HasPrefix(path, "/account/organization") {
		return true // the audit log
	}
	admin := strings.HasPrefix(path, "/core/v4/organizations") || strings.HasPrefix(path, "/core/v4/members") ||
		strings.HasPrefix(path, "/members/")
	return admin && method != http.MethodGet
}

var err2FARequired = errf(http.StatusForbidden, codeNotAllowed,
	"Your organization requires two-factor authentication. Set it up in your account settings to continue")

// check2FARequirement refuses a request of a member who must have a second
// factor and does not, once the grace period is over.
func (s *Server) check2FARequirement(c *ctx, userID, tenant string) error {
	if tenant == "" || tenant == userID || !twoFAClosed(c.r.Method, c.r.URL.Path) {
		return nil
	}
	ctx := c.Context()
	p, err := s.twoFAPolicyOf(ctx, tenant)
	if err != nil || p.require == 0 || s.now().Unix() < p.enforceAt {
		return err
	}
	tc := &s.twoFA
	tc.mu.Lock()
	t, ok := tc.ok[userID]
	tc.mu.Unlock()
	if ok && time.Since(t) < twoFAPolicyTTL {
		return nil
	}
	exempt, err := s.twoFAExempt(ctx, userID, tenant, p)
	if err != nil {
		return err
	}
	tc.mu.Lock()
	defer tc.mu.Unlock()
	if len(tc.ok) > 100000 || len(tc.refused) > 100000 { // bound the memory
		tc.ok, tc.refused = nil, nil
	}
	if exempt {
		if tc.ok == nil {
			tc.ok = map[string]time.Time{}
		}
		tc.ok[userID] = time.Now()
		return nil
	}
	if tc.refused == nil {
		tc.refused = map[string]time.Time{}
	}
	if last, seen := tc.refused[userID]; !seen || time.Since(last) >= twoFARefusalGap {
		tc.refused[userID] = time.Now()
		s.auditEvent(c, tenant, "auth.2fa_required_refused", "")
	}
	return err2FARequired
}

// twoFAExempt reports whether the requirement leaves the account alone: it
// is not a member it covers, signs in through the identity provider, or has
// a second factor.
func (s *Server) twoFAExempt(ctx context.Context, userID, tenant string, p twoFAPolicy) (bool, error) {
	var role int
	var sso bool
	err := s.st.DB.QueryRowContext(ctx, `SELECT COALESCE((SELECT role FROM org_members WHERE user_id=?1 AND org_id=?2),0), sso FROM users WHERE id=?1`, userID, tenant).
		Scan(&role, &sso)
	if err != nil {
		return false, ignoreNoRows(err)
	}
	if role == 0 || sso || (p.require == 1 && role != memberRoleAdmin) {
		return true, nil
	}
	enabled, err := s.twoFactorEnabled(userID)
	return enabled != 0, err
}

// twoFAEnforceTime is when the organization's requirement is enforced, for
// the Organization object: nil when nothing is required.
func (s *Server) twoFAEnforceTime(orgID string) any {
	p, err := s.load2FAPolicy(context.Background(), orgID)
	if err != nil || p.require == 0 {
		return nil
	}
	return p.enforceAt
}

// setTwoFAGrace stores the grace period a PUT asked for.
func setTwoFAGrace(st J, days *int64) {
	if days != nil {
		st["_TwoFactorGraceDays"] = *days
	}
}
