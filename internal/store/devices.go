package store

import (
	"context"
	"database/sql"
	"errors"
)

// Devices: the desktop clients' synced computers, each with its own share
// and root folder in the user's main volume.

// Device is one synced computer.
type Device struct {
	ID, UserID, VolumeID, ShareID, LinkID string
	Type, SyncState                       int
	Name                                  string
	LastSync                              sql.NullInt64
	Created, Modified                     int64
}

// Devices lists a user's devices in volumes that are active and unlocked,
// newest first.
func Devices(ctx context.Context, q Querier, userID string) ([]Device, error) {
	rows, err := q.QueryContext(ctx, `SELECT d.id, d.volume_id, d.share_id, d.link_id, d.type, d.sync_state, d.name, d.last_sync, d.created, d.modified
		FROM devices d JOIN volumes v ON v.id=d.volume_id WHERE d.user_id=? AND v.state=1 AND v.locked=0 ORDER BY d.created DESC, d.seq DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Device{}
	for rows.Next() {
		d := Device{UserID: userID}
		if err := rows.Scan(&d.ID, &d.VolumeID, &d.ShareID, &d.LinkID, &d.Type, &d.SyncState, &d.Name, &d.LastSync, &d.Created, &d.Modified); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// GetDevice returns one of a user's devices, or ErrNotFound.
func GetDevice(ctx context.Context, q Querier, userID, id string) (Device, error) {
	d := Device{ID: id, UserID: userID}
	err := q.QueryRowContext(ctx, `SELECT volume_id, share_id, link_id, type, sync_state, name, last_sync, created, modified
		FROM devices WHERE id=? AND user_id=?`, id, userID).
		Scan(&d.VolumeID, &d.ShareID, &d.LinkID, &d.Type, &d.SyncState, &d.Name, &d.LastSync, &d.Created, &d.Modified)
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNotFound
	}
	return d, err
}

// AddDevice stores a new device. Its share and root folder are made by the
// caller, in the same transaction.
func AddDevice(ctx context.Context, q Querier, d Device) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO devices(id,user_id,volume_id,share_id,link_id,type,sync_state,name,created,modified)
		VALUES(?,?,?,?,?,?,?,?,?,?)`, d.ID, d.UserID, d.VolumeID, d.ShareID, d.LinkID, d.Type, d.SyncState, d.Name, d.Created, d.Modified)
	return err
}

// DeviceChange is what UpdateDevice changes: the fields that are not nil.
type DeviceChange struct {
	SyncState *int
	LastSync  *int64
	Name      *string
}

// UpdateDevice changes one of a user's devices and its modified time, or
// returns ErrNotFound.
func UpdateDevice(ctx context.Context, q Querier, userID, id string, ch DeviceChange, now int64) error {
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE devices SET
		sync_state=COALESCE(?, sync_state), last_sync=COALESCE(?, last_sync), name=COALESCE(?, name), modified=?
		WHERE id=? AND user_id=?`, ch.SyncState, ch.LastSync, ch.Name, now, id, userID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteDevice removes one of a user's devices, or returns ErrNotFound. Its
// share and folder are the caller's to remove.
func DeleteDevice(ctx context.Context, q Querier, userID, id string) error {
	res, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM devices WHERE id=? AND user_id=?`, id, userID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeviceRoot is the share and root folder made for a new device.
type DeviceRoot struct {
	VolumeID, ShareID, LinkID            string
	Email, AddressID, AddressKeyID       string
	ShareKey, SharePass, SharePassSig    string
	Name, NodeKey, NodePass, NodePassSig string
	NodeHashKey                          string
	Now                                  int64
}

// AddDeviceRoot adds a device's share and its root folder in the volume. The
// device row is added by AddDevice, in the same transaction.
func AddDeviceRoot(ctx context.Context, q Querier, r DeviceRoot, shareType, linkType, linkState int) error {
	w := ctxWrite(ctx)
	if _, err := q.ExecContext(w, `INSERT INTO shares(id,volume_id,type,link_id,creator,address_id,address_key_id,key,passphrase,passphrase_sig,created)
		VALUES(?,?,?,?,?,?,?,?,?,?,?)`, r.ShareID, r.VolumeID, shareType, r.LinkID, r.Email, r.AddressID, r.AddressKeyID,
		r.ShareKey, r.SharePass, r.SharePassSig, r.Now); err != nil {
		return err
	}
	_, err := q.ExecContext(w, `INSERT INTO links(id,volume_id,parent_id,type,state,name,node_key,node_passphrase,node_passphrase_sig,
		signature_email,name_signature_email,node_hash_key,created,modified) VALUES(?,?,NULL,?,?,?,?,?,?,?,?,?,?,?)`,
		r.LinkID, r.VolumeID, linkType, linkState, r.Name, r.NodeKey, r.NodePass, r.NodePassSig, r.Email, r.Email, r.NodeHashKey, r.Now, r.Now)
	return err
}
