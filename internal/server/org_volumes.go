package server

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Shared drives of an organization.
//
// A shared drive is a volume that belongs to the organization instead of a
// person (volumes.org_id). An administrator makes it with a name and a
// storage allowance out of the organization's pool. Its main share is
// encrypted to that administrator's address key, so volumes.user_id is the
// administrator who holds the key; everyone else reaches the drive as a
// member of the main share, invited the same way as to any shared folder.
//
// What sets it apart from a personal volume:
//   - it is never anyone's "My files": the personal volume routes skip it;
//   - its bytes count against its own allowance, not a personal quota;
//   - when the administrator who holds it leaves the organization, it is
//     handed to another administrator who is a member of it.

const volumeTypeOrganization = 3

const maxVolumeNameLength = 255

func (s *Server) orgVolumeRoutes() {
	s.handle("GET /drive/organization/volumes", true, s.listOrgVolumes)
	s.handle("GET /drive/organization/volumes/admin", true, s.listOrgVolumesForAdmin)
	s.handle("POST /drive/organization/volumes", true, s.createOrgVolume)
	s.handle("PUT /drive/organization/volumes/{volumeID}", true, s.renameOrgVolume)
	s.handle("DELETE /drive/organization/volumes/{volumeID}", true, s.deleteOrgVolume)
}

// volumeStateDeleted marks a shared drive that was deleted. The row stays
// so that the activity and events that mention it still resolve; nothing in
// it does.
const volumeStateDeleted = 2

// manageOrgVolume finds a shared drive of the caller's organization that the
// caller may rename or delete: an administrator of the organization who
// holds the drive or manages it as a member with full rights. Anyone else
// is told the drive does not exist, as the drive routes do.
// The organization comes from requireOrgAdmin, called before the transaction.
func (c *ctx) manageOrgVolume(tx *sql.Tx, org orgMembership) (volumeID, shareID, rootID string, err error) {
	volumeID = c.r.PathValue("volumeID")
	v, err := store.GetOrgVolume(c.Context(), tx, volumeID, org.id)
	if errors.Is(err, store.ErrNotFound) {
		return "", "", "", errVolumeNotFound
	}
	if err != nil {
		return "", "", "", err
	}
	shareID, rootID = v.ShareID, v.RootID
	if v.Holder == c.userID {
		return volumeID, shareID, rootID, nil
	}
	perms, err := store.MemberPermissions(c.Context(), tx, shareID, c.userID)
	if errors.Is(err, store.ErrNotFound) {
		return "", "", "", errVolumeNotFound
	}
	if err != nil {
		return "", "", "", err
	}
	if perms&permAdmin != permAdmin {
		return "", "", "", errf(http.StatusForbidden, codeNotAllowed, "Only the managers of a shared drive can do this")
	}
	return volumeID, shareID, rootID, nil
}

var errVolumeNotFound = errf(http.StatusUnprocessableEntity, codeNotExists, "Volume does not exist")

// renameOrgVolume renames a shared drive. VolumeName is the name the server
// lists; Name, when given, is the drive's root folder name encrypted to the
// share key, which is what clients show inside the drive.
func (s *Server) renameOrgVolume(c *ctx) (J, error) {
	var req struct {
		VolumeName               string
		Name, NameSignatureEmail *string
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	req.VolumeName = strings.TrimSpace(req.VolumeName)
	if req.VolumeName == "" || len(req.VolumeName) > maxVolumeNameLength || (req.Name != nil && *req.Name == "") {
		return nil, errBadInput
	}
	org, err := c.requireOrgAdmin()
	if err != nil {
		return nil, err
	}
	var volumeID string
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		var rootID string
		var err error
		volumeID, _, rootID, err = c.manageOrgVolume(tx, org)
		if err != nil {
			return err
		}
		taken, err := store.OrgVolumeNameTaken(c.Context(), tx, org.id, req.VolumeName, volumeID)
		if err != nil {
			return err
		}
		if taken {
			return errf(http.StatusUnprocessableEntity, codeAlreadyExists, "A shared drive with this name already exists")
		}
		now := store.Now()
		if err := store.RenameOrgVolume(c.Context(), tx, volumeID, req.VolumeName, now); err != nil {
			return err
		}
		if req.Name == nil {
			return nil
		}
		l, err := getLink(c.Context(), tx, volumeID, rootID)
		if err != nil {
			return err
		}
		if err := store.RenameRoot(c.Context(), tx, rootID, *req.Name, optNull(req.NameSignatureEmail), now); err != nil {
			return err
		}
		if err := addEvent(c.Context(), tx, volumeID, evUpdateMeta, l); err != nil {
			return err
		}
		return linkActivity(tx, volumeID, c.userID, actRename, l)
	})
	if err != nil {
		return nil, err
	}
	v, err := s.volumeJSON(c.db(), volumeID)
	return J{"Volume": v}, err
}

// deleteOrgVolume deletes a shared drive and everything in it, for every
// member at once. Its storage allowance goes back to the organization.
func (s *Server) deleteOrgVolume(c *ctx) (J, error) {
	org, err := c.requireOrgAdmin()
	if err != nil {
		return nil, err
	}
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		volumeID, shareID, rootID, err := c.manageOrgVolume(tx, org)
		if err != nil {
			return err
		}
		// The members' lists of drives and shared items change.
		users, err := store.VolumeUsers(c.Context(), tx, volumeID)
		if err != nil {
			return err
		}
		root, err := getLink(c.Context(), tx, volumeID, rootID)
		if err != nil {
			return err
		}
		// deleteTree leaves the main share alone, as it does for "My files".
		if err := deleteTree(tx, volumeID, root); err != nil {
			return err
		}
		if err := store.DeleteOrgVolume(c.Context(), tx, volumeID, shareID, volumeStateDeleted, store.Now()); err != nil {
			return err
		}
		for _, u := range users {
			if err := addUserEvent(tx, u, userEventOrg); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.removeOrphanBlocks()
	return J{}, nil
}

func (s *Server) createOrgVolume(c *ctx) (J, error) {
	org, err := c.requireOrgAdmin()
	if err != nil {
		return nil, err
	}
	var req struct {
		AddressID, ShareKey, SharePassphrase, SharePassphraseSignature     string
		FolderName, FolderKey, FolderPassphrase, FolderPassphraseSignature string
		FolderHashKey, VolumeName                                          string
		AddressKeyID, OrganizationID                                       *string
		MaxSpace                                                           int64
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	req.VolumeName = strings.TrimSpace(req.VolumeName)
	if req.ShareKey == "" || req.SharePassphrase == "" || req.SharePassphraseSignature == "" || req.FolderName == "" ||
		req.FolderKey == "" || req.FolderPassphrase == "" || req.FolderPassphraseSignature == "" || req.FolderHashKey == "" ||
		req.VolumeName == "" || len(req.VolumeName) > maxVolumeNameLength || req.MaxSpace <= 0 {
		return nil, errBadInput
	}
	if err := s.requireDriveKeys(c, req.ShareKey, req.FolderKey); err != nil {
		return nil, err
	}
	// The organization is the caller's own; another one's ID is answered as
	// if it did not exist.
	if req.OrganizationID != nil && *req.OrganizationID != "" && *req.OrganizationID != org.id {
		return nil, errNotFound
	}
	email, keyID, err := store.PrimaryAddressKey(c.Context(), c.db(), req.AddressID, c.userID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Unknown address")
	}
	if err != nil {
		return nil, err
	}
	if req.AddressKeyID != nil && *req.AddressKeyID != "" && *req.AddressKeyID != keyID {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "The address key is not the primary key of the address")
	}
	volumeID, shareID, linkID, now := store.NewID(), store.NewID(), store.NewID(), store.Now()
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		// The allowance comes out of the same pool as the members' storage.
		if err := s.checkOrgCapacity(tx, org.id, req.MaxSpace, noMember); err != nil {
			return err
		}
		taken, err := store.OrgVolumeNameTaken(c.Context(), tx, org.id, req.VolumeName, "")
		if err != nil {
			return err
		}
		if taken {
			return errf(http.StatusUnprocessableEntity, codeAlreadyExists, "A shared drive with this name already exists")
		}
		return store.AddOrgVolume(c.Context(), tx, store.NewOrgVolume{VolumeID: volumeID, ShareID: shareID, LinkID: linkID,
			UserID: c.userID, OrgID: org.id, Name: req.VolumeName, MaxSpace: req.MaxSpace, Email: email, AddressID: req.AddressID,
			AddressKeyID: keyID, ShareKey: req.ShareKey, SharePass: req.SharePassphrase, SharePassSig: req.SharePassphraseSignature,
			FolderName: req.FolderName, FolderKey: req.FolderKey, FolderPass: req.FolderPassphrase, FolderSig: req.FolderPassphraseSignature,
			FolderHashKey: req.FolderHashKey, Now: now})
	})
	if err != nil {
		return nil, err
	}
	v, err := s.volumeJSON(c.db(), volumeID)
	return J{"Volume": v}, err
}

// listOrgVolumes lists the shared drives the caller can open: the ones they
// hold, and the ones whose main share they are a member of.
func (s *Server) listOrgVolumes(c *ctx) (J, error) {
	out := []J{}
	if !s.planEnabled() {
		return J{"Volumes": out}, nil
	}
	org, err := s.findOrg(c.db(), c.userID)
	if errors.Is(err, store.ErrNotFound) {
		return J{"Volumes": out}, nil
	}
	if err != nil {
		return nil, err
	}
	vols, err := store.UserOrgVolumes(c.Context(), c.db(), org.id, c.userID)
	if err != nil {
		return nil, err
	}
	for _, v := range vols {
		shareID, volumeID, name, rootLink, holder, created, perms := v.ShareID, v.VolumeID, v.Name, v.RootID, v.Holder, v.Created, v.Permissions
		// LinkID is the drive's root folder, which is what a client opens;
		// Holder tells it whether to offer renaming, deleting and the drive's
		// deleted files, Manager whether to offer sharing the drive itself:
		// the holder, and a member who manages its access, such as one who
		// took it over from a holder who left (org_share_succession.go).
		out = append(out, J{"ShareID": shareID, "VolumeID": volumeID, "LinkID": rootLink, "Name": name, "CreateTime": created,
			"Holder": holder == c.userID, "Manager": holder == c.userID || perms&permAdmin == permAdmin})
	}
	return J{"Volumes": out}, nil
}

// listOrgVolumesForAdmin lists every shared drive of the organization, by
// name only: an administrator who is not a member cannot open one.
func (s *Server) listOrgVolumesForAdmin(c *ctx) (J, error) {
	out := []J{}
	if !s.planEnabled() {
		return J{"Volumes": out}, nil
	}
	org, err := c.requireOrgAdmin()
	if err != nil {
		return nil, err
	}
	vols, err := store.OrgVolumeNames(c.Context(), c.db(), org.id)
	if err != nil {
		return nil, err
	}
	for _, v := range vols {
		out = append(out, J{"VolumeID": v.ID, "Name": v.Name})
	}
	return J{"Volumes": out}, nil
}

// errHoldsSharedDrive refuses to take the last key holder of a shared drive
// out of the organization: nobody could open the drive afterwards.
var errHoldsSharedDrive = errf(http.StatusUnprocessableEntity, codeNotAllowed,
	"This user holds a shared drive that no other administrator is a member of. Add an administrator to the drive first.")

// handOverOrgVolumes takes a leaving user out of the organization's shared
// drives, and out of every share of the organization they were a member of.
// The drives they hold go to another administrator of the organization who
// is a member of the drive, the one who has been a member longest
// (handOverHeldVolumes).
//
// The public links they made on what stays with the organization (its
// shared drives and colleagues' own volumes) are removed too; see
// removeLeaverPublicLinks. actor is who caused it: the leaver when they
// leave, the administrator who removes them otherwise. It is the actor of
// the share activity recorded for each membership and link removed.
//
// It runs while userID still counts as being in the organization, before
// their membership row and addresses change.
func handOverOrgVolumes(tx *sql.Tx, orgID, userID, actor string) error {
	if err := removeLeaverPublicLinks(context.TODO(), tx, orgID, userID, actor); err != nil {
		return err
	}
	if err := handOverHeldVolumes(context.TODO(), tx, orgID, userID); err != nil {
		return err
	}
	if err := removeLeaverMemberships(context.TODO(), tx, orgID, userID, actor); err != nil {
		return err
	}
	return removeLeaverCalendars(context.TODO(), tx, orgID, userID)
}

// removeLeaverCalendars is removeLeaverMemberships for calendars: a leaving
// user is no longer a member of the calendars colleagues shared with them,
// and their pending invitations to those (and event invitations from
// colleagues held for them) are withdrawn. Their apps are told
// each calendar is gone. Their own calendars go with them.
func removeLeaverCalendars(cx context.Context, tx *sql.Tx, orgID, userID string) error {
	gone, err := store.ColleagueCalendarMemberships(cx, tx, orgID, userID, calPermSuperOwner)
	if err != nil {
		return err
	}
	for _, m := range gone {
		if err := deleteSharedCalendarMember(cx, tx, m); err != nil {
			return err
		}
		if err := calendarMemberGone(cx, tx, m); err != nil {
			return err
		}
	}
	// With the pending invitations, the event invitations from colleagues
	// still waiting for their first calendar (calendar_held_invites.go).
	return store.WithdrawColleagueCalendarInvites(cx, tx, orgID, userID, calPermSuperOwner, calInvitePending)
}

// closeAccountCalendars takes the calendars out of an account the
// organization closes (deleteMember, an account it made): the calendars the
// account owns are deleted, as when an account is deleted (their keys are
// locked to the account's addresses, which go), with their members told;
// its memberships of other calendars end, and the invitations to it go.
// Its calendar members name its addresses, so this runs before they are
// deleted.
func closeAccountCalendars(cx context.Context, tx *sql.Tx, userID string) error {
	if err := deleteUserCalendars(cx, tx, userID); err != nil {
		return err
	}
	gone, err := store.UserCalendarMemberships(cx, tx, userID)
	if err != nil {
		return err
	}
	for _, m := range gone {
		if err := deleteCalendarMemberRows(cx, tx, m.ID); err != nil {
			return err
		}
	}
	return store.DeleteUserCalendarInvites(cx, tx, userID)
}

// handOverHeldVolumes gives the shared drives a user holds to another
// administrator of the organization who is a member of each, the one who
// has been a member longest. That member's key packet becomes the one on
// the main share, as the holder's was before. An administrator who is made
// a member hands them over too: holding a drive is an administrator's, and
// the organization's other administrators could not otherwise reach it.
// The former holder keeps their other drives, but not the ones handed
// over: the new holder can invite them again.
func handOverHeldVolumes(cx context.Context, tx *sql.Tx, orgID, userID string) error {
	vols, err := store.HeldOrgVolumes(cx, tx, orgID, userID)
	if err != nil {
		return err
	}
	for _, v := range vols {
		heir, err := store.VolumeHeir(cx, tx, orgID, memberRoleAdmin, v.ShareID, userID)
		if errors.Is(err, store.ErrNotFound) {
			return errHoldsSharedDrive
		}
		if err != nil {
			return err
		}
		pass, err := store.SharePassphrase(cx, tx, v.ShareID)
		if err != nil {
			return err
		}
		// A holder has no row in members: the main share itself is theirs.
		if err := store.HandOverVolume(cx, tx, v, heir, withKeyPacket(pass, heir.KeyPacket), store.Now()); err != nil {
			return err
		}
		for _, u := range []string{heir.UserID, userID} {
			if err := addUserEvent(tx, u, userEventOrg); err != nil {
				return err
			}
		}
	}
	return nil
}

// removeLeaverMemberships ends a leaving user's membership of every share
// that stays with the organization, and the invitations to them not yet
// answered, whatever the organization's sharing policy. Each membership
// removed is in the share's activity; the leaver's clients are told to
// refresh what is shared with them.
func removeLeaverMemberships(cx context.Context, tx *sql.Tx, orgID, userID, actor string) error {
	gone, err := store.LeaverMemberships(cx, tx, orgID, userID)
	if err != nil {
		return err
	}
	for _, r := range gone {
		if err := store.DeleteMember(cx, tx, r.ID); err != nil {
			return err
		}
		if err := shareActivity(tx, r.ShareID, activity{Action: actShareRemove, Actor: actor, Target: userID, Detail: r.Email}); err != nil {
			return err
		}
	}
	n, err := store.DeleteLeaverInvitations(cx, tx, orgID, userID)
	if err != nil {
		return err
	}
	if n > 0 || len(gone) > 0 {
		return addUserEvent(tx, userID, userEventShare)
	}
	return nil
}

// removeLeaverPublicLinks removes the public links a leaving user made on
// shares that stay with the organization. A link is the person's way of
// handing out what they could reach; once they are gone the organization
// should not keep serving files to whoever they gave it to, and nobody left
// in it chose to. So neither the sharing policy nor the item's owner keeps
// it: the owner can make a new one. A link carries only its creator's
// address (share_urls.creator_email), compared with the leaver's addresses
// regardless of case. Links on the leaver's own volumes go with them.
func removeLeaverPublicLinks(cx context.Context, tx *sql.Tx, orgID, userID, actor string) error {
	links, err := store.LeaverPublicLinks(cx, tx, orgID, userID)
	if err != nil {
		return err
	}
	return stopPublicLinks(cx, tx, orgID, userID, actor, links)
}

// removeClosedAccountLinks removes the public links on what a managed
// account the organization is closing still holds: the links on its own
// volumes, whoever made them, and those of the calendars it owns. An
// account that joined by invitation keeps its own drive and links; an
// account the organization made and closes stays on the server, closed,
// and nothing of it may go on being served to whoever the person gave a
// link to, outside the organization's policy and audit log (the tenant
// triggers move the volume to the account's own tenant once the membership
// row is gone). It runs in deleteMember's transaction, after
// handOverOrgVolumes and before the membership row goes.
func removeClosedAccountLinks(cx context.Context, tx *sql.Tx, orgID, userID, actor string) error {
	links, err := store.OwnVolumePublicLinks(cx, tx, userID)
	if err != nil {
		return err
	}
	if err := stopPublicLinks(cx, tx, orgID, userID, actor, links); err != nil {
		return err
	}
	gone, err := store.OwnedCalendarURLs(cx, tx, userID)
	if err != nil {
		return err
	}
	for _, r := range gone {
		if err := removeCalendarURL(cx, tx, r.CalendarID, r.ID); err != nil {
			return err
		}
		if err := appendAuditTx(tx, auditRecord{tenant: orgID, user: actor, action: "calendar.public_link_stop",
			target: "calendarID=" + r.CalendarID + ",urlID=" + r.ID + ",user=" + userID}); err != nil {
			return err
		}
	}
	return nil
}

// stopPublicLinks removes the Drive public links listed because userID is leaving orgID: each one is in its
// share's activity, done by actor, and in the organization's audit log
// (drive.public_link_stop).
func stopPublicLinks(cx context.Context, tx *sql.Tx, orgID, userID, actor string, gone []store.PublicLinkRef) error {
	for _, l := range gone {
		r := struct{ id, shareID, volumeID, linkID string }{l.ID, l.ShareID, l.VolumeID, l.LinkID}
		if err := removeShareURL(tx, r.shareID, r.id); err != nil {
			return err
		}
		// The owner's clients show the item as no longer shared by link.
		l, err := getLink(cx, tx, r.volumeID, r.linkID)
		if err != nil {
			return err
		}
		if err := addEvent(cx, tx, r.volumeID, evUpdateMeta, l); err != nil {
			return err
		}
		if err := shareActivity(tx, r.shareID, activity{Action: actPublicLinkStop, Actor: actor}); err != nil {
			return err
		}
		if err := appendAuditTx(tx, auditRecord{tenant: orgID, user: actor, action: "drive.public_link_stop",
			target: "shareID=" + r.shareID + ",urlID=" + r.id + ",user=" + userID}); err != nil {
			return err
		}
	}
	return nil
}
