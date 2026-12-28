package server

// Photos volumes, the photo timeline and albums.
//
// A photos volume is an ordinary volume with a row in photo_volumes. Its root
// share has type 4 and its root folder holds the timeline: a photo is a file
// link under the root with a row in photos (capture time, content hash and,
// for the secondary parts of a live or burst photo, the main photo's link).
//
// An album is a link of type 3 under the root. Photos reach an album in two
// ways: added from the timeline (a row in album_photos, which holds the name
// and passphrase the client re-encrypted for the album's key) or uploaded
// straight into it (the album is the link's parent, and the photo is not in
// the timeline).

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/store"
)

const (
	linkAlbum = 3

	shareTypePhotos = 4

	volumeTypeRegular = 1
	volumeTypePhotos  = 2

	codeAccepted      = 1002
	codeAlbumLimit    = 200300
	codeAlbumNotEmpty = 200302

	tagFavorite = 0
	maxTag      = 9

	maxAlbumsPerVolume     = 10000
	maxPhotosPerAlbum      = 100000
	timelinePageSize       = 500
	tagMigrationClientLife = 3600 // seconds a client keeps its claim on the tag migration
)

func (s *Server) photoRoutes() {
	s.handle("GET /drive/v2/shares/photos", true, s.getPhotoShare)
	s.handle("POST /drive/photos/volumes", true, s.createPhotoVolume)
	s.handle("GET /drive/volumes/{volumeID}/photos", true, s.listTimeline)
	s.handle("POST /drive/volumes/{volumeID}/photos/duplicates", true, s.findTimelineDuplicates)
	s.handle("POST /drive/volumes/{volumeID}/photos/share", true, s.createLegacyPhotoShare)
	s.handle("DELETE /drive/volumes/{volumeID}/photos/share/{shareID}", true, s.deleteLegacyPhotoShare)

	pv := "/drive/photos/volumes/{volumeID}"
	s.handle("POST "+pv+"/links", true, s.loadPhotoLinks)
	s.handle("PUT "+pv+"/links/transfer-multiple", true, func(c *ctx) (J, error) { return s.transferPhotos(c, false) })
	s.handle("PUT "+pv+"/recover-multiple", true, func(c *ctx) (J, error) { return s.transferPhotos(c, true) })
	s.handle("PUT "+pv+"/links/{linkID}/capture-time", true, s.setCaptureTime)
	s.handle("POST "+pv+"/links/{linkID}/favorite", true, s.favoritePhoto)
	s.handle("POST "+pv+"/links/{linkID}/tags", true, func(c *ctx) (J, error) { return s.changeTags(c, true) })
	s.handle("DELETE "+pv+"/links/{linkID}/tags", true, func(c *ctx) (J, error) { return s.changeTags(c, false) })
	s.handle("PUT "+pv+"/links/{linkID}/revisions/{revisionID}/xattr", true, s.updatePhotoXAttr)
	s.handle("GET "+pv+"/tags-migration", true, s.getTagMigration)
	s.handle("POST "+pv+"/tags-migration", true, s.setTagMigration)

	s.handle("GET "+pv+"/albums", true, s.listAlbums)
	s.handle("POST "+pv+"/albums", true, s.createAlbum)
	s.handle("POST /drive/v3/photos/volumes/{volumeID}/albums", true, s.createAlbumV3)
	s.handle("PUT "+pv+"/albums/{linkID}", true, s.updateAlbum)
	s.handle("DELETE "+pv+"/albums/{linkID}", true, s.deleteAlbum)
	s.handle("GET "+pv+"/albums/{linkID}/children", true, s.listAlbumChildren)
	s.handle("POST "+pv+"/albums/{linkID}/add-multiple", true, s.addToAlbum)
	s.handle("POST "+pv+"/albums/{linkID}/remove-multiple", true, s.removeFromAlbum)
	s.handle("POST "+pv+"/albums/{linkID}/duplicates", true, s.findAlbumDuplicates)

	s.handle("GET /drive/photos/albums/shared-with-me", true, s.albumsSharedWithMe)
	s.handle("GET /drive/photos/migrate-legacy", true, s.legacyMigrationStatus)
	s.handle("POST /drive/photos/migrate-legacy", true, s.startLegacyMigration)
	// Same report as POST /drive/recently-accessed-items (misc.go).
	s.handle("POST /drive/photos/recently-accessed-items", true, s.reportRecentlyAccessed)
}

// ---------------------------------------------------------------------------
// Helpers

// volumeType is 2 for a photos volume and 1 for a regular one.
func volumeType(q querier, volumeID string) int {
	var n int
	q.QueryRow(`SELECT COUNT(*) FROM photo_volumes WHERE volume_id=?`, volumeID).Scan(&n)
	if n > 0 {
		return volumeTypePhotos
	}
	var orgID string
	if q.QueryRow(`SELECT org_id FROM volumes WHERE id=?`, volumeID).Scan(&orgID); orgID != "" {
		return volumeTypeOrganization
	}
	return volumeTypeRegular
}

// ownVolume checks that the caller owns the volume in the path. Photos and
// albums are not shared between users yet, so every photo route is owner-only.
func (c *ctx) ownVolume() (string, error) {
	a, err := c.access()
	if err != nil {
		return "", err
	}
	if err := a.ownerOnly(); err != nil {
		return "", err
	}
	return a.volumeID, nil
}

// ownerAccess is the access of a volume's owner, for rendering links.
func ownerAccess(userID, volumeID string) *access {
	return &access{userID: userID, volumeID: volumeID, owner: true, roots: map[string]int{}}
}

// photoAccess resolves the caller's rights in the photos volume in the path:
// its owner, or a member of an album shared from it.
func (c *ctx) photoAccess() (*access, error) {
	a, err := c.access()
	if err != nil {
		return nil, err
	}
	if volumeType(c.db(), a.volumeID) != volumeTypePhotos {
		return nil, errf(http.StatusUnprocessableEntity, codeNotExists, "Volume does not exist, or is not photo volume")
	}
	return a, nil
}

// photoVolume checks that the volume in the path is a photos volume of the caller.
func (c *ctx) photoVolume() (string, error) {
	volumeID, err := c.ownVolume()
	if err != nil {
		return "", err
	}
	if volumeType(c.db(), volumeID) != volumeTypePhotos {
		return "", errf(http.StatusUnprocessableEntity, codeNotExists, "Volume does not exist, or is not photo volume")
	}
	return volumeID, nil
}

// userPhotoVolume returns the caller's active photos volume.
func (s *Server) userPhotoVolume(q querier, userID string) (string, error) {
	var id string
	err := q.QueryRow(`SELECT p.volume_id FROM photo_volumes p JOIN volumes v ON v.id=p.volume_id
		WHERE p.user_id=? AND v.state=1 AND v.locked=0 ORDER BY v.created LIMIT 1`, userID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errf(http.StatusUnprocessableEntity, codeNotExists, "Photo volume does not exist")
	}
	return id, err
}

// volumeRoot returns the root folder of a volume.
func volumeRoot(q querier, volumeID string) (string, error) {
	var root string
	err := q.QueryRow(`SELECT s.link_id FROM volumes v JOIN shares s ON s.id=v.share_id WHERE v.id=?`, volumeID).Scan(&root)
	return root, err
}

// optBody decodes an optional JSON body; an empty body leaves v untouched.
func (c *ctx) optBody(v any) error {
	b, err := io.ReadAll(http.MaxBytesReader(c.w, c.r.Body, 8<<20))
	if err != nil {
		return errBadInput
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return nil
	}
	if json.Unmarshal(b, v) != nil {
		return errBadInput
	}
	return checkLengths(v)
}

func queryBool(v string, def bool) bool {
	switch strings.ToLower(v) {
	case "1", "true":
		return true
	case "0", "false":
		return false
	}
	return def
}

// perLinkResult renders one entry of a multi-response.
func perLinkResult(id string, err error) (J, error) {
	resp := J{"Code": codeOK}
	if err != nil {
		var ae *apiError
		if !errors.As(err, &ae) {
			return nil, err
		}
		resp = J{"Code": ae.Code, "Error": ae.Message}
		if ae.Details != nil {
			resp["Details"] = ae.Details
		}
	}
	return J{"LinkID": id, "Response": resp}, nil
}

func validTags(tags []int) error {
	for _, t := range tags {
		if t < 0 || t > maxTag {
			return errf(http.StatusUnprocessableEntity, codeInvalidValue, "Unknown tag")
		}
	}
	return nil
}

func scanStrings(rows *sql.Rows, err error) ([]string, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------------------
// Photo metadata

// photoCommit is the Photo object a client sends when it commits a revision.
type photoCommit struct {
	CaptureTime     int64
	ContentHash     string
	MainPhotoLinkID *string
	Exif            *string // deprecated, ignored
	Tags            []int
}

type photoRow struct {
	CaptureTime int64
	ContentHash string
	Main        sql.NullString
}

func getPhoto(q querier, linkID string) (*photoRow, error) {
	p := &photoRow{}
	err := q.QueryRow(`SELECT capture_time, content_hash, main_link_id FROM photos WHERE link_id=?`, linkID).
		Scan(&p.CaptureTime, &p.ContentHash, &p.Main)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	return p, err
}

// savePhoto stores the photo metadata of a revision being committed. It is
// called by commit for every volume and does nothing outside photos volumes.
func savePhoto(tx *sql.Tx, volumeID string, l *link, p *photoCommit) error {
	if volumeType(tx, volumeID) != volumeTypePhotos {
		return nil
	}
	if p == nil {
		// A new revision of an existing photo keeps the photo's metadata.
		if _, err := getPhoto(tx, l.ID); err == nil {
			return nil
		}
		return errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "Files on a photos volume need photo metadata")
	}
	if p.ContentHash == "" {
		return errBadInput
	}
	if err := validTags(p.Tags); err != nil {
		return err
	}
	main := optStr(p.MainPhotoLinkID)
	if main != nil {
		mainID := main.(string)
		m, err := getLink(context.TODO(), tx, volumeID, mainID)
		if err != nil || m.Type != linkFile || m.ID == l.ID {
			return errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "The main photo does not exist")
		}
		mp, err := getPhoto(tx, mainID)
		if err != nil || mp.Main.Valid {
			return errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "The main photo is not a main photo")
		}
	}
	if _, err := tx.Exec(`INSERT INTO photos(link_id,volume_id,capture_time,content_hash,main_link_id) VALUES(?,?,?,?,?)
		ON CONFLICT(link_id) DO UPDATE SET capture_time=excluded.capture_time, content_hash=excluded.content_hash,
		main_link_id=excluded.main_link_id`, l.ID, volumeID, p.CaptureTime, p.ContentHash, main); err != nil {
		return err
	}
	if p.Tags != nil {
		if _, err := tx.Exec(`DELETE FROM photo_tags WHERE link_id=?`, l.ID); err != nil {
			return err
		}
		for _, t := range p.Tags {
			if _, err := tx.Exec(`INSERT INTO photo_tags(link_id,tag) VALUES(?,?) ON CONFLICT DO NOTHING`, l.ID, t); err != nil {
				return err
			}
		}
	}
	return touchAlbum(tx, l.ParentID.String)
}

// touchAlbum records activity on an album; other IDs are ignored.
func touchAlbum(q querier, id string) error {
	_, err := q.Exec(`UPDATE albums SET last_activity=? WHERE link_id=?`, store.Now(), id)
	return err
}

func photoTags(q querier, linkID string) ([]int, error) {
	rows, err := q.Query(`SELECT tag FROM photo_tags WHERE link_id=? ORDER BY tag`, linkID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []int{}
	for rows.Next() {
		var t int
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// relatedPhotoIDs lists the active secondary photos of a main photo.
func relatedPhotoIDs(q querier, mainID string) ([]string, error) {
	return scanStrings(q.Query(`SELECT l.id FROM photos p JOIN links l ON l.id=p.link_id
		WHERE p.main_link_id=? AND l.state=1 ORDER BY l.seq`, mainID))
}

// relatedItems renders the secondary photos of a main photo for listings.
// Inside an album the name and content hashes are the album copy's when there
// is one: added photos carry hashes keyed with the album's NodeHashKey.
func relatedItems(q querier, mainID, albumID string) ([]J, error) {
	rows, err := q.Query(`SELECT l.id, p.capture_time, COALESCE(ap.content_hash, p.content_hash), COALESCE(ap.name_hash, l.name_hash, '')
		FROM photos p JOIN links l ON l.id=p.link_id LEFT JOIN album_photos ap ON ap.link_id=l.id AND ap.album_id=?
		WHERE p.main_link_id=? AND l.state=1 ORDER BY l.seq`, albumID, mainID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []J{}
	for rows.Next() {
		var id, contentHash, hash string
		var capture int64
		if err := rows.Scan(&id, &capture, &contentHash, &hash); err != nil {
			return nil, err
		}
		out = append(out, J{"LinkID": id, "CaptureTime": capture, "Hash": hash, "ContentHash": contentHash})
	}
	return out, rows.Err()
}

// missingRelated reports the secondary photos of a main photo that a batch left out.
func missingRelated(q querier, l *link, batch map[string]bool) error {
	related, err := relatedPhotoIDs(q, l.ID)
	if err != nil {
		return err
	}
	missing := []string{}
	for _, id := range related {
		if !batch[id] {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		return &apiError{Status: http.StatusUnprocessableEntity, Code: codeInvalidRequirements,
			Message: "All main photos have to be sent with related photos", Details: J{"Missing": missing}}
	}
	return nil
}

// photoLink loads a photo file link on the volume.
func photoLink(q querier, volumeID, linkID string) (*link, *photoRow, error) {
	l, err := getLink(context.TODO(), q, volumeID, linkID)
	if err != nil {
		return nil, nil, err
	}
	if l.Type != linkFile {
		return nil, nil, errNotFound
	}
	p, err := getPhoto(q, l.ID)
	if err != nil {
		return nil, nil, err
	}
	return l, p, nil
}

// ---------------------------------------------------------------------------
// Albums

type albumRow struct {
	Locked       bool
	Cover        sql.NullString
	LastActivity int64
}

func getAlbum(q querier, volumeID, id string) (*link, *albumRow, error) {
	l, err := getLink(context.TODO(), q, volumeID, id)
	if errors.Is(err, errNotFound) || (err == nil && l.Type != linkAlbum) {
		return nil, nil, errf(http.StatusUnprocessableEntity, codeNotExists, "The album does not exist")
	}
	if err != nil {
		return nil, nil, err
	}
	a := &albumRow{}
	if err := q.QueryRow(`SELECT locked, cover_link_id, last_activity FROM albums WHERE link_id=?`, id).
		Scan(&a.Locked, &a.Cover, &a.LastActivity); err != nil {
		return nil, nil, err
	}
	return l, a, nil
}

// albumPhotoCount counts the main photos in an album, added or uploaded.
func albumPhotoCount(q querier, albumID string) (int, error) {
	var n int
	err := q.QueryRow(`SELECT COUNT(*) FROM (
		SELECT ap.link_id FROM album_photos ap JOIN links l ON l.id=ap.link_id JOIN photos p ON p.link_id=l.id
			WHERE ap.album_id=?1 AND l.state=1 AND p.main_link_id IS NULL
		UNION
		SELECT l.id FROM links l JOIN photos p ON p.link_id=l.id WHERE l.parent_id=?1 AND l.state=1 AND p.main_link_id IS NULL)`,
		albumID).Scan(&n)
	return n, err
}

// inAlbum reports whether a photo was added to or uploaded into an album.
func inAlbum(q querier, albumID string, l *link) (bool, error) {
	if l.ParentID.String == albumID {
		return true, nil
	}
	var n int
	err := q.QueryRow(`SELECT COUNT(*) FROM album_photos WHERE album_id=? AND link_id=?`, albumID, l.ID).Scan(&n)
	return n > 0, err
}

// albumSummary is the album entry of album listings.
func albumSummary(q querier, l *link, a *albumRow) (J, error) {
	count, err := albumPhotoCount(q, l.ID)
	if err != nil {
		return nil, err
	}
	var shareID any
	var id string
	if err := q.QueryRow(`SELECT id FROM shares WHERE volume_id=? AND link_id=? AND type=2`, l.VolumeID, l.ID).Scan(&id); err == nil {
		shareID = id
	}
	return J{"Locked": a.Locked, "LastActivityTime": a.LastActivity, "PhotoCount": count, "LinkID": l.ID,
		"VolumeID": l.VolumeID, "ShareID": shareID, "CoverLinkID": nullStr(a.Cover)}, nil
}

// ---------------------------------------------------------------------------
// Link details

// photoAlbumsOf lists the albums a photo belongs to.
func photoAlbumsOf(q querier, l *link, contentHash string) ([]J, error) {
	rows, err := q.Query(`SELECT album_id, name_hash, content_hash, added FROM album_photos WHERE link_id=? ORDER BY added`, l.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []J{}
	for rows.Next() {
		var album, hash, ch string
		var added int64
		if err := rows.Scan(&album, &hash, &ch, &added); err != nil {
			return nil, err
		}
		out = append(out, J{"AlbumLinkID": album, "Hash": hash, "ContentHash": ch, "AddedTime": added})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if l.ParentID.Valid {
		var parentType int
		if err := q.QueryRow(`SELECT type FROM links WHERE id=?`, l.ParentID.String).Scan(&parentType); err == nil && parentType == linkAlbum {
			out = append(out, J{"AlbumLinkID": l.ParentID.String, "Hash": l.NameHash.String, "ContentHash": contentHash, "AddedTime": l.Created})
		}
	}
	return out, nil
}

// memberPhotoView adapts a photo's details for an album member, who cannot
// see the owner's photos root. A photo that was added to a shared album
// (not uploaded into it) is shown as Proton does: with no parent, and with
// the name and passphrase that were encrypted to the album's key when it was
// added, so that the client unlocks it through the album (Photo.Albums).
// Albums the member is not in are left out of the list.
func (s *Server) memberPhotoView(q querier, a *access, l *link, link J, albums []J) ([]J, error) {
	parentVisible := false
	if l.ParentID.Valid {
		p, err := a.perms(q, l.ParentID.String)
		if err != nil {
			return nil, err
		}
		parentVisible = p != 0
	}
	shared, err := a.sharedAlbumsOf(q, l.ID)
	if err != nil {
		return nil, err
	}
	keep := map[string]bool{}
	for _, id := range shared {
		keep[id] = true
	}
	if parentVisible {
		keep[l.ParentID.String] = true
	}
	visible := []J{}
	for _, al := range albums {
		if keep[al["AlbumLinkID"].(string)] {
			visible = append(visible, al)
		}
	}
	if parentVisible || len(shared) == 0 {
		return visible, nil
	}
	var name, hash, pass string
	var passSig, sigEmail, nameSigEmail sql.NullString
	if err := q.QueryRow(`SELECT name, name_hash, node_passphrase, node_passphrase_sig, signature_email, name_signature_email
		FROM album_photos WHERE album_id=? AND link_id=?`, shared[0], l.ID).
		Scan(&name, &hash, &pass, &passSig, &sigEmail, &nameSigEmail); err != nil {
		return nil, err
	}
	link["ParentLinkID"], link["Name"], link["NameHash"], link["NodePassphrase"] = nil, name, hash, pass
	link["NameSignatureEmail"] = nullStr(nameSigEmail)
	// Re-encrypting the passphrase to the album's key keeps its plaintext, so
	// the photo's own passphrase signature still holds unless one was sent.
	if passSig.Valid && passSig.String != "" {
		link["NodePassphraseSignature"], link["SignatureEmail"] = passSig.String, nullStr(sigEmail)
	}
	// The album the client unlocks the photo with comes first.
	for i, al := range visible {
		if al["AlbumLinkID"] == shared[0] {
			visible[0], visible[i] = visible[i], visible[0]
		}
	}
	return visible, nil
}

// photoLinkJSON renders a link of a photos volume: a photo, an album or a folder.
func (s *Server) photoLinkJSON(q querier, a *access, l *link, email string) (J, error) {
	switch l.Type {
	case linkAlbum:
		folderLike := *l
		folderLike.Type = linkFolder
		out, err := s.linkJSON(q, a, &folderLike, email)
		if err != nil {
			return nil, err
		}
		out["Link"].(J)["Type"] = linkAlbum
		_, al, err := getAlbum(q, l.VolumeID, l.ID)
		if err != nil {
			return nil, err
		}
		count, err := albumPhotoCount(q, l.ID)
		if err != nil {
			return nil, err
		}
		delete(out, "Folder")
		delete(out, "File")
		out["Photo"] = nil
		out["Album"] = J{"Hidden": false, "Locked": al.Locked, "CoverLinkID": nullStr(al.Cover), "LastActivityTime": al.LastActivity,
			"PhotoCount": count, "NodeHashKey": nullStr(l.HashKey), "XAttr": nullStr(l.XAttr)}
		return out, nil
	case linkFile:
		out, err := s.linkJSON(q, a, l, email)
		if err != nil {
			return nil, err
		}
		photo := out["File"].(J)
		delete(out, "File")
		delete(out, "Folder")
		if rev, ok := photo["ActiveRevision"].(J); ok {
			delete(rev, "Photo")
		}
		p, err := getPhoto(q, l.ID)
		if errors.Is(err, errNotFound) {
			// A draft: the photo metadata arrives with the first commit.
			photo["CaptureTime"], photo["MainPhotoLinkID"], photo["ContentHash"] = nil, nil, nil
			photo["RelatedPhotosLinkIDs"], photo["Albums"], photo["Tags"] = []string{}, []J{}, []int{}
			out["Photo"] = photo
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		related, err := relatedPhotoIDs(q, l.ID)
		if err != nil {
			return nil, err
		}
		albums, err := photoAlbumsOf(q, l, p.ContentHash)
		if err != nil {
			return nil, err
		}
		tags, err := photoTags(q, l.ID)
		if err != nil {
			return nil, err
		}
		if !a.owner {
			if albums, err = s.memberPhotoView(q, a, l, out["Link"].(J), albums); err != nil {
				return nil, err
			}
		}
		photo["CaptureTime"], photo["MainPhotoLinkID"], photo["ContentHash"] = p.CaptureTime, nullStr(p.Main), p.ContentHash
		photo["RelatedPhotosLinkIDs"], photo["Albums"], photo["Tags"] = related, albums, tags
		out["Photo"] = photo
		return out, nil
	}
	out, err := s.linkJSON(q, a, l, email)
	if err != nil {
		return nil, err
	}
	out["Photo"] = nil
	delete(out, "File")
	return out, nil
}

// albumMIMEType is the MIME type albums carry (ALBUM_MEDIA_TYPE in the SDK).
// The iOS Link model requires a string, so an album never sends null.
const albumMIMEType = "Album"

// legacyAlbumProperties fills the album fields of a flat (legacy) link:
// AlbumProperties and the album MIME type, with no file or folder properties.
func legacyAlbumProperties(q querier, l *link, out J) error {
	_, al, err := getAlbum(q, l.VolumeID, l.ID)
	if err != nil {
		return err
	}
	count, err := albumPhotoCount(q, l.ID)
	if err != nil {
		return err
	}
	out["MIMEType"], out["XAttr"] = albumMIMEType, nullStr(l.XAttr)
	out["AlbumProperties"] = J{"Locked": al.Locked, "CoverLinkID": nullStr(al.Cover), "LastActivityTime": al.LastActivity,
		"PhotoCount": count, "NodeHashKey": nullStr(l.HashKey)}
	return nil
}

// legacyPhotoProperties fills the photo fields of a flat (legacy) file link
// on a photos volume: PhotoProperties and the Photo of the active revision.
// Files without photo metadata (drafts, regular volumes) are left as they are.
func legacyPhotoProperties(q querier, l *link, out, fileProps J) error {
	p, err := getPhoto(q, l.ID)
	if errors.Is(err, errNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	albums, err := photoAlbumsOf(q, l, p.ContentHash)
	if err != nil {
		return err
	}
	tags, err := photoTags(q, l.ID)
	if err != nil {
		return err
	}
	out["PhotoProperties"] = J{"Albums": albums, "Tags": tags}
	if rev, ok := fileProps["ActiveRevision"].(J); ok {
		related, err := relatedPhotoIDs(q, l.ID)
		if err != nil {
			return err
		}
		rev["Photo"] = J{"LinkID": l.ID, "CaptureTime": p.CaptureTime, "MainPhotoLinkID": nullStr(p.Main),
			"RelatedPhotosLinkIDs": related, "Hash": l.NameHash.String, "ContentHash": p.ContentHash, "Exif": nil}
	}
	return nil
}

func (s *Server) loadPhotoLinks(c *ctx) (J, error) {
	a, err := c.photoAccess()
	if err != nil {
		return nil, err
	}
	volumeID := a.volumeID
	ids, err := c.linkIDs()
	if err != nil {
		return nil, err
	}
	// Members of an album shared from this volume read its album and photos
	// too (memberPhotoView); links carry the owner's address either way.
	email, err := s.ownerEmail(c.db(), volumeID)
	if err != nil {
		return nil, err
	}
	out := []J{}
	for _, id := range ids {
		l, err := getLink(c.Context(), c.db(), volumeID, id)
		if errors.Is(err, errNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !a.owner {
			if err := a.need(c.db(), id, permRead); errors.Is(err, errNotFound) {
				continue
			} else if err != nil {
				return nil, err
			}
			if l.State == stateDraft {
				continue
			}
		}
		j, err := s.photoLinkJSON(c.db(), a, l, email)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return J{"Links": out}, nil
}

// ---------------------------------------------------------------------------
// Volume and share

func (s *Server) getPhotoShare(c *ctx) (J, error) {
	volumeID, err := s.userPhotoVolume(c.db(), c.userID)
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
	root, err := getLink(c.Context(), c.db(), volumeID, linkID)
	if err != nil {
		return nil, err
	}
	email, err := s.primaryEmail(c.userID)
	if err != nil {
		return nil, err
	}
	rootJSON, err := s.linkJSON(c.db(), ownerAccess(c.userID, volumeID), root, email)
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

func (s *Server) createPhotoVolume(c *ctx) (J, error) {
	var req struct {
		Share struct {
			AddressID, Key, Passphrase, PassphraseSignature string
			AddressKeyID                                    *string
		}
		Link struct {
			Name, NodeKey, NodePassphrase, NodePassphraseSignature, NodeHashKey string
		}
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	sh, ln := req.Share, req.Link
	if sh.Key == "" || sh.Passphrase == "" || sh.PassphraseSignature == "" || ln.Name == "" || ln.NodeKey == "" ||
		ln.NodePassphrase == "" || ln.NodePassphraseSignature == "" || ln.NodeHashKey == "" {
		return nil, errBadInput
	}
	if err := s.requireDriveKeys(c, sh.Key, ln.NodeKey); err != nil {
		return nil, err
	}
	var email, keyID string
	err := c.db().QueryRow(`SELECT a.email, k.id FROM addresses a JOIN address_keys k ON k.address_id=a.id AND k.is_primary=1
		WHERE a.id=? AND a.user_id=? ORDER BY k.key_version DESC LIMIT 1`, sh.AddressID, c.userID).Scan(&email, &keyID)
	email = publicEmail(email) // a guest's address, as the clients know it (org_guests.go)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Unknown address")
	}
	if err != nil {
		return nil, err
	}
	if sh.AddressKeyID != nil && *sh.AddressKeyID != "" && *sh.AddressKeyID != keyID {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "The address key is not the primary key of the address")
	}
	volumeID, shareID, linkID, now := store.NewID(), store.NewID(), store.NewID(), store.Now()
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM photo_volumes p JOIN volumes v ON v.id=p.volume_id WHERE p.user_id=? AND v.state=1 AND v.locked=0`,
			c.userID).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return errf(http.StatusUnprocessableEntity, codeAlreadyExists, "A volume is already active")
		}
		if _, err := tx.Exec(`INSERT INTO volumes(id,user_id,state,share_id,created,modified) VALUES(?,?,1,?,?,?)`,
			volumeID, c.userID, shareID, now, now); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO photo_volumes(volume_id,user_id) VALUES(?,?)`, volumeID, c.userID); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO shares(id,volume_id,type,link_id,creator,address_id,address_key_id,key,passphrase,passphrase_sig,created)
			VALUES(?,?,?,?,?,?,?,?,?,?,?)`, shareID, volumeID, shareTypePhotos, linkID, email, sh.AddressID, keyID,
			sh.Key, sh.Passphrase, sh.PassphraseSignature, now); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO links(id,volume_id,parent_id,type,state,name,node_key,node_passphrase,node_passphrase_sig,
			signature_email,name_signature_email,node_hash_key,created,modified) VALUES(?,?,NULL,1,1,?,?,?,?,?,?,?,?,?)`,
			linkID, volumeID, ln.Name, ln.NodeKey, ln.NodePassphrase, ln.NodePassphraseSignature, email, email, ln.NodeHashKey, now, now)
		return err
	})
	if err != nil {
		return nil, err
	}
	v, err := s.volumeJSON(c.db(), volumeID)
	return J{"Volume": v}, err
}

// createLegacyPhotoShare answers the old way of keeping photos in a share of
// the regular volume. Current clients create a photos volume instead, and the
// API description lists only this error for it.
func (s *Server) createLegacyPhotoShare(c *ctx) (J, error) {
	if _, err := c.ownVolume(); err != nil {
		return nil, err
	}
	return nil, errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "Invalid request; update app")
}

// deleteLegacyPhotoShare removes an emptied photo share of a regular volume,
// the last step of moving old photos into a photos volume.
func (s *Server) deleteLegacyPhotoShare(c *ctx) (J, error) {
	volumeID, err := c.ownVolume()
	if err != nil {
		return nil, err
	}
	shareID := c.r.PathValue("shareID")
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		var linkID string
		err := tx.QueryRow(`SELECT s.link_id FROM shares s JOIN volumes v ON v.id=s.volume_id
			WHERE s.id=? AND s.volume_id=? AND s.type=? AND v.share_id<>s.id`, shareID, volumeID, shareTypePhotos).Scan(&linkID)
		if errors.Is(err, sql.ErrNoRows) {
			return errf(http.StatusUnprocessableEntity, codeNotExists, "Share not found")
		}
		if err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM links WHERE volume_id=? AND parent_id=? AND state IN (0,1)`, volumeID, linkID).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "The share still holds photos")
		}
		if _, err := tx.Exec(`DELETE FROM shares WHERE id=?`, shareID); err != nil {
			return err
		}
		root, err := getLink(c.Context(), tx, volumeID, linkID)
		if errors.Is(err, errNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		return deleteTree(tx, volumeID, root)
	})
	if err != nil {
		return nil, err
	}
	s.removeOrphanBlocks()
	return J{}, nil
}

func (s *Server) legacyMigrationStatus(c *ctx) (J, error) {
	oldID, err := s.mainVolume(c.db(), c.userID)
	if err != nil {
		return nil, err
	}
	var newID any
	if id, err := s.userPhotoVolume(c.db(), c.userID); err == nil {
		newID = id
	}
	return J{"OldVolumeID": oldID, "NewVolumeID": newID}, nil
}

// startLegacyMigration: this server never had photo shares inside regular
// volumes, so there is nothing to migrate. Once a photos volume exists the
// migration counts as done.
func (s *Server) startLegacyMigration(c *ctx) (J, error) {
	if _, err := s.userPhotoVolume(c.db(), c.userID); err != nil {
		return nil, errf(http.StatusUnprocessableEntity, codeNotExists, "Share not found")
	}
	return J{}, nil
}

// ---------------------------------------------------------------------------
// Timeline

func (s *Server) listTimeline(c *ctx) (J, error) {
	volumeID, err := c.photoVolume()
	if err != nil {
		return nil, err
	}
	root, err := volumeRoot(c.db(), volumeID)
	if err != nil {
		return nil, err
	}
	q := c.r.URL.Query()
	desc := queryBool(q.Get("Desc"), true)
	size, _ := strconv.Atoi(q.Get("PageSize"))
	if size <= 0 || size > timelinePageSize {
		size = timelinePageSize
	}
	sqlq := `SELECT l.id, COALESCE(l.active_revision_id,''), COALESCE(l.name_hash,''), p.capture_time, p.content_hash
		FROM links l JOIN photos p ON p.link_id=l.id
		WHERE l.volume_id=? AND l.parent_id=? AND l.state=1 AND p.main_link_id IS NULL`
	args := []any{volumeID, root}
	if v := q.Get("MinimumCaptureTime"); v != "" {
		t, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return nil, errBadInput
		}
		sqlq += ` AND p.capture_time>=?`
		args = append(args, t)
	}
	if v := q.Get("Tag"); v != "" {
		t, err := strconv.Atoi(v)
		if err != nil || validTags([]int{t}) != nil {
			return nil, errBadInput
		}
		sqlq += ` AND EXISTS (SELECT 1 FROM photo_tags t WHERE t.link_id=l.id AND t.tag=?)`
		args = append(args, t)
	}
	cmp, order := ">", "ASC"
	if desc {
		cmp, order = "<", "DESC"
	}
	if a := q.Get("PreviousPageLastLinkID"); a != "" {
		var capture, seq int64
		if err := c.db().QueryRow(`SELECT p.capture_time, l.seq FROM links l JOIN photos p ON p.link_id=l.id WHERE l.volume_id=? AND l.id=?`,
			volumeID, a).Scan(&capture, &seq); err != nil {
			return nil, errBadInput
		}
		sqlq += ` AND (p.capture_time, l.seq) ` + cmp + ` (?, ?)`
		args = append(args, capture, seq)
	}
	sqlq += ` ORDER BY p.capture_time ` + order + `, l.seq ` + order + ` LIMIT ?`
	args = append(args, size)
	rows, err := c.db().Query(sqlq, args...)
	if err != nil {
		return nil, err
	}
	type item struct {
		id, rev, hash, contentHash string
		capture                    int64
	}
	var items []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.id, &it.rev, &it.hash, &it.capture, &it.contentHash); err != nil {
			rows.Close()
			return nil, err
		}
		items = append(items, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	photos := []J{}
	for _, it := range items {
		tags, err := photoTags(c.db(), it.id)
		if err != nil {
			return nil, err
		}
		related, err := relatedItems(c.db(), it.id, "")
		if err != nil {
			return nil, err
		}
		photos = append(photos, J{"LinkID": it.id, "RevisionID": it.rev, "CaptureTime": it.capture, "Hash": it.hash,
			"ContentHash": it.contentHash, "Tags": tags, "RelatedPhotos": related})
	}
	return J{"Photos": photos}, nil
}

// duplicateJSON describes an existing link that holds a name hash.
func duplicateJSON(q querier, l *link, hash string, contentHash sql.NullString) J {
	rev := nullStr(l.ActiveRevisionID)
	var clientUID any
	if l.State == stateDraft {
		var draft string
		if q.QueryRow(`SELECT id FROM revisions WHERE link_id=? AND state=0 LIMIT 1`, l.ID).Scan(&draft) == nil {
			rev = draft
		}
		clientUID = nullStr(l.ClientUID)
	}
	return J{"Hash": hash, "ContentHash": nullStr(contentHash), "LinkState": l.State, "ClientUID": clientUID,
		"LinkID": l.ID, "RevisionID": rev}
}

func (c *ctx) nameHashes() ([]string, error) {
	var req struct{ NameHashes []string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if len(req.NameHashes) > maxBatch {
		return nil, errBadInput
	}
	return req.NameHashes, nil
}

// findDuplicatesIn looks up name hashes among the children of a folder or album.
func findDuplicatesIn(q querier, volumeID, parentID string, hashes []string) ([]J, error) {
	out := []J{}
	for _, h := range hashes {
		l, err := scanLink(q.QueryRow(`SELECT `+linkCols+` FROM links WHERE volume_id=? AND parent_id=? AND name_hash=? ORDER BY state LIMIT 1`,
			volumeID, parentID, h))
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		var ch sql.NullString
		q.QueryRow(`SELECT content_hash FROM photos WHERE link_id=?`, l.ID).Scan(&ch)
		out = append(out, duplicateJSON(q, l, h, ch))
	}
	return out, nil
}

func (s *Server) findTimelineDuplicates(c *ctx) (J, error) {
	volumeID, err := c.photoVolume()
	if err != nil {
		return nil, err
	}
	hashes, err := c.nameHashes()
	if err != nil {
		return nil, err
	}
	root, err := volumeRoot(c.db(), volumeID)
	if err != nil {
		return nil, err
	}
	dups, err := findDuplicatesIn(c.db(), volumeID, root, hashes)
	return J{"DuplicateHashes": dups}, err
}

// ---------------------------------------------------------------------------
// Moving photos

// photoMove is the re-encrypted name and passphrase of a photo that changes parent.
type photoMove struct {
	LinkID, Name, NodePassphrase, Hash string
	OriginalHash                       *string
	ContentHash                        *string
	NodePassphraseSignature            *string
	SignatureEmail                     *string
	NameSignatureEmail                 *string
}

// movePhoto moves a photo under a new parent (the timeline root or an album).
// A trashed photo is restored when restore is set.
func movePhoto(tx *sql.Tx, volumeID, parentID string, l *link, m *photoMove, restore bool) error {
	if m.Name == "" || m.NodePassphrase == "" || m.Hash == "" {
		return errBadInput
	}
	switch {
	case l.State == stateActive:
	case l.State == stateTrashed && restore:
	default:
		return errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "The photo is not active")
	}
	if m.OriginalHash != nil && *m.OriginalHash != l.NameHash.String {
		return errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "The item was changed in the meantime")
	}
	if err := nameConflict(context.TODO(), tx, volumeID, parentID, m.Hash, l.ID); err != nil {
		return err
	}
	sig, sigEmail, nameSigEmail := l.NodePassSig, nullStr(l.SigEmail), nullStr(l.NameSigEmail)
	if m.NodePassphraseSignature != nil && *m.NodePassphraseSignature != "" {
		sig = *m.NodePassphraseSignature
		if m.SignatureEmail != nil && *m.SignatureEmail != "" {
			sigEmail = *m.SignatureEmail
		}
	}
	if m.NameSignatureEmail != nil && *m.NameSignatureEmail != "" {
		nameSigEmail = *m.NameSignatureEmail
	}
	now := store.Now()
	if _, err := tx.Exec(`UPDATE links SET parent_id=?, name=?, name_hash=?, node_passphrase=?, node_passphrase_sig=?, signature_email=?,
		name_signature_email=?, state=1, trashed=NULL, modified=? WHERE id=?`,
		parentID, m.Name, m.Hash, m.NodePassphrase, sig, sigEmail, nameSigEmail, now, l.ID); err != nil {
		return err
	}
	if m.ContentHash != nil && *m.ContentHash != "" {
		if _, err := tx.Exec(`UPDATE photos SET content_hash=? WHERE link_id=?`, *m.ContentHash, l.ID); err != nil {
			return err
		}
	}
	// A photo uploaded into an album is no longer also "added" to it.
	if _, err := tx.Exec(`DELETE FROM album_photos WHERE album_id=? AND link_id=?`, parentID, l.ID); err != nil {
		return err
	}
	if err := touchAlbum(tx, parentID); err != nil {
		return err
	}
	if err := touchAlbum(tx, l.ParentID.String); err != nil {
		return err
	}
	return addEvent(context.TODO(), tx, volumeID, evUpdateMeta, &link{ID: l.ID, ParentID: sql.NullString{String: parentID, Valid: true}, State: stateActive})
}

// photoTarget loads the timeline root or an album that photos can move into.
func photoTarget(q querier, volumeID, id string) error {
	root, err := volumeRoot(q, volumeID)
	if err != nil {
		return err
	}
	if id == root {
		return nil
	}
	l, _, err := getAlbum(q, volumeID, id)
	if err != nil {
		return err
	}
	if l.State != stateActive {
		return errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "The album is not available")
	}
	return nil
}

// transferPhotos moves photos to the timeline or into an album. restore also
// brings trashed photos back.
func (s *Server) transferPhotos(c *ctx, restore bool) (J, error) {
	volumeID, err := c.photoVolume()
	if err != nil {
		return nil, err
	}
	var req struct {
		ParentLinkID       string
		Links              []photoMove
		NameSignatureEmail string
		SignatureEmail     *string
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if len(req.Links) == 0 || len(req.Links) > maxBatch || req.NameSignatureEmail == "" {
		return nil, errBadInput
	}
	if err := photoTarget(c.db(), volumeID, req.ParentLinkID); err != nil {
		return nil, err
	}
	batch := map[string]bool{}
	for _, m := range req.Links {
		batch[m.LinkID] = true
	}
	responses := []J{}
	for i := range req.Links {
		m := &req.Links[i]
		if m.OriginalHash == nil {
			empty := ""
			m.OriginalHash = &empty
		}
		m.SignatureEmail, m.NameSignatureEmail = req.SignatureEmail, &req.NameSignatureEmail
		err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
			l, p, err := photoLink(tx, volumeID, m.LinkID)
			if err != nil {
				return err
			}
			if !p.Main.Valid {
				if err := missingRelated(tx, l, batch); err != nil {
					return err
				}
			}
			return movePhoto(tx, volumeID, req.ParentLinkID, l, m, restore)
		})
		r, err := perLinkResult(m.LinkID, err)
		if err != nil {
			return nil, err
		}
		responses = append(responses, r)
	}
	return J{"Code": codeOKMany, "Responses": responses}, nil
}

// ---------------------------------------------------------------------------
// Per-photo changes

func (s *Server) setCaptureTime(c *ctx) (J, error) {
	volumeID, err := c.photoVolume()
	if err != nil {
		return nil, err
	}
	var req struct{ CaptureTime *int64 }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.CaptureTime == nil {
		return nil, errBadInput
	}
	return J{}, s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		l, _, err := photoLink(tx, volumeID, c.r.PathValue("linkID"))
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE photos SET capture_time=? WHERE link_id=?`, *req.CaptureTime, l.ID); err != nil {
			return err
		}
		return addEvent(c.Context(), tx, volumeID, evUpdateMeta, l)
	})
}

func (s *Server) changeTags(c *ctx, add bool) (J, error) {
	volumeID, err := c.photoVolume()
	if err != nil {
		return nil, err
	}
	var req struct{ Tags []int }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if len(req.Tags) == 0 {
		return nil, errBadInput
	}
	if err := validTags(req.Tags); err != nil {
		return nil, err
	}
	return J{}, s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		l, _, err := photoLink(tx, volumeID, c.r.PathValue("linkID"))
		if err != nil {
			return err
		}
		for _, t := range req.Tags {
			q := `DELETE FROM photo_tags WHERE link_id=? AND tag=?`
			if add {
				q = `INSERT INTO photo_tags(link_id,tag) VALUES(?,?) ON CONFLICT DO NOTHING`
			}
			if _, err := tx.Exec(q, l.ID, t); err != nil {
				return err
			}
		}
		return addEvent(c.Context(), tx, volumeID, evUpdateMeta, l)
	})
}

// favoritePhoto tags a photo as a favorite. A photo that is not in the
// timeline (it was uploaded into an album) is moved there first, which needs
// its name and passphrase re-encrypted for the root folder in PhotoData.
func (s *Server) favoritePhoto(c *ctx) (J, error) {
	volumeID, err := c.photoVolume()
	if err != nil {
		return nil, err
	}
	var req struct {
		PhotoData *struct {
			photoMove
			RelatedPhotos []photoMove
		}
	}
	if err := c.optBody(&req); err != nil {
		return nil, err
	}
	linkID := c.r.PathValue("linkID")
	var related []J
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		related = []J{} // a retry starts again
		l, p, err := photoLink(tx, volumeID, linkID)
		if err != nil {
			return err
		}
		if p.Main.Valid {
			return errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "Only a main photo can be a favorite")
		}
		if l.State != stateActive {
			return errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "The photo is not active")
		}
		root, err := volumeRoot(tx, volumeID)
		if err != nil {
			return err
		}
		relatedIDs, err := relatedPhotoIDs(tx, l.ID)
		if err != nil {
			return err
		}
		if l.ParentID.String != root {
			if req.PhotoData == nil {
				return errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "The photo is not in the timeline; send PhotoData to move it there")
			}
			pd := req.PhotoData
			batch := map[string]bool{l.ID: true}
			moves := map[string]*photoMove{}
			for i := range pd.RelatedPhotos {
				batch[pd.RelatedPhotos[i].LinkID] = true
				moves[pd.RelatedPhotos[i].LinkID] = &pd.RelatedPhotos[i]
			}
			if err := missingRelated(tx, l, batch); err != nil {
				return err
			}
			if err := movePhoto(tx, volumeID, root, l, &pd.photoMove, false); err != nil {
				return err
			}
			for _, id := range relatedIDs {
				rl, err := getLink(c.Context(), tx, volumeID, id)
				if err != nil {
					return err
				}
				if err := movePhoto(tx, volumeID, root, rl, moves[id], false); err != nil {
					return err
				}
			}
		}
		if _, err := tx.Exec(`INSERT INTO photo_tags(link_id,tag) VALUES(?,?) ON CONFLICT DO NOTHING`, l.ID, tagFavorite); err != nil {
			return err
		}
		for _, id := range relatedIDs {
			related = append(related, J{"LinkID": id})
		}
		return addEvent(c.Context(), tx, volumeID, evUpdateMeta, l)
	})
	if err != nil {
		return nil, err
	}
	return J{"LinkID": linkID, "VolumeID": volumeID, "RelatedPhotos": related}, nil
}

func (s *Server) updatePhotoXAttr(c *ctx) (J, error) {
	volumeID, err := c.photoVolume()
	if err != nil {
		return nil, err
	}
	var req struct{ SignatureEmail, XAttr string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.SignatureEmail == "" || req.XAttr == "" {
		return nil, errBadInput
	}
	return J{}, s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		l, err := getLink(c.Context(), tx, volumeID, c.r.PathValue("linkID"))
		if err != nil {
			return err
		}
		if l.Type != linkFile {
			return errBadInput
		}
		rev, err := getRevision(c.Context(), tx, l.ID, c.r.PathValue("revisionID"))
		if err != nil {
			return err
		}
		if rev.State != revActive {
			return errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "The revision is not active")
		}
		if rev.SigEmail.String != req.SignatureEmail {
			return errf(http.StatusUnprocessableEntity, codeInvalidValue, "The signature email of a revision cannot change")
		}
		if _, err := tx.Exec(`UPDATE revisions SET xattr=? WHERE id=?`, req.XAttr, rev.ID); err != nil {
			return err
		}
		return addEvent(c.Context(), tx, volumeID, evUpdateMeta, l)
	})
}

// ---------------------------------------------------------------------------
// Tag migration (clients that tagged photos locally upload the tags once)

func (s *Server) getTagMigration(c *ctx) (J, error) {
	volumeID, err := c.photoVolume()
	if err != nil {
		return nil, err
	}
	var finished bool
	var lastLink string
	var lastCapture, lastTS int64
	var client sql.NullString
	err = c.db().QueryRow(`SELECT finished, last_link_id, last_capture_time, last_timestamp, client_uid FROM photo_tag_migrations WHERE volume_id=?`,
		volumeID).Scan(&finished, &lastLink, &lastCapture, &lastTS, &client)
	if errors.Is(err, sql.ErrNoRows) {
		// Photos uploaded here always carry their tags, so there is nothing to migrate.
		return J{"Finished": true, "Anchor": nil}, nil
	}
	if err != nil {
		return nil, err
	}
	var clientUID any
	if client.Valid && store.Now()-lastTS < tagMigrationClientLife {
		clientUID = client.String
	}
	return J{"Finished": finished, "Anchor": J{"LastProcessedLinkID": lastLink, "LastProcessedCaptureTime": lastCapture,
		"LastMigrationTimestamp": lastTS, "LastClientUID": clientUID}}, nil
}

func (s *Server) setTagMigration(c *ctx) (J, error) {
	volumeID, err := c.photoVolume()
	if err != nil {
		return nil, err
	}
	var req struct {
		Finished bool
		Anchor   struct {
			LastProcessedLinkID      string
			LastProcessedCaptureTime int64
			CurrentTimestamp         int64
			ClientUID                string
		}
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	a := req.Anchor
	if a.LastProcessedLinkID == "" || a.ClientUID == "" {
		return nil, errBadInput
	}
	_, err = c.db().Exec(`INSERT INTO photo_tag_migrations(volume_id,finished,last_link_id,last_capture_time,last_timestamp,client_uid)
		VALUES(?,?,?,?,?,?) ON CONFLICT(volume_id) DO UPDATE SET finished=excluded.finished, last_link_id=excluded.last_link_id,
		last_capture_time=excluded.last_capture_time, last_timestamp=excluded.last_timestamp, client_uid=excluded.client_uid`,
		volumeID, req.Finished, a.LastProcessedLinkID, a.LastProcessedCaptureTime, a.CurrentTimestamp, a.ClientUID)
	return J{}, err
}

// ---------------------------------------------------------------------------
// Album routes

func (s *Server) listAlbums(c *ctx) (J, error) {
	volumeID, err := c.photoVolume()
	if err != nil {
		return nil, err
	}
	var after int64
	if a := c.r.URL.Query().Get("AnchorID"); a != "" {
		if err := c.db().QueryRow(`SELECT seq FROM links WHERE volume_id=? AND id=?`, volumeID, a).Scan(&after); err != nil {
			return nil, errBadInput
		}
	}
	ids, err := scanStrings(c.db().Query(`SELECT l.id FROM links l JOIN albums a ON a.link_id=l.id
		WHERE l.volume_id=? AND l.state=1 AND l.seq>? ORDER BY l.seq LIMIT ?`, volumeID, after, childrenPageSize+1))
	if err != nil {
		return nil, err
	}
	more := len(ids) > childrenPageSize
	var anchor any
	if more {
		ids = ids[:childrenPageSize]
		anchor = ids[len(ids)-1]
	}
	albums := []J{}
	for _, id := range ids {
		l, a, err := getAlbum(c.db(), volumeID, id)
		if err != nil {
			return nil, err
		}
		j, err := albumSummary(c.db(), l, a)
		if err != nil {
			return nil, err
		}
		albums = append(albums, j)
	}
	return J{"Albums": albums, "AnchorID": anchor, "More": more}, nil
}

type newAlbum struct {
	Locked                                                 bool
	Name, Hash, NodeKey, NodePassphrase, NodePassphraseSig string
	SignatureEmail, NodeHashKey, XAttr                     any
}

func (s *Server) insertAlbum(ctx context.Context, volumeID, parentID string, a *newAlbum) (J, error) {
	id, now := store.NewID(), store.Now()
	err := s.st.TxContext(store.WithLocks(ctx, "volume:"+volumeID), func(tx *sql.Tx) error {
		root, err := volumeRoot(tx, volumeID)
		if err != nil {
			return err
		}
		if parentID != root {
			return errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "Albums are created in the photos root folder")
		}
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM albums WHERE volume_id=?`, volumeID).Scan(&n); err != nil {
			return err
		}
		if n >= maxAlbumsPerVolume {
			return errf(http.StatusUnprocessableEntity, codeAlbumLimit, "Limit of albums per volume reached")
		}
		if err := albumLinkNameConflict(tx, volumeID, root, a.Hash, ""); err != nil {
			return err
		}
		if err := s.checkLinkCap(tx, volumeID, 1); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO links(id,volume_id,parent_id,type,state,name,name_hash,node_key,node_passphrase,node_passphrase_sig,
			signature_email,name_signature_email,node_hash_key,xattr,created,modified) VALUES(?,?,?,?,1,?,?,?,?,?,?,?,?,?,?,?)`,
			id, volumeID, root, linkAlbum, a.Name, a.Hash, a.NodeKey, a.NodePassphrase, a.NodePassphraseSig,
			a.SignatureEmail, a.SignatureEmail, a.NodeHashKey, a.XAttr, now, now); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO albums(link_id,volume_id,locked,last_activity) VALUES(?,?,?,?)`, id, volumeID, a.Locked, now); err != nil {
			return err
		}
		return addEvent(ctx, tx, volumeID, evCreate, &link{ID: id, ParentID: sql.NullString{String: root, Valid: true}, State: stateActive})
	})
	if err != nil {
		return nil, err
	}
	return J{"Album": J{"Link": J{"LinkID": id}}}, nil
}

func (s *Server) createAlbum(c *ctx) (J, error) {
	volumeID, err := c.photoVolume()
	if err != nil {
		return nil, err
	}
	var req struct {
		Locked bool
		Link   struct {
			Name, Hash, NodePassphrase, NodePassphraseSignature, SignatureEmail, NodeKey, NodeHashKey string
			XAttr                                                                                     *string
		}
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	l := req.Link
	if l.Name == "" || l.Hash == "" || l.NodePassphrase == "" || l.NodePassphraseSignature == "" || l.SignatureEmail == "" ||
		l.NodeKey == "" || l.NodeHashKey == "" {
		return nil, errBadInput
	}
	if err := s.requireDriveKeysIn(c, volumeID, l.NodeKey); err != nil {
		return nil, err
	}
	root, err := volumeRoot(c.db(), volumeID)
	if err != nil {
		return nil, err
	}
	return s.insertAlbum(c.bg(), volumeID, root, &newAlbum{Locked: req.Locked, Name: l.Name, Hash: l.Hash, NodeKey: l.NodeKey,
		NodePassphrase: l.NodePassphrase, NodePassphraseSig: l.NodePassphraseSignature, SignatureEmail: l.SignatureEmail,
		NodeHashKey: l.NodeHashKey, XAttr: optStr(l.XAttr)})
}

// createAlbumV3 creates an album with the newer node crypto, where the node
// key carries its own passphrase and the hash key is derived by the client.
func (s *Server) createAlbumV3(c *ctx) (J, error) {
	volumeID, err := c.photoVolume()
	if err != nil {
		return nil, err
	}
	var req struct {
		ParentLinkID, NodeKey, Name, NameHash string
		XAttr                                 *string
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.ParentLinkID == "" || req.NodeKey == "" || req.Name == "" || req.NameHash == "" {
		return nil, errBadInput
	}
	if err := s.requireDriveKeysIn(c, volumeID, req.NodeKey); err != nil {
		return nil, err
	}
	return s.insertAlbum(c.bg(), volumeID, req.ParentLinkID, &newAlbum{Name: req.Name, Hash: req.NameHash, NodeKey: req.NodeKey,
		XAttr: optStr(req.XAttr)})
}

func (s *Server) updateAlbum(c *ctx) (J, error) {
	volumeID, err := c.photoVolume()
	if err != nil {
		return nil, err
	}
	var req struct {
		CoverLinkID *string
		Link        *struct {
			Name, Hash, NameSignatureEmail, OriginalHash, XAttr *string
		}
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	return J{}, s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		l, _, err := getAlbum(tx, volumeID, c.r.PathValue("linkID"))
		if err != nil {
			return err
		}
		now := store.Now()
		if req.CoverLinkID != nil && *req.CoverLinkID != "" {
			cover, _, err := photoLink(tx, volumeID, *req.CoverLinkID)
			if err != nil {
				return err
			}
			if ok, err := inAlbum(tx, l.ID, cover); err != nil {
				return err
			} else if !ok {
				return errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "The cover photo is not in the album")
			}
			if _, err := tx.Exec(`UPDATE albums SET cover_link_id=? WHERE link_id=?`, cover.ID, l.ID); err != nil {
				return err
			}
		}
		if ln := req.Link; ln != nil {
			if ln.Name != nil && *ln.Name != "" {
				if ln.Hash == nil || *ln.Hash == "" {
					return errBadInput
				}
				if ln.OriginalHash == nil || *ln.OriginalHash != l.NameHash.String {
					return errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "The item was changed in the meantime")
				}
				if err := albumLinkNameConflict(tx, volumeID, l.ParentID.String, *ln.Hash, l.ID); err != nil {
					return err
				}
				nameSig := nullStr(l.NameSigEmail)
				if ln.NameSignatureEmail != nil && *ln.NameSignatureEmail != "" {
					nameSig = *ln.NameSignatureEmail
				}
				if _, err := tx.Exec(`UPDATE links SET name=?, name_hash=?, name_signature_email=? WHERE id=?`,
					*ln.Name, *ln.Hash, nameSig, l.ID); err != nil {
					return err
				}
			}
			if ln.XAttr != nil && *ln.XAttr != "" {
				if _, err := tx.Exec(`UPDATE links SET xattr=? WHERE id=?`, *ln.XAttr, l.ID); err != nil {
					return err
				}
			}
		}
		if _, err := tx.Exec(`UPDATE links SET modified=? WHERE id=?`, now, l.ID); err != nil {
			return err
		}
		if err := touchAlbum(tx, l.ID); err != nil {
			return err
		}
		return addEvent(c.Context(), tx, volumeID, evUpdateMeta, l)
	})
}

// deleteAlbum deletes an album. Photos that were added from the timeline stay
// there. Photos uploaded straight into the album exist only in it, so the
// album is deleted with them only when DeleteAlbumPhotos=1.
func (s *Server) deleteAlbum(c *ctx) (J, error) {
	volumeID, err := c.photoVolume()
	if err != nil {
		return nil, err
	}
	force := queryBool(c.r.URL.Query().Get("DeleteAlbumPhotos"), false)
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		l, _, err := getAlbum(tx, volumeID, c.r.PathValue("linkID"))
		if err != nil {
			return err
		}
		children, err := scanStrings(tx.Query(`SELECT id FROM links WHERE volume_id=? AND parent_id=? AND state IN (0,1,2) ORDER BY seq`, volumeID, l.ID))
		if err != nil {
			return err
		}
		if len(children) > 0 && !force {
			return &apiError{Status: http.StatusUnprocessableEntity, Code: codeAlbumNotEmpty,
				Message: "Album is not empty. Delete operation would result in data loss.", Details: J{"ChildLinkIDs": children}}
		}
		return deleteTree(tx, volumeID, l)
	})
	if err != nil {
		return nil, err
	}
	s.removeOrphanBlocks()
	return J{}, nil
}

func (s *Server) listAlbumChildren(c *ctx) (J, error) {
	a, err := c.photoAccess()
	if err != nil {
		return nil, err
	}
	volumeID := a.volumeID
	if !a.owner {
		if err := a.need(c.db(), c.r.PathValue("linkID"), permRead); err != nil {
			return nil, err
		}
	}
	album, _, err := getAlbum(c.db(), volumeID, c.r.PathValue("linkID"))
	if err != nil {
		return nil, err
	}
	q := c.r.URL.Query()
	byAdded := q.Get("Sort") == "Added"
	if v := q.Get("Sort"); v != "" && v != "Added" && v != "Captured" {
		return nil, errBadInput
	}
	desc := queryBool(q.Get("Desc"), true)
	onlyChildren := queryBool(q.Get("OnlyChildren"), false)
	includeTrashed := queryBool(q.Get("IncludeTrashed"), false)
	tag := -1
	if v := q.Get("Tag"); v != "" {
		t, err := strconv.Atoi(v)
		if err != nil || validTags([]int{t}) != nil {
			return nil, errBadInput
		}
		tag = t
	}
	rows, err := c.db().Query(`
		SELECT l.id, COALESCE(l.active_revision_id,''), l.state, p.capture_time, ap.content_hash, ap.name_hash, ap.added, 0, l.seq
		FROM album_photos ap JOIN links l ON l.id=ap.link_id JOIN photos p ON p.link_id=l.id
		WHERE ap.album_id=?1 AND p.main_link_id IS NULL AND l.state IN (1,2)
		UNION ALL
		SELECT l.id, COALESCE(l.active_revision_id,''), l.state, p.capture_time, p.content_hash, COALESCE(l.name_hash,''), l.created, 1, l.seq
		FROM links l JOIN photos p ON p.link_id=l.id
		WHERE l.volume_id=?2 AND l.parent_id=?1 AND p.main_link_id IS NULL AND l.state IN (1,2)`, album.ID, volumeID)
	if err != nil {
		return nil, err
	}
	type item struct {
		id, rev, contentHash, hash string
		state                      int
		capture, added, seq        int64
		child                      bool
	}
	var items []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.id, &it.rev, &it.state, &it.capture, &it.contentHash, &it.hash, &it.added, &it.child, &it.seq); err != nil {
			rows.Close()
			return nil, err
		}
		if (it.state == stateTrashed && !includeTrashed) || (onlyChildren && !it.child) {
			continue
		}
		items = append(items, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	key := func(it item) int64 {
		if byAdded {
			return it.added
		}
		return it.capture
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if key(a) != key(b) {
			return (key(a) < key(b)) != desc
		}
		return (a.seq < b.seq) != desc
	})
	if a := q.Get("AnchorID"); a != "" {
		found := false
		for i, it := range items {
			if it.id == a {
				items, found = items[i+1:], true
				break
			}
		}
		if !found {
			return nil, errBadInput
		}
	}
	photos := []J{}
	var anchor any
	more := false
	for _, it := range items {
		tags, err := photoTags(c.db(), it.id)
		if err != nil {
			return nil, err
		}
		if tag >= 0 && !containsInt(tags, tag) {
			continue
		}
		if len(photos) == childrenPageSize {
			more = true
			break
		}
		related, err := relatedItems(c.db(), it.id, album.ID)
		if err != nil {
			return nil, err
		}
		photos = append(photos, J{"LinkID": it.id, "RevisionID": it.rev, "CaptureTime": it.capture, "Hash": it.hash,
			"ContentHash": it.contentHash, "RelatedPhotos": related, "AddedTime": it.added, "IsChildOfAlbum": it.child, "Tags": tags})
		anchor = it.id
	}
	if !more {
		anchor = nil
	}
	return J{"Photos": photos, "AnchorID": anchor, "More": more}, nil
}

func containsInt(list []int, v int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func (s *Server) addToAlbum(c *ctx) (J, error) {
	volumeID, err := c.photoVolume()
	if err != nil {
		return nil, err
	}
	var req struct{ AlbumData []photoMove }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if len(req.AlbumData) == 0 || len(req.AlbumData) > maxBatch {
		return nil, errBadInput
	}
	album, _, err := getAlbum(c.db(), volumeID, c.r.PathValue("linkID"))
	if err != nil {
		return nil, err
	}
	batch := map[string]bool{}
	for _, d := range req.AlbumData {
		batch[d.LinkID] = true
	}
	responses := []J{}
	for i := range req.AlbumData {
		d := &req.AlbumData[i]
		err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
			if d.Hash == "" || d.Name == "" || d.NodePassphrase == "" || d.ContentHash == nil || *d.ContentHash == "" {
				return errBadInput
			}
			l, p, err := photoLink(tx, volumeID, d.LinkID)
			if err != nil {
				return err
			}
			if l.State != stateActive {
				return errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "The photo is not active")
			}
			if !p.Main.Valid {
				if err := missingRelated(tx, l, batch); err != nil {
					return err
				}
				n, err := albumPhotoCount(tx, album.ID)
				if err != nil {
					return err
				}
				if n >= maxPhotosPerAlbum {
					return errf(http.StatusUnprocessableEntity, codeAlbumLimit, "Album has reached the limit of photos")
				}
			}
			if ok, err := inAlbum(tx, album.ID, l); err != nil {
				return err
			} else if ok {
				return errf(http.StatusUnprocessableEntity, codeAlreadyExists, "The photo is already in the album")
			}
			if err := albumNameConflict(tx, volumeID, album.ID, d.Hash); err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO album_photos(album_id,link_id,name,name_hash,content_hash,node_passphrase,node_passphrase_sig,
				signature_email,name_signature_email,added) VALUES(?,?,?,?,?,?,?,?,?,?)`, album.ID, l.ID, d.Name, d.Hash, *d.ContentHash,
				d.NodePassphrase, optStr(d.NodePassphraseSignature), optStr(d.SignatureEmail), optStr(d.NameSignatureEmail), store.Now()); err != nil {
				return err
			}
			if err := touchAlbum(tx, album.ID); err != nil {
				return err
			}
			return addEvent(c.Context(), tx, volumeID, evUpdateMeta, l)
		})
		r, err := perLinkResult(d.LinkID, err)
		if err != nil {
			return nil, err
		}
		responses = append(responses, r)
	}
	return J{"Code": codeOKMany, "Responses": responses}, nil
}

// albumLinkNameConflict checks the name hash of an album being created or
// renamed. Album names may repeat: the iOS app's UpdateAlbumRequest says
// duplicate album names are allowed, and Proton's API lists no 2500 for
// creating or updating an album. An album still may not take the name of a
// photo or folder beside it in the photos root.
func albumLinkNameConflict(q querier, volumeID, parentID, hash, exceptID string) error {
	var id string
	err := q.QueryRow(`SELECT id FROM links WHERE volume_id=? AND parent_id=? AND name_hash=? AND state IN (0,1) AND id<>? AND type<>? LIMIT 1`,
		volumeID, parentID, hash, exceptID, linkAlbum).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return &apiError{Status: http.StatusUnprocessableEntity, Code: codeAlreadyExists,
		Message: "A file or folder with that name already exists", Details: J{"ConflictLinkID": id}}
}

// albumNameConflict reports a name hash already used in an album, by an
// added photo or by one uploaded into it.
func albumNameConflict(q querier, volumeID, albumID, hash string) error {
	var id string
	err := q.QueryRow(`SELECT link_id FROM album_photos WHERE album_id=? AND name_hash=? LIMIT 1`, albumID, hash).Scan(&id)
	if err == nil {
		return &apiError{Status: http.StatusUnprocessableEntity, Code: codeAlreadyExists,
			Message: "A photo with that name already exists in the album", Details: J{"ConflictLinkID": id}}
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return nameConflict(context.TODO(), q, volumeID, albumID, hash, "")
}

func (s *Server) removeFromAlbum(c *ctx) (J, error) {
	volumeID, err := c.photoVolume()
	if err != nil {
		return nil, err
	}
	ids, err := c.linkIDs()
	if err != nil {
		return nil, err
	}
	album, _, err := getAlbum(c.db(), volumeID, c.r.PathValue("linkID"))
	if err != nil {
		return nil, err
	}
	responses := []J{}
	for _, id := range ids {
		err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
			l, err := getLink(c.Context(), tx, volumeID, id)
			if err != nil {
				return err
			}
			if l.ParentID.String == album.ID {
				return errf(http.StatusUnprocessableEntity, codeNotAllowed, "A photo uploaded into the album must be moved to the timeline or deleted")
			}
			related, err := relatedPhotoIDs(tx, l.ID)
			if err != nil {
				return err
			}
			res, err := tx.Exec(`DELETE FROM album_photos WHERE album_id=? AND link_id=?`, album.ID, l.ID)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return errf(http.StatusUnprocessableEntity, codeNotExists, "The photo is not in the album")
			}
			for _, r := range related {
				if _, err := tx.Exec(`DELETE FROM album_photos WHERE album_id=? AND link_id=?`, album.ID, r); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(`UPDATE albums SET cover_link_id=NULL WHERE link_id=? AND cover_link_id=?`, album.ID, l.ID); err != nil {
				return err
			}
			if err := touchAlbum(tx, album.ID); err != nil {
				return err
			}
			return addEvent(c.Context(), tx, volumeID, evUpdateMeta, l)
		})
		r, err := perLinkResult(id, err)
		if err != nil {
			return nil, err
		}
		responses = append(responses, r)
	}
	return J{"Code": codeOKMany, "Responses": responses}, nil
}

func (s *Server) findAlbumDuplicates(c *ctx) (J, error) {
	volumeID, err := c.photoVolume()
	if err != nil {
		return nil, err
	}
	hashes, err := c.nameHashes()
	if err != nil {
		return nil, err
	}
	album, _, err := getAlbum(c.db(), volumeID, c.r.PathValue("linkID"))
	if err != nil {
		return nil, err
	}
	out := []J{}
	rest := []string{}
	for _, h := range hashes {
		var linkID, contentHash string
		err := c.db().QueryRow(`SELECT link_id, content_hash FROM album_photos WHERE album_id=? AND name_hash=? LIMIT 1`, album.ID, h).
			Scan(&linkID, &contentHash)
		if errors.Is(err, sql.ErrNoRows) {
			rest = append(rest, h)
			continue
		}
		if err != nil {
			return nil, err
		}
		l, err := getLink(c.Context(), c.db(), volumeID, linkID)
		if err != nil {
			return nil, err
		}
		out = append(out, duplicateJSON(c.db(), l, h, sql.NullString{String: contentHash, Valid: true}))
	}
	children, err := findDuplicatesIn(c.db(), volumeID, album.ID, rest)
	if err != nil {
		return nil, err
	}
	return J{"DuplicateHashes": append(out, children...)}, nil
}

// albumsSharedWithMe lists albums other users shared with the caller. Sharing
// between users is not implemented yet, so the list is empty.
// albumsSharedWithMe lists the albums other people shared with the caller
// (a membership of the album's share), as listAlbums does for one's own.
// Pages follow the membership order; AnchorID is the last album's LinkID.
func (s *Server) albumsSharedWithMe(c *ctx) (J, error) {
	var after int64
	if anchor := c.r.URL.Query().Get("AnchorID"); anchor != "" {
		if err := c.db().QueryRow(`SELECT m.rowid FROM members m JOIN shares sh ON sh.id=m.share_id
			WHERE m.user_id=? AND sh.link_id=? ORDER BY m.rowid LIMIT 1`, c.userID, anchor).Scan(&after); err != nil {
			return nil, errBadInput
		}
	}
	rows, err := c.db().Query(`SELECT l.volume_id, l.id, MIN(m.rowid) FROM members m
		JOIN shares sh ON sh.id=m.share_id
		JOIN links l ON l.id=sh.link_id AND l.volume_id=sh.volume_id
		JOIN albums al ON al.link_id=l.id
		JOIN volumes v ON v.id=l.volume_id
		WHERE m.user_id=? AND v.user_id<>? AND v.state=1 AND l.state=1
		GROUP BY l.volume_id, l.id HAVING MIN(m.rowid)>? ORDER BY MIN(m.rowid) LIMIT ?`,
		c.userID, c.userID, after, childrenPageSize+1)
	if err != nil {
		return nil, err
	}
	type ref struct{ volumeID, linkID string }
	var refs []ref
	for rows.Next() {
		var r ref
		var seq int64
		if err := rows.Scan(&r.volumeID, &r.linkID, &seq); err != nil {
			rows.Close()
			return nil, err
		}
		refs = append(refs, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	more := len(refs) > childrenPageSize
	var anchor any
	if more {
		refs = refs[:childrenPageSize]
		anchor = refs[len(refs)-1].linkID
	}
	albums := []J{}
	for _, r := range refs {
		l, al, err := getAlbum(c.db(), r.volumeID, r.linkID)
		if errors.Is(err, errNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		j, err := albumSummary(c.db(), l, al)
		if err != nil {
			return nil, err
		}
		albums = append(albums, j)
	}
	return J{"Albums": albums, "AnchorID": anchor, "More": more}, nil
}
