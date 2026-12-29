package server

import (
	"context"
	"database/sql"
	"errors"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// External invitations are for people who have no account on this server yet
// (rule 11.5). State 1 means pending; state 2 means the person has since got
// an account, and someone who manages the share can then turn it into a
// normal invitation (POST .../invitations with ExternalInvitationID).

const (
	extPending    = 1
	extRegistered = 2
)

func (s *Server) externalInvitationRoutes() {
	p := "/drive/v2/shares/{shareID}/external-invitations"
	s.handle("POST "+p, true, s.inviteExternal)
	s.handle("PUT "+p+"/{invitationID}", true, s.updateExternalInvitation)
	s.handle("DELETE "+p+"/{invitationID}", true, s.deleteExternalInvitation)
	s.handle("POST "+p+"/{invitationID}/sendemail", true, s.resendExternalInvitation)
	// GET p is served through the dispatcher in sharing.go, and so is
	// GET /drive/v2/shares/external-invitations below.
}

// externalState says whether the invitee of an external invitation of
// tenant's share now has an account the tenant can share with: its own
// guest for the address, or an account it may reach (org_links.go).
func (s *Server) externalState(q querier, tenant, email string) (int, error) {
	_, _, ok, err := s.addressFor(q, tenant, email)
	if err != nil {
		return 0, err
	}
	if ok {
		return extRegistered, nil
	}
	return extPending, nil
}

// shareTenant is the tenant of the volume a share is in.
func shareTenant(q querier, shareID string) (string, error) {
	return store.ShareVolumeTenant(context.TODO(), q, shareID)
}

func (s *Server) externalJSON(q querier, id string) (J, error) {
	e, err := store.GetExternalInvitation(context.TODO(), q, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	tenant, err := shareTenant(q, e.ShareID)
	if err != nil {
		return nil, err
	}
	state, err := s.externalState(q, tenant, e.InviteeEmail)
	if err != nil {
		return nil, err
	}
	return J{"ExternalInvitationID": id, "InviterEmail": e.InviterEmail, "InviteeEmail": e.InviteeEmail, "Permissions": e.Permissions,
		"ExternalInvitationSignature": e.Signature, "State": state, "CreateTime": e.Created}, nil
}

func (s *Server) inviteExternal(c *ctx) (J, error) {
	var req struct {
		ExternalInvitation struct {
			InviterAddressID, InviteeEmail, ExternalInvitationSignature string
			Permissions                                                 int
		}
		EmailDetails emailDetails
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	in := req.ExternalInvitation
	if in.InviteeEmail == "" || in.ExternalInvitationSignature == "" || !validPerms(in.Permissions) {
		return nil, errBadInput
	}
	if err := s.chargeInviteMail(c, in.InviteeEmail); err != nil {
		return nil, err
	}
	id := store.NewID()
	// One invitation of a share at a time, so that two at once cannot both
	// find the person not invited yet.
	shareID := c.r.PathValue("shareID")
	err := s.st.TxContext(store.WithLocks(c.Context(), "share-invites:"+shareID), func(tx *sql.Tx) error {
		sh, err := s.manageShare(tx, c.userID, shareID)
		if err != nil {
			return err
		}
		if err := sh.mayGrant(in.Permissions); err != nil {
			return err
		}
		if err := s.checkGuestShare(c, tx, sh.ID); err != nil {
			return err
		}
		tenant, err := shareTenant(tx, sh.ID)
		if err != nil {
			return err
		}
		inviter, err := store.UserAddressEmail(context.TODO(), tx, c.userID, in.InviterAddressID)
		inviter = publicEmail(inviter)
		if errors.Is(err, store.ErrNotFound) {
			return errf(422, codeInvalidValue, "The inviter address is not yours")
		}
		if err != nil {
			return err
		}
		if state, err := s.externalState(tx, tenant, in.InviteeEmail); err != nil {
			return err
		} else if state == extRegistered {
			return errf(422, codeInvalidValue, "This person has an account; invite them directly")
		}
		n, err := store.ExternalInviteeCount(context.TODO(), tx, sh.ID, in.InviteeEmail)
		if err != nil {
			return err
		}
		if n > 0 {
			return errf(422, codeAlreadyExists, "This person was already invited")
		}
		return store.AddExternalInvitation(context.TODO(), tx, store.ExternalInvitation{ID: id, ShareID: sh.ID, InviterEmail: inviter,
			InviteeEmail: in.InviteeEmail, Permissions: in.Permissions, Signature: in.ExternalInvitationSignature, Created: store.Now()})
	})
	if err != nil {
		return nil, err
	}
	j, err := s.externalJSON(c.db(), id)
	if err != nil {
		return nil, err
	}
	s.mailExternalInvitation(c, j["InviterEmail"].(string), in.InviteeEmail, req.EmailDetails)
	return J{"ExternalInvitation": j}, nil
}

// externalOf loads an external invitation of a share the caller manages.
func (s *Server) externalOf(q querier, c *ctx) (string, error) {
	sh, err := s.manageShare(q, c.userID, c.r.PathValue("shareID"))
	if err != nil {
		return "", err
	}
	id := c.r.PathValue("invitationID")
	perms, err := store.ExternalInvitationPerms(context.TODO(), q, id, sh.ID)
	if errors.Is(err, store.ErrNotFound) {
		return "", errNotFound
	}
	if err != nil {
		return "", err
	}
	// An invitation for more than the caller holds is not theirs to change.
	if err := sh.mayGrant(perms); err != nil {
		return "", err
	}
	return id, nil
}

func (s *Server) updateExternalInvitation(c *ctx) (J, error) {
	var req struct{ Permissions int }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if !validPerms(req.Permissions) {
		return nil, errBadInput
	}
	sh, err := s.manageShare(c.db(), c.userID, c.r.PathValue("shareID"))
	if err != nil {
		return nil, err
	}
	if err := sh.mayGrant(req.Permissions); err != nil {
		return nil, err
	}
	id, err := s.externalOf(c.db(), c)
	if err != nil {
		return nil, err
	}
	return J{}, store.SetExternalInvitationPerms(c.Context(), c.db(), id, req.Permissions)
}

func (s *Server) deleteExternalInvitation(c *ctx) (J, error) {
	id, err := s.externalOf(c.db(), c)
	if err != nil {
		return nil, err
	}
	return J{}, store.DeleteExternalInvitation(c.Context(), c.db(), id)
}

// resendExternalInvitation sends the invitation email again. Without a
// mailer it is accepted without sending anything, and the inviter tells the
// person themselves.
func (s *Server) resendExternalInvitation(c *ctx) (J, error) {
	id, err := s.externalOf(c.db(), c)
	if err != nil {
		return nil, err
	}
	inviter, invitee, err := s.invitationEmails(c.db(), "external_invitations", id, c.r.PathValue("shareID"))
	if err != nil {
		return nil, err
	}
	if err := s.chargeInviteMail(c, invitee); err != nil {
		return nil, err
	}
	s.mailExternalInvitation(c, inviter, invitee, emailDetails{})
	return J{}, nil
}

func (s *Server) listExternalInvitations(c *ctx) (J, error) {
	sh, err := s.manageShare(c.db(), c.userID, c.r.PathValue("shareID"))
	if err != nil {
		return nil, err
	}
	ids, err := store.ExternalInvitationIDs(c.Context(), c.db(), sh.ID)
	if err != nil {
		return nil, err
	}
	out := []J{}
	for _, id := range ids {
		j, err := s.externalJSON(c.db(), id)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return J{"ExternalInvitations": out}, nil
}

// listConvertibleInvitations lists, across the shares the caller can manage,
// the external invitations whose invitee now has an account.
func (s *Server) listConvertibleInvitations(c *ctx) (J, error) {
	found, err := store.ManagedExternalInvitations(c.Context(), c.db(), c.userID, permAdmin)
	if err != nil {
		return nil, err
	}
	out := []J{}
	for _, x := range found {
		if st, err := s.externalState(c.db(), x.Tenant, x.InviteeEmail); err != nil {
			return nil, err
		} else if st != extRegistered {
			continue
		}
		out = append(out, J{"VolumeID": x.VolumeID, "ShareID": x.ShareID, "ExternalInvitationID": x.ID})
	}
	return J{"ExternalInvitations": out, "AnchorID": nil, "More": false}, nil
}
