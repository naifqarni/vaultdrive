package server

import (
	"net/http"
)

// Organization rules inside the Proton API (docs/code-map.md).
//
// The Proton handlers do not carry an organization's rules inline. Each
// point where an organization may refuse or change what a Proton route does
// calls one named check, listed here, and the rules live in the org_ and
// idp_ files behind it:
//
//   - every signed-in request (authenticate, core.go): the organization's
//     own host (hostOrg, org_domains.go), session rules (checkSessionPolicy,
//     org_sessions.go), allowed networks (checkNetwork, org_networks.go) and
//     the two-factor requirement (twoFactorLimit, org_2fa_enforce.go);
//   - choosing how to sign in (authInfo, core.go): the organization's own
//     host (loginHostRefusal, org_domains.go) and single sign-on
//     (passwordRefusedBySSO, idp_oidc_signin.go);
//   - the password step (authLogin, core.go): orgPasswordSignInRules
//     below;
//   - sharing: who may be invited (checkDirectShare in sharing.go,
//     checkCalendarShare in calendar_sharing.go and calendar_attendees.go, checkGuestShare in
//     external.go, all in org_links.go), what a guest may hold
//     (refuseGuestWrite, org_guests.go), public links (checkPublicLink in
//     public.go, org_links.go) and a share's watermark when the share goes
//     (deleteShareWatermarks, watermark.go);
//   - deleting for good (deleteTree, drive.go): legal holds
//     (refuseIfVolumeHeld, org_holds.go).

// orgPasswordSignInRules are the organization's rules for a password that
// was just proven: single sign-on, the two-factor lockout and allowed
// networks. limits are the sign-in's failure counters, cleared when the
// two-factor lockout refuses (the password itself was right).
func (s *Server) orgPasswordSignInRules(c *ctx, userID string, limits []failLimit) error {
	// authInfo skips the single sign-on check for a re-authentication
	// challenge, so check again here: a password must never start a new
	// session for a member whose organization requires single sign-on,
	// however the challenge was obtained.
	if refused, err := s.passwordRefusedBySSO(s.st.DB, userID); err != nil {
		return err
	} else if refused {
		return errf(http.StatusUnprocessableEntity, codeNotAllowed,
			"Your organization requires single sign-on. Enter your email address and sign in through your organization")
	}
	// A member locked out under their organization's two-factor
	// requirement gets no session (org_2fa_enforce.go).
	p, err := s.twoFactorPolicyOf(c.Context(), userID)
	if err != nil {
		return err
	}
	if kind, err := s.twoFactorLimit(c.Context(), "", userID, p); err != nil {
		return err
	} else if kind == limitTwoFactorLocked {
		s.succeededAll(limits)
		s.auditFailure(c, userID, "auth.login_two_factor_locked")
		return errf(http.StatusUnprocessableEntity, codeNotAllowed, twoFactorLockedText)
	}
	// The password step is refused outside the organization's allowed
	// networks too, not only the requests after it (org_networks.go).
	var tenant string
	if err := s.st.DB.QueryRowContext(c.Context(), `SELECT tenant_id FROM users WHERE id=?`, userID).Scan(&tenant); err != nil {
		return err
	}
	if err := s.checkNetwork(c.r, userID, tenant); err != nil {
		return err
	}
	return nil
}
