package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Verifying the recovery email address (POST core/v4/verify/send and
// POST core/v4/verify/validate).
//
// When someone saves a recovery email in the Account app, the app asks
// "Verify recovery email?" and, on "Verify with email", asks the server to
// mail a link. The link opens the Account app's /verify-email page, which
// hands the token back to the server, and the address shows as verified.
//
// The token is signed rather than stored: it carries the account, the address
// and an expiry, with an HMAC under the server's secret. It verifies only the
// address the account still has, so changing the address makes older links
// useless, and using a link twice does no harm.
const (
	recoveryEmailLinkTTL = 24 * time.Hour
	// recoveryEmailSends is how many links one account can ask for per
	// login-limit window.
	recoveryEmailSends = 3
	// codeJWTExpired is what the verify page shows as "link expired".
	codeJWTExpired = 8005
	// mailVerifyRecoveryEmail is the link's kind in mail_outbox.kind.
	mailVerifyRecoveryEmail = "verify_recovery_email"
)

func (s *Server) registerRecoveryEmailVerify() {
	s.handle("POST /core/v4/verify/send", true, s.sendRecoveryEmailLink)
	s.handle("POST /core/v4/verify/validate", false, s.validateRecoveryEmailLink)
}

func (s *Server) sendRecoveryEmailLink(c *ctx) (J, error) {
	var req struct{ Type string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.Type != "recovery_email" {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "Only a recovery email address can be verified on this server")
	}
	st, err := s.loadSettings(c.userID)
	if err != nil {
		return nil, err
	}
	email, _ := st["Email"].(map[string]any)
	addr, _ := email["Value"].(string)
	addr = normEmail(addr)
	if addr == "" {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Add a recovery email address first")
	}
	if status, _ := email["Status"].(float64); status == 1 {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "Your recovery email address is already verified")
	}
	if s.cfg.Mailer == nil {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "This server cannot send email, so it cannot verify your recovery email address")
	}
	if !s.mailable(c, addr) {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "This address cannot receive mail from this server")
	}
	key := []failLimit{{"verifyrecovery:" + c.userID, recoveryEmailSends}}
	if s.limited(key) {
		return nil, errf(http.StatusUnprocessableEntity, codeTooManyAttempts, "Too many verification emails. Please try again later")
	}
	s.failedAll(key)
	token := s.recoveryEmailToken(c.userID, addr, time.Now().Add(recoveryEmailLinkTTL))
	brand := s.brand()
	s.queueMail(mailVerifyRecoveryEmail, addr, fmt.Sprintf("Verify your %s recovery email address", brand), fmt.Sprintf(
		"This address was added as the recovery email of a %s account.\n\n"+
			"To confirm it is yours, open this link within 24 hours:\n\n%s/verify-email#%s\n\n"+
			"If you did not add it, you can ignore this email and the address stays unverified.\n",
		brand, appURLFrom(s.orgSiteURLOrServerFor(c, c.tenantID), "account"), token))
	return J{}, nil
}

func (s *Server) validateRecoveryEmailLink(c *ctx) (J, error) {
	var req struct{ JWT string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	userID, addr, expires, ok := s.parseRecoveryEmailToken(strings.TrimSpace(req.JWT))
	if !ok {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "This verification link is not valid")
	}
	if time.Now().After(expires) {
		return nil, errf(http.StatusUnprocessableEntity, codeJWTExpired, "This verification link has expired")
	}
	st, err := s.loadSettings(userID)
	if err != nil {
		return nil, err
	}
	email, _ := st["Email"].(map[string]any)
	cur, _ := email["Value"].(string)
	if email == nil || normEmail(cur) != addr {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "This link is for a recovery email address the account no longer uses")
	}
	email["Status"] = 1
	if _, err := s.saveSetting(userID, "Email", email); err != nil {
		return nil, err
	}
	return J{}, nil
}

// recoveryEmailToken is base64url(user \0 address \0 expiry) "." base64url(mac).
func (s *Server) recoveryEmailToken(userID, addr string, expires time.Time) string {
	payload := []byte(userID + "\x00" + addr + "\x00" + strconv.FormatInt(expires.Unix(), 10))
	return base64.RawURLEncoding.EncodeToString(payload) + "." + base64.RawURLEncoding.EncodeToString(s.recoveryEmailMAC(payload))
}

func (s *Server) recoveryEmailMAC(payload []byte) []byte {
	m := hmac.New(sha256.New, s.secret)
	m.Write([]byte("recovery-email\x00"))
	m.Write(payload)
	return m.Sum(nil)
}

func (s *Server) parseRecoveryEmailToken(token string) (userID, addr string, expires time.Time, ok bool) {
	p, sig, found := strings.Cut(token, ".")
	if !found {
		return
	}
	payload, err1 := base64.RawURLEncoding.DecodeString(p)
	mac, err2 := base64.RawURLEncoding.DecodeString(sig)
	if err1 != nil || err2 != nil || !hmac.Equal(mac, s.recoveryEmailMAC(payload)) {
		return
	}
	parts := strings.Split(string(payload), "\x00")
	if len(parts) != 3 {
		return
	}
	unix, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil {
		return
	}
	return parts[0], parts[1], time.Unix(unix, 0), true
}
