package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Enforcing an organization's two-factor requirement
// (PUT /core/v4/organizations/require2fa, org_admin.go).
//
// The requirement covers the organization's administrators (Require 1) or
// everyone in it (Require 2). A member it covers has a grace period (the
// organization's own, GracePeriodDays, or else the server's
// -two-factor-grace), from the time the requirement was switched on or
// widened to everyone, or from the time they joined, whichever is later,
// during which their sessions are full ones. Narrowing the requirement, or
// setting it again, keeps the running grace period. After it,
// a session of a member with no second factor is an enroll-only session:
// it can read their account and settings, set up an authenticator app or a
// security key, and sign out, and nothing else. It becomes a full session
// on its next request once a factor is set up.
//
// With the organization setting TwoFactorLockout (off by default), members
// are locked out instead once their grace period is over: they cannot sign
// in with their password, and their sessions can only sign out, until an
// administrator gives them a new grace period
// (PUT /core/v4/members/{id}/2fa-grace) or the operator does
// (vaultdrive user 2fa-grace).
//
// This is worked out on every request from the session's user, not stored
// with the session, so it reaches every way a session comes to be (password
// sign-in, forks, invitation links, a recovery-phrase reset, sessions that
// were already signed in when the requirement was switched on) and every
// way a factor goes away again. A refused request is written to the
// organization's audit log (auth.2fa_required_refused), at most once an
// hour for each account.
//
// Two kinds of session are not covered:
//   - Members who sign in through the organization's identity provider
//     (idp_oidc_signin.go). The provider is the whole sign-in and the server has no
//     second factor of its own for them; the organization requires
//     multi-factor sign-in at its provider.
//   - Sessions an administrator opens as a managed member (authAsMember):
//     the administrator's own session, under the requirement itself, is
//     what signs them in.

const (
	// limitTwoFactorSetup is the session limit of a member who must set up
	// a second factor before going on.
	limitTwoFactorSetup = "twofactor_setup"

	// limitTwoFactorLocked is the session limit of a member locked out
	// under TwoFactorLockout: they may only sign out.
	limitTwoFactorLocked = "twofactor_locked"

	defaultTwoFactorGrace = 14 * 24 * time.Hour
	// maxTwoFactorGraceDays is the longest grace period an organization
	// may set for itself (GracePeriodDays).
	maxTwoFactorGraceDays = 90
	// minTwoFactorRegrace is the shortest grace period an administrator's
	// new grace period gives, even on a server with none.
	minTwoFactorRegrace = 24 * time.Hour

	// twoFactorRefusalGap is how often a refused request of one account is
	// written to the audit log, and maxTwoFactorRefusals how many accounts
	// are remembered for it.
	twoFactorRefusalGap  = time.Hour
	maxTwoFactorRefusals = 10000

	twoFactorSetupText  = "Your organization requires two-factor authentication. Set it up in your account's security settings to continue"
	twoFactorLockedText = "Your organization requires two-factor authentication, and the time to set it up has passed. Ask an administrator of your organization to let you set it up"
)

// twoFactorSetupRoutes are the routes besides GET requests (see
// twoFactorSetupAllows) that an enroll-only session may call.
var twoFactorSetupRoutes = map[string]bool{
	// Signing out, and storing the session in the browser's cookies.
	"DELETE /auth/v4":            true,
	"DELETE /core/v4/auth":       true,
	"POST /auth/v4/cookies":      true,
	"POST /core/v4/auth/cookies": true,
	// The browser's key for its own saved session: without it the Account
	// app can't keep the session past a reload, and the member is sent
	// back to sign in before they can set anything up.
	"PUT /auth/v4/sessions/local/key": true,
	// The password proof that setting up a factor asks for, inline or, as
	// the web apps do, beforehand as an unlock (account_password.go).
	"POST /auth/v4/info":          true,
	"POST /core/v4/auth/info":     true,
	"PUT /core/v4/users/unlock":   true,
	"PUT /core/v4/users/password": true, // the unlock, not a password change
	// Setting up the factor.
	"POST /core/v4/settings/2fa/totp":     true,
	"POST /core/v4/settings/2fa/register": true,
	// An invited member's first password and keys (org_member_invite.go).
	"POST /core/v4/keys/setup": true,
	"POST /keys/setup":         true,
	// Opening the other apps: their sessions are enroll-only too, and show
	// why their calls are refused.
	"POST /auth/v4/sessions/forks": true,
}

// twoFactorSetupReadPrefixes are where an enroll-only session may read: the
// account and its settings, which the Account app loads before it shows
// the security page. Files, calendars, contacts and the organization's
// administration stay out of reach.
var twoFactorSetupReadPrefixes = []string{"/core/", "/auth/", "/account/", "/feature/", "/payments/"}

var twoFactorSetupReadDenied = []string{"/core/v4/organizations/", "/core/v4/members", "/account/organization"}

func twoFactorSetupAllows(method, path string) bool {
	if twoFactorSetupRoutes[method+" "+path] {
		return true
	}
	if method != http.MethodGet {
		return false
	}
	if path == "/core/v4/members/me" {
		return true
	}
	for _, p := range twoFactorSetupReadDenied {
		if strings.HasPrefix(path, p) {
			return false
		}
	}
	for _, p := range twoFactorSetupReadPrefixes {
		if strings.HasPrefix(path, p) {
			return true
		}
	}
	return false
}

// twoFactorGrace is the server's grace period: how long a member the
// requirement covers may go on without a second factor, in an organization
// that has not set its own.
func (s *Server) twoFactorGrace() time.Duration {
	switch {
	case s.cfg.TwoFactorGrace < 0:
		return 0
	case s.cfg.TwoFactorGrace == 0:
		return defaultTwoFactorGrace
	}
	return s.cfg.TwoFactorGrace
}

// orgTwoFactor is the requirement kept in an organization's settings JSON.
type orgTwoFactor struct {
	req     int   // 0 none, 1 administrators, 2 everyone
	since   int64 // when the running grace period started
	lockout bool  // TwoFactorLockout: lock members out after their grace period
	// graceDays is the organization's own grace period, in days, or -1
	// for the server's (-two-factor-grace).
	graceDays int64
}

// orgTwoFactorOf reads the requirement from an organization's decoded
// settings.
func orgTwoFactorOf(stored J) orgTwoFactor {
	r, _ := stored["_TwoFactorRequired"].(float64)
	sc, ok := stored["_TwoFactorRequiredSince"].(float64)
	if r == 0 || !ok {
		return orgTwoFactor{graceDays: -1}
	}
	o := orgTwoFactor{req: int(r), since: int64(sc), graceDays: -1}
	o.lockout, _ = stored["TwoFactorLockout"].(bool)
	if d, ok := stored["_TwoFactorGraceDays"].(float64); ok && d >= 0 {
		o.graceDays = int64(d)
	}
	return o
}

// orgTwoFactorSetting reads the requirement from an organization's
// settings JSON. Settings that name a requirement but cannot be read are
// taken as requiring it of everyone (without lock-out), never as no
// requirement: the server writes this JSON itself, so only a damaged row
// gets here, and it must not switch the requirement off.
func orgTwoFactorSetting(settings string) orgTwoFactor {
	if !strings.Contains(settings, "_TwoFactorRequired") {
		return orgTwoFactor{graceDays: -1}
	}
	stored := J{}
	if err := json.Unmarshal([]byte(settings), &stored); err != nil {
		return orgTwoFactor{req: 2, graceDays: -1}
	}
	return orgTwoFactorOf(stored)
}

// orgGrace is the grace period of an organization: its own, or the
// server's.
func (s *Server) orgGrace(o orgTwoFactor) time.Duration {
	if o.graceDays >= 0 {
		return time.Duration(o.graceDays) * 24 * time.Hour
	}
	return s.twoFactorGrace()
}

// twoFactorDeadline is when a member with role, who joined at
// memberCreated and was last given a new grace period at graceFrom (0 for
// never), must have a second factor under the organization's requirement
// o. It reports false when the requirement does not cover them.
func (s *Server) twoFactorDeadline(o orgTwoFactor, role int, memberCreated, graceFrom int64) (int64, bool) {
	covered := o.req == 2 || (o.req == 1 && role == memberRoleAdmin)
	if !covered {
		return 0, false
	}
	grace := s.orgGrace(o)
	deadline := max(o.since, memberCreated) + int64(grace/time.Second)
	// Someone who joins once the requirement is on gets at least a day,
	// whatever the grace period: an invitee sets up their password and keys
	// before they can add a second factor, and with no grace at all they
	// could not finish joining.
	if memberCreated > o.since {
		deadline = max(deadline, memberCreated+int64(minTwoFactorRegrace/time.Second))
	}
	if graceFrom > 0 {
		deadline = max(deadline, graceFrom+int64(max(grace, minTwoFactorRegrace)/time.Second))
	}
	return deadline, true
}

// twoFactorPolicyRow is what authenticate reads, in its one query, about
// the session user's organization.
type twoFactorPolicyRow struct {
	sso           bool
	role          int
	memberCreated int64
	graceFrom     int64
	// reset is when someone else removed the member's second factors
	// (twofactor_reset.go), 0 for never.
	reset       int64
	orgSettings string
}

// twoFactorPolicyColumns are the columns of a twoFactorPolicyRow, from users
// u, org_members m and organizations o joined as in twoFactorPolicyOf.
const twoFactorPolicyColumns = `u.sso, COALESCE(m.role,0), COALESCE(m.created,0), COALESCE(m.two_factor_grace_from,0), COALESCE(m.two_factor_reset,0), COALESCE(o.settings,'')`

func (p *twoFactorPolicyRow) dest() []any {
	return []any{&p.sso, &p.role, &p.memberCreated, &p.graceFrom, &p.reset, &p.orgSettings}
}

// twoFactorLimit is the limit the organization's requirement puts on a
// session, uid, of userID that has no other limit: "", the enroll-only
// limit, or the locked-out one. uid is "" for a sign-in that has no session
// yet.
func (s *Server) twoFactorLimit(ctx context.Context, uid, userID string, p twoFactorPolicyRow) (string, error) {
	if p.sso {
		return "", nil
	}
	o := orgTwoFactorSetting(p.orgSettings)
	deadline, covered := s.twoFactorDeadline(o, p.role, p.memberCreated, p.graceFrom)
	// A member whose factors someone else removed must set up a new one
	// before anything else, grace period or not: whoever signs in with the
	// password alone gets no more than that.
	// It holds for the organization's grace period from the reset (at
	// least a day), and only for a reset made while the requirement was
	// on: after that, or for an older reset, the usual rules apply.
	afterReset := covered && p.reset > 0 && p.reset >= o.since &&
		s.now().Unix() < p.reset+int64(max(s.orgGrace(o), minTwoFactorRegrace)/time.Second)
	if !covered || (!afterReset && s.now().Unix() < deadline) {
		return "", nil
	}
	enabled, err := s.twoFactorEnabled(userID)
	if err != nil || enabled != 0 {
		return "", err
	}
	// An administrator's session as a managed member is a child of a
	// session of another user.
	if uid != "" {
		var parentUser string
		if err := s.st.DB.QueryRowContext(ctx, `SELECT p.user_id FROM session_info i JOIN sessions p ON p.uid=i.parent_uid WHERE i.uid=?`, uid).Scan(&parentUser); ignoreNoRows(err) != nil {
			return "", err
		}
		if parentUser != "" && parentUser != userID {
			return "", nil
		}
	}
	// Not locked out after a reset either: setting up the new factor is
	// what the reset was for.
	if o.lockout && !afterReset {
		return limitTwoFactorLocked, nil
	}
	return limitTwoFactorSetup, nil
}

// twoFactorPolicyOf reads the policy row of a user, for callers other than
// authenticate. An unknown user has the empty row (no requirement); a
// database error is returned, so that no caller reads a failed read as "no
// requirement" and lets a locked-out member through.
func (s *Server) twoFactorPolicyOf(ctx context.Context, userID string) (twoFactorPolicyRow, error) {
	var p twoFactorPolicyRow
	err := s.st.DB.QueryRowContext(ctx, `SELECT `+twoFactorPolicyColumns+`
		FROM users u LEFT JOIN org_members m ON m.user_id=u.id AND m.state=1 LEFT JOIN organizations o ON o.id=m.org_id
		WHERE u.id=?`, userID).Scan(p.dest()...)
	if errors.Is(err, sql.ErrNoRows) {
		return twoFactorPolicyRow{}, nil
	}
	return p, err
}

// effectiveLimit is the limit of a session as authenticate sees it: the
// stored one, or the one the requirement gives.
func (s *Server) effectiveLimit(ctx context.Context, uid string) (string, error) {
	if kind, err := s.sessionLimit(uid); err != nil || kind != "" {
		return kind, err
	}
	var userID string
	if err := s.st.DB.QueryRowContext(ctx, `SELECT user_id FROM sessions WHERE uid=?`, uid).Scan(&userID); ignoreNoRows(err) != nil {
		return "", err
	}
	if userID == "" {
		return "", nil
	}
	p, err := s.twoFactorPolicyOf(ctx, userID)
	if err != nil {
		return "", err
	}
	return s.twoFactorLimit(ctx, uid, userID, p)
}

// orgTwoFactorJSON is TwoFactorRequired and TwoFactorGracePeriod of the
// Organization object: the requirement, and how many seconds are left
// before it is enforced for those who were members when it was set.
func (s *Server) orgTwoFactorJSON(orgID string) (int, any) {
	o := s.twoFactorRequired(orgID)
	if o.req == 0 {
		return 0, nil
	}
	left := o.since + int64(s.orgGrace(o)/time.Second) - s.now().Unix()
	return o.req, max(left, 0)
}

// resetMemberTwoFactorGrace gives a member a new grace period to set up a
// second factor: the organization's grace period (its own, or the
// server's) from now, and at least a day. It is how an administrator lets in a member who was locked out.
func (s *Server) resetMemberTwoFactorGrace(c *ctx) (J, error) {
	return s.updateOrgMember(c, func(tx *sql.Tx, org orgMembership, r memberRow) error {
		if !r.userID.Valid {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "This user has not joined yet")
		}
		// Not one's own: an administrator could otherwise put off the
		// requirement for themselves for ever, one grace period at a time.
		if r.id == org.memberID {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "Another administrator has to give you a new grace period")
		}
		_, err := tx.Exec(`UPDATE org_members SET two_factor_grace_from=? WHERE id=?`, s.now().Unix(), r.id)
		return err
	})
}

// checkTwoFactorLockout refuses to switch TwoFactorLockout on for an
// administrator who has no second factor, who would lock themselves out.
func (s *Server) checkTwoFactorLockout(c *ctx, on bool) error {
	if !on {
		return nil
	}
	enabled, err := s.twoFactorEnabled(c.userID)
	if err != nil {
		return err
	}
	if enabled == 0 {
		return errf(http.StatusUnprocessableEntity, codeNotAllowed, "Set up two-factor authentication for your own account first")
	}
	return nil
}

// twoFactorRefusals remembers when a refused request of each account was
// last written to the audit log.
type twoFactorRefusals struct {
	mu   sync.Mutex
	last map[string]time.Time
}

// auditTwoFactorRefusal writes to the audit log of the session user's
// organization that a request was refused because the organization
// requires a second factor: at most once an hour for each account, so that
// an app that retries does not fill the log. It is called only for a
// refused request, and what it remembers is kept in memory, per node.
func (s *Server) auditTwoFactorRefusal(c *ctx) {
	now := s.now()
	r := &s.twoFactorRefused
	r.mu.Lock()
	if last, ok := r.last[c.userID]; ok && now.Sub(last) < twoFactorRefusalGap {
		r.mu.Unlock()
		return
	}
	if len(r.last) >= maxTwoFactorRefusals {
		for id, t := range r.last {
			if now.Sub(t) >= twoFactorRefusalGap {
				delete(r.last, id)
			}
		}
	}
	if r.last == nil || len(r.last) >= maxTwoFactorRefusals {
		r.last = map[string]time.Time{}
	}
	r.last[c.userID] = now
	r.mu.Unlock()
	s.auditEvent(c, c.tenantID, "auth.2fa_required_refused", "")
}

// GrantTwoFactorGrace gives an organization member a new grace period to
// set up a second factor. It is the operator's way in for a member locked
// out with nobody to let them in, such as the organization's only
// administrator.
func GrantTwoFactorGrace(st *store.Store, userName string) error {
	var userID, orgID string
	err := st.Tx(func(tx *sql.Tx) error {
		if err := tx.QueryRow(`SELECT m.user_id, m.org_id FROM org_members m JOIN users u ON u.id=m.user_id WHERE u.name=?`, userName).Scan(&userID, &orgID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("no organization member %q", userName)
			}
			return err
		}
		if _, err := tx.Exec(`UPDATE org_members SET two_factor_grace_from=? WHERE user_id=?`, time.Now().Unix(), userID); err != nil {
			return err
		}
		return appendAuditTx(tx, auditRecord{tenant: orgID, user: "operator", action: "operator.member_2fa_grace", target: "user=" + userID})
	})
	if err != nil {
		return err
	}
	return logCLIAction(st, orgID, "operator.member_2fa_grace", "user="+userID)
}
