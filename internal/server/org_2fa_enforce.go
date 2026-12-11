package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// Enforcing an organization's two-factor requirement
// (PUT /core/v4/organizations/require2fa, org_admin.go).
//
// The requirement covers the organization's administrators (Require 1) or
// everyone in it (Require 2). A member it covers has a grace period, from
// the time the requirement was switched on or from the time they joined,
// whichever is later, during which their sessions are full ones. After it,
// a session of a member with no second factor is an enroll-only session:
// it can read their account and settings, set up an authenticator app or a
// security key, and sign out, and nothing else. It becomes a full session
// on its next request once a factor is set up.
//
// This is worked out on every request from the session's user, not stored
// with the session, so it reaches every way a session comes to be (password
// sign-in, forks, invitation links, a recovery-phrase reset, sessions that
// were already signed in when the requirement was switched on) and every
// way a factor goes away again.
//
// Two kinds of session are not covered:
//   - Members who sign in through the organization's identity provider
//     (sso.go). The provider is the whole sign-in and the server has no
//     second factor of its own for them; the organization requires
//     multi-factor sign-in at its provider.
//   - Sessions an administrator opens as a managed member (authAsMember):
//     the administrator's own session, under the requirement itself, is
//     what signs them in.

const (
	// limitTwoFactorSetup is the session limit of a member who must set up
	// a second factor before going on.
	limitTwoFactorSetup = "twofactor_setup"

	defaultTwoFactorGrace = 14 * 24 * time.Hour

	twoFactorSetupText = "Your organization requires two-factor authentication. Set it up in your account's security settings to continue"
)

// twoFactorSetupRoutes are the routes besides GET requests (see
// twoFactorSetupAllows) that an enroll-only session may call.
var twoFactorSetupRoutes = map[string]bool{
	// Signing out, and storing the session in the browser's cookies.
	"DELETE /auth/v4":            true,
	"DELETE /core/v4/auth":       true,
	"POST /auth/v4/cookies":      true,
	"POST /core/v4/auth/cookies": true,
	// The password proof that setting up a factor asks for.
	"POST /auth/v4/info":      true,
	"POST /core/v4/auth/info": true,
	// Setting up the factor.
	"POST /core/v4/settings/2fa/totp":     true,
	"POST /core/v4/settings/2fa/register": true,
	// An invited member's first password and keys (member_invite.go).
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

// twoFactorGrace is how long a member the requirement covers may go on
// without a second factor.
func (s *Server) twoFactorGrace() time.Duration {
	switch {
	case s.cfg.TwoFactorGrace < 0:
		return 0
	case s.cfg.TwoFactorGrace == 0:
		return defaultTwoFactorGrace
	}
	return s.cfg.TwoFactorGrace
}

// orgTwoFactorSetting reads the requirement kept in an organization's
// settings JSON: 0 none, 1 administrators, 2 everyone, and since when.
func orgTwoFactorSetting(settings string) (req int, since int64) {
	if !strings.Contains(settings, "_TwoFactorRequired") {
		return 0, 0
	}
	stored := J{}
	json.Unmarshal([]byte(settings), &stored)
	r, _ := stored["_TwoFactorRequired"].(float64)
	sc, ok := stored["_TwoFactorRequiredSince"].(float64)
	if r == 0 || !ok {
		return 0, 0
	}
	return int(r), int64(sc)
}

// twoFactorDeadline is when a member with role, who joined at
// memberCreated, must have a second factor under the requirement req set
// at since. It reports false when the requirement does not cover them.
func (s *Server) twoFactorDeadline(req int, since int64, role int, memberCreated int64) (int64, bool) {
	covered := req == 2 || (req == 1 && role == memberRoleAdmin)
	if !covered {
		return 0, false
	}
	start := max(since, memberCreated)
	return start + int64(s.twoFactorGrace()/time.Second), true
}

// twoFactorPolicyRow is what authenticate reads, in its one query, about
// the session user's organization.
type twoFactorPolicyRow struct {
	sso           bool
	role          int
	memberCreated int64
	orgSettings   string
}

// mustSetUpTwoFactor reports whether a session, with no other limit, is an
// enroll-only one.
func (s *Server) mustSetUpTwoFactor(ctx context.Context, uid, userID string, p twoFactorPolicyRow) (bool, error) {
	if p.sso {
		return false, nil
	}
	req, since := orgTwoFactorSetting(p.orgSettings)
	deadline, covered := s.twoFactorDeadline(req, since, p.role, p.memberCreated)
	if !covered || s.now().Unix() < deadline {
		return false, nil
	}
	enabled, err := s.twoFactorEnabled(userID)
	if err != nil || enabled != 0 {
		return false, err
	}
	// An administrator's session as a managed member is a child of a
	// session of another user.
	var parentUser string
	s.st.DB.QueryRowContext(ctx, `SELECT p.user_id FROM session_info i JOIN sessions p ON p.uid=i.parent_uid WHERE i.uid=?`, uid).Scan(&parentUser)
	if parentUser != "" && parentUser != userID {
		return false, nil
	}
	return true, nil
}

// twoFactorPolicyOf reads the policy row of a user, for callers other than
// authenticate.
func (s *Server) twoFactorPolicyOf(ctx context.Context, userID string) twoFactorPolicyRow {
	var p twoFactorPolicyRow
	s.st.DB.QueryRowContext(ctx, `SELECT u.sso, COALESCE(m.role,0), COALESCE(m.created,0), COALESCE(o.settings,'')
		FROM users u LEFT JOIN org_members m ON m.user_id=u.id AND m.state=1 LEFT JOIN organizations o ON o.id=m.org_id
		WHERE u.id=?`, userID).Scan(&p.sso, &p.role, &p.memberCreated, &p.orgSettings)
	return p
}

// effectiveLimit is the limit of a session as authenticate sees it: the
// stored one, or the enroll-only limit the requirement gives.
func (s *Server) effectiveLimit(ctx context.Context, uid string) (string, error) {
	if kind := s.sessionLimit(uid); kind != "" {
		return kind, nil
	}
	var userID string
	s.st.DB.QueryRowContext(ctx, `SELECT user_id FROM sessions WHERE uid=?`, uid).Scan(&userID)
	if userID == "" {
		return "", nil
	}
	setup, err := s.mustSetUpTwoFactor(ctx, uid, userID, s.twoFactorPolicyOf(ctx, userID))
	if err != nil || !setup {
		return "", err
	}
	return limitTwoFactorSetup, nil
}

// orgTwoFactorJSON is TwoFactorRequired and TwoFactorGracePeriod of the
// Organization object: the requirement, and how many seconds are left
// before it is enforced for those who were members when it was set.
func (s *Server) orgTwoFactorJSON(orgID string) (int, any) {
	var raw string
	s.st.DB.QueryRow(`SELECT settings FROM organizations WHERE id=?`, orgID).Scan(&raw)
	req, since := orgTwoFactorSetting(raw)
	if req == 0 {
		return 0, nil
	}
	left := since + int64(s.twoFactorGrace()/time.Second) - s.now().Unix()
	return req, max(left, 0)
}
