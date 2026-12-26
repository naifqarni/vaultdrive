package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Resetting someone else's lost second factor
// (docs/two-factor-and-recovery.md, "Lost second factor").
//
// Who may reset whom:
//   - The server's operator, from the admin panel, for any account but one
//     that signs in through an identity provider (which owns its
//     multi-factor sign-in). The panel asks for the operator's own password
//     and a fresh authenticator code, and a reason, which goes in the logs.
//     Operators reset each other with "Reset password and app"
//     (operator_accounts.go), which asks for the same.
//   - "vaultdrive user disable-2fa" on the server (DisableTwoFactor).
//
// A reset removes the authenticator app, its recovery codes and every
// security key, and signs the account out everywhere, with the sessions it
// opened as a member. Where the organization requires two-factor sign-in of
// the account, its next session is enroll-only at once, with no grace
// period and never locked out, until a new factor is set up or the
// organization's grace period (at least a day) has passed since the reset
// (twoFactorLimit). A reset from before the requirement was switched on
// counts for nothing. It is written to the organization's audit log (and the
// operator log, for the operator), and the account is emailed at its first
// address and its verified recovery email, so that someone who did not ask
// for it hears of it at once.
//
// It never touches the password or the keys: a reset alone does not let
// whoever made it into the account, and a stolen password alone is still
// not enough where a factor is required, beyond setting one up. That window
// is why the person is emailed and why the one who resets must confirm who
// they are.

const (
	mailTwoFactorReset = "two_factor_reset"
	mailNetworksOff    = "org_networks_off"
	maxResetReason     = 200
	// maxConfirmFails wrong confirmations end the panel session.
	maxConfirmFails = 5
)

// resetSecondFactorsTx removes every second factor of userID, ends all its
// sessions, and marks its membership for twoFactorLimit.
func resetSecondFactorsTx(tx *sql.Tx, userID string, now int64) error {
	for _, q := range []string{
		`DELETE FROM totp WHERE user_id=?`,
		`DELETE FROM totp_recovery_codes WHERE user_id=?`,
		`DELETE FROM fido2_keys WHERE user_id=?`,
	} {
		if _, err := tx.Exec(q, userID); err != nil {
			return err
		}
	}
	if err := endUserSessionsTx(tx, userID); err != nil {
		return err
	}
	_, err := tx.Exec(`UPDATE org_members SET two_factor_reset=? WHERE user_id=?`, now, userID)
	return err
}

// clearTwoFactorReset forgets a reset once the account has a new factor.
func clearTwoFactorReset(tx *sql.Tx, userID string) error {
	_, err := tx.Exec(`UPDATE org_members SET two_factor_reset=0 WHERE user_id=? AND two_factor_reset<>0`, userID)
	return err
}

// hasSecondFactor reports whether userID has an authenticator app or a
// security key, read in tx.
func hasSecondFactor(tx querier, userID string) (bool, error) {
	var n int
	err := tx.QueryRow(`SELECT (SELECT COUNT(*) FROM totp WHERE user_id=?1 AND secret IS NOT NULL) + (SELECT COUNT(*) FROM fido2_keys WHERE user_id=?1)`, userID).Scan(&n)
	return n > 0, err
}

// twoFactorRequiredOf reports whether the organization of userID requires
// two-factor sign-in of them, so that their next session will only set up
// a new factor.
func (s *Server) twoFactorRequiredOf(ctx context.Context, userID string) (bool, error) {
	p, err := s.twoFactorPolicyOf(ctx, userID)
	if err != nil || p.sso {
		return false, err
	}
	o := orgTwoFactorSetting(p.orgSettings)
	_, covered := s.twoFactorDeadline(o, p.role, p.memberCreated, p.graceFrom)
	return covered, nil
}

// notifyTwoFactorReset emails userID that their factors were removed, at
// their first address and their verified recovery email. orgName names the
// organization whose administrator did it, "" for the operator.
// It returns how many emails it queued: none when the server has no mail,
// or the person has no address mail reaches.
func (s *Server) notifyTwoFactorReset(ctx context.Context, userID, tenant, orgName string, at time.Time) int {
	if s.cfg.Mailer == nil {
		return 0
	}
	base := s.orgSiteURLOrServer(ctx, tenant)
	link := appURLFrom(base, "account")
	seen, sent := map[string]bool{}, 0
	first := primaryEmail(s.st.DB, userID)
	recovery, err := s.verifiedRecoveryEmail(s.st.DB, userID)
	if err != nil {
		s.log.Error("two-factor reset: recovery email", "err", err)
	}
	for _, addr := range []string{first, recovery} {
		addr = strings.ToLower(strings.TrimSpace(addr))
		if addr == "" || seen[addr] || !s.outsideAddress(addr, base) {
			continue
		}
		seen[addr] = true
		subject, body := twoFactorResetMail(s.userMailLang(s.st.DB, userID), s.brand(), orgName, at, link)
		if s.queueMailOK(mailTwoFactorReset, addr, subject, body) {
			sent++
		}
	}
	return sent
}

// logText makes free text, such as a reason, safe for a log target: one
// line, no separators of the target's key=value list, at most n bytes.
func logText(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == ',' || r == '=':
			return ' '
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029':
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		s = s[:n]
		for len(s) > 0 && !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
	}
	return s
}

// ---- The operator ----

// operatorConfirm is what the panel sends for an action that asks the
// operator to confirm who they are.
type operatorConfirm struct {
	Password string
	Code     string
}

// confirmOperator asks the operator who sends r for their password and a
// fresh authenticator code, each code once, before an action that takes a
// protection off someone (a second factor, a network list, another
// operator's sign-in): a panel left open, or a stolen session cookie, is
// then not enough. API tokens cannot do these. (Other routes that change
// an organization's sign-in, such as its identity provider, do not ask for
// it yet.) With AdminPasswordOnly
// (development servers) the password alone is enough when no code is
// given. Failures count towards the address's sign-in limit, go to the
// operator log, and after maxConfirmFails end the session.
func (a *adminAPI) confirmOperator(r *http.Request, p operatorConfirm) error {
	if err := needSession(r); err != nil {
		return err
	}
	op := operatorOf(r.Context())
	if a.s.blocked("admin-ip:"+a.clientIP(r), adminFailsPerIP) {
		return adminErr(http.StatusTooManyRequests, "Too many failed attempts. Try again later")
	}
	var stored, secret string
	var last int64
	err := a.s.st.DB.QueryRowContext(r.Context(), `SELECT password_hash, totp_secret, totp_last_step FROM operators WHERE id=? AND status=?`,
		op.id, operatorActive).Scan(&stored, &secret, &last)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if stored == "" {
		stored = dummyOperatorHash
	}
	ok := checkOperatorPassword(stored, p.Password) && err == nil
	code := strings.ReplaceAll(strings.TrimSpace(p.Code), " ", "")
	switch {
	case !ok:
	case a.passwordOnly() && code == "":
	case secret == "":
		ok = false
	default:
		plain, err := a.s.st.OpenString(store.SealOperatorTOTP, op.id, secret)
		if err != nil {
			return err
		}
		step := matchTOTP(plain, code, last)
		ok = step != 0
		if ok {
			res, err := a.s.st.DB.ExecContext(r.Context(), `UPDATE operators SET totp_last_step=? WHERE id=? AND totp_last_step<?`, step, op.id, step)
			if err != nil {
				return err
			}
			n, _ := res.RowsAffected()
			ok = n == 1
		}
	}
	if !ok {
		// Counted per address and per session, not per operator name: a
		// stolen session must not be able to lock the operator out of
		// signing in. After a few failures the session ends.
		a.s.failed("admin-ip:"+a.clientIP(r), adminFailsPerIP)
		a.logOperator(r, nil, "", "operator.confirm_failed", "operator="+op.id+",path="+logText(redactPath(r.URL.Path), 120))
		if ck, err := r.Cookie(adminCookie); err == nil && ck.Value != "" {
			key := "admin-confirm:" + sha256Hex(ck.Value)
			a.s.failed(key, maxConfirmFails)
			if a.s.blocked(key, maxConfirmFails) {
				if _, err := a.s.st.DB.ExecContext(r.Context(), `DELETE FROM operator_sessions WHERE id=?`, sha256Hex(ck.Value)); err != nil {
					return err
				}
				a.logOperator(r, nil, "", "operator.sign_out", "reason=confirm_failed")
				return adminErr(http.StatusUnauthorized, "Too many wrong passwords or codes. Sign in again")
			}
		}
		return adminErr(http.StatusForbidden, "Wrong password or code")
	}
	return nil
}

// decodeConfirm reads an action's body: the confirmation and, in into,
// anything else.
func decodeConfirm(r *http.Request, into any) error {
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 8192)).Decode(into); err != nil {
		return adminErr(http.StatusBadRequest, "Confirm with your password and a code from your authenticator app")
	}
	return nil
}

// resetUserTwoFactor removes a user's second factors, for someone who lost
// them: POST /api/users/{id}/2fa/reset with Password, Code and Reason.
func (a *adminAPI) resetUserTwoFactor(r *http.Request) (any, error) {
	var req struct {
		operatorConfirm
		Reason string
	}
	if err := decodeConfirm(r, &req); err != nil {
		return nil, err
	}
	reason := logText(req.Reason, maxResetReason)
	if reason == "" {
		return nil, adminErr(http.StatusBadRequest, "Say why, such as how you checked who asked")
	}
	if err := a.confirmOperator(r, req.operatorConfirm); err != nil {
		return nil, err
	}
	id, _, tenant, err := a.target(r)
	if err != nil {
		return nil, err
	}
	now := a.s.now()
	err = a.s.st.TxContext(r.Context(), func(tx *sql.Tx) error {
		var sso bool
		if err := tx.QueryRow(`SELECT sso FROM users WHERE id=?`, id).Scan(&sso); err != nil {
			return err
		}
		if sso {
			return adminErr(http.StatusConflict, "This account signs in through its organization's identity provider. Reset its second factor there")
		}
		has, err := hasSecondFactor(tx, id)
		if err != nil {
			return err
		}
		if !has {
			return adminErr(http.StatusConflict, "This account has no authenticator app or security key")
		}
		return resetSecondFactorsTx(tx, id, now.Unix())
	})
	if err != nil {
		return nil, err
	}
	// The reason may hold a phone number or a ticket: it goes in the
	// operator log only, and the organization's audit log names the user.
	a.logOperator(r, nil, tenant, "operator.user_2fa_reset", "user="+id+",reason="+reason)
	auditTenant := tenant
	if auditTenant == "" {
		auditTenant = "operator"
	}
	a.s.appendAudit(context.WithoutCancel(r.Context()), auditRecord{tenant: auditTenant, user: "operator", action: "operator.user_2fa_reset", target: "user=" + id, ip: a.clientIP(r)})
	sent := a.s.notifyTwoFactorReset(context.WithoutCancel(r.Context()), id, tenant, "", now)
	// The reset is done; a failed read only leaves the hint out.
	mustSetUp, err := a.s.twoFactorRequiredOf(r.Context(), id)
	if err != nil {
		a.s.log.Error("two-factor reset: read the requirement", "err", err, "user", id)
	}
	return J{"MustSetUp": mustSetUp, "Emailed": sent > 0}, nil
}
