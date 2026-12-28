package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/srpmod"
)

// Account recovery without a password.
//
// Recovery phrase (mnemonic): the client derives a secret from the phrase,
// locks a copy of every user key with it, and registers an SRP verifier for
// it. Signing in with the phrase (POST /auth/v4/mnemonic) gives a session
// that can only fetch those key copies and set a new password with them.
// A signed-in user can also re-authenticate with the phrase, which is how
// the web client switches off a lost second factor.
//
// Recovery file: the client stores a random secret signed with the primary
// user key; it encrypts the keys to it on the device, and the server only
// keeps the secret and signature to hand them back.
//
// Email reset needs the server to send mail (account_reset_email.go). SMS
// reset needs a text message service, which this server does not have.

const (
	mnemonicDisabled = 0
	mnemonicEnabled  = 1 // enabled but not set
	// mnemonicOutdated: set, but a user key was added since, so the phrase's
	// key copies lack it and the phrase cannot reset the account (the reset
	// must name every user key). As on Proton, the apps show it as outdated
	// and offer a new phrase; the old copies stay, to reactivate old keys.
	mnemonicOutdated = 2
	mnemonicSet      = 3

	codeNoResetMethods = 2029
)

func (s *Server) accountRecoveryRoutes() {
	s.handle("POST /auth/v4/mnemonic/info", false, s.mnemonicInfo)
	s.handle("POST /auth/v4/mnemonic", false, s.mnemonicLogin)
	s.handle("POST /auth/v4/mnemonic/reauth", true, s.mnemonicReauth)
	s.handle("GET /core/v4/settings/mnemonic", true, s.getMnemonicKeys)
	s.handle("PUT /core/v4/settings/mnemonic", true, s.setMnemonic(false))
	s.handle("PUT /core/v4/settings/mnemonic/reactivate", true, s.setMnemonic(true))
	s.handle("POST /core/v4/settings/mnemonic/disable", true, s.disableMnemonic)
	s.handle("GET /core/v4/settings/mnemonic/reset", true, s.getMnemonicReset)
	s.handle("POST /core/v4/settings/mnemonic/reset", true, s.mnemonicResetPassword)
	s.handle("GET /core/v4/users/reset", false, s.recoveryMethods)
	s.handle("POST /core/v4/settings/recovery/secret", true, s.setRecoverySecret)
	s.handle("DELETE /core/v4/settings/recovery/secret", true, s.deleteRecoverySecrets)
	s.sessionRecoveryRoutes()
	s.passwordResetRoutes()
}

func (s *Server) mnemonicStatus(userID string) (int, error) {
	var status int
	err := s.st.DB.QueryRow(`SELECT status FROM mnemonics WHERE user_id=?`, userID).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return mnemonicEnabled, nil
	}
	return status, err
}

// addRecoveryHints adds the Has* recovery fields of a sign-in answer.
func (s *Server) addRecoveryHints(userID string, res J) error {
	status, err := s.mnemonicStatus(userID)
	if err != nil {
		return err
	}
	st, err := s.loadSettings(userID)
	if err != nil {
		return err
	}
	email, _ := st["Email"].(map[string]any)
	res["HasRecoveryPhrase"] = status == mnemonicSet
	res["HasRecoveryEmail"] = email != nil && email["Value"] != nil
	res["HasRecoveryPhone"] = false
	return nil
}

// newSRPChallenge starts an SRP exchange. Unknown users get stable fake
// parameters, so the answer does not reveal which accounts exist.
func (s *Server) newSRPChallenge(ctx context.Context, userID, name string, salt, verifier []byte, mnemonic bool) (J, error) {
	if userID == "" {
		m := hmac.New(sha256.New, s.secret)
		m.Write([]byte("fake-mnemonic:" + name))
		seed := m.Sum(nil)
		salt = seed[:10]
		verifier = make([]byte, 256)
		for i := 0; i < 255; i += sha256.Size {
			block := sha256.Sum256(append(seed, byte(i)))
			copy(verifier[i:], block[:])
		}
		verifier[255] = 0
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
	if err := s.putSRP(ctx, id, &srpSession{server: srv, secret: srpSecret, verifier: verifier, user: userID, name: name, expires: time.Now().Add(srpSessionTTL), mnemonic: mnemonic}); err != nil {
		return nil, err
	}
	return J{
		"Version":         4,
		"Modulus":         srpmod.Signed,
		"ServerEphemeral": base64.StdEncoding.EncodeToString(challenge),
		"Salt":            base64.StdEncoding.EncodeToString(salt),
		"SRPSession":      id,
	}, nil
}

func (s *Server) mnemonicInfo(c *ctx) (J, error) {
	var req struct{ Username string }
	if err := c.bodyOpt(&req); err != nil {
		return nil, err
	}
	if req.Username == "" {
		if err := s.authenticate(c); err != nil {
			return nil, errBadInput
		}
		if err := c.db().QueryRow(`SELECT name FROM users WHERE id=?`, c.userID).Scan(&req.Username); err != nil {
			return nil, err
		}
	}
	name := strings.ToLower(strings.TrimSpace(req.Username))
	userID, _, _, err := s.lookupLogin(req.Username)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	var salt, verifier []byte
	if userID != "" {
		err := c.db().QueryRow(`SELECT srp_salt, srp_verifier FROM mnemonics WHERE user_id=? AND status=? AND srp_verifier IS NOT NULL`,
			userID, mnemonicSet).Scan(&salt, &verifier)
		if errors.Is(err, sql.ErrNoRows) {
			userID = ""
		} else if err != nil {
			return nil, err
		}
	}
	return s.newSRPChallenge(c.Context(), userID, "mnemonic:"+name, salt, verifier, true)
}

// checkMnemonicProof verifies an SRP proof made with the recovery phrase
// and returns the user and the server proof. userID, when not empty, is the
// user the proof must belong to.
func (s *Server) checkMnemonicProof(r *http.Request, name, userID string, p srpProof) (string, string, error) {
	wrong := errf(http.StatusUnprocessableEntity, codeWrongCredentials, "Incorrect recovery phrase. Please try again")
	sess := s.takeSRP(r.Context(), p.SRPSession)
	if sess != nil && name == "" {
		name = sess.name
	}
	// Phrase attempts have their own counter per account, so they cannot
	// lock out password sign-in, nor the reverse.
	failKey := "mnemonic:" + name
	if sess != nil && sess.user != "" {
		failKey = "mnemonic-user:" + sess.user
	}
	limits := s.loginLimits(r, failKey)
	if s.limited(limits) {
		return "", "", errf(http.StatusUnprocessableEntity, codeTooManyAttempts, "Too many failed attempts. Please try again later")
	}
	fail := func() (string, string, error) {
		s.failedAll(limits)
		return "", "", wrong
	}
	if sess == nil || !sess.mnemonic || sess.name != name || sess.expires.Before(time.Now()) ||
		sess.user == "" || (userID != "" && sess.user != userID) {
		return fail()
	}
	eph, err1 := base64.StdEncoding.DecodeString(p.ClientEphemeral)
	proof, err2 := base64.StdEncoding.DecodeString(p.ClientProof)
	if err1 != nil || err2 != nil {
		return fail()
	}
	serverProof, err := sess.server.VerifyProofs(eph, proof)
	if err != nil {
		return fail()
	}
	s.succeededAll(limits)
	return sess.user, base64.StdEncoding.EncodeToString(serverProof), nil
}

func (s *Server) mnemonicLogin(c *ctx) (J, error) {
	var req struct {
		srpProof
		Username          string
		PersistentCookies int
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	userID, serverProof, err := s.checkMnemonicProof(c.r, "mnemonic:"+strings.ToLower(strings.TrimSpace(req.Username)), "", req.srpProof)
	if err != nil {
		return nil, err
	}
	// The recovery phrase resets the password and then signs in with it, so
	// it must not get round single sign-on: an account that signs in through
	// its organization's identity provider, or a member whose organization
	// requires that, recovers through the organization instead.
	// The host first: where the account may not sign in, it is answered as
	// a wrong phrase, whatever else is true of it (org_home.go).
	if ok, err := s.mayUseHost(c.r, userID); err != nil {
		return nil, err
	} else if !ok {
		return nil, errf(http.StatusUnprocessableEntity, codeWrongCredentials, "Incorrect recovery phrase. Please try again")
	}
	if sso, err := isSSO(s.st.DB, userID); err != nil {
		return nil, err
	} else if sso {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed,
			"This account signs in through your organization. Ask your organization's administrator to recover it")
	}
	if refused, err := s.passwordRefusedBySSO(s.st.DB, userID); err != nil {
		return nil, err
	} else if refused {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed,
			"Your organization requires single sign-on. Ask your organization's administrator to recover your account")
	}
	// Over the web client's guest session, as a password sign-in: the
	// Account app's forgot-password page keeps using the guest session's UID
	// and cookies for the rest of the reset.
	uid, access, refresh, guestCookie, err := s.newSignInSession(c, userID)
	if err != nil {
		return nil, err
	}
	if err := s.setSessionLimit(uid, limitMnemonic); err != nil {
		return nil, err
	}
	localID, err := s.assignLocalID(c, uid, userID)
	if err != nil {
		return nil, err
	}
	if req.PersistentCookies == 1 {
		if _, err := c.db().Exec(`UPDATE session_info SET persistent=1 WHERE uid=?`, uid); err != nil {
			return nil, err
		}
	}
	if guestCookie {
		if err := s.setSessionCookies(c, uid, access, refresh); err != nil {
			return nil, err
		}
	}
	res := sessionJSON(uid, access, refresh)
	res["Scope"], res["Scopes"] = limitMnemonic, []string{limitMnemonic}
	res["UserID"] = userID
	res["ServerProof"] = serverProof
	res["PasswordMode"] = 1
	res["TemporaryPassword"] = 0
	res["LocalID"] = localID
	res["EventID"] = "0"
	res["TwoFactor"] = 0
	res["2FA"] = J{"Enabled": 0, "TOTP": 0, "FIDO2": J{"AuthenticationOptions": nil, "RegisteredKeys": []J{}}}
	return res, nil
}

// mnemonicReauth proves the recovery phrase for the signed-in user. It
// completes a sign-in that waits for a lost second factor and grants the
// password scope, so the factor can be switched off.
func (s *Server) mnemonicReauth(c *ctx) (J, error) {
	var req struct {
		srpProof
		Username string
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	_, serverProof, err := s.checkMnemonicProof(c.r, "", c.userID, req.srpProof)
	if err != nil {
		return nil, err
	}
	if limit, err := s.sessionLimit(c.uid); err != nil {
		return nil, err
	} else if limit == limitTwoFactor {
		if err := s.setSessionLimit(c.uid, ""); err != nil {
			return nil, err
		}
	}
	until := time.Now().Add(passwordScopeTTL).Unix()
	if _, err := c.db().Exec(`UPDATE session_info SET scope_until=? WHERE uid=?`, until, c.uid); err != nil {
		return nil, err
	}
	if err := s.grantTwoFactorScope(c.uid, until); err != nil {
		return nil, err
	}
	return J{"ServerProof": serverProof}, nil
}

func (s *Server) mnemonicKeys(userID string) ([]J, error) {
	rows, err := s.st.DB.Query(`SELECT k.key_id, k.private_key, m.key_salt FROM mnemonic_keys k
		JOIN mnemonics m ON m.user_id=k.user_id WHERE k.user_id=? ORDER BY k.key_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []J{}
	for rows.Next() {
		var id, pk, salt string
		if err := rows.Scan(&id, &pk, &salt); err != nil {
			return nil, err
		}
		out = append(out, J{"ID": id, "PrivateKey": pk, "Salt": salt})
	}
	return out, rows.Err()
}

func (s *Server) getMnemonicKeys(c *ctx) (J, error) {
	keys, err := s.mnemonicKeys(c.userID)
	return J{"MnemonicUserKeys": keys}, err
}

func (s *Server) getMnemonicReset(c *ctx) (J, error) {
	status, err := s.mnemonicStatus(c.userID)
	if err != nil {
		return nil, err
	}
	keys, err := s.mnemonicKeys(c.userID)
	return J{"MnemonicStatus": status, "MnemonicUserKeys": keys}, err
}

// markMnemonicOutdated is called in the transaction that adds a user key:
// a phrase saved before it no longer covers every key.
func markMnemonicOutdated(tx *sql.Tx, userID string) error {
	_, err := tx.Exec(`UPDATE mnemonics SET status=? WHERE user_id=? AND status=?`, mnemonicOutdated, userID, mnemonicSet)
	return err
}

// lockedReactivate reports whether a phrase in this state may be set with
// the locked scope (setMnemonic): one not set yet or outdated.
func lockedReactivate(status int) bool {
	return status == mnemonicEnabled || status == mnemonicOutdated
}

// checkAllUserKeys checks that keys names every user key exactly once.
func checkAllUserKeys(tx *sql.Tx, userID string, keys []userKeyInput) error {
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM user_keys WHERE user_id=? AND active=1`, userID).Scan(&n); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, k := range keys {
		var owner string
		err := tx.QueryRow(`SELECT user_id FROM user_keys WHERE id=? AND active=1`, k.ID).Scan(&owner)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && owner != userID) || seen[k.ID] {
			return errf(http.StatusUnprocessableEntity, codeNotExists, "Unknown key "+k.ID)
		}
		if err != nil {
			return err
		}
		seen[k.ID] = true
	}
	if len(seen) != n || n == 0 {
		return errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "All user keys must be included")
	}
	return nil
}

func validKeySalt(salt string) bool {
	b, err := base64.StdEncoding.DecodeString(salt)
	return err == nil && len(b) == 16
}

// setMnemonic stores a new recovery phrase. Setting one needs the password
// scope; reactivating it (at sign-up) needs the locked scope, plus the
// second factor for an account that has one.
func (s *Server) setMnemonic(reactivate bool) handler {
	return func(c *ctx) (J, error) {
		var req struct {
			srpProof
			MnemonicUserKeys []userKeyInput
			MnemonicSalt     string
			MnemonicAuth     *srpAuth
		}
		if err := c.body(&req); err != nil {
			return nil, err
		}
		// The locked scope below is for a phrase that is not set yet (sign-up)
		// or outdated, as Proton's apps call reactivate only then. Replacing a
		// phrase that works, or turning on one that was switched off, needs
		// the password and second factor, as PUT core/v4/settings/mnemonic
		// does: otherwise a stolen session could swap in its own phrase and
		// then reset the password with it.
		locked := false
		if reactivate && req.SRPSession == "" {
			status, err := s.mnemonicStatus(c.userID)
			if err != nil {
				return nil, err
			}
			locked = lockedReactivate(status)
		}
		if !validKeySalt(req.MnemonicSalt) {
			return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid key salt")
		}
		salt, verifier, err := req.MnemonicAuth.decode()
		if err != nil {
			return nil, err
		}
		for _, k := range req.MnemonicUserKeys {
			if _, err := parseLockedKey(k.PrivateKey); err != nil {
				return nil, err
			}
		}
		proof := ""
		if locked {
			// The locked scope is enough for an account without a second
			// factor (the sign-up flow). With one, the phrase would be a
			// way past it: signing in with the phrase asks for no second
			// factor, so the second factor must have been given too: with
			// the password, or to sign this session in a few minutes ago
			// (the web client reactivates the phrase right after sign-in).
			if !s.hasPasswordScope(c) || (!s.hasTwoFactorScope(c) && !s.signInSecondFactorRecent(c)) {
				return nil, errNeedPassword()
			}
		} else if proof, err = s.requirePassword(c, req.srpProof); err != nil {
			return nil, err
		}
		err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
			if locked {
				// The phrase must still be unset or outdated when it is written.
				status := mnemonicEnabled
				if err := tx.QueryRow(`SELECT status FROM mnemonics WHERE user_id=?`, c.userID).Scan(&status); err != nil && !errors.Is(err, sql.ErrNoRows) {
					return err
				}
				if !lockedReactivate(status) {
					return errNeedPassword()
				}
			}
			if err := checkAllUserKeys(tx, c.userID, req.MnemonicUserKeys); err != nil {
				return err
			}
			if _, err := tx.Exec(`DELETE FROM mnemonic_keys WHERE user_id=?`, c.userID); err != nil {
				return err
			}
			for _, k := range req.MnemonicUserKeys {
				if _, err := tx.Exec(`INSERT INTO mnemonic_keys(key_id,user_id,private_key) VALUES(?,?,?)`, k.ID, c.userID, k.PrivateKey); err != nil {
					return err
				}
			}
			_, err := tx.Exec(`INSERT INTO mnemonics(user_id,status,key_salt,srp_salt,srp_verifier) VALUES(?,?,?,?,?)
				ON CONFLICT(user_id) DO UPDATE SET status=excluded.status, key_salt=excluded.key_salt,
				srp_salt=excluded.srp_salt, srp_verifier=excluded.srp_verifier`,
				c.userID, mnemonicSet, req.MnemonicSalt, salt, verifier)
			return err
		})
		if err != nil {
			return nil, err
		}
		res := J{}
		if proof != "" {
			res["ServerProof"] = proof
		}
		return res, nil
	}
}

func (s *Server) disableMnemonic(c *ctx) (J, error) {
	var req srpProof
	if err := c.bodyOpt(&req); err != nil {
		return nil, err
	}
	proof, err := s.requirePassword(c, req)
	if err != nil {
		return nil, err
	}
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM mnemonic_keys WHERE user_id=?`, c.userID); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO mnemonics(user_id,status) VALUES(?,?)
			ON CONFLICT(user_id) DO UPDATE SET status=excluded.status, key_salt=NULL, srp_salt=NULL, srp_verifier=NULL`,
			c.userID, mnemonicDisabled)
		return err
	})
	if err != nil {
		return nil, err
	}
	res := J{}
	if proof != "" {
		res["ServerProof"] = proof
	}
	return res, nil
}

// mnemonicResetPassword sets a new password from a recovery-phrase sign-in:
// the user keys relocked with it, its key salt and its SRP verifier. Other
// sessions are signed out and the second factors removed: the Account app
// says so before the reset ("This will sign you out of any active sessions
// and disable 2-factor authentication"), as Proton's service does, and
// someone who lost the password often lost the phone too. The phrase is the
// stronger secret: whoever has it can already reset the password and sign
// in.
func (s *Server) mnemonicResetPassword(c *ctx) (J, error) {
	if limit, err := s.sessionLimit(c.uid); err != nil {
		return nil, err
	} else if limit != limitMnemonic {
		return nil, errf(http.StatusForbidden, codeMissingScope, "Sign in with the recovery phrase first")
	}
	var req struct {
		UserKeys []userKeyInput
		KeysSalt string
		Auth     *srpAuth
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if err := s.resetPassword(c, req.UserKeys, req.KeysSalt, req.Auth, true); err != nil {
		return nil, err
	}
	if err := s.setSessionLimit(c.uid, ""); err != nil {
		return nil, err
	}
	return J{}, nil
}

// resetPassword replaces the user keys, key salt and SRP verifier, then
// ends every other session of the user and any pending account recovery.
// removeFactors, the recovery-phrase reset, also removes the user's second
// factors and, once committed, sends the security notice
// (account_recovery_notice.go).
func (s *Server) resetPassword(c *ctx, keys []userKeyInput, keySalt string, auth *srpAuth, removeFactors bool) error {
	if !validKeySalt(keySalt) {
		return errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid key salt")
	}
	salt, verifier, err := auth.decode()
	if err != nil {
		return err
	}
	for _, k := range keys {
		if _, err := parseLockedKey(k.PrivateKey); err != nil {
			return err
		}
	}
	// The notice's recipients are read before the reset: whoever reset
	// with a found phrase gets a full session afterwards and could change
	// the recovery email before a later read, so the addresses the owner
	// had are the ones told.
	var notice []string
	if removeFactors {
		notice = s.phraseResetRecipients(c.Context(), c.userID)
	}
	var factors int
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		factors = 0
		if err := checkAllUserKeys(tx, c.userID, keys); err != nil {
			return err
		}
		for _, k := range keys {
			// The same key under the new passphrase, never another key
			// (as replaceUserKeys): a reset must not be a way past the
			// checks new keys get, such as the crypto profile.
			var stored string
			if err := tx.QueryRow(`SELECT private_key FROM user_keys WHERE id=? AND user_id=? AND active=1`, k.ID, c.userID).Scan(&stored); err != nil {
				return err
			}
			if err := sameKey(k.PrivateKey, stored); err != nil {
				return err
			}
			if _, err := tx.Exec(`UPDATE user_keys SET private_key=?, key_version=? WHERE id=? AND user_id=?`, k.PrivateKey, armoredKeyVersion(k.PrivateKey), k.ID, c.userID); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`DELETE FROM session_recovery WHERE user_id=?`, c.userID); err != nil {
			return err
		}
		if removeFactors {
			if err := tx.QueryRow(`SELECT (SELECT COUNT(*) FROM totp WHERE user_id=?1) + (SELECT COUNT(*) FROM fido2_keys WHERE user_id=?1)`,
				c.userID).Scan(&factors); err != nil {
				return err
			}
			if err := s.removeTOTP(tx, c.userID); err != nil {
				return err
			}
			if _, err := tx.Exec(`DELETE FROM fido2_keys WHERE user_id=?`, c.userID); err != nil {
				return err
			}
			// The route is audited as the reset; the factors it took away
			// are recorded with it, in the same transaction, so the user's
			// security log and their organization's show that the second
			// factor went too.
			if factors > 0 {
				var tenant string
				if err := tx.QueryRow(`SELECT tenant_id FROM users WHERE id=?`, c.userID).Scan(&tenant); err != nil {
					return err
				}
				if tenant == "" {
					tenant = c.tenantID
				}
				if tenant != "" {
					if err := appendAuditTx(tx, auditRecord{tenant: tenant, user: c.userID, session: c.uid,
						action: "account.2fa_disable", target: "reason=recovery_reset", ip: s.clientIP(c.r)}); err != nil {
						return err
					}
				}
			}
		}
		_, err := tx.Exec(`UPDATE users SET key_salt=?, srp_salt=?, srp_verifier=? WHERE id=?`, keySalt, salt, verifier, c.userID)
		return err
	})
	if err != nil {
		return err
	}
	if removeFactors {
		// After the commit and in the background: the notice can neither
		// hold up the reset nor undo it.
		s.notifyPhraseReset(c, factors > 0, notice)
	}
	return s.endOtherSessions(c)
}

func (s *Server) recoveryMethods(c *ctx) (J, error) {
	name := c.r.URL.Query().Get("Username")
	if s.emailResetEnabled() || s.smsResetEnabled() {
		return s.recoveryMethodsWithCodes(name)
	}
	none := errf(http.StatusUnprocessableEntity, codeNoResetMethods, "This account has no recovery method that works on this server")
	userID, _, _, err := s.lookupLogin(name)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, none
	}
	if err != nil {
		return nil, err
	}
	status, err := s.mnemonicStatus(userID)
	if err != nil {
		return nil, err
	}
	if status != mnemonicSet {
		return nil, none
	}
	return J{"Type": "internal", "Methods": []string{"mnemonic"}, "Email": "", "Phone": "", "HasEmergencyContacts": false}, nil
}

// setRecoverySecret stores the recovery file secret of the primary user
// key. The web client sets it right after sign-in without asking for the
// password again; the signature by the primary key is the proof.
func (s *Server) setRecoverySecret(c *ctx) (J, error) {
	var req struct {
		RecoverySecret string
		Signature      string
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	raw, err := base64.StdEncoding.DecodeString(req.RecoverySecret)
	if err != nil || len(raw) < 16 || len(raw) > 128 || len(req.Signature) > 8<<10 {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid recovery secret")
	}
	var keyID, armored string
	if err := c.db().QueryRow(`SELECT id, private_key FROM user_keys WHERE user_id=? AND is_primary=1 AND active=1`, c.userID).Scan(&keyID, &armored); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errf(http.StatusUnprocessableEntity, codeNotExists, "The account has no keys")
		}
		return nil, err
	}
	if !verifyDetached(armored, req.RecoverySecret, req.Signature) {
		return nil, errf(http.StatusUnprocessableEntity, codeVerificationFailed, "The recovery secret signature is invalid")
	}
	if _, err := c.db().Exec(`INSERT INTO recovery_secrets(key_id,user_id,secret,signature) VALUES(?,?,?,?)
		ON CONFLICT(key_id) DO UPDATE SET secret=excluded.secret, signature=excluded.signature`,
		keyID, c.userID, req.RecoverySecret, req.Signature); err != nil {
		return nil, err
	}
	return J{}, nil
}

// verifyDetached checks an armored detached signature over text made by the
// key whose (locked) private key is given.
func verifyDetached(armoredKey, text, armoredSig string) bool {
	k, err := crypto.NewKeyFromArmored(armoredKey)
	if err != nil {
		return false
	}
	pubArm, err := k.GetArmoredPublicKey()
	if err != nil {
		return false
	}
	pub, err := crypto.NewKeyFromArmored(pubArm)
	if err != nil {
		return false
	}
	kr, err := crypto.NewKeyRing(pub)
	if err != nil {
		return false
	}
	sig, err := crypto.NewPGPSignatureFromArmored(armoredSig)
	if err != nil {
		return false
	}
	return kr.VerifyDetached(crypto.NewPlainMessageFromString(text), sig, 0) == nil
}

func (s *Server) deleteRecoverySecrets(c *ctx) (J, error) {
	_, err := c.db().Exec(`DELETE FROM recovery_secrets WHERE user_id=?`, c.userID)
	return J{}, err
}

// addRecoverySecrets fills RecoverySecret and RecoverySecretSignature of the
// user keys.
func (s *Server) addRecoverySecrets(userID string, keys []J) error {
	rows, err := s.st.DB.Query(`SELECT key_id, secret, signature FROM recovery_secrets WHERE user_id=?`, userID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, secret, sig string
		if err := rows.Scan(&id, &secret, &sig); err != nil {
			return err
		}
		for _, k := range keys {
			if k["ID"] == id {
				k["RecoverySecret"], k["RecoverySecretSignature"] = secret, sig
			}
		}
	}
	return rows.Err()
}
