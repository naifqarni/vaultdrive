package store

import (
	"context"
	"database/sql"
	"errors"
)

// VolumeInfo is what a volume's JSON shows of its row, with its root
// share's root folder.
type VolumeInfo struct {
	State, Locked     int
	ShareID, LinkID   string
	Created, Modified int64
}

// GetVolumeInfo reads a volume and its root share's link (ErrNotFound when
// either is missing).
func GetVolumeInfo(ctx context.Context, q Querier, id string) (VolumeInfo, error) {
	var v VolumeInfo
	err := q.QueryRowContext(ctx, `SELECT state, locked, share_id, created, modified FROM volumes WHERE id=?`, id).
		Scan(&v.State, &v.Locked, &v.ShareID, &v.Created, &v.Modified)
	if err == nil {
		err = q.QueryRowContext(ctx, `SELECT link_id FROM shares WHERE id=?`, v.ShareID).Scan(&v.LinkID)
	}
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return v, err
}

// personalVolume is an account's own active, unlocked volumes, outside any
// organization.
const personalVolume = `user_id=? AND state=1 AND locked=0 AND org_id=''`

// MainVolume is an account's oldest active personal volume that isn't a
// photos volume (ErrNotFound for none).
func MainVolume(ctx context.Context, q Querier, userID string) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT id FROM volumes WHERE `+personalVolume+` AND id NOT IN (SELECT volume_id FROM photo_volumes)
		ORDER BY created LIMIT 1`, userID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return id, err
}

// PersonalVolumes are an account's active personal volumes, oldest first.
func PersonalVolumes(ctx context.Context, q Querier, userID string) ([]string, error) {
	return strings1(ctx, q, `SELECT id FROM volumes WHERE `+personalVolume+` ORDER BY created`, userID)
}

// PrimaryAddressKeyID is an address's newest primary key.
func PrimaryAddressKeyID(ctx context.Context, q Querier, addressID string) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT id FROM address_keys WHERE address_id=? AND is_primary=1 ORDER BY key_version DESC LIMIT 1`, addressID).Scan(&id)
	return id, err
}

// NewVolume is a personal volume with its main share and root folder.
type NewVolume struct {
	VolumeID, ShareID, LinkID, UserID                                  string
	Email, AddressID, AddressKeyID                                     string
	ShareKey, SharePassphrase, SharePassphraseSig                      string
	FolderName, FolderKey, FolderPassphrase, FolderPassphraseSig, Hash string
	Now                                                                int64
}

// AddMainVolume makes an account's main volume. It reports false, writing
// nothing, when the account has one already. It takes the account's
// volume lock until the transaction ends, so that two at once make one
// volume.
func AddMainVolume(ctx context.Context, q *sql.Tx, v NewVolume) (bool, error) {
	ctx = ctxWrite(ctx)
	if err := LockContext(ctx, q, "main-volume:"+v.UserID); err != nil {
		return false, err
	}
	var n int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM volumes WHERE `+personalVolume+` AND id NOT IN (SELECT volume_id FROM photo_volumes)`,
		v.UserID).Scan(&n); err != nil {
		return false, err
	}
	if n > 0 {
		return false, nil
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO volumes(id,user_id,state,share_id,created,modified) VALUES(?,?,1,?,?,?)`,
		v.VolumeID, v.UserID, v.ShareID, v.Now, v.Now); err != nil {
		return false, err
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO shares(id,volume_id,type,link_id,creator,address_id,address_key_id,key,passphrase,passphrase_sig,created)
		VALUES(?,?,1,?,?,?,?,?,?,?,?)`, v.ShareID, v.VolumeID, v.LinkID, v.Email, v.AddressID, v.AddressKeyID,
		v.ShareKey, v.SharePassphrase, v.SharePassphraseSig, v.Now); err != nil {
		return false, err
	}
	_, err := q.ExecContext(ctx, `INSERT INTO links(id,volume_id,parent_id,type,state,name,node_key,node_passphrase,node_passphrase_sig,
		signature_email,name_signature_email,node_hash_key,created,modified) VALUES(?,?,NULL,1,1,?,?,?,?,?,?,?,?,?)`,
		v.LinkID, v.VolumeID, v.FolderName, v.FolderKey, v.FolderPassphrase, v.FolderPassphraseSig,
		v.Email, v.Email, v.Hash, v.Now, v.Now)
	return err == nil, err
}

// ShareInfo is a share as its JSON shows it, with its volume and root.
type ShareInfo struct {
	VolumeID, LinkID, Creator, AddressID, AddressKeyID string
	Key, Passphrase, PassphraseSig                     string
	Type                                               int
	Created                                            int64
	Owner, VolumeShareID                               string
	VolumeLocked                                       int
	LinkType                                           int
	RootPassphrase                                     string
	EditorsCanShare                                    bool
}

// GetShareInfo reads a share (ErrNotFound when it, its volume or its root
// is missing).
func GetShareInfo(ctx context.Context, q Querier, shareID string) (ShareInfo, error) {
	var s ShareInfo
	err := q.QueryRowContext(ctx, `SELECT s.volume_id, s.type, s.link_id, s.creator, s.address_id, s.address_key_id, s.key, s.passphrase,
		s.passphrase_sig, s.created, v.user_id, v.locked, v.share_id, l.type, l.node_passphrase, s.editors_can_share
		FROM shares s JOIN volumes v ON v.id=s.volume_id JOIN links l ON l.id=s.link_id WHERE s.id=?`, shareID).
		Scan(&s.VolumeID, &s.Type, &s.LinkID, &s.Creator, &s.AddressID, &s.AddressKeyID, &s.Key, &s.Passphrase,
			&s.PassphraseSig, &s.Created, &s.Owner, &s.VolumeLocked, &s.VolumeShareID, &s.LinkType, &s.RootPassphrase, &s.EditorsCanShare)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return s, err
}

// HolderShare is what an organization drive's holder sees of its share.
type HolderShare struct {
	AddressID, Key, Passphrase, PassphraseSig, Creator string
	Created                                            int64
}

// GetHolderShare reads a share for its holder.
func GetHolderShare(ctx context.Context, q Querier, shareID string) (HolderShare, error) {
	var h HolderShare
	err := q.QueryRowContext(ctx, `SELECT address_id, key, passphrase, passphrase_sig, creator, created FROM shares WHERE id=?`, shareID).
		Scan(&h.AddressID, &h.Key, &h.Passphrase, &h.PassphraseSig, &h.Creator, &h.Created)
	return h, err
}

// ReachesVolume reports whether an account is a member of, or invited to,
// any share of a volume.
func ReachesVolume(ctx context.Context, q Querier, userID, volumeID string) (bool, error) {
	var n int
	if err := q.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM members m JOIN shares s ON s.id=m.share_id WHERE s.volume_id=?1 AND m.user_id=?2)
		+ (SELECT COUNT(*) FROM invitations i JOIN shares s ON s.id=i.share_id WHERE s.volume_id=?1 AND i.invitee_user_id=?2)`, volumeID, userID).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}

// UserShares are the shares of an account's active personal volumes:
// those of unlocked volumes, and with withLocked the main, device and
// photo shares of locked ones after them; of one type when typ isn't 0.
func UserShares(ctx context.Context, q Querier, userID string, withLocked bool, typ int) ([]string, error) {
	query, args := `SELECT s.id FROM shares s JOIN volumes v ON v.id=s.volume_id WHERE v.user_id=? AND v.state=1 AND v.org_id=''`, []any{userID}
	if withLocked {
		query += ` AND (v.locked=0 OR s.type IN (1,3,4))`
	} else {
		query += ` AND v.locked=0`
	}
	if typ != 0 {
		query, args = query+` AND s.type=?`, append(args, typ)
	}
	return strings1(ctx, q, query+` ORDER BY v.locked, s.created`, args...)
}
