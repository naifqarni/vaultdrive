package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Session rules of organizations, and an administrator's view of a
// member's sessions (docs/org-sessions.md).
//
// An organization's administrator decides how long its members stay signed
// in: a session lifetime (hours from sign-in, whatever the client does) and
// an idle timeout (minutes without a request). Until they choose, members
// get the organization default, 24 hours and 1 hour (Config.OrgSessionMaxAge,
// Config.OrgSessionIdleTimeout), the overall and inactivity reauthentication
// timeouts NIST SP 800-63B-4 recommends at AAL2: a person disabled at the
// organization's own identity provider, without SCIM or back-channel logout,
// keeps a session at most that long, since signing in again goes through the
// provider. Zero means the default. Nothing goes past the server's own limits
// (Config.SessionMaxAge, Config.SessionIdleTimeout). A session past either
// ends on its next request or refresh, which then answers 401, and the end is
// written to the organization's audit log.
//
// The administrator can also list a member's sessions (client, sign-in
// time, last use) and sign out one of them, next to the existing "sign out
// of all sessions".

const (
	maxSessionPolicyHours   = 180 * 24 // the server's default lifetime
	minSessionPolicyHours   = 1
	maxSessionIdleMinutes   = 90 * 24 * 60
	minSessionIdleMinutes   = 5
	sessionPolicyTTL        = 10 * time.Second
	sessionLastSeenInterval = time.Minute // how often a session's last use is written

	// The organization default (NIST SP 800-63B-4, AAL2 reauthentication).
	defaultOrgSessionMaxAge = 24 * time.Hour
	defaultOrgSessionIdle   = time.Hour

	// The default for an organization's administrators, whose sessions
	// can change everyone's access: the AAL3 reauthentication timeouts of
	// NIST SP 800-63B-4 (12 hours, 15 minutes of inactivity), which OWASP's
	// session guidance also gives for high-value accounts. Never longer
	// than the members' rule.
	defaultOrgAdminSessionMaxAge = 12 * time.Hour
	defaultOrgAdminSessionIdle   = 15 * time.Minute
)

// orgSessionDefaults are the lifetime and idle timeout of an organization's
// sessions while its administrator has not chosen: Config.OrgSessionMaxAge
// and Config.OrgSessionIdleTimeout, 24 hours and 1 hour when zero. A negative
// value leaves the server's limit.
func (s *Server) orgSessionDefaults() (maxAge, idle time.Duration) {
	maxAge, idle = defaultOrgSessionMaxAge, defaultOrgSessionIdle
	if d := s.cfg.OrgSessionMaxAge; d != 0 {
		maxAge = d
	}
	if d := s.cfg.OrgSessionIdleTimeout; d != 0 {
		idle = d
	}
	if server := s.sessionMaxAge(); maxAge < 0 || maxAge > server {
		maxAge = server
	}
	if server := s.sessionIdle(); idle < 0 || idle > server {
		idle = server
	}
	return maxAge, idle
}

type orgSessionPolicy struct {
	maxAgeHours int64
	idleMinutes int64
	updated     int64
	updatedBy   string

	// Device and session controls (org_session_limits.go).
	maxWeb, maxDevice int64 // sign-ins at once; 0: no limit
	endNeedsSession   bool  // only signed-in sessions may end others
	adminMaxAgeHours  int64 // 0: the default
	adminIdleMinutes  int64
}

type sessionPolicyCache struct {
	mu       sync.Mutex
	policies map[string]sessionPolicyEntry
}

type sessionPolicyEntry struct {
	p      orgSessionPolicy
	loaded time.Time
}

// sessionPolicyOf is the tenant's session rules, from a cache that lives a
// few seconds so that most requests cost no query.
func (s *Server) sessionPolicyOf(ctx context.Context, tenant string) (orgSessionPolicy, error) {
	pc := &s.sessionPolicies
	pc.mu.Lock()
	if e, ok := pc.policies[tenant]; ok && time.Since(e.loaded) < sessionPolicyTTL {
		pc.mu.Unlock()
		return e.p, nil
	}
	pc.mu.Unlock()
	p, err := loadSessionPolicy(ctx, s.st.DB, tenant)
	if err != nil {
		return p, err
	}
	pc.mu.Lock()
	if pc.policies == nil {
		pc.policies = map[string]sessionPolicyEntry{}
	}
	pc.policies[tenant] = sessionPolicyEntry{p, time.Now()}
	pc.mu.Unlock()
	return p, nil
}

// forgetSessionPolicy drops the organization's session rules here and on
// every other server (cache_sync.go).
func (s *Server) forgetSessionPolicy(tenant string) {
	s.dropSessionPolicy(tenant)
	s.announceCacheDrop(cacheSession, tenant)
}

func (s *Server) dropSessionPolicy(tenant string) {
	s.sessionPolicies.mu.Lock()
	delete(s.sessionPolicies.policies, tenant)
	s.sessionPolicies.mu.Unlock()
}

type rowQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func loadSessionPolicy(ctx context.Context, q store.Querier, tenant string) (orgSessionPolicy, error) {
	r, err := store.GetSessionPolicy(ctx, q, tenant)
	if err != nil {
		return orgSessionPolicy{}, err
	}
	return orgSessionPolicy{maxAgeHours: r.MaxAgeHours, idleMinutes: r.IdleMinutes, updated: r.Updated, updatedBy: r.UpdatedBy,
		maxWeb: r.MaxWeb, maxDevice: r.MaxDevice, endNeedsSession: r.EndNeedsSession,
		adminMaxAgeHours: r.AdminMaxAgeHours, adminIdleMinutes: r.AdminIdleMinutes}, nil
}

// sessionLimits are the lifetime and idle timeout that apply to a session
// of an organization's member: the organization's choice, or the default
// when it has made none, never past the server's. An administrator's
// (Member.Role 2) are their own rule, or its default, and never longer
// than the members'.
func (s *Server) sessionLimits(p orgSessionPolicy, admin bool) (maxAge, idle time.Duration) {
	maxAge, idle = s.orgSessionDefaults()
	if d := time.Duration(p.maxAgeHours) * time.Hour; d > 0 {
		maxAge = min(d, s.sessionMaxAge())
	}
	if d := time.Duration(p.idleMinutes) * time.Minute; d > 0 {
		idle = min(d, s.sessionIdle())
	}
	if admin {
		adminMaxAge, adminIdle := s.orgAdminSessionDefaults()
		if d := time.Duration(p.adminMaxAgeHours) * time.Hour; d > 0 {
			adminMaxAge = d
		}
		if d := time.Duration(p.adminIdleMinutes) * time.Minute; d > 0 {
			adminIdle = d
		}
		if adminMaxAge > 0 {
			maxAge = min(maxAge, adminMaxAge)
		}
		if adminIdle > 0 {
			idle = min(idle, adminIdle)
		}
	}
	return maxAge, idle
}

// orgAdminSessionDefaults are the lifetime and idle timeout of an
// organization's administrators while it has not chosen its own:
// Config.OrgAdminMaxAge and Config.OrgAdminIdleTimeout, 12
// hours and 15 minutes when zero. A negative value, returned as 0, leaves
// the members' rule.
func (s *Server) orgAdminSessionDefaults() (maxAge, idle time.Duration) {
	maxAge, idle = defaultOrgAdminSessionMaxAge, defaultOrgAdminSessionIdle
	if d := s.cfg.OrgAdminMaxAge; d != 0 {
		maxAge = max(d, 0)
	}
	if d := s.cfg.OrgAdminIdleTimeout; d != 0 {
		idle = max(d, 0)
	}
	return maxAge, idle
}

// sessionState is what authenticate reads of a session for its rules.
type sessionState struct {
	created, lastSeen, rotatedAt int64
}

// checkSessionPolicy ends a session that the organization's rules have
// expired, and writes when it was last used. It returns the error the
// request gets, if any.
func (s *Server) checkSessionPolicy(c *ctx, uid, userID, tenant string, role int, st sessionState) error {
	now := s.now()
	if tenant != "" && tenant != userID {
		p, err := s.sessionPolicyOf(c.Context(), tenant)
		if err != nil {
			return err
		}
		if maxAge, idle := s.sessionLimits(p, role == memberRoleAdmin); maxAge < s.sessionMaxAge() || idle < s.sessionIdle() {
			var reason string
			switch {
			case time.Unix(st.created, 0).Add(maxAge).Before(now):
				reason = "lifetime"
			case time.Unix(max(st.created, st.rotatedAt, st.lastSeen), 0).Add(idle).Before(now):
				reason = "idle"
			}
			if reason != "" {
				s.m.sessionsEnded.With("org_" + reason).Inc()
				if err := s.endSession(c, uid, false); err != nil {
					return err
				}
				c.userID, c.uid = userID, uid
				s.auditEvent(c, tenant, "auth.session_policy_end", "reason="+reason)
				c.userID, c.uid = "", ""
				return errf(http.StatusUnauthorized, 401, "Invalid access token")
			}
		}
	}
	if now.Unix()-st.lastSeen >= int64(sessionLastSeenInterval/time.Second) {
		if err := store.TouchSession(c.Context(), s.st.DB, uid, now.Unix()); err != nil {
			s.log.Warn("session last seen", "err", err)
		}
	}
	return nil
}

// refreshLimits are the limits a refresh of the session applies, read in
// the refresh's transaction.
func (s *Server) refreshLimits(ctx context.Context, tx *sql.Tx, table, uid string) (maxAge, idle time.Duration, lastSeen int64, err error) {
	maxAge, idle = s.sessionMaxAge(), s.sessionIdle()
	if table != "sessions" {
		return maxAge, idle, 0, nil
	}
	f, err := store.GetRefreshFacts(ctx, tx, uid)
	tenant, userID, role := f.Tenant, f.UserID, f.Role
	lastSeen = f.LastSeen
	if f.ByAdmin {
		role = memberRoleAdmin // the administrator's session, as in authenticate
	}
	if errors.Is(err, sql.ErrNoRows) {
		return maxAge, idle, 0, nil
	}
	if err != nil || tenant == "" || tenant == userID {
		return maxAge, idle, lastSeen, err
	}
	p, err := loadSessionPolicy(ctx, tx, tenant)
	if err != nil {
		return maxAge, idle, lastSeen, err
	}
	maxAge, idle = s.sessionLimits(p, role == memberRoleAdmin)
	return maxAge, idle, lastSeen, nil
}

func (s *Server) orgSessionRoutes() {
	s.handle("GET /core/v4/organizations/session-policy", true, s.getSessionPolicy)
	s.handle("PUT /core/v4/organizations/session-policy", true, s.putSessionPolicy)
	for _, p := range []string{"/members", "/core/v4/members"} {
		s.handle("GET "+p+"/{id}/sessions", true, s.listMemberSessions)
		s.handle("DELETE "+p+"/{id}/sessions/{uid}", true, s.revokeMemberSession)
	}
}

func sessionPolicyJSON(p orgSessionPolicy, s *Server) J {
	maxAge, idle := s.sessionMaxAge(), s.sessionIdle()
	defMaxAge, defIdle := s.orgSessionDefaults()
	effMaxAge, effIdle := s.sessionLimits(p, false)
	defAdminMaxAge, defAdminIdle := s.orgAdminSessionDefaults()
	effAdminMaxAge, effAdminIdle := s.sessionLimits(p, true)
	return J{
		"MaxSessionHours":             p.maxAgeHours,
		"IdleTimeoutMinutes":          p.idleMinutes,
		"DefaultMaxSessionHours":      int64(defMaxAge / time.Hour),
		"DefaultIdleTimeoutMinutes":   int64(defIdle / time.Minute),
		"EffectiveMaxSessionHours":    int64(effMaxAge / time.Hour),
		"EffectiveIdleTimeoutMinutes": int64(effIdle / time.Minute),
		"ServerMaxSessionHours":       int64(maxAge / time.Hour),
		"ServerIdleTimeoutMinutes":    int64(idle / time.Minute), // the unit of IdleTimeoutMinutes
		"UpdateTime":                  p.updated,

		// Administrators (Member.Role 2): never longer than the above.
		"AdminMaxSessionHours":             p.adminMaxAgeHours,
		"AdminIdleTimeoutMinutes":          p.adminIdleMinutes,
		"DefaultAdminMaxSessionHours":      int64(defAdminMaxAge / time.Hour),
		"DefaultAdminIdleTimeoutMinutes":   int64(defAdminIdle / time.Minute),
		"EffectiveAdminMaxSessionHours":    int64(effAdminMaxAge / time.Hour),
		"EffectiveAdminIdleTimeoutMinutes": int64(effAdminIdle / time.Minute),

		// How many browsers and devices one person may be signed in on at
		// once (org_session_limits.go); 0 for no limit.
		"MaxBrowserSessions":       p.maxWeb,
		"MaxDeviceSessions":        p.maxDevice,
		"OnlySignedInMayEndOthers": boolInt(p.endNeedsSession),
	}
}

func (s *Server) getSessionPolicy(c *ctx) (J, error) {
	m, err := c.requireOrgAdminFor("account.security_policy.read")
	if err != nil {
		return nil, err
	}
	p, err := loadSessionPolicy(c.Context(), s.st.DB, m.id)
	if err != nil {
		return nil, err
	}
	return J{"SessionPolicy": sessionPolicyJSON(p, s)}, nil
}

func (s *Server) putSessionPolicy(c *ctx) (J, error) {
	var req struct {
		MaxSessionHours, IdleTimeoutMinutes           *int64
		AdminMaxSessionHours, AdminIdleTimeoutMinutes *int64
		MaxBrowserSessions, MaxDeviceSessions         *int64
		OnlySignedInMayEndOthers                      *int
	}
	if err := c.body(&req); err != nil {
		return nil, errBadInput
	}
	if req.MaxSessionHours == nil && req.IdleTimeoutMinutes == nil && req.AdminMaxSessionHours == nil && req.AdminIdleTimeoutMinutes == nil &&
		req.MaxBrowserSessions == nil && req.MaxDeviceSessions == nil && req.OnlySignedInMayEndOthers == nil {
		return nil, errBadInput
	}
	m, err := c.requireOrgAdminFor("account.security_policy.update")
	if err != nil {
		return nil, err
	}
	p, err := loadSessionPolicy(c.Context(), s.st.DB, m.id)
	if err != nil {
		return nil, err
	}
	hours := func(v *int64, dst *int64, what string) error {
		if v == nil {
			return nil
		}
		if *v != 0 && (*v < minSessionPolicyHours || *v > maxSessionPolicyHours) {
			return errf(http.StatusUnprocessableEntity, codeInvalidValue, what+" must be between 1 hour and 180 days, or 0 for the default")
		}
		*dst = *v
		return nil
	}
	minutes := func(v *int64, dst *int64, what string) error {
		if v == nil {
			return nil
		}
		if *v != 0 && (*v < minSessionIdleMinutes || *v > maxSessionIdleMinutes) {
			return errf(http.StatusUnprocessableEntity, codeInvalidValue, what+" must be between 5 minutes and 90 days, or 0 for the default")
		}
		*dst = *v
		return nil
	}
	count := func(v *int64, dst *int64) error {
		if v == nil {
			return nil
		}
		if *v < 0 || *v > maxSessionLimit {
			return errf(http.StatusUnprocessableEntity, codeInvalidValue, fmt.Sprintf("A limit must be between 1 and %d, or 0 for none", maxSessionLimit))
		}
		*dst = *v
		return nil
	}
	for _, err := range []error{
		hours(req.MaxSessionHours, &p.maxAgeHours, "Session lifetime"),
		minutes(req.IdleTimeoutMinutes, &p.idleMinutes, "Idle timeout"),
		hours(req.AdminMaxSessionHours, &p.adminMaxAgeHours, "Administrators' session lifetime"),
		minutes(req.AdminIdleTimeoutMinutes, &p.adminIdleMinutes, "Administrators' idle timeout"),
		count(req.MaxBrowserSessions, &p.maxWeb),
		count(req.MaxDeviceSessions, &p.maxDevice),
	} {
		if err != nil {
			return nil, err
		}
	}
	if v := req.OnlySignedInMayEndOthers; v != nil {
		if *v != 0 && *v != 1 {
			return nil, errBadInput
		}
		p.endNeedsSession = *v == 1
	}
	p.updated, p.updatedBy = store.Now(), c.userID
	if err := store.PutSessionPolicy(c.Context(), s.st.DB, m.id, store.SessionPolicy{MaxAgeHours: p.maxAgeHours, IdleMinutes: p.idleMinutes,
		Updated: p.updated, UpdatedBy: p.updatedBy, MaxWeb: p.maxWeb, MaxDevice: p.maxDevice, EndNeedsSession: p.endNeedsSession,
		AdminMaxAgeHours: p.adminMaxAgeHours, AdminIdleMinutes: p.adminIdleMinutes}); err != nil {
		return nil, err
	}
	s.forgetSessionPolicy(m.id)
	return J{"SessionPolicy": sessionPolicyJSON(p, s)}, nil
}

// listMemberSessions lists a member's sessions for an administrator of the
// organization.
func (s *Server) listMemberSessions(c *ctx) (J, error) {
	_, r, err := c.memberOf(c.r.PathValue("id"), true)
	if err != nil {
		return nil, err
	}
	out := []J{}
	if !r.userID.Valid {
		return J{"Sessions": out}, nil
	}
	sessions, err := store.AccountSessions(c.Context(), s.st.DB, r.userID.String)
	if err != nil {
		return nil, err
	}
	for _, a := range sessions {
		uid, parent, appVersion := a.UID, a.Parent, a.AppVersion
		created, lastSeen, rotated := a.Created, a.LastSeen, a.Rotated
		clientID, name := clientName(s.brand(), appVersion)
		revocable := 1
		if uid == c.uid {
			revocable = 0 // the administrator's own session: sign out instead
		}
		out = append(out, J{
			"UID": uid, "CreateTime": created, "LastUsedTime": max(created, rotated, lastSeen),
			"ClientID": clientID, "LocalizedClientName": name, "MemberID": r.id,
			"Revocable": revocable, "Current": uid == c.uid, "ParentUID": nilIfEmpty(parent),
		})
	}
	return J{"Sessions": out}, nil
}

// revokeMemberSession signs a member out of one session.
func (s *Server) revokeMemberSession(c *ctx) (J, error) {
	_, r, err := c.memberOf(c.r.PathValue("id"), true)
	if err != nil {
		return nil, err
	}
	uid := c.r.PathValue("uid")
	notFound := errf(http.StatusUnprocessableEntity, codeNotExists, "Session not found")
	if !r.userID.Valid || uid == c.uid {
		return nil, notFound
	}
	// The whole sign-in: the browser or device, with every app it opened.
	// uid is one of its sessions, or the sign-in's ID from the sign-ins
	// list (its first session, which may have ended before its apps).
	if found, err := s.endSignInOf(c.Context(), r.userID.String, uid, c.uid); err != nil {
		return nil, err
	} else if !found {
		return nil, notFound
	}
	s.m.sessionsEnded.With("revoked").Inc()
	return J{}, nil
}

// endSessionsOpenedAsMembers ends the sessions an administrator opened as
// members of their organization ("access account", authAsMember), and the
// sessions forked from those. It runs when the administrator stops being
// one who may do that (demoted, their Owner role removed, disabled,
// removed, leaving) and whenever all their own sessions end: such a
// session is the administrator's, not the member's, and must not outlive
// the rights it was opened with.
func endSessionsOpenedAsMembers(tx querier, adminUserID string) error {
	// admin_user_id finds them even after the administrator's own session,
	// their parent, ended by itself; the parent finds the ones opened
	// before that column was kept.
	return endSessionTrees(tx, store.SessionsOpenedAsMembersBy, adminUserID)
}

// endAdminSessionsOf ends the sessions administrators opened as this
// member (authAsMember), with their forks: when the member becomes
// private, nobody may be signed in as them any more.
func endAdminSessionsOf(tx querier, memberUserID string) error {
	return endSessionTrees(tx, store.AdminSessionsAs, memberUserID)
}

// endSessionTrees ends the sessions list finds for userID and every
// session forked from them.
func endSessionTrees(tx querier, list func(context.Context, store.Querier, string) ([]string, error), userID string) error {
	cx := context.TODO()
	ended, err := list(cx, tx, userID)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for i := 0; i < len(ended); i++ {
		if seen[ended[i]] {
			continue
		}
		seen[ended[i]] = true
		forks, err := store.ForkedSessions(cx, tx, ended[i])
		if err != nil {
			return err
		}
		ended = append(ended, forks...)
	}
	for u := range seen {
		if err := store.DeleteSession(cx, tx, u); err != nil {
			return err
		}
	}
	return nil
}
