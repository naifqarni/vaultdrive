package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// The older share-scoped routes (drive/shares/{shareID}/...) are still called
// by the web app, the Windows and Android apps and the Go client. They name a
// share instead of a volume and return links in the flat "legacy" layout
// (LinkMeta in the web client, ExtendedLinkTransformer in the API types).

func (s *Server) legacyRoutes() {
	sh := "/drive/shares/{shareID}"
	s.handle("GET "+sh+"/links/{linkID}", true, s.viaShare(s.legacyGetLink))
	s.handle("POST "+sh+"/links/fetch_metadata", true, s.viaShare(s.legacyFetchMetadata))
	s.handle("POST /drive/volumes/{volumeID}/links/fetch_metadata", true, s.legacyFetchMetadata)
	s.handle("GET "+sh+"/folders/{linkID}/children", true, s.viaShare(s.legacyChildren))
	s.handle("POST "+sh+"/links/{linkID}/checkAvailableHashes", true, s.viaShare(s.checkAvailableHashes))
	s.handle("PUT "+sh+"/links/{linkID}/move", true, s.viaShare(s.moveLink))
	s.handle("POST "+sh+"/folders/{parentID}/delete_multiple", true, s.viaShare(s.legacyDeleteChildren))
	s.handle("GET "+sh+"/files/{linkID}/revisions/{revisionID}", true, s.viaShare(s.getRevisionDetails))
	s.handle("GET "+sh+"/files/{linkID}/revisions/{revisionID}/thumbnail", true, s.viaShare(s.legacyThumbnail))
	s.handle("GET /drive/volumes/{volumeID}/links/{linkID}/context", true, s.contextShare)
}

// viaShare resolves the share in the path to its volume, so that a handler
// written for the volume routes serves the share route too.
func (s *Server) viaShare(h handler) handler {
	return func(c *ctx) (J, error) {
		volumeID, err := store.ShareVolume(c.Context(), c.db(), c.r.PathValue("shareID"))
		if errors.Is(err, store.ErrNotFound) {
			return nil, errNotFound
		}
		if err != nil {
			return nil, err
		}
		c.r.SetPathValue("volumeID", volumeID)
		return h(c)
	}
}

// legacyLinkJSON lays out a link the way the share-scoped routes and the
// legacy events return it: one flat object with FileProperties or
// FolderProperties.
func (s *Server) legacyLinkJSON(q querier, a *access, l *link, ownerEmail string) (J, error) {
	j, err := s.linkJSON(q, a, l, ownerEmail)
	if err != nil {
		return nil, err
	}
	base := j["Link"].(J)
	perms, err := a.perms(q, l.ID)
	if err != nil {
		return nil, err
	}
	out := J{
		"LinkID": l.ID, "ParentLinkID": base["ParentLinkID"], "VolumeID": l.VolumeID, "Type": l.Type,
		"Name": base["Name"], "NameSignatureEmail": nullStr(l.NameSigEmail), "Hash": l.NameHash.String, "State": l.State,
		"ExpirationTime": nil, "Size": int64(0), "TotalSize": int64(0), "MIMEType": nullStr(l.MIME), "Attributes": 1,
		"Permissions": perms, "NodeKey": l.NodeKey, "NodePassphrase": base["NodePassphrase"], "NodePassphraseSignature": l.NodePassSig,
		"SignatureEmail": nullStr(l.SigEmail), "SignatureAddress": nullStr(l.SigEmail),
		"CreateTime": l.Created, "ModifyTime": l.Modified, "Trashed": nullInt(l.Trashed),
		"Shared": 0, "ShareIDs": []string{}, "ShareUrls": []J{}, "SharingDetails": nil,
		"NbUrls": 0, "ActiveUrls": 0, "UrlsExpired": 0, "XAttr": nil,
		"FileProperties": nil, "FolderProperties": nil, "DocumentProperties": nil, "AlbumProperties": nil, "PhotoProperties": nil,
		"OwnedBy": base["OwnedBy"],
	}
	if l.Type == linkFolder {
		out["MIMEType"] = "Folder"
	}
	if m, ok := j["Membership"].(J); ok {
		out["Membership"] = m
	}
	if sharing, ok := j["Sharing"].(J); ok {
		shareID := sharing["ShareID"].(string)
		out["Shared"], out["ShareIDs"] = 1, []string{shareID}
		details := J{"ShareID": shareID, "ShareUrl": nil}
		su, err := store.AnyShareURL(context.TODO(), q, shareID)
		if err == nil {
			expires := su.Expires
			u := J{"ShareUrlID": su.ID, "ShareURLID": su.ID, "ShareID": shareID, "Token": su.Token, "CreateTime": su.Created,
				"ExpireTime": nullInt(expires), "ExpirationTime": nullInt(expires), "NumAccesses": su.Accesses.Int64}
			details["ShareUrl"] = u
			out["ShareUrls"], out["NbUrls"], out["ActiveUrls"] = []J{u}, 1, 1
			if expires.Valid && expires.Int64 < store.Now() {
				out["UrlsExpired"], out["ActiveUrls"] = 1, 0
			}
		} else if !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		out["SharingDetails"] = details
	}
	if l.Type == linkAlbum {
		return out, legacyAlbumProperties(q, l, out)
	}
	if f, ok := j["Folder"].(J); ok {
		out["FolderProperties"] = J{"NodeHashKey": f["NodeHashKey"], "Imported": false}
		out["XAttr"] = f["XAttr"]
		return out, nil
	}
	file := j["File"].(J)
	out["TotalSize"] = file["TotalEncryptedSize"]
	props := J{"ContentKeyPacket": file["ContentKeyPacket"], "ContentKeyPacketSignature": file["ContentKeyPacketSignature"], "ActiveRevision": nil}
	if l.ActiveRevisionID.Valid {
		rev, err := getRevision(context.TODO(), q, l.ID, l.ActiveRevisionID.String)
		if err != nil {
			return nil, err
		}
		r, err := s.revisionJSON(context.TODO(), q, rev)
		if err != nil {
			return nil, err
		}
		props["ActiveRevision"] = r
		out["Size"], out["XAttr"] = rev.Size, nullStr(rev.XAttr)
	}
	out["FileProperties"] = props
	if isDocument(l) {
		// iOS decodes DocumentProperties{Size Int req} on Proton Docs/Sheets links.
		out["DocumentProperties"] = J{"Size": out["Size"]}
	}
	if err := legacyPhotoProperties(q, l, out, props); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Server) legacyGetLink(c *ctx) (J, error) {
	a, err := c.access()
	if err != nil {
		return nil, err
	}
	l, err := a.link(c.db(), c.r.PathValue("linkID"), permRead)
	if err != nil {
		return nil, err
	}
	email, err := s.ownerEmail(c.db(), a.volumeID)
	if err != nil {
		return nil, err
	}
	j, err := s.legacyLinkJSON(c.db(), a, l, email)
	if err != nil {
		return nil, err
	}
	return J{"Link": j}, nil
}

// legacyFetchMetadata returns the requested links that exist and are
// readable, leaving the others out (rule 6.5).
func (s *Server) legacyFetchMetadata(c *ctx) (J, error) {
	a, err := c.access()
	if err != nil {
		return nil, err
	}
	ids, err := c.linkIDs()
	if err != nil {
		return nil, err
	}
	email, err := s.ownerEmail(c.db(), a.volumeID)
	if err != nil {
		return nil, err
	}
	out := []J{}
	for _, id := range ids {
		l, err := a.link(c.db(), id, permRead)
		if errors.Is(err, errNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		j, err := s.legacyLinkJSON(c.db(), a, l, email)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return J{"Links": out, "Parents": []J{}}, nil
}

var legacySort = map[string]store.ChildSort{
	"CreateTime": store.ChildByCreated, "ModifyTime": store.ChildByModified, "Type": store.ChildByType, "MIMEType": store.ChildByMIME,
	"Size": store.ChildBySeq,
}

// legacyChildren is the page-numbered folder listing (rule 6.3): Page is
// 0-based, PageSize is honoured exactly, and a page past the end is empty.
func (s *Server) legacyChildren(c *ctx) (J, error) {
	a, err := c.access()
	if err != nil {
		return nil, err
	}
	parent, err := a.link(c.db(), c.r.PathValue("linkID"), permRead)
	if err != nil {
		return nil, err
	}
	if parent.Type != linkFolder {
		return nil, errBadInput
	}
	q := c.r.URL.Query()
	page, _ := strconv.Atoi(q.Get("Page"))
	size, _ := strconv.Atoi(q.Get("PageSize"))
	if page < 0 {
		page = 0
	}
	if size <= 0 || size > childrenPageSize {
		size = childrenPageSize
	}
	sort := store.ChildBySeq
	if col, ok := legacySort[q.Get("Sort")]; ok {
		sort = col
	}
	links, err := store.ChildLinks(c.Context(), c.db(), a.volumeID, parent.ID, store.ChildPage{All: q.Get("ShowAll") == "1",
		FoldersOnly: q.Get("FoldersOnly") == "1", Sort: sort, Desc: q.Get("Desc") == "1", Limit: size, Offset: page * size})
	if err != nil {
		return nil, err
	}
	email, err := s.ownerEmail(c.db(), a.volumeID)
	if err != nil {
		return nil, err
	}
	out := []J{}
	for _, l := range links {
		j, err := s.legacyLinkJSON(c.db(), a, l, email)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return J{"Links": out, "AllowSorting": true}, nil
}

// legacyDeleteChildren permanently deletes links of one folder that are not
// active: unfinished uploads (rule 7.8) and trashed items.
func (s *Server) legacyDeleteChildren(c *ctx) (J, error) {
	parentID := c.r.PathValue("parentID")
	return s.perLink(c, permWrite, func(tx *sql.Tx, volumeID string, l *link) error {
		if l.ParentID.String != parentID {
			return errNotFound
		}
		if l.State == stateActive {
			return errf(422, codeInvalidRequirements, "Move the item to the trash first")
		}
		// Emptying the trash is the owner's alone, as on
		// trash/delete_multiple: an editor may trash an item, which the
		// owner can restore, but not destroy it for good.
		if l.State == stateTrashed {
			a, err := c.accessIn(tx)
			if err != nil {
				return err
			}
			if err := a.ownerOnly(); err != nil {
				return err
			}
		}
		// A visitor of a public link removes only what their own link
		// session created, not the owner's trash or other people's
		// unfinished uploads.
		if c.publicURL != "" {
			mine, err := store.VisitorCreated(context.TODO(), tx, l.ID, c.uid)
			if err != nil {
				return err
			}
			if !mine {
				return errf(422, codeNotAllowed, "Only items you created can be removed this way")
			}
		}
		return deleteTree(tx, volumeID, l)
	})
}

// legacyThumbnail hands out a download URL for a revision's thumbnail of the
// requested Type (1 by default).
func (s *Server) legacyThumbnail(c *ctx) (J, error) {
	_, l, err := c.fileLink(c.db(), permRead)
	if err != nil {
		return nil, err
	}
	rev, err := getRevision(c.Context(), c.db(), l.ID, c.r.PathValue("revisionID"))
	if err != nil {
		return nil, err
	}
	typ, _ := strconv.Atoi(c.r.URL.Query().Get("Type"))
	if typ == 0 {
		typ = 1
	}
	id, err := store.UploadedThumbnail(c.Context(), c.db(), rev.ID, typ)
	if errors.Is(err, store.ErrNotFound) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	url := c.baseURL() + "/storage/blocks/" + id
	return J{"ThumbnailLink": url, "ThumbnailBareURL": url, "ThumbnailToken": s.storageToken(c, "get", id)}, nil
}

// contextShare names the share closest to the root through which the caller
// reaches a link: the main share for the owner, otherwise the highest share
// the caller is a member of.
func (s *Server) contextShare(c *ctx) (J, error) {
	a, err := c.access()
	if err != nil {
		return nil, err
	}
	linkID := c.r.PathValue("linkID")
	if err := a.need(c.db(), linkID, permRead); err != nil {
		return nil, err
	}
	if a.owner {
		shareID, err := store.VolumeMainShare(c.Context(), c.db(), a.volumeID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("volume %s: no row", a.volumeID) // the caller's own volume
		}
		if err != nil {
			return nil, err
		}
		return J{"ContextShareID": shareID}, nil
	}
	var best string
	for cur, depth := linkID, 0; cur != "" && depth < 1000; depth++ {
		if a.roots[cur] != 0 {
			shareID, err := store.MemberShareOn(c.Context(), c.db(), a.volumeID, cur, a.userID)
			switch {
			case err == nil:
				best = shareID
			case !errors.Is(err, store.ErrNotFound):
				return nil, err
			}
		}
		parent, _, err := store.LinkParent(c.Context(), c.db(), a.volumeID, cur)
		if errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("link %s: its folder is missing", cur)
		}
		if err != nil {
			return nil, err
		}
		cur = parent
	}
	if best == "" {
		return nil, errNotFound
	}
	return J{"ContextShareID": best}, nil
}
