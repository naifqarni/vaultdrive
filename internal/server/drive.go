package server

import (
	"database/sql"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/naifqarni/endtoenddrive/internal/store"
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
}

// querier is satisfied by *sql.DB and *sql.Tx.
type querier interface {
	QueryRow(string, ...any) *sql.Row
	Query(string, ...any) (*sql.Rows, error)
	Exec(string, ...any) (sql.Result, error)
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

// ownVolume checks that the volume in the path belongs to the caller.
func (c *ctx) ownVolume() (string, error) {
	return c.s.checkVolume(c.userID, c.r.PathValue("volumeID"))
}

func (s *Server) checkVolume(userID, volumeID string) (string, error) {
	var owner string
	err := s.st.DB.QueryRow(`SELECT user_id FROM volumes WHERE id=? AND state=1`, volumeID).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && owner != userID) {
		return "", errNotFound
	}
	return volumeID, err
}

func addEvent(q querier, volumeID string, typ int, l *link) error {
	_, err := q.Exec(`INSERT INTO events(volume_id,type,link_id,parent_id,trashed,created) VALUES(?,?,?,?,?,?)`,
		volumeID, typ, l.ID, nullStr(l.ParentID), l.State == stateTrashed, store.Now())
	return err
}

// linkJSON renders a link with its folder or file details.
func (s *Server) linkJSON(q querier, l *link, ownerEmail string) (J, error) {
	var sharing any
	var shareID string
	err := q.QueryRow(`SELECT id FROM shares WHERE volume_id=? AND link_id=? AND type=2`, l.VolumeID, l.ID).Scan(&shareID)
	if err == nil {
		sharing = J{"ShareID": shareID, "ShareURLID": nil}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	out := J{
		"Link": J{
			"LinkID": l.ID, "Type": l.Type, "ParentLinkID": nullStr(l.ParentID), "State": l.State,
			"CreateTime": l.Created, "ModifyTime": l.Modified, "TrashTime": nullInt(l.Trashed),
			"Name": l.Name, "NameHash": nullStr(l.NameHash),
			"NodeKey": l.NodeKey, "NodePassphrase": l.NodePass, "NodePassphraseSignature": l.NodePassSig,
			"SignatureEmail": nullStr(l.SigEmail), "NameSignatureEmail": nullStr(l.NameSigEmail),
			"OwnedBy":           J{"Email": ownerEmail, "Organization": nil},
			"DirectPermissions": nil, "ThirdParty": false, "Sdk": true,
		},
		"Sharing": sharing, "Membership": nil, "Folder": nil, "File": nil, "Album": nil,
	}
	if l.Type == linkFolder {
		out["Folder"] = J{"NodeHashKey": nullStr(l.HashKey), "XAttr": nullStr(l.XAttr), "IsImported": false}
		return out, nil
	}
	var total int64
	if err := q.QueryRow(`SELECT COALESCE(SUM(size),0) FROM revisions WHERE link_id=? AND state IN (1,2)`, l.ID).Scan(&total); err != nil {
		return nil, err
	}
	file := J{
		"ActiveRevision": nil, "TotalEncryptedSize": total,
		"ContentKeyPacket": l.ContentKeyPacket.String, "MediaType": nullStr(l.MIME),
		"ContentKeyPacketSignature": nullStr(l.ContentKeySig),
	}
	if l.ActiveRevisionID.Valid {
		rev, err := getRevision(q, l.ID, l.ActiveRevisionID.String)
		if err != nil {
			return nil, err
		}
		thumbs, err := s.thumbnailsJSON(q, rev.ID, "EncryptedSize")
		if err != nil {
			return nil, err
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

func (s *Server) volumeJSON(id string) (J, error) {
	var userID, shareID string
	var state int
	var created, modified int64
	if err := s.st.DB.QueryRow(`SELECT user_id, state, share_id, created, modified FROM volumes WHERE id=?`, id).
		Scan(&userID, &state, &shareID, &created, &modified); err != nil {
		return nil, err
	}
	var linkID string
	if err := s.st.DB.QueryRow(`SELECT link_id FROM shares WHERE id=?`, shareID).Scan(&linkID); err != nil {
		return nil, err
	}
	var maxSpace int64
	if err := s.st.DB.QueryRow(`SELECT max_space FROM users WHERE id=?`, userID).Scan(&maxSpace); err != nil {
		return nil, err
	}
	used, err := s.usedSpace(s.st.DB, userID)
	if err != nil {
		return nil, err
	}
	return J{
		"ID": id, "VolumeID": id, "CreationTime": created, "CreateTime": created, "ModifyTime": modified,
		"MaxSpace": maxSpace, "UsedSpace": used, "DownloadedBytes": 0, "UploadedBytes": used,
		"State": state, "Type": volumeType(s.st.DB, id), "RestoreStatus": nil,
		"Share": J{"ShareID": shareID, "ID": shareID, "LinkID": linkID},
	}, nil
}

// mainVolume returns the caller's active regular volume ID.
func (s *Server) mainVolume(userID string) (string, error) {
	var id string
	err := s.st.DB.QueryRow(`SELECT id FROM volumes WHERE user_id=? AND state=1 AND id NOT IN (SELECT volume_id FROM photo_volumes) ORDER BY created LIMIT 1`, userID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errf(http.StatusUnprocessableEntity, codeNotExists, "Volume does not exist")
	}
	return id, err
}

func (s *Server) getMyFiles(c *ctx) (J, error) {
	volumeID, err := s.mainVolume(c.userID)
	if err != nil {
		return nil, err
	}
	vol, err := s.volumeJSON(volumeID)
	if err != nil {
		return nil, err
	}
	shareID := vol["Share"].(J)["ShareID"].(string)
	var creator, addressID, key, pass, passSig, linkID string
	if err := s.st.DB.QueryRow(`SELECT creator, address_id, key, passphrase, passphrase_sig, link_id FROM shares WHERE id=?`, shareID).
		Scan(&creator, &addressID, &key, &pass, &passSig, &linkID); err != nil {
		return nil, err
	}
	root, err := getLink(s.st.DB, volumeID, linkID)
	if err != nil {
		return nil, err
	}
	email, err := s.primaryEmail(c.userID)
	if err != nil {
		return nil, err
	}
	rootJSON, err := s.linkJSON(s.st.DB, root, email)
	if err != nil {
		return nil, err
	}
	return J{
		"Volume": J{"VolumeID": volumeID, "UsedSpace": vol["UsedSpace"]},
		"Share": J{
			"ShareID": shareID, "CreatorEmail": creator, "Key": key, "Passphrase": pass, "PassphraseSignature": passSig,
			"AddressID": addressID, "InviterSharePassphraseKeyPacketSignature": nil, "InviteeSharePassphraseSessionKeySignature": nil,
		},
		"Link": rootJSON,
	}, nil
}

func (s *Server) listVolumes(c *ctx) (J, error) {
	rows, err := s.st.DB.Query(`SELECT id FROM volumes WHERE user_id=? AND state=1 ORDER BY created`, c.userID)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		rows.Scan(&id)
		ids = append(ids, id)
	}
	rows.Close()
	vols := []J{}
	for _, id := range ids {
		v, err := s.volumeJSON(id)
		if err != nil {
			return nil, err
		}
		vols = append(vols, v)
	}
	return J{"Volumes": vols}, nil
}

func (s *Server) getVolume(c *ctx) (J, error) {
	id, err := c.ownVolume()
	if err != nil {
		return nil, err
	}
	v, err := s.volumeJSON(id)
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
	var email, keyID string
	err := s.st.DB.QueryRow(`SELECT a.email, k.id FROM addresses a JOIN address_keys k ON k.address_id=a.id AND k.is_primary=1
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
	err = s.st.Tx(func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM volumes WHERE user_id=? AND state=1 AND id NOT IN (SELECT volume_id FROM photo_volumes)`, c.userID).Scan(&n); err != nil {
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
	v, err := s.volumeJSON(volumeID)
	return J{"Volume": v}, err
}

func (s *Server) shareJSON(userID, shareID string) (J, error) {
	var volumeID, linkID, creator, addressID, addressKeyID, key, pass, passSig, owner string
	var typ, linkType int
	var created int64
	err := s.st.DB.QueryRow(`SELECT s.volume_id, s.type, s.link_id, s.creator, s.address_id, s.address_key_id, s.key, s.passphrase,
		s.passphrase_sig, s.created, v.user_id, l.type FROM shares s JOIN volumes v ON v.id=s.volume_id JOIN links l ON l.id=s.link_id
		WHERE s.id=?`, shareID).Scan(&volumeID, &typ, &linkID, &creator, &addressID, &addressKeyID, &key, &pass, &passSig, &created, &owner, &linkType)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && owner != userID) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	return J{
		"ShareID": shareID, "VolumeID": volumeID, "Type": typ, "State": 1, "VolumeType": volumeType(s.st.DB, volumeID), "Creator": creator,
		"Locked": false, "CreateTime": created, "ModifyTime": created, "CreationTime": created, "LinkID": linkID,
		"PermissionsMask": 0, "LinkType": linkType, "Flags": map[bool]int{true: 1, false: 0}[typ == 1], "BlockSize": 4 << 20,
		"VolumeSoftDeleted": false, "Key": key, "Passphrase": pass, "PassphraseSignature": passSig,
		"AddressID": addressID, "AddressKeyID": addressKeyID, "Memberships": []J{}, "PossibleKeyPackets": []J{},
		"RootLinkRecoveryPassphrase": nil, "EditorsCanShare": false,
	}, nil
}

func (s *Server) getShare(c *ctx) (J, error) {
	return s.shareJSON(c.userID, c.r.PathValue("shareID"))
}

func (s *Server) listShares(c *ctx) (J, error) {
	rows, err := s.st.DB.Query(`SELECT s.id FROM shares s JOIN volumes v ON v.id=s.volume_id WHERE v.user_id=? AND v.state=1 ORDER BY s.created`, c.userID)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		rows.Scan(&id)
		ids = append(ids, id)
	}
	rows.Close()
	out := []J{}
	for _, id := range ids {
		sh, err := s.shareJSON(c.userID, id)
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
	volumeID, err := c.ownVolume()
	if err != nil {
		return nil, err
	}
	ids, err := c.linkIDs()
	if err != nil {
		return nil, err
	}
	email, err := s.primaryEmail(c.userID)
	if err != nil {
		return nil, err
	}
	out := []J{}
	for _, id := range ids {
		l, err := getLink(s.st.DB, volumeID, id)
		if err == errNotFound {
			continue // unknown links are left out, not reported as an error
		}
		if err != nil {
			return nil, err
		}
		j, err := s.linkJSON(s.st.DB, l, email)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return J{"Links": out}, nil
}

func (s *Server) listChildren(c *ctx) (J, error) {
	volumeID, err := c.ownVolume()
	if err != nil {
		return nil, err
	}
	parent, err := getLink(s.st.DB, volumeID, c.r.PathValue("linkID"))
	if err != nil {
		return nil, err
	}
	if parent.Type != linkFolder {
		return nil, errBadInput
	}
	q := c.r.URL.Query()
	var after int64
	if a := q.Get("AnchorID"); a != "" {
		if err := s.st.DB.QueryRow(`SELECT seq FROM links WHERE volume_id=? AND id=?`, volumeID, a).Scan(&after); err != nil {
			return nil, errBadInput
		}
	}
	sqlq := `SELECT id FROM links WHERE volume_id=? AND parent_id=? AND state=1 AND seq>?`
	if q.Get("FoldersOnly") == "1" {
		sqlq += ` AND type=1`
	}
	rows, err := s.st.DB.Query(sqlq+` ORDER BY seq LIMIT ?`, volumeID, parent.ID, after, childrenPageSize+1)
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
	volumeID, err := c.ownVolume()
	if err != nil {
		return nil, err
	}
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
	id, now := store.NewID(), store.Now()
	err = s.st.Tx(func(tx *sql.Tx) error {
		if _, err := activeFolder(tx, volumeID, req.ParentLinkID); err != nil {
			return err
		}
		if err := nameConflict(tx, volumeID, req.ParentLinkID, req.Hash, ""); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO links(id,volume_id,parent_id,type,state,name,name_hash,node_key,node_passphrase,node_passphrase_sig,
			signature_email,name_signature_email,node_hash_key,xattr,created,modified) VALUES(?,?,?,1,1,?,?,?,?,?,?,?,?,?,?,?)`,
			id, volumeID, req.ParentLinkID, req.Name, req.Hash, req.NodeKey, req.NodePassphrase, req.NodePassphraseSignature,
			optStr(req.SignatureEmail), optStr(req.SignatureEmail), req.NodeHashKey, optStr(req.XAttr), now, now); err != nil {
			return err
		}
		return addEvent(tx, volumeID, evCreate, &link{ID: id, ParentID: sql.NullString{String: req.ParentLinkID, Valid: true}, State: stateActive})
	})
	if err != nil {
		return nil, err
	}
	return J{"Folder": J{"ID": id}}, nil
}

func (s *Server) renameLink(c *ctx) (J, error) {
	volumeID, err := c.ownVolume()
	if err != nil {
		return nil, err
	}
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
	return J{}, s.st.Tx(func(tx *sql.Tx) error {
		l, err := getLink(tx, volumeID, c.r.PathValue("linkID"))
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
		return addEvent(tx, volumeID, evUpdateMeta, l)
	})
}

func (s *Server) moveLink(c *ctx) (J, error) {
	volumeID, err := c.ownVolume()
	if err != nil {
		return nil, err
	}
	var req struct {
		ParentLinkID, NodePassphrase, Name, Hash, OriginalHash      string
		NodePassphraseSignature, SignatureEmail, NameSignatureEmail *string
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.ParentLinkID == "" || req.NodePassphrase == "" || req.Name == "" || req.Hash == "" {
		return nil, errBadInput
	}
	return J{}, s.st.Tx(func(tx *sql.Tx) error {
		l, err := getLink(tx, volumeID, c.r.PathValue("linkID"))
		if err != nil {
			return err
		}
		if !l.ParentID.Valid {
			return errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "The root folder cannot be moved")
		}
		if req.OriginalHash != l.NameHash.String {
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
		// Clients drop the node from the old folder on the delete event of the old parent.
		if err := addEvent(tx, volumeID, evUpdateMeta, &link{ID: l.ID, ParentID: sql.NullString{String: req.ParentLinkID, Valid: true}, State: l.State}); err != nil {
			return err
		}
		return nil
	})
}

func (s *Server) checkAvailableHashes(c *ctx) (J, error) {
	volumeID, err := c.ownVolume()
	if err != nil {
		return nil, err
	}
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
	parent, err := getLink(s.st.DB, volumeID, c.r.PathValue("linkID"))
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
		err := s.st.DB.QueryRow(`SELECT id, state, client_uid FROM links WHERE volume_id=? AND parent_id=? AND name_hash=? AND state IN (0,1) LIMIT 1`,
			volumeID, parent.ID, h).Scan(&id, &state, &clientUID)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			available = append(available, h)
		case err != nil:
			return nil, err
		case state == stateDraft && clientUID.Valid && own[clientUID.String]:
			available = append(available, h) // the caller's own unfinished upload
		case state == stateDraft:
			var revID string
			s.st.DB.QueryRow(`SELECT id FROM revisions WHERE link_id=? AND state=0 LIMIT 1`, id).Scan(&revID)
			pending = append(pending, J{"Hash": h, "RevisionID": revID, "LinkID": id, "ClientUID": nullStr(clientUID)})
		}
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
	volumeID, err := c.ownVolume()
	if err != nil {
		return nil, err
	}
	l, err := getLink(s.st.DB, volumeID, c.r.PathValue("linkID"))
	if err != nil {
		return nil, err
	}
	ids, err := descendants(s.st.DB, volumeID, l.ID)
	if err != nil {
		return nil, err
	}
	var size int64
	for _, id := range ids[1:] {
		var n int64
		if err := s.st.DB.QueryRow(`SELECT COALESCE(SUM(r.size),0) FROM revisions r JOIN links l ON l.active_revision_id=r.id WHERE l.id=? AND l.state=1`, id).Scan(&n); err != nil {
			return nil, err
		}
		size += n
	}
	return J{"DescendentsSize": size, "DescendentsCount": len(ids) - 1}, nil
}

// perLink applies fn to each link and reports one result per link.
func (s *Server) perLink(c *ctx, fn func(tx *sql.Tx, volumeID string, l *link) error) (J, error) {
	volumeID, err := c.ownVolume()
	if err != nil {
		return nil, err
	}
	ids, err := c.linkIDs()
	if err != nil {
		return nil, err
	}
	responses := []J{}
	for _, id := range ids {
		err := s.st.Tx(func(tx *sql.Tx) error {
			l, err := getLink(tx, volumeID, id)
			if err != nil {
				return err
			}
			return fn(tx, volumeID, l)
		})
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
	return s.perLink(c, func(tx *sql.Tx, volumeID string, l *link) error {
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
		return addEvent(tx, volumeID, evUpdateMeta, l)
	})
}

func (s *Server) restoreLinks(c *ctx) (J, error) {
	return s.perLink(c, func(tx *sql.Tx, volumeID string, l *link) error {
		if l.State != stateTrashed {
			return errf(422, codeInvalidRequirements, "The item is not in the trash")
		}
		if _, err := activeFolder(tx, volumeID, l.ParentID.String); err != nil {
			return err
		}
		if err := nameConflict(tx, volumeID, l.ParentID.String, l.NameHash.String, l.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE links SET state=1, trashed=NULL, modified=? WHERE id=?`, store.Now(), l.ID); err != nil {
			return err
		}
		l.State = stateActive
		return addEvent(tx, volumeID, evUpdateMeta, l)
	})
}

// deleteTree permanently removes a link, its descendants and their revisions.
// The block files are removed afterwards by removeOrphanBlocks.
func deleteTree(tx *sql.Tx, volumeID string, l *link) error {
	ids, err := descendants(tx, volumeID, l.ID)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := tx.Exec(`UPDATE blocks SET revision_id='' WHERE revision_id IN (SELECT id FROM revisions WHERE link_id=?)`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM revisions WHERE link_id=?`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM shares WHERE volume_id=? AND link_id=? AND type<>1`, volumeID, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM links WHERE volume_id=? AND id=?`, volumeID, id); err != nil {
			return err
		}
	}
	return addEvent(tx, volumeID, evDelete, l)
}

// removeOrphanBlocks deletes the stored data of blocks whose revision is gone.
func (s *Server) removeOrphanBlocks() {
	rows, err := s.st.DB.Query(`SELECT id FROM blocks WHERE revision_id=''`)
	if err != nil {
		s.log.Error("list orphan blocks", "err", err)
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		rows.Scan(&id)
		ids = append(ids, id)
	}
	rows.Close()
	for _, id := range ids {
		if err := os.Remove(s.blockPath(id)); err != nil && !os.IsNotExist(err) {
			s.log.Error("remove block", "id", id, "err", err)
			continue
		}
		s.st.DB.Exec(`DELETE FROM blocks WHERE id=?`, id)
	}
}

func (s *Server) deleteTrashedLinks(c *ctx) (J, error) {
	return s.perLink(c, func(tx *sql.Tx, volumeID string, l *link) error {
		if l.State != stateTrashed {
			return errf(422, codeInvalidRequirements, "The item is not in the trash")
		}
		return deleteTree(tx, volumeID, l)
	})
}

// deleteDraftLinks removes unfinished uploads.
func (s *Server) deleteDraftLinks(c *ctx) (J, error) {
	return s.perLink(c, func(tx *sql.Tx, volumeID string, l *link) error {
		if l.State != stateDraft {
			return errf(422, codeInvalidRequirements, "Only unfinished uploads can be deleted this way")
		}
		return deleteTree(tx, volumeID, l)
	})
}

func (s *Server) listTrash(c *ctx) (J, error) {
	volumeID, err := c.ownVolume()
	if err != nil {
		return nil, err
	}
	q := c.r.URL.Query()
	page, _ := strconv.Atoi(q.Get("Page"))
	size, _ := strconv.Atoi(q.Get("PageSize"))
	if size <= 0 || size > childrenPageSize {
		size = childrenPageSize
	}
	if page < 0 {
		page = 0
	}
	rows, err := s.st.DB.Query(`SELECT id, parent_id FROM links WHERE volume_id=? AND state=2 ORDER BY seq LIMIT ? OFFSET ?`, volumeID, size, page*size)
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
		if err := s.st.DB.QueryRow(`SELECT share_id FROM volumes WHERE id=?`, volumeID).Scan(&shareID); err != nil {
			return nil, err
		}
		trash = append(trash, J{"ShareID": shareID, "LinkIDs": ids, "ParentIDs": parents})
	}
	return J{"Trash": trash}, rows.Err()
}

func (s *Server) emptyTrash(c *ctx) (J, error) {
	volumeID, err := c.ownVolume()
	if err != nil {
		return nil, err
	}
	err = s.st.Tx(func(tx *sql.Tx) error {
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
		for _, l := range links {
			// A trashed item inside another trashed folder is already gone by now.
			if _, err := getLink(tx, volumeID, l.ID); err == errNotFound {
				continue
			}
			if err := deleteTree(tx, volumeID, l); err != nil {
				return err
			}
		}
		return nil
	})
	s.removeOrphanBlocks()
	return J{}, err
}

func (s *Server) latestEvent(c *ctx) (J, error) {
	volumeID, err := c.ownVolume()
	if err != nil {
		return nil, err
	}
	var id int64
	if err := s.st.DB.QueryRow(`SELECT COALESCE(MAX(id),0) FROM events WHERE volume_id=?`, volumeID).Scan(&id); err != nil {
		return nil, err
	}
	return J{"EventID": strconv.FormatInt(id, 10)}, nil
}

func (s *Server) listEvents(c *ctx) (J, error) {
	volumeID, err := c.ownVolume()
	if err != nil {
		return nil, err
	}
	const pageSize = 500
	since, perr := strconv.ParseInt(strings.TrimSpace(c.r.PathValue("eventID")), 10, 64)
	var latest int64
	if err := s.st.DB.QueryRow(`SELECT COALESCE(MAX(id),0) FROM events WHERE volume_id=?`, volumeID).Scan(&latest); err != nil {
		return nil, err
	}
	if perr != nil || since > latest {
		// An unknown position means the client must reload everything.
		return J{"Events": []J{}, "ConvertibleExternalInvitations": []J{}, "EventID": strconv.FormatInt(latest, 10),
			"More": false, "Refresh": true, "DisableSdkQuotaChecks": true}, nil
	}
	rows, err := s.st.DB.Query(`SELECT id, type, link_id, parent_id, trashed FROM events WHERE volume_id=? AND id>? ORDER BY id LIMIT ?`,
		volumeID, since, pageSize+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := []J{}
	last := since
	for rows.Next() {
		var id int64
		var typ int
		var linkID string
		var parent sql.NullString
		var trashed bool
		if err := rows.Scan(&id, &typ, &linkID, &parent, &trashed); err != nil {
			return nil, err
		}
		if len(events) == pageSize {
			break
		}
		var shared int
		s.st.DB.QueryRow(`SELECT COUNT(*) FROM shares WHERE link_id=? AND type=2`, linkID).Scan(&shared)
		events = append(events, J{"EventID": strconv.FormatInt(id, 10), "EventType": typ,
			"Link": J{"LinkID": linkID, "ParentLinkID": nullStr(parent), "IsShared": shared > 0, "IsTrashed": trashed}})
		last = id
	}
	return J{"Events": events, "ConvertibleExternalInvitations": []J{}, "EventID": strconv.FormatInt(last, 10),
		"More": last < latest, "Refresh": false, "DisableSdkQuotaChecks": true}, rows.Err()
}
