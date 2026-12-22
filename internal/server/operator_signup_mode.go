package server

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
)

// Sign-up modes, chosen by the operator in the admin panel (operator_panel.go). With
// no choice stored, Config.AllowSignup picks open or closed.
const (
	SignupOpen   = "open"   // anyone who can reach the server
	SignupInvite = "invite" // only the addresses and domains in signup_invites
	SignupClosed = "closed" // nobody; the operator or an organization admin adds users
)

const settingSignupMode = "signup_mode"

// signupMode is the sign-up mode in force.
func (s *Server) signupMode(ctx context.Context) (string, error) {
	var v string
	err := s.st.DB.QueryRowContext(ctx, `SELECT v FROM operator_settings WHERE k=?`, settingSignupMode).Scan(&v)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if s.cfg.AllowSignup {
			return SignupOpen, nil
		}
		return SignupClosed, nil
	case err != nil:
		return "", err
	}
	return v, nil
}

func validSignupMode(m string) bool {
	return m == SignupOpen || m == SignupInvite || m == SignupClosed
}

var errSignupDisabled = errf(http.StatusUnprocessableEntity, codeSignupDisabled, "Sign-up is disabled on this server")

// signupAllowed reports whether the address may sign up: anyone while sign-up
// is open, nobody while it is closed, and an invited address (or one on an
// invited domain) while it is invite-only. addr is empty when the client has
// not named one yet; only open sign-up allows that.
func (s *Server) signupAllowed(c *ctx, addr string) error {
	mode, err := s.signupMode(c.Context())
	if err != nil {
		return err
	}
	switch mode {
	case SignupOpen:
		return nil
	case SignupInvite:
		ok, err := s.invited(c.Context(), addr)
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
		return errf(http.StatusUnprocessableEntity, codeSignupDisabled, "Sign-up on this server is by invitation only, and this address is not invited")
	}
	return errSignupDisabled
}

// invited reports whether signup_invites lists the address or its domain.
func (s *Server) invited(ctx context.Context, addr string) (bool, error) {
	addr = normEmail(addr)
	_, domain, ok := cutLastAt(addr)
	if !ok || domain == "" {
		return false, nil
	}
	var n int
	err := s.st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM signup_invites WHERE pattern=? OR pattern=?`, addr, "@"+domain).Scan(&n)
	return n > 0, err
}

// normInvitePattern checks and normalizes an invitation: a whole address,
// or "@domain".
func normInvitePattern(p string) (string, bool) {
	p = normEmail(p)
	if len(p) > 254 || strings.ContainsAny(p, " \t\r\n,;") {
		return "", false
	}
	if domain, ok := strings.CutPrefix(p, "@"); ok {
		return p, emailDomainRE.MatchString(domain)
	}
	local, domain, ok := cutLastAt(p)
	return p, ok && emailLocalRE.MatchString(local) && emailDomainRE.MatchString(domain)
}
