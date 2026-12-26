package server

import (
	"context"
	"database/sql"
	"net/http"
)

// An organization's administrator resets the second factor of a member who
// lost it: PUT /core/v4/members/{id}/2fa-reset, with the administrator's
// password proof in the body (or a recent one). What a reset does is in
// twofactor_reset.go.
//
// Who may: an administrator with the right to update users
// (account.user.update), for a member who has joined; another
// administrator only if they hold the Owner role (manages). Not:
//   - themselves: they have their recovery codes and recovery phrase, and
//     an administrator who can reset their own factor has none;
//   - an Owner: only the server's operator can, so that one administrator
//     cannot take the factor off the person who can remove them;
//   - a member who signs in through the organization's identity provider,
//     whose multi-factor sign-in is there;
//   - anyone, while the administrator has no second factor of their own:
//     the password proof must carry one.
//
// The reset is in the organization's audit log (member.two_factor_reset),
// and the member is emailed.

func (s *Server) resetMemberTwoFactor(c *ctx) (J, error) {
	org, r, err := c.memberOf(c.r.PathValue("id"), true)
	if err != nil {
		return nil, err
	}
	if err := checkMemberTwoFactorReset(c.db(), org, r); err != nil {
		return nil, err
	}
	enabled, err := s.twoFactorEnabled(c.userID)
	if err != nil {
		return nil, err
	}
	if enabled == 0 {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "Set up two-factor authentication on your own account first")
	}
	var proof srpProof
	if err := c.bodyOpt(&proof); err != nil {
		return nil, err
	}
	if err := c.requirePasswordScope(proof); err != nil {
		return nil, err
	}
	now := s.now()
	var userID string
	res, err := s.updateOrgMember(c, func(tx *sql.Tx, org orgMembership, r memberRow) error {
		// Again in the transaction: the member may have changed meanwhile.
		if err := checkMemberTwoFactorReset(tx, org, r); err != nil {
			return err
		}
		has, err := hasSecondFactor(tx, r.userID.String)
		if err != nil {
			return err
		}
		if !has {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "This user has no authenticator app or security key")
		}
		userID = r.userID.String
		return resetSecondFactorsTx(tx, userID, now.Unix())
	})
	if err != nil {
		return nil, err
	}
	var orgName string
	c.db().QueryRow(`SELECT name FROM organizations WHERE id=?`, org.id).Scan(&orgName)
	if orgName == "" {
		orgName = "your organization"
	}
	sent := s.notifyTwoFactorReset(context.WithoutCancel(c.Context()), userID, org.id, orgName, now)
	res["MustSetUp"] = boolInt(s.twoFactorRequiredOf(c.Context(), userID))
	res["Emailed"] = boolInt(sent > 0)
	return res, nil
}

// checkMemberTwoFactorReset refuses the members an administrator may not
// reset (see above).
func checkMemberTwoFactorReset(q querier, org orgMembership, r memberRow) error {
	switch {
	case !r.userID.Valid:
		return errf(http.StatusUnprocessableEntity, codeNotAllowed, "This user has not joined yet")
	case r.id == org.memberID:
		return errf(http.StatusUnprocessableEntity, codeNotAllowed, "Use a recovery code or your recovery phrase, or ask the server's operator")
	case r.owner:
		return errf(http.StatusUnprocessableEntity, codeNotAllowed, "Only the server's operator can reset an owner's two-factor authentication")
	}
	var sso bool
	if err := q.QueryRow(`SELECT sso FROM users WHERE id=?`, r.userID.String).Scan(&sso); err != nil {
		return err
	}
	if sso {
		return errf(http.StatusUnprocessableEntity, codeNotAllowed, "This user signs in through your identity provider. Reset their second factor there")
	}
	return nil
}
