package server

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"io"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Token-scoped public link routes that the web app's API layer defines next
// to the /drive/unauth routes, plus public link bookmarks ("saved for later").

func (s *Server) publicExtraRoutes() {
	s.handlePublic("GET /drive/urls/{token}", s.publicTokenInfo)
	s.handlePublic("POST /drive/urls/{token}/links/fetch_metadata", s.viaToken(s.legacyFetchMetadata))
	s.handlePublic("PUT /drive/urls/{token}/links/{linkID}/rename", s.viaToken(s.renameLink))
	s.handlePublic("POST /drive/urls/{token}/folders/{parentID}/delete_multiple", s.viaToken(s.publicDeleteChildren))
	s.handlePublic("GET /drive/urls/{token}/files/{linkID}", s.viaToken(s.publicFileRevision))
	s.handle("POST /drive/urls/{token}/security", false, s.securityScan)
	s.handle("POST /drive/v2/urls/{token}/bookmark", true, s.createBookmark)
	s.handle("DELETE /drive/v2/urls/{token}/bookmark", true, s.deleteBookmark)
	s.handle("GET /drive/v2/shared-bookmarks", true, s.listBookmarks)
}

// viaToken resolves the public link in the path to its volume.
func (s *Server) viaToken(h handler) handler {
	return func(c *ctx) (J, error) {
		u, err := s.publicURLByToken(c, c.r.PathValue("token"))
		if err != nil {
			return nil, err
		}
		if c.publicURL != "" && c.publicURL != u.ID {
			return nil, errNotFound // a session for another link
		}
		if err := s.tokenGate(c, u); err != nil {
			return nil, err
		}
		c.r.SetPathValue("volumeID", u.VolumeID)
		return h(c)
	}
}

// tokenJSON describes the item behind a public link with the keys a visitor
// needs to open it (TokenResponseDto).
func (s *Server) tokenJSON(q querier, u *shareURL) (J, error) {
	l, err := getLink(q, u.VolumeID, u.LinkID)
	if err != nil {
		return nil, err
	}
	var size any
	if l.ActiveRevisionID.Valid {
		rev, err := getRevision(q, l.ID, l.ActiveRevisionID.String)
		if err != nil {
			return nil, err
		}
		size = rev.Size
	}
	mime := nullStr(l.MIME)
	if l.Type == linkFolder {
		mime = "Folder"
	}
	// Whoever reads the token has the share key but not the parent of the
	// link: give the passphrase and name the key packets made for the share
	// (withKeyPacket), as the public link's root gets in linkJSON. The SDK
	// decrypts a saved link's name this way.
	var passKP, nameKP sql.NullString
	if err := q.QueryRow(`SELECT passphrase_key_packet, name_key_packet FROM shares WHERE id=?`, u.ShareID).Scan(&passKP, &nameKP); err != nil {
		return nil, err
	}
	return J{
		"Token": u.Token, "LinkType": l.Type, "VolumeID": u.VolumeID, "LinkID": u.LinkID,
		"SharePasswordSalt": u.SharePasswordSalt, "SharePassphrase": withKeyPacket(u.SharePassphrase, u.KeyPacket), "ShareKey": u.ShareKey,
		"NodePassphrase": withKeyPacket(l.NodePass, passKP.String), "NodeKey": l.NodeKey, "Name": withKeyPacket(l.Name, nameKP.String), "ContentKeyPacket": nullStr(l.ContentKeyPacket),
		"MIMEType": mime, "Permissions": u.Permissions, "Size": size, "ThumbnailURLInfo": nil,
		"NodeHashKey": nullStr(l.HashKey), "SignatureEmail": nullStr(l.SigEmail), "NodePassphraseSignature": l.NodePassSig,
	}, nil
}

// tokenInfoBudget is how many links' keys one account, or one address, may
// fetch without opening them, per limiter window.
const tokenInfoBudget = 60

func (s *Server) publicTokenInfo(c *ctx) (J, error) {
	u, err := s.publicURLByToken(c, c.r.PathValue("token"))
	if err != nil {
		return nil, err
	}
	if c.publicURL != "" && c.publicURL != u.ID {
		return nil, errNotFound
	}
	if err := s.tokenGate(c, u); err != nil {
		return nil, err
	}
	// A signed-in user who has not opened the link (a bookmark, or saving
	// it to their drive) gets its keys without the link's password proof.
	// The keys are still locked by that password, but each answer is one
	// offline guess against it, so the same access limit applies as to
	// opening the link, and each account and address gets only so many.
	if c.publicURL != u.ID {
		if err := s.chargeTokenKeys(c, u); err != nil {
			return nil, err
		}
	}
	t, err := s.tokenJSON(c.db(), u)
	if err != nil {
		return nil, err
	}
	return J{"Token": t}, nil
}

// chargeTokenKeys lets a signed-in user who did not open a link through its
// password have the link's keys: within the link's access limit, and only
// so many links per account and address. Whoever manages the share passes.
func (s *Server) chargeTokenKeys(c *ctx, u *shareURL) error {
	if _, err := s.manageShare(c.db(), c.userID, u.ShareID); err == nil {
		return nil
	}
	if u.MaxAccesses > 0 && u.NumAccesses >= u.MaxAccesses {
		return errAccessLimit
	}
	limits := []failLimit{{"urlkeys-user:" + c.userID, tokenInfoBudget}, {"urlkeys-ip:" + s.clientIP(c.r), tokenInfoBudget}}
	if s.limited(limits) {
		return errf(422, codeTooManyAttempts, "Too many links opened. Please try again later")
	}
	s.failedAll(limits)
	return nil
}

// publicDeleteChildren takes {Links: [{LinkID, AuthorizationToken?}]} and
// removes the visitor's unfinished or trashed items of one folder.
func (s *Server) publicDeleteChildren(c *ctx) (J, error) {
	var req struct{ Links []struct{ LinkID string } }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	ids := []string{}
	for _, l := range req.Links {
		ids = append(ids, l.LinkID)
	}
	b, _ := json.Marshal(J{"LinkIDs": ids})
	c.r.Body = io.NopCloser(bytes.NewReader(b))
	return s.legacyDeleteChildren(c)
}

// publicFileRevision returns the active revision of a file, with block URLs.
func (s *Server) publicFileRevision(c *ctx) (J, error) {
	_, l, err := c.fileLink(c.db(), permRead)
	if err != nil {
		return nil, err
	}
	if !l.ActiveRevisionID.Valid {
		return nil, errNotFound
	}
	c.r.SetPathValue("revisionID", l.ActiveRevisionID.String)
	return s.getRevisionDetails(c)
}

// securityScan answers the malware check of a public download. This server
// does not scan, so every hash is reported safe.
func (s *Server) securityScan(c *ctx) (J, error) {
	var req struct{ Hashes []string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if len(req.Hashes) > maxBatch {
		return nil, errBadInput
	}
	results := []J{}
	for _, h := range req.Hashes {
		results = append(results, J{"Hash": h, "Safe": true})
	}
	return J{"Results": results, "Errors": []J{}}, nil
}

func (s *Server) createBookmark(c *ctx) (J, error) {
	var req struct {
		BookmarkShareURL struct {
			EncryptedUrlPassword    *string
			AddressID, AddressKeyID string
		}
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	b := req.BookmarkShareURL
	var n int
	if err := c.db().QueryRow(`SELECT COUNT(*) FROM addresses WHERE id=? AND user_id=?`, b.AddressID, c.userID).Scan(&n); err != nil || n == 0 {
		return nil, errf(422, codeInvalidValue, "The address is not yours")
	}
	u, err := s.publicURLByToken(c, c.r.PathValue("token"))
	if err != nil {
		return nil, err
	}
	if err := s.tokenGate(c, u); err != nil {
		return nil, err
	}
	// The saved link's keys come back in the bookmark list: the same
	// limits apply as to GET /drive/urls/{token}.
	if err := s.chargeTokenKeys(c, u); err != nil {
		return nil, err
	}
	now := store.Now()
	_, err = c.db().Exec(`INSERT INTO bookmarks(user_id,share_url_id,encrypted_url_password,address_id,address_key_id,created,modified) VALUES(?,?,?,?,?,?,?)`,
		c.userID, u.ID, optStr(b.EncryptedUrlPassword), b.AddressID, b.AddressKeyID, now, now)
	if err != nil {
		var exists int
		if c.db().QueryRow(`SELECT COUNT(*) FROM bookmarks WHERE user_id=? AND share_url_id=?`, c.userID, u.ID).Scan(&exists) == nil && exists > 0 {
			return nil, errf(422, codeAlreadyExists, "This link is already saved")
		}
		return nil, err
	}
	return J{"BookmarkShareURL": J{"UserID": c.userID, "Token": u.Token, "ShareURLID": u.ID,
		"EncryptedUrlPassword": optStr(b.EncryptedUrlPassword), "State": 1, "CreateTime": now, "ModifyTime": now}}, nil
}

func (s *Server) deleteBookmark(c *ctx) (J, error) {
	u, err := s.getShareURLIn(c.db(), `u.token=?`, c.r.PathValue("token"))
	if err != nil {
		return nil, err
	}
	return J{}, changed(c.db().Exec(`DELETE FROM bookmarks WHERE user_id=? AND share_url_id=?`, c.userID, u.ID))
}

// listBookmarks returns the caller's saved public links that still work.
func (s *Server) listBookmarks(c *ctx) (J, error) {
	rows, err := c.db().Query(`SELECT share_url_id, encrypted_url_password, created FROM bookmarks WHERE user_id=? ORDER BY created`, c.userID)
	if err != nil {
		return nil, err
	}
	type bm struct {
		urlID   string
		pass    sql.NullString
		created int64
	}
	var list []bm
	for rows.Next() {
		var b bm
		if err := rows.Scan(&b.urlID, &b.pass, &b.created); err != nil {
			rows.Close()
			return nil, err
		}
		list = append(list, b)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// A saved link is usually another organization's: its link, share and
	// item are read as a visitor of the public link reads them.
	pub := s.st.SystemQ("saved public links")
	out := []J{}
	for _, b := range list {
		u, err := s.activeURLIn(pub, b.urlID)
		var ae *apiError
		if errors.As(err, &ae) || errors.Is(err, sql.ErrNoRows) {
			continue // revoked or expired links drop out of the list
		}
		if err != nil {
			return nil, err
		}
		if r, err := urlRestricted(pub, u.ID); err != nil {
			return nil, err
		} else if r && !s.userPassesGate(pub, c.userID, u) {
			continue // restricted to addresses this user does not have
		}
		t, err := s.tokenJSON(pub, u)
		if err != nil {
			return nil, err
		}
		out = append(out, J{"EncryptedUrlPassword": nullStr(b.pass), "CreateTime": b.created, "Token": t})
	}
	return J{"Bookmarks": out}, nil
}
