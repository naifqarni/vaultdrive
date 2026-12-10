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

func (s *Server) externalState(q querier, email string) (int, error) {
	var n int
	if err := q.QueryRow(`SELECT COUNT(*) FROM addresses WHERE email=? COLLATE NOCASE`, email).Scan(&n); err != nil {
		return 0, err
	}
	if n > 0 {
		return extRegistered, nil
	}
	return extPending, nil
}

func (s *Server) externalJSON(q querier, id string) (J, error) {
	var inviter, invitee, sig string
	var perms int
	var created int64
	err := q.QueryRow(`SELECT inviter_email, invitee_email, permissions, signature, created FROM external_invitations WHERE id=?`, id).
		Scan(&inviter, &invitee, &perms, &sig, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	state, err := s.externalState(q, invitee)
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
	id := store.NewID()
	err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		sh, err := s.manageShare(tx, c.userID, c.r.PathValue("shareID"))
		if err != nil {
			return err
		}
		var inviter string
		err = tx.QueryRow(`SELECT email FROM addresses WHERE id=? AND user_id=?`, in.InviterAddressID, c.userID).Scan(&inviter)
		if errors.Is(err, sql.ErrNoRows) {
			return errf(422, codeInvalidValue, "The inviter address is not yours")
		}
		if err != nil {
			return err
		}
		if state, err := s.externalState(tx, in.InviteeEmail); err != nil {
			return err
		} else if state == extRegistered {
			return errf(422, codeInvalidValue, "This person has an account; invite them directly")
		}
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM external_invitations WHERE share_id=? AND invitee_email=?`, sh.ID, in.InviteeEmail).Scan(&n); err != nil {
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
	var n int
	if err := q.QueryRow(`SELECT COUNT(*) FROM external_invitations WHERE id=? AND share_id=?`, id, sh.ID).Scan(&n); err != nil {
		return "", err
	}
	if n == 0 {
		return "", errNotFound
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
	rows, err := s.st.DB.Query(`SELECT e.id, s.id, s.volume_id FROM external_invitations e JOIN shares s ON s.id=e.share_id
		JOIN volumes v ON v.id=s.volume_id
		WHERE (v.user_id=?1 OR EXISTS (SELECT 1 FROM members m WHERE m.share_id=s.id AND m.user_id=?1 AND (`+memberPermsSQL+` & ?2)=?2))
		AND EXISTS (SELECT 1 FROM addresses a WHERE a.email=e.invitee_email COLLATE NOCASE)
		ORDER BY e.created`, c.userID, permAdmin)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []J{}
	for rows.Next() {
		var id, shareID, volumeID string
		if err := rows.Scan(&id, &shareID, &volumeID); err != nil {
			return nil, err
		}
		out = append(out, J{"VolumeID": volumeID, "ShareID": shareID, "ExternalInvitationID": id})
	}
	return J{"ExternalInvitations": out, "AnchorID": nil, "More": false}, rows.Err()
}
