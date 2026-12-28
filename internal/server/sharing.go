package server

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Sharing with other users of this server.
//
// The owner creates a "standard share" on a file or folder: a new key whose
// passphrase is readable by the owner and, through one extra key packet per
// person, by each invited user. An invitation carries that key packet. When
// the invited user accepts, the invitation becomes a membership, and the
// shared link with everything below it becomes reachable for them.

const shareStandard = 2

func (s *Server) sharingRoutes() {
	s.handle("POST /drive/volumes/{volumeID}/shares", true, s.createShare)
	s.handle("GET /drive/v2/volumes/{volumeID}/shares", true, s.sharedByMe)
	s.handle("DELETE /drive/shares/{shareID}", true, s.deleteShare)
	s.handle("PUT /drive/shares/{shareID}/editors-can-share", true, s.setEditorsCanShare)

	s.handle("POST /drive/v2/shares/{shareID}/invitations", true, s.inviteUser)
	s.handle("PUT /drive/v2/shares/{shareID}/invitations/{invitationID}", true, s.updateInvitation)
	s.handle("DELETE /drive/v2/shares/{shareID}/invitations/{invitationID}", true, s.deleteInvitation)
	s.handle("POST /drive/v2/shares/{shareID}/invitations/{invitationID}/sendemail", true, s.resendInvitation)

	s.handle("PUT /drive/v2/shares/{shareID}/members/{memberID}", true, s.updateMember)
	s.handle("DELETE /drive/v2/shares/{shareID}/members/{memberID}", true, s.removeMember)

	s.handle("GET /drive/v2/shares/invitations", true, s.myInvitations)
	s.handle("GET /drive/v2/shares/external-invitations", true, s.listConvertibleInvitations)
	s.externalInvitationRoutes()
	s.handle("POST /drive/v2/shares/invitations/{invitationID}/accept", true, s.acceptInvitation)
	s.handle("POST /drive/v2/shares/invitations/{invitationID}/reject", true, s.rejectInvitation)

	// These four collide in Go's router, so one pattern serves them.
	s.dispatch("GET /drive/v2/shares/{a}/{b}", []alt{
		{first: "invitations", param: "invitationID", h: s.wrap("GET /drive/v2/shares/invitations/{invitationID}", true, s.getInvitation)},
		{second: "invitations", param: "shareID", h: s.wrap("GET /drive/v2/shares/{shareID}/invitations", true, s.listShareInvitations)},
		{second: "external-invitations", param: "shareID", h: s.wrap("GET /drive/v2/shares/{shareID}/external-invitations", true, s.listExternalInvitations)},
		{second: "members", param: "shareID", h: s.wrap("GET /drive/v2/shares/{shareID}/members", true, s.listMembers)},
		{second: "watermark", param: "shareID", h: s.wrap("GET /drive/v2/shares/{shareID}/watermark", true, s.shareWatermark)},
	})

	s.handle("GET /drive/v2/sharedwithme", true, s.sharedWithMe)
	s.handle("GET /drive/v2/user-link-access", true, s.userLinkAccess)
}

type member struct {
	ID, AddressID, Email, InviterEmail     string
	Permissions                            int
	KeyPacket, KeyPacketSig, SessionKeySig string
	Created                                int64
}

// memberPermsSQL is the permissions a member holds, for a query that joins
// members as m and their share as s. When the owner lets editors manage
// access (EditorsCanShare), editors are administrators of the share, as in
// Proton: the clients then offer them the share dialog, and the server lets
// them invite and manage people. Turning the setting off makes them editors
// again, since what is stored stays the editor role.
const memberPermsSQL = store.MemberPermsSQL

func getMember(q querier, shareID, userID string) (member, error) {
	var m member
	err := q.QueryRow(`SELECT m.id, m.address_id, m.email, m.inviter_email, `+memberPermsSQL+`, m.key_packet, m.key_packet_sig, m.session_key_sig, m.created
		FROM members m JOIN shares s ON s.id=m.share_id WHERE m.share_id=? AND m.user_id=?`, shareID, userID).
		Scan(&m.ID, &m.AddressID, &m.Email, &m.InviterEmail, &m.Permissions, &m.KeyPacket, &m.KeyPacketSig, &m.SessionKeySig, &m.Created)
	if errors.Is(err, sql.ErrNoRows) {
		return m, errNotFound
	}
	return m, err
}

// membershipJSON is the membership block attached to a shared link.
func (s *Server) membershipJSON(q querier, userID, shareID string) (J, error) {
	m, err := getMember(q, shareID, userID)
	if err != nil {
		return nil, err
	}
	var key, pass, passSig, creator string
	if err := q.QueryRow(`SELECT key, passphrase, passphrase_sig, creator FROM shares WHERE id=?`, shareID).Scan(&key, &pass, &passSig, &creator); err != nil {
		return nil, err
	}
	return J{
		"ShareID": shareID, "MembershipID": m.ID, "AddressID": m.AddressID, "Permissions": m.Permissions,
		"InviteTime": m.Created, "InviterEmail": m.InviterEmail, "MemberSharePassphraseKeyPacket": m.KeyPacket,
		"InviterSharePassphraseKeyPacketSignature": armoredSignature(m.KeyPacketSig), "InviteeSharePassphraseSessionKeySignature": armoredSignature(m.SessionKeySig),
		"SharePassphrase": withKeyPacket(pass, m.KeyPacket), "SharePassphraseSignature": passSig, "ShareCreatorEmail": creator, "ShareKey": key,
	}, nil
}

func validPerms(p int) bool { return p == permRead || p == permWrite || p == permAdmin }

type shareRow struct {
	ID, VolumeID, LinkID string
	LinkType             int
	OwnerID              string
	// Ceiling is the most the caller may hand out on this share: everything
	// for the owner and for a member stored as an administrator; the editor
	// role for an editor who manages access only because the owner lets
	// editors share. What a member holds through that setting is lent, and
	// so is never something they can grant, keep or use against the people
	// the owner chose as administrators.
	Ceiling int
}

// mayGrant refuses permissions above what the caller holds in their own right.
func (sh *shareRow) mayGrant(p int) error {
	if p&sh.Ceiling != p {
		return errf(http.StatusUnprocessableEntity, codeNotAllowed, "You cannot give more access than you have")
	}
	return nil
}

// mayManageMember refuses changing a member who holds more than the caller
// in their own right, or the caller's own membership.
func (sh *shareRow) mayManageMember(q querier, userID, memberID string) error {
	var target string
	var perms int
	err := q.QueryRow(`SELECT user_id, permissions FROM members WHERE id=? AND share_id=?`, memberID, sh.ID).Scan(&target, &perms)
	if errors.Is(err, sql.ErrNoRows) {
		return errNotFound
	}
	if err != nil {
		return err
	}
	if target == userID && sh.OwnerID != userID {
		return errf(http.StatusUnprocessableEntity, codeNotAllowed, "You cannot change your own access")
	}
	return sh.mayGrant(perms)
}

// manageShare loads a share that the caller may administer: the owner of
// the volume, or a member holding admin permissions on the share. It is a
// standard share, or the main share of an organization's shared drive,
// whose members are the people who can open the drive.
func (s *Server) manageShare(q querier, userID, shareID string) (*shareRow, error) {
	sh := &shareRow{ID: shareID}
	err := q.QueryRow(`SELECT s.volume_id, s.link_id, l.type, v.user_id FROM shares s JOIN volumes v ON v.id=s.volume_id
		JOIN links l ON l.id=s.link_id WHERE s.id=? AND (s.type=? OR (s.type=1 AND v.org_id<>''))`, shareID, shareStandard).Scan(&sh.VolumeID, &sh.LinkID, &sh.LinkType, &sh.OwnerID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	if sh.OwnerID == userID {
		sh.Ceiling = permAdmin
		return sh, nil
	}
	m, err := getMember(q, shareID, userID)
	if err != nil {
		return nil, err
	}
	if m.Permissions&permAdmin != permAdmin {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "You do not have permission to manage this share")
	}
	// m.Permissions counts the editors-can-share setting; the ceiling is
	// the role as stored.
	if err := q.QueryRow(`SELECT permissions FROM members WHERE share_id=? AND user_id=?`, shareID, userID).Scan(&sh.Ceiling); err != nil {
		return nil, err
	}
	return sh, nil
}

// deleteSharesOf removes the standard shares on a link with their members and invitations.
func deleteSharesOf(tx *sql.Tx, volumeID, linkID string) error {
	// Members lose access, and invitees an invitation they still see in
	// their lists, so their shared-with-me lists need a reload.
	if err := notifyShareMembers(tx, `s.volume_id=? AND s.link_id=? AND s.type<>1`, volumeID, linkID); err != nil {
		return err
	}
	if err := notifyInvitees(tx, `s.volume_id=? AND s.link_id=? AND s.type<>1`, volumeID, linkID); err != nil {
		return err
	}
	// The share's organization rules go with it (watermark.go).
	if err := deleteShareWatermarks(tx, volumeID, linkID); err != nil {
		return err
	}
	for _, q := range []string{
		// A link's allowed emails, codes and grants before the link:
		// row-level security reaches them through it.
		`DELETE FROM share_url_emails WHERE share_url_id IN (SELECT u.id FROM share_urls u JOIN shares s ON s.id=u.share_id WHERE s.volume_id=? AND s.link_id=? AND s.type<>1)`,
		`DELETE FROM share_url_codes WHERE share_url_id IN (SELECT u.id FROM share_urls u JOIN shares s ON s.id=u.share_id WHERE s.volume_id=? AND s.link_id=? AND s.type<>1)`,
		`DELETE FROM share_url_grants WHERE share_url_id IN (SELECT u.id FROM share_urls u JOIN shares s ON s.id=u.share_id WHERE s.volume_id=? AND s.link_id=? AND s.type<>1)`,
		`DELETE FROM share_urls WHERE share_id IN (SELECT id FROM shares WHERE volume_id=? AND link_id=? AND type<>1)`,
		`DELETE FROM members WHERE share_id IN (SELECT id FROM shares WHERE volume_id=? AND link_id=? AND type<>1)`,
		`DELETE FROM invitations WHERE share_id IN (SELECT id FROM shares WHERE volume_id=? AND link_id=? AND type<>1)`,
		`DELETE FROM external_invitations WHERE share_id IN (SELECT id FROM shares WHERE volume_id=? AND link_id=? AND type<>1)`,
		`DELETE FROM shares WHERE volume_id=? AND link_id=? AND type<>1`,
	} {
		if _, err := tx.Exec(q, volumeID, linkID); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) createShare(c *ctx) (J, error) {
	a, err := c.access()
	if err != nil {
		return nil, err
	}
	var req struct {
		AddressID, RootLinkID, ShareKey, SharePassphrase, SharePassphraseSignature string
		PassphraseKeyPacket, NameKeyPacket                                         string
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.ShareKey == "" || req.SharePassphrase == "" || req.SharePassphraseSignature == "" || req.PassphraseKeyPacket == "" {
		return nil, errBadInput
	}
	if err := s.requireDriveKeysIn(c, a.volumeID, req.ShareKey); err != nil {
		return nil, err
	}
	if err := c.notGuest(); err != nil {
		return nil, err
	}
	var email, keyID string
	err = c.db().QueryRow(`SELECT a.email, k.id FROM addresses a JOIN address_keys k ON k.address_id=a.id AND k.is_primary=1
		WHERE a.id=? AND a.user_id=? ORDER BY k.key_version DESC LIMIT 1`, req.AddressID, c.userID).Scan(&email, &keyID)
	if err != nil {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Unknown address")
	}
	email = publicEmail(email)
	id := store.NewID()
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		l, err := a.link(tx, req.RootLinkID, permAdmin)
		if err != nil {
			return err
		}
		if !l.ParentID.Valid || l.State != stateActive {
			return errf(422, codeInvalidRequirements, "This item cannot be shared")
		}
		var existing string
		if err := tx.QueryRow(`SELECT id FROM shares WHERE volume_id=? AND link_id=? AND type=?`, a.volumeID, l.ID, shareStandard).Scan(&existing); err == nil {
			return &apiError{Status: 422, Code: codeAlreadyExists, Message: "This item is already shared", Details: J{"ShareID": existing}}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO shares(id,volume_id,type,link_id,creator,address_id,address_key_id,key,passphrase,passphrase_sig,created,
			passphrase_key_packet,name_key_packet) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, a.volumeID, shareStandard, l.ID, email, req.AddressID, keyID,
			req.ShareKey, req.SharePassphrase, req.SharePassphraseSignature, store.Now(), req.PassphraseKeyPacket, req.NameKeyPacket); err != nil {
			return err
		}
		return addEvent(c.Context(), tx, a.volumeID, evUpdateMeta, l)
	})
	if err != nil {
		return nil, err
	}
	return J{"Share": J{"ID": id, "EditorsCanShare": false}}, nil
}

func (s *Server) sharedByMe(c *ctx) (J, error) {
	a, err := c.access()
	if err != nil {
		return nil, err
	}
	if err := a.ownerOnly(); err != nil {
		return nil, err
	}
	var mainShare string
	if err := c.db().QueryRow(`SELECT share_id FROM volumes WHERE id=?`, a.volumeID).Scan(&mainShare); err != nil {
		return nil, err
	}
	rows, err := c.db().Query(`SELECT s.id, s.link_id FROM shares s JOIN links l ON l.id=s.link_id
		WHERE s.volume_id=? AND s.type=? AND l.state=1 ORDER BY s.created`, a.volumeID, shareStandard)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	links := []J{}
	for rows.Next() {
		var id, linkID string
		if err := rows.Scan(&id, &linkID); err != nil {
			return nil, err
		}
		links = append(links, J{"ShareID": id, "LinkID": linkID, "ContextShareID": mainShare})
	}
	return J{"Links": links, "AnchorID": nil, "More": false}, rows.Err()
}

func (s *Server) deleteShare(c *ctx) (J, error) {
	return J{}, s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		sh, err := s.manageShare(tx, c.userID, c.r.PathValue("shareID"))
		if err != nil {
			return err
		}
		if err := sh.mayGrant(permAdmin); err != nil {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "Only the owner or an administrator can stop sharing")
		}
		var n int
		if err := tx.QueryRow(`SELECT (SELECT COUNT(*) FROM members WHERE share_id=?1) + (SELECT COUNT(*) FROM invitations WHERE share_id=?1)
			+ (SELECT COUNT(*) FROM share_urls WHERE share_id=?1) + (SELECT COUNT(*) FROM external_invitations WHERE share_id=?1)`, sh.ID).Scan(&n); err != nil {
			return err
		}
		if n > 0 && c.r.URL.Query().Get("Force") != "1" {
			return errf(422, codeInvalidRequirements, "The share still has members or invitations")
		}
		if err := deleteSharesOf(tx, sh.VolumeID, sh.LinkID); err != nil {
			return err
		}
		l, err := getLink(c.Context(), tx, sh.VolumeID, sh.LinkID)
		if err != nil {
			return err
		}
		if err := addEvent(c.Context(), tx, sh.VolumeID, evUpdateMeta, l); err != nil {
			return err
		}
		if n == 0 {
			return nil // an empty share going away changes nothing for anyone
		}
		return linkActivity(tx, sh.VolumeID, c.userID, actShareStop, l)
	})
}

func (s *Server) setEditorsCanShare(c *ctx) (J, error) {
	var req struct{ Value bool }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	return J{}, s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		sh, err := s.manageShare(tx, c.userID, c.r.PathValue("shareID"))
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE shares SET editors_can_share=? WHERE id=?`, req.Value, sh.ID); err != nil {
			return err
		}
		// Editors become administrators of the share, or stop being ones:
		// their apps reload what is shared with them.
		return notifyShareMembers(tx, `s.id=? AND m.permissions=?`, sh.ID, permWrite)
	})
}

func invitationJSON(id, inviter, invitee string, perms int, kp, kpSig string, created int64) J {
	return J{"InvitationID": id, "InviterEmail": inviter, "InviteeEmail": invitee, "Permissions": perms,
		"KeyPacket": kp, "KeyPacketSignature": kpSig, "CreateTime": created}
}

var errNoAccount = errf(422, codeNotExists, "This person does not have an account on this server")

func (s *Server) inviteUser(c *ctx) (J, error) {
	var req struct {
		Invitation struct {
			InviterEmail, InviteeEmail, KeyPacket, KeyPacketSignature string
			Permissions                                               int
			ExternalInvitationID                                      *string
		}
		EmailDetails emailDetails
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	in := req.Invitation
	if in.KeyPacket == "" || in.KeyPacketSignature == "" || !validPerms(in.Permissions) {
		return nil, errBadInput
	}
	if err := c.notGuest(); err != nil {
		return nil, err
	}
	if err := s.chargeInviteMail(c, in.InviteeEmail); err != nil {
		return nil, err
	}
	id, now := store.NewID(), store.Now()
	err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		sh, err := s.manageShare(tx, c.userID, c.r.PathValue("shareID"))
		if err != nil {
			return err
		}
		if err := sh.mayGrant(in.Permissions); err != nil {
			return err
		}
		if mine, err := ownsAddress(tx, c.userID, in.InviterEmail); err != nil {
			return err
		} else if !mine {
			return errf(422, codeInvalidValue, "The inviter address is not yours")
		}
		// Seen from the caller's organization: its own guest for the
		// address, or an account it may reach (org_links.go).
		inviteeID, inviteeAddr, found, err := s.addressFor(tx, c.tenantID, in.InviteeEmail)
		if err != nil {
			return err
		}
		if !found {
			if _, _, exists, err := s.addressFor(tx, "", in.InviteeEmail); err != nil {
				return err
			} else if exists {
				// The account exists, outside what the caller may reach. It
				// answers as unknown, as the key lookup did: isolation does
				// not tell who has an account elsewhere.
				return refuse(c.tenantID, "drive.share_outside_refused", "shareID="+sh.ID, errNoAccount)
			}
			return errNoAccount
		}
		if err := s.checkDirectShare(c, tx, inviteeID, sh.ID); err != nil {
			return err
		}
		if g, err := guestHost(tx, inviteeID); err != nil {
			return err
		} else if g != "" {
			in.Permissions = permRead // guests only view
		}
		var n int
		if inviteeID == sh.OwnerID || inviteeID == c.userID {
			return errf(422, codeInvalidRequirements, "This person already has access")
		}
		if err := tx.QueryRow(`SELECT (SELECT COUNT(*) FROM members WHERE share_id=?1 AND user_id=?2) +
			(SELECT COUNT(*) FROM invitations WHERE share_id=?1 AND invitee_user_id=?2)`, sh.ID, inviteeID).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return errf(422, codeAlreadyExists, "This person was already invited")
		}
		_, err = tx.Exec(`INSERT INTO invitations(id,share_id,inviter_email,invitee_email,invitee_user_id,invitee_address_id,permissions,key_packet,key_packet_sig,created)
			VALUES(?,?,?,?,?,?,?,?,?,?)`, id, sh.ID, in.InviterEmail, in.InviteeEmail, inviteeID, inviteeAddr, in.Permissions, in.KeyPacket, in.KeyPacketSignature, now)
		if err != nil {
			return err
		}
		// Converting an invitation sent before the person had an account.
		if in.ExternalInvitationID != nil && *in.ExternalInvitationID != "" {
			if _, err := tx.Exec(`DELETE FROM external_invitations WHERE id=? AND share_id=?`, *in.ExternalInvitationID, sh.ID); err != nil {
				return err
			}
		}
		if err := shareActivity(tx, sh.ID, activity{Action: actShareInvite, Actor: c.userID, Target: inviteeID, Detail: in.InviteeEmail}); err != nil {
			return err
		}
		// The invitee's shared-with-me view lists pending invitations too.
		return addUserEvent(tx, inviteeID, userEventShare)
	})
	if err != nil {
		return nil, err
	}
	s.mailInvitation(c, in.InviterEmail, in.InviteeEmail, req.EmailDetails)
	return J{"Invitation": invitationJSON(id, in.InviterEmail, in.InviteeEmail, in.Permissions, in.KeyPacket, in.KeyPacketSignature, now)}, nil
}

func (s *Server) listShareInvitations(c *ctx) (J, error) {
	sh, err := s.manageShare(c.db(), c.userID, c.r.PathValue("shareID"))
	if err != nil {
		return nil, err
	}
	rows, err := c.db().Query(`SELECT id, inviter_email, invitee_email, permissions, key_packet, key_packet_sig, created FROM invitations WHERE share_id=? ORDER BY created`, sh.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []J{}
	for rows.Next() {
		var id, inviter, invitee, kp, kpSig string
		var perms int
		var created int64
		if err := rows.Scan(&id, &inviter, &invitee, &perms, &kp, &kpSig, &created); err != nil {
			return nil, err
		}
		out = append(out, invitationJSON(id, inviter, invitee, perms, kp, kpSig, created))
	}
	return J{"Invitations": out}, rows.Err()
}

// changed turns "no row was affected" into a not-found error.
func changed(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errNotFound
	}
	return nil
}

func (s *Server) updateInvitation(c *ctx) (J, error) {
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
	var current int
	if err := c.db().QueryRow(`SELECT permissions FROM invitations WHERE id=? AND share_id=?`, c.r.PathValue("invitationID"), sh.ID).Scan(&current); errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	} else if err != nil {
		return nil, err
	}
	if err := sh.mayGrant(current); err != nil {
		return nil, err
	}
	// A guest only ever views (org_guests.go).
	if err := refuseGuestWrite(c.db(), store.GuestInvitation, c.r.PathValue("invitationID"), sh.ID, req.Permissions); err != nil {
		return nil, err
	}
	return J{}, changed(c.db().Exec(`UPDATE invitations SET permissions=? WHERE id=? AND share_id=?`, req.Permissions, c.r.PathValue("invitationID"), sh.ID))
}

func (s *Server) deleteInvitation(c *ctx) (J, error) {
	sh, err := s.manageShare(c.db(), c.userID, c.r.PathValue("shareID"))
	if err != nil {
		return nil, err
	}
	id := c.r.PathValue("invitationID")
	return J{}, s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		var invitee string
		err := tx.QueryRow(`SELECT invitee_user_id FROM invitations WHERE id=? AND share_id=?`, id, sh.ID).Scan(&invitee)
		if errors.Is(err, sql.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM invitations WHERE id=? AND share_id=?`, id, sh.ID); err != nil {
			return err
		}
		// The invitee's list and pending-invitation count drop it.
		return addUserEvent(tx, invitee, userEventShare)
	})
}

// resendInvitation accepts the request but sends nothing: the server has no
// mail delivery. Invited users see the invitation in their client.
func (s *Server) resendInvitation(c *ctx) (J, error) {
	sh, err := s.manageShare(c.db(), c.userID, c.r.PathValue("shareID"))
	if err != nil {
		return nil, err
	}
	inviter, invitee, err := s.invitationEmails(c.db(), "invitations", c.r.PathValue("invitationID"), sh.ID)
	if err != nil {
		return nil, err
	}
	if err := s.chargeInviteMail(c, invitee); err != nil {
		return nil, err
	}
	s.mailInvitation(c, inviter, invitee, emailDetails{})
	return J{}, nil
}

func targetType(linkType int) int { return linkType } // 1 folder, 2 file

func (s *Server) listMembers(c *ctx) (J, error) {
	sh, err := s.manageShare(c.db(), c.userID, c.r.PathValue("shareID"))
	if err != nil {
		return nil, err
	}
	rows, err := c.db().Query(`SELECT m.id, m.inviter_email, m.email, `+memberPermsSQL+`, m.key_packet, m.key_packet_sig, m.session_key_sig, m.created
		FROM members m JOIN shares s ON s.id=m.share_id WHERE m.share_id=? ORDER BY m.created`, sh.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []J{}
	for rows.Next() {
		var id, inviter, email, kp, kpSig, skSig string
		var perms int
		var created int64
		if err := rows.Scan(&id, &inviter, &email, &perms, &kp, &kpSig, &skSig, &created); err != nil {
			return nil, err
		}
		out = append(out, J{"MemberID": id, "InviterEmail": inviter, "Email": email, "Permissions": perms, "KeyPacket": kp,
			"KeyPacketSignature": kpSig, "SessionKeySignature": skSig, "CreateTime": created, "ShareTargetType": targetType(sh.LinkType)})
	}
	return J{"Members": out}, rows.Err()
}

func (s *Server) updateMember(c *ctx) (J, error) {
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
	return J{}, s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if err := sh.mayManageMember(tx, c.userID, c.r.PathValue("memberID")); err != nil {
			return err
		}
		if err := refuseGuestWrite(tx, store.GuestMember, c.r.PathValue("memberID"), sh.ID, req.Permissions); err != nil {
			return err
		}
		if err := changed(tx.Exec(`UPDATE members SET permissions=? WHERE id=? AND share_id=?`, req.Permissions, c.r.PathValue("memberID"), sh.ID)); err != nil {
			return err
		}
		return notifyShareMembers(tx, `m.id=? AND s.id=?`, c.r.PathValue("memberID"), sh.ID)
	})
}

// removeMember removes a member. Members may also remove themselves, which is
// how a user leaves a share.
func (s *Server) removeMember(c *ctx) (J, error) {
	shareID, memberID := c.r.PathValue("shareID"), c.r.PathValue("memberID")
	var memberUser string
	err := c.db().QueryRow(`SELECT user_id FROM members WHERE id=? AND share_id=?`, memberID, shareID).Scan(&memberUser)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	if memberUser != c.userID {
		sh, err := s.manageShare(c.db(), c.userID, shareID)
		if err != nil {
			return nil, err
		}
		if err := sh.mayManageMember(c.db(), c.userID, memberID); err != nil {
			return nil, err
		}
	}
	return J{}, s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		var email string
		if err := tx.QueryRow(`SELECT email FROM members WHERE id=? AND share_id=?`, memberID, shareID).Scan(&email); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err := changed(tx.Exec(`DELETE FROM members WHERE id=? AND share_id=?`, memberID, shareID)); err != nil {
			return err
		}
		if err := shareActivity(tx, shareID, activity{Action: actShareRemove, Actor: c.userID, Target: memberUser, Detail: email}); err != nil {
			return err
		}
		return addUserEvent(tx, memberUser, userEventShare)
	})
}

// myInvitations lists the caller's pending invitations, oldest first.
//
// ShareTargetTypes[] (repeated) keeps only invitations to those kinds of
// share; without it every invitation is listed. PageSize limits a page and
// AnchorID, the last invitation of the previous page, continues after it.
// More is true only together with an AnchorID: iOS starts over from the first
// page when More comes without one. An anchor that is gone (answered or
// withdrawn in between) also starts over; clients collect the IDs in a set.
func (s *Server) myInvitations(c *ctx) (J, error) {
	q := c.r.URL.Query()
	var types map[int]bool
	for _, key := range []string{"ShareTargetTypes[]", "ShareTargetTypes"} {
		for _, v := range q[key] {
			n, err := strconv.Atoi(v)
			if err != nil {
				return nil, errBadInput
			}
			if types == nil {
				types = map[int]bool{}
			}
			types[n] = true
		}
	}
	size := childrenPageSize
	if v := q.Get("PageSize"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return nil, errBadInput
		}
		size = min(n, childrenPageSize)
	}
	rows, err := c.db().Query(`SELECT i.id, i.share_id, s.volume_id, l.type FROM invitations i JOIN shares s ON s.id=i.share_id
		JOIN links l ON l.id=s.link_id WHERE i.invitee_user_id=? ORDER BY i.created, i.id`, c.userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := []J{}
	for rows.Next() {
		var id, shareID, volumeID string
		var linkType int
		if err := rows.Scan(&id, &shareID, &volumeID, &linkType); err != nil {
			return nil, err
		}
		if types != nil && !types[targetType(linkType)] {
			continue
		}
		all = append(all, J{"VolumeID": volumeID, "ShareID": shareID, "InvitationID": id, "ShareTargetType": targetType(linkType)})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if anchor := q.Get("AnchorID"); anchor != "" {
		for i, inv := range all {
			if inv["InvitationID"] == anchor {
				all = all[i+1:]
				break
			}
		}
	}
	out, more := all, len(all) > size
	var next any
	if more {
		out = all[:size]
		next = out[size-1]["InvitationID"]
	}
	return J{"Invitations": out, "AnchorID": next, "More": more}, nil
}

func (s *Server) getInvitation(c *ctx) (J, error) {
	id := c.r.PathValue("invitationID")
	res, err := invitationDetail(c.db(), id, c.userID)
	if errors.Is(err, errNotFound) {
		// The client lists invitations, then loads each one; one answered in
		// between still loads for a moment instead of failing the list.
		if res, ok := s.answered.get(id, c.userID); ok {
			return res, nil
		}
	}
	return res, err
}

// invitationDetail is an invitation as its invitee loads it.
func invitationDetail(q querier, invitationID, userID string) (J, error) {
	var id, shareID, inviter, invitee, kp, kpSig, volumeID, pass, key, creator, linkID, name string
	var perms, linkType int
	var created int64
	var mime, nameKP sql.NullString
	err := q.QueryRow(`SELECT i.id, i.share_id, i.inviter_email, i.invitee_email, i.permissions, i.key_packet, i.key_packet_sig, i.created,
		s.volume_id, s.passphrase, s.key, s.creator, s.name_key_packet, l.id, l.type, l.name, l.mime
		FROM invitations i JOIN shares s ON s.id=i.share_id JOIN links l ON l.id=s.link_id WHERE i.id=? AND i.invitee_user_id=?`,
		invitationID, userID).Scan(&id, &shareID, &inviter, &invitee, &perms, &kp, &kpSig, &created,
		&volumeID, &pass, &key, &creator, &nameKP, &linkID, &linkType, &name, &mime)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	// The invitee cannot reach the parent yet: the passphrase opens with their
	// key through the invitation's key packet, and the name with the share key
	// through the share's name key packet.
	return J{
		"Invitation": invitationJSON(id, inviter, invitee, perms, kp, kpSig, created),
		"Share":      J{"ShareID": shareID, "VolumeID": volumeID, "Passphrase": withKeyPacket(pass, kp), "ShareKey": key, "CreatorEmail": publicEmail(creator), "ShareTargetType": targetType(linkType)},
		"Link":       J{"Type": linkType, "LinkID": linkID, "Name": withKeyPacket(name, nameKP.String), "MIMEType": nullStr(mime)},
	}, nil
}

func (s *Server) acceptInvitation(c *ctx) (J, error) {
	var req struct{ SessionKeySignature string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.SessionKeySignature == "" {
		return nil, errBadInput
	}
	id := c.r.PathValue("invitationID")
	var detail J
	err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		var err error
		if detail, err = invitationDetail(tx, id, c.userID); err != nil {
			return err
		}
		var shareID, inviter, invitee, addrID, kp, kpSig string
		var perms int
		err = tx.QueryRow(`SELECT share_id, inviter_email, invitee_email, invitee_address_id, permissions, key_packet, key_packet_sig
			FROM invitations WHERE id=? AND invitee_user_id=?`, c.r.PathValue("invitationID"), c.userID).
			Scan(&shareID, &inviter, &invitee, &addrID, &perms, &kp, &kpSig)
		if errors.Is(err, sql.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		if g, err := guestHost(tx, c.userID); err != nil {
			return err
		} else if g != "" {
			perms = permRead // guests only view, whatever the invitation says
		}
		if _, err := tx.Exec(`INSERT INTO members(id,share_id,user_id,address_id,email,inviter_email,permissions,key_packet,key_packet_sig,session_key_sig,created)
			VALUES(?,?,?,?,?,?,?,?,?,?,?)`, store.NewID(), shareID, c.userID, addrID, invitee, inviter, perms, kp, kpSig, req.SessionKeySignature, store.Now()); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM invitations WHERE id=?`, c.r.PathValue("invitationID")); err != nil {
			return err
		}
		if err := shareActivity(tx, shareID, activity{Action: actShareJoin, Actor: c.userID, Detail: invitee}); err != nil {
			return err
		}
		return addUserEvent(tx, c.userID, userEventShare)
	})
	if err != nil {
		return nil, err
	}
	s.answered.put(id, c.userID, detail)
	return J{}, nil
}

func (s *Server) rejectInvitation(c *ctx) (J, error) {
	id := c.r.PathValue("invitationID")
	var detail J
	err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		var err error
		if detail, err = invitationDetail(tx, id, c.userID); err != nil {
			return err
		}
		if err := changed(tx.Exec(`DELETE FROM invitations WHERE id=? AND invitee_user_id=?`, id, c.userID)); err != nil {
			return err
		}
		// The invitee's other devices drop it from their lists too.
		return addUserEvent(tx, c.userID, userEventShare)
	})
	if err != nil {
		return nil, err
	}
	s.answered.put(id, c.userID, detail)
	return J{}, nil
}

func (s *Server) sharedWithMe(c *ctx) (J, error) {
	rows, err := c.db().Query(`SELECT s.volume_id, s.id, s.link_id, l.type FROM members m JOIN shares s ON s.id=m.share_id
		JOIN links l ON l.id=s.link_id JOIN volumes v ON v.id=s.volume_id
		WHERE m.user_id=? AND l.state=1 AND v.state=1 ORDER BY m.created`, c.userID)
	if err != nil {
		return nil, err
	}
	type item struct {
		volumeID, shareID, linkID string
		linkType                  int
	}
	var items []item
	for rows.Next() {
		var x item
		if err := rows.Scan(&x.volumeID, &x.shareID, &x.linkID, &x.linkType); err != nil {
			rows.Close()
			return nil, err
		}
		items = append(items, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []J{}
	for _, x := range items {
		// A shared item in a folder the owner trashed opens for nobody
		// (access.perms), so it is not listed either.
		if trashed, err := underTrashedFolder(c.db(), x.volumeID, x.linkID); err != nil {
			return nil, err
		} else if trashed {
			continue
		}
		out = append(out, J{"VolumeID": x.volumeID, "ShareID": x.shareID, "LinkID": x.linkID, "ShareTargetType": targetType(x.linkType)})
	}
	return J{"Links": out, "AnchorID": nil, "More": false}, nil
}

// userLinkAccess tells a user how they can reach a link: the share they
// reach it through, or the invitations waiting for them on it.
func (s *Server) userLinkAccess(c *ctx) (J, error) {
	q := c.r.URL.Query()
	volumeID, linkID := q.Get("VolumeID"), q.Get("LinkID")
	if volumeID == "" {
		c.db().QueryRow(`SELECT volume_id FROM shares WHERE id=?`, q.Get("ShareID")).Scan(&volumeID)
	}
	invitations := []J{}
	rows, err := c.db().Query(`SELECT i.id, i.share_id, l.type FROM invitations i JOIN shares s ON s.id=i.share_id JOIN links l ON l.id=s.link_id
		WHERE i.invitee_user_id=? AND s.volume_id=? AND s.link_id=?`, c.userID, volumeID, linkID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id, shareID string
		var linkType int
		if err := rows.Scan(&id, &shareID, &linkType); err != nil {
			rows.Close()
			return nil, err
		}
		invitations = append(invitations, J{"VolumeID": volumeID, "ShareID": shareID, "InvitationID": id, "ShareTargetType": targetType(linkType)})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	var context any
	a, err := s.volumeAccessIn(c.db(), c.userID, volumeID)
	if err == nil {
		if a.owner {
			if _, err := getLink(c.Context(), c.db(), volumeID, linkID); err == nil {
				var shareID, rootID string
				if err := c.db().QueryRow(`SELECT s.id, s.link_id FROM shares s JOIN volumes v ON v.share_id=s.id WHERE v.id=?`, volumeID).Scan(&shareID, &rootID); err != nil {
					return nil, err
				}
				context = J{"VolumeID": volumeID, "ShareID": shareID, "LinkID": rootID}
			}
		} else {
			// Walk up to the nearest share the caller is a member of.
			for cur, depth := linkID, 0; cur != "" && depth < 1000; depth++ {
				if a.roots[cur] != 0 {
					var shareID string
					if err := c.db().QueryRow(`SELECT s.id FROM shares s JOIN members m ON m.share_id=s.id WHERE s.link_id=? AND m.user_id=?`, cur, c.userID).Scan(&shareID); err != nil {
						return nil, err
					}
					context = J{"VolumeID": volumeID, "ShareID": shareID, "LinkID": cur}
					break
				}
				var parent sql.NullString
				if c.db().QueryRow(`SELECT parent_id FROM links WHERE volume_id=? AND id=?`, volumeID, cur).Scan(&parent) != nil {
					break
				}
				cur = parent.String
			}
		}
	} else if !errors.Is(err, errNotFound) {
		return nil, err
	}
	if context == nil && len(invitations) == 0 {
		return nil, errNotFound
	}
	return J{"ContextShare": context, "Invitations": invitations}, nil
}
