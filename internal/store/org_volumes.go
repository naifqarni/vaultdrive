package store

import (
	"context"
	"database/sql"
	"errors"
)

// An organization's shared drives: volumes that belong to the organization
// rather than to one person. The server checks who may manage them
// (org_volumes.go).

// OrgVolume is an active shared drive of an organization, with its holder,
// main share and root folder.
type OrgVolume struct {
	Holder, ShareID, RootID string
}

// GetOrgVolume returns an active shared drive of an organization, or
// ErrNotFound.
func GetOrgVolume(ctx context.Context, q Querier, volumeID, orgID string) (*OrgVolume, error) {
	v := &OrgVolume{}
	err := q.QueryRowContext(ctx, `SELECT v.user_id, v.share_id, s.link_id FROM volumes v JOIN shares s ON s.id=v.share_id
		WHERE v.id=? AND v.org_id=? AND v.state=1`, volumeID, orgID).Scan(&v.Holder, &v.ShareID, &v.RootID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return v, err
}

// MemberPermissions is a user's permissions as a member of a share, or
// ErrNotFound.
func MemberPermissions(ctx context.Context, q Querier, shareID, userID string) (int, error) {
	var perms int
	err := q.QueryRowContext(ctx, `SELECT permissions FROM members WHERE share_id=? AND user_id=?`, shareID, userID).Scan(&perms)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return perms, err
}

// OrgVolumeNameTaken reports whether another active shared drive of an
// organization has a name; exceptID is left out.
func OrgVolumeNameTaken(ctx context.Context, q Querier, orgID, name, exceptID string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM volumes WHERE org_id=? AND state=1 AND name=? AND id<>?`, orgID, name, exceptID).Scan(&n)
	return n > 0, err
}

// RenameOrgVolume changes the name a shared drive is listed under.
func RenameOrgVolume(ctx context.Context, q Querier, volumeID, name string, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE volumes SET name=?, modified=? WHERE id=?`, name, now, volumeID)
	return err
}

// RenameRoot changes a root folder's encrypted name; a null signature
// address keeps the one it had.
func RenameRoot(ctx context.Context, q Querier, rootID, name string, nameSigEmail sql.NullString, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE links SET name=?, name_signature_email=COALESCE(?, name_signature_email), modified=? WHERE id=?`,
		name, nameSigEmail, now, rootID)
	return err
}

// VolumeUsers lists a volume's holder and the members of its shares.
func VolumeUsers(ctx context.Context, q Querier, volumeID string) ([]string, error) {
	return strings1(ctx, q, `SELECT DISTINCT m.user_id FROM members m JOIN shares s ON s.id=m.share_id WHERE s.volume_id=?
		UNION SELECT user_id FROM volumes WHERE id=?`, volumeID, volumeID)
}

// DeleteOrgVolume marks a shared drive deleted, and removes its main
// share's links, members and invitations. Its files go with deleteTree,
// before this.
func DeleteOrgVolume(ctx context.Context, q Querier, volumeID, shareID string, deletedState int, now int64) error {
	w := ctxWrite(ctx)
	for _, query := range []string{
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
		if _, err := q.ExecContext(w, query, shareID); err != nil {
			return err
		}
	}
	_, err := q.ExecContext(w, `UPDATE volumes SET state=?, modified=? WHERE id=?`, deletedState, now, volumeID)
	return err
}

// NewOrgVolume is a shared drive to add, with its main share and root folder.
type NewOrgVolume struct {
	VolumeID, ShareID, LinkID, UserID, OrgID, Name string
	MaxSpace                                       int64
	Email, AddressID, AddressKeyID                 string
	ShareKey, SharePass, SharePassSig              string
	FolderName, FolderKey, FolderPass, FolderSig   string
	FolderHashKey                                  string
	Now                                            int64
}

// AddOrgVolume adds a shared drive, its main share and its root folder.
func AddOrgVolume(ctx context.Context, q Querier, v NewOrgVolume) error {
	w := ctxWrite(ctx)
	if _, err := q.ExecContext(w, `INSERT INTO volumes(id,user_id,state,share_id,created,modified,org_id,name,max_space) VALUES(?,?,1,?,?,?,?,?,?)`,
		v.VolumeID, v.UserID, v.ShareID, v.Now, v.Now, v.OrgID, v.Name, v.MaxSpace); err != nil {
		return err
	}
	if _, err := q.ExecContext(w, `INSERT INTO shares(id,volume_id,type,link_id,creator,address_id,address_key_id,key,passphrase,passphrase_sig,created)
		VALUES(?,?,1,?,?,?,?,?,?,?,?)`, v.ShareID, v.VolumeID, v.LinkID, v.Email, v.AddressID, v.AddressKeyID,
		v.ShareKey, v.SharePass, v.SharePassSig, v.Now); err != nil {
		return err
	}
	_, err := q.ExecContext(w, `INSERT INTO links(id,volume_id,parent_id,type,state,name,node_key,node_passphrase,node_passphrase_sig,
		signature_email,name_signature_email,node_hash_key,created,modified) VALUES(?,?,NULL,1,1,?,?,?,?,?,?,?,?,?)`,
		v.LinkID, v.VolumeID, v.FolderName, v.FolderKey, v.FolderPass, v.FolderSig, v.Email, v.Email, v.FolderHashKey, v.Now, v.Now)
	return err
}

// MemberOrgVolume is a shared drive as one of its users sees it.
type MemberOrgVolume struct {
	ShareID, VolumeID, Name, RootID, Holder string
	Created, Permissions                    int64
}

// UserOrgVolumes lists the active shared drives of an organization that a
// user holds or is a member of the main share of.
func UserOrgVolumes(ctx context.Context, q Querier, orgID, userID string) ([]MemberOrgVolume, error) {
	rows, err := q.QueryContext(ctx, `SELECT v.share_id, v.id, v.name, CASE WHEN v.user_id=? THEN v.created ELSE m.created END,
			sh.link_id, v.user_id, COALESCE(m.permissions, 0)
		FROM volumes v JOIN shares sh ON sh.id=v.share_id LEFT JOIN members m ON m.share_id=v.share_id AND m.user_id=?
		WHERE v.org_id=? AND v.state=1 AND (v.user_id=? OR m.id IS NOT NULL) ORDER BY v.created, v.id`,
		userID, userID, orgID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MemberOrgVolume{}
	for rows.Next() {
		var v MemberOrgVolume
		if err := rows.Scan(&v.ShareID, &v.VolumeID, &v.Name, &v.Created, &v.RootID, &v.Holder, &v.Permissions); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// NamedVolume is a volume's id and name.
type NamedVolume struct{ ID, Name string }

// OrgVolumeNames lists an organization's active shared drives by name.
func OrgVolumeNames(ctx context.Context, q Querier, orgID string) ([]NamedVolume, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, name FROM volumes WHERE org_id=? AND state=1 ORDER BY created, id`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NamedVolume{}
	for rows.Next() {
		var v NamedVolume
		if err := rows.Scan(&v.ID, &v.Name); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
