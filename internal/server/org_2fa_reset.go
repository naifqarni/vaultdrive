package server

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/naifqarni/vaultdrive/internal/store"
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
//   - the organization's owner: only the server's operator can, so that an
//     administrator cannot take the factor off the person who can remove
//     them;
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
	// A fresh proof: inline, or an unlock (password and second factor)
	// from the last two minutes, which is how the web client answers the
	// password prompt before it retries. The usual ten-minute unlock is not
	// enough: this takes a second factor off someone, so a stolen session
	// in its unlocked minutes must not do it.
	var proof srpProof
	if err := c.bodyOpt(&proof); err != nil {
		return nil, err
	}
	if proof.SRPSession == "" && !s.freshPasswordScope(c) {
		return nil, errNeedPassword()
	}
	if err := c.requirePasswordScope(proof); err != nil {
		return nil, err
	}
	now := s.now()
	var userID string
	res, err := s.updateOrgMember(c, func(tx *sql.Tx, org orgMembership, r memberRow) error {
		// Again in the transaction, read afresh: the member may have been
		// made an administrator or the owner meanwhile.
		var err error
		if r.role, r.owner, err = store.MemberRoleOwner(context.TODO(), tx, r.id, org.id); err != nil {
			return err
		}
		if err := c.manages(tx, org, r.id, r.role); err != nil {
			return err
		}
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
	// The reset is done; a failed read only leaves the name out.
	orgName, err := store.OrgName(c.Context(), c.db(), org.id)
	if err != nil && !errors.Is(err, store.ErrNotFound) && !errors.Is(err, context.Canceled) {
		s.log.Error("two-factor reset: read the organization's name", "err", err, "org", org.id)
	}
	if orgName == "" {
		orgName = "your organization"
	}
	sent := s.notifyTwoFactorReset(context.WithoutCancel(c.Context()), userID, org.id, orgName, now)
	// The reset is done; a failed read only leaves the hint out.
	mustSetUp, err := s.twoFactorRequiredOf(c.Context(), userID)
	if err != nil {
		s.log.Error("two-factor reset: read the requirement", "err", err, "user", userID)
	}
	res["MustSetUp"] = boolInt(mustSetUp)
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
		return errf(http.StatusUnprocessableEntity, codeNotAllowed, "Only the server's operator can reset the organization owner's two-factor authentication")
	}
	sso, err := store.UserSignsInBySSO(context.TODO(), q, r.userID.String)
	if err != nil {
		return err
	}
	if sso {
		return errf(http.StatusUnprocessableEntity, codeNotAllowed, "This user signs in through your identity provider. Reset their second factor there")
	}
	return nil
}

// freshUnlock is how recent an unlock counts as a fresh proof.
const freshUnlock = 2 * time.Minute

// freshPasswordScope reports whether the session was unlocked within
// freshUnlock.
func (s *Server) freshPasswordScope(c *ctx) bool {
	until, err := store.SessionScopeUntil(c.Context(), c.db(), c.uid)
	if err != nil {
		return false // no row, or the database failed: not unlocked
	}
	granted := until - int64(passwordScopeTTL/time.Second)
	return granted >= store.Now()-int64(freshUnlock/time.Second)
}
