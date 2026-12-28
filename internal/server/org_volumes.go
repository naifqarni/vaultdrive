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
	var holder string
	err = tx.QueryRow(`SELECT v.user_id, v.share_id, s.link_id FROM volumes v JOIN shares s ON s.id=v.share_id
		WHERE v.id=? AND v.org_id=? AND v.state=1`, volumeID, org.id).Scan(&holder, &shareID, &rootID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", "", errVolumeNotFound
	}
	if err != nil {
		return "", "", "", err
	}
	if holder == c.userID {
		return volumeID, shareID, rootID, nil
	}
	var perms int
	err = tx.QueryRow(`SELECT permissions FROM members WHERE share_id=? AND user_id=?`, shareID, c.userID).Scan(&perms)
	if errors.Is(err, sql.ErrNoRows) {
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
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM volumes WHERE org_id=(SELECT org_id FROM volumes WHERE id=?) AND state=1 AND name=? AND id<>?`,
			volumeID, req.VolumeName, volumeID).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return errf(http.StatusUnprocessableEntity, codeAlreadyExists, "A shared drive with this name already exists")
		}
		now := store.Now()
		if _, err := tx.Exec(`UPDATE volumes SET name=?, modified=? WHERE id=?`, req.VolumeName, now, volumeID); err != nil {
			return err
		}
		if req.Name == nil {
			return nil
		}
		l, err := getLink(c.Context(), tx, volumeID, rootID)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE links SET name=?, name_signature_email=COALESCE(?, name_signature_email), modified=? WHERE id=?`,
			*req.Name, optStr(req.NameSignatureEmail), now, rootID); err != nil {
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
		rows, err := tx.Query(`SELECT DISTINCT m.user_id FROM members m JOIN shares s ON s.id=m.share_id WHERE s.volume_id=?
			UNION SELECT user_id FROM volumes WHERE id=?`, volumeID, volumeID)
		if err != nil {
			return err
		}
		var users []string
		for rows.Next() {
			var u string
			if err := rows.Scan(&u); err != nil {
				rows.Close()
				return err
			}
			users = append(users, u)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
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
		for _, q := range []string{
			// A link's allowed emails, codes and grants before the link:
			// row-level security reaches them through it.
			`DELETE FROM share_url_emails WHERE share_url_id IN (SELECT id FROM share_urls WHERE share_id=?)`,
			`DELETE FROM share_url_codes WHERE share_url_id IN (SELECT id FROM share_urls WHERE share_id=?)`,
			`DELETE FROM share_url_grants WHERE share_url_id IN (SELECT id FROM share_urls WHERE share_id=?)`,
			`DELETE FROM share_urls WHERE share_id=?`,
			`DELETE FROM members WHERE share_id=?`,
			`DELETE FROM invitations WHERE share_id=?`,
			`DELETE FROM external_invitations WHERE share_id=?`,
		} {
			if _, err := tx.Exec(q, shareID); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`UPDATE volumes SET state=?, modified=? WHERE id=?`, volumeStateDeleted, store.Now(), volumeID); err != nil {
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
	var email, keyID string
	err = c.db().QueryRow(`SELECT a.email, k.id FROM addresses a JOIN address_keys k ON k.address_id=a.id AND k.is_primary=1
		WHERE a.id=? AND a.user_id=? ORDER BY k.key_version DESC LIMIT 1`, req.AddressID, c.userID).Scan(&email, &keyID)
	if errors.Is(err, sql.ErrNoRows) {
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
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM volumes WHERE org_id=? AND state=1 AND name=?`, org.id, req.VolumeName).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return errf(http.StatusUnprocessableEntity, codeAlreadyExists, "A shared drive with this name already exists")
		}
		if _, err := tx.Exec(`INSERT INTO volumes(id,user_id,state,share_id,created,modified,org_id,name,max_space) VALUES(?,?,1,?,?,?,?,?,?)`,
			volumeID, c.userID, shareID, now, now, org.id, req.VolumeName, req.MaxSpace); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO shares(id,volume_id,type,link_id,creator,address_id,address_key_id,key,passphrase,passphrase_sig,created)
			VALUES(?,?,1,?,?,?,?,?,?,?,?)`, shareID, volumeID, linkID, email, req.AddressID, keyID,
			req.ShareKey, req.SharePassphrase, req.SharePassphraseSignature, now); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO links(id,volume_id,parent_id,type,state,name,node_key,node_passphrase,node_passphrase_sig,
			signature_email,name_signature_email,node_hash_key,created,modified) VALUES(?,?,NULL,1,1,?,?,?,?,?,?,?,?,?)`,
			linkID, volumeID, req.FolderName, req.FolderKey, req.FolderPassphrase, req.FolderPassphraseSignature,
			email, email, req.FolderHashKey, now, now)
		return err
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
	if errors.Is(err, sql.ErrNoRows) {
		return J{"Volumes": out}, nil
	}
	if err != nil {
		return nil, err
	}
	rows, err := c.db().Query(`SELECT v.share_id, v.id, v.name, CASE WHEN v.user_id=? THEN v.created ELSE m.created END,
			sh.link_id, v.user_id, COALESCE(m.permissions, 0)
		FROM volumes v JOIN shares sh ON sh.id=v.share_id LEFT JOIN members m ON m.share_id=v.share_id AND m.user_id=?
		WHERE v.org_id=? AND v.state=1 AND (v.user_id=? OR m.id IS NOT NULL) ORDER BY v.created, v.id`,
		c.userID, c.userID, org.id, c.userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var shareID, volumeID, name, rootLink, holder string
		var created, perms int64
		if err := rows.Scan(&shareID, &volumeID, &name, &created, &rootLink, &holder, &perms); err != nil {
			return nil, err
		}
		// LinkID is the drive's root folder, which is what a client opens;
		// Holder tells it whether to offer renaming, deleting and the drive's
		// deleted files, Manager whether to offer sharing the drive itself:
		// the holder, and a member who manages its access, such as one who
		// took it over from a holder who left (org_share_succession.go).
		out = append(out, J{"ShareID": shareID, "VolumeID": volumeID, "LinkID": rootLink, "Name": name, "CreateTime": created,
			"Holder": holder == c.userID, "Manager": holder == c.userID || perms&permAdmin == permAdmin})
	}
	return J{"Volumes": out}, rows.Err()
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
	rows, err := c.db().Query(`SELECT id, name FROM volumes WHERE org_id=? AND state=1 ORDER BY created, id`, org.id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var volumeID, name string
		if err := rows.Scan(&volumeID, &name); err != nil {
			return nil, err
		}
		out = append(out, J{"VolumeID": volumeID, "Name": name})
	}
	return J{"Volumes": out}, rows.Err()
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
	if err := removeLeaverPublicLinks(tx, orgID, userID, actor); err != nil {
		return err
	}
	if err := handOverHeldVolumes(tx, orgID, userID); err != nil {
		return err
	}
	if err := removeLeaverMemberships(tx, orgID, userID, actor); err != nil {
		return err
	}
	return removeLeaverCalendars(tx, orgID, userID)
}

// removeLeaverCalendars is removeLeaverMemberships for calendars: a leaving
// user is no longer a member of the calendars colleagues shared with them,
// and their pending invitations to those (and event invitations from
// colleagues held for them) are withdrawn. Their apps are told
// each calendar is gone. Their own calendars go with them.
func removeLeaverCalendars(tx *sql.Tx, orgID, userID string) error {
	const ofColleagues = `calendar_id IN (SELECT om.calendar_id FROM calendar_members om JOIN users ou ON ou.id=om.user_id
		WHERE om.permissions & ?1 <> 0 AND ou.tenant_id=?2 AND ou.id<>?3)`
	rows, err := tx.Query(`SELECT `+calMemberCols+` FROM calendar_members WHERE user_id=?3 AND permissions & ?1 = 0 AND `+ofColleagues+`
		ORDER BY created, id`, calPermSuperOwner, orgID, userID)
	if err != nil {
		return err
	}
	var gone []*calMember
	for rows.Next() {
		m, err := scanCalMember(rows)
		if err != nil {
			rows.Close()
			return err
		}
		gone = append(gone, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, m := range gone {
		if err := deleteSharedCalendarMember(context.TODO(), tx, m); err != nil {
			return err
		}
		if err := calendarMemberGone(context.TODO(), tx, m); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM calendar_invitations WHERE invitee_user_id=?3 AND status=?4 AND `+ofColleagues,
		calPermSuperOwner, orgID, userID, calInvitePending); err != nil {
		return err
	}
	// Event invitations from colleagues still waiting for their first
	// calendar (calendar_held_invites.go).
	_, err = tx.Exec(`DELETE FROM calendar_held_invites WHERE invitee_user_id=?3 AND shared_event_id IN
		(SELECT shared_event_id FROM calendar_shared_events WHERE organizer_`+ofColleagues+`)`, calPermSuperOwner, orgID, userID)
	return err
}

// closeAccountCalendars takes the calendars out of an account the
// organization closes (deleteMember, an account it made): the calendars the
// account owns are deleted, as when an account is deleted (their keys are
// locked to the account's addresses, which go), with their members told;
// its memberships of other calendars end, and the invitations to it go.
// Its calendar members name its addresses, so this runs before they are
// deleted.
func closeAccountCalendars(tx *sql.Tx, userID string) error {
	if err := deleteUserCalendars(context.TODO(), tx, userID); err != nil {
		return err
	}
	rows, err := tx.Query(`SELECT `+calMemberCols+` FROM calendar_members WHERE user_id=? ORDER BY created, id`, userID)
	if err != nil {
		return err
	}
	var gone []*calMember
	for rows.Next() {
		m, err := scanCalMember(rows)
		if err != nil {
			rows.Close()
			return err
		}
		gone = append(gone, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, m := range gone {
		if err := deleteCalendarMemberRows(context.TODO(), tx, m.ID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM calendar_invitations WHERE invitee_user_id=?`, userID); err != nil {
		return err
	}
	_, err = tx.Exec(`DELETE FROM calendar_held_invites WHERE invitee_user_id=?`, userID)
	return err
}

// handOverHeldVolumes gives the shared drives a user holds to another
// administrator of the organization who is a member of each, the one who
// has been a member longest. That member's key packet becomes the one on
// the main share, as the holder's was before. An administrator who is made
// a member hands them over too: holding a drive is an administrator's, and
// the organization's other administrators could not otherwise reach it.
// The former holder keeps their other drives, but not the ones handed
// over: the new holder can invite them again.
func handOverHeldVolumes(tx *sql.Tx, orgID, userID string) error {
	rows, err := tx.Query(`SELECT id, share_id FROM volumes WHERE org_id=? AND user_id=? AND state=1 ORDER BY created, id`, orgID, userID)
	if err != nil {
		return err
	}
	type vol struct{ id, share string }
	var vols []vol
	for rows.Next() {
		var v vol
		if err := rows.Scan(&v.id, &v.share); err != nil {
			rows.Close()
			return err
		}
		vols = append(vols, v)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, v := range vols {
		var memberID, heir, addressID, keyPacket, keyID, pass string
		err := tx.QueryRow(`SELECT m.id, m.user_id, m.address_id, m.key_packet, k.id FROM members m
			JOIN org_members o ON o.user_id=m.user_id AND o.org_id=? AND o.role=?
			JOIN address_keys k ON k.address_id=m.address_id AND k.is_primary=1
			WHERE m.share_id=? AND m.user_id<>? ORDER BY m.created, m.id, k.key_version DESC LIMIT 1`, orgID, memberRoleAdmin, v.share, userID).
			Scan(&memberID, &heir, &addressID, &keyPacket, &keyID)
		if errors.Is(err, sql.ErrNoRows) {
			return errHoldsSharedDrive
		}
		if err != nil {
			return err
		}
		if err := tx.QueryRow(`SELECT passphrase FROM shares WHERE id=?`, v.share).Scan(&pass); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE shares SET address_id=?, address_key_id=?, passphrase=? WHERE id=?`,
			addressID, keyID, withKeyPacket(pass, keyPacket), v.share); err != nil {
			return err
		}
		// A holder has no row in members: the main share itself is theirs.
		if _, err := tx.Exec(`DELETE FROM members WHERE id=?`, memberID); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM members WHERE share_id IN (SELECT id FROM shares WHERE volume_id=?) AND user_id=?`, v.id, heir); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE volumes SET user_id=?, modified=? WHERE id=?`, heir, store.Now(), v.id); err != nil {
			return err
		}
		for _, u := range []string{heir, userID} {
			if err := addUserEvent(tx, u, userEventOrg); err != nil {
				return err
			}
		}
	}
	return nil
}

// staysWithOrg is the condition on a volume v whose shares stay with the
// organization ?1 when the user ?2 leaves it: its shared drives, and the
// volumes of its other members. The leaver's own volumes move out with
// them (the tenant triggers), so they are left alone.
const staysWithOrg = `(v.org_id=?1 OR (v.tenant_id=?1 AND v.user_id<>?2))`

// removeLeaverMemberships ends a leaving user's membership of every share
// that stays with the organization, and the invitations to them not yet
// answered, whatever the organization's sharing policy. Each membership
// removed is in the share's activity; the leaver's clients are told to
// refresh what is shared with them.
func removeLeaverMemberships(tx *sql.Tx, orgID, userID, actor string) error {
	const ofOrg = `share_id IN (SELECT s.id FROM shares s JOIN volumes v ON v.id=s.volume_id WHERE ` + staysWithOrg + `)`
	type row struct{ id, shareID, email string }
	rows, err := tx.Query(`SELECT id, share_id, email FROM members WHERE user_id=?2 AND `+ofOrg+` ORDER BY created, id`, orgID, userID)
	if err != nil {
		return err
	}
	var gone []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.shareID, &r.email); err != nil {
			rows.Close()
			return err
		}
		gone = append(gone, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, r := range gone {
		if _, err := tx.Exec(`DELETE FROM members WHERE id=?`, r.id); err != nil {
			return err
		}
		if err := shareActivity(tx, r.shareID, activity{Action: actShareRemove, Actor: actor, Target: userID, Detail: r.email}); err != nil {
			return err
		}
	}
	res, err := tx.Exec(`DELETE FROM invitations WHERE invitee_user_id=?2 AND `+ofOrg, orgID, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 || len(gone) > 0 {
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
func removeLeaverPublicLinks(tx *sql.Tx, orgID, userID, actor string) error {
	return stopPublicLinks(tx, orgID, userID, actor, `SELECT u.id, u.share_id, s.volume_id, s.link_id FROM share_urls u
		JOIN shares s ON s.id=u.share_id JOIN volumes v ON v.id=s.volume_id
		WHERE `+staysWithOrg+` AND LOWER(u.creator_email) IN (SELECT LOWER(email) FROM addresses WHERE user_id=?2)
		ORDER BY u.created, u.id`, orgID, userID)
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
func removeClosedAccountLinks(tx *sql.Tx, orgID, userID, actor string) error {
	if err := stopPublicLinks(tx, orgID, userID, actor, `SELECT u.id, u.share_id, s.volume_id, s.link_id FROM share_urls u
		JOIN shares s ON s.id=u.share_id JOIN volumes v ON v.id=s.volume_id
		WHERE v.user_id=?1 ORDER BY u.created, u.id`, userID); err != nil {
		return err
	}
	type row struct{ id, calendarID string }
	rows, err := tx.Query(`SELECT cu.id, cu.calendar_id FROM calendar_urls cu JOIN calendars c ON c.id=cu.calendar_id
		WHERE c.owner_user_id=? ORDER BY cu.create_time, cu.id`, userID)
	if err != nil {
		return err
	}
	var gone []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.calendarID); err != nil {
			rows.Close()
			return err
		}
		gone = append(gone, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, r := range gone {
		if err := removeCalendarURL(context.TODO(), tx, r.calendarID, r.id); err != nil {
			return err
		}
		if err := appendAuditTx(tx, auditRecord{tenant: orgID, user: actor, action: "calendar.public_link_stop",
			target: "calendarID=" + r.calendarID + ",urlID=" + r.id + ",user=" + userID}); err != nil {
			return err
		}
	}
	return nil
}

// stopPublicLinks removes the Drive public links the query lists (link ID,
// share, volume, item) because userID is leaving orgID: each one is in its
// share's activity, done by actor, and in the organization's audit log
// (drive.public_link_stop).
func stopPublicLinks(tx *sql.Tx, orgID, userID, actor, query string, args ...any) error {
	type row struct{ id, shareID, volumeID, linkID string }
	rows, err := tx.Query(query, args...)
	if err != nil {
		return err
	}
	var gone []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.shareID, &r.volumeID, &r.linkID); err != nil {
			rows.Close()
			return err
		}
		gone = append(gone, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, r := range gone {
		if err := removeShareURL(tx, r.shareID, r.id); err != nil {
			return err
		}
		// The owner's clients show the item as no longer shared by link.
		l, err := getLink(context.TODO(), tx, r.volumeID, r.linkID)
		if err != nil {
			return err
		}
		if err := addEvent(context.TODO(), tx, r.volumeID, evUpdateMeta, l); err != nil {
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
