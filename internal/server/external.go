package server

import (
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
	var t string
	err := q.QueryRow(`SELECT v.tenant_id FROM shares s JOIN volumes v ON v.id=s.volume_id WHERE s.id=?`, shareID).Scan(&t)
	return t, err
}

func (s *Server) externalJSON(q querier, id string) (J, error) {
	var inviter, invitee, sig, shareID string
	var perms int
	var created int64
	err := q.QueryRow(`SELECT inviter_email, invitee_email, permissions, signature, created, share_id FROM external_invitations WHERE id=?`, id).
		Scan(&inviter, &invitee, &perms, &sig, &created, &shareID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	tenant, err := shareTenant(q, shareID)
	if err != nil {
		return nil, err
	}
	state, err := s.externalState(q, tenant, invitee)
	if err != nil {
		return nil, err
	}
	return J{"ExternalInvitationID": id, "InviterEmail": inviter, "InviteeEmail": invitee, "Permissions": perms,
		"ExternalInvitationSignature": sig, "State": state, "CreateTime": created}, nil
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
	err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		sh, err := s.manageShare(tx, c.userID, c.r.PathValue("shareID"))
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
		var inviter string
		err = tx.QueryRow(`SELECT email FROM addresses WHERE id=? AND user_id=?`, in.InviterAddressID, c.userID).Scan(&inviter)
		inviter = publicEmail(inviter)
		if errors.Is(err, sql.ErrNoRows) {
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
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM external_invitations WHERE share_id=? AND LOWER(invitee_email)=LOWER(?)`, sh.ID, in.InviteeEmail).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return errf(422, codeAlreadyExists, "This person was already invited")
		}
		_, err = tx.Exec(`INSERT INTO external_invitations(id,share_id,inviter_email,invitee_email,permissions,signature,created) VALUES(?,?,?,?,?,?,?)`,
			id, sh.ID, inviter, in.InviteeEmail, in.Permissions, in.ExternalInvitationSignature, store.Now())
		return err
	})
	if err != nil {
		return nil, err
	}
	j, err := s.externalJSON(s.st.DB, id)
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
	var perms int
	err = q.QueryRow(`SELECT permissions FROM external_invitations WHERE id=? AND share_id=?`, id, sh.ID).Scan(&perms)
	if errors.Is(err, sql.ErrNoRows) {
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
	sh, err := s.manageShare(s.st.DB, c.userID, c.r.PathValue("shareID"))
	if err != nil {
		return nil, err
	}
	if err := sh.mayGrant(req.Permissions); err != nil {
		return nil, err
	}
	id, err := s.externalOf(s.st.DB, c)
	if err != nil {
		return nil, err
	}
	_, err = s.st.DB.Exec(`UPDATE external_invitations SET permissions=? WHERE id=?`, req.Permissions, id)
	return J{}, err
}

func (s *Server) deleteExternalInvitation(c *ctx) (J, error) {
	id, err := s.externalOf(s.st.DB, c)
	if err != nil {
		return nil, err
	}
	_, err = s.st.DB.Exec(`DELETE FROM external_invitations WHERE id=?`, id)
	return J{}, err
}

// resendExternalInvitation sends the invitation email again. Without a
// mailer it is accepted without sending anything, and the inviter tells the
// person themselves.
func (s *Server) resendExternalInvitation(c *ctx) (J, error) {
	id, err := s.externalOf(s.st.DB, c)
	if err != nil {
		return nil, err
	}
	inviter, invitee, err := s.invitationEmails(s.st.DB, "external_invitations", id, c.r.PathValue("shareID"))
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
	sh, err := s.manageShare(s.st.DB, c.userID, c.r.PathValue("shareID"))
	if err != nil {
		return nil, err
	}
	rows, err := s.st.DB.Query(`SELECT id FROM external_invitations WHERE share_id=? ORDER BY created`, sh.ID)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []J{}
	for _, id := range ids {
		j, err := s.externalJSON(s.st.DB, id)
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
	rows, err := s.st.DB.Query(`SELECT e.id, s.id, s.volume_id, v.tenant_id, e.invitee_email FROM external_invitations e JOIN shares s ON s.id=e.share_id
		JOIN volumes v ON v.id=s.volume_id
		WHERE (v.user_id=?1 OR EXISTS (SELECT 1 FROM members m WHERE m.share_id=s.id AND m.user_id=?1 AND (`+memberPermsSQL+` & ?2)=?2))
		ORDER BY e.created`, c.userID, permAdmin)
	if err != nil {
		return nil, err
	}
	type row struct{ id, shareID, volumeID, tenant, email string }
	var found []row
	for rows.Next() {
		var x row
		if err := rows.Scan(&x.id, &x.shareID, &x.volumeID, &x.tenant, &x.email); err != nil {
			rows.Close()
			return nil, err
		}
		found = append(found, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []J{}
	for _, x := range found {
		if st, err := s.externalState(s.st.DB, x.tenant, x.email); err != nil {
			return nil, err
		} else if st != extRegistered {
			continue
		}
		out = append(out, J{"VolumeID": x.volumeID, "ShareID": x.shareID, "ExternalInvitationID": x.id})
	}
	return J{"ExternalInvitations": out, "AnchorID": nil, "More": false}, nil
}
