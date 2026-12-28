package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/maphash"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Device and session controls of organizations (docs/org-sessions.md).
//
// An organization's administrator may limit how many browsers and how many
// devices (apps on a computer or phone, and any other client) one person
// is signed in on at once. One sign-in counts once, however many apps it
// opened: the web apps a browser opens from one sign-in are forks of its
// session, and keep its sign-in (session_info.sign_in_uid).
//
// The flow is Proton's own device limit, so the stock clients show it:
//
//   - A browser sign-in past the limit is signed in, but held: it can read
//     the account and its settings (where Security, Sessions lists and ends
//     sessions) and sign out, and nothing else. Opening an app from it
//     (POST /auth/v4/sessions/forks) answers 10406 SESSION_LIMIT_REACHED,
//     which the Account app shows as its "Session limit reached" page, with
//     "Sign out of all other devices" (DELETE /auth/v4/sessions/external/
//     {token}, the token from the message's link). Once the person is under
//     the limit again, however they got there, the same session is a full
//     one. A held sign-in nobody completes ends after heldSignInTTL.
//   - A device sign-in past the limit is refused with 10406, which the apps
//     show as written: the person signs a device out on the web first.
//     A desktop app that signs in through the browser (an independent
//     fork) gets the browser's "Session limit reached" page instead.
//   - With EndNeedsSession, a new sign-in may not end others: past the
//     limit it is refused, browsers too, and only a session that was
//     already signed in, or an administrator, can make room. Someone who
//     only has the password (and second factor) then cannot sign the owner
//     out. Administrators are never refused: they always get the held
//     sign-in, so that no setting locks every administrator out.
//
// A held sign-in is only decided after the second factor, so the session
// list is never shown to someone who only has the password.
//
// Limits are 0 (none, the default: neither NIST nor OWASP ask for one, and
// Google and Microsoft have none by default) to maxSessionLimit. A member
// may be exempt, or have limits of their own. Guests of the organization
// get its limits; sessions an administrator opened as a member are the
// administrator's and never count.

const (
	signInWeb    = "web"
	signInDevice = "device"

	// limitSessionChoice is the session limit of a held browser sign-in.
	limitSessionChoice = "session_limit"

	codeSessionLimitReached = 10406
	maxSessionLimit         = 100
	heldSignInTTL           = 30 * time.Minute

	// session_info.limit_pending: a held sign-in, and one let in at the
	// password step that is counted again once its second factor is in
	// (two sign-ins waiting for their second factor at once must not both
	// take the last place).
	signInHeld           = 1
	signInRecheck        = 2
	sessionLimitTokenTTL = heldSignInTTL

	sessionChoiceText = "You are signed in on as many browsers as your organization allows. Sign out of one in Account settings, Security, Sessions to continue here"
)

// signInKindOf is the kind of sign-in an app version makes: "web-..." is a
// browser, anything else (desktop, phone, command line, no version) a
// device.
func signInKindOf(appVersion string) string {
	if strings.HasPrefix(strings.ToLower(appVersion), "web-") {
		return signInWeb
	}
	return signInDevice
}

// userAgentLabel names what a sign-in ran in, from the User-Agent, with words
// from a fixed list so that nothing the client sent is stored or shown.
func userAgentLabel(ua string) string {
	l := strings.ToLower(ua)
	browser := ""
	switch {
	case strings.Contains(l, "edg/"):
		browser = "Edge"
	case strings.Contains(l, "opr/") || strings.Contains(l, "opera"):
		browser = "Opera"
	case strings.Contains(l, "firefox/") || strings.Contains(l, "fxios/"):
		browser = "Firefox"
	case strings.Contains(l, "chrome/") || strings.Contains(l, "crios/") || strings.Contains(l, "chromium/"):
		browser = "Chrome"
	case strings.Contains(l, "safari/"):
		browser = "Safari"
	}
	os := ""
	switch {
	case strings.Contains(l, "iphone") || strings.Contains(l, "ipad"):
		os = "iOS"
	case strings.Contains(l, "android"):
		os = "Android"
	case strings.Contains(l, "windows"):
		os = "Windows"
	case strings.Contains(l, "mac os x") || strings.Contains(l, "macintosh"):
		os = "macOS"
	case strings.Contains(l, "cros"):
		os = "ChromeOS"
	case strings.Contains(l, "linux"):
		os = "Linux"
	}
	switch {
	case browser != "" && os != "":
		return browser + " on " + os
	case browser != "":
		return browser
	}
	return os
}

// userSessionRules are the session rules of one account.
type userSessionRules struct {
	tenant          string
	member          bool // of an organization (or its guest)
	admin           bool // Member.Role 2
	maxWeb          int64
	maxDevice       int64
	endNeedsSession bool
	maxAge, idle    time.Duration
}

func (r userSessionRules) limitFor(kind string) int64 {
	if kind == signInWeb {
		return r.maxWeb
	}
	return r.maxDevice
}

// sessionRulesOf reads the session rules of userID.
func (s *Server) sessionRulesOf(ctx context.Context, userID string) (userSessionRules, error) {
	r := userSessionRules{maxAge: s.sessionMaxAge(), idle: s.sessionIdle()}
	var memberID string
	var role int
	err := s.st.DB.QueryRowContext(ctx, `SELECT u.tenant_id, COALESCE(m.id,''), COALESCE(m.role,0) FROM users u
		LEFT JOIN org_members m ON m.user_id=u.id AND m.state=1 WHERE u.id=?`, userID).Scan(&r.tenant, &memberID, &role)
	if err != nil || r.tenant == "" || r.tenant == userID {
		return r, err
	}
	p, err := s.sessionPolicyOf(ctx, r.tenant)
	if err != nil {
		return r, err
	}
	r.member, r.admin = true, role == memberRoleAdmin
	r.maxAge, r.idle = s.sessionLimits(p, r.admin)
	r.maxWeb, r.maxDevice, r.endNeedsSession = p.maxWeb, p.maxDevice, p.endNeedsSession
	if memberID == "" {
		return r, nil
	}
	var exempt bool
	var web, device int64
	err = s.st.DB.QueryRowContext(ctx, `SELECT exempt, max_web_sessions, max_device_sessions FROM org_session_member_rules
		WHERE org_id=? AND member_id=?`, r.tenant, memberID).Scan(&exempt, &web, &device)
	if errors.Is(err, sql.ErrNoRows) {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	switch {
	case exempt:
		r.maxWeb, r.maxDevice = 0, 0
	default:
		if web >= 0 {
			r.maxWeb = web
		}
		if device >= 0 {
			r.maxDevice = device
		}
	}
	return r, nil
}

// signIn is one sign-in of an account: its first session and the ones
// forked from it.
type signIn struct {
	id, kind, label, appVersion string
	created, lastUsed           int64
	uids                        []string
	held, byAdmin, waiting      bool
}

// active reports whether the sign-in is still within the rules: one past
// them ends on its next request, and does not count meanwhile.
func (g signIn) active(r userSessionRules, now time.Time) bool {
	return time.Unix(g.created, 0).Add(r.maxAge).After(now) && time.Unix(g.lastUsed, 0).Add(r.idle).After(now)
}

// signInsOf lists the sign-ins of userID, newest first.
func (s *Server) signInsOf(ctx context.Context, userID string) ([]signIn, error) {
	rows, err := s.st.DB.QueryContext(ctx, `SELECT s.uid, s.created, s.last_seen, s.rotated_at, COALESCE(i.parent_uid,''),
		COALESCE(i.sign_in_uid,''), COALESCE(i.sign_in_kind,''), COALESCE(i.app_version,''), COALESCE(i.limit_pending,0),
		COALESCE(i.by_admin,0), COALESCE(i.device_label,''), COALESCE(l.kind,'')
		FROM sessions s LEFT JOIN session_info i ON i.uid=s.uid LEFT JOIN session_limits l ON l.uid=s.uid
		WHERE s.user_id=? ORDER BY s.created, s.uid`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type row struct {
		uid, parent, group, kind, appVersion, label string
		limit                                       string
		created, lastUsed                           int64
		pending                                     int64
		byAdmin                                     bool
	}
	var all []row
	parent := map[string]string{}
	stored := map[string]string{}
	for rows.Next() {
		var r row
		var seen, rotated int64
		if err := rows.Scan(&r.uid, &r.created, &seen, &rotated, &r.parent, &r.group, &r.kind, &r.appVersion, &r.pending, &r.byAdmin, &r.label, &r.limit); err != nil {
			return nil, err
		}
		r.lastUsed = max(r.created, seen, rotated)
		parent[r.uid], stored[r.uid] = r.parent, r.group
		all = append(all, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Sessions from before sign_in_uid are grouped by their parents.
	root := func(uid string) string {
		for range 64 {
			if g := stored[uid]; g != "" {
				return g
			}
			p, ok := parent[uid]
			if !ok || p == "" {
				return uid
			}
			if _, live := parent[p]; !live {
				return uid
			}
			uid = p
		}
		return uid
	}
	byID := map[string]*signIn{}
	var order []string
	for _, r := range all {
		id := root(r.uid)
		g := byID[id]
		if g == nil {
			g = &signIn{id: id, created: r.created}
			byID[id] = g
			order = append(order, id)
		}
		g.uids = append(g.uids, r.uid)
		g.created = min(g.created, r.created)
		g.lastUsed = max(g.lastUsed, r.lastUsed)
		g.held = g.held || r.pending == signInHeld
		g.byAdmin = g.byAdmin || r.byAdmin
		// Waiting for a second factor, or a recovery-phrase session: not
		// signed in yet, so it must not take the owner's place. It is
		// counted again once it is (signInRecheck, settleSignIn).
		g.waiting = g.waiting || r.limit == limitTwoFactor || r.limit == limitMnemonic
		if r.uid == id || g.kind == "" {
			if r.kind != "" {
				g.kind = r.kind
			}
			if r.label != "" {
				g.label = r.label
			}
			if r.appVersion != "" && (r.uid == id || g.appVersion == "") {
				g.appVersion = r.appVersion
			}
		}
	}
	out := make([]signIn, 0, len(order))
	for i := len(order) - 1; i >= 0; i-- {
		g := byID[order[i]]
		if g.kind == "" {
			g.kind = signInKindOf(g.appVersion)
		}
		out = append(out, *g)
	}
	return out, nil
}

// countedSignIns are the sign-ins of kind that count towards the limit:
// active, not held, not waiting for a second factor, not an
// administrator's session as the member, and not the one named by except.
func countedSignIns(all []signIn, kind, except string, r userSessionRules, now time.Time) []signIn {
	var out []signIn
	for _, g := range all {
		if g.kind == kind && g.id != except && !g.held && !g.byAdmin && !g.waiting && g.active(r, now) {
			out = append(out, g)
		}
	}
	return out
}

func kindWords(kind string, n int64) string {
	switch {
	case kind == signInWeb && n == 1:
		return "1 browser"
	case kind == signInWeb:
		return fmt.Sprintf("%d browsers", n)
	case n == 1:
		return "1 device"
	}
	return fmt.Sprintf("%d devices", n)
}

// sessionLimitRefusal is the answer to a sign-in past the limit that may
// not make room itself.
func sessionLimitRefusal(kind string, limit int64, endNeedsSession bool) error {
	msg := "You are signed in on " + kindWords(kind, limit) + ", the most your organization allows. "
	if endNeedsSession {
		msg += "Sign out of one from a browser or device where you are already signed in (Account settings, Security, Sessions), or ask an administrator of your organization, then try again."
	} else {
		msg += "Sign out of one on the web (Account settings, Security, Sessions), then try again."
	}
	return errf(http.StatusUnprocessableEntity, codeSessionLimitReached, msg)
}

// sessionLimitChoice is the answer that sends a browser to the "Session
// limit reached" page, with the link whose token signs out the other
// sign-ins of kind (signOutOtherSignIns).
func (s *Server) sessionLimitChoice(c *ctx, kind string, limit int64) error {
	token := s.sessionLimitToken(c.uid, c.userID, kind, s.now().Add(sessionLimitTokenTTL))
	msg := "You are signed in on " + kindWords(kind, limit) + ", the most your organization allows. " +
		"Sign out of one of them, or of all of them, to continue here. " +
		"<a href='/lite?action=sign-out#token=" + token + "'>Sign out of the others</a>"
	return errf(http.StatusUnprocessableEntity, codeSessionLimitReached, msg)
}

// sessionLimitToken binds a sign-out of the other sign-ins to one session
// of one account, one kind and a time: it is only good from that session,
// for a short while.
func (s *Server) sessionLimitToken(uid, userID, kind string, exp time.Time) string {
	b := make([]byte, 9, 9+16)
	b[0] = kind[0]
	binary.BigEndian.PutUint64(b[1:], uint64(exp.Unix()))
	return base64.RawURLEncoding.EncodeToString(append(b, s.sessionLimitMAC(uid, userID, b)...))
}

func (s *Server) sessionLimitMAC(uid, userID string, head []byte) []byte {
	m := hmac.New(sha256.New, s.secret)
	m.Write([]byte("vaultdrive session limit\x00" + uid + "\x00" + userID + "\x00"))
	m.Write(head)
	return m.Sum(nil)[:16]
}

// checkSessionLimitToken returns the kind a token signs out, if it is one
// this server gave the session and it has not expired.
func (s *Server) checkSessionLimitToken(token, uid, userID string) (string, bool) {
	b, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(b) != 9+16 {
		return "", false
	}
	if !hmac.Equal(b[9:], s.sessionLimitMAC(uid, userID, b[:9])) {
		return "", false
	}
	if int64(binary.BigEndian.Uint64(b[1:9])) < s.now().Unix() {
		return "", false
	}
	switch b[0] {
	case 'w':
		return signInWeb, true
	case 'd':
		return signInDevice, true
	}
	return "", false
}

// newSignInDecision decides a new sign-in of userID: let it in, hold it
// (browsers past the limit, when hold allows), or refuse it. kind is the
// sign-in's kind. The caller holds s.lockSignIns(userID) until the session
// is stored and marked, so that two sign-ins at once cannot both take the
// last place.
//
// It returns the sign-in's limit_pending: 0 when no limit applies,
// signInHeld, or signInRecheck when it was under the limit: such a sign-in
// is counted again on its first request past its second factor
// (settleSignIn), because sign-ins waiting for one are not counted here.
func (s *Server) newSignInDecision(c *ctx, userID, kind string, hold bool) (state int, err error) {
	r, err := s.sessionRulesOf(c.Context(), userID)
	if err != nil || !r.member {
		return 0, err
	}
	limit := r.limitFor(kind)
	if limit <= 0 {
		return 0, nil
	}
	all, err := s.signInsOf(c.Context(), userID)
	if err != nil {
		return 0, err
	}
	if int64(len(countedSignIns(all, kind, "", r, s.now()))) < limit {
		return signInRecheck, nil
	}
	if err := s.limitReached(c, userID, r, kind, limit, hold); err != nil {
		return 0, err
	}
	return signInHeld, nil
}

// limitReached decides a sign-in of userID past its limit: refused (an
// error), or held (nil, when hold allows and the rules do).
func (s *Server) limitReached(c *ctx, userID string, r userSessionRules, kind string, limit int64, hold bool) error {
	refuse := kind == signInDevice || !hold || (r.endNeedsSession && !r.admin)
	saved := c.userID
	c.userID = userID
	defer func() { c.userID = saved }()
	if refuse {
		s.auditEvent(c, r.tenant, "auth.session_limit_refused", "kind="+kind)
		return sessionLimitRefusal(kind, limit, r.endNeedsSession && !r.admin)
	}
	s.auditEvent(c, r.tenant, "auth.session_limit_held", "kind="+kind)
	return nil
}

// signInLocks serialise, per account, deciding a sign-in and storing it
// (session limits, the first session of a sign-in). Within one server a
// striped mutex does it; across servers a Postgres advisory lock taken on
// a connection of its own, held until the unlock. At most signInLockConns
// connections wait or hold such a lock at once, so sign-ins can never take
// the whole pool and leave the locked work none. If the database lock
// cannot be had within signInLockWait, the sign-in goes on under the local
// lock only, as with one server: at worst a person is one sign-in past the
// limit until their next sign-in.
var signInLocks [64]sync.Mutex

var signInLockSeed = maphash.MakeSeed()

const (
	signInLockConns = 4
	signInLockWait  = 2 * time.Second
)

func (s *Server) lockSignIns(userID string) func() {
	m := &signInLocks[maphash.String(signInLockSeed, userID)%uint64(len(signInLocks))]
	m.Lock()
	ctx, cancel := context.WithTimeout(context.Background(), signInLockWait)
	defer cancel()
	release, err := s.st.LockSession(ctx, "signin:"+userID, s.signInLockSlots)
	if err != nil {
		reason := "error"
		if errors.Is(err, context.DeadlineExceeded) {
			reason = "timeout"
		}
		s.m.signInLockFallbacks.With(reason).Inc()
		s.log.Warn("sign-in: no lock across servers, going on with this server's", "err", err)
		return m.Unlock
	}
	return func() {
		release()
		m.Unlock()
	}
}

// markSignIn records a new sign-in's session as the first of its sign-in.
func (s *Server) markSignIn(c *ctx, uid, kind string, state int) error {
	_, err := c.db().ExecContext(c.Context(), `UPDATE session_info SET sign_in_uid=?, sign_in_kind=?, limit_pending=?, device_label=? WHERE uid=?`,
		uid, kind, state, userAgentLabel(c.r.UserAgent()), uid)
	return err
}

// settleSignIn is the limit of a sign-in whose limit_pending is set, on
// its next request past its second factor (and right after the second
// factor): the held one while the person is still at the limit, none once
// they are under it again (or the limit went away). A sign-in let in at
// the password step that no longer fits is held or refused now (and then
// ended), like a new one. A held sign-in left too long ends.
func (s *Server) settleSignIn(c *ctx, uid, userID string) (string, error) {
	defer s.lockSignIns(userID)()
	var kind string
	var state int
	var created int64
	if err := s.st.DB.QueryRowContext(c.Context(), `SELECT i.sign_in_kind, i.limit_pending, s.created FROM session_info i JOIN sessions s ON s.uid=i.uid
		WHERE i.uid=?`, uid).Scan(&kind, &state, &created); err != nil {
		return "", err
	}
	if state == 0 {
		return "", nil
	}
	if state == signInHeld && time.Unix(created, 0).Add(heldSignInTTL).Before(s.now()) {
		if err := s.endSession(c, uid, true); err != nil {
			return "", err
		}
		return "", errf(http.StatusUnauthorized, 401, "Invalid access token")
	}
	r, err := s.sessionRulesOf(c.Context(), userID)
	if err != nil {
		return "", err
	}
	if limit := r.limitFor(kind); r.member && limit > 0 {
		all, err := s.signInsOf(c.Context(), userID)
		if err != nil {
			return "", err
		}
		if int64(len(countedSignIns(all, kind, uid, r, s.now()))) >= limit {
			if state == signInHeld {
				return limitSessionChoice, nil
			}
			if err := s.limitReached(c, userID, r, kind, limit, true); err != nil {
				if e := s.endSession(c, uid, true); e != nil {
					return "", e
				}
				return "", err
			}
			if _, err := s.st.DB.ExecContext(c.Context(), `UPDATE session_info SET limit_pending=? WHERE uid=?`, signInHeld, uid); err != nil {
				return "", err
			}
			return limitSessionChoice, nil
		}
	}
	if _, err := s.st.DB.ExecContext(c.Context(), `UPDATE session_info SET limit_pending=0 WHERE uid=?`, uid); err != nil {
		return "", err
	}
	return "", nil
}

// sessionChoiceRoutes are what a held sign-in may call besides reading the
// account (twoFactorSetupReadPrefixes): sign out, keep its cookies, end
// other sessions, and the calls the Account app makes while it signs in.
var sessionChoiceRoutes = map[string]bool{
	"DELETE /auth/v4":                 true,
	"DELETE /core/v4/auth":            true,
	"POST /auth/v4/cookies":           true,
	"POST /core/v4/auth/cookies":      true,
	"PUT /auth/v4/sessions/local/key": true,
	"POST /auth/v4/sessions/payload":  true,
	"DELETE /auth/v4/sessions":        true,
}

// sessionChoiceAllows reports whether a held sign-in may call a route.
func sessionChoiceAllows(method, path string) bool {
	if sessionChoiceRoutes[method+" "+path] {
		return true
	}
	// One session (DELETE /auth/v4/sessions/{uid}), or the others of the
	// limit's kind (DELETE /auth/v4/sessions/external/{token}).
	if method == http.MethodDelete && strings.HasPrefix(path, "/auth/v4/sessions/") && !strings.HasPrefix(path, "/auth/v4/sessions/forks") {
		return true
	}
	if method != http.MethodGet {
		return false
	}
	for _, p := range twoFactorSetupReadDenied {
		if strings.HasPrefix(path, p) {
			return path == "/core/v4/members/me"
		}
	}
	for _, p := range twoFactorSetupReadPrefixes {
		if strings.HasPrefix(path, p) {
			return true
		}
	}
	return false
}

// checkHeldSignOut refuses a held sign-in's sign-out of other sessions
// when the organization only lets sessions that were already signed in do
// that (an administrator's held sign-in still may).
func (s *Server) checkHeldSignOut(c *ctx) error {
	if c.r.Method != http.MethodDelete || !strings.HasPrefix(c.r.URL.Path, "/auth/v4/sessions") {
		return nil
	}
	r, err := s.sessionRulesOf(c.Context(), c.userID)
	if err != nil {
		return err
	}
	if r.endNeedsSession && !r.admin {
		return errf(http.StatusForbidden, codeMissingScope,
			"Your organization only lets a browser or device that is already signed in sign others out")
	}
	return nil
}

// checkForkLimit refuses a fork the limits do not allow when it is pushed:
// any fork of a held sign-in (which is how the browser shows the "Session
// limit reached" page), whatever else limits the session, and an
// independent fork for a device (a desktop app signing in through the
// browser) past the device limit, which gets the same page. pullFork checks
// again, by the app that pulls (forkPullLimit).
func (s *Server) checkForkLimit(c *ctx, independent bool, childClientID string) error {
	var state int
	var kind string
	if err := s.st.DB.QueryRowContext(c.Context(), `SELECT limit_pending, sign_in_kind FROM session_info WHERE uid=?`, c.uid).Scan(&state, &kind); err != nil &&
		!errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if state != 0 {
		r, err := s.sessionRulesOf(c.Context(), c.userID)
		if err != nil {
			return err
		}
		return s.sessionLimitChoice(c, kind, max(r.limitFor(kind), 1))
	}
	if !independent || signInKindOf(childClientID) != signInDevice {
		return nil
	}
	if byAdmin, _, err := s.sessionByAdmin(c); err != nil || byAdmin != 0 {
		return err
	}
	r, err := s.sessionRulesOf(c.Context(), c.userID)
	if err != nil || !r.member {
		return err
	}
	limit := r.limitFor(signInDevice)
	if limit <= 0 {
		return nil
	}
	all, err := s.signInsOf(c.Context(), c.userID)
	if err != nil {
		return err
	}
	if int64(len(countedSignIns(all, signInDevice, "", r, s.now()))) < limit {
		return nil
	}
	if r.endNeedsSession && !r.admin {
		// This session is signed in already, so it may make room from
		// Security, Sessions; the page's button is not offered.
		return errf(http.StatusUnprocessableEntity, codeSessionLimitReached, "You are signed in on "+kindWords(signInDevice, limit)+
			", the most your organization allows. Sign out of one in Account settings, Security, Sessions, then try again.")
	}
	s.auditEvent(c, r.tenant, "auth.session_limit_held", "kind="+signInDevice)
	return s.sessionLimitChoice(c, signInDevice, limit)
}

// forkPullLimit decides a fork being pulled, before its session exists.
// Only a browser's apps share a sign-in: a session joins its parent's
// sign-in when the fork is not independent, its parent is a browser
// sign-in still signed in and not held, and both the app it was pushed
// for (childKind) and the app that pulls (x-pm-appversion) are web apps.
// Anything else is a new sign-in of the puller's kind and must fit the
// limit; it is never held, only refused. A device's forks never join, so
// that one device's session cannot open others elsewhere uncounted.
// It returns the sign-in to join ("" for a new one) and the new one's kind.
// The caller holds s.lockSignIns(userID).
func (s *Server) forkPullLimit(c *ctx, userID, parentUID, childKind string, independent, byAdmin bool) (join, kind string, err error) {
	kind = signInKindOf(c.r.Header.Get("x-pm-appversion"))
	if parentUID != "" {
		all, err := s.signInsOf(c.Context(), userID)
		if err != nil {
			return "", "", err
		}
		for _, g := range all {
			for _, u := range g.uids {
				if u != parentUID {
					continue
				}
				if g.held {
					return "", "", errf(http.StatusUnprocessableEntity, codeSessionLimitReached, sessionChoiceText)
				}
				if !independent && (byAdmin || (g.kind == signInWeb && kind == signInWeb && childKind == signInWeb)) {
					return g.id, kind, nil
				}
			}
		}
	}
	if byAdmin {
		return "", kind, nil // the administrator's, never counted
	}
	_, err = s.newSignInDecision(c, userID, kind, false)
	return "", kind, err
}

// markFork records the sign-in a session pulled from a fork belongs to: the
// one it joins, or its own.
func (s *Server) markFork(c *ctx, uid, join, kind string) error {
	if join != "" {
		_, err := c.db().ExecContext(c.Context(), `UPDATE session_info SET sign_in_uid=? WHERE uid=?`, join, uid)
		return err
	}
	_, err := c.db().ExecContext(c.Context(), `UPDATE session_info SET sign_in_uid=?, sign_in_kind=?, device_label=? WHERE uid=?`,
		uid, kind, userAgentLabel(c.r.UserAgent()), uid)
	return err
}

// signOutOtherSignIns is the "Session limit reached" page's "Sign out of all
// other devices": it ends every other sign-in of the kind the token names,
// keeping the caller's.
func (s *Server) signOutOtherSignIns(c *ctx) (J, error) {
	kind, all, own, err := s.sessionChoiceOf(c)
	if err != nil {
		return nil, err
	}
	for _, g := range all {
		if g.kind != kind || g.id == own || g.byAdmin || g.held {
			continue
		}
		if err := s.endSignInSessions(c, g); err != nil {
			return nil, err
		}
	}
	return J{}, nil
}

// sessionChoiceOf checks a "Session limit reached" token for the caller and
// the organization's rules, and returns the token's kind, the caller's
// sign-ins and the ID of the caller's own one.
func (s *Server) sessionChoiceOf(c *ctx) (kind string, all []signIn, own string, err error) {
	kind, ok := s.checkSessionLimitToken(c.r.PathValue("token"), c.uid, c.userID)
	if !ok {
		return "", nil, "", errf(http.StatusUnprocessableEntity, codeNotAllowed, "This link has expired. Sign in again")
	}
	r, err := s.sessionRulesOf(c.Context(), c.userID)
	if err != nil {
		return "", nil, "", err
	}
	if r.endNeedsSession && !r.admin && c.limit == limitSessionChoice {
		return "", nil, "", errf(http.StatusUnprocessableEntity, codeNotAllowed,
			"Your organization only lets a browser or device that is already signed in sign others out")
	}
	if all, err = s.signInsOf(c.Context(), c.userID); err != nil {
		return "", nil, "", err
	}
	for _, g := range all {
		if slices.Contains(g.uids, c.uid) {
			own = g.id
		}
	}
	return kind, all, own, nil
}

// endSignInSessions ends every session of sign-in g, keeping the caller's
// own session even if it was forked from one of them (as in
// endOtherSessions).
func (s *Server) endSignInSessions(c *ctx, g signIn) error {
	if _, err := c.db().ExecContext(c.Context(), `UPDATE session_info SET parent_uid=NULL WHERE uid=?`, c.uid); err != nil {
		return err
	}
	for _, u := range g.uids {
		if u == c.uid {
			continue
		}
		s.m.sessionsEnded.With("revoked").Inc()
		if err := s.endSession(nil, u, true); err != nil {
			return err
		}
	}
	return nil
}

// listChoiceSignIns is the "Session limit reached" page's list: the other
// sign-ins of the token's kind that take a place, so that the person can
// sign out just one (signOutChoiceSignIn). Only names and times are
// shown, never addresses or raw User-Agents (ClientName is what the app
// says it is).
func (s *Server) listChoiceSignIns(c *ctx) (J, error) {
	kind, all, own, err := s.sessionChoiceOf(c)
	if err != nil {
		return nil, err
	}
	r, err := s.sessionRulesOf(c.Context(), c.userID)
	if err != nil {
		return nil, err
	}
	out := []J{}
	for _, g := range countedSignIns(all, kind, own, r, s.now()) {
		_, name := clientName(s.brand(), g.appVersion)
		out = append(out, J{"ID": g.id, "ClientName": name, "DeviceName": g.label, "CreateTime": g.created, "LastUsedTime": g.lastUsed})
	}
	k := "Browser"
	if kind == signInDevice {
		k = "Device"
	}
	return J{"Kind": k, "Limit": r.limitFor(kind), "SignIns": out}, nil
}

// signOutChoiceSignIn signs out one of the sign-ins listChoiceSignIns
// lists.
func (s *Server) signOutChoiceSignIn(c *ctx) (J, error) {
	kind, all, own, err := s.sessionChoiceOf(c)
	if err != nil {
		return nil, err
	}
	r, err := s.sessionRulesOf(c.Context(), c.userID)
	if err != nil {
		return nil, err
	}
	// Only one listChoiceSignIns lists: not one still waiting for its
	// second factor (it may be the owner signing in).
	id := c.r.PathValue("id")
	for _, g := range countedSignIns(all, kind, own, r, s.now()) {
		if g.id != id {
			continue
		}
		if err := s.endSignInSessions(c, g); err != nil {
			return nil, err
		}
		return J{}, nil
	}
	return nil, errf(http.StatusUnprocessableEntity, codeNotExists, "Session not found")
}

// endSignInOf ends the whole sign-in of userID that uid names: one of its
// sessions, or its ID. keep (the caller's own session) is never ended. It
// reports false when userID has no such sign-in.
func (s *Server) endSignInOf(ctx context.Context, userID, uid, keep string) (bool, error) {
	all, err := s.signInsOf(ctx, userID)
	if err != nil {
		return false, err
	}
	for _, g := range all {
		if g.id != uid && !slices.Contains(g.uids, uid) {
			continue
		}
		for _, e := range g.uids {
			if e == keep {
				continue
			}
			if err := s.endSession(nil, e, true); err != nil {
				return true, err
			}
		}
		return true, nil
	}
	return false, nil
}

func (s *Server) orgSessionLimitRoutes() {
	s.handle("DELETE /auth/v4/sessions/external/{token}", true, s.signOutOtherSignIns)
	s.handle("GET /auth/v4/sessions/external/{token}", true, s.listChoiceSignIns)
	s.handle("DELETE /auth/v4/sessions/external/{token}/{id}", true, s.signOutChoiceSignIn)
	s.handle("GET /core/v4/organizations/session-policy/members", true, s.listSessionMemberRules)
	s.handle("PUT /core/v4/organizations/session-policy/members/{id}", true, s.putSessionMemberRule)
	s.handle("DELETE /core/v4/organizations/session-policy/members/{id}", true, s.deleteSessionMemberRule)
	for _, p := range []string{"/members", "/core/v4/members"} {
		s.handle("GET "+p+"/{id}/sign-ins", true, s.listMemberSignIns)
	}
}

func (s *Server) listSessionMemberRules(c *ctx) (J, error) {
	m, err := c.requireOrgAdminFor("account.security_policy.read")
	if err != nil {
		return nil, err
	}
	rows, err := s.st.DB.QueryContext(c.Context(), `SELECT r.member_id, r.exempt, r.max_web_sessions, r.max_device_sessions, r.updated
		FROM org_session_member_rules r JOIN org_members m ON m.id=r.member_id AND m.org_id=r.org_id WHERE r.org_id=? ORDER BY r.member_id`, m.id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []J{}
	for rows.Next() {
		var id string
		var exempt bool
		var web, device, updated int64
		if err := rows.Scan(&id, &exempt, &web, &device, &updated); err != nil {
			return nil, err
		}
		out = append(out, J{"MemberID": id, "Exempt": boolInt(exempt), "MaxBrowserSessions": web, "MaxDeviceSessions": device, "UpdateTime": updated})
	}
	return J{"MemberRules": out}, rows.Err()
}

// putSessionMemberRule sets a member's own limits: exempt from them, or
// limits that replace the organization's (-1 keeps the organization's).
func (s *Server) putSessionMemberRule(c *ctx) (J, error) {
	var req struct {
		Exempt                                *int
		MaxBrowserSessions, MaxDeviceSessions *int64
	}
	if err := c.body(&req); err != nil {
		return nil, errBadInput
	}
	m, err := c.requireOrgAdminFor("account.security_policy.update")
	if err != nil {
		return nil, err
	}
	memberID := c.r.PathValue("id")
	if err := s.checkRuleMember(c, m, memberID); err != nil {
		return nil, err
	}
	exempt, web, device := 0, int64(-1), int64(-1)
	// The fields the request leaves out keep their stored values; a read
	// that fails must not reset them.
	if err := s.st.DB.QueryRowContext(c.Context(), `SELECT exempt, max_web_sessions, max_device_sessions FROM org_session_member_rules WHERE org_id=? AND member_id=?`,
		m.id, memberID).Scan(&exempt, &web, &device); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if req.Exempt != nil {
		if *req.Exempt != 0 && *req.Exempt != 1 {
			return nil, errBadInput
		}
		exempt = *req.Exempt
	}
	for _, v := range []struct {
		in  *int64
		out *int64
	}{{req.MaxBrowserSessions, &web}, {req.MaxDeviceSessions, &device}} {
		if v.in == nil {
			continue
		}
		if *v.in < -1 || *v.in > maxSessionLimit {
			return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, fmt.Sprintf("A limit must be between 1 and %d, 0 for none, or -1 for the organization's", maxSessionLimit))
		}
		*v.out = *v.in
	}
	now := store.Now()
	if _, err := s.st.DB.ExecContext(c.Context(), `INSERT INTO org_session_member_rules(org_id, member_id, exempt, max_web_sessions, max_device_sessions, updated, updated_by)
		VALUES(?,?,?,?,?,?,?) ON CONFLICT(org_id, member_id) DO UPDATE SET exempt=excluded.exempt, max_web_sessions=excluded.max_web_sessions,
		max_device_sessions=excluded.max_device_sessions, updated=excluded.updated, updated_by=excluded.updated_by`,
		m.id, memberID, exempt, web, device, now, c.userID); err != nil {
		return nil, err
	}
	return J{"MemberRule": J{"MemberID": memberID, "Exempt": exempt, "MaxBrowserSessions": web, "MaxDeviceSessions": device, "UpdateTime": now}}, nil
}

func (s *Server) deleteSessionMemberRule(c *ctx) (J, error) {
	m, err := c.requireOrgAdminFor("account.security_policy.update")
	if err != nil {
		return nil, err
	}
	if err := s.checkRuleMember(c, m, c.r.PathValue("id")); err != nil {
		return nil, err
	}
	if _, err := s.st.DB.ExecContext(c.Context(), `DELETE FROM org_session_member_rules WHERE org_id=? AND member_id=?`, m.id, c.r.PathValue("id")); err != nil {
		return nil, err
	}
	return J{}, nil
}

// checkRuleMember refuses a member that is not in the administrator's
// organization, or another administrator unless the caller is an Owner.
func (s *Server) checkRuleMember(c *ctx, m orgMembership, memberID string) error {
	var role int
	err := s.st.DB.QueryRowContext(c.Context(), `SELECT role FROM org_members WHERE id=? AND org_id=?`, memberID, m.id).Scan(&role)
	if errors.Is(err, sql.ErrNoRows) {
		return errf(http.StatusUnprocessableEntity, codeNotExists, "Member not found")
	}
	if err != nil {
		return err
	}
	return c.manages(c.db(), m, memberID, role)
}

// listMemberSignIns lists a member's sign-ins, each browser or device once,
// for an administrator: what it is, when it signed in and was last used,
// whether it is held at the limit, and the sessions it holds.
func (s *Server) listMemberSignIns(c *ctx) (J, error) {
	_, r, err := c.memberOf(c.r.PathValue("id"), true)
	if err != nil {
		return nil, err
	}
	out := []J{}
	if !r.userID.Valid {
		return J{"SignIns": out, "Limits": J{}}, nil
	}
	rules, err := s.sessionRulesOf(c.Context(), r.userID.String)
	if err != nil {
		return nil, err
	}
	all, err := s.signInsOf(c.Context(), r.userID.String)
	if err != nil {
		return nil, err
	}
	now := s.now()
	for _, g := range all {
		if !g.active(rules, now) {
			continue
		}
		_, name := clientName(s.brand(), g.appVersion)
		kind := "Browser"
		if g.kind == signInDevice {
			kind = "Device"
		}
		current := false
		for _, u := range g.uids {
			current = current || u == c.uid
		}
		out = append(out, J{
			"ID": g.id, "Kind": kind, "ClientName": name, "DeviceName": g.label,
			"CreateTime": g.created, "LastUsedTime": g.lastUsed, "Held": boolInt(g.held),
			"ByAdmin": boolInt(g.byAdmin), "Current": current, "Sessions": len(g.uids),
			// Not signed in yet: waiting for its second factor (it may be
			// someone who only has the password).
			"Waiting": boolInt(g.waiting),
		})
	}
	return J{"SignIns": out, "Limits": J{"MaxBrowserSessions": rules.maxWeb, "MaxDeviceSessions": rules.maxDevice}}, nil
}
