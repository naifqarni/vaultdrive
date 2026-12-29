package server

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/naifqarni/vaultdrive/internal/srpmod"
	"github.com/naifqarni/vaultdrive/internal/store"
)

const (
	accessTokenTTL  = 24 * time.Hour
	srpSessionTTL   = 5 * time.Minute
	maxLoginFails   = 10
	loginFailWindow = 15 * time.Minute
)

func (s *Server) coreRoutes() {
	for _, p := range []string{"/core/v4/auth/info", "/auth/v4/info"} {
		s.handle("POST "+p, false, s.authInfo)
	}
	for _, p := range []string{"/core/v4/auth", "/auth/v4"} {
		s.handle("POST "+p, false, s.authLogin)
		s.handle("DELETE "+p, true, s.authLogout)
	}
	for _, p := range []string{"/core/v4/auth/refresh", "/auth/v4/refresh", "/auth/refresh"} {
		s.handle("POST "+p, false, s.authRefresh)
	}
	for _, p := range []string{"/core/v4/auth/modulus", "/auth/v4/modulus"} {
		s.handle("GET "+p, false, func(c *ctx) (J, error) {
			return J{"Modulus": srpmod.Signed, "ModulusID": srpmod.ID}, nil
		})
	}
	// Scopes and feature flags are in account_password.go and account_settings.go.
	s.handle("GET /core/v4/users", true, s.getUser)
	s.handle("GET /core/v4/addresses", true, s.getAddresses)
	s.handle("GET /core/v4/keys/salts", true, s.getSalts)
	s.handle("GET /core/v4/keys/all", true, s.getPublicKeys)
	s.accountRoutes()
	for _, v := range []string{"v4", "v5", "v6"} {
		s.handle("GET /core/"+v+"/events/latest", true, s.coreLatestEvent)
	}
	// v4 and v5 carry the changed objects; v6 only names them (core_events.go).
	s.handle("GET /core/v4/events/{id}", true, s.coreEvents)
	s.handle("GET /core/v5/events/{id}", true, s.coreEvents)
	s.handle("GET /core/v6/events/{id}", true, s.coreEventsV6)
}

// defaultSessionMaxAge is how long refreshing can keep a session alive.
const defaultSessionMaxAge = 180 * 24 * time.Hour

func (s *Server) sessionMaxAge() time.Duration {
	if s.cfg.SessionMaxAge > 0 {
		return s.cfg.SessionMaxAge
	}
	return defaultSessionMaxAge
}

func hashToken(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}

func newToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// authenticate resolves the session from the x-pm-uid and Authorization headers.
func (s *Server) authenticate(c *ctx) error {
	uid := c.r.Header.Get("x-pm-uid")
	token, ok := strings.CutPrefix(c.r.Header.Get("Authorization"), "Bearer ")
	unauthorized := errf(http.StatusUnauthorized, 401, "Invalid access token")
	if !ok && uid != "" {
		// Web clients keep the access token in a cookie (see account_sessions.go).
		if ck, err := c.r.Cookie(authCookie + uid); err == nil {
			token, ok = ck.Value, true
		}
	}
	if uid == "" || !ok || token == "" {
		return unauthorized
	}
	// One read: the session, its previous token pair, its limit, and what
	// the organization's two-factor requirement needs (org_2fa_enforce.go).
	rs, err := store.GetRequestSession(c.Context(), s.st.DB, uid, memberStateDisabled, memberStateEnabled)
	if errors.Is(err, store.ErrNotFound) {
		return unauthorized
	}
	if err != nil {
		return err
	}
	userID, tenantID, limit := rs.UserID, rs.TenantID, rs.Limit
	suspended, memberState, held, byAdmin := rs.Suspended, rs.MemberState, rs.Held, rs.ByAdmin
	t := fromStoreTokens(rs.Tokens)
	p := fromStorePolicy(rs.Policy)
	st := sessionState{created: rs.Created, lastSeen: rs.LastSeen}
	ok, current := t.checkAccess(token, store.Now())
	if !ok {
		return unauthorized
	}
	// An organization's own host serves only its accounts, and once it
	// works they are served there only: a session elsewhere is refused on
	// every request, not only at sign-in (mayUseHost, org_home.go).
	if !s.tenantMayUseHost(c.r, tenantID) {
		return unauthorized
	}
	// Suspending or disabling ends the account's sessions; one made in
	// that very moment stops working here (session_tokens.go ends it at
	// its next refresh).
	if err := refusalFor(suspended, memberState); err != nil {
		return err
	}
	// The organization's session rules (org_sessions.go).
	st.rotatedAt = t.rotatedAt
	// A session an administrator opened as a member is the
	// administrator's, and gets an administrator's limits.
	role := p.role
	if byAdmin != 0 {
		role = memberRoleAdmin
	}
	if err := s.checkSessionPolicy(c, uid, userID, tenantID, role, st); err != nil {
		return err
	}
	if current {
		s.markUsed(c.Context(), "sessions", uid, t)
	}
	c.userID, c.uid, c.tenantID = userID, uid, tenantID
	// An organization may only be reached from its own networks
	// (org_networks.go).
	if err := s.checkNetwork(c.r, userID, tenantID); err != nil {
		return err
	}
	if limit == "" {
		if limit, err = s.twoFactorLimit(c.Context(), uid, userID, p); err != nil {
			return err
		}
	}
	// The organization's session limit, once the second factor is in
	// (org_session_limits.go): a held sign-in, or one counted again. A
	// member who must set up a second factor keeps that limit, but is
	// counted too.
	if held != 0 && (limit == "" || limit == limitTwoFactorSetup) {
		settled, err := s.settleSignIn(c, uid, userID)
		if err != nil {
			c.userID, c.uid, c.tenantID = "", "", ""
			return err
		}
		if limit == "" {
			limit = settled
		}
	}
	c.limit = limit
	// Sessions waiting for a second factor, recovery-phrase sign-ins, and
	// members who must set up a second factor may only call a few routes
	// (account_2fa.go, org_2fa_enforce.go).
	if err := s.checkLimit(c, limit); err != nil {
		if limit == limitTwoFactorSetup || limit == limitTwoFactorLocked {
			s.auditTwoFactorRefusal(c)
		}
		return err
	}
	// A full session of one of the organization's own accounts on its
	// address: the address works (org_home.go). Only after every check
	// above, so a suspended member, a blocked network or a sign-in still
	// waiting for its second factor cannot close the main address.
	if tenantID != "" && limit == "" {
		s.noteOrgHomeUsed(c, tenantID)
	}
	return nil
}

// lookupLogin finds a user by login name or by one of their addresses.
func (s *Server) lookupLogin(name string) (id string, salt, verifier []byte, err error) {
	l, err := store.LoginByNameOrEmail(context.TODO(), s.st.DB, strings.TrimSpace(name))
	return l.ID, l.Salt, l.Verifier, err
}

func (s *Server) authInfo(c *ctx) (J, error) {
	var req struct{ Username, Intent string }
	if err := c.body(&req); err != nil {
		return nil, errBadInput
	}
	// An address that signs in through its organization's identity provider
	// gets a challenge for that provider in place of a password challenge
	// (idp_oidc_signin.go).
	if req.Username != "" && req.Intent != "" && req.Intent != "Proton" {
		if res, err := s.ssoInfo(c, req.Username, req.Intent); res != nil || err != nil {
			return res, err
		}
	}
	if req.Username == "" {
		// A signed-in session asks for a challenge to prove its password again.
		if s.authenticate(c) != nil {
			return nil, errBadInput
		}
		name, err := store.UserName(c.Context(), c.db(), c.userID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				err = fmt.Errorf("user %s: %w", c.userID, sql.ErrNoRows) // signed in: the account is there
			}
			return nil, err
		}
		req.Username = name
	}
	reauth := c.userID != ""
	userID, salt, verifier, err := s.lookupLoginFor(c, req.Username)
	if local, domain, ok := strings.Cut(strings.TrimSpace(req.Username), "@"); errors.Is(err, sql.ErrNoRows) && ok &&
		strings.EqualFold(domain, c.domain()) {
		// "name@<this server's domain>" also names the account "name". The
		// sign-up form signs in that way right after creating the account,
		// before its address exists (POST /core/v4/addresses/setup).
		userID, salt, verifier, err = s.lookupLoginFor(c, local)
	}
	if err == nil && !reauth {
		// On an organization's custom domain only its own accounts sign in
		// (org_domains.go).
		if hide, herr := s.loginHostRefusal(c, userID); herr != nil {
			return nil, herr
		} else if hide {
			err = sql.ErrNoRows
		}
	}
	if err == nil && !reauth {
		// An organization that requires single sign-on: its members'
		// passwords stop signing them in (idp_oidc_signin.go). The answer is
		// the one an unknown name gets, so it does not tell anyone who the
		// organization's members are; the password then fails at /auth like
		// any wrong one. The web client sends these members to the provider
		// before they get here (ssoInfo); this is for a client that asks for
		// a password sign-in anyway, or a name without its address.
		if refused, rerr := s.passwordRefusedBySSO(c.db(), userID); rerr != nil {
			return nil, rerr
		} else if refused {
			err = sql.ErrNoRows
		}
	}
	if errors.Is(err, sql.ErrNoRows) {
		// Answer unknown names with stable fake parameters, so the response
		// does not reveal which accounts exist.
		userID = ""
		// Seeded with the name as the lookup reads it, so that the
		// spellings of one name, which would all find the same account,
		// all get the same parameters too.
		fake := strings.ToLower(strings.TrimSpace(req.Username))
		if local, domain, ok := strings.Cut(fake, "@"); ok && strings.EqualFold(domain, c.domain()) {
			fake = local
		}
		m := hmac.New(sha256.New, s.secret)
		m.Write([]byte("fake-login:" + fake))
		seed := m.Sum(nil)
		salt = seed[:10]
		verifier = make([]byte, 256)
		for i := 0; i < 255; i += sha256.Size {
			block := sha256.Sum256(append(seed, byte(i)))
			copy(verifier[i:], block[:])
		}
		verifier[255] = 0 // keep it below the modulus (little endian)
	} else if err != nil {
		return nil, err
	}
	srv, srpSecret, err := newSRPServer(verifier)
	if err != nil {
		return nil, err
	}
	challenge, err := srv.GenerateChallenge()
	if err != nil {
		return nil, err
	}
	id := newToken()
	if err := s.putSRP(c.Context(), id, &srpSession{server: srv, secret: srpSecret, verifier: verifier, user: userID, name: strings.ToLower(req.Username), expires: time.Now().Add(srpSessionTTL)}); err != nil {
		return nil, err
	}
	res := J{
		"Version":         4,
		"Modulus":         srpmod.Signed,
		"ServerEphemeral": base64.StdEncoding.EncodeToString(challenge),
		"Salt":            base64.StdEncoding.EncodeToString(salt),
		"SRPSession":      id,
	}
	if reauth && userID == c.userID {
		// Re-authentication asks for the second factor too.
		tf, err := s.twoFactorChallenge(c, userID)
		if err != nil {
			return nil, err
		}
		res["2FA"] = tf
	}
	return res, nil
}

func (s *Server) authLogin(c *ctx) (J, error) {
	var req struct {
		Username, ClientEphemeral, ClientProof, SRPSession string
		SSOResponseToken                                   string
		PersistentCookies                                  int
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.SSOResponseToken != "" {
		return s.ssoLogin(c, req.SSOResponseToken, req.PersistentCookies == 1)
	}
	name := strings.ToLower(req.Username)
	wrong := errf(http.StatusUnprocessableEntity, codeWrongCredentials, "Incorrect login credentials. Please try again")

	sess := s.takeSRP(c.Context(), req.SRPSession)
	if sess != nil && sess.name != name {
		sess = nil // a challenge for another login name
	}
	limits := s.loginLimits(c.r, loginFailKey(sess, req.Username))
	if s.limited(limits) {
		// 422, not 429: clients retry a 429 after Retry-After (and Windows
		// blocks the whole host), while a 422 ends the attempt cleanly.
		s.m.signIns.With("limited").Inc()
		return nil, errf(422, codeTooManyAttempts, "Too many failed login attempts. Please try again later")
	}

	fail := func() (J, error) {
		s.m.signIns.With("wrong").Inc()
		s.failedAll(limits)
		if sess != nil && sess.user != "" {
			s.auditFailure(c, sess.user, "auth.login_failed")
		}
		return nil, wrong
	}
	if sess == nil || sess.mnemonic || sess.expires.Before(time.Now()) {
		return fail()
	}
	eph, err1 := base64.StdEncoding.DecodeString(req.ClientEphemeral)
	proof, err2 := base64.StdEncoding.DecodeString(req.ClientProof)
	if err1 != nil || err2 != nil {
		return fail()
	}
	serverProof, err := sess.server.VerifyProofs(eph, proof)
	if err != nil || sess.user == "" {
		return fail()
	}
	// An account that signs in through an identity provider has no sign-in
	// password, whatever verifier its row holds.
	if sso, err := isSSO(c.db(), sess.user); err != nil || sso {
		return fail()
	}
	if ok, err := s.mayUseHost(c.r, sess.user); err != nil || !ok {
		return fail()
	}
	// The organization's rules for a password sign-in (org_policy.go).
	if err := s.orgPasswordSignInRules(c, sess.user, limits); err != nil {
		return nil, err
	}
	s.succeededAll(limits)
	s.m.signIns.With("ok").Inc()

	res, uid, err := s.startSession(c, sess.user, req.PersistentCookies == 1)
	if err != nil {
		return nil, err
	}
	res["ServerProof"] = base64.StdEncoding.EncodeToString(serverProof)
	// A password sign-in proves the password is not lost, which ends a
	// pending account recovery (account_recovery_session.go).
	if err := s.cancelSessionRecovery(sess.user, recoveryReasonAuthentication); err != nil {
		return nil, err
	}
	if err := s.addLoginTwoFactor(c, uid, sess.user, res); err != nil {
		return nil, err
	}
	if res["TwoFactor"] == 0 {
		// Past the grace period of an organization's two-factor
		// requirement, a member with no factor can only set one up.
		if kind, err := s.effectiveLimit(c.Context(), uid); err != nil {
			return nil, err
		} else if kind == limitTwoFactorSetup {
			res["Scope"], res["Scopes"] = kind, []string{kind}
		}
	}
	return res, nil
}

// startSession signs userID in and builds the sign-in answer, without the
// parts that depend on how they proved who they are.
func (s *Server) startSession(c *ctx, userID string, persistent bool) (J, string, error) {
	// The organization's limit on browsers and devices signed in at once
	// (org_session_limits.go).
	kind := signInKindOf(c.r.Header.Get("x-pm-appversion"))
	// Deferred in a function of its own, so a panic releases the lock too.
	uid, access, refresh, guestCookie, err := func() (uid, access, refresh string, guestCookie bool, err error) {
		defer s.lockSignIns(userID)()
		state, err := s.newSignInDecision(c, userID, kind, true)
		if err != nil {
			return "", "", "", false, err
		}
		uid, access, refresh, guestCookie, err = s.newSignInSession(c, userID)
		if err == nil {
			err = s.markSignIn(c, uid, kind, state)
		}
		return uid, access, refresh, guestCookie, err
	}()
	if err != nil {
		return nil, "", err
	}
	localID, err := s.assignLocalID(c, uid, userID)
	if err != nil {
		return nil, "", err
	}
	if err := s.openPQUpgrade(uid); err != nil {
		return nil, "", err
	}
	if persistent {
		if err := store.SetSessionPersistent(c.Context(), c.db(), uid, true); err != nil {
			return nil, "", err
		}
	}
	res := sessionJSON(uid, access, refresh)
	res["UserID"] = userID
	res["PasswordMode"] = 1
	res["TemporaryPassword"] = 0
	res["LocalID"] = localID
	if res["EventID"], err = s.latestUserEvent(userID); err != nil {
		return nil, "", err
	}
	if err := s.addRecoveryHints(userID, res); err != nil {
		return nil, "", err
	}
	if guestCookie {
		if err := s.setSessionCookies(c, uid, access, refresh); err != nil {
			return nil, "", err
		}
	}
	return res, uid, nil
}

// newSignInSession makes the session a sign-in gives. Web clients sign in
// over a guest session and keep using its UID, with the tokens in cookies:
// the guest session becomes the signed-in one, and guestCookie says that the
// new tokens go in cookies too (setSessionCookies). Other clients get a new
// session.
func (s *Server) newSignInSession(c *ctx, userID string) (uid, access, refresh string, guestCookie bool, err error) {
	if !s.authenticateGuest(c) {
		uid, access, refresh, err = s.newSession(userID)
		return uid, access, refresh, false, err
	}
	_, cookieErr := c.r.Cookie(authCookie + c.uid)
	guestCookie = cookieErr == nil && c.r.Header.Get("Authorization") == ""
	uid, access, refresh, err = s.newSessionWithUID(c.uid, userID)
	c.uid = ""
	return uid, access, refresh, guestCookie, err
}

func sessionJSON(uid, access, refresh string) J {
	return J{
		"UID": uid, "AccessToken": access, "RefreshToken": refresh,
		"TokenType": "Bearer", "ExpiresIn": int(accessTokenTTL.Seconds()),
		"Scope": "full self drive", "Scopes": []string{"full", "self", "drive"},
	}
}

func (s *Server) authRefresh(c *ctx) (J, error) {
	var req struct{ UID, RefreshToken string }
	if err := c.bodyOpt(&req); err != nil {
		return nil, err
	}
	if req.UID == "" {
		req.UID = c.r.Header.Get("x-pm-uid")
	}
	fromCookie := false
	if req.RefreshToken == "" {
		req.RefreshToken, fromCookie = refreshCookieToken(c.r, req.UID), true
	}
	table := "sessions"
	guest, err := store.IsGuestSession(c.Context(), c.db(), req.UID)
	if err != nil {
		return nil, err
	}
	if guest {
		table = "guest_sessions"
	} else {
		// A session is renewed only where it may be used (authenticate):
		// left as it is, so that it still works on its own address.
		tenant, err := store.SessionTenant(c.Context(), c.db(), req.UID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		if err == nil && !s.tenantMayUseHost(c.r, tenant) {
			return nil, errInvalidRefresh
		}
	}
	access, refresh, result, err := s.rotateSession(c.Context(), table, req.UID, req.RefreshToken)
	if err != nil {
		return nil, err
	}
	if result != refreshRotated && result != refreshReplayed {
		return nil, s.refreshFailed(c, table, req.UID, result)
	}
	s.m.refreshes.With(string(result)).Inc()
	if fromCookie {
		// A cookie session gets its new tokens as cookies only.
		if err := s.setSessionCookies(c, req.UID, access, refresh); err != nil {
			return nil, err
		}
		return J{"UID": req.UID}, nil
	}
	res := sessionJSON(req.UID, access, refresh)
	if table == "guest_sessions" {
		res["Scope"], res["Scopes"] = "", []string{}
	} else if kind, err := s.effectiveLimit(c.Context(), req.UID); err != nil {
		return nil, err
	} else if kind != "" {
		res["Scope"], res["Scopes"] = kind, []string{kind}
	}
	return res, nil
}

func (s *Server) authLogout(c *ctx) (J, error) {
	s.m.sessionsEnded.With("signout").Inc()
	// Signing out also signs out the apps opened from this session.
	return J{}, s.endSession(c, c.uid, true)
}

// usedSpace is the number of stored bytes on all volumes of a user. An
// organization's shared drive has its own allowance and is not counted,
// whoever holds it.
//
// context.TODO(): inside a transaction the read keeps its scope.
func (s *Server) usedSpace(q store.Querier, userID string) (int64, error) {
	return store.UsedSpace(context.TODO(), q, userID)
}

// volumeSpace is the storage used and allowed where a volume's bytes are
// counted: the volume itself for an organization's shared drive, and
// otherwise everything its owner stores.
func (s *Server) volumeSpace(q store.Querier, volumeID string) (used, maxSpace int64, err error) {
	used, maxSpace, err = store.VolumeSpace(context.TODO(), q, volumeID)
	if errors.Is(err, store.ErrNotFound) {
		// The volume or its owner went: callers treat it as a failed
		// read, never as "not found" for the request.
		err = fmt.Errorf("volume space: %s: %w", volumeID, sql.ErrNoRows)
	}
	return used, maxSpace, err
}

// primaryEmail is the first address of a user; sql.ErrNoRows when it has
// none.
func (s *Server) primaryEmail(userID string) (string, error) {
	email, err := store.FirstAddressEmail(context.TODO(), s.st.DB, userID)
	if err == nil && email == "" {
		err = sql.ErrNoRows
	}
	return publicEmail(email), err
}

func (s *Server) getUser(c *ctx) (J, error) {
	u, err := s.userJSON(c.db(), c.userID)
	if err != nil {
		return nil, err
	}
	if u["AccountRecovery"] != nil {
		if u["AccountRecovery"], err = s.accountRecoveryJSON(c.userID, c.uid); err != nil {
			return nil, err
		}
	}
	return J{"User": u}, nil
}

// userJSON is the User object of core/v4/users and of core events.
func (s *Server) userJSON(q querier, userID string) (J, error) {
	prof, err := store.GetUserProfile(context.TODO(), q, userID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			err = fmt.Errorf("user %s: %w", userID, sql.ErrNoRows)
		}
		return nil, err
	}
	name, display, maxSpace, created, sso, ssoTemporary := prof.Name, prof.DisplayName, prof.MaxSpace, prof.Created, prof.SSO, prof.SSOTemporary
	email, err := s.primaryEmail(userID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err // a freshly signed-up user has no address yet
	}
	used, err := s.usedSpace(q, userID)
	if err != nil {
		return nil, err
	}
	ukeys, err := store.AccountUserKeys(context.TODO(), q, userID)
	if err != nil {
		return nil, err
	}
	keys := []J{}
	for _, k := range ukeys {
		// Inactive: replaced by a password reset, still locked with the
		// old password (account_reset_email.go).
		keys = append(keys, J{"ID": k.ID, "Version": 3, "Primary": k.Primary, "Active": k.Active, "PrivateKey": k.PrivateKey, "RecoverySecret": nil, "RecoverySecretSignature": nil})
	}
	if err := s.addRecoverySecrets(userID, keys); err != nil {
		return nil, err
	}
	mnemonicStatus, err := s.mnemonicStatus(userID)
	if err != nil {
		return nil, err
	}
	accountRecovery, err := s.accountRecoveryJSON(userID, "")
	if err != nil {
		return nil, err
	}
	// With the server's plan, every account is subscribed to every product
	// and is either the admin of its organization or a member of one.
	subscribed, role, private := 0, 0, 1
	if s.planEnabled() {
		org, err := s.orgOf(q, userID)
		if err != nil {
			return nil, err
		}
		subscribed, role, private = productAll, org.role, org.private
	}
	return J{
		"ID": userID, "Name": publicEmail(name), "DisplayName": display, "Email": email,
		"Currency": "USD", "Credit": 0, "Type": 1, "CreateTime": created,
		"MaxSpace": maxSpace, "MaxUpload": maxSpace, "UsedSpace": used,
		"ProductUsedSpace": J{"Calendar": 0, "Contact": 0, "Drive": used, "Mail": 0, "Pass": 0},
		"MaxDriveSpace":    maxSpace, "UsedDriveSpace": used,
		"Subscribed": subscribed, "Services": productAll, "Role": role, "Private": private, "Delinquent": 0,
		"MnemonicStatus": mnemonicStatus, "ToMigrate": 0, "Idle": 0,
		"AccountRecovery": accountRecovery,
		"MaxBaseSpace":    maxSpace, "UsedBaseSpace": used, "NumAI": 0, "NumLumo": 0, "DriveEarlyAccess": 0,
		// The web client reads these unconditionally (e.g. Flags.sso while
		// starting up), so they must be present.
		"Flags": J{
			"protected": false, "drive-early-access": false, "onboard-checklist-storage-granted": false,
			"has-temporary-password": ssoTemporary, "test-account": false, "no-login": false,
			"no-proton-address": false, "recovery-attempt": false, "pass-lifetime": false,
			"pass-from-sl": false, "sso": sso, "has-a-byoe-address": false,
			"delegated-access": false, "org-access": false,
		},
		"HasMultipleSubscriptions": false, "ForbiddenProducts": []any{},
		"Keys": keys,
	}, nil
}

func (s *Server) getAddresses(c *ctx) (J, error) {
	out, err := s.addressList(c)
	if err != nil {
		return nil, err
	}
	return J{"Addresses": out, "Total": len(out)}, nil
}

// addressList is the caller's addresses with their keys, as GET
// /core/v4/addresses and the core event loop show them.
func (s *Server) addressList(c *ctx) ([]J, error) {
	addrs, err := store.AccountAddresses(c.Context(), c.db(), c.userID)
	if err != nil {
		return nil, err
	}
	out := []J{}
	for _, ad := range addrs {
		a := J{
			"ID": ad.ID, "Email": publicEmail(ad.Email), "Send": 1, "Receive": 1, "Status": 1, "Type": 1, "Order": ad.Order, "Priority": ad.Order,
			"DisplayName": ad.DisplayName, "Signature": ad.Signature, "HasKeys": 0, "ProtonMX": false, "ConfirmationState": 1,
			"DomainID": nil, "CatchAll": false, "SignedKeyList": nil, "Keys": []J{},
		}
		for _, k := range ad.Keys {
			a["HasKeys"] = 1
			a["Keys"] = append(a["Keys"].([]J), J{
				"ID": k.ID, "Version": 3, "Primary": k.Primary, "Active": boolInt(k.Active), "Flags": keyFlags(k.Active) & k.Flags,
				"PrivateKey": k.PrivateKey, "PublicKey": k.PublicKey, "Token": k.Token, "Signature": k.Signature,
			})
		}
		out = append(out, a)
	}
	for _, a := range out {
		if a["SignedKeyList"], err = latestSKL(s.st.DB, a["ID"].(string)); err != nil {
			return nil, err
		}
	}
	// Addresses on the server's domain belong to the organization's domain
	// (GET /domains). Other addresses are a user's own email, such as a work
	// address (memberEmail): external addresses, as Proton calls them. The
	// Account app marks an address with neither "orphan".
	suffix := "@" + strings.ToLower(c.domain())
	var orgID string
	if s.planEnabled() {
		if org, err := s.findOrg(c.db(), c.userID); err == nil {
			orgID = org.id
		}
	}
	for _, a := range out {
		switch {
		case !strings.HasSuffix(strings.ToLower(a["Email"].(string)), suffix):
			a["Type"] = addressTypeExternal
		case orgID != "":
			a["DomainID"] = "domain-" + orgID
		}
	}
	return out, nil
}

// addressTypeExternal is the Type of an address that is not on the server's
// domain: a user's own email address.
const addressTypeExternal = 5

func (s *Server) getSalts(c *ctx) (J, error) {
	keySalt, ks, err := store.KeySalts(c.Context(), c.db(), c.userID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			err = fmt.Errorf("key salts of %s: %w", c.userID, sql.ErrNoRows) // signed in: the account is there
		}
		return nil, err
	}
	salts := []J{}
	for _, k := range ks {
		// A key a password reset replaced is still locked with the old
		// password, under the old salt.
		salt := keySalt
		if k.OldSalt != "" {
			salt = k.OldSalt
		}
		salts = append(salts, J{"ID": k.ID, "KeySalt": salt})
	}
	return J{"KeySalts": salts}, nil
}

// getPublicKeys returns the public address keys of an account the caller may
// reach: in their own organization (with its guests), in a linked one, or
// between personal accounts (org_links.go). Any other address answers as one
// that does not exist, so sharing with it goes the way of a guest.
func (s *Server) getPublicKeys(c *ctx) (J, error) {
	email := c.r.URL.Query().Get("Email")
	_, addrID, found, err := s.addressFor(c.db(), c.tenantID, email)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, errf(http.StatusUnprocessableEntity, 33102, "This address does not exist")
	}
	pubs, err := store.AddressPublicKeysOf(c.Context(), c.db(), addrID)
	if err != nil {
		return nil, err
	}
	keys := []J{}
	for _, k := range pubs {
		keys = append(keys, J{"Flags": keyFlags(k.Active) & k.Flags, "PublicKey": k.PublicKey, "Source": 0})
	}
	if len(keys) == 0 {
		return nil, errf(http.StatusUnprocessableEntity, 33102, "This address does not exist")
	}
	skl, err := latestSKL(s.st.DB, addrID)
	if err != nil {
		return nil, err
	}
	return J{
		"Address":  J{"Keys": keys, "SignedKeyList": skl},
		"CatchAll": nil, "Unverified": nil, "Warnings": []string{}, "ProtonMX": true, "IsProton": 1,
	}, nil
}
