package server

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/ProtonMail/gopenpgp/v2/crypto"
	"github.com/naifqarni/vaultdrive/internal/store"
)

const (
	linkFolder = 1
	linkFile   = 2

	stateDraft   = 0
	stateActive  = 1
	stateTrashed = 2

	revDraft    = 0
	revActive   = 1
	revObsolete = 2

	evDelete        = 0
	evCreate        = 1
	evUpdateContent = 2
	evUpdateMeta    = 3

	childrenPageSize = 150
	maxBatch         = 500
)

func (s *Server) driveRoutes() {
	s.handle("GET /drive/v2/shares/my-files", true, s.getMyFiles)
	s.handle("GET /drive/volumes", true, s.listVolumes)
	s.handle("POST /drive/volumes", true, s.createVolume)
	s.handle("GET /drive/volumes/{volumeID}", true, s.getVolume)
	s.handle("GET /drive/shares", true, s.listShares)
	s.handle("GET /drive/shares/{shareID}", true, s.getShare)

	s.handle("POST /drive/v2/volumes/{volumeID}/links", true, s.loadLinks)
	s.handle("GET /drive/v2/volumes/{volumeID}/folders/{linkID}/children", true, s.listChildren)
	s.handle("POST /drive/v2/volumes/{volumeID}/folders", true, s.createFolder)
	s.handle("PUT /drive/v2/volumes/{volumeID}/links/{linkID}/rename", true, s.renameLink)
	s.handle("PUT /drive/v2/volumes/{volumeID}/links/{linkID}/move", true, s.moveLink)
	s.handle("POST /drive/v2/volumes/{volumeID}/links/{linkID}/checkAvailableHashes", true, s.checkAvailableHashes)
	s.handle("GET /drive/volumes/{volumeID}/folders/{linkID}/calculate-descendents-size", true, s.folderSize)

	s.handle("POST /drive/v2/volumes/{volumeID}/trash_multiple", true, s.trashLinks)
	s.handle("PUT /drive/v2/volumes/{volumeID}/trash/restore_multiple", true, s.restoreLinks)
	s.handle("POST /drive/v2/volumes/{volumeID}/trash/delete_multiple", true, s.deleteTrashedLinks)
	s.handle("POST /drive/v2/volumes/{volumeID}/delete_multiple", true, s.deleteDraftLinks)
	s.handle("GET /drive/volumes/{volumeID}/trash", true, s.listTrash)
	s.handle("DELETE /drive/volumes/{volumeID}/trash", true, s.emptyTrash)

	s.handle("GET /drive/volumes/{volumeID}/events/latest", true, s.latestEvent)
	s.handle("GET /drive/v2/volumes/{volumeID}/events/{eventID}", true, s.listEvents)
	s.handle("GET /drive/volumes/{volumeID}/events/{eventID}", true, s.listEventsV1)
	s.handle("GET /drive/shares/{shareID}/events/latest", true, s.shareLatestEvent)
	s.handle("GET /drive/shares/{shareID}/events/{eventID}", true, s.shareEvents)
}

// shareEventScope resolves a share for the legacy share event routes and
// points the request at its volume. The caller must own the volume or be a
// member of the share.
func (s *Server) shareEventScope(c *ctx) (string, error) {
	shareID := c.r.PathValue("shareID")
	var volumeID, owner string
	err := c.db().QueryRow(`SELECT s.volume_id, v.user_id FROM shares s JOIN volumes v ON v.id=s.volume_id
		WHERE s.id=? AND v.state=1`, shareID).Scan(&volumeID, &owner)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errNotFound
	}
	if err != nil {
		return "", err
	}
	if owner != c.userID {
		if _, err := getMember(c.db(), shareID, c.userID); err != nil {
			return "", err
		}
	}
	c.r.SetPathValue("volumeID", volumeID)
	return shareID, nil
}

func (s *Server) shareLatestEvent(c *ctx) (J, error) {
	if _, err := s.shareEventScope(c); err != nil {
		return nil, err
	}
	return s.latestEvent(c)
}

// shareEvents is the legacy per-share event route (Windows, Go): the volume
// events inside one share, each with that share as ContextShareID.
func (s *Server) shareEvents(c *ctx) (J, error) {
	shareID, err := s.shareEventScope(c)
	if err != nil {
		return nil, err
	}
	return s.legacyEvents(c, shareID)
}

// querier is satisfied by *sql.DB and *sql.Tx.
type querier interface {
	QueryRow(string, ...any) *sql.Row
	Query(string, ...any) (*sql.Rows, error)
	Exec(string, ...any) (sql.Result, error)
}

// dbQuerier runs statements both ways: a *sql.Tx, a *sql.DB or the
// request's c.db(). Code moving to internal/store takes it while some of
// what it calls still runs without a context.
type dbQuerier interface {
	querier
	store.Querier
}

// ctxQuerier is what reads with a context need: *sql.DB, *sql.Tx and the
// request's c.db().
type ctxQuerier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type link struct {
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

const linkCols = `id, volume_id, parent_id, type, state, name, name_hash, node_key, node_passphrase, node_passphrase_sig,
	signature_email, name_signature_email, node_hash_key, xattr, mime, content_key_packet, content_key_packet_sig,
	active_revision_id, client_uid, created, modified, trashed`

type scanner interface{ Scan(...any) error }

func scanLink(r scanner) (*link, error) {
	l := &link{}
	err := r.Scan(&l.ID, &l.VolumeID, &l.ParentID, &l.Type, &l.State, &l.Name, &l.NameHash, &l.NodeKey, &l.NodePass, &l.NodePassSig,
		&l.SigEmail, &l.NameSigEmail, &l.HashKey, &l.XAttr, &l.MIME, &l.ContentKeyPacket, &l.ContentKeySig,
		&l.ActiveRevisionID, &l.ClientUID, &l.Created, &l.Modified, &l.Trashed)
	return l, err
}

func getLink(q querier, volumeID, linkID string) (*link, error) {
	if err := lockVolume(q, volumeID); err != nil {
		return nil, err
	}
	l, err := scanLink(q.QueryRow(`SELECT `+linkCols+` FROM links WHERE volume_id=? AND id=?`, volumeID, linkID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	return l, err
}

func nullStr(v sql.NullString) any {
	if v.Valid {
		return v.String
	}
	return nil
}

func nullInt(v sql.NullInt64) any {
	if v.Valid {
		return v.Int64
	}
	return nil
}

// optStr maps an optional JSON string to a nullable column value.
func optStr(p *string) any {
	if p == nil || *p == "" {
		return nil
	}
	return *p
}

const (
	permRead  = 4
	permWrite = 6  // read and write
	permAdmin = 22 // read, write and manage sharing
)

// access describes what the caller may do in one volume. The owner of the
// volume may do everything. A member of a share may read, and with the right
// permissions change, the shared link and everything below it.
type access struct {
	userID, volumeID string
	owner            bool
	public           bool              // a visitor of a public link
	orgDrive         bool              // the volume is an organization's shared drive
	roots            map[string]int    // share root link ID -> permissions
	rootShares       map[string]string // share root link ID -> the member's share ID
}

// access resolves the caller's rights in the volume named in the path.
func (c *ctx) access() (*access, error) {
	return c.accessTo(c.r.PathValue("volumeID"))
}

// accessIn is access with its reads made through q. Inside a transaction,
// pass the transaction: a read through s.st.DB would need a second
// connection while the transaction holds one, and enough such requests at
// once exhaust the pool and deadlock.
func (c *ctx) accessIn(q querier) (*access, error) {
	return c.accessToIn(q, c.r.PathValue("volumeID"))
}

// accessTo resolves the caller's rights in a volume, for a user session or a
// public-link session.
func (c *ctx) accessTo(volumeID string) (*access, error) {
	return c.accessToIn(c.db(), volumeID)
}

func (c *ctx) accessToIn(q querier, volumeID string) (*access, error) {
	if c.publicURL != "" {
		return c.s.publicAccessIn(q, c.publicURL, volumeID)
	}
	return c.s.volumeAccessIn(q, c.userID, volumeID)
}

func (s *Server) volumeAccessIn(q querier, userID, volumeID string) (*access, error) {
	var owner, orgID string
	err := q.QueryRow(`SELECT user_id, org_id FROM volumes WHERE id=? AND state=1`, volumeID).Scan(&owner, &orgID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	a := &access{userID: userID, volumeID: volumeID, owner: owner == userID, orgDrive: orgID != "", roots: map[string]int{}, rootShares: map[string]string{}}
	if a.owner {
		return a, nil
	}
	rows, err := q.Query(`SELECT s.link_id, s.id, `+memberPermsSQL+` FROM members m JOIN shares s ON s.id=m.share_id
		WHERE m.user_id=? AND s.volume_id=? ORDER BY s.created, s.id`, userID, volumeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var linkID, shareID string
		var perms int
		if err := rows.Scan(&linkID, &shareID, &perms); err != nil {
			return nil, err
		}
		a.roots[linkID] |= perms
		if a.rootShares[linkID] == "" {
			a.rootShares[linkID] = shareID
		}
	}
	if len(a.roots) == 0 {
		return nil, errNotFound // do not reveal that the volume exists
	}
	return a, rows.Err()
}

// perms returns the caller's permissions on a link, 0 when there are none.
func (a *access) perms(q querier, linkID string) (int, error) {
	if a.owner {
		// The owner may do everything, but only with links of this volume:
		// callers rely on this check to keep IDs from other volumes out.
		var n int
		if err := q.QueryRow(`SELECT COUNT(*) FROM links WHERE volume_id=? AND id=?`, a.volumeID, linkID).Scan(&n); err != nil {
			return 0, err
		}
		if n == 0 {
			return 0, nil
		}
		return permAdmin, nil
	}
	// A photo added to an album shared with the caller can be read through
	// the album, though its parent is the owner's photos root. Read only:
	// album members do not get to change the owner's photos.
	perms, err := a.albumPerms(q, linkID)
	if err != nil {
		return 0, err
	}
	// The path from the link up to the volume root. A shared folder grants
	// nothing while it, or a folder above it, is in the trash: trashing a
	// folder puts everything below it in the trash too, and Proton hides
	// trashed shares from members until they are restored.
	type step struct {
		id      string
		trashed bool
	}
	var path []step
	for cur, depth := linkID, 0; cur != "" && depth < 1000; depth++ {
		var parent sql.NullString
		var state int
		err := q.QueryRow(`SELECT parent_id, state FROM links WHERE volume_id=? AND id=?`, a.volumeID, cur).Scan(&parent, &state)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil
		}
		if err != nil {
			return 0, err
		}
		path = append(path, step{cur, state == stateTrashed})
		cur = parent.String
	}
	for i := len(path) - 1; i >= 0; i-- {
		if path[i].trashed {
			break
		}
		perms |= a.roots[path[i].id]
	}
	return perms, nil
}

// sharedAlbumsOf lists the albums shared with the (non-owner) caller that a
// photo was added to (album_photos), and that the owner has not trashed.
func (a *access) sharedAlbumsOf(q querier, linkID string) ([]string, error) {
	if a.owner || len(a.roots) == 0 {
		return nil, nil
	}
	albums, err := scanStrings(q.Query(`SELECT ap.album_id FROM album_photos ap JOIN links al ON al.id=ap.album_id
		WHERE ap.link_id=? AND al.volume_id=? AND al.state=1 ORDER BY ap.added`, linkID, a.volumeID))
	if err != nil {
		return nil, err
	}
	shared := albums[:0]
	for _, id := range albums {
		if a.roots[id] != 0 {
			shared = append(shared, id)
		}
	}
	return shared, nil
}

// albumPerms is what the caller may do with a photo through the shared
// albums it was added to: read it.
func (a *access) albumPerms(q querier, linkID string) (int, error) {
	albums, err := a.sharedAlbumsOf(q, linkID)
	if err != nil || len(albums) == 0 {
		return 0, err
	}
	return permRead, nil
}

// linkContextShare is the share through which the caller sees a link: the
// volume's main share for the owner, and for a member the share of the
// nearest shared ancestor (docs/server-behavior.md 5.8). It returns "" when
// the link is outside everything shared with the caller.
func (s *Server) linkContextShare(q querier, a *access, linkID string) (string, error) {
	if a.owner {
		var mainShare string
		err := q.QueryRow(`SELECT share_id FROM volumes WHERE id=?`, a.volumeID).Scan(&mainShare)
		return mainShare, err
	}
	for cur, depth := linkID, 0; cur != "" && depth < 1000; depth++ {
		if id := a.rootShares[cur]; id != "" {
			return id, nil
		}
		var parent sql.NullString
		err := q.QueryRow(`SELECT parent_id FROM links WHERE volume_id=? AND id=?`, a.volumeID, cur).Scan(&parent)
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		cur = parent.String
	}
	return "", nil
}

// need fails unless the caller holds all the wanted permission bits on a link.
// A link the caller cannot see at all is reported as missing.
func (a *access) need(q querier, linkID string, want int) error {
	p, err := a.perms(q, linkID)
	if err != nil {
		return err
	}
	if p == 0 {
		return errNotFound
	}
	if p&want != want {
		return errf(http.StatusUnprocessableEntity, codeNotAllowed, "You do not have permission to do this")
	}
	return nil
}

// link loads a link after checking the caller's permissions on it.
func (a *access) link(q querier, linkID string, want int) (*link, error) {
	if err := a.need(q, linkID, want); err != nil {
		return nil, err
	}
	return getLink(q, a.volumeID, linkID)
}

// ownerOnly fails for everyone but the owner of the volume.
func (a *access) ownerOnly() error {
	if !a.owner {
		return errf(http.StatusUnprocessableEntity, codeNotAllowed, "Only the owner can do this")
	}
	return nil
}

func addEvent(q querier, volumeID string, typ int, l *link) error {
	// Readers page by event ID, so one volume's events commit in ID order.
	if err := store.Lock(q, "events:"+volumeID); err != nil {
		return err
	}
	_, err := q.Exec(`INSERT INTO events(volume_id,type,link_id,parent_id,trashed,created) VALUES(?,?,?,?,?,?)`,
		volumeID, typ, l.ID, nullStr(l.ParentID), l.State == stateTrashed, store.Now())
	return err
}

// linkJSON renders a link with its folder or file details.
//
// The root of a share carries the share's ID in Sharing: clients unlock such a
// link with the share key. For a member, the shared link is the top of what
// they can see, so its parent is hidden and their membership is attached.
func (s *Server) linkJSON(q querier, a *access, l *link, ownerEmail string) (J, error) {
	return s.linkJSONFrom(q, a, l, ownerEmail, nil)
}

// linkJSONFrom is linkJSON reading what it can from a batch loaded with
// loadLinkBatch; b may be nil.
func (s *Server) linkJSONFrom(q querier, a *access, l *link, ownerEmail string, b *linkBatch) (J, error) {
	var sharing, membership any
	var shareID string
	var err error
	if b != nil {
		if id, ok := b.shareOf[l.ID]; ok {
			shareID = id
		} else {
			err = sql.ErrNoRows
		}
	} else {
		err = q.QueryRow(`SELECT id FROM shares WHERE volume_id=? AND link_id=? ORDER BY type LIMIT 1`, l.VolumeID, l.ID).Scan(&shareID)
	}
	if err == nil {
		sharing = J{"ShareID": shareID, "ShareURLID": nil}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	parentID := nullStr(l.ParentID)
	name, nodePass := l.Name, l.NodePass
	var directPerms any
	if !a.owner && a.roots[l.ID] != 0 {
		parentID = nil
		directPerms = a.roots[l.ID]
		// Without the parent, the caller unlocks this link with the share key:
		// give the name and passphrase the key packets made for that share.
		rootShare := shareID
		if id := a.rootShares[l.ID]; id != "" {
			rootShare = id
		}
		var passKP, nameKP sql.NullString
		err := q.QueryRow(`SELECT passphrase_key_packet, name_key_packet FROM shares WHERE id=?`, rootShare).Scan(&passKP, &nameKP)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		nodePass = withKeyPacket(nodePass, passKP.String)
		name = withKeyPacket(name, nameKP.String)
		if !a.public {
			if membership, err = s.membershipJSON(q, a.userID, shareID); err != nil {
				return nil, err
			}
		}
	}
	if a.owner && a.orgDrive && !l.ParentID.Valid && sharing != nil {
		// The holder of a shared drive is its administrator, and clients
		// only see that as a membership: they take a volume other than "My
		// files" without one for a synced computer, which is read-only.
		if membership, err = s.holderMembershipJSON(q, shareID); err != nil {
			return nil, err
		}
		directPerms = permAdmin
	}
	if sharing != nil && b != nil {
		if urlID, ok := b.urlOf[shareID]; ok {
			sharing.(J)["ShareURLID"] = urlID
		}
	} else if sharing != nil {
		var urlID string
		if err := q.QueryRow(`SELECT id FROM share_urls WHERE share_id=? LIMIT 1`, shareID).Scan(&urlID); err == nil {
			sharing.(J)["ShareURLID"] = urlID
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	out := J{
		"Link": J{
			"LinkID": l.ID, "Type": l.Type, "ParentLinkID": parentID, "State": l.State,
			"CreateTime": l.Created, "ModifyTime": l.Modified, "TrashTime": nullInt(l.Trashed),
			"Name": name, "NameHash": nullStr(l.NameHash),
			"NodeKey": l.NodeKey, "NodePassphrase": nodePass, "NodePassphraseSignature": l.NodePassSig,
			"SignatureEmail": nullStr(l.SigEmail), "NameSignatureEmail": nullStr(l.NameSigEmail),
			"OwnedBy":           J{"Email": ownerEmail, "Organization": nil},
			"DirectPermissions": directPerms, "ThirdParty": false, "Sdk": true,
		},
		"Sharing": sharing, "Membership": membership, "Folder": nil, "File": nil, "Album": nil,
	}
	if l.Type == linkFolder {
		out["Folder"] = J{"NodeHashKey": nullStr(l.HashKey), "XAttr": nullStr(l.XAttr), "IsImported": false}
		return out, nil
	}
	var total int64
	if b != nil {
		total = b.totalSize[l.ID]
	} else if err := q.QueryRow(`SELECT COALESCE(SUM(size),0) FROM revisions WHERE link_id=? AND state IN (1,2)`, l.ID).Scan(&total); err != nil {
		return nil, err
	}
	file := J{
		"ActiveRevision": nil, "TotalEncryptedSize": total,
		"ContentKeyPacket": l.ContentKeyPacket.String, "MediaType": nullStr(l.MIME),
		"ContentKeyPacketSignature": nullStr(l.ContentKeySig),
	}
	if l.ActiveRevisionID.Valid {
		var rev *revision
		var thumbs []J
		if b != nil {
			if rev = b.revisions[l.ActiveRevisionID.String]; rev == nil || rev.LinkID != l.ID {
				return nil, errNotFound
			}
			if thumbs = b.thumbs[rev.ID]; thumbs == nil {
				thumbs = []J{}
			}
		} else {
			if rev, err = getRevision(q, l.ID, l.ActiveRevisionID.String); err != nil {
				return nil, err
			}
			if thumbs, err = s.thumbnailsJSON(q, rev.ID, "EncryptedSize"); err != nil {
				return nil, err
			}
		}
		file["ActiveRevision"] = J{
			"RevisionID": rev.ID, "CreateTime": rev.Created, "EncryptedSize": rev.Size,
			"ChecksumVerified": rev.ChecksumVerified, "ManifestSignature": nullStr(rev.ManifestSig),
			"XAttr": nullStr(rev.XAttr), "Thumbnails": thumbs, "SignatureEmail": nullStr(rev.SigEmail),
			"IsImported": false, "ThirdParty": false, "Sdk": true, "Photo": nil,
		}
	}
	out["File"] = file
	return out, nil
}

func (s *Server) volumeJSON(q querier, id string) (J, error) {
	var shareID string
	var state, locked int
	var created, modified int64
	if err := q.QueryRow(`SELECT state, locked, share_id, created, modified FROM volumes WHERE id=?`, id).
		Scan(&state, &locked, &shareID, &created, &modified); err != nil {
		return nil, err
	}
	if state == 1 && locked == 1 {
		state = volumeStateLocked // locked_volumes.go
	}
	var linkID string
	if err := q.QueryRow(`SELECT link_id FROM shares WHERE id=?`, shareID).Scan(&linkID); err != nil {
		return nil, err
	}
	used, maxSpace, err := s.volumeSpace(q, id)
	if err != nil {
		return nil, err
	}
	return J{
		"ID": id, "VolumeID": id, "CreationTime": created, "CreateTime": created, "ModifyTime": modified,
		"MaxSpace": maxSpace, "UsedSpace": used, "DownloadedBytes": 0, "UploadedBytes": used,
		"State": state, "Type": volumeType(q, id), "RestoreStatus": nil,
		"Share": J{"ShareID": shareID, "ID": shareID, "LinkID": linkID},
	}, nil
}

// mainVolume returns the caller's active regular volume ID.
func (s *Server) mainVolume(q querier, userID string) (string, error) {
	var id string
	err := q.QueryRow(`SELECT id FROM volumes WHERE user_id=? AND state=1 AND locked=0 AND org_id='' AND id NOT IN (SELECT volume_id FROM photo_volumes) ORDER BY created LIMIT 1`, userID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errf(http.StatusUnprocessableEntity, codeNotExists, "Volume does not exist")
	}
	return id, err
}

func (s *Server) getMyFiles(c *ctx) (J, error) {
	volumeID, err := s.mainVolume(c.db(), c.userID)
	if err != nil {
		return nil, err
	}
	vol, err := s.volumeJSON(c.db(), volumeID)
	if err != nil {
		return nil, err
	}
	shareID := vol["Share"].(J)["ShareID"].(string)
	var creator, addressID, key, pass, passSig, linkID string
	if err := c.db().QueryRow(`SELECT creator, address_id, key, passphrase, passphrase_sig, link_id FROM shares WHERE id=?`, shareID).
		Scan(&creator, &addressID, &key, &pass, &passSig, &linkID); err != nil {
		return nil, err
	}
	root, err := getLink(c.db(), volumeID, linkID)
	if err != nil {
		return nil, err
	}
	email, err := s.primaryEmail(c.userID)
	if err != nil {
		return nil, err
	}
	rootJSON, err := s.linkJSON(c.db(), &access{userID: c.userID, volumeID: volumeID, owner: true}, root, email)
	if err != nil {
		return nil, err
	}
	return J{
		"Volume": J{"VolumeID": volumeID, "UsedSpace": vol["UsedSpace"]},
		"Share": J{
			"ShareID": shareID, "CreatorEmail": publicEmail(creator), "Key": key, "Passphrase": pass, "PassphraseSignature": passSig,
			"AddressID": addressID, "InviterSharePassphraseKeyPacketSignature": nil, "InviteeSharePassphraseSessionKeySignature": nil,
		},
		"Link": rootJSON,
	}, nil
}

func (s *Server) listVolumes(c *ctx) (J, error) {
	rows, err := c.db().Query(`SELECT id FROM volumes WHERE user_id=? AND state=1 AND locked=0 AND org_id='' ORDER BY created`, c.userID)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	vols := []J{}
	for _, id := range ids {
		v, err := s.volumeJSON(c.db(), id)
		if err != nil {
			return nil, err
		}
		vols = append(vols, v)
	}
	return J{"Volumes": vols}, nil
}

func (s *Server) getVolume(c *ctx) (J, error) {
	a, err := c.access()
	if err != nil {
		return nil, err
	}
	if err := a.ownerOnly(); err != nil {
		return nil, err
	}
	v, err := s.volumeJSON(c.db(), a.volumeID)
	return J{"Volume": v}, err
}

func (s *Server) createVolume(c *ctx) (J, error) {
	var req struct {
		AddressID, ShareKey, SharePassphrase, SharePassphraseSignature     string
		FolderName, FolderKey, FolderPassphrase, FolderPassphraseSignature string
		FolderHashKey                                                      string
		AddressKeyID                                                       *string
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.ShareKey == "" || req.SharePassphrase == "" || req.SharePassphraseSignature == "" || req.FolderName == "" ||
		req.FolderKey == "" || req.FolderPassphrase == "" || req.FolderPassphraseSignature == "" || req.FolderHashKey == "" {
		return nil, errBadInput
	}
	if err := s.requireDriveKeys(c, req.ShareKey, req.FolderKey); err != nil {
		return nil, err
	}
	var email, keyID string
	err := c.db().QueryRow(`SELECT a.email, k.id FROM addresses a JOIN address_keys k ON k.address_id=a.id AND k.is_primary=1
		WHERE a.id=? AND a.user_id=? ORDER BY k.key_version DESC LIMIT 1`, req.AddressID, c.userID).Scan(&email, &keyID)
	email = publicEmail(email)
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
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM volumes WHERE user_id=? AND state=1 AND locked=0 AND org_id='' AND id NOT IN (SELECT volume_id FROM photo_volumes)`, c.userID).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return errf(http.StatusUnprocessableEntity, codeAlreadyExists, "A volume is already active")
		}
		if _, err := tx.Exec(`INSERT INTO volumes(id,user_id,state,share_id,created,modified) VALUES(?,?,1,?,?,?)`,
			volumeID, c.userID, shareID, now, now); err != nil {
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

func (s *Server) shareJSON(q querier, userID, shareID string) (J, error) {
	var volumeID, linkID, creator, addressID, addressKeyID, key, pass, passSig, owner, volumeShareID, rootPass string
	var typ, linkType, volumeLocked int
	var created int64
	err := q.QueryRow(`SELECT s.volume_id, s.type, s.link_id, s.creator, s.address_id, s.address_key_id, s.key, s.passphrase,
		s.passphrase_sig, s.created, v.user_id, v.locked, v.share_id, l.type, l.node_passphrase FROM shares s JOIN volumes v ON v.id=s.volume_id
		JOIN links l ON l.id=s.link_id WHERE s.id=?`, shareID).Scan(&volumeID, &typ, &linkID, &creator, &addressID, &addressKeyID, &key, &pass,
		&passSig, &created, &owner, &volumeLocked, &volumeShareID, &linkType, &rootPass)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	var editorsCanShare bool
	if err := q.QueryRow(`SELECT editors_can_share FROM shares WHERE id=?`, shareID).Scan(&editorsCanShare); err != nil {
		return nil, err
	}
	// The owner is a member of their own shares too, as in Proton's API: the
	// iOS app refuses a main share without members.
	memberships := []J{ownerMembership(shareID, addressID, addressKeyID, creator, pass, created)}
	perms := permAdmin
	if owner != userID {
		// A member sees the share through their own address and key packet.
		var m member
		m, err = getMember(q, shareID, userID)
		if errors.Is(err, errNotFound) {
			return nil, s.noShareAccess(q, userID, volumeID)
		}
		if err != nil {
			return nil, err
		}
		if err := q.QueryRow(`SELECT id FROM address_keys WHERE address_id=? AND is_primary=1 ORDER BY key_version DESC LIMIT 1`, m.AddressID).Scan(&addressKeyID); err != nil {
			return nil, err
		}
		addressID, perms = m.AddressID, m.Permissions
		// The stored passphrase is encrypted to the owner; the member opens it
		// with the key packet the inviter made for them.
		pass = withExtraKeyPacket(pass, m.KeyPacket)
		memberships = []J{{
			"MemberID": m.ID, "ShareID": shareID, "AddressID": m.AddressID, "AddressKeyID": addressKeyID, "Inviter": m.InviterEmail,
			"Permissions": m.Permissions, "KeyPacket": m.KeyPacket, "KeyPacketSignature": m.KeyPacketSig,
			"SessionKeySignature": m.SessionKeySig, "State": 1, "CreateTime": m.Created, "ModifyTime": m.Created,
			"CreationTime": m.Created, "Unlockable": nil,
		}}
	}
	// A locked volume's shares are locked for their owner, who gets what
	// opens them with an old address key (locked_volumes.go). A photo share
	// that is not its photos volume's own came from a restored volume.
	locked := volumeLocked == 1 && owner == userID
	possibleKeyPackets, rootLinkRecovery := []J{}, any(nil)
	if locked {
		if kp := shareKeyPackets(pass); kp != "" {
			possibleKeyPackets = []J{{"KeyPacket": kp}}
		}
		rootLinkRecovery = rootPass
	}
	vType, state := volumeType(q, volumeID), shareStateActive
	if typ == shareTypePhotos && vType == volumeTypePhotos && shareID != volumeShareID {
		state = shareStateRestored
	}
	return J{
		"ShareID": shareID, "VolumeID": volumeID, "Type": typ, "State": state, "VolumeType": vType, "Creator": publicEmail(creator),
		"Locked": locked, "CreateTime": created, "ModifyTime": created, "CreationTime": created, "LinkID": linkID,
		"PermissionsMask": perms, "LinkType": linkType, "Flags": map[bool]int{true: 1, false: 0}[typ == 1], "BlockSize": 4 << 20,
		"VolumeSoftDeleted": false, "Key": key, "Passphrase": pass, "PassphraseSignature": passSig,
		"AddressID": addressID, "AddressKeyID": addressKeyID, "Memberships": memberships, "PossibleKeyPackets": possibleKeyPackets,
		"RootLinkRecoveryPassphrase": rootLinkRecovery, "EditorsCanShare": editorsCanShare,
	}, nil
}

// ownerMembership is the owner's own membership of a share. Its key packet
// is the one in the share passphrase, which is encrypted to the owner's
// address key; the ID is derived from the share, since owners have no row
// in members.
func ownerMembership(shareID, addressID, addressKeyID, creator, passphrase string, created int64) J {
	var keyPacket any
	if msg, err := crypto.NewPGPMessageFromArmored(passphrase); err == nil {
		if split, err := msg.SplitMessage(); err == nil {
			keyPacket = base64.StdEncoding.EncodeToString(split.GetBinaryKeyPacket())
		}
	}
	return J{
		"MemberID": "owner-" + shareID, "ShareID": shareID, "AddressID": addressID, "AddressKeyID": addressKeyID, "Inviter": creator,
		"Permissions": permAdmin, "KeyPacket": keyPacket, "KeyPacketSignature": nil, "SessionKeySignature": nil, "State": 1,
		"CreateTime": created, "ModifyTime": created, "CreationTime": created, "Unlockable": true,
	}
}

// holderMembershipJSON is the membership block on the root folder of an
// organization's shared drive for the administrator who holds it: the
// share passphrase as it is, encrypted to their own address key.
func (s *Server) holderMembershipJSON(q querier, shareID string) (J, error) {
	var addressID, key, pass, passSig, creator string
	var created int64
	if err := q.QueryRow(`SELECT address_id, key, passphrase, passphrase_sig, creator, created FROM shares WHERE id=?`, shareID).
		Scan(&addressID, &key, &pass, &passSig, &creator, &created); err != nil {
		return nil, err
	}
	owner := ownerMembership(shareID, addressID, "", creator, pass, created)
	return J{
		"ShareID": shareID, "MembershipID": owner["MemberID"], "AddressID": addressID, "Permissions": permAdmin,
		"InviteTime": created, "InviterEmail": creator, "MemberSharePassphraseKeyPacket": owner["KeyPacket"],
		"InviterSharePassphraseKeyPacketSignature": nil, "InviteeSharePassphraseSessionKeySignature": nil,
		"SharePassphrase": pass, "SharePassphraseSignature": passSig, "ShareCreatorEmail": creator, "ShareKey": key,
	}, nil
}

// noShareAccess is the error for a share of volumeID that userID is not a
// member of. Someone who reaches part of that volume through another share,
// or has an invitation waiting there, is told they are not allowed (2011),
// as Proton does: the web app then asks user-link-access how they reach the
// item, which opens a link to the owner's view of it (/{share}/folder/{link})
// through their own share, or accepts their invitation. Anyone else does not
// learn that the share exists.
func (s *Server) noShareAccess(q querier, userID, volumeID string) error {
	var n int
	if err := q.QueryRow(`SELECT (SELECT COUNT(*) FROM members m JOIN shares s ON s.id=m.share_id WHERE s.volume_id=?1 AND m.user_id=?2)
		+ (SELECT COUNT(*) FROM invitations i JOIN shares s ON s.id=i.share_id WHERE s.volume_id=?1 AND i.invitee_user_id=?2)`, volumeID, userID).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return errNotFound
	}
	return errf(http.StatusUnprocessableEntity, codeNotAllowed, "You do not have access to this share")
}

func (s *Server) getShare(c *ctx) (J, error) {
	return s.shareJSON(c.db(), c.userID, c.r.PathValue("shareID"))
}

func (s *Server) listShares(c *ctx) (J, error) {
	// ShareType filters to one kind (1 main, 2 standard, 3 device, 4 photos);
	// Windows and Android look up their device and main shares this way.
	// The shares of an organization's shared drives are not listed: clients
	// take the one main share here to be "My files", and find shared drives
	// through /drive/organization/volumes.
	// ShowAll=1 (the web app) adds the main, device and photo shares of
	// locked volumes, after the others, with Locked true (locked_volumes.go).
	q, args := `SELECT s.id FROM shares s JOIN volumes v ON v.id=s.volume_id WHERE v.user_id=? AND v.state=1 AND v.org_id=''`, []any{c.userID}
	if c.r.URL.Query().Get("ShowAll") == "1" {
		q += ` AND (v.locked=0 OR s.type IN (1,3,4))`
	} else {
		q += ` AND v.locked=0`
	}
	if t := c.r.URL.Query().Get("ShareType"); t != "" {
		n, err := strconv.Atoi(t)
		if err != nil {
			return nil, errBadInput
		}
		q, args = q+` AND s.type=?`, append(args, n)
	}
	rows, err := c.db().Query(q+` ORDER BY v.locked, s.created`, args...)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []J{}
	for _, id := range ids {
		sh, err := s.shareJSON(c.db(), c.userID, id)
		if err != nil {
			return nil, err
		}
		out = append(out, sh)
	}
	return J{"Shares": out}, nil
}

type linkIDsReq struct{ LinkIDs []string }

func (c *ctx) linkIDs() ([]string, error) {
	var req linkIDsReq
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if len(req.LinkIDs) == 0 || len(req.LinkIDs) > maxBatch {
		return nil, errBadInput
	}
	return req.LinkIDs, nil
}

func (s *Server) loadLinks(c *ctx) (J, error) {
	a, err := c.access()
	if err != nil {
		return nil, err
	}
	volumeID := a.volumeID
	ids, err := c.linkIDs()
	if err != nil {
		return nil, err
	}
	email, err := s.ownerEmail(c.db(), volumeID)
	if err != nil {
		return nil, err
	}
	batch, err := loadLinkBatch(c.db(), volumeID, ids)
	if err != nil {
		return nil, err
	}
	out := []J{}
	for _, id := range ids {
		l := batch.links[id]
		if l == nil {
			continue // unknown links are left out, not reported as an error
		}
		if !a.owner {
			// Owners may read every link of the volume (the batch holds
			// only those); members need rights on the link.
			if err := a.need(c.db(), id, permRead); errors.Is(err, errNotFound) {
				continue
			} else if err != nil {
				return nil, err
			}
		}
		if l.State == stateDraft {
			continue // clients reject draft nodes in link details
		}
		j, err := s.linkJSONFrom(c.db(), a, l, email, batch)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return J{"Links": out}, nil
}

func (s *Server) listChildren(c *ctx) (J, error) {
	a, err := c.access()
	if err != nil {
		return nil, err
	}
	volumeID := a.volumeID
	parent, err := a.link(c.db(), c.r.PathValue("linkID"), permRead)
	if err != nil {
		return nil, err
	}
	if parent.Type != linkFolder {
		return nil, errBadInput
	}
	q := c.r.URL.Query()
	var after int64
	if a := q.Get("AnchorID"); a != "" {
		if err := c.db().QueryRow(`SELECT seq FROM links WHERE volume_id=? AND id=?`, volumeID, a).Scan(&after); err != nil {
			return nil, errBadInput
		}
	}
	sqlq := `SELECT id FROM links WHERE volume_id=? AND parent_id=? AND state=1 AND seq>?`
	if q.Get("FoldersOnly") == "1" {
		sqlq += ` AND type=1`
	}
	rows, err := c.db().Query(sqlq+` ORDER BY seq LIMIT ?`, volumeID, parent.ID, after, childrenPageSize+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	more := len(ids) > childrenPageSize
	var anchor any
	if more {
		ids = ids[:childrenPageSize]
		anchor = ids[len(ids)-1]
	}
	return J{"LinkIDs": ids, "AnchorID": anchor, "More": more}, rows.Err()
}

// conflict reports a name hash that is already taken in the parent folder.
func nameConflict(q querier, volumeID, parentID, hash, exceptID string) error {
	l, err := scanLink(q.QueryRow(`SELECT `+linkCols+` FROM links WHERE volume_id=? AND parent_id=? AND name_hash=? AND state IN (0,1) AND id<>? LIMIT 1`,
		volumeID, parentID, hash, exceptID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	details := J{"ConflictLinkID": l.ID}
	if l.State == stateDraft {
		var revID string
		q.QueryRow(`SELECT id FROM revisions WHERE link_id=? AND state=0 LIMIT 1`, l.ID).Scan(&revID)
		details["ConflictDraftRevisionID"] = revID
		details["ConflictDraftClientUID"] = nullStr(l.ClientUID)
	} else if l.ActiveRevisionID.Valid {
		details["ConflictRevisionID"] = l.ActiveRevisionID.String
	}
	return &apiError{Status: http.StatusUnprocessableEntity, Code: codeAlreadyExists,
		Message: "A file or folder with that name already exists", Details: details}
}

// activeFolder loads a parent folder that new children may be added to.
func activeFolder(q querier, volumeID, id string) (*link, error) {
	p, err := getLink(q, volumeID, id)
	if err != nil {
		return nil, err
	}
	if (p.Type != linkFolder && p.Type != linkAlbum) || p.State != stateActive {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "The parent folder is not available")
	}
	return p, nil
}

func (s *Server) createFolder(c *ctx) (J, error) {
	a, err := c.access()
	if err != nil {
		return nil, err
	}
	volumeID := a.volumeID
	var req struct {
		ParentLinkID, NodeKey, NodeHashKey, NodePassphrase, NodePassphraseSignature, Name, Hash string
		SignatureEmail, XAttr                                                                   *string
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.NodeKey == "" || req.NodeHashKey == "" || req.NodePassphrase == "" || req.NodePassphraseSignature == "" || req.Name == "" || req.Hash == "" {
		return nil, errBadInput
	}
	if err := s.requireDriveKeysIn(c, volumeID, req.NodeKey); err != nil {
		return nil, err
	}
	id, now := store.NewID(), store.Now()
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if err := a.need(tx, req.ParentLinkID, permWrite); err != nil {
			return err
		}
		if _, err := activeFolder(tx, volumeID, req.ParentLinkID); err != nil {
			return err
		}
		if err := nameConflict(tx, volumeID, req.ParentLinkID, req.Hash, ""); err != nil {
			return err
		}
		if err := s.checkFolderLimits(c.Context(), tx, volumeID, req.ParentLinkID, "", 0); err != nil {
			return err
		}
		if err := s.checkLinkCap(tx, volumeID, 1); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO links(id,volume_id,parent_id,type,state,name,name_hash,node_key,node_passphrase,node_passphrase_sig,
			signature_email,name_signature_email,node_hash_key,xattr,created,modified) VALUES(?,?,?,1,1,?,?,?,?,?,?,?,?,?,?,?)`,
			id, volumeID, req.ParentLinkID, req.Name, req.Hash, req.NodeKey, req.NodePassphrase, req.NodePassphraseSignature,
			optStr(req.SignatureEmail), optStr(req.SignatureEmail), req.NodeHashKey, optStr(req.XAttr), now, now); err != nil {
			return err
		}
		if err := addEvent(tx, volumeID, evCreate, &link{ID: id, ParentID: sql.NullString{String: req.ParentLinkID, Valid: true}, State: stateActive}); err != nil {
			return err
		}
		return addActivity(tx, volumeID, activity{Action: actFolderCreate, Actor: c.userID, LinkID: id, ParentID: req.ParentLinkID, LinkType: linkFolder})
	})
	if err != nil {
		return nil, err
	}
	return J{"Folder": J{"ID": id}}, nil
}

func (s *Server) renameLink(c *ctx) (J, error) {
	a, err := c.access()
	if err != nil {
		return nil, err
	}
	volumeID := a.volumeID
	var req struct {
		Name                                             string
		Hash, OriginalHash, NameSignatureEmail, MIMEType *string
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.Name == "" {
		return nil, errBadInput
	}
	return J{}, s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		l, err := a.link(tx, c.r.PathValue("linkID"), permWrite)
		if err != nil {
			return err
		}
		if l.ParentID.Valid {
			if req.Hash == nil || *req.Hash == "" {
				return errBadInput
			}
			if req.OriginalHash == nil || *req.OriginalHash != l.NameHash.String {
				return errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "The item was changed in the meantime")
			}
			if err := nameConflict(tx, volumeID, l.ParentID.String, *req.Hash, l.ID); err != nil {
				return err
			}
		}
		mime := l.MIME
		if req.MIMEType != nil && *req.MIMEType != "" && l.Type == linkFile {
			mime = sql.NullString{String: *req.MIMEType, Valid: true}
		}
		if _, err := tx.Exec(`UPDATE links SET name=?, name_hash=?, name_signature_email=?, mime=?, modified=? WHERE id=?`,
			req.Name, optStr(req.Hash), optStr(req.NameSignatureEmail), nullStr(mime), store.Now(), l.ID); err != nil {
			return err
		}
		if err := addEvent(tx, volumeID, evUpdateMeta, l); err != nil {
			return err
		}
		return linkActivity(tx, volumeID, c.userID, actRename, l)
	})
}

func (s *Server) moveLink(c *ctx) (J, error) {
	a, err := c.access()
	if err != nil {
		return nil, err
	}
	volumeID := a.volumeID
	var req struct {
		ParentLinkID, NodePassphrase, Name, Hash, OriginalHash      string
		NodePassphraseSignature, SignatureEmail, NameSignatureEmail *string
		// ContentHash comes for photos only: the content hash re-keyed with the new parent's hash key.
		ContentHash *string
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.ParentLinkID == "" || req.NodePassphrase == "" || req.Name == "" || req.Hash == "" {
		return nil, errBadInput
	}
	return J{}, s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		l, err := a.link(tx, c.r.PathValue("linkID"), permWrite)
		if err != nil {
			return err
		}
		if !l.ParentID.Valid || a.roots[l.ID] != 0 {
			return errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "This folder cannot be moved")
		}
		// Taking an item out of its folder needs write access there too.
		if err := a.need(tx, l.ParentID.String, permWrite); err != nil {
			return err
		}
		if err := a.need(tx, req.ParentLinkID, permWrite); err != nil {
			return err
		}
		// The legacy share route sends no OriginalHash; the v2 route does.
		if req.OriginalHash != "" && req.OriginalHash != l.NameHash.String {
			return errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "The item was changed in the meantime")
		}
		if _, err := activeFolder(tx, volumeID, req.ParentLinkID); err != nil {
			return err
		}
		// A folder cannot be moved into itself or one of its descendants.
		for cur := req.ParentLinkID; cur != ""; {
			if cur == l.ID {
				return errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "A folder cannot be moved into itself")
			}
			var parent sql.NullString
			if err := tx.QueryRow(`SELECT parent_id FROM links WHERE volume_id=? AND id=?`, volumeID, cur).Scan(&parent); err != nil {
				return err
			}
			cur = parent.String
		}
		if err := nameConflict(tx, volumeID, req.ParentLinkID, req.Hash, l.ID); err != nil {
			return err
		}
		height, err := store.SubtreeHeight(c.Context(), tx, volumeID, l.ID)
		if err != nil {
			return err
		}
		if err := s.checkFolderLimits(c.Context(), tx, volumeID, req.ParentLinkID, l.ID, height); err != nil {
			return err
		}
		// The passphrase signature and its signer stay as they were unless the client replaces them.
		sig, sigEmail, nameSigEmail := l.NodePassSig, nullStr(l.SigEmail), nullStr(l.NameSigEmail)
		if req.NodePassphraseSignature != nil && *req.NodePassphraseSignature != "" {
			sig = *req.NodePassphraseSignature
		}
		if req.SignatureEmail != nil && *req.SignatureEmail != "" {
			sigEmail = *req.SignatureEmail
		}
		if req.NameSignatureEmail != nil && *req.NameSignatureEmail != "" {
			nameSigEmail = *req.NameSignatureEmail
		}
		if _, err := tx.Exec(`UPDATE links SET parent_id=?, node_passphrase=?, node_passphrase_sig=?, signature_email=?, name=?,
			name_signature_email=?, name_hash=?, modified=? WHERE id=?`,
			req.ParentLinkID, req.NodePassphrase, sig, sigEmail, req.Name, nameSigEmail, req.Hash, store.Now(), l.ID); err != nil {
			return err
		}
		// A photo's content hash is keyed with its parent's hash key, so the client re-keys it on a move.
		if req.ContentHash != nil && *req.ContentHash != "" {
			if _, err := tx.Exec(`UPDATE photos SET content_hash=? WHERE link_id=?`, *req.ContentHash, l.ID); err != nil {
				return err
			}
		}
		// Clients drop the node from the old folder on the delete event of the old parent.
		if err := addEvent(tx, volumeID, evUpdateMeta, &link{ID: l.ID, ParentID: sql.NullString{String: req.ParentLinkID, Valid: true}, State: l.State}); err != nil {
			return err
		}
		return addActivity(tx, volumeID, activity{Action: actMove, Actor: c.userID, LinkID: l.ID, ParentID: req.ParentLinkID,
			FromParentID: l.ParentID.String, LinkType: l.Type})
	})
}

func (s *Server) checkAvailableHashes(c *ctx) (J, error) {
	a, err := c.access()
	if err != nil {
		return nil, err
	}
	volumeID := a.volumeID
	var req struct {
		Hashes    []string
		ClientUID []string
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if len(req.Hashes) > maxBatch {
		return nil, errBadInput
	}
	parent, err := a.link(c.db(), c.r.PathValue("linkID"), permRead)
	if err != nil {
		return nil, err
	}
	own := map[string]bool{}
	for _, u := range req.ClientUID {
		own[u] = true
	}
	available, pending := []string{}, []J{}
	for _, h := range req.Hashes {
		var id string
		var state int
		var clientUID sql.NullString
		err := c.db().QueryRow(`SELECT id, state, client_uid FROM links WHERE volume_id=? AND parent_id=? AND name_hash=? AND state IN (0,1) LIMIT 1`,
			volumeID, parent.ID, h).Scan(&id, &state, &clientUID)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			available = append(available, h)
		case err != nil:
			return nil, err
		case state == stateDraft && clientUID.Valid && own[clientUID.String]:
			// The caller's own unfinished upload: reported so it can resume or delete it.
			var revID string
			c.db().QueryRow(`SELECT id FROM revisions WHERE link_id=? AND state=0 LIMIT 1`, id).Scan(&revID)
			pending = append(pending, J{"Hash": h, "RevisionID": revID, "LinkID": id, "ClientUID": nullStr(clientUID)})
		}
		// Anyone else's draft counts as used.
	}
	return J{"AvailableHashes": available, "PendingHashes": pending}, nil
}

// descendants returns the IDs of a link and everything below it.
func descendants(q querier, volumeID, id string) ([]string, error) {
	rows, err := q.Query(`WITH RECURSIVE t(id) AS (SELECT ?2 UNION ALL SELECT l.id FROM links l JOIN t ON l.parent_id=t.id WHERE l.volume_id=?1)
		SELECT id FROM t`, volumeID, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var x string
		if err := rows.Scan(&x); err != nil {
			return nil, err
		}
		ids = append(ids, x)
	}
	return ids, rows.Err()
}

func (s *Server) folderSize(c *ctx) (J, error) {
	a, err := c.access()
	if err != nil {
		return nil, err
	}
	volumeID := a.volumeID
	l, err := a.link(c.db(), c.r.PathValue("linkID"), permRead)
	if err != nil {
		return nil, err
	}
	ids, err := descendants(c.db(), volumeID, l.ID)
	if err != nil {
		return nil, err
	}
	var size int64
	for _, id := range ids[1:] {
		var n int64
		if err := c.db().QueryRow(`SELECT COALESCE(SUM(r.size),0) FROM revisions r JOIN links l ON l.active_revision_id=r.id WHERE l.id=? AND l.state=1`, id).Scan(&n); err != nil {
			return nil, err
		}
		size += n
	}
	return J{"DescendentsSize": size, "DescendentsCount": len(ids) - 1}, nil
}

// perLink applies fn to each link and reports one result per link.
func (s *Server) perLink(c *ctx, want int, fn func(tx *sql.Tx, volumeID string, l *link) error) (J, error) {
	return s.perLinkSettled(c, want, fn, nil)
}

// perLinkSettled is perLink with settle, when not nil, told how each link
// went once its transaction is over; what it returns is that link's result.
func (s *Server) perLinkSettled(c *ctx, want int, fn func(tx *sql.Tx, volumeID string, l *link) error,
	settle func(id string, err error) error) (J, error) {
	a, err := c.access()
	if err != nil {
		return nil, err
	}
	volumeID := a.volumeID
	ids, err := c.linkIDs()
	if err != nil {
		return nil, err
	}
	responses := []J{}
	for _, id := range ids {
		err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
			l, err := a.link(tx, id, want)
			if err != nil {
				return err
			}
			if want == permAdmin {
				if err := a.ownerOnly(); err != nil {
					return err
				}
			}
			// The folder a member was given cannot be removed by that member.
			if a.roots[l.ID] != 0 {
				return errf(422, codeNotAllowed, "Only the owner can remove a shared folder")
			}
			return fn(tx, volumeID, l)
		})
		if settle != nil {
			err = settle(id, err)
		}
		resp := J{"Code": codeOK}
		if err != nil {
			var ae *apiError
			if !errors.As(err, &ae) {
				return nil, err
			}
			resp = J{"Code": ae.Code, "Error": ae.Message}
		}
		responses = append(responses, J{"LinkID": id, "Response": resp})
	}
	s.removeOrphanBlocks()
	return J{"Code": codeOKMany, "Responses": responses}, nil
}

func (s *Server) trashLinks(c *ctx) (J, error) {
	return s.perLink(c, permWrite, func(tx *sql.Tx, volumeID string, l *link) error {
		if !l.ParentID.Valid {
			return errf(422, codeInvalidRequirements, "The root folder cannot be trashed")
		}
		if l.State != stateActive {
			return errf(422, codeInvalidRequirements, "The item is not active")
		}
		now := store.Now()
		if _, err := tx.Exec(`UPDATE links SET state=2, trashed=?, modified=? WHERE id=?`, now, now, l.ID); err != nil {
			return err
		}
		l.State = stateTrashed
		if err := addEvent(tx, volumeID, evUpdateMeta, l); err != nil {
			return err
		}
		if err := notifySharedItemMembers(tx, volumeID, l.ID); err != nil {
			return err
		}
		return linkActivity(tx, volumeID, c.userID, actTrash, l)
	})
}

func (s *Server) restoreLinks(c *ctx) (J, error) {
	// An item trashed before its folder is in the trash beside it. Restored
	// together, the folder must come back first, whatever order the items
	// were selected in: an item only goes back where no folder above it is
	// still in the trash. So the items are restored from the top of the
	// tree down, and the results put back in the order they were asked for.
	a, err := c.access()
	if err != nil {
		return nil, err
	}
	ids, err := c.linkIDs()
	if err != nil {
		return nil, err
	}
	depth := make([]int, len(ids))
	order := make([]int, len(ids))
	for i, id := range ids {
		order[i] = i
		if err := c.db().QueryRow(`WITH RECURSIVE up(id, d) AS (SELECT ?2, 0 UNION ALL
			SELECT l.parent_id, up.d+1 FROM links l JOIN up ON l.id=up.id WHERE l.volume_id=?1 AND l.parent_id IS NOT NULL AND up.d<1000)
			SELECT MAX(d) FROM up`, a.volumeID, id).Scan(&depth[i]); err != nil {
			return nil, err
		}
	}
	slices.SortStableFunc(order, func(x, y int) int { return cmp.Compare(depth[x], depth[y]) })
	sorted := make([]string, len(ids))
	for k, i := range order {
		sorted[k] = ids[i]
	}
	body, err := json.Marshal(linkIDsReq{LinkIDs: sorted})
	if err != nil {
		return nil, err
	}
	c.r.Body = io.NopCloser(bytes.NewReader(body))
	res, err := s.perLink(c, permAdmin, func(tx *sql.Tx, volumeID string, l *link) error {
		if l.State != stateTrashed {
			return errf(422, codeInvalidRequirements, "The item is not in the trash")
		}
		if _, err := activeFolder(tx, volumeID, l.ParentID.String); err != nil {
			return err
		}
		// A folder further up still in the trash would hide the item: it
		// would leave the trash without showing up anywhere.
		for cur, depth := l.ParentID.String, 0; cur != "" && depth < 1000; depth++ {
			var parent sql.NullString
			var state int
			if err := tx.QueryRow(`SELECT parent_id, state FROM links WHERE volume_id=? AND id=?`, volumeID, cur).Scan(&parent, &state); err != nil {
				return err
			}
			if state == stateTrashed {
				return errf(422, codeInvalidRequirements, "The parent folder is not available")
			}
			cur = parent.String
		}
		if err := nameConflict(tx, volumeID, l.ParentID.String, l.NameHash.String, l.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE links SET state=1, trashed=NULL, modified=? WHERE id=?`, store.Now(), l.ID); err != nil {
			return err
		}
		l.State = stateActive
		if err := addEvent(tx, volumeID, evUpdateMeta, l); err != nil {
			return err
		}
		if err := notifySharedItemMembers(tx, volumeID, l.ID); err != nil {
			return err
		}
		return linkActivity(tx, volumeID, c.userID, actRestore, l)
	})
	if err != nil {
		return nil, err
	}
	done := res["Responses"].([]J)
	inOrder := make([]J, len(done))
	for k, i := range order {
		inOrder[i] = done[k]
	}
	res["Responses"] = inOrder
	return res, nil
}

// deleteTree permanently removes a link, its descendants and their revisions.
// The block files are removed afterwards by removeOrphanBlocks.
func deleteTree(tx *sql.Tx, volumeID string, l *link) error {
	// A legal hold keeps everything but unfinished uploads (org_holds.go).
	if l.State != stateDraft {
		if err := refuseIfVolumeHeld(tx, volumeID); err != nil {
			return err
		}
	}
	ids, err := descendants(tx, volumeID, l.ID)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := tx.Exec(detachBlocks+`revision_id IN (SELECT id FROM revisions WHERE link_id=?)`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM revisions WHERE link_id=?`, id); err != nil {
			return err
		}
		if err := deleteSharesOf(tx, volumeID, id); err != nil {
			return err
		}
		// The link first: on Postgres the relay holds it (FOR SHARE) while
		// it stores a document's updates or commit, so this waits for those
		// and the next statement, which reads anew, removes them too.
		if _, err := tx.Exec(`DELETE FROM links WHERE volume_id=? AND id=?`, volumeID, id); err != nil {
			return err
		}
		if err := deleteDocumentData(tx, volumeID, id); err != nil {
			return err
		}
	}
	return addEvent(tx, volumeID, evDelete, l)
}

// detachBlocks starts a statement that detaches blocks from their revision,
// marking them for removeOrphanBlocks: revision_id becomes empty. blocks has
// UNIQUE(revision_id, kind, idx), so idx becomes -rowid, unique to the row and
// never a real index (those start at 1 and thumbnail types at 0): detaching
// two blocks with the same kind and index, in one statement or while an
// earlier detached block is still waiting for removal, must not collide.
// Postgres tables have a rowid column too (see the schema, internal/store/migrations).
const detachBlocks = `UPDATE blocks SET revision_id='', idx=-rowid WHERE `

// removeOrphanBlocks deletes the stored data of blocks whose revision is gone.
func (s *Server) removeOrphanBlocks() {
	rows, err := s.st.SystemQ("clean-up of abandoned uploads").Query(`SELECT id, storage_key FROM blocks WHERE revision_id=''`)
	if err != nil {
		s.log.Error("list orphan blocks", "err", err)
		return
	}
	var ids, keys []string
	for rows.Next() {
		var id, key string
		if err := rows.Scan(&id, &key); err != nil {
			rows.Close()
			s.log.Error("list orphan blocks", "err", err)
			return
		}
		ids, keys = append(ids, id), append(keys, blockKey(id, key))
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		s.log.Error("list orphan blocks", "err", err)
		return
	}
	for i, id := range ids {
		if err := s.blocks.Delete(context.Background(), keys[i]); err != nil {
			s.log.Error("remove block", "id", id, "err", err)
			continue
		}
		s.st.SystemQ("clean-up of abandoned uploads").Exec(`DELETE FROM blocks WHERE id=?`, id)
	}
}

func (s *Server) deleteTrashedLinks(c *ctx) (J, error) {
	// An item trashed before its folder is listed in the trash beside it, so
	// both can be asked for at once. Deleting the folder deletes the item
	// with it: when the item's turn comes it is gone, and it counts as
	// deleted rather than as missing.
	gone := map[string]bool{}
	var below []string
	return s.perLinkSettled(c, permAdmin, func(tx *sql.Tx, volumeID string, l *link) error {
		if l.State != stateTrashed {
			return errf(422, codeInvalidRequirements, "The item is not in the trash")
		}
		ids, err := descendants(tx, volumeID, l.ID)
		if err != nil {
			return err
		}
		below = ids
		if err := deleteTree(tx, volumeID, l); err != nil {
			return err
		}
		return linkActivity(tx, volumeID, c.userID, actDelete, l)
	}, func(id string, err error) error {
		switch {
		case err == nil:
			for _, x := range below {
				gone[x] = true
			}
		case errors.Is(err, errNotFound) && gone[id]:
			return nil
		}
		return err
	})
}

// deleteDraftLinks removes unfinished uploads.
func (s *Server) deleteDraftLinks(c *ctx) (J, error) {
	return s.perLink(c, permWrite, func(tx *sql.Tx, volumeID string, l *link) error {
		if l.State != stateDraft {
			return errf(422, codeInvalidRequirements, "Only unfinished uploads can be deleted this way")
		}
		// A visitor of a public link removes only the uploads their own
		// link session started, not the owner's or other people's.
		if c.publicURL != "" {
			var n int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM public_created WHERE link_id=? AND uid=?`, l.ID, c.uid).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				return errf(422, codeNotAllowed, "Only items you created can be removed this way")
			}
		}
		return deleteTree(tx, volumeID, l)
	})
}

func (s *Server) listTrash(c *ctx) (J, error) {
	a, err := c.access()
	if err != nil {
		return nil, err
	}
	if err := a.ownerOnly(); err != nil {
		return nil, err
	}
	volumeID := a.volumeID
	q := c.r.URL.Query()
	page, _ := strconv.Atoi(q.Get("Page"))
	size, _ := strconv.Atoi(q.Get("PageSize"))
	if size <= 0 {
		size, _ = strconv.Atoi(q.Get("pageSize")) // the C# SDK's spelling
	}
	if size <= 0 {
		size = childrenPageSize
	}
	if size > maxBatch {
		size = maxBatch
	}
	if page < 0 {
		page = 0
	}
	rows, err := c.db().Query(`SELECT id, parent_id FROM links WHERE volume_id=? AND state=2 ORDER BY seq LIMIT ? OFFSET ?`, volumeID, size, page*size)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids, parents := []string{}, []string{}
	for rows.Next() {
		var id, parent string
		if err := rows.Scan(&id, &parent); err != nil {
			return nil, err
		}
		ids, parents = append(ids, id), append(parents, parent)
	}
	trash := []J{}
	if len(ids) > 0 {
		var shareID string
		if err := c.db().QueryRow(`SELECT share_id FROM volumes WHERE id=?`, volumeID).Scan(&shareID); err != nil {
			return nil, err
		}
		trash = append(trash, J{"ShareID": shareID, "LinkIDs": ids, "ParentIDs": parents})
	}
	return J{"Trash": trash}, rows.Err()
}

func (s *Server) emptyTrash(c *ctx) (J, error) {
	a, err := c.access()
	if err != nil {
		return nil, err
	}
	if err := a.ownerOnly(); err != nil {
		return nil, err
	}
	volumeID := a.volumeID
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT `+linkCols+` FROM links WHERE volume_id=? AND state=2`, volumeID)
		if err != nil {
			return err
		}
		var links []*link
		for rows.Next() {
			l, err := scanLink(rows)
			if err != nil {
				rows.Close()
				return err
			}
			links = append(links, l)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, l := range links {
			// A trashed item inside another trashed folder is already gone by now.
			if _, err := getLink(tx, volumeID, l.ID); errors.Is(err, errNotFound) {
				continue
			}
			if err := deleteTree(tx, volumeID, l); err != nil {
				return err
			}
			if err := linkActivity(tx, volumeID, c.userID, actDelete, l); err != nil {
				return err
			}
		}
		return nil
	})
	s.removeOrphanBlocks()
	return J{}, err
}

func (s *Server) latestEvent(c *ctx) (J, error) {
	a, err := c.access()
	if err != nil {
		return nil, err
	}
	volumeID := a.volumeID
	var id int64
	if err := c.db().QueryRow(`SELECT COALESCE(MAX(id),0) FROM events WHERE volume_id=?`, volumeID).Scan(&id); err != nil {
		return nil, err
	}
	return J{"EventID": strconv.FormatInt(id, 10)}, nil
}

// listEventsV1 is the older event route used by the Windows and Android
// apps. It carries the full link in each event and numeric More and Refresh.
func (s *Server) listEventsV1(c *ctx) (J, error) {
	res, err := s.legacyEvents(c, "")
	if errors.Is(err, errNotFound) && wasInVolume(s.st.SystemQ("lost shared volume"), c.tenantID, c.userID, c.r.PathValue("volumeID")) {
		// iOS drops a shared volume's event loop on 2011 (no membership
		// left) and would keep polling it on 2501. The caller already had
		// the volume's random ID, so naming the reason reveals nothing new.
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "You are no longer a member of any share in this volume")
	}
	return res, err
}

// wasInVolume reports whether an active volume with this ID is one the
// caller may be told about: their own tenant's, or one they were invited to
// or removed from (the activity log names them). Any other volume, such as
// another organization's, counts as missing.
func wasInVolume(q querier, tenant, userID, volumeID string) bool {
	var n int
	return q.QueryRow(`SELECT COUNT(*) FROM volumes v WHERE v.id=?1 AND v.state=1
		AND (v.tenant_id=?2 OR EXISTS (SELECT 1 FROM activity a WHERE a.volume_id=?1 AND a.target_user=?3))`,
		volumeID, tenant, userID).Scan(&n) == nil && n > 0
}

// legacyEvents serves the legacy volume and share event routes. With a share
// ID only events inside that share are returned, all in its context.
func (s *Server) legacyEvents(c *ctx, onlyShare string) (J, error) {
	res, err := s.listEvents(c)
	if err != nil {
		return nil, err
	}
	if res["Refresh"].(bool) {
		// The legacy clients recover from 2061 by fetching latest; a Refresh
		// flag here would sign Android out of its main volume.
		return nil, errf(422, codeEventCursorExpired, "The event ID is invalid or has expired")
	}
	a, err := c.access()
	if err != nil {
		return nil, err
	}
	email, err := s.ownerEmail(c.db(), a.volumeID)
	if err != nil {
		return nil, err
	}
	// For links that are gone, fall back to the share the caller sees the
	// volume through; delete events only need Link.LinkID.
	fallback := onlyShare
	if fallback == "" {
		if fallback, err = s.linkContextShare(c.db(), a, ""); err != nil {
			return nil, err
		}
		for _, id := range a.rootShares {
			if fallback == "" || id < fallback {
				fallback = id
			}
		}
	}
	var shareRoot string
	if onlyShare != "" {
		if err := c.db().QueryRow(`SELECT link_id FROM shares WHERE id=?`, onlyShare).Scan(&shareRoot); err != nil {
			return nil, err
		}
	}
	events := []J{}
	for _, e := range res["Events"].([]J) {
		link := e["Link"].(J)
		linkID := link["LinkID"].(string)
		out := J{"EventID": e["EventID"], "EventType": e["EventType"], "CreateTime": e["CreateTime"], "ContextShareID": fallback,
			"Link": J{"LinkID": linkID}}
		l, err := getLink(c.db(), a.volumeID, linkID)
		if errors.Is(err, errNotFound) {
			l = nil
		} else if err != nil {
			return nil, err
		}
		if onlyShare != "" {
			// Keep the events inside the share: the link, or for a link that
			// is gone, its last known parent.
			probe := linkID
			if l == nil {
				probe = strOr(link["ParentLinkID"])
			}
			in, err := isUnder(c.db(), a.volumeID, probe, shareRoot)
			if err != nil {
				return nil, err
			}
			if !in && linkID != shareRoot {
				continue
			}
		} else if l != nil {
			ctxShare, err := s.linkContextShare(c.db(), a, linkID)
			if err != nil {
				return nil, err
			}
			if ctxShare != "" {
				out["ContextShareID"] = ctxShare
			}
		}
		if e["EventType"] != evDelete {
			if l == nil {
				out["EventType"] = evDelete // gone by now
			} else {
				j, err := s.legacyLinkJSON(c.db(), a, l, email)
				if err != nil {
					return nil, err
				}
				out["Link"] = j
			}
		}
		events = append(events, out)
	}
	b := map[bool]int{false: 0, true: 1}
	return J{"Events": events, "EventID": res["EventID"], "More": b[res["More"].(bool)], "Refresh": b[res["Refresh"].(bool)]}, nil
}

// strOr returns v as a string, or "" when it is not one.
func strOr(v any) string {
	str, _ := v.(string)
	return str
}

// isUnder reports whether linkID is root or lies below it.
func isUnder(q querier, volumeID, linkID, root string) (bool, error) {
	for cur, depth := linkID, 0; cur != "" && depth < 1000; depth++ {
		if cur == root {
			return true, nil
		}
		var parent sql.NullString
		err := q.QueryRow(`SELECT parent_id FROM links WHERE volume_id=? AND id=?`, volumeID, cur).Scan(&parent)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		cur = parent.String
	}
	return false, nil
}

func (s *Server) listEvents(c *ctx) (J, error) {
	a, err := c.access()
	if err != nil {
		return nil, err
	}
	volumeID := a.volumeID
	const pageSize = 500
	since, perr := strconv.ParseInt(strings.TrimSpace(c.r.PathValue("eventID")), 10, 64)
	var latest int64
	if err := c.db().QueryRow(`SELECT COALESCE(MAX(id),0) FROM events WHERE volume_id=?`, volumeID).Scan(&latest); err != nil {
		return nil, err
	}
	reload := func() (J, error) {
		conv, err := s.convertibleExternal(c.db(), a)
		if err != nil {
			return nil, err
		}
		return J{"Events": []J{}, "ConvertibleExternalInvitations": conv, "EventID": strconv.FormatInt(latest, 10),
			"More": false, "Refresh": true, "DisableSdkQuotaChecks": true}, nil
	}
	if perr != nil || since > latest {
		// An unknown position means the client must reload everything.
		return reload()
	}
	// Read the page first and close the rows before checking permissions:
	// a query while the rows are open needs a second connection, and
	// enough concurrent polls would exhaust the pool and deadlock.
	type event struct {
		id       int64
		typ      int
		linkID   string
		parent   sql.NullString
		trashed  bool
		created  int64
		isShared bool
	}
	rows, err := c.db().Query(`SELECT e.id, e.type, e.link_id, e.parent_id, e.trashed, e.created,
		EXISTS(SELECT 1 FROM shares sh WHERE sh.link_id=e.link_id AND sh.type=2)
		FROM events e WHERE e.volume_id=? AND e.id>? ORDER BY e.id LIMIT ?`,
		volumeID, since, pageSize)
	if err != nil {
		return nil, err
	}
	var page []event
	for rows.Next() {
		var e event
		if err := rows.Scan(&e.id, &e.typ, &e.linkID, &e.parent, &e.trashed, &e.created, &e.isShared); err != nil {
			rows.Close()
			return nil, err
		}
		page = append(page, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Retention deleted events after this cursor: reload everything. Read
	// after the page, so a deletion while it was read is noticed too.
	if floor, err := eventFloor(c.db(), driveSyncLog.prefix, volumeID); err != nil {
		return nil, err
	} else if since < floor {
		return reload()
	}
	events := []J{}
	last := since
	for _, e := range page {
		last = e.id
		parent := e.parent
		if !a.owner {
			// Members only hear about changes inside what was shared with them.
			p, err := a.perms(c.db(), e.linkID)
			if err == nil && p == 0 && parent.Valid {
				p, err = a.perms(c.db(), parent.String)
			}
			if err != nil {
				return nil, err
			}
			if p == 0 {
				continue
			}
			if a.roots[e.linkID] != 0 {
				parent = sql.NullString{}
			}
		}
		events = append(events, J{"EventID": strconv.FormatInt(e.id, 10), "EventType": e.typ, "CreateTime": e.created,
			"Link": J{"LinkID": e.linkID, "ParentLinkID": nullStr(parent), "IsShared": e.isShared, "IsTrashed": e.trashed}})
	}
	conv, err := s.convertibleExternal(c.db(), a)
	if err != nil {
		return nil, err
	}
	return J{"Events": events, "ConvertibleExternalInvitations": conv, "EventID": strconv.FormatInt(last, 10),
		"More": last < latest, "Refresh": false, "DisableSdkQuotaChecks": true}, nil
}

// convertibleExternal lists the shared links in the volume with an external
// invitation whose invitee has since got an account (docs/server-behavior.md
// 11.5). Only people who can manage the share are told, since they are the
// ones who can turn it into a normal invitation.
// convertibleExternalQuery lists a volume's invitations of people without an
// account. Every volume event poll runs it, so it must find the volume's
// shares by index (shares_volume), not read every share on the server.
const convertibleExternalQuery = `SELECT s.id, s.link_id, v.tenant_id, e.invitee_email FROM external_invitations e JOIN shares s ON s.id=e.share_id
		JOIN volumes v ON v.id=s.volume_id
		WHERE s.volume_id=? ORDER BY s.link_id LIMIT 2000`

func (s *Server) convertibleExternal(q querier, a *access) ([]J, error) {
	out := []J{}
	if a.public {
		return out, nil
	}
	rows, err := q.Query(convertibleExternalQuery, a.volumeID)
	if err != nil {
		return nil, err
	}
	type pair struct{ share, link, tenant, email string }
	var all []pair
	for rows.Next() {
		var p pair
		if err := rows.Scan(&p.share, &p.link, &p.tenant, &p.email); err != nil {
			rows.Close()
			return nil, err
		}
		all = append(all, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Only invitees who now have an account the volume's organization can
	// share with (external.go, externalState).
	var found []pair
	for _, p := range all {
		st, err := s.externalState(q, p.tenant, p.email)
		if err != nil {
			return nil, err
		}
		if st == extRegistered && len(found) < 500 {
			found = append(found, p)
		}
	}
	seen := map[string]bool{}
	for _, p := range found {
		if seen[p.link] {
			continue
		}
		if !a.owner {
			m, err := getMember(q, p.share, a.userID)
			if errors.Is(err, errNotFound) || (err == nil && m.Permissions&permAdmin != permAdmin) {
				continue
			}
			if err != nil {
				return nil, err
			}
		}
		seen[p.link] = true
		out = append(out, J{"LinkID": p.link})
	}
	return out, nil
}

// ownerEmail is the primary address of the owner of a volume.
func (s *Server) ownerEmail(q querier, volumeID string) (string, error) {
	var userID string
	if err := q.QueryRow(`SELECT user_id FROM volumes WHERE id=?`, volumeID).Scan(&userID); err != nil {
		return "", err
	}
	email, err := s.primaryEmail(userID)
	if !errors.Is(err, sql.ErrNoRows) {
		return email, err
	}
	// An account its organization closed has no address left, but its
	// files stay, shared with colleagues (org_share_succession.go): name
	// it by the address it made the volume with.
	var creator string
	if err := q.QueryRow(`SELECT s.creator FROM volumes v JOIN shares s ON s.id=v.share_id WHERE v.id=?`, volumeID).Scan(&creator); err != nil {
		return "", err
	}
	return publicEmail(creator), nil
}

// lockVolume locks a volume for the rest of q's transaction when q is one
// (see store.TxContext): reading a link inside a transaction is how drive
// writes start, so every such write sees the volume as the previous one
// left it, whichever route or session it came from. Outside a transaction
// it does nothing.
func lockVolume(q querier, volumeID string) error {
	if tx, ok := q.(*sql.Tx); ok {
		return store.Lock(tx, "volume:"+volumeID)
	}
	return nil
}
