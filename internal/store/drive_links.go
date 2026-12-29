package store

import (
	"context"
	"database/sql"
	"errors"
)

// Drive links: the files and folders of a volume (links), the volume's
// event loop (events), and the reads that decide who may see a link: the
// volume's owner, and the members of shares rooted at the link or above
// it. Who may do what is the server's (drive.go); these are the rows.

// Link is one row of links.
type Link struct {
	ID, VolumeID                    string
	ParentID                        sql.NullString
	Type, State                     int
	Name                            string
	NameHash                        sql.NullString
	NodeKey, NodePass, NodePassSig  string
	SigEmail, NameSigEmail          sql.NullString
	HashKey, XAttr, MIME            sql.NullString
	ContentKeyPacket, ContentKeySig sql.NullString
	ActiveRevisionID, ClientUID     sql.NullString
	Created, Modified               int64
	Trashed                         sql.NullInt64
}

// LinkCols are the columns ScanLink reads, for the server's queries of
// links that have not moved here yet.
const LinkCols = `id, volume_id, parent_id, type, state, name, name_hash, node_key, node_passphrase, node_passphrase_sig,
	signature_email, name_signature_email, node_hash_key, xattr, mime, content_key_packet, content_key_packet_sig,
	active_revision_id, client_uid, created, modified, trashed`

// ScanLink reads a row of LinkCols.
func ScanLink(r interface{ Scan(...any) error }) (*Link, error) {
	l := &Link{}
	err := r.Scan(&l.ID, &l.VolumeID, &l.ParentID, &l.Type, &l.State, &l.Name, &l.NameHash, &l.NodeKey, &l.NodePass, &l.NodePassSig,
		&l.SigEmail, &l.NameSigEmail, &l.HashKey, &l.XAttr, &l.MIME, &l.ContentKeyPacket, &l.ContentKeySig,
		&l.ActiveRevisionID, &l.ClientUID, &l.Created, &l.Modified, &l.Trashed)
	return l, err
}

// LockContext takes a lock on key until the transaction q ends.
func LockContext(ctx context.Context, q Querier, key string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `SELECT vd_lock(?)`, key)
	return err
}

// GetLink returns a link of a volume, or ErrNotFound.
func GetLink(ctx context.Context, q Querier, volumeID, id string) (*Link, error) {
	l, err := ScanLink(q.QueryRowContext(ctx, `SELECT `+LinkCols+` FROM links WHERE volume_id=? AND id=?`, volumeID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return l, err
}

// LinkExists reports whether a volume has a link.
func LinkExists(ctx context.Context, q Querier, volumeID, id string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM links WHERE volume_id=? AND id=?`, volumeID, id).Scan(&n)
	return n > 0, err
}

// LinkParent returns a link's parent ("" for the root) and state, or
// ErrNotFound.
func LinkParent(ctx context.Context, q Querier, volumeID, id string) (parent string, state int, err error) {
	var p sql.NullString
	err = q.QueryRowContext(ctx, `SELECT parent_id, state FROM links WHERE volume_id=? AND id=?`, volumeID, id).Scan(&p, &state)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return p.String, state, err
}

// ActiveVolumeOwner returns the owner and organization ("" for a user's
// own) of an active volume, or ErrNotFound.
func ActiveVolumeOwner(ctx context.Context, q Querier, volumeID string) (owner, orgID string, err error) {
	err = q.QueryRowContext(ctx, `SELECT user_id, org_id FROM volumes WHERE id=? AND state=1`, volumeID).Scan(&owner, &orgID)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return owner, orgID, err
}

// VolumeMainShare returns a volume's main share, or ErrNotFound.
func VolumeMainShare(ctx context.Context, q Querier, volumeID string) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT share_id FROM volumes WHERE id=?`, volumeID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return id, err
}

// MemberPermsSQL is a member's permissions (m, of share s): an editor of a
// share whose editors may share also manages its sharing. When the owner
// lets editors manage access (EditorsCanShare), editors are administrators
// of the share, as in Proton: the clients then offer them the share dialog,
// and the server lets them invite and manage people. Turning the setting
// off makes them editors again, since what is stored stays the editor role.
const MemberPermsSQL = `CASE WHEN m.permissions=6 AND s.editors_can_share<>0 THEN 22 ELSE m.permissions END`

// ShareRoot is a share of a volume a user is a member of: its root link,
// the share, and the member's permissions.
type ShareRoot struct {
	LinkID, ShareID string
	Perms           int
}

// MemberShareRoots lists the shares of a volume a user is a member of,
// oldest first.
func MemberShareRoots(ctx context.Context, q Querier, userID, volumeID string) ([]ShareRoot, error) {
	rows, err := q.QueryContext(ctx, `SELECT s.link_id, s.id, `+MemberPermsSQL+` FROM members m JOIN shares s ON s.id=m.share_id
		WHERE m.user_id=? AND s.volume_id=? ORDER BY s.created, s.id`, userID, volumeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ShareRoot{}
	for rows.Next() {
		var r ShareRoot
		if err := rows.Scan(&r.LinkID, &r.ShareID, &r.Perms); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// PhotoAlbums lists the albums of a volume that are not trashed that a
// photo was added to, in the order it was added.
func PhotoAlbums(ctx context.Context, q Querier, volumeID, linkID string) ([]string, error) {
	return strings1(ctx, q, `SELECT ap.album_id FROM album_photos ap JOIN links al ON al.id=ap.album_id
		WHERE ap.link_id=? AND al.volume_id=? AND al.state=1 ORDER BY ap.added`, linkID, volumeID)
}

// AddLinkEvent records a change of a link in its volume's event loop. Run
// it in a transaction: readers page by event ID, so a volume's events are
// locked to commit in ID order.
func AddLinkEvent(ctx context.Context, q Querier, volumeID string, typ int, l *Link, trashedState int) error {
	if err := LockContext(ctx, q, "events:"+volumeID); err != nil {
		return err
	}
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO events(volume_id,type,link_id,parent_id,trashed,created) VALUES(?,?,?,?,?,?)`,
		volumeID, typ, l.ID, l.ParentID, l.State == trashedState, Now())
	return err
}
