package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// A device ("computer") is a second root folder in the user's main volume,
// reached through its own share of type 3. The desktop apps sync local
// folders into it. Its display name is the encrypted name of the root folder;
// old clients kept a name on the share instead, which is still stored so that
// new clients can detect and clear it.

const (
	shareDevice = 3

	deviceWindows = 1
	deviceLinux   = 3
)

func (s *Server) deviceRoutes() {
	s.handle("GET /drive/devices", true, s.listDevices)
	s.handle("GET /drive/v2/devices", true, s.listDevicesV2)
	s.handle("POST /drive/devices", true, s.createDevice)
	s.handle("PUT /drive/devices/{deviceID}", true, s.updateDevice)
	s.handle("DELETE /drive/devices/{deviceID}", true, s.deleteDevice)
}

type device struct {
	ID, VolumeID, ShareID, LinkID string
	Type, SyncState               int
	Name                          string
	LastSync                      sql.NullInt64
	Created, Modified             int64
}

// devicesOf lists the caller's devices, newest first.
func (s *Server) devicesOf(q querier, userID string) ([]device, error) {
	rows, err := q.Query(`SELECT d.id, d.volume_id, d.share_id, d.link_id, d.type, d.sync_state, d.name, d.last_sync, d.created, d.modified
		FROM devices d JOIN volumes v ON v.id=d.volume_id WHERE d.user_id=? AND v.state=1 AND v.locked=0 ORDER BY d.created DESC, d.seq DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []device
	for rows.Next() {
		var d device
		if err := rows.Scan(&d.ID, &d.VolumeID, &d.ShareID, &d.LinkID, &d.Type, &d.SyncState, &d.Name, &d.LastSync, &d.Created, &d.Modified); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Server) listDevices(c *ctx) (J, error) {
	devs, err := s.devicesOf(c.db(), c.userID)
	if err != nil {
		return nil, err
	}
	out := []J{}
	for _, d := range devs {
		out = append(out, J{
			"Device": J{
				"DeviceID": d.ID, "VolumeID": d.VolumeID, "SyncState": d.SyncState, "Type": d.Type,
				"LastSyncTime": nullInt(d.LastSync), "CreateTime": d.Created, "ModifyTime": d.Modified, "CreationTime": d.Created,
			},
			"Share": J{"ShareID": d.ShareID, "LinkID": d.LinkID, "Name": d.Name},
		})
	}
	return J{"Devices": out}, nil
}

func (s *Server) listDevicesV2(c *ctx) (J, error) {
	devs, err := s.devicesOf(c.db(), c.userID)
	if err != nil {
		return nil, err
	}
	out := []J{}
	for _, d := range devs {
		out = append(out, J{
			"Device":  J{"DeviceID": d.ID, "CreateTime": d.Created, "ModifyTime": d.Modified, "Type": d.Type},
			"ShareID": d.ShareID, "LinkID": d.LinkID,
		})
	}
	return J{"Devices": out}, nil
}

func (s *Server) createDevice(c *ctx) (J, error) {
	var req struct {
		Device struct {
			Type, SyncState *int
			VolumeID        *string
		}
		Share struct {
			AddressID, Key, Passphrase, PassphraseSignature string
			AddressKeyID, Name                              *string
		}
		Link struct {
			Name, NodeKey, NodePassphrase, NodePassphraseSignature, NodeHashKey string
		}
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.Device.Type == nil || *req.Device.Type < deviceWindows || *req.Device.Type > deviceLinux {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Unknown device type")
	}
	if req.Device.SyncState == nil || (*req.Device.SyncState != 0 && *req.Device.SyncState != 1) {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Unknown sync state")
	}
	if req.Share.Key == "" || req.Share.Passphrase == "" || req.Share.PassphraseSignature == "" || req.Link.Name == "" ||
		req.Link.NodeKey == "" || req.Link.NodePassphrase == "" || req.Link.NodePassphraseSignature == "" || req.Link.NodeHashKey == "" {
		return nil, errBadInput
	}
	if err := s.requireDriveKeys(c, req.Share.Key, req.Link.NodeKey); err != nil {
		return nil, err
	}
	var email, keyID string
	err := c.db().QueryRow(`SELECT a.email, k.id FROM addresses a JOIN address_keys k ON k.address_id=a.id AND k.is_primary=1
		WHERE a.id=? AND a.user_id=? ORDER BY k.key_version DESC LIMIT 1`, req.Share.AddressID, c.userID).Scan(&email, &keyID)
	email = publicEmail(email)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Unknown address")
	}
	if err != nil {
		return nil, err
	}
	if req.Share.AddressKeyID != nil && *req.Share.AddressKeyID != "" && *req.Share.AddressKeyID != keyID {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "The address key is not the primary key of the address")
	}
	// Devices live in the main volume. The deprecated VolumeID field may name it but nothing else.
	volumeID, err := s.mainVolume(c.db(), c.userID)
	if err != nil {
		return nil, err
	}
	if req.Device.VolumeID != nil && *req.Device.VolumeID != "" && *req.Device.VolumeID != volumeID {
		return nil, errNotFound
	}
	name := ""
	if req.Share.Name != nil {
		name = *req.Share.Name
	}
	deviceID, shareID, linkID, now := store.NewID(), store.NewID(), store.NewID(), store.Now()
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if err := s.checkLinkCap(tx, volumeID, 1); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO shares(id,volume_id,type,link_id,creator,address_id,address_key_id,key,passphrase,passphrase_sig,created)
			VALUES(?,?,?,?,?,?,?,?,?,?,?)`, shareID, volumeID, shareDevice, linkID, email, req.Share.AddressID, keyID,
			req.Share.Key, req.Share.Passphrase, req.Share.PassphraseSignature, now); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO links(id,volume_id,parent_id,type,state,name,node_key,node_passphrase,node_passphrase_sig,
			signature_email,name_signature_email,node_hash_key,created,modified) VALUES(?,?,NULL,?,?,?,?,?,?,?,?,?,?,?)`,
			linkID, volumeID, linkFolder, stateActive, req.Link.Name, req.Link.NodeKey, req.Link.NodePassphrase,
			req.Link.NodePassphraseSignature, email, email, req.Link.NodeHashKey, now, now); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO devices(id,user_id,volume_id,share_id,link_id,type,sync_state,name,created,modified)
			VALUES(?,?,?,?,?,?,?,?,?,?)`, deviceID, c.userID, volumeID, shareID, linkID, *req.Device.Type, *req.Device.SyncState, name, now, now)
		return err
	})
	if err != nil {
		return nil, err
	}
	return J{"Device": J{"DeviceID": deviceID, "ShareID": shareID, "LinkID": linkID}}, nil
}

// updateDevice changes the sync state and last sync time (desktop clients) or
// the deprecated share name (web clients send an empty one to clear it).
func (s *Server) updateDevice(c *ctx) (J, error) {
	var req struct {
		Device *struct {
			SyncState    *int
			LastSyncTime *int64
		}
		Share *struct{ Name *string }
	}
	// Every field is optional, and so is the body.
	dec := json.NewDecoder(http.MaxBytesReader(c.w, c.r.Body, 1<<20))
	if err := dec.Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		return nil, errBadInput
	}
	if err := checkLengths(&req); err != nil {
		return nil, err
	}
	if d := req.Device; d != nil {
		if d.SyncState != nil && *d.SyncState != 0 && *d.SyncState != 1 {
			return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Unknown sync state")
		}
		if d.LastSyncTime != nil && *d.LastSyncTime < 0 {
			return nil, errBadInput
		}
	}
	return J{}, s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		id := c.r.PathValue("deviceID")
		var seq int64
		err := tx.QueryRow(`SELECT seq FROM devices WHERE id=? AND user_id=?`, id, c.userID).Scan(&seq)
		if errors.Is(err, sql.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		if d := req.Device; d != nil {
			if d.SyncState != nil {
				if _, err := tx.Exec(`UPDATE devices SET sync_state=? WHERE seq=?`, *d.SyncState, seq); err != nil {
					return err
				}
			}
			if d.LastSyncTime != nil {
				if _, err := tx.Exec(`UPDATE devices SET last_sync=? WHERE seq=?`, *d.LastSyncTime, seq); err != nil {
					return err
				}
			}
		}
		if req.Share != nil && req.Share.Name != nil {
			if _, err := tx.Exec(`UPDATE devices SET name=? WHERE seq=?`, *req.Share.Name, seq); err != nil {
				return err
			}
		}
		_, err = tx.Exec(`UPDATE devices SET modified=? WHERE seq=?`, store.Now(), seq)
		return err
	})
}

// deleteDevice removes the device, its share and everything synced into it.
func (s *Server) deleteDevice(c *ctx) (J, error) {
	err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		var volumeID, shareID, linkID string
		err := tx.QueryRow(`SELECT volume_id, share_id, link_id FROM devices WHERE id=? AND user_id=?`, c.r.PathValue("deviceID"), c.userID).
			Scan(&volumeID, &shareID, &linkID)
		if errors.Is(err, sql.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		root, err := getLink(tx, volumeID, linkID)
		if err != nil {
			return err
		}
		if err := deleteTree(tx, volumeID, root); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM shares WHERE id=?`, shareID); err != nil {
			return err
		}
		_, err = tx.Exec(`DELETE FROM devices WHERE id=? AND user_id=?`, c.r.PathValue("deviceID"), c.userID)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.removeOrphanBlocks()
	return J{}, nil
}
