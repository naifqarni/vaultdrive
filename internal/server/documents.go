package server

import (
	"database/sql"
	"net/http"
)

// Documents, share migrations and volume recovery routes that the web app
// calls. Proton Docs content itself is served by a separate service, so here
// a document is an ordinary file node with a Docs media type and an empty
// committed revision.

func (s *Server) documentRoutes() {
	s.handle("POST /drive/shares/{shareID}/documents", true, s.viaShare(s.createDocument))
	s.handle("GET /drive/migrations/shareaccesswithnode/unmigrated", true, s.unmigratedShares)
	s.handle("POST /drive/migrations/shareaccesswithnode", true, s.migrateShares)
	s.handle("PUT /drive/volumes/{volumeID}/restore", true, s.restoreVolume)
	s.handle("PUT /drive/volumes/{volumeID}/delete_locked", true, s.deleteLockedVolumes)
	s.handle("PUT /drive/volumes/{volumeID}/links/transfer-multiple", true, func(c *ctx) (J, error) { return s.transferPhotos(c, false) })
}

var documentTypes = map[int]string{1: "application/vnd.proton.doc", 2: "application/vnd.proton.sheet"}

func (s *Server) createDocument(c *ctx) (J, error) {
	a, err := c.access()
	if err != nil {
		return nil, err
	}
	var req struct {
		draftFileReq
		ManifestSignature string
		DocumentType      *int
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	typ := 1
	if req.DocumentType != nil {
		typ = *req.DocumentType
	}
	mime, ok := documentTypes[typ]
	if !ok || req.ManifestSignature == "" {
		return nil, errBadInput
	}
	req.MIMEType = mime
	if err := s.requireDriveKeysIn(c, a.volumeID, req.NodeKey); err != nil {
		return nil, err
	}
	var linkID, revisionID string
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if err := a.need(tx, req.ParentLinkID, permWrite); err != nil {
			return err
		}
		linkID, revisionID, err = s.insertDraftFile(tx, a.volumeID, &req.draftFileReq)
		if err != nil {
			return err
		}
		l, err := getLink(tx, a.volumeID, linkID)
		if err != nil {
			return err
		}
		rev, err := getRevision(tx, linkID, revisionID)
		if err != nil {
			return err
		}
		return commit(tx, a.volumeID, c.userID, l, rev, &commitReq{ManifestSignature: req.ManifestSignature, SignatureAddress: req.SignatureAddress})
	})
	if err != nil {
		return nil, err
	}
	return J{"Document": J{"VolumeID": a.volumeID, "LinkID": linkID, "RevisionID": revisionID}}, nil
}

// Shares on this server always carry their passphrase as a node key packet,
// so there is never anything to migrate.
func (s *Server) unmigratedShares(c *ctx) (J, error) {
	return J{"ShareIDs": []string{}}, nil
}

func (s *Server) migrateShares(c *ctx) (J, error) {
	var req struct {
		PassphraseNodeKeyPackets []struct{ ShareID, PassphraseNodeKeyPacket string }
		UnreadableShareIDs       []string
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	errs := []J{}
	for _, p := range req.PassphraseNodeKeyPackets {
		errs = append(errs, J{"ShareID": p.ShareID, "Error": "This share does not need migration", "Code": codeInvalidRequirements})
	}
	return J{"ShareIDs": []string{}, "Errors": errs}, nil
}

// Volumes are locked only when a password reset loses the keys, which this
// server does not do, so there is no locked volume to restore or delete.
func (s *Server) restoreVolume(c *ctx) (J, error) {
	a, err := c.access()
	if err != nil {
		return nil, err
	}
	if err := a.ownerOnly(); err != nil {
		return nil, err
	}
	return nil, errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "The volume is not locked")
}

func (s *Server) deleteLockedVolumes(c *ctx) (J, error) {
	a, err := c.access()
	if err != nil {
		return nil, err
	}
	return J{}, a.ownerOnly()
}
