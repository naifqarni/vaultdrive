package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Account deletion from the apps: Settings → Delete account on the web, and
// the iOS app's web view (GET core/v4/users/delete, then the lite app).
//
// An account whose organization is its own deletes itself with everything it
// owns (deleteAccountTx, as vaultdrive user delete does), once the request
// carries the password, or the session was unlocked with it and the second
// factor (the web app asks for both first). An account in an organization
// with other members, or with invitations waiting, is refused: an
// administrator removes it, and the refusal names who those are.
func (s *Server) registerAccountDelete() {
	s.handle("GET /core/v4/users/delete", true, func(c *ctx) (J, error) {
		if err := s.canDeleteAccount(c.userID); err != nil {
			return nil, err
		}
		return J{}, nil
	})
	s.handle("PUT /core/v4/users/delete", true, s.deleteOwnAccount)
}

// maxNamedAdmins is how many administrators a refusal names.
const maxNamedAdmins = 3

// canDeleteAccount refuses an account that shares its organization with
// other members or invitations.
func (s *Server) canDeleteAccount(userID string) error {
	m, err := s.findOrg(s.st.DB, userID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	ctx := context.TODO()
	others, err := store.OtherOrgMembers(ctx, s.st.DB, m.id, m.memberID)
	if err != nil {
		return err
	}
	if others == 0 {
		return nil
	}
	name, err := store.OrgName(ctx, s.st.DB, m.id)
	if errors.Is(err, store.ErrNotFound) {
		// A membership without its organization is broken data: a 500,
		// logged, not a "not found" for the person.
		return fmt.Errorf("organization %s of a membership is missing", m.id)
	}
	if err != nil {
		return err
	}
	org := "your organization"
	if name != "" {
		org = "the organization " + name
	}
	ids, err := store.EnabledOrgAdminsExcept(ctx, s.st.DB, m.id, memberRoleAdmin, memberStateEnabled, userID)
	if err != nil {
		return err
	}
	var admins []string
	for i, id := range ids {
		if len(admins) == maxNamedAdmins {
			admins = append(admins, fmt.Sprintf("%d more", len(ids)-i))
			break
		}
		email, err := s.primaryEmail(id)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if email != "" {
			admins = append(admins, email)
		}
	}
	var msg string
	switch {
	case m.role == memberRoleAdmin && len(admins) == 0:
		msg = fmt.Sprintf("You're the only administrator of %s, which has other members or invitations. Remove them first, then you can delete your account.", org)
	case m.role == memberRoleAdmin:
		msg = fmt.Sprintf("Your account is part of %s, which has other members. Another administrator (%s) can remove you from it, or remove the other members and invitations first.", org, strings.Join(admins, ", "))
	case len(admins) == 0:
		msg = fmt.Sprintf("Your account is part of %s, so only its administrators can delete it. Ask the server administrator.", org)
	default:
		msg = fmt.Sprintf("Your account is part of %s, so only its administrators can delete it. Ask %s.", org, strings.Join(admins, ", "))
	}
	return errf(http.StatusUnprocessableEntity, codeNotAllowed, msg)
}

// deleteOwnAccount deletes the signed-in account. The reason and feedback
// the web app sends are not kept.
func (s *Server) deleteOwnAccount(c *ctx) (J, error) {
	var req struct {
		srpProof
		Reason, Feedback, Email string
	}
	if err := c.bodyOpt(&req); err != nil {
		return nil, err
	}
	if err := s.canDeleteAccount(c.userID); err != nil {
		return nil, err
	}
	proof, err := s.requirePassword(c, req.srpProof)
	if err != nil {
		return nil, err
	}
	// The account's rows reach into other organizations (comments in their
	// documents, their people's bookmarks of its links), which the caller's
	// scope may not, and row-level security would hide them from the
	// delete. Every row it removes is keyed by this account's own ids, as
	// for an operator's or an administrator's delete (org_guests.go).
	sys := store.System(c.Context(), "account: delete own account")
	if err := s.st.TxContext(sys, func(tx *sql.Tx) error { return deleteAccountTx(tx, c.userID) }); err != nil {
		if errors.Is(err, errInOrganization) {
			// Someone joined the organization since the check above.
			if err := s.canDeleteAccount(c.userID); err != nil {
				return nil, err
			}
		}
		return nil, err
	}
	s.log.Info("account deleted by its owner", "user", c.userID)
	res := J{}
	if proof != "" {
		res["ServerProof"] = proof
	}
	return res, nil
}
