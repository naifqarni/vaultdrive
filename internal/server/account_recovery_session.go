package server

import (
	"database/sql"
	"errors"
	"net/http"
	"time"
)

// Session-based account recovery: a user who is still signed in somewhere
// but forgot the password starts recovery from that session. After a grace
// period the same session may set a new password, relocking the keys it
// already holds, so no data is lost. Signing in with the password during
// the grace period cancels it, as does the user from any session.
//
// Proton notifies the user by email during the grace period; this server
// has no mail service, so the pending recovery is only shown in the apps
// (User.AccountRecovery).

const (
	recoveryStateGrace     = 1
	recoveryStateCancelled = 2
	recoveryStateInsecure  = 3

	recoveryReasonCancelled      = 1
	recoveryReasonAuthentication = 2

	defaultSessionRecoveryDelay = 72 * time.Hour
	// sessionRecoveryWindow is how long the password may be reset once
	// the grace period is over.
	sessionRecoveryWindow = 7 * 24 * time.Hour
)

func (s *Server) sessionRecoveryRoutes() {
	s.handle("POST /account/v1/recovery/session", true, s.startSessionRecovery)
	s.handle("POST /account/v1/recovery/session/abort", true, s.abortSessionRecovery)
	s.handle("POST /account/v1/recovery/session/consume", true, s.consumeSessionRecovery)
	s.handle("PUT /core/v4/settings/sessionaccountrecovery", true, s.setSessionAccountRecovery)
}

type sessionRecovery struct {
	state, reason int
	start, end    int64
	uid           string
}

// sessionRecoveryOf returns the recovery of a user with its current state,
// or nil when there is none or its reset window has passed.
func (s *Server) sessionRecoveryOf(userID string) (*sessionRecovery, error) {
	var r sessionRecovery
	var reason sql.NullInt64
	err := s.st.DB.QueryRow(`SELECT state, reason, start_time, end_time, uid FROM session_recovery WHERE user_id=?`, userID).
		Scan(&r.state, &reason, &r.start, &r.end, &r.uid)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.reason = int(reason.Int64)
	now := time.Now().Unix()
	if now > r.end+int64(sessionRecoveryWindow.Seconds()) {
		return nil, nil
	}
	if r.state == recoveryStateGrace && now >= r.end {
		r.state = recoveryStateInsecure
	}
	return &r, nil
}

// accountRecoveryJSON is User.AccountRecovery as seen from session uid.
func (s *Server) accountRecoveryJSON(userID, uid string) (any, error) {
	r, err := s.sessionRecoveryOf(userID)
	if err != nil || r == nil {
		return nil, err
	}
	var reason any
	if r.reason != 0 {
		reason = r.reason
	}
	return J{
		"State": r.state, "StartTime": r.start, "EndTime": r.end, "Reason": reason,
		"UID": r.uid, "IsCurrentSession": uid != "" && r.uid == uid,
	}, nil
}

// cancelSessionRecovery ends a pending recovery of a user, if there is one.
func (s *Server) cancelSessionRecovery(userID string, reason int) error {
	_, err := s.st.DB.Exec(`UPDATE session_recovery SET state=?, reason=? WHERE user_id=? AND state=?`,
		recoveryStateCancelled, reason, userID, recoveryStateGrace)
	return err
}

func (s *Server) startSessionRecovery(c *ctx) (J, error) {
	st, err := s.loadSettings(c.userID)
	if err != nil {
		return nil, err
	}
	if v, _ := st["SessionAccountRecovery"].(float64); v != 1 && st["SessionAccountRecovery"] != 1 {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "Account recovery is turned off for this account")
	}
	var keys int
	if err := c.db().QueryRow(`SELECT COUNT(*) FROM user_keys WHERE user_id=?`, c.userID).Scan(&keys); err != nil {
		return nil, err
	}
	if keys == 0 {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "Account recovery needs an account with keys")
	}
	cur, err := s.sessionRecoveryOf(c.userID)
	if err != nil {
		return nil, err
	}
	if cur != nil && (cur.state == recoveryStateGrace || cur.state == recoveryStateInsecure) {
		return nil, errf(http.StatusUnprocessableEntity, codeAlreadyExists, "Account recovery is already in progress")
	}
	delay := s.cfg.SessionRecoveryDelay
	if delay == 0 {
		delay = defaultSessionRecoveryDelay
	}
	now := time.Now()
	if _, err := c.db().Exec(`INSERT INTO session_recovery(user_id,state,reason,start_time,end_time,uid) VALUES(?,?,NULL,?,?,?)
		ON CONFLICT(user_id) DO UPDATE SET state=excluded.state, reason=NULL, start_time=excluded.start_time,
		end_time=excluded.end_time, uid=excluded.uid`,
		c.userID, recoveryStateGrace, now.Unix(), now.Add(delay).Unix(), c.uid); err != nil {
		return nil, err
	}
	return J{}, nil
}

func (s *Server) abortSessionRecovery(c *ctx) (J, error) {
	var req srpProof
	if err := c.bodyOpt(&req); err != nil {
		return nil, err
	}
	proof := ""
	if req.SRPSession != "" {
		var err error
		if proof, err = s.verifyReauth(c, req); err != nil {
			return nil, err
		}
	}
	_, err := c.db().Exec(`UPDATE session_recovery SET state=?, reason=? WHERE user_id=? AND state=?`,
		recoveryStateCancelled, recoveryReasonCancelled, c.userID, recoveryStateGrace)
	if err != nil {
		return nil, err
	}
	res := J{}
	if proof != "" {
		res["ServerProof"] = proof
	}
	return res, nil
}

func (s *Server) consumeSessionRecovery(c *ctx) (J, error) {
	var req struct {
		UserKeys        []userKeyInput
		KeySalt         string
		Auth            *srpAuth
		OrganizationKey string
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	r, err := s.sessionRecoveryOf(c.userID)
	if err != nil {
		return nil, err
	}
	if r == nil || r.state != recoveryStateInsecure || r.uid != c.uid {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "This session cannot reset the password yet")
	}
	if err := s.resetPassword(c, req.UserKeys, req.KeySalt, req.Auth, false); err != nil {
		return nil, err
	}
	return J{}, nil
}

func (s *Server) setSessionAccountRecovery(c *ctx) (J, error) {
	var req struct {
		srpProof
		SessionAccountRecovery *int
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.SessionAccountRecovery == nil || (*req.SessionAccountRecovery != 0 && *req.SessionAccountRecovery != 1) {
		return nil, errBadInput
	}
	proof, err := s.requirePassword(c, req.srpProof)
	if err != nil {
		return nil, err
	}
	if *req.SessionAccountRecovery == 0 {
		if err := s.cancelSessionRecovery(c.userID, recoveryReasonCancelled); err != nil {
			return nil, err
		}
	}
	res, err := s.saveSetting(c.userID, "SessionAccountRecovery", *req.SessionAccountRecovery)
	if res != nil && proof != "" {
		res["ServerProof"] = proof
	}
	return res, err
}
