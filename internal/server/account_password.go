package server

import (
	"database/sql"
	"encoding/base64"
	"net/http"
	"strings"
	"time"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Password change and re-authentication.
//
// Sensitive changes need a recent proof of the current password. A client
// gives it either inline (ClientEphemeral, ClientProof and SRPSession next to
// the change, after POST /auth/v4/info with no username) or beforehand with
// PUT /core/v4/users/unlock, which grants the "password" scope for a while.

const codeMissingScope = 9101

// errNeedPassword asks for the password scope. The web clients only show
// their password prompt (and retry the call) when Details.MissingScopes
// names "password"; a bare 9101 is shown as an error instead.
func errNeedPassword() *apiError {
	return &apiError{Status: http.StatusForbidden, Code: codeMissingScope, Message: "Please enter your password to continue",
		Details: J{"MissingScopes": []string{"password"}}}
}

func (s *Server) accountPasswordRoutes() {
	// Both only prove the password and grant scopes; neither changes it.
	for _, p := range []string{"/core/v4/users/unlock", "/core/v4/users/password"} {
		s.handle("PUT "+p, true, s.unlockScope)
	}
	s.handle("PUT /core/v4/users/lock", true, func(c *ctx) (J, error) {
		if _, err := c.db().Exec(`DELETE FROM session_scope_2fa WHERE uid=?`, c.uid); err != nil {
			return nil, err
		}
		_, err := c.db().Exec(`UPDATE session_info SET scope_until=0 WHERE uid=?`, c.uid)
		return J{}, err
	})
	for _, p := range []string{"/core/v4/auth/scopes", "/auth/v4/scopes"} {
		s.handle("GET "+p, true, s.getScopes)
	}
	s.passwordPolicyRoutes()
	s.handle("PUT /core/v4/keys/private", true, s.updatePrivateKeys)
	s.handle("PUT /core/v4/settings/password", true, s.updateLoginPassword)
}

type srpProof struct {
	ClientEphemeral, ClientProof, SRPSession string
	// The second factor, required with the password when the user has
	// two-factor authentication enabled (account_2fa.go).
	TwoFactorCode string
	FIDO2         *fido2Assertion
}

// verifyReauth checks an inline password proof for the signed-in user and
// returns the server proof.
func (s *Server) verifyReauth(c *ctx, p srpProof) (string, error) {
	wrong := errf(http.StatusUnprocessableEntity, codeWrongCredentials, "Incorrect login credentials. Please try again")
	sess := s.takeSRP(c.Context(), p.SRPSession)
	// Re-authentication counts against the signed-in account, like a login.
	limits := s.loginLimits(c.r, "user:"+c.userID)
	if s.limited(limits) {
		return "", errf(http.StatusUnprocessableEntity, codeTooManyAttempts, "Too many failed login attempts. Please try again later")
	}
	if sess == nil || sess.user != c.userID || sess.mnemonic || sess.expires.Before(time.Now()) {
		return "", wrong
	}
	eph, err1 := base64.StdEncoding.DecodeString(p.ClientEphemeral)
	proof, err2 := base64.StdEncoding.DecodeString(p.ClientProof)
	var serverProof []byte
	var err error
	if err1 == nil && err2 == nil {
		serverProof, err = sess.server.VerifyProofs(eph, proof)
	}
	if err1 != nil || err2 != nil || err != nil {
		s.failedAll(limits)
		return "", wrong
	}
	return base64.StdEncoding.EncodeToString(serverProof), nil
}

func (s *Server) hasPasswordScope(c *ctx) bool {
	var until int64
	if err := c.db().QueryRow(`SELECT scope_until FROM session_info WHERE uid=?`, c.uid).Scan(&until); err != nil {
		return false // no row, or the database failed: not unlocked
	}
	return until >= store.Now()
}

// requirePassword accepts an inline proof or an unlocked session. It returns
// the server proof when an inline proof was checked. A user with two-factor
// authentication must give the second factor as well, inline or when the
// session was unlocked.
func (s *Server) requirePassword(c *ctx, p srpProof) (string, error) {
	if p.SRPSession != "" {
		proof, err := s.verifyReauth(c, p)
		if err != nil {
			return "", err
		}
		if _, err := s.verifySecondFactor(c, c.userID, p.TwoFactorCode, p.FIDO2, true); err != nil {
			return "", err
		}
		return proof, nil
	}
	if s.hasPasswordScope(c) && s.hasTwoFactorScope(c) {
		return "", nil
	}
	return "", errNeedPassword()
}

// unlockScope grants the "locked" scope for a proof of the password, and
// the "password" scope when the second factor was given too (or the user
// has none). PUT /core/v4/users/password asks for the "password" scope, so
// it needs the second factor; PUT /core/v4/users/unlock does not.
func (s *Server) unlockScope(c *ctx) (J, error) {
	var p srpProof
	if err := c.body(&p); err != nil {
		return nil, err
	}
	proof, err := s.verifyReauth(c, p)
	if err != nil {
		return nil, err
	}
	need := strings.HasSuffix(c.r.URL.Path, "/password")
	full, err := s.verifySecondFactor(c, c.userID, p.TwoFactorCode, p.FIDO2, need)
	if err != nil {
		return nil, err
	}
	until := time.Now().Add(passwordScopeTTL).Unix()
	if _, err := c.db().Exec(`INSERT INTO session_info(uid,scope_until) VALUES(?,?)
		ON CONFLICT(uid) DO UPDATE SET scope_until=excluded.scope_until`, c.uid, until); err != nil {
		return nil, err
	}
	// An enroll-only session has no factor yet, so the factor scope would
	// prove nothing, and it would outlive the factor it is about to add.
	if full && c.limit != limitTwoFactorSetup {
		if err := s.grantTwoFactorScope(c.uid, until); err != nil {
			return nil, err
		}
	}
	return J{"ServerProof": proof}, nil
}

func (s *Server) getScopes(c *ctx) (J, error) {
	if c.limit != "" {
		return J{"Scopes": []string{c.limit}}, nil
	}
	scopes := []string{"full", "self", "drive", "keys", "settings"}
	if s.hasPasswordScope(c) {
		if s.hasTwoFactorScope(c) {
			scopes = append(scopes, "password")
		}
		scopes = append(scopes, "locked")
	}
	return J{"Scopes": scopes}, nil
}

type userKeyInput struct{ ID, PrivateKey string }

// updatePrivateKeys stores the user keys relocked under a new key salt and,
// in single-password mode, the new SRP verifier in the same step.
func (s *Server) updatePrivateKeys(c *ctx) (J, error) {
	var req struct {
		srpProof
		KeySalt  string
		Keys     []userKeyInput // v1 name
		UserKeys []userKeyInput
		Auth     *srpAuth
		// From a single sign-on member changing their backup password: the
		// new key passphrase, encrypted with this browser's device secret.
		EncryptedSecret string
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if len(req.UserKeys) == 0 {
		req.UserKeys = req.Keys
	}
	if salt, err := base64.StdEncoding.DecodeString(req.KeySalt); err != nil || len(salt) != 16 {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid key salt")
	}
	var srpSalt, verifier []byte
	if req.Auth != nil {
		var err error
		if srpSalt, verifier, err = req.Auth.decode(); err != nil {
			return nil, err
		}
	}
	for _, k := range req.UserKeys {
		if _, err := parseLockedKey(k.PrivateKey); err != nil {
			return nil, err
		}
	}
	sso, err := isSSO(c.db(), c.userID)
	if err != nil {
		return nil, err
	}
	var proof string
	if sso {
		// No password to prove: the identity provider signed this session
		// in. The verifier the client derives from the backup password is
		// not kept either, so that password can never sign in by itself.
		srpSalt, verifier = nil, nil
	} else if proof, err = s.requirePassword(c, req.srpProof); err != nil {
		return nil, err
	}
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		// Every key must be relocked, or the ones left out could no longer
		// be unlocked with the new password.
		if err := replaceUserKeys(tx, c.userID, req.UserKeys); err != nil {
			return err
		}
		if sso {
			if err := setSessionDeviceSecret(tx, c.userID, c.uid, req.EncryptedSecret); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`UPDATE users SET key_salt=? WHERE id=?`, req.KeySalt, c.userID); err != nil {
			return err
		}
		if verifier != nil {
			_, err := tx.Exec(`UPDATE users SET srp_salt=?, srp_verifier=? WHERE id=?`, srpSalt, verifier, c.userID)
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if verifier != nil {
		// A new login password ends every other session, so that changing
		// it locks out whoever stole a session (security review, finding 7).
		if err := s.endOtherSessions(c); err != nil {
			return nil, err
		}
	}
	return J{"ServerProof": proof}, nil
}

// updateLoginPassword changes only the SRP verifier (two-password mode).
func (s *Server) updateLoginPassword(c *ctx) (J, error) {
	var req struct {
		srpProof
		Auth *srpAuth
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	salt, verifier, err := req.Auth.decode()
	if err != nil {
		return nil, err
	}
	proof, err := s.requirePassword(c, req.srpProof)
	if err != nil {
		return nil, err
	}
	if _, err := c.db().Exec(`UPDATE users SET srp_salt=?, srp_verifier=? WHERE id=?`, salt, verifier, c.userID); err != nil {
		return nil, err
	}
	if err := s.endOtherSessions(c); err != nil {
		return nil, err
	}
	return J{"ServerProof": proof}, nil
}
