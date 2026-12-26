package server

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"database/sql"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Two-factor authentication: TOTP (an authenticator app) with single-use
// recovery codes, and FIDO2 security keys (account_2fa_fido2.go).
//
// A password sign-in of a user with two-factor authentication gives a
// session limited to the "twofactor" scope. It can only send the second
// factor to POST /auth/v4/2fa, sign out, or sign in again with the recovery
// phrase (account_recovery.go) to switch two-factor authentication off.
//
// Re-authentication for sensitive settings asks for the second factor next
// to the password proof (TwoFactorCode or FIDO2, see srpProof).

// Bits of 2FA.Enabled.
const (
	twoFactorTOTP  = 1
	twoFactorFIDO2 = 2
)

const (
	codeTOTPWrong       = 12060 // the web client shows this one under the confirmation field
	totpPeriod          = 30
	totpDigits          = 6
	recoveryCodeCount   = 10
	maxTwoFactorFails   = 5
	limitTwoFactor      = "twofactor"
	limitMnemonic       = "mnemonic"
	twoFactorWrongText  = "Incorrect code. Please try again"
	twoFactorNeededText = "Two-factor authentication is required"
)

// maxTwoFactorAccountFails is how many wrong second factors an account
// accepts per loginFailWindow, from all its sessions together. The
// per-session limit alone is no limit: whoever knows the password signs in
// again for five more guesses each time.
const maxTwoFactorAccountFails = 10

// Routes a limited session may call, by limit kind.
var sessionLimitRoutes = map[string]map[string]bool{
	limitTwoFactor: {
		"POST /auth/v4/2fa":             true,
		"DELETE /auth/v4":               true,
		"DELETE /core/v4/auth":          true,
		"GET /auth/v4/scopes":           true,
		"GET /core/v4/auth/scopes":      true,
		"POST /auth/v4/mnemonic/info":   true,
		"POST /auth/v4/mnemonic/reauth": true,
	},
	limitTwoFactorLocked: {
		"DELETE /auth/v4":          true,
		"DELETE /core/v4/auth":     true,
		"GET /auth/v4/scopes":      true,
		"GET /core/v4/auth/scopes": true,
	},
	limitMnemonic: {
		"GET /core/v4/settings/mnemonic/reset":  true,
		"POST /core/v4/settings/mnemonic/reset": true,
		// The organization's password rules, for the new password.
		"GET /auth/v4/password-policies": true,
		"GET /core/v4/users":             true,
		"DELETE /auth/v4":                true,
		"DELETE /core/v4/auth":           true,
		"GET /auth/v4/scopes":            true,
		"GET /core/v4/auth/scopes":       true,
	},
}

func (s *Server) account2FARoutes() {
	s.handle("POST /auth/v4/2fa", true, s.authSecondFactor)
	s.handle("GET /core/v4/settings/2fa/totp/secret", true, s.totpSecret)
	s.handle("POST /core/v4/settings/2fa/totp", true, s.enableTOTP)
	s.handle("PUT /core/v4/settings/2fa/totp", true, s.disableTOTP)
	s.handle("PUT /core/v4/settings/2fa", true, s.disableTwoFactor)
	s.fido2Routes()
}

// sessionLimit returns the limit kind of a session, or "" for a full session.
// A database error is returned, never read as "no limit": callers refuse
// the request rather than treat a limited session as a full one.
func (s *Server) sessionLimit(uid string) (string, error) {
	var kind string
	err := s.st.DB.QueryRow(`SELECT kind FROM session_limits WHERE uid=?`, uid).Scan(&kind)
	return kind, ignoreNoRows(err)
}

func (s *Server) setSessionLimit(uid, kind string) error {
	if kind == "" {
		_, err := s.st.DB.Exec(`DELETE FROM session_limits WHERE uid=?`, uid)
		return err
	}
	_, err := s.st.DB.Exec(`INSERT INTO session_limits(uid,kind) VALUES(?,?)
		ON CONFLICT(uid) DO UPDATE SET kind=excluded.kind`, uid, kind)
	return err
}

// checkLimit refuses a route that a limited session may not call.
func (s *Server) checkLimit(c *ctx, kind string) error {
	if kind == "" || sessionLimitRoutes[kind][c.r.Method+" "+c.r.URL.Path] {
		return nil
	}
	msg := "Please complete two-factor authentication"
	switch kind {
	case limitMnemonic:
		msg = "This session can only reset the password"
	case limitTwoFactorSetup:
		if twoFactorSetupAllows(c.r.Method, c.r.URL.Path) {
			return nil
		}
		// The web apps send the member to their two-factor settings when
		// they see this (web/scripts/twofactor-setup-redirect.mjs).
		return &apiError{Status: http.StatusForbidden, Code: codeMissingScope, Message: twoFactorSetupText,
			Details: J{"TwoFactorSetup": 1}}
	case limitTwoFactorLocked:
		msg = twoFactorLockedText
	case limitSessionChoice:
		if sessionChoiceAllows(c.r.Method, c.r.URL.Path) {
			return s.checkHeldSignOut(c)
		}
		if c.r.Method == http.MethodPost && c.r.URL.Path == "/auth/v4/sessions/forks" {
			return nil // pushFork answers with the "Session limit reached" page
		}
		msg = sessionChoiceText
	}
	return errf(http.StatusForbidden, codeMissingScope, msg)
}

// twoFactorEnabled returns the 2FA.Enabled bitmask of a user.
func (s *Server) twoFactorEnabled(userID string) (int, error) {
	var totp, keys int
	err := s.st.DB.QueryRow(`SELECT
		(SELECT COUNT(*) FROM totp WHERE user_id=?1 AND secret IS NOT NULL),
		(SELECT COUNT(*) FROM fido2_keys WHERE user_id=?1)`, userID).Scan(&totp, &keys)
	enabled := 0
	if totp > 0 {
		enabled |= twoFactorTOTP
	}
	if keys > 0 {
		enabled |= twoFactorFIDO2
	}
	return enabled, err
}

// twoFactorSettings is the 2FA object of the user settings.
func (s *Server) twoFactorSettings(userID string) (J, error) {
	enabled, err := s.twoFactorEnabled(userID)
	if err != nil {
		return nil, err
	}
	keys, err := s.registeredKeys(userID)
	if err != nil {
		return nil, err
	}
	return J{"Enabled": enabled, "Allowed": twoFactorTOTP | twoFactorFIDO2, "ExpirationTime": nil, "U2FKeys": []J{}, "RegisteredKeys": keys}, nil
}

// twoFactorChallenge is the 2FA object of a sign-in or re-authentication
// answer: which factors the user has and, for security keys, a challenge.
func (s *Server) twoFactorChallenge(c *ctx, userID string) (J, error) {
	enabled, err := s.twoFactorEnabled(userID)
	if err != nil {
		return nil, err
	}
	fido := J{"AuthenticationOptions": nil, "RegisteredKeys": []J{}}
	if enabled&twoFactorFIDO2 != 0 {
		if fido, err = s.fido2AuthenticationOptions(c, userID); err != nil {
			return nil, err
		}
	}
	return J{"Enabled": enabled, "TOTP": enabled & twoFactorTOTP, "FIDO2": fido}, nil
}

// addLoginTwoFactor adds the 2FA object to a sign-in answer and limits the
// new session when a second factor is needed.
func (s *Server) addLoginTwoFactor(c *ctx, uid, userID string, res J) error {
	tf, err := s.twoFactorChallenge(c, userID)
	if err != nil {
		return err
	}
	res["2FA"] = tf
	res["TwoFactor"] = tf["Enabled"]
	if tf["Enabled"] == 0 {
		return nil
	}
	res["Scope"], res["Scopes"] = limitTwoFactor, []string{limitTwoFactor}
	return s.setSessionLimit(uid, limitTwoFactor)
}

func (s *Server) authSecondFactor(c *ctx) (J, error) {
	var req struct {
		TwoFactorCode string
		FIDO2         *fido2Assertion
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	limit, err := s.sessionLimit(c.uid)
	if err != nil {
		return nil, err
	}
	if limit == limitTwoFactor {
		if _, err := s.verifySecondFactor(c, c.userID, req.TwoFactorCode, req.FIDO2, true); err != nil {
			var ae *apiError
			if errors.As(err, &ae) && ae.Message == twoFactorWrongText {
				s.auditFailure(c, c.userID, "auth.second_factor_failed")
			}
			return nil, err
		}
		if err := s.setSessionLimit(c.uid, ""); err != nil {
			return nil, err
		}
		// The organization's session limit, counted again now that this
		// sign-in is complete (org_session_limits.go): past it, the
		// sign-in is held or refused here, not on its next request.
		if limit, err := s.settleSignIn(c, c.uid, c.userID); err != nil {
			return nil, err
		} else if limit == limitSessionChoice {
			c.limit = limit
		}
		// When, for reactivating the recovery phrase right after sign-in
		// (setMnemonic). It does not unlock the "password" scope.
		if _, err := c.db().Exec(`INSERT INTO session_info(uid,second_factor_at) VALUES(?,?)
			ON CONFLICT(uid) DO UPDATE SET second_factor_at=excluded.second_factor_at`, c.uid, store.Now()); err != nil {
			return nil, err
		}
	}
	full := sessionJSON("", "", "")
	return J{"Scope": full["Scope"], "Scopes": full["Scopes"]}, nil
}

// verifySecondFactor checks the second factor of a user. It reports whether
// the user is now fully authenticated: true when a factor was checked or the
// user has none. Without a factor it fails if required, and otherwise
// reports false.
func (s *Server) verifySecondFactor(c *ctx, userID, code string, fido *fido2Assertion, required bool) (bool, error) {
	enabled, err := s.twoFactorEnabled(userID)
	if err != nil || enabled == 0 {
		return err == nil, err
	}
	if code == "" && fido == nil {
		if required {
			return false, errf(http.StatusUnprocessableEntity, codeWrongCredentials, twoFactorNeededText)
		}
		return false, nil
	}
	// Each attempt is counted, against the session and the account, before
	// it is checked, and refused if either has no attempts left: parallel
	// guesses cannot all pass the limits before any of them is counted.
	tooMany := errf(http.StatusUnprocessableEntity, codeTooManyAttempts, "Too many failed attempts. Please try again later")
	s.mu.Lock()
	fc := s.twoFAFails[c.uid]
	if fc != nil && time.Since(fc.since) > loginFailWindow {
		fc = nil
	}
	if fc != nil && fc.n >= maxTwoFactorFails {
		s.mu.Unlock()
		return false, tooMany
	}
	if fc == nil {
		fc = &failCount{since: time.Now()}
		s.twoFAFails[c.uid] = fc
	}
	fc.n++
	n := fc.n
	s.mu.Unlock()
	unreserveSession := func() {
		s.mu.Lock()
		if cur := s.twoFAFails[c.uid]; cur == fc && cur.n > 0 {
			cur.n--
		}
		s.mu.Unlock()
	}
	accountKey := "2fa-user:" + userID
	if !s.reserve(accountKey, maxTwoFactorAccountFails) {
		unreserveSession()
		return false, tooMany
	}
	ok := false
	switch {
	case fido != nil && enabled&twoFactorFIDO2 != 0:
		ok, err = s.verifyFIDO2Assertion(c, userID, fido)
	case code != "" && enabled&twoFactorTOTP != 0:
		ok, err = s.checkTOTPOrRecoveryCode(userID, code)
	}
	if err != nil {
		unreserveSession()
		s.unreserve(accountKey)
		return false, err
	}
	if !ok {
		// Counted already. A sign-in that keeps failing its second factor
		// is ended, so a guessed password does not allow unlimited code
		// guesses.
		limit, err := s.sessionLimit(c.uid)
		if err != nil {
			return false, err
		}
		if n >= maxTwoFactorFails && limit == limitTwoFactor {
			s.m.sessionsEnded.With("twofactor").Inc()
			if err := s.endSession(c, c.uid, false); err != nil {
				return false, err
			}
		}
		return false, errf(http.StatusUnprocessableEntity, codeWrongCredentials, twoFactorWrongText)
	}
	s.mu.Lock()
	delete(s.twoFAFails, c.uid)
	s.mu.Unlock()
	s.succeeded(accountKey)
	return true, nil
}

// signInSecondFactorRecent reports whether the session gave its second
// factor to sign in within the "password" scope's lifetime.
func (s *Server) signInSecondFactorRecent(c *ctx) bool {
	var at int64
	if err := c.db().QueryRow(`SELECT second_factor_at FROM session_info WHERE uid=?`, c.uid).Scan(&at); err != nil {
		return false // no row, or the database failed: not proven
	}
	return at > 0 && at >= time.Now().Add(-passwordScopeTTL).Unix()
}

// hasTwoFactorScope reports whether the session proved the second factor
// along with its last password proof, or the user needs none.
func (s *Server) hasTwoFactorScope(c *ctx) bool {
	enabled, err := s.twoFactorEnabled(c.userID)
	if err != nil {
		return false
	}
	if enabled == 0 {
		return true
	}
	var until int64
	if err := c.db().QueryRow(`SELECT until FROM session_scope_2fa WHERE uid=?`, c.uid).Scan(&until); err != nil {
		return false // no row, or the database failed: not proven
	}
	return until >= store.Now()
}

func (s *Server) grantTwoFactorScope(uid string, until int64) error {
	_, err := s.st.DB.Exec(`INSERT INTO session_scope_2fa(uid,until) VALUES(?,?)
		ON CONFLICT(uid) DO UPDATE SET until=excluded.until`, uid, until)
	return err
}

// TOTP (RFC 6238 with SHA-1, 6 digits, 30 second steps, as the web client
// shows in its setup screen).

var base32NoPad = base32.StdEncoding.WithPadding(base32.NoPadding)

func totpCode(secret []byte, step int64) string {
	m := hmac.New(sha1.New, secret)
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], uint64(step))
	m.Write(b[:])
	sum := m.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	v := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", v%1000000)
}

// matchTOTP finds the step, one step either side of now, at which code is
// valid and that is later than lastStep. It returns 0 if there is none.
func matchTOTP(secret string, code string, lastStep int64) int64 {
	key, err := base32NoPad.DecodeString(strings.ToUpper(secret))
	if err != nil || len(code) != totpDigits {
		return 0
	}
	now := time.Now().Unix() / totpPeriod
	for step := now - 1; step <= now+1; step++ {
		if step > lastStep && hmac.Equal([]byte(totpCode(key, step)), []byte(code)) {
			return step
		}
	}
	return 0
}

func isDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

// checkTOTPOrRecoveryCode accepts a current TOTP code (each step once) or
// an unused recovery code, which is then spent.
func (s *Server) checkTOTPOrRecoveryCode(userID, code string) (bool, error) {
	code = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(code), " ", ""))
	if isDigits(code) && len(code) == totpDigits {
		var secret string
		var last int64
		err := s.st.DB.QueryRow(`SELECT secret, last_step FROM totp WHERE user_id=? AND secret IS NOT NULL`, userID).Scan(&secret, &last)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if secret, err = s.st.OpenString(store.SealTOTP, userID, secret); err != nil {
			return false, err
		}
		if secret == "" {
			return false, nil // no seed: no code matches
		}
		step := matchTOTP(secret, code, last)
		if step == 0 {
			return false, nil
		}
		// The step is recorded only if no other request used it meanwhile.
		res, err := s.st.DB.Exec(`UPDATE totp SET last_step=? WHERE user_id=? AND last_step<?`, step, userID, step)
		if err != nil {
			return false, err
		}
		n, _ := res.RowsAffected()
		return n == 1, nil
	}
	res, err := s.st.DB.Exec(`DELETE FROM totp_recovery_codes WHERE user_id=? AND code_hash=?`, userID, hashToken(code))
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

func (s *Server) totpSecret(c *ctx) (J, error) {
	enabled, err := s.twoFactorEnabled(c.userID)
	if err != nil {
		return nil, err
	}
	if enabled&twoFactorTOTP != 0 {
		return nil, errf(http.StatusUnprocessableEntity, codeAlreadyExists, "An authenticator app is already set up")
	}
	key := make([]byte, 20)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	secret := base32NoPad.EncodeToString(key)
	sealed, err := s.st.SealString(store.SealTOTP, c.userID, secret)
	if err != nil {
		return nil, err
	}
	if _, err := c.db().Exec(`INSERT INTO totp(user_id,pending) VALUES(?,?)
		ON CONFLICT(user_id) DO UPDATE SET pending=excluded.pending`, c.userID, sealed); err != nil {
		return nil, err
	}
	return J{"Secret": secret}, nil
}

func (s *Server) enableTOTP(c *ctx) (J, error) {
	var req struct {
		srpProof
		TOTPConfirmation string
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	proof, err := s.requirePassword(c, req.srpProof)
	if err != nil {
		return nil, err
	}
	var pending sql.NullString
	var secret sql.NullString
	err = c.db().QueryRow(`SELECT pending, secret FROM totp WHERE user_id=?`, c.userID).Scan(&pending, &secret)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if secret.Valid {
		return nil, errf(http.StatusUnprocessableEntity, codeAlreadyExists, "An authenticator app is already set up")
	}
	if !pending.Valid {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "Request a secret first")
	}
	pendingSecret, err := s.st.OpenString(store.SealTOTP, c.userID, pending.String)
	if err != nil {
		return nil, err
	}
	step := matchTOTP(pendingSecret, strings.TrimSpace(req.TOTPConfirmation), 0)
	if step == 0 {
		return nil, errf(http.StatusUnprocessableEntity, codeTOTPWrong, "Incorrect code. Please try again")
	}
	codes := make([]string, recoveryCodeCount)
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE totp SET secret=pending, pending=NULL, last_step=? WHERE user_id=?`, step, c.userID); err != nil {
			return err
		}
		if err := clearTwoFactorReset(tx, c.userID); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM totp_recovery_codes WHERE user_id=?`, c.userID); err != nil {
			return err
		}
		for i := range codes {
			b := make([]byte, 4)
			if _, err := rand.Read(b); err != nil {
				return err
			}
			codes[i] = hex.EncodeToString(b)
			if _, err := tx.Exec(`INSERT INTO totp_recovery_codes(user_id,code_hash) VALUES(?,?)`, c.userID, hashToken(codes[i])); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// The session proved the password and now holds the new factor.
	if err := s.grantTwoFactorScope(c.uid, time.Now().Add(passwordScopeTTL).Unix()); err != nil {
		return nil, err
	}
	res, err := s.settingsResponse(c.userID, proof)
	if err != nil {
		return nil, err
	}
	res["TwoFactorRecoveryCodes"] = codes
	return res, nil
}

func (s *Server) settingsResponse(userID, proof string) (J, error) {
	st, err := s.loadSettings(userID)
	if err != nil {
		return nil, err
	}
	res := J{"UserSettings": st}
	if proof != "" {
		res["ServerProof"] = proof
	}
	return res, nil
}

func (s *Server) removeTOTP(tx *sql.Tx, userID string) error {
	if _, err := tx.Exec(`DELETE FROM totp WHERE user_id=?`, userID); err != nil {
		return err
	}
	_, err := tx.Exec(`DELETE FROM totp_recovery_codes WHERE user_id=?`, userID)
	return err
}

func (s *Server) disableTOTP(c *ctx) (J, error) {
	var req srpProof
	if err := c.bodyOpt(&req); err != nil {
		return nil, err
	}
	proof, err := s.requirePassword(c, req)
	if err != nil {
		return nil, err
	}
	if err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error { return s.removeTOTP(tx, c.userID) }); err != nil {
		return nil, err
	}
	// Removing a factor ends every other session, as a new password does:
	// a stolen session must not outlive the factor it got past.
	if err := s.endOtherSessions(c); err != nil {
		return nil, err
	}
	return s.settingsResponse(c.userID, proof)
}

// disableTwoFactor removes every second factor. The web client calls it
// after re-authenticating with the recovery phrase when the factor is lost.
func (s *Server) disableTwoFactor(c *ctx) (J, error) {
	var req srpProof
	if err := c.bodyOpt(&req); err != nil {
		return nil, err
	}
	proof, err := s.requirePassword(c, req)
	if err != nil {
		return nil, err
	}
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if err := s.removeTOTP(tx, c.userID); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM fido2_keys WHERE user_id=?`, c.userID)
		return err
	})
	if err != nil {
		return nil, err
	}
	// The caller's session stays; every other one ends (disableTOTP).
	if err := s.endOtherSessions(c); err != nil {
		return nil, err
	}
	return s.settingsResponse(c.userID, proof)
}

// DisableTwoFactor removes every second factor of a user. It is the
// administrator's way out for a user who lost the factor and has no
// recovery phrase. Someone other than the user removed the factors, so
// every session of the user ends (endUserSessionsTx, with the sessions
// they opened as members of their organization): whoever holds one signs
// in again, with the password and without the factor, as the user will.
func DisableTwoFactor(st *store.Store, userName string) error {
	var userID, tenant string
	if err := st.DB.QueryRow(`SELECT id, tenant_id FROM users WHERE name=?`, userName).Scan(&userID, &tenant); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("no user %q", userName)
		}
		return err
	}
	err := st.Tx(func(tx *sql.Tx) error {
		if err := resetSecondFactorsTx(tx, userID, time.Now().Unix()); err != nil {
			return err
		}
		// In the account's audit log with the change, so its
		// organization's administrators see it (operator_panel.go, record).
		if tenant == "" {
			return nil
		}
		return appendAuditTx(tx, auditRecord{tenant: tenant, user: "operator", action: "operator.user_2fa_disable", target: "user=" + userID})
	})
	if err != nil {
		return err
	}
	return logCLIAction(st, tenant, "operator.user_2fa_disable", "user="+userID)
}
