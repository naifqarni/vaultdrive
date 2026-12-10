package server

import (
	"database/sql"
	"errors"
	"strconv"
	"time"
)

// Smaller Drive routes from the API that the SDK and apps call around the
// core file operations: removing one's own recent uploads, trash and
// thumbnail listings by volume, documents, and account features that have a
// fixed answer on a self-hosted server.

func (s *Server) extraRoutes() {
	v2 := "/drive/v2/volumes/{volumeID}"
	s.handle("POST "+v2+"/remove-mine", true, s.removeMine)
	s.handlePublic("POST /drive/unauth/v2/volumes/{volumeID}/remove-mine", s.removeMine)
	s.handle("GET "+v2+"/trash", true, s.listTrashV2)
	s.handle("POST /drive/volumes/{volumeID}/revisions/thumbnails", true, s.revisionThumbnails)
	s.handlePublic("POST /drive/unauth/volumes/{volumeID}/revisions/thumbnails", s.revisionThumbnails)
	s.handle("POST "+v2+"/documents", true, s.createDocument)
	s.handlePublic("POST /drive/unauth/v2/volumes/{volumeID}/documents", s.recordCreator(s.createDocument))
	s.handle("POST /drive/v2/shares/{shareID}/security", true, s.securityScan)

	s.handle("GET /drive/entitlements", true, s.entitlements)
	s.handle("GET /drive/health/hash-check", true, func(c *ctx) (J, error) { return J{"Check": false}, nil })
	s.handle("POST /drive/health/hash-check", true, s.acceptBody)
	s.handle("GET /drive/sanitization/mhk", true, s.missingHashKeys)
	s.handle("POST /drive/sanitization/mhk", true, s.fixMissingHashKeys)
	s.handle("GET /drive/v2/checklist/get-started", true, s.checklist)
	s.handle("POST /drive/v2/checklist/get-started/seen-completed-list", true, func(c *ctx) (J, error) { return J{}, nil })
	s.handle("GET /drive/v2/onboarding", true, s.onboarding)
	s.handle("GET /drive/v2/onboarding/fresh-account", true, func(c *ctx) (J, error) { return J{"EndTime": nil, "Quota": nil}, nil })
	s.handle("POST /drive/v2/onboarding/fresh-account", true, func(c *ctx) (J, error) { return J{}, nil })
	s.handle("POST /drive/report/share", true, s.reportAbuse)
	s.handle("POST /drive/report/url", false, s.reportAbuse)
	s.handle("POST /drive/unauth/report/share", false, s.reportAbuse)
	s.handle("GET /drive/organization/volumes", true, func(c *ctx) (J, error) { return J{"Volumes": []J{}}, nil })
	s.handle("GET /drive/organization/volumes/admin", true, func(c *ctx) (J, error) { return J{"Volumes": []J{}}, nil })
	s.handle("POST /drive/organization/volumes", true, func(c *ctx) (J, error) {
		return nil, errf(422, codeNotAllowed, "Organizations are not available on this server")
	})
}

// recordCreator remembers which public-link session created a node, so that
// the visitor can later remove it with remove-mine.
func (s *Server) recordCreator(h handler) handler {
	return func(c *ctx) (J, error) {
		res, err := h(c)
		if err != nil || c.publicURL == "" {
			return res, err
		}
		var id any
		if f, ok := res["Folder"].(J); ok {
			id = f["ID"]
		} else if f, ok := res["File"].(J); ok {
			id = f["ID"]
		} else if d, ok := res["Document"].(J); ok {
			id = d["LinkID"]
		} else {
			id = res["LinkID"]
		}
		if linkID, ok := id.(string); ok && linkID != "" {
			if _, err := s.st.DB.Exec(`INSERT INTO public_created(link_id, uid) VALUES(?,?)
				ON CONFLICT(link_id) DO UPDATE SET uid=excluded.uid`, linkID, c.uid); err != nil {
				return nil, err
			}
		}
		return res, nil
	}
}

const removeMineWindow = time.Hour

// removeMine deletes, skipping the trash, nodes the caller created within the
// last hour: a visitor's own uploads in their session, or a signed-in user's
// nodes signed with one of their addresses. Folders must be empty.
func (s *Server) removeMine(c *ctx) (J, error) {
	return s.perLink(c, permWrite, func(tx *sql.Tx, volumeID string, l *link) error {
		notMine := errf(422, codeNotAllowed, "Only items you created in the last hour can be removed this way")
		if l.Created < time.Now().Add(-removeMineWindow).Unix() {
			return notMine
		}
		if c.publicURL != "" {
			var n int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM public_created WHERE link_id=? AND uid=?`, l.ID, c.uid).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				return notMine
			}
		} else {
			var n int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM addresses WHERE user_id=? AND email=?`, c.userID, l.SigEmail.String).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				return notMine
			}
			if err := tx.QueryRow(`SELECT COUNT(*) FROM revisions WHERE link_id=? AND signature_email IS NOT NULL
				AND signature_email NOT IN (SELECT email FROM addresses WHERE user_id=?)`, l.ID, c.userID).Scan(&n); err != nil {
				return err
			}
			if n > 0 {
				return notMine
			}
		}
		if l.Type == linkFolder {
			var n int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM links WHERE parent_id=? AND state IN (0,1,2)`, l.ID).Scan(&n); err != nil {
				return err
			}
			if n > 0 {
				return errf(422, codeInvalidRequirements, "The folder is not empty")
			}
		}
		if _, err := tx.Exec(`DELETE FROM public_created WHERE link_id=?`, l.ID); err != nil {
			return err
		}
		return deleteTree(tx, volumeID, l)
	})
}

// listTrashV2 pages through the trashed items of a volume by ID; the last
// page is short and the one after it empty (rule 6.4).
func (s *Server) listTrashV2(c *ctx) (J, error) {
	a, err := c.access()
	if err != nil {
		return nil, err
	}
	if err := a.ownerOnly(); err != nil {
		return nil, err
	}
	q := c.r.URL.Query()
	page, _ := strconv.Atoi(q.Get("Page"))
	size, _ := strconv.Atoi(q.Get("PageSize"))
	if size <= 0 || size > 500 {
		size = 500
	}
	if page < 0 {
		page = 0
	}
	rows, err := s.st.DB.Query(`SELECT id FROM links WHERE volume_id=? AND state=2 ORDER BY seq LIMIT ? OFFSET ?`, a.volumeID, size, page*size)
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
	return J{"TrashedLinkIDs": ids}, rows.Err()
}

// revisionThumbnails hands out download URLs for one thumbnail type of
// several revisions; unknown or unreadable revisions go to Errors.
func (s *Server) revisionThumbnails(c *ctx) (J, error) {
	a, err := c.access()
	if err != nil {
		return nil, err
	}
	var req struct {
		RevisionIDs []string
		Type        int
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if len(req.RevisionIDs) > maxBatch || req.Type < 1 || req.Type > 3 {
		return nil, errBadInput
	}
	base := c.baseURL()
	thumbs, errs := []J{}, []J{}
	for _, revID := range req.RevisionIDs {
		var linkID, blockID string
		err := s.st.DB.QueryRow(`SELECT r.link_id, b.id FROM revisions r JOIN blocks b ON b.revision_id=r.id
			WHERE r.id=? AND r.volume_id=? AND r.state IN (1,2) AND b.kind=1 AND b.idx=? AND b.uploaded=1`, revID, a.volumeID, req.Type).Scan(&linkID, &blockID)
		if err == nil {
			err = a.need(s.st.DB, linkID, permRead)
		}
		var ae *apiError
		if errors.Is(err, sql.ErrNoRows) || errors.As(err, &ae) {
			errs = append(errs, J{"RevisionID": revID, "Error": "Thumbnail not found", "Code": codeNotExists})
			continue
		}
		if err != nil {
			return nil, err
		}
		thumbs = append(thumbs, J{"RevisionID": revID, "BareURL": base + "/storage/blocks/" + blockID, "Token": s.storageToken(c, "get", blockID)})
	}
	return J{"Thumbnails": thumbs, "Errors": errs}, nil
}

// entitlements: revisions are kept without a count or age limit, and public
// links can be made editable.
func (s *Server) entitlements(c *ctx) (J, error) {
	return J{"Entitlements": J{"MaxRevisionCount": 0, "MaxRevisionDays": 3650, "PublicCollaboration": true}}, nil
}

func (s *Server) acceptBody(c *ctx) (J, error) {
	var v map[string]any
	if err := c.body(&v); err != nil {
		return nil, err
	}
	return J{}, nil
}

// missingHashKeys lists the caller's folders that have no node hash key, so
// that a client can generate one (sanitization).
func (s *Server) missingHashKeys(c *ctx) (J, error) {
	rows, err := s.st.DB.Query(`SELECT l.id, l.volume_id, v.share_id FROM links l JOIN volumes v ON v.id=l.volume_id
		WHERE v.user_id=? AND l.type=1 AND l.state IN (1,2) AND (l.node_hash_key IS NULL OR l.node_hash_key='')`, c.userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []J{}
	for rows.Next() {
		var linkID, volumeID, shareID string
		if err := rows.Scan(&linkID, &volumeID, &shareID); err != nil {
			return nil, err
		}
		out = append(out, J{"LinkID": linkID, "VolumeID": volumeID, "ShareID": shareID})
	}
	return J{"NodesWithMissingNodeHashKey": out}, rows.Err()
}

func (s *Server) fixMissingHashKeys(c *ctx) (J, error) {
	var req struct {
		NodesWithMissingNodeHashKey []struct{ LinkID, VolumeID, PGPArmoredEncryptedNodeHashKey string }
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	return J{}, s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		for _, n := range req.NodesWithMissingNodeHashKey {
			if n.PGPArmoredEncryptedNodeHashKey == "" {
				return errBadInput
			}
			res, err := tx.Exec(`UPDATE links SET node_hash_key=? WHERE id=? AND volume_id=? AND type=1
				AND (node_hash_key IS NULL OR node_hash_key='') AND volume_id IN (SELECT id FROM volumes WHERE user_id=?)`,
				n.PGPArmoredEncryptedNodeHashKey, n.LinkID, n.VolumeID, c.userID)
			if err := changed(res, err); err != nil {
				return err
			}
		}
		return nil
	})
}

// checklist: there is no get-started reward programme on this server.
func (s *Server) checklist(c *ctx) (J, error) {
	return J{"Items": []string{}, "CreatedAt": nil, "ExpiresAt": nil, "UserWasRewarded": false, "Seen": true,
		"Completed": true, "RewardInGB": 0, "Visible": false}, nil
}

func (s *Server) onboarding(c *ctx) (J, error) {
	var pending, volumes int
	if err := s.st.DB.QueryRow(`SELECT COUNT(*) FROM invitations WHERE invitee_user_id=?`, c.userID).Scan(&pending); err != nil {
		return nil, err
	}
	if err := s.st.DB.QueryRow(`SELECT COUNT(*) FROM volumes WHERE user_id=?`, c.userID).Scan(&volumes); err != nil {
		return nil, err
	}
	return J{"HasPendingInvitations": pending > 0, "IsFreshAccount": volumes == 0}, nil
}

// reportAbuse records an abuse report in the server log for the operator.
// The report's passphrases and passwords are not logged.
func (s *Server) reportAbuse(c *ctx) (J, error) {
	var req struct {
		AbuseCategory, ShareID, ShareURL string
		LinkID, VolumeID                 *string
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	s.log.Warn("abuse report", "category", req.AbuseCategory, "share", req.ShareID, "link", optStr(req.LinkID),
		"volume", optStr(req.VolumeID), "path", c.r.URL.Path)
	return J{}, nil
}
