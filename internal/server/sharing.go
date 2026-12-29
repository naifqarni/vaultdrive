package server

import (
	"context"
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
	r, err := store.GetShareMembership(context.TODO(), q, shareID, userID)
	if errors.Is(err, store.ErrNotFound) {
		return member{}, errNotFound
	}
	return member(r), err
}

// membershipJSON is the membership block attached to a shared link.
func (s *Server) membershipJSON(q querier, userID, shareID string) (J, error) {
	m, err := getMember(q, shareID, userID)
	if err != nil {
		return nil, err
	}
	k, err := store.GetShareKeys(context.TODO(), q, shareID)
	if err != nil {
		return nil, err
	}
	key, pass, passSig, creator := k.Key, k.Passphrase, k.PassphraseSig, k.Creator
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
	target, perms, err := store.MemberOfShare(context.TODO(), q, memberID, sh.ID)
	if errors.Is(err, store.ErrNotFound) {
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
	cx := context.TODO()
	r, err := store.GetManagedShare(cx, q, shareID, shareStandard)
	if errors.Is(err, store.ErrNotFound) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	sh.VolumeID, sh.LinkID, sh.LinkType, sh.OwnerID = r.VolumeID, r.LinkID, r.LinkType, r.OwnerID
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
	if sh.Ceiling, err = store.StoredMemberPerms(cx, q, shareID, userID); err != nil {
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
	return store.DeleteLinkShares(context.TODO(), tx, volumeID, linkID)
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
	email, keyID, err := store.PrimaryAddressKey(c.Context(), c.db(), req.AddressID, c.userID)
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
		cx := context.TODO()
		if existing, err := store.LinkShareOf(cx, tx, a.volumeID, l.ID, shareStandard); err != nil {
			return err
		} else if existing != "" {
			return &apiError{Status: 422, Code: codeAlreadyExists, Message: "This item is already shared", Details: J{"ShareID": existing}}
		}
		if err := store.AddLinkShare(cx, tx, store.NewLinkShare{ID: id, VolumeID: a.volumeID, Type: shareStandard, LinkID: l.ID, Creator: email,
			AddressID: req.AddressID, AddressKeyID: keyID, Key: req.ShareKey, Passphrase: req.SharePassphrase, PassphraseSig: req.SharePassphraseSignature,
			Created: store.Now(), PassphraseKeyPacket: req.PassphraseKeyPacket, NameKeyPacket: req.NameKeyPacket}); err != nil {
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
	mainShare, err := store.VolumeMainShare(c.Context(), c.db(), a.volumeID)
	if err != nil {
		return nil, err
	}
	shares, err := store.ActiveLinkShares(c.Context(), c.db(), a.volumeID, shareStandard)
	if err != nil {
		return nil, err
	}
	links := []J{}
	for _, sh := range shares {
		links = append(links, J{"ShareID": sh.ID, "LinkID": sh.LinkID, "ContextShareID": mainShare})
	}
	return J{"Links": links, "AnchorID": nil, "More": false}, nil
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
		n, err := store.ShareAccessCount(context.TODO(), tx, sh.ID)
		if err != nil {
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
		if err := store.SetEditorsCanShare(context.TODO(), tx, sh.ID, req.Value); err != nil {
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
		if inviteeID == sh.OwnerID || inviteeID == c.userID {
			return errf(422, codeInvalidRequirements, "This person already has access")
		}
		cx := context.TODO()
		n, err := store.ShareAccessOf(cx, tx, sh.ID, inviteeID)
		if err != nil {
			return err
		}
		if n > 0 {
			return errf(422, codeAlreadyExists, "This person was already invited")
		}
		if err := store.AddShareInvitation(cx, tx, store.NewShareInvitation{ID: id, ShareID: sh.ID, InviterEmail: in.InviterEmail, InviteeEmail: in.InviteeEmail,
			InviteeUserID: inviteeID, InviteeAddressID: inviteeAddr, Permissions: in.Permissions, KeyPacket: in.KeyPacket, KeyPacketSig: in.KeyPacketSignature,
			Created: now}); err != nil {
			return err
		}
		// Converting an invitation sent before the person had an account.
		if in.ExternalInvitationID != nil && *in.ExternalInvitationID != "" {
			if err := store.DeleteShareExternalInvitation(cx, tx, *in.ExternalInvitationID, sh.ID); err != nil {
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
	invs, err := store.ShareInvitations(c.Context(), c.db(), sh.ID)
	if err != nil {
		return nil, err
	}
	out := []J{}
	for _, i := range invs {
		out = append(out, invitationJSON(i.ID, i.InviterEmail, i.InviteeEmail, i.Permissions, i.KeyPacket, i.KeyPacketSig, i.Created))
	}
	return J{"Invitations": out}, nil
}

// notFound answers store.ErrNotFound as errNotFound.
func notFound(err error) error {
	if errors.Is(err, store.ErrNotFound) {
		return errNotFound
	}
	return err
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
	current, err := store.ShareInvitationPerms(c.Context(), c.db(), c.r.PathValue("invitationID"), sh.ID)
	if errors.Is(err, store.ErrNotFound) {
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
	return J{}, notFound(store.SetShareInvitationPerms(c.Context(), c.db(), c.r.PathValue("invitationID"), sh.ID, req.Permissions))
}

func (s *Server) deleteInvitation(c *ctx) (J, error) {
	sh, err := s.manageShare(c.db(), c.userID, c.r.PathValue("shareID"))
	if err != nil {
		return nil, err
	}
	id := c.r.PathValue("invitationID")
	return J{}, s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		invitee, err := store.ShareInvitee(context.TODO(), tx, id, sh.ID)
		if errors.Is(err, store.ErrNotFound) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		if err := store.DeleteShareInvitation(context.TODO(), tx, id, sh.ID); err != nil {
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
	members, err := store.ShareMemberList(c.Context(), c.db(), sh.ID)
	if err != nil {
		return nil, err
	}
	out := []J{}
	for _, m := range members {
		out = append(out, J{"MemberID": m.ID, "InviterEmail": m.InviterEmail, "Email": m.Email, "Permissions": m.Permissions, "KeyPacket": m.KeyPacket,
			"KeyPacketSignature": m.KeyPacketSig, "SessionKeySignature": m.SessionKeySig, "CreateTime": m.Created, "ShareTargetType": targetType(sh.LinkType)})
	}
	return J{"Members": out}, nil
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
		if err := notFound(store.SetMemberPermissions(context.TODO(), tx, sh.ID, c.r.PathValue("memberID"), req.Permissions)); err != nil {
			return err
		}
		return notifyShareMembers(tx, `m.id=? AND s.id=?`, c.r.PathValue("memberID"), sh.ID)
	})
}

// removeMember removes a member. Members may also remove themselves, which is
// how a user leaves a share.
func (s *Server) removeMember(c *ctx) (J, error) {
	shareID, memberID := c.r.PathValue("shareID"), c.r.PathValue("memberID")
	memberUser, _, err := store.MemberOfShare(c.Context(), c.db(), memberID, shareID)
	if errors.Is(err, store.ErrNotFound) {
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
		email, err := store.ShareMemberEmail(context.TODO(), tx, memberID, shareID)
		if err != nil {
			return err
		}
		if err := notFound(store.RemoveShareMember(context.TODO(), tx, memberID, shareID)); err != nil {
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
	pending, err := store.InvitationsFor(c.Context(), c.db(), c.userID)
	if err != nil {
		return nil, err
	}
	all := []J{}
	for _, inv := range pending {
		if types != nil && !types[targetType(inv.LinkType)] {
			continue
		}
		all = append(all, J{"VolumeID": inv.VolumeID, "ShareID": inv.ShareID, "InvitationID": inv.ID, "ShareTargetType": targetType(inv.LinkType)})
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
	d, err := store.GetInvitationDetail(context.TODO(), q, invitationID, userID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	id, shareID, inviter, invitee, kp, kpSig := d.ID, d.ShareID, d.InviterEmail, d.InviteeEmail, d.KeyPacket, d.KeyPacketSig
	volumeID, pass, key, creator, linkID, name := d.VolumeID, d.Passphrase, d.ShareKey, d.Creator, d.LinkID, d.Name
	perms, linkType, created, mime, nameKP := d.Permissions, d.LinkType, d.Created, d.MIME, d.NameKeyPacket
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
		cx := context.TODO()
		inv, err := store.GetInvitationToAccept(cx, tx, id, c.userID)
		if errors.Is(err, store.ErrNotFound) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		perms := inv.Permissions
		if g, err := guestHost(tx, c.userID); err != nil {
			return err
		} else if g != "" {
			perms = permRead // guests only view, whatever the invitation says
		}
		if err := store.AddShareMember(cx, tx, store.NewShareMember{ID: store.NewID(), ShareID: inv.ShareID, UserID: c.userID, AddressID: inv.InviteeAddressID,
			Email: inv.InviteeEmail, InviterEmail: inv.InviterEmail, Permissions: perms, KeyPacket: inv.KeyPacket, KeyPacketSig: inv.KeyPacketSig,
			SessionKeySig: req.SessionKeySignature, Created: store.Now()}); err != nil {
			return err
		}
		if err := store.DeleteInvitationByID(cx, tx, id); err != nil {
			return err
		}
		if err := shareActivity(tx, inv.ShareID, activity{Action: actShareJoin, Actor: c.userID, Detail: inv.InviteeEmail}); err != nil {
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
		if err := notFound(store.DeleteInvitationOf(context.TODO(), tx, id, c.userID)); err != nil {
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
	items, err := store.SharedWith(c.Context(), c.db(), c.userID)
	if err != nil {
		return nil, err
	}
	out := []J{}
	for _, x := range items {
		// A shared item in a folder the owner trashed opens for nobody
		// (access.perms), so it is not listed either.
		if trashed, err := underTrashedFolder(c.db(), x.VolumeID, x.LinkID); err != nil {
			return nil, err
		} else if trashed {
			continue
		}
		out = append(out, J{"VolumeID": x.VolumeID, "ShareID": x.ShareID, "LinkID": x.LinkID, "ShareTargetType": targetType(x.LinkType)})
	}
	return J{"Links": out, "AnchorID": nil, "More": false}, nil
}

// userLinkAccess tells a user how they can reach a link: the share they
// reach it through, or the invitations waiting for them on it.
func (s *Server) userLinkAccess(c *ctx) (J, error) {
	q := c.r.URL.Query()
	volumeID, linkID := q.Get("VolumeID"), q.Get("LinkID")
	cx := c.Context()
	if volumeID == "" {
		// An unknown share leaves the volume empty, which reaches nothing.
		v, err := store.ShareVolume(cx, c.db(), q.Get("ShareID"))
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		volumeID = v
	}
	invitations := []J{}
	pending, err := store.InvitationsOnLink(cx, c.db(), c.userID, volumeID, linkID)
	if err != nil {
		return nil, err
	}
	for _, inv := range pending {
		invitations = append(invitations, J{"VolumeID": volumeID, "ShareID": inv.ShareID, "InvitationID": inv.ID, "ShareTargetType": targetType(inv.LinkType)})
	}

	var context any
	a, err := s.volumeAccessIn(c.db(), c.userID, volumeID)
	if err == nil {
		if a.owner {
			if _, err := getLink(c.Context(), c.db(), volumeID, linkID); err == nil {
				shareID, rootID, err := store.VolumeRootShare(cx, c.db(), volumeID)
				if err != nil {
					return nil, err
				}
				context = J{"VolumeID": volumeID, "ShareID": shareID, "LinkID": rootID}
			}
		} else {
			// Walk up to the nearest share the caller is a member of.
			for cur, depth := linkID, 0; cur != "" && depth < 1000; depth++ {
				if a.roots[cur] != 0 {
					shareID, err := store.MemberShareOnLink(cx, c.db(), cur, c.userID)
					if err != nil {
						return nil, err
					}
					context = J{"VolumeID": volumeID, "ShareID": shareID, "LinkID": cur}
					break
				}
				parent, _, err := store.LinkParent(cx, c.db(), volumeID, cur)
				if errors.Is(err, store.ErrNotFound) {
					break
				}
				if err != nil {
					return nil, err
				}
				cur = parent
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
