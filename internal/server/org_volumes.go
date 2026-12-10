package server

import (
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
	// The organization is the caller's own; another one's ID is answered as
	// if it did not exist.
	if req.OrganizationID != nil && *req.OrganizationID != "" && *req.OrganizationID != org.id {
		return nil, errNotFound
	}
	var email, keyID string
	err = s.st.DB.QueryRow(`SELECT a.email, k.id FROM addresses a JOIN address_keys k ON k.address_id=a.id AND k.is_primary=1
		WHERE a.id=? AND a.user_id=?`, req.AddressID, c.userID).Scan(&email, &keyID)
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
	v, err := s.volumeJSON(volumeID)
	return J{"Volume": v}, err
}

// listOrgVolumes lists the shared drives the caller can open: the ones they
// hold, and the ones whose main share they are a member of.
func (s *Server) listOrgVolumes(c *ctx) (J, error) {
	out := []J{}
	if !s.planEnabled() {
		return J{"Volumes": out}, nil
	}
	org, err := s.findOrg(s.st.DB, c.userID)
	if errors.Is(err, sql.ErrNoRows) {
		return J{"Volumes": out}, nil
	}
	if err != nil {
		return nil, err
	}
	rows, err := s.st.DB.Query(`SELECT v.share_id, v.id, v.name, CASE WHEN v.user_id=? THEN v.created ELSE m.created END,
			sh.link_id, v.user_id
		FROM volumes v JOIN shares sh ON sh.id=v.share_id LEFT JOIN members m ON m.share_id=v.share_id AND m.user_id=?
		WHERE v.org_id=? AND v.state=1 AND (v.user_id=? OR m.id IS NOT NULL) ORDER BY v.created, v.id`,
		c.userID, c.userID, org.id, c.userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var shareID, volumeID, name, rootLink, holder string
		var created int64
		if err := rows.Scan(&shareID, &volumeID, &name, &created, &rootLink, &holder); err != nil {
			return nil, err
		}
		// LinkID is the drive's root folder, which is what a client opens;
		// Holder tells it whether to offer sharing the drive itself.
		out = append(out, J{"ShareID": shareID, "VolumeID": volumeID, "LinkID": rootLink, "Name": name, "CreateTime": created,
			"Holder": holder == c.userID})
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
	rows, err := s.st.DB.Query(`SELECT id, name FROM volumes WHERE org_id=? AND state=1 ORDER BY created, id`, org.id)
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
// drives. The drives they hold go to another administrator of the
// organization who is a member of the drive, the one who has been a member
// longest. That member's key packet becomes the one on the main share, as
// the holder's was before.
func handOverOrgVolumes(tx *sql.Tx, orgID, userID string) error {
	rows, err := tx.Query(`SELECT id, share_id FROM volumes WHERE org_id=? AND user_id=? ORDER BY created, id`, orgID, userID)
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
	// Leaving the organization also ends the user's membership of its
	// shared drives, and the invitations to them not yet answered.
	const driveShares = `(SELECT s.id FROM shares s JOIN volumes v ON v.id=s.volume_id WHERE v.org_id=?)`
	for _, v := range vols {
		var memberID, heir, addressID, keyPacket, keyID, pass string
		err := tx.QueryRow(`SELECT m.id, m.user_id, m.address_id, m.key_packet, k.id FROM members m
			JOIN org_members o ON o.user_id=m.user_id AND o.org_id=? AND o.role=?
			JOIN address_keys k ON k.address_id=m.address_id AND k.is_primary=1
			WHERE m.share_id=? AND m.user_id<>? ORDER BY m.created, m.id LIMIT 1`, orgID, memberRoleAdmin, v.share, userID).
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
	for _, q := range []string{
		`DELETE FROM members WHERE user_id=? AND share_id IN ` + driveShares,
		`DELETE FROM invitations WHERE invitee_user_id=? AND share_id IN ` + driveShares,
	} {
		if _, err := tx.Exec(q, userID, orgID); err != nil {
			return err
		}
	}
	return nil
}
