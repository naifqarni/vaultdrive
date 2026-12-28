package server

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// This file holds the smaller Drive features: the per-user Drive settings,
// copying a file or folder, the recently accessed list, and the storage side
// of client-side search.
//
// Search works like everything else here: the client extracts searchable data
// from a node, encrypts it, and the server only stores and returns the
// ciphertext. The server's own job is bookkeeping: which recently accessed
// nodes still need an extract, and which client is working on them.

const (
	codeInsufficientSpace = 200002
	codeTooSmall          = 2023
	codeTooLarge          = 2024

	recentlyAccessedKept = 1000 // newest entries kept per user
	recentlyAccessedMax  = 500  // entries accepted in one report

	extractorNodeMetadata = "drive-node-metadata"
	searchBatchMax        = 100
	searchQueueDefault    = 50
	searchPageSize        = 100
	searchLease           = 10 * 60 // seconds a client has to submit a queued extract
	extractMinSize        = 28
	extractMaxSize        = 64 << 10
	clientUIDMax          = 255
	blobKeyV1Max          = 4096 // armored text of a key packet of at most 2048 bytes
)

func (s *Server) miscRoutes() {
	s.handle("GET /drive/me/active", true, func(c *ctx) (J, error) { return J{"Active": true}, nil })
	s.handle("GET /drive/me/settings", true, s.getDriveSettings)
	s.handle("PUT /drive/me/settings", true, s.putDriveSettings)

	s.handle("POST /drive/volumes/{volumeID}/links/{linkID}/copy", true, s.copyLink)
	s.handle("POST /drive/recently-accessed-items", true, s.reportRecentlyAccessed)

	s.handle("GET /drive/search/initialize", true, s.getSearchKey)
	s.handle("POST /drive/search/initialize", true, s.setSearchKey)
	s.handle("POST /drive/search/extraction-queue", true, s.extractionQueue)
	s.handle("GET /drive/search/extracted-data", true, s.listExtractedData)
	s.handle("POST /drive/search/extracted-data", true, s.submitExtractedData)
	s.handle("POST /drive/search/extraction-issues", true, s.reportExtractionIssues)
}

func badRequest(msg string) *apiError {
	return errf(http.StatusBadRequest, codeInvalidRequirements, msg)
}

func unprocessable(code int, msg string) *apiError {
	return errf(http.StatusUnprocessableEntity, code, msg)
}

// body400 is body for the routes that answer a malformed body with HTTP 400.
func (c *ctx) body400(v any) error {
	if err := c.body(v); err != nil {
		return errf(http.StatusBadRequest, codeInvalidValue, "Invalid request")
	}
	return nil
}

// ---- Drive settings ----

func oneOf(allowed ...int) func(json.RawMessage) (any, bool) {
	return func(raw json.RawMessage) (any, bool) {
		var n int
		if json.Unmarshal(raw, &n) != nil {
			return nil, false
		}
		for _, a := range allowed {
			if a == n {
				return n, true
			}
		}
		return nil, false
	}
}

func boolSetting(raw json.RawMessage) (any, bool) {
	var b bool
	if json.Unmarshal(raw, &b) == nil {
		return b, true
	}
	var n int // some clients send flags as 0 or 1
	if json.Unmarshal(raw, &n) == nil && (n == 0 || n == 1) {
		return n == 1, true
	}
	return nil, false
}

// driveSettings lists the settings a user can store, each with the check for
// a new value.
var driveSettings = map[string]func(json.RawMessage) (any, bool){
	"Layout":                           oneOf(0, 1),
	"Sort":                             oneOf(-4, -2, -1, 1, 2, 4),
	"RevisionRetentionDays":            oneOf(0, 7, 30, 180, 365, 3650),
	"DocsCommentsNotificationsEnabled": boolSetting,
	"DocsCommentsNotificationsIncludeDocumentName": boolSetting,
	"ContentSearchEnabled":                         boolSetting,
	// The iOS Photos settings screen sends only this one.
	"B2BPhotosEnabled": boolSetting,
	"DocsFontPreference": func(raw json.RawMessage) (any, bool) {
		var v string
		return v, json.Unmarshal(raw, &v) == nil && len(v) <= 255
	},
	"PhotoTags": func(raw json.RawMessage) (any, bool) {
		tags := []int{}
		if json.Unmarshal(raw, &tags) != nil || len(tags) > 10 {
			return nil, false
		}
		seen := map[int]bool{}
		for _, t := range tags {
			if t < 0 || t > 9 || seen[t] {
				return nil, false
			}
			seen[t] = true
		}
		return tags, true
	},
}

func loadDriveSettings(ctx context.Context, q store.Querier, userID string) (J, error) {
	raw, err := store.DriveSettings(ctx, q, userID)
	stored := J{}
	if err == nil && raw != "" {
		err = json.Unmarshal([]byte(raw), &stored)
	}
	return stored, err
}

func driveSettingsJSON(stored J) J {
	user := J{}
	for name := range driveSettings {
		user[name] = stored[name] // nil when the user never set it
	}
	return J{
		"UserSettings": user,
		// Revisions are never purged by this server, so the default retention
		// is the longest one the clients know.
		"Defaults": J{
			"B2BPhotosEnabled": true, "RevisionRetentionDays": 3650,
			"DocsCommentsNotificationsEnabled": false, "DocsCommentsNotificationsIncludeDocumentName": false,
			"PhotoTags": []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}, "ContentSearchEnabled": true,
		},
	}
}

func (s *Server) getDriveSettings(c *ctx) (J, error) {
	stored, err := loadDriveSettings(c.Context(), c.db(), c.userID)
	if err != nil {
		return nil, err
	}
	return driveSettingsJSON(stored), nil
}

// putDriveSettings changes the settings named in the request and leaves the
// others as they are. A null value returns a setting to its default.
func (s *Server) putDriveSettings(c *ctx) (J, error) {
	var req map[string]json.RawMessage
	if err := c.body(&req); err != nil {
		return nil, err
	}
	var stored J
	err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		var err error
		if stored, err = loadDriveSettings(c.Context(), tx, c.userID); err != nil {
			return err
		}
		for name, check := range driveSettings {
			raw, sent := req[name]
			if !sent {
				continue
			}
			if string(raw) == "null" {
				delete(stored, name)
				continue
			}
			v, ok := check(raw)
			if !ok {
				return unprocessable(codeInvalidValue, "Invalid value for "+name)
			}
			stored[name] = v
		}
		b, err := json.Marshal(stored)
		if err != nil {
			return err
		}
		return store.SetDriveSettings(c.Context(), tx, c.userID, string(b))
	})
	if err != nil {
		return nil, err
	}
	// Render from the stored form so the answer matches a later GET exactly.
	b, _ := json.Marshal(stored)
	stored = J{}
	json.Unmarshal(b, &stored)
	return driveSettingsJSON(stored), nil
}

// ---- Copy ----

// cloneBlock stores the data under key (blockKey) again as block newID. Blocks are never changed in
// place, so the stores share or copy the data as they can.
func (s *Server) cloneBlock(oldID, newID string) error {
	return s.blocks.Copy(context.Background(), oldID, newID)
}

// copiesAsPhoto reports whether a copy is made as a photo: a file sent
// with photo metadata, into a photos volume.
func copiesAsPhoto(cx context.Context, q querier, withPhoto bool, targetVolume string) (bool, error) {
	if !withPhoto {
		return false, nil
	}
	return isPhotoVolume(cx, q, targetVolume)
}

// copyLink copies a file, or a folder with everything active below it, into
// a folder of the same or another volume of the caller.
//
// The copy keeps the node keys of the original. The client re-encrypts only
// the passphrase and name of the copied item for its new parent; everything
// below it is encrypted to keys that are copied unchanged, so the server can
// duplicate it as it is. Only the active revision of each file is copied.
//
// A photo copied to a photos volume with the Photos object (the iOS app's
// "save to timeline" and copy into an album) also gets its photo metadata,
// with the ContentHash sent for the target, and its related photos are
// copied beside it as its secondary photos.
func (s *Server) copyLink(c *ctx) (J, error) {
	a, err := c.access()
	if err != nil {
		return nil, err
	}
	volumeID := a.volumeID
	var req struct {
		Name, NodePassphrase, Hash, TargetVolumeID, TargetParentLinkID string
		NameSignatureEmail, NodePassphraseSignature, SignatureEmail    *string
		ContentKeyPacketSignature, NodeHashKey                         *string
		// Photos is sent by the iOS app when it copies a photo into a photos
		// root or an album: the content hash under the target's hash key and
		// the related photos (live photo videos, bursts) copied with it.
		Photos *copyPhotosReq
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.Name == "" || req.NodePassphrase == "" || req.Hash == "" || req.TargetVolumeID == "" || req.TargetParentLinkID == "" || !req.Photos.valid() {
		return nil, errBadInput
	}
	target, err := s.volumeAccessIn(c.db(), c.userID, req.TargetVolumeID)
	if err != nil {
		return nil, err
	}
	targetVolume := target.volumeID
	// A copy keeps the keys of what is copied (see copyTree), so a copy to
	// another volume must not bring keys weaker than new keys may be there.
	// Inside one volume nothing changes: the keys are already there.
	wantProfile := ""
	if targetVolume != volumeID {
		if wantProfile, err = s.driveProfileIn(c, targetVolume); err != nil {
			return nil, err
		}
	}
	// The copy is stored on the target volume, so it counts against that
	// volume's quota (volumeSpace).
	var newRootID string
	var cloned []string  // new block IDs whose files exist on disk
	var orphans []string // clones from an attempt that was rolled back
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		// A retried transaction starts again; the earlier attempt's clones
		// belong to nothing.
		orphans, cloned, newRootID = append(orphans, cloned...), nil, ""
		src, err := a.link(tx, c.r.PathValue("linkID"), permRead)
		if err != nil {
			return err
		}
		if !src.ParentID.Valid {
			return unprocessable(codeInvalidRequirements, "The root folder cannot be copied")
		}
		if src.State != stateActive {
			return errNotFound
		}
		if err := target.need(tx, req.TargetParentLinkID, permWrite); err != nil {
			return err
		}
		parentLink, err := activeFolder(c.Context(), tx, targetVolume, req.TargetParentLinkID)
		if err != nil {
			return err
		}
		// conflict checks a name hash in the target parent; an album also
		// holds the photos added to it from the timeline.
		conflict := func(hash string) error {
			if parentLink.Type == linkAlbum {
				return albumNameConflict(c.Context(), tx, targetVolume, parentLink.ID, hash)
			}
			return nameConflict(c.Context(), tx, targetVolume, parentLink.ID, hash, "")
		}
		if err := conflict(req.Hash); err != nil {
			return err
		}
		photo, err := copiesAsPhoto(c.Context(), tx, req.Photos != nil && src.Type == linkFile, targetVolume)
		if err != nil {
			return err
		}
		if !photo {
			newRootID, err = s.copyTree(c.Context(), tx, volumeID, targetVolume, wantProfile, src, copyTop{
				parent: req.TargetParentLinkID, name: req.Name, hash: req.Hash, pass: req.NodePassphrase,
				passSig: req.NodePassphraseSignature, sigEmail: req.SignatureEmail, nameSigEmail: req.NameSignatureEmail,
				keySig: req.ContentKeyPacketSignature, hashKey: req.NodeHashKey}, &cloned)
			if err != nil {
				return err
			}
			return addActivity(tx, targetVolume, activity{Action: actCopy, Actor: c.userID, LinkID: newRootID, ParentID: req.TargetParentLinkID, LinkType: src.Type})
		}

		// A photo is copied with its photo metadata, so it shows on the
		// target timeline or album, and with its related photos. A plain
		// Drive file saved to Photos becomes a photo of its own.
		srcPhoto, err := getPhoto(c.Context(), tx, src.ID)
		if err != nil && !errors.Is(err, errNotFound) {
			return err
		}
		if srcPhoto != nil && srcPhoto.Main.Valid {
			return unprocessable(codeInvalidRequirements, "Only a main photo can be copied with its related photos")
		}
		if parentLink.Type == linkAlbum {
			n, err := albumPhotoCount(c.Context(), tx, parentLink.ID)
			if err != nil {
				return err
			}
			if n >= maxPhotosPerAlbum {
				return unprocessable(codeAlbumLimit, "Album has reached the limit of photos")
			}
		}
		related := make([]*link, len(req.Photos.RelatedPhotos))
		for i, r := range req.Photos.RelatedPhotos {
			rl, err := a.link(tx, r.LinkID, permRead)
			if err != nil {
				return err
			}
			rp, err := getPhoto(c.Context(), tx, rl.ID)
			if err != nil && !errors.Is(err, errNotFound) {
				return err
			}
			if rl.Type != linkFile || rl.State != stateActive || rp == nil || rp.Main.String != src.ID {
				return unprocessable(codeInvalidRequirements, "The related photo does not belong to the main photo")
			}
			if err := conflict(r.Hash); err != nil {
				return err
			}
			related[i] = rl
		}
		copyPhoto := func(from *link, top copyTop, contentHash string, main any) (string, error) {
			id, err := s.copyTree(c.Context(), tx, volumeID, targetVolume, wantProfile, from, top, &cloned)
			if err != nil {
				return "", err
			}
			captured, err := captureTimeOf(tx, from)
			if err != nil {
				return "", err
			}
			if _, err := tx.Exec(`INSERT INTO photos(link_id,volume_id,capture_time,content_hash,main_link_id) VALUES(?,?,?,?,?)`,
				id, targetVolume, captured, contentHash, main); err != nil {
				return "", err
			}
			// Tags that describe the content come along; being a favorite does not.
			if _, err := tx.Exec(`INSERT INTO photo_tags(link_id,tag) SELECT ?, tag FROM photo_tags WHERE link_id=? AND tag<>?`,
				id, from.ID, tagFavorite); err != nil {
				return "", err
			}
			return id, nil
		}
		newRootID, err = copyPhoto(src, copyTop{
			parent: req.TargetParentLinkID, name: req.Name, hash: req.Hash, pass: req.NodePassphrase,
			passSig: req.NodePassphraseSignature, sigEmail: req.SignatureEmail, nameSigEmail: req.NameSignatureEmail,
			keySig: req.ContentKeyPacketSignature}, req.Photos.ContentHash, nil)
		if err != nil {
			return err
		}
		for i, r := range req.Photos.RelatedPhotos {
			if _, err := copyPhoto(related[i], copyTop{parent: req.TargetParentLinkID, name: r.Name, hash: r.Hash,
				pass: r.NodePassphrase, nameSigEmail: req.NameSignatureEmail}, r.ContentHash, newRootID); err != nil {
				return err
			}
		}
		if err := touchAlbum(c.Context(), tx, req.TargetParentLinkID); err != nil {
			return err
		}
		return addActivity(tx, targetVolume, activity{Action: actCopy, Actor: c.userID, LinkID: newRootID, ParentID: req.TargetParentLinkID, LinkType: src.Type})
	})
	for _, id := range orphans {
		s.deleteBlock(id)
	}
	if err != nil {
		for _, id := range cloned {
			s.deleteBlock(id)
		}
		return nil, err
	}
	return J{"LinkID": newRootID}, nil
}

// captureTimeOf is a photo's capture time, or for a plain Drive file the
// time it was created, which stands in until the client sets one.
func captureTimeOf(q querier, l *link) (int64, error) {
	p, err := getPhoto(context.TODO(), q, l.ID)
	if errors.Is(err, errNotFound) {
		return l.Created, nil
	}
	if err != nil {
		return 0, err
	}
	return p.CaptureTime, nil
}

// copyPhotosReq is the Photos object of a copy request.
type copyPhotosReq struct {
	ContentHash   string
	RelatedPhotos []struct{ LinkID, Name, NodePassphrase, Hash, ContentHash string }
}

// valid reports whether every required field is set; a nil object is valid.
func (p *copyPhotosReq) valid() bool {
	if p == nil {
		return true
	}
	if p.ContentHash == "" {
		return false
	}
	for _, r := range p.RelatedPhotos {
		if r.LinkID == "" || r.Name == "" || r.NodePassphrase == "" || r.Hash == "" || r.ContentHash == "" {
			return false
		}
	}
	return true
}

// copyTop is what the client sends for the top item of a copy: the item is
// re-encrypted for its new parent, everything below it is copied as it is.
// Optional values left nil or empty keep the original's.
type copyTop struct {
	parent, name, hash, pass                         string
	passSig, sigEmail, nameSigEmail, keySig, hashKey *string
}

// copyTree copies a file, or a folder with everything active below it, to a
// new parent on targetVolume and returns the new top link ID. The IDs of the
// cloned blocks are appended to cloned so a caller can remove them when its
// transaction does not commit. With wantProfile set, every copied key must
// meet that crypto profile (driveKeyMeets).
func (s *Server) copyTree(ctx context.Context, tx *sql.Tx, volumeID, targetVolume, wantProfile string, src *link, top copyTop, cloned *[]string) (string, error) {
	pick := func(sent *string, old sql.NullString) any {
		if sent != nil && *sent != "" {
			return *sent
		}
		return nullStr(old)
	}
	// The source tree is read in full before anything is inserted, so a
	// folder can be copied into itself. Parents come before their children.
	rows, err := tx.Query(`WITH RECURSIVE t(id, depth) AS (SELECT ?2, 0 UNION ALL
		SELECT l.id, t.depth+1 FROM links l JOIN t ON l.parent_id=t.id WHERE l.volume_id=?1 AND l.state=1)
		SELECT `+linkCols+` FROM links WHERE volume_id=?1 AND id IN (SELECT id FROM t)
		ORDER BY (SELECT depth FROM t WHERE t.id=links.id), seq`, volumeID, src.ID)
	if err != nil {
		return "", err
	}
	var tree []*link
	for rows.Next() {
		l, err := scanLink(rows)
		if err != nil {
			rows.Close()
			return "", err
		}
		tree = append(tree, l)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return "", err
	}
	if wantProfile != "" {
		for _, l := range tree {
			if !driveKeyMeets(wantProfile, l.NodeKey) {
				return "", errf(http.StatusUnprocessableEntity, codeNotAllowed,
					"This cannot be copied here: its keys do not use the "+wantProfile+" post-quantum profile")
			}
		}
	}
	height, err := store.SubtreeHeight(ctx, tx, volumeID, src.ID)
	if err != nil {
		return "", err
	}
	if err := s.checkFolderLimits(ctx, tx, targetVolume, top.parent, "", height); err != nil {
		return "", err
	}

	var size int64
	for _, l := range tree {
		var n int64
		if err := tx.QueryRow(`SELECT COALESCE(SUM(size),0) FROM blocks WHERE revision_id=? AND uploaded=1`,
			l.ActiveRevisionID.String).Scan(&n); err != nil {
			return "", err
		}
		size += n
	}
	used, maxSpace, err := s.volumeSpace(tx, targetVolume)
	if err != nil {
		return "", err
	}
	if used+size > maxSpace {
		return "", unprocessable(codeInsufficientSpace, "Storage quota exceeded")
	}
	if err := s.checkLinkCap(tx, targetVolume, len(tree)); err != nil {
		return "", err
	}

	now := store.Now()
	newIDs := map[string]string{}
	for _, l := range tree {
		newIDs[l.ID] = store.NewID()
	}
	for _, l := range tree {
		id, parent := newIDs[l.ID], newIDs[l.ParentID.String]
		name, hash, pass, passSig := l.Name, nullStr(l.NameHash), l.NodePass, any(l.NodePassSig)
		sigEmail, nameSigEmail := nullStr(l.SigEmail), nullStr(l.NameSigEmail)
		hashKey, keySig := nullStr(l.HashKey), nullStr(l.ContentKeySig)
		if l.ID == src.ID {
			parent, name, hash, pass = top.parent, top.name, top.hash, top.pass
			passSig = pick(top.passSig, sql.NullString{String: l.NodePassSig, Valid: true})
			sigEmail, nameSigEmail = pick(top.sigEmail, l.SigEmail), pick(top.nameSigEmail, l.NameSigEmail)
			if l.Type == linkFolder {
				hashKey = pick(top.hashKey, l.HashKey)
			} else {
				keySig = pick(top.keySig, l.ContentKeySig)
			}
		}
		var revID any
		if l.Type == linkFile && l.ActiveRevisionID.Valid {
			rev, err := getRevision(ctx, tx, l.ID, l.ActiveRevisionID.String)
			if err != nil {
				return "", err
			}
			newRev := store.NewID()
			revID = newRev
			if _, err := tx.Exec(`INSERT INTO revisions(id,link_id,volume_id,state,manifest_sig,xattr,signature_email,size,checksum_verified,created)
				VALUES(?,?,?,1,?,?,?,?,?,?)`, newRev, id, targetVolume, nullStr(rev.ManifestSig), nullStr(rev.XAttr),
				nullStr(rev.SigEmail), rev.Size, rev.ChecksumVerified, now); err != nil {
				return "", err
			}
			type block struct {
				id, key, hash    string
				kind, idx        int
				size             int64
				sig, email, verf sql.NullString
			}
			brows, err := tx.Query(`SELECT id, storage_key, kind, idx, hash, size, enc_signature, signature_email, verifier
				FROM blocks WHERE revision_id=? AND uploaded=1`, rev.ID)
			if err != nil {
				return "", err
			}
			var blocks []block
			for brows.Next() {
				var b block
				if err := brows.Scan(&b.id, &b.key, &b.kind, &b.idx, &b.hash, &b.size, &b.sig, &b.email, &b.verf); err != nil {
					brows.Close()
					return "", err
				}
				blocks = append(blocks, b)
			}
			if err := errors.Join(brows.Err(), brows.Close()); err != nil {
				return "", err
			}
			for _, b := range blocks {
				newBlock := store.NewID()
				if err := s.cloneBlock(blockKey(b.id, b.key), newBlock); err != nil {
					return "", err
				}
				*cloned = append(*cloned, newBlock)
				if _, err := tx.Exec(`INSERT INTO blocks(id,revision_id,volume_id,kind,idx,hash,size,enc_signature,signature_email,verifier,uploaded)
					VALUES(?,?,?,?,?,?,?,?,?,?,1)`, newBlock, newRev, targetVolume, b.kind, b.idx, b.hash, b.size,
					nullStr(b.sig), nullStr(b.email), nullStr(b.verf)); err != nil {
					return "", err
				}
			}
		}
		if _, err := tx.Exec(`INSERT INTO links(id,volume_id,parent_id,type,state,name,name_hash,node_key,node_passphrase,node_passphrase_sig,
			signature_email,name_signature_email,node_hash_key,xattr,mime,content_key_packet,content_key_packet_sig,active_revision_id,
			created,modified) VALUES(?,?,?,?,1,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			id, targetVolume, parent, l.Type, name, hash, l.NodeKey, pass, passSig, sigEmail, nameSigEmail, hashKey,
			nullStr(l.XAttr), nullStr(l.MIME), nullStr(l.ContentKeyPacket), keySig, revID, now, now); err != nil {
			return "", err
		}
		if isDocument(l) {
			// A Proton Docs document's content is its commits, not its
			// (empty) revision.
			if err := copyDocumentData(tx, volumeID, l.ID, targetVolume, id); err != nil {
				return "", err
			}
		}
		if err := addEvent(ctx, tx, targetVolume, evCreate, &link{ID: id, ParentID: sql.NullString{String: parent, Valid: true}, State: stateActive}); err != nil {
			return "", err
		}
	}
	return newIDs[src.ID], nil
}

// ---- Recently accessed ----

// readRights caches the caller's access per volume while a request checks
// many links; a nil entry means the caller cannot reach the volume.
type readRights map[string]*access

// canRead reports whether the caller may read a link that exists and is not
// an unfinished upload.
func (s *Server) canRead(rights readRights, q querier, userID, volumeID, linkID string) (bool, error) {
	a, seen := rights[volumeID]
	if !seen {
		var err error
		a, err = s.volumeAccessIn(q, userID, volumeID)
		if err != nil && !errors.Is(err, errNotFound) {
			return false, err
		}
		rights[volumeID] = a
	}
	if a == nil {
		return false, nil
	}
	var state int
	err := q.QueryRow(`SELECT state FROM links WHERE volume_id=? AND id=?`, volumeID, linkID).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && state == stateDraft) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	p, err := a.perms(q, linkID)
	return p&permRead == permRead, err
}

// reportRecentlyAccessed records when the caller last opened some items.
// Items the caller cannot reach, or that no longer exist, are left out
// without failing the rest of the report.
func (s *Server) reportRecentlyAccessed(c *ctx) (J, error) {
	var req struct {
		RecentlyAccessedItems []struct {
			VolumeID, LinkID string
			AccessTime       int64
		}
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if len(req.RecentlyAccessedItems) > recentlyAccessedMax {
		return nil, errBadInput
	}
	for _, it := range req.RecentlyAccessedItems {
		if it.VolumeID == "" || it.LinkID == "" || it.AccessTime <= 0 {
			return nil, errBadInput
		}
	}
	rights := readRights{}
	for _, it := range req.RecentlyAccessedItems {
		ok, err := s.canRead(rights, c.db(), c.userID, it.VolumeID, it.LinkID)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		at := min(it.AccessTime, store.Now()) // a clock that runs ahead must not pin an item to the top
		if _, err := c.db().Exec(`INSERT INTO recently_accessed(user_id,volume_id,link_id,access_time) VALUES(?,?,?,?)
			ON CONFLICT(user_id,volume_id,link_id) DO UPDATE SET access_time=GREATEST(recently_accessed.access_time, excluded.access_time)`,
			c.userID, it.VolumeID, it.LinkID, at); err != nil {
			return nil, err
		}
	}
	_, err := c.db().Exec(`DELETE FROM recently_accessed WHERE user_id=?1 AND rowid NOT IN
		(SELECT rowid FROM recently_accessed WHERE user_id=?1 ORDER BY access_time DESC, link_id LIMIT ?2)`, c.userID, recentlyAccessedKept)
	return J{}, err
}

// ---- Search ----

var semverRE = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$`)

// semver returns the numeric parts of a version, or false when it is not one.
func semver(v string) ([3]int, bool) {
	var out [3]int
	m := semverRE.FindStringSubmatch(v)
	if m == nil {
		return out, false
	}
	for i := range out {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

func semverLess(a, b string) bool {
	x, _ := semver(a)
	y, _ := semver(b)
	for i := range x {
		if x[i] != y[i] {
			return x[i] < y[i]
		}
	}
	return false
}

func decodeBase64(v string) ([]byte, bool) {
	if b, err := base64.StdEncoding.DecodeString(v); err == nil {
		return b, true
	}
	b, err := base64.RawStdEncoding.DecodeString(v)
	return b, err == nil
}

func (s *Server) getSearchKey(c *ctx) (J, error) {
	k, err := store.GetSearchKey(c.Context(), c.db(), c.userID)
	if errors.Is(err, store.ErrNotFound) {
		return J{"EncryptedSearchKey": nil, "Version": nil}, nil
	}
	if err != nil {
		return nil, err
	}
	return J{"EncryptedSearchKey": k.EncryptedKey, "Version": k.Version}, nil
}

// setSearchKey stores the user's search key, encrypted by the client. A key
// that exists is replaced only when the client names its current version,
// which it does after a password reset made the old key unreadable.
func (s *Server) setSearchKey(c *ctx) (J, error) {
	var req struct {
		EncryptedSearchKey string
		PreviousVersion    *int
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if b, ok := decodeBase64(req.EncryptedSearchKey); !ok || len(b) == 0 || len(req.EncryptedSearchKey) > 64<<10 {
		return nil, unprocessable(codeInvalidValue, "Invalid search key")
	}
	return J{}, s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		cur, err := store.GetSearchKey(c.Context(), tx, c.userID)
		version := cur.Version
		switch {
		case errors.Is(err, store.ErrNotFound):
			if req.PreviousVersion != nil {
				return unprocessable(codeInvalidRequirements, "Invalid previous version for updating the search key")
			}
		case err != nil:
			return err
		case req.PreviousVersion == nil:
			return unprocessable(codeAlreadyExists, "The user search key is already set")
		case *req.PreviousVersion != version:
			return unprocessable(codeInvalidRequirements, "Invalid previous version for updating the search key")
		}
		return store.PutSearchKey(c.Context(), tx, c.userID, store.SearchKey{EncryptedKey: req.EncryptedSearchKey, Version: version + 1})
	})
}

// extractionQueue tells a client which recently accessed nodes it should
// extract search data from next. A node is due when it has no extract, when
// it changed since its extract was made, or when the client has a newer
// extractor. Nodes handed out are reserved for the asking client until the
// deadline, so two clients do not do the same work.
func (s *Server) extractionQueue(c *ctx) (J, error) {
	var req struct {
		ClientUID           string
		ActiveSearch        bool
		Limit               int
		AvailableExtractors []struct{ Name, Version string }
	}
	if err := c.body400(&req); err != nil {
		return nil, err
	}
	if req.ClientUID == "" || len(req.ClientUID) > clientUIDMax {
		return nil, badRequest("ClientUID is required")
	}
	limit := req.Limit
	if limit <= 0 {
		limit = searchQueueDefault
	}
	limit = min(limit, searchBatchMax)
	now := store.Now()
	queue, upToDate := []J{}, []J{}
	full := false
	rights := readRights{}
	for _, ex := range req.AvailableExtractors {
		if _, ok := semver(ex.Version); !ok {
			return nil, badRequest("Extractor Version is not a valid semver version")
		}
		if ex.Name != extractorNodeMetadata {
			// Nothing is ever queued for an extractor this server does not know.
			upToDate = append(upToDate, J{"Extractor": ex.Name, "UpToDate": true})
			continue
		}
		rows, err := c.db().Query(`SELECT r.volume_id, r.link_id, (SELECT COALESCE(MAX(id),0) FROM events WHERE volume_id=r.volume_id AND link_id=r.link_id), COALESCE(l.active_revision_id,''),
			e.version, e.revision_id, e.link_event, i.version, i.revision_id, i.link_event, q.client_uid, q.deadline
			FROM recently_accessed r
			JOIN volumes v ON v.id=r.volume_id AND v.state=1
			JOIN links l ON l.volume_id=r.volume_id AND l.id=r.link_id AND l.state=1
			LEFT JOIN search_extracts e ON e.user_id=r.user_id AND e.volume_id=r.volume_id AND e.link_id=r.link_id AND e.extractor=?2
			LEFT JOIN search_issues i ON i.user_id=r.user_id AND i.volume_id=r.volume_id AND i.link_id=r.link_id AND i.extractor=?2
			LEFT JOIN search_leases q ON q.user_id=r.user_id AND q.volume_id=r.volume_id AND q.link_id=r.link_id AND q.extractor=?2
			WHERE r.user_id=?1 ORDER BY r.access_time DESC, r.link_id`, c.userID, ex.Name)
		if err != nil {
			return nil, err
		}
		type item struct{ volumeID, linkID string }
		var candidates, due []item
		pending := false // work is left that this answer does not hand out
		for rows.Next() {
			var it item
			var lastEvent int64
			var revID string
			var eVer, eRev, iVer, iRev, leaseUID sql.NullString
			var eMod, iMod, deadline sql.NullInt64
			if err := rows.Scan(&it.volumeID, &it.linkID, &lastEvent, &revID, &eVer, &eRev, &eMod, &iVer, &iRev, &iMod, &leaseUID, &deadline); err != nil {
				rows.Close()
				return nil, err
			}
			if eVer.Valid && eRev.String == revID && eMod.Int64 == lastEvent && !semverLess(eVer.String, ex.Version) {
				continue // the extract is current
			}
			if iVer.Valid && iRev.String == revID && iMod.Int64 == lastEvent && !semverLess(iVer.String, ex.Version) {
				continue // extraction failed on this very state; retrying would fail again
			}
			if leaseUID.Valid && leaseUID.String != req.ClientUID && deadline.Int64 > now {
				pending = true // another client is working on it
				continue
			}
			candidates = append(candidates, it)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return nil, err
		}
		for _, it := range candidates {
			ok, err := s.canRead(rights, c.db(), c.userID, it.volumeID, it.linkID)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue // access was lost since the node was opened
			}
			if len(due) == limit {
				pending, full = true, true
				break
			}
			due = append(due, it)
		}
		for _, it := range due {
			if _, err := c.db().Exec(`INSERT INTO search_leases(user_id,volume_id,link_id,extractor,client_uid,deadline) VALUES(?,?,?,?,?,?)
				ON CONFLICT(user_id,volume_id,link_id,extractor) DO UPDATE SET client_uid=excluded.client_uid, deadline=excluded.deadline`,
				c.userID, it.volumeID, it.linkID, ex.Name, req.ClientUID, now+searchLease); err != nil {
				return nil, err
			}
			queue = append(queue, J{"VolumeID": it.volumeID, "LinkID": it.linkID, "Extractors": []string{ex.Name}})
		}
		upToDate = append(upToDate, J{"Extractor": ex.Name, "UpToDate": len(due) == 0 && !pending})
	}
	// Both times are unix timestamps. A client that got a full queue may come
	// back as soon as it is done; otherwise it should wait, less long while
	// the user is searching.
	again := now + 300
	if req.ActiveSearch {
		again = now + 30
	}
	if full {
		again = now
	}
	return J{"Queue": queue, "UpToDate": upToDate, "BlockedExtractors": []any{},
		"DeadlineBy": now + searchLease, "RequestAgainAfter": again}, nil
}

type extractedItem struct {
	VolumeID, LinkID string
	RevisionID       *string
	Extractor        struct{ Name, Version string }
	Payload          struct {
		ExtractedData           string
		SearchBlobKeyForUser    string
		SearchBlobKeyForNodeKey struct {
			SearchBlobKeyForV1NodeKey *string
			SearchBlobKeyForV2NodeKey *string
		}
	} `json:"ExtractedSearchDataPayload"`
}

// extractTarget loads the node an extract or issue is about. It returns the
// revision the extract must refer to (the active revision of a file, "" for a
// folder) and the node's latest event ID. Every change of a node adds an
// event, so that ID tells later whether the extract still matches the node.
func (s *Server) extractTarget(q querier, userID, volumeID, linkID string, revisionID *string) (*link, string, int64, error) {
	l, rev, err := s.extractNode(q, userID, volumeID, linkID, revisionID)
	if err != nil {
		return nil, "", 0, err
	}
	var lastEvent int64
	err = q.QueryRow(`SELECT COALESCE(MAX(id),0) FROM events WHERE volume_id=? AND link_id=?`, volumeID, linkID).Scan(&lastEvent)
	return l, rev, lastEvent, err
}

func (s *Server) extractNode(q querier, userID, volumeID, linkID string, revisionID *string) (*link, string, error) {
	a, err := s.volumeAccessIn(q, userID, volumeID)
	if err != nil {
		return nil, "", err
	}
	l, err := a.link(q, linkID, permRead)
	if err != nil {
		return nil, "", err
	}
	if l.State != stateActive {
		return nil, "", errNotFound
	}
	if l.Type == linkFolder {
		return l, "", nil
	}
	if revisionID == nil || *revisionID == "" {
		return nil, "", unprocessable(codeInvalidRequirements, "RevisionID is required for every node except folders")
	}
	if *revisionID != l.ActiveRevisionID.String {
		return nil, "", unprocessable(codeInvalidRequirements, "The revision is not the current one")
	}
	return l, *revisionID, nil
}

// submitExtractedData stores encrypted search data for a batch of nodes and
// answers with one result per item. A request that is malformed is refused
// as a whole; an item whose node is gone or has changed fails on its own.
func (s *Server) submitExtractedData(c *ctx) (J, error) {
	var req struct {
		ClientUID     string
		ExtractedData []extractedItem
	}
	if err := c.body400(&req); err != nil {
		return nil, err
	}
	if req.ClientUID == "" {
		return nil, badRequest("ClientUID is required")
	}
	if len(req.ExtractedData) == 0 || len(req.ExtractedData) > searchBatchMax {
		return nil, badRequest("ExtractedData must hold between 1 and " + strconv.Itoa(searchBatchMax) + " items")
	}
	for i := range req.ExtractedData {
		it := &req.ExtractedData[i]
		if it.VolumeID == "" || it.LinkID == "" || it.Extractor.Version == "" || it.Extractor.Name != extractorNodeMetadata {
			return nil, badRequest("Invalid extracted data item")
		}
		_, okData := decodeBase64(it.Payload.ExtractedData)
		_, okKey := decodeBase64(it.Payload.SearchBlobKeyForUser)
		okV2 := true
		if v2 := it.Payload.SearchBlobKeyForNodeKey.SearchBlobKeyForV2NodeKey; v2 != nil {
			_, okV2 = decodeBase64(*v2)
		}
		if !okData || !okKey || !okV2 || it.Payload.SearchBlobKeyForUser == "" {
			return nil, errf(http.StatusBadRequest, codeInvalidValue, "Invalid base64 data")
		}
	}
	if _, err := store.GetSearchKey(c.Context(), c.db(), c.userID); errors.Is(err, store.ErrNotFound) {
		return nil, unprocessable(codeInvalidRequirements, "Search must be initialized before submitting extracted data")
	} else if err != nil {
		return nil, err
	}
	if len(req.ClientUID) > clientUIDMax {
		return nil, unprocessable(codeTooLarge, "ClientUID is too long")
	}
	for i := range req.ExtractedData {
		it := &req.ExtractedData[i]
		keys := it.Payload.SearchBlobKeyForNodeKey
		v1, v2 := keys.SearchBlobKeyForV1NodeKey != nil && *keys.SearchBlobKeyForV1NodeKey != "", keys.SearchBlobKeyForV2NodeKey != nil && *keys.SearchBlobKeyForV2NodeKey != ""
		if v1 == v2 {
			return nil, unprocessable(codeInvalidValue, "Exactly one of SearchBlobKeyForV1NodeKey and SearchBlobKeyForV2NodeKey must be set")
		}
		if v1 && len(*keys.SearchBlobKeyForV1NodeKey) > blobKeyV1Max {
			return nil, unprocessable(codeTooLarge, "SearchBlobKeyForV1NodeKey is too long")
		}
		if _, ok := semver(it.Extractor.Version); !ok {
			return nil, unprocessable(codeInvalidValue, "Extractor Version is not a valid semver version")
		}
		data, _ := decodeBase64(it.Payload.ExtractedData)
		if len(data) < extractMinSize {
			return nil, unprocessable(codeTooSmall, "Extracted data must be at least "+strconv.Itoa(extractMinSize)+" bytes")
		}
		if len(data) > extractMaxSize {
			return nil, unprocessable(codeTooLarge, "Extracted data must not exceed "+strconv.Itoa(extractMaxSize)+" bytes")
		}
	}
	responses := []J{}
	for i := range req.ExtractedData {
		it := &req.ExtractedData[i]
		err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
			l, revID, lastEvent, err := s.extractTarget(tx, c.userID, it.VolumeID, it.LinkID, it.RevisionID)
			if err != nil {
				return err
			}
			keys := it.Payload.SearchBlobKeyForNodeKey
			if _, err := tx.Exec(`INSERT INTO search_extracts(volume_id,link_id,extractor,version,revision_id,link_event,blob_id,data,
				user_id,key_user,key_v1,key_v2,client_uid,created) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)
				ON CONFLICT(user_id,volume_id,link_id,extractor) DO UPDATE SET version=excluded.version, revision_id=excluded.revision_id,
				link_event=excluded.link_event, blob_id=excluded.blob_id, data=excluded.data,
				key_user=excluded.key_user, key_v1=excluded.key_v1, key_v2=excluded.key_v2, client_uid=excluded.client_uid, created=excluded.created`,
				l.VolumeID, l.ID, it.Extractor.Name, it.Extractor.Version, revID, lastEvent, store.NewID(), it.Payload.ExtractedData,
				c.userID, it.Payload.SearchBlobKeyForUser, optStr(keys.SearchBlobKeyForV1NodeKey), optStr(keys.SearchBlobKeyForV2NodeKey),
				req.ClientUID, store.Now()); err != nil {
				return err
			}
			for _, table := range []string{"search_issues", "search_leases"} {
				if _, err := tx.Exec(`DELETE FROM `+table+` WHERE user_id=? AND volume_id=? AND link_id=? AND extractor=?`, c.userID, l.VolumeID, l.ID, it.Extractor.Name); err != nil {
					return err
				}
			}
			return nil
		})
		resp := J{"Code": codeOK}
		if err != nil {
			var ae *apiError
			if !errors.As(err, &ae) {
				return nil, err
			}
			resp = J{"Code": ae.Code, "Error": ae.Message, "Details": J{}}
		}
		responses = append(responses, J{"LinkID": it.LinkID, "VolumeID": it.VolumeID, "Extractor": it.Extractor.Name, "Response": resp})
	}
	return J{"Code": codeOKMany, "Responses": responses}, nil
}

// Search anchors mark a position in the recently accessed list. They are
// signed and bound to the user so that only anchors this server issued are
// accepted, and carry a random prefix so that clients cannot compare them.
func (s *Server) anchorMAC(userID string, payload []byte) []byte {
	m := hmac.New(sha256.New, s.secret)
	m.Write([]byte("search-anchor\x00" + userID + "\x00"))
	m.Write(payload)
	return m.Sum(nil)
}

func (s *Server) newAnchor(userID string, accessTime int64, linkID string) string {
	payload := make([]byte, 16, 16+len(linkID))
	rand.Read(payload[:8])
	binary.BigEndian.PutUint64(payload[8:], uint64(accessTime))
	payload = append(payload, linkID...)
	return base64.RawURLEncoding.EncodeToString(append(payload, s.anchorMAC(userID, payload)...))
}

func (s *Server) parseAnchor(userID, anchor string) (accessTime int64, linkID string, ok bool) {
	raw, err := base64.RawURLEncoding.DecodeString(anchor)
	if err != nil || len(raw) < 16+sha256.Size {
		return 0, "", false
	}
	payload, mac := raw[:len(raw)-sha256.Size], raw[len(raw)-sha256.Size:]
	if !hmac.Equal(mac, s.anchorMAC(userID, payload)) {
		return 0, "", false
	}
	return int64(binary.BigEndian.Uint64(payload[8:16])), string(payload[16:]), true
}

// listExtractedData returns the stored extracts of the caller's recently
// accessed nodes, most recently accessed first, one page at a time.
func (s *Server) listExtractedData(c *ctx) (J, error) {
	q := c.r.URL.Query()
	if ctxName := q.Get("Context"); ctxName != "" && ctxName != "RecentlyAccessed" {
		return nil, unprocessable(codeInvalidValue, "Context is not supported yet")
	}
	for _, name := range append(q["Extractor[]"], q["Extractor"]...) {
		if name != extractorNodeMetadata {
			return nil, unprocessable(codeInvalidValue, "Unknown extractor")
		}
	}
	var anchor any
	afterTime, afterID := int64(1)<<62, ""
	if a := q.Get("Anchor"); a != "" && a != "null" {
		var ok bool
		if afterTime, afterID, ok = s.parseAnchor(c.userID, a); !ok {
			return nil, unprocessable(codeInvalidValue, "Invalid anchor")
		}
		anchor = a
	}
	rows, err := c.db().Query(`SELECT r.volume_id, r.link_id, r.access_time, e.version, e.blob_id, e.data, e.key_user, e.key_v1, e.key_v2
		FROM recently_accessed r
		JOIN volumes v ON v.id=r.volume_id AND v.state=1
		JOIN links l ON l.volume_id=r.volume_id AND l.id=r.link_id AND l.state=1
		LEFT JOIN search_extracts e ON e.user_id=r.user_id AND e.volume_id=r.volume_id AND e.link_id=r.link_id AND e.extractor=?2
		WHERE r.user_id=?1 AND (r.access_time<?3 OR (r.access_time=?3 AND r.link_id>?4))
		ORDER BY r.access_time DESC, r.link_id LIMIT ?5`, c.userID, extractorNodeMetadata, afterTime, afterID, searchPageSize+1)
	if err != nil {
		return nil, err
	}
	type row struct {
		volumeID, linkID                         string
		accessTime                               int64
		version, blobID, data, keyUser, kV1, kV2 sql.NullString
	}
	var page []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.volumeID, &r.linkID, &r.accessTime, &r.version, &r.blobID, &r.data, &r.keyUser, &r.kV1, &r.kV2); err != nil {
			rows.Close()
			return nil, err
		}
		page = append(page, r)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	more := len(page) > searchPageSize
	if more {
		page = page[:searchPageSize]
	}
	items := []J{}
	complete := true
	rights := readRights{}
	for _, r := range page {
		anchor = s.newAnchor(c.userID, r.accessTime, r.linkID)
		ok, err := s.canRead(rights, c.db(), c.userID, r.volumeID, r.linkID)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue // access was lost since the node was opened
		}
		if !r.version.Valid {
			complete = false
			continue
		}
		items = append(items, J{
			"VolumeID": r.volumeID, "LinkID": r.linkID, "ExtractedBlobDataID": r.blobID.String, "LastAccessedAt": r.accessTime,
			"Extractor": J{"Name": extractorNodeMetadata, "Version": r.version.String},
			"ExtractedSearchDataPayload": J{
				"ExtractedData": r.data.String, "SearchBlobKeyForUser": nullStr(r.keyUser),
				"SearchBlobKeyForNodeKey": J{"SearchBlobKeyForV1NodeKey": nullStr(r.kV1), "SearchBlobKeyForV2NodeKey": nullStr(r.kV2)},
			},
		})
	}
	return J{"ExtractedData": items, "ExtractsFullyUpToDate": complete && !more, "Anchor": anchor}, nil
}

var extractionIssueReasons = map[string]bool{
	"DECRYPTION_KEY": true, "DECRYPTION_NAME": true, "DECRYPTION_CONTENT": true, "EXTRACTING": true, "OTHER": true,
}

// reportExtractionIssues records nodes a client could not extract, so that
// the queue stops offering them until they change or a newer extractor asks.
func (s *Server) reportExtractionIssues(c *ctx) (J, error) {
	var req struct {
		ExtractionIssues []struct {
			ClientUID, VolumeID, LinkID string
			RevisionID                  *string
			Extractor                   struct{ Name, Version string }
			Reason                      string
		}
	}
	if err := c.body400(&req); err != nil {
		return nil, err
	}
	if len(req.ExtractionIssues) == 0 || len(req.ExtractionIssues) > searchBatchMax {
		return nil, badRequest("ExtractionIssues must hold between 1 and " + strconv.Itoa(searchBatchMax) + " items")
	}
	for _, it := range req.ExtractionIssues {
		_, okVersion := semver(it.Extractor.Version)
		if it.ClientUID == "" || len(it.ClientUID) > clientUIDMax || it.VolumeID == "" || it.LinkID == "" ||
			it.Extractor.Name != extractorNodeMetadata || !okVersion || !extractionIssueReasons[it.Reason] {
			return nil, badRequest("Invalid extraction issue")
		}
	}
	return J{}, s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		for _, it := range req.ExtractionIssues {
			l, revID, lastEvent, err := s.extractTarget(tx, c.userID, it.VolumeID, it.LinkID, it.RevisionID)
			if errors.Is(err, errNotFound) {
				continue // the node is gone, so there is nothing left to retry
			}
			if err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO search_issues(user_id,volume_id,link_id,extractor,version,revision_id,link_event,reason,client_uid,created)
				VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(user_id,volume_id,link_id,extractor) DO UPDATE SET version=excluded.version,
				revision_id=excluded.revision_id, link_event=excluded.link_event, reason=excluded.reason,
				client_uid=excluded.client_uid, created=excluded.created`,
				c.userID, l.VolumeID, l.ID, it.Extractor.Name, it.Extractor.Version, revID, lastEvent, it.Reason, it.ClientUID, store.Now()); err != nil {
				return err
			}
			if _, err := tx.Exec(`DELETE FROM search_leases WHERE user_id=? AND volume_id=? AND link_id=? AND extractor=?`, c.userID, l.VolumeID, l.ID, it.Extractor.Name); err != nil {
				return err
			}
		}
		return nil
	})
}
