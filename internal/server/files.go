package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"github.com/naifqarni/vaultdrive/internal/blobstore"
	"github.com/naifqarni/vaultdrive/internal/store"
)

const (
	blockContent = 0
	blockThumb   = 1

	maxBlockSize     = 8 << 20  // encrypted blocks are 4 MiB plus overhead
	maxSmallFileBody = 16 << 20 // metadata, one block and thumbnails
)

func (s *Server) fileRoutes() {
	v2 := "/drive/v2/volumes/{volumeID}"
	s.handle("POST "+v2+"/files", true, s.createDraftFile)
	s.handle("POST "+v2+"/files/small", true, s.uploadSmallFile)
	s.handle("POST "+v2+"/files/{linkID}/revisions", true, s.createDraftRevision)
	s.handle("POST "+v2+"/files/{linkID}/revisions/small", true, s.uploadSmallRevision)
	s.handle("GET "+v2+"/files/{linkID}/revisions", true, s.listRevisions)
	s.handle("GET "+v2+"/files/{linkID}/revisions/{revisionID}", true, s.getRevisionDetails)
	s.handle("PUT "+v2+"/files/{linkID}/revisions/{revisionID}", true, s.commitRevision)
	s.handle("DELETE "+v2+"/files/{linkID}/revisions/{revisionID}", true, s.deleteRevision)
	s.handle("POST "+v2+"/files/{linkID}/revisions/{revisionID}/restore", true, s.restoreRevision)
	s.handle("GET "+v2+"/links/{linkID}/revisions/{revisionID}/verification", true, s.getVerification)
	s.handle("POST /drive/blocks", true, s.requestBlockUpload)
	s.handle("POST /drive/volumes/{volumeID}/thumbnails", true, s.getThumbnails)

	// Block transfer is authorised by the storage token alone.
	s.mux.HandleFunc("POST /storage/blocks/{blockID}", s.uploadBlock)
	s.mux.HandleFunc("GET /storage/blocks/{blockID}", s.downloadBlock)
}

type revision struct {
	ID, LinkID                   string
	State                        int
	ManifestSig, XAttr, SigEmail sql.NullString
	Size                         int64
	ChecksumVerified             bool
	ClientUID                    sql.NullString
	Created                      int64
}

const revCols = `id, link_id, state, manifest_sig, xattr, signature_email, size, checksum_verified, client_uid, created`

func scanRevision(r scanner) (*revision, error) {
	v := &revision{}
	err := r.Scan(&v.ID, &v.LinkID, &v.State, &v.ManifestSig, &v.XAttr, &v.SigEmail, &v.Size, &v.ChecksumVerified, &v.ClientUID, &v.Created)
	return v, err
}

func getRevision(q querier, linkID, revisionID string) (*revision, error) {
	v, err := scanRevision(q.QueryRow(`SELECT `+revCols+` FROM revisions WHERE link_id=? AND id=?`, linkID, revisionID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	return v, err
}

// thumbnailsJSON lists the uploaded thumbnails of a revision. The size field
// has a different name in link and revision responses.
func (s *Server) thumbnailsJSON(q querier, revisionID, sizeField string) ([]J, error) {
	rows, err := q.Query(`SELECT id, idx, hash, size FROM blocks WHERE revision_id=? AND kind=1 AND uploaded=1 ORDER BY idx`, revisionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []J{}
	for rows.Next() {
		var id, hash string
		var typ int
		var size int64
		if err := rows.Scan(&id, &typ, &hash, &size); err != nil {
			return nil, err
		}
		out = append(out, J{"ThumbnailID": id, "Type": typ, "Hash": hash, sizeField: size})
	}
	return out, rows.Err()
}

func (s *Server) revisionJSON(q querier, v *revision) (J, error) {
	thumbs, err := s.thumbnailsJSON(q, v.ID, "Size")
	if err != nil {
		return nil, err
	}
	out := J{
		"ID": v.ID, "ManifestSignature": nullStr(v.ManifestSig), "Size": v.Size, "State": v.State, "XAttr": nullStr(v.XAttr),
		"Thumbnail": 0, "ThumbnailHash": nil, "ThumbnailSize": 0, "Thumbnails": thumbs,
		"ChecksumVerified": v.ChecksumVerified, "ClientUID": nullStr(v.ClientUID), "IsImported": false, "ThirdParty": false, "Sdk": true,
		"CreateTime": v.Created, "SignatureEmail": nullStr(v.SigEmail), "SignatureAddress": nullStr(v.SigEmail), "Photo": nil,
	}
	if len(thumbs) > 0 {
		out["Thumbnail"], out["ThumbnailHash"], out["ThumbnailSize"] = 1, thumbs[0]["Hash"], thumbs[0]["Size"]
	}
	return out, nil
}

// fileLink loads the file link named in the path.
func (c *ctx) fileLink(q querier, want int) (string, *link, error) {
	a, err := c.accessIn(q)
	if err != nil {
		return "", nil, err
	}
	l, err := a.link(q, c.r.PathValue("linkID"), want)
	if err != nil {
		return "", nil, err
	}
	if l.Type != linkFile {
		return "", nil, errBadInput
	}
	return a.volumeID, l, nil
}

type draftFileReq struct {
	ParentLinkID, Name, Hash, MIMEType, NodeKey, NodePassphrase, NodePassphraseSignature string
	ContentKeyPacket                                                                     string
	ContentKeyPacketSignature, SignatureAddress, ClientUID                               *string
	// IntendedUploadSize is the file's size rounded down (to 100 kB by
	// Proton's SDK), sent so that an upload that cannot fit is refused
	// before any block is sent.
	IntendedUploadSize *int64
}

// intendedSizeFits refuses a draft whose announced size would not fit in
// what is left of the quota the volume counts against. The blocks are still
// checked as they arrive; this only spares the client from sending them.
func (s *Server) intendedSizeFits(q interface {
	QueryRow(string, ...any) *sql.Row
}, volumeID string, size *int64) error {
	if size == nil || *size <= 0 {
		return nil
	}
	used, maxSpace, err := s.volumeSpace(q, volumeID)
	if err != nil {
		return err
	}
	// Compared without adding, so a huge announced size cannot overflow.
	if *size > maxSpace-used {
		return errf(422, codeInsufficientQuota, "Storage quota exceeded")
	}
	return nil
}

// insertDraftFile creates a file link in draft state with one draft revision.
func (s *Server) insertDraftFile(ctx context.Context, tx *sql.Tx, volumeID string, req *draftFileReq) (linkID, revisionID string, err error) {
	if req.Name == "" || req.Hash == "" || req.NodeKey == "" || req.NodePassphrase == "" || req.NodePassphraseSignature == "" || req.ContentKeyPacket == "" {
		return "", "", errBadInput
	}
	if raw, err := base64.StdEncoding.DecodeString(req.ContentKeyPacket); err != nil || len(raw) < 32 {
		return "", "", errBadInput
	}
	if req.MIMEType == "" {
		req.MIMEType = "application/octet-stream"
	}
	if _, err := activeFolder(ctx, tx, volumeID, req.ParentLinkID); err != nil {
		return "", "", err
	}
	if err := nameConflict(ctx, tx, volumeID, req.ParentLinkID, req.Hash, ""); err != nil {
		return "", "", err
	}
	if err := s.checkFolderLimits(ctx, tx, volumeID, req.ParentLinkID, "", 0); err != nil {
		return "", "", err
	}
	if err := s.checkLinkCap(tx, volumeID, 1); err != nil {
		return "", "", err
	}
	linkID, revisionID = store.NewID(), store.NewID()
	now := store.Now()
	if _, err := tx.Exec(`INSERT INTO links(id,volume_id,parent_id,type,state,name,name_hash,node_key,node_passphrase,node_passphrase_sig,
		signature_email,name_signature_email,mime,content_key_packet,content_key_packet_sig,client_uid,created,modified)
		VALUES(?,?,?,2,0,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		linkID, volumeID, req.ParentLinkID, req.Name, req.Hash, req.NodeKey, req.NodePassphrase, req.NodePassphraseSignature,
		optStr(req.SignatureAddress), optStr(req.SignatureAddress), req.MIMEType, req.ContentKeyPacket,
		optStr(req.ContentKeyPacketSignature), optStr(req.ClientUID), now, now); err != nil {
		return "", "", err
	}
	_, err = tx.Exec(`INSERT INTO revisions(id,link_id,volume_id,state,client_uid,created) VALUES(?,?,?,0,?,?)`,
		revisionID, linkID, volumeID, optStr(req.ClientUID), now)
	return linkID, revisionID, err
}

func (s *Server) createDraftFile(c *ctx) (J, error) {
	a, err := c.access()
	if err != nil {
		return nil, err
	}
	volumeID := a.volumeID
	var req draftFileReq
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if err := s.intendedSizeFits(c.db(), volumeID, req.IntendedUploadSize); err != nil {
		return nil, err
	}
	if err := s.requireDriveKeysIn(c, volumeID, req.NodeKey); err != nil {
		return nil, err
	}
	var linkID, revisionID string
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if err := a.need(tx, req.ParentLinkID, permWrite); err != nil {
			return err
		}
		linkID, revisionID, err = s.insertDraftFile(c.Context(), tx, volumeID, &req)
		return err
	})
	if err != nil {
		return nil, err
	}
	return J{"File": J{"ID": linkID, "RevisionID": revisionID, "ClientUID": optStr(req.ClientUID)}}, nil
}

// insertDraftRevision adds a draft revision to an existing active file.
// publicUID is the public-link session that starts it, if any.
func insertDraftRevision(tx *sql.Tx, volumeID string, l *link, currentRevisionID string, clientUID *string, publicUID string) (string, error) {
	if l.State != stateActive || !l.ActiveRevisionID.Valid {
		return "", errf(422, codeInvalidRequirements, "The file is not active")
	}
	if currentRevisionID != "" && currentRevisionID != l.ActiveRevisionID.String {
		return "", errf(422, codeInvalidRequirements, "The file was changed in the meantime")
	}
	var draftID string
	var draftClient sql.NullString
	err := tx.QueryRow(`SELECT id, client_uid FROM revisions WHERE link_id=? AND state=0 LIMIT 1`, l.ID).Scan(&draftID, &draftClient)
	if err == nil {
		return "", &apiError{Status: 422, Code: codeAlreadyExists, Message: "An upload of a new version is already in progress",
			Details: J{"ConflictLinkID": l.ID, "ConflictDraftRevisionID": draftID, "ConflictDraftClientUID": nullStr(draftClient)}}
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	id := store.NewID()
	_, err = tx.Exec(`INSERT INTO revisions(id,link_id,volume_id,state,client_uid,public_uid,created) VALUES(?,?,?,0,?,?,?)`,
		id, l.ID, volumeID, optStr(clientUID), publicUID, store.Now())
	return id, err
}

func (s *Server) createDraftRevision(c *ctx) (J, error) {
	var req struct {
		CurrentRevisionID  string
		ClientUID          *string
		IntendedUploadSize *int64
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	var id string
	err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		volumeID, l, err := c.fileLink(tx, permWrite)
		if err != nil {
			return err
		}
		if err := s.intendedSizeFits(tx, volumeID, req.IntendedUploadSize); err != nil {
			return err
		}
		id, err = insertDraftRevision(tx, volumeID, l, req.CurrentRevisionID, req.ClientUID, c.publicUID())
		return err
	})
	if err != nil {
		return nil, err
	}
	return J{"Revision": J{"ID": id}}, nil
}

// verificationCode is the value clients combine with the start of each
// encrypted block to prove they encrypted it with the file's content key.
func verificationCode(contentKeyPacket string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(contentKeyPacket)
	if err != nil || len(raw) < 32 {
		return nil, errBadInput
	}
	return raw[len(raw)-32:], nil
}

func (s *Server) getVerification(c *ctx) (J, error) {
	_, l, err := c.fileLink(c.db(), permWrite)
	if err != nil {
		return nil, err
	}
	if _, err := getRevision(c.db(), l.ID, c.r.PathValue("revisionID")); err != nil {
		return nil, err
	}
	code, err := verificationCode(l.ContentKeyPacket.String)
	if err != nil {
		return nil, err
	}
	return J{"VerificationCode": base64.StdEncoding.EncodeToString(code), "ContentKeyPacket": l.ContentKeyPacket.String}, nil
}

func (s *Server) requestBlockUpload(c *ctx) (J, error) {
	var req struct {
		LinkID, RevisionID string
		VolumeID, ShareID  *string
		AddressID          *string
		BlockList          []struct {
			Index        int
			Size         int64
			EncSignature *string
			Verifier     *struct{ Token string }
		}
		ThumbnailList []struct{ Type int }
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if len(req.BlockList)+len(req.ThumbnailList) > maxBatch {
		return nil, errBadInput
	}
	seen, declared := map[int]bool{}, int64(0)
	for _, b := range req.BlockList {
		// No block is larger than maxBlockSize (readBlock), so a larger
		// size is a lie, and summing such sizes could overflow past the
		// quota check below.
		if seen[b.Index] || b.Size < 0 || b.Size > maxBlockSize {
			return nil, errBadInput
		}
		seen[b.Index] = true
		declared += b.Size
	}
	volumeID := ""
	if req.VolumeID != nil {
		volumeID = *req.VolumeID
	} else if req.ShareID != nil {
		c.db().QueryRow(`SELECT volume_id FROM shares WHERE id=?`, *req.ShareID).Scan(&volumeID)
	}
	a, err := c.accessTo(volumeID)
	if err != nil {
		return nil, err
	}
	if err := a.need(c.db(), req.LinkID, permWrite); err != nil {
		return nil, err
	}
	// Refuse early when the declared block sizes cannot fit (clients that
	// send no sizes are still checked when the blocks arrive).
	if err := s.quotaLeft(c.db(), volumeID, declared); err != nil {
		return nil, err
	}
	var email sql.NullString
	if req.AddressID != nil && *req.AddressID != "" && !a.public {
		if err := c.db().QueryRow(`SELECT email FROM addresses WHERE id=? AND user_id=?`, *req.AddressID, c.userID).Scan(&email); err != nil {
			return nil, errf(422, codeInvalidValue, "Unknown address")
		}
		email.String = publicEmail(email.String)
	}
	base := c.baseURL()
	var uploadLinks, thumbLinks []J
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		uploadLinks, thumbLinks = []J{}, []J{} // a retry starts again
		rev, err := getRevision(tx, req.LinkID, req.RevisionID)
		if err != nil {
			return err
		}
		if rev.State != revDraft {
			return errf(422, codeInvalidRequirements, "The revision is not a draft")
		}
		if err := store.TouchUpload(c.Context(), tx, rev.ID, s.now().Unix()); err != nil {
			return err
		}
		// Asking again for the same index replaces the earlier, unfinished block.
		add := func(kind, idx int, encSig *string, verifier any) (string, error) {
			if _, err := tx.Exec(detachBlocks+`revision_id=? AND kind=? AND idx=?`, rev.ID, kind, idx); err != nil {
				return "", err
			}
			id := store.NewID()
			_, err := tx.Exec(`INSERT INTO blocks(id,revision_id,volume_id,kind,idx,enc_signature,signature_email,verifier) VALUES(?,?,?,?,?,?,?,?)`,
				id, rev.ID, volumeID, kind, idx, optStr(encSig), nullStr(email), verifier)
			return id, err
		}
		for _, b := range req.BlockList {
			if b.Index < 1 {
				return errBadInput
			}
			var verifier any
			if b.Verifier != nil {
				verifier = b.Verifier.Token
			}
			id, err := add(blockContent, b.Index, b.EncSignature, verifier)
			if err != nil {
				return err
			}
			url := base + "/storage/blocks/" + id
			uploadLinks = append(uploadLinks, J{"Index": b.Index, "BareURL": url, "URL": url, "Token": s.storageToken(c, "put", id)})
		}
		for _, t := range req.ThumbnailList {
			if t.Type < 1 || t.Type > 3 {
				return errBadInput
			}
			id, err := add(blockThumb, t.Type, nil, nil)
			if err != nil {
				return err
			}
			url := base + "/storage/blocks/" + id
			thumbLinks = append(thumbLinks, J{"ThumbnailType": t.Type, "BareURL": url, "URL": url, "Token": s.storageToken(c, "put", id)})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.removeOrphanBlocks()
	return J{"UploadLinks": uploadLinks, "ThumbnailLinks": thumbLinks, "ThumbnailLink": nil}, nil
}

// storeBlock saves block data in the block store and returns its size and
// SHA-256. Blocks are small, so the data is read into memory first: the size
// limit is checked before anything is stored, and stores that need the length
// up front (S3) get it.
func (s *Server) storeBlock(ctx context.Context, id string, src io.Reader) (int64, []byte, error) {
	release, err := s.blockBuffer(ctx)
	if err != nil {
		return 0, nil, err
	}
	defer release()
	data, err := readBlock(src, 0)
	if err != nil {
		return 0, nil, err
	}
	sum := sha256.Sum256(data)
	if err := s.blocks.Put(context.Background(), id, bytes.NewReader(data), int64(len(data))); err != nil {
		return 0, nil, err
	}
	return int64(len(data)), sum[:], nil
}

// defaultBlockBuffers is how many blocks may be held in memory at once by
// default (Config.MaxBlockBuffers).
const defaultBlockBuffers = 64

// blockBuffer waits for room to hold one block in memory, and returns the
// function that gives the room back. Each upload reads its block (up to
// 8 MiB) into memory before storing it; without a cap, memory grew with
// the number of uploads in flight (the web client sends five blocks at
// once per file), and a few hundred concurrent uploads took a 4 GB server
// past 1.4 GB (docs/performance.md, "What the load test found and fixed"). Waiting
// uploads hold their connection unread, so the clients slow down instead of
// failing. A request that is cancelled while waiting gives up.
func (s *Server) blockBuffer(ctx context.Context) (func(), error) {
	select {
	case s.blockBuffers <- struct{}{}:
		return func() { <-s.blockBuffers }, nil
	case <-ctx.Done():
		return nil, clientReadErr{ctx.Err()}
	}
}

// readBlock reads one block of a request into memory, refusing one over the
// block size limit.
//
// hint, when positive, is about how long the block is (the request's
// Content-Length): the buffer is made that size at once instead of growing
// by doubling, which for a 4 MiB block allocated about twice its size.
func readBlock(src io.Reader, hint int64) ([]byte, error) {
	var buf bytes.Buffer
	if hint > 0 {
		buf.Grow(int(min(hint, maxBlockSize+1)))
	}
	_, err := buf.ReadFrom(io.LimitReader(clientReader{src}, maxBlockSize+1))
	if err != nil {
		return nil, clientReadError(err)
	}
	data := buf.Bytes()
	if len(data) > maxBlockSize {
		return nil, errf(http.StatusRequestEntityTooLarge, codeInvalidValue, "Block is too large")
	}
	return data, nil
}

// clientReader marks errors from reading a request body, such as a body cut
// short or one over the size limit, so that they are answered as the
// client's fault rather than as an internal error.
type clientReader struct{ r io.Reader }

type clientReadErr struct{ err error }

func (e clientReadErr) Error() string { return e.err.Error() }
func (e clientReadErr) Unwrap() error { return e.err }

func (r clientReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if err != nil && err != io.EOF {
		err = clientReadErr{err}
	}
	return n, err
}

// clientReadError turns an error from reading the request body into the API
// error for it, and leaves any other error (a full disk) as it is.
func clientReadError(err error) error {
	var ce clientReadErr
	if !errors.As(err, &ce) {
		return err
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return errf(http.StatusRequestEntityTooLarge, codeInvalidValue, "Request body is too large")
	}
	return errBadInput
}

// checkVerifier confirms the token the client sent for a block matches the
// stored data: token = code XOR the first 32 bytes of the encrypted block.
func (s *Server) checkVerifier(id, token string, code []byte) error {
	f, err := s.blocks.Open(context.Background(), id)
	if err != nil {
		return err
	}
	defer f.Close()
	head := make([]byte, len(code))
	n, err := io.ReadFull(f, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return err
	}
	return verifyBlockHead(head[:n], token, code)
}

// verifyBlockHead checks a block's verification token against the start of
// its data (shorter blocks count as zero-padded).
func verifyBlockHead(data []byte, token string, code []byte) error {
	want, err := base64.StdEncoding.DecodeString(token)
	if err != nil || len(want) != len(code) {
		return errf(422, codeVerificationFailed, "Invalid block verification token")
	}
	for i := range code {
		var b byte
		if i < len(data) {
			b = data[i]
		}
		if want[i] != code[i]^b {
			return errf(422, codeVerificationFailed, "Block verification failed")
		}
	}
	return nil
}

// quotaLeft fails when storing size more bytes would exceed the quota the
// volume counts against (volumeSpace).
func (s *Server) quotaLeft(q querier, volumeID string, size int64) error {
	used, maxSpace, err := s.volumeSpace(q, volumeID)
	if err != nil {
		return err
	}
	if used+size > maxSpace {
		return errf(422, codeInsufficientQuota, "Storage quota exceeded")
	}
	return nil
}

func (s *Server) uploadBlock(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("blockID")
	if err := s.checkStorageToken(r, "put", id, r.Header.Get("pm-storage-token")); err != nil {
		// Clients ask for a fresh URL on 404, so an expired token must be 404.
		s.writeErr(w, r, err)
		return
	}
	err := func() error {
		var volumeID, revisionID string
		var kind, uploaded int
		var verifier sql.NullString
		err := s.st.SystemQ("block upload with a signed storage token").QueryRow(`SELECT volume_id, revision_id, kind, uploaded, verifier FROM blocks WHERE id=?`, id).
			Scan(&volumeID, &revisionID, &kind, &uploaded, &verifier)
		if errors.Is(err, sql.ErrNoRows) || revisionID == "" {
			return errStorageGone
		}
		if err != nil {
			return err
		}
		// Blocks of a committed revision are immutable: an upload token that
		// is still valid must not rewrite the content of an active file.
		var revState int
		if err := s.st.SystemQ("block upload with a signed storage token").QueryRow(`SELECT state FROM revisions WHERE id=?`, revisionID).Scan(&revState); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errStorageGone
			}
			return err
		}
		if revState != revDraft {
			return errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "The revision is not a draft")
		}
		// A block that already arrived may be sent again (a retry after a
		// lost response); the new bytes replace the old ones.
		var oldSize int64
		var oldHash string
		if uploaded == 1 {
			s.st.SystemQ("block upload with a signed storage token").QueryRow(`SELECT COALESCE(size,0), hash FROM blocks WHERE id=?`, id).Scan(&oldSize, &oldHash)
		}
		release, err := s.blockBuffer(r.Context())
		if err != nil {
			return err
		}
		defer release()
		r.Body = http.MaxBytesReader(w, r.Body, maxBlockSize+(1<<20))
		mr, err := r.MultipartReader()
		if err != nil {
			return errBadInput
		}
		var part io.Reader
		for {
			p, err := mr.NextPart()
			if err != nil {
				return errBadInput
			}
			if p.FormName() == "Block" {
				part = p
				break
			}
		}
		// Everything is checked on the data in memory before it is stored:
		// a refused attempt must leave a block that already arrived as it
		// was, because the client was told that one is stored (several
		// attempts of one block can be in flight at once, and a commit may
		// already rely on it).
		data, err := readBlock(part, r.ContentLength)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		hash := base64.StdEncoding.EncodeToString(sum[:])
		if uploaded == 1 && hash == oldHash {
			// The same bytes again: nothing to write.
			return store.TouchUpload(r.Context(), s.st.SystemQ("block upload with a signed storage token"), revisionID, s.now().Unix())
		}
		size := int64(len(data))
		if err := s.quotaLeft(s.st.SystemQ("block upload with a signed storage token"), volumeID, size-oldSize); err != nil {
			return err
		}
		if kind == blockContent && verifier.Valid {
			var ckp string
			if err := s.st.SystemQ("block upload with a signed storage token").QueryRow(`SELECT l.content_key_packet FROM links l JOIN revisions r ON r.link_id=l.id WHERE r.id=?`, revisionID).Scan(&ckp); err != nil {
				return err
			}
			code, err := verificationCode(ckp)
			if err != nil {
				return err
			}
			if err := verifyBlockHead(data, verifier.String, code); err != nil {
				return err
			}
		}
		// Each attempt stores its data under a key of its own, never over
		// data already stored: an attempt that arrives late (the draft was
		// committed while its data was read or stored) must not change the
		// content of a committed file, and two attempts in flight must not
		// leave a row whose hash names the other's data.
		key := newBlockKey(id)
		if err := s.blocks.Put(context.Background(), key, bytes.NewReader(data), size); err != nil {
			s.deleteBlock(key) // a store may hold part of it
			return err
		}
		oldKey, err := s.attachBlockData(revisionID, id, key, size, hash)
		if err != nil {
			s.deleteBlock(key)
			return err
		}
		// The data this attempt replaced belonged to the draft's row
		// alone.
		if oldKey != "" && oldKey != key {
			s.deleteBlock(oldKey)
		}
		if err := store.TouchUpload(r.Context(), s.st.SystemQ("block upload with a signed storage token"), revisionID, s.now().Unix()); err != nil {
			s.log.Error("record upload activity", "revision", revisionID, "err", err)
		}
		return nil
	}()
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, J{"Code": codeOK})
}

// newBlockKey returns a fresh key in the block store for data of block id.
// Keys are the block ID, a dot and 96 random bits, so they stay URL-safe
// and the garbage collector can tell them apart.
func newBlockKey(id string) string {
	var b [12]byte
	rand.Read(b[:])
	return id + "." + hex.EncodeToString(b[:])
}

// blockKey is where the data of a block is stored: the key its row names,
// or the block ID for blocks stored before keys existed and for blocks
// written in one request with their row (small uploads, copies).
func blockKey(id, key string) string {
	if key != "" {
		return key
	}
	return id
}

// attachBlockData points block id of draft revision revisionID at the data
// stored under key, with its size and hash. It returns the key of the data
// it replaced, or "" when none was stored. It fails with errStorageGone when
// the draft was committed or deleted, or the block declared again, while
// the data arrived: the committed row keeps the data it had.
//
// It runs in a transaction that takes the revision's lock, as commit does,
// so a commit cannot count the blocks while an attempt swaps one.
func (s *Server) attachBlockData(revisionID, id, key string, size int64, hash string) (string, error) {
	ctx := store.WithLocks(store.System(context.Background(), "block upload with a signed storage token"), "rev:"+revisionID)
	var replaced string
	err := s.st.TxContext(ctx, func(tx *sql.Tx) error {
		replaced = ""
		var old string
		var had int
		err := tx.QueryRow(`SELECT b.storage_key, b.uploaded FROM blocks b JOIN revisions r ON r.id=b.revision_id
			WHERE b.id=? AND r.id=? AND r.state=0`, id, revisionID).Scan(&old, &had)
		if errors.Is(err, sql.ErrNoRows) {
			return errStorageGone
		}
		if err != nil {
			return err
		}
		res, err := tx.Exec(`UPDATE blocks SET uploaded=1, size=?, hash=?, storage_key=? WHERE id=? AND revision_id=?`,
			size, hash, key, id, revisionID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return errStorageGone
		}
		if had == 1 || old != "" {
			replaced = blockKey(id, old)
		}
		return nil
	})
	return replaced, err
}

func (s *Server) downloadBlock(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("blockID")
	tok := r.Header.Get("pm-storage-token")
	if tok == "" {
		// Revision.Blocks[].URL embeds the token for clients that GET it
		// verbatim (legacy iOS/macOS DownloadBlockEndpoint).
		tok = r.URL.Query().Get("Token")
	}
	if err := s.checkStorageToken(r, "get", id, tok); err != nil {
		// Clients ask for a fresh URL on 404, so an expired token must be 404.
		s.writeErr(w, r, err)
		return
	}
	var key string
	err := s.st.SystemQ("block download with a signed storage token").QueryRow(`SELECT storage_key FROM blocks WHERE id=?`, id).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		s.writeErr(w, r, errStorageGone)
		return
	}
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	f, err := s.blocks.Open(r.Context(), blockKey(id, key))
	if errors.Is(err, blobstore.ErrNotExist) {
		s.writeErr(w, r, errStorageGone)
		return
	}
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeContent(w, r, "", f.ModTime(), f)
}

type commitReq struct {
	ManifestSignature                       string
	SignatureAddress, SignatureEmail, XAttr *string
	ChecksumVerified                        bool
	Photo                                   *photoCommit // photos volumes only
}

// commit makes a fully uploaded draft revision the active one. actor is the
// user who uploaded it, for the activity feed ("" for a public-link visitor).
func commit(tx *sql.Tx, volumeID, actor string, l *link, rev *revision, req *commitReq) error {
	// Upload attempts swap a block's data under this lock
	// (attachBlockData): the blocks counted here stay the blocks committed.
	if err := store.Lock(tx, "rev:"+rev.ID); err != nil {
		return err
	}
	if rev.State != revDraft {
		return errf(422, codeNotDraft, "The revision is not a draft")
	}
	if req.ManifestSignature == "" {
		return errBadInput
	}
	var missing int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM blocks WHERE revision_id=? AND uploaded=0`, rev.ID).Scan(&missing); err != nil {
		return err
	}
	if missing > 0 {
		return errf(422, codeInvalidRequirements, "Some blocks were not uploaded")
	}
	// Content block indexes must be consecutive, starting at 1.
	var n, maxIdx sql.NullInt64
	var size int64
	if err := tx.QueryRow(`SELECT COUNT(*), MAX(idx) FROM blocks WHERE revision_id=? AND kind=0`, rev.ID).Scan(&n, &maxIdx); err != nil {
		return err
	}
	if n.Int64 != maxIdx.Int64 {
		return errf(422, codeInvalidRequirements, "Block indexes are not consecutive")
	}
	if err := tx.QueryRow(`SELECT COALESCE(SUM(size),0) FROM blocks WHERE revision_id=?`, rev.ID).Scan(&size); err != nil {
		return err
	}
	email := req.SignatureEmail
	if email == nil {
		email = req.SignatureAddress
	}
	now := store.Now()
	if _, err := tx.Exec(`UPDATE revisions SET state=2 WHERE link_id=? AND state=1`, l.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE revisions SET state=1, manifest_sig=?, xattr=?, signature_email=?, size=?, checksum_verified=?, created=? WHERE id=?`,
		req.ManifestSignature, optStr(req.XAttr), optStr(email), size, req.ChecksumVerified, now, rev.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE links SET state=1, active_revision_id=?, modified=? WHERE id=?`, rev.ID, now, l.ID); err != nil {
		return err
	}
	typ := evUpdateContent
	if l.State == stateDraft {
		typ = evCreate
	}
	if err := savePhoto(tx, volumeID, l, req.Photo); err != nil {
		return err
	}
	committed := *l
	committed.State = stateActive
	if err := addEvent(context.TODO(), tx, volumeID, typ, &committed); err != nil {
		return err
	}
	action := actFileEdit
	if typ == evCreate {
		action = actFileUpload
	}
	return linkActivity(tx, volumeID, actor, action, &committed)
}

func (s *Server) commitRevision(c *ctx) (J, error) {
	var req commitReq
	if err := c.body(&req); err != nil {
		return nil, err
	}
	return J{}, s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		volumeID, l, err := c.fileLink(tx, permWrite)
		if err != nil {
			return err
		}
		if l.State == stateTrashed {
			return errf(422, codeInvalidRequirements, "The file is in the trash")
		}
		rev, err := getRevision(tx, l.ID, c.r.PathValue("revisionID"))
		if err != nil {
			return err
		}
		return commit(tx, volumeID, c.userID, l, rev, &req)
	})
}

func (s *Server) listRevisions(c *ctx) (J, error) {
	_, l, err := c.fileLink(c.db(), permRead)
	if err != nil {
		return nil, err
	}
	// The active revision first: Proton's clients (web RevisionsModal, the SDK) take the first
	// entry as the current version. After a restore the active one is older than the
	// revision it replaced, so creation order alone would show the wrong one as current.
	rows, err := c.db().Query(`SELECT `+revCols+` FROM revisions WHERE link_id=? AND state IN (1,2) ORDER BY CASE WHEN state=1 THEN 0 ELSE 1 END, created DESC, rowid DESC`, l.ID)
	if err != nil {
		return nil, err
	}
	var revs []*revision
	for rows.Next() {
		v, err := scanRevision(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		revs = append(revs, v)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []J{}
	for _, v := range revs {
		j, err := s.revisionJSON(c.db(), v)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return J{"Revisions": out}, nil
}

func (s *Server) getRevisionDetails(c *ctx) (J, error) {
	_, l, err := c.fileLink(c.db(), permRead)
	if err != nil {
		return nil, err
	}
	rev, err := getRevision(c.db(), l.ID, c.r.PathValue("revisionID"))
	if err != nil {
		return nil, err
	}
	out, err := s.revisionJSON(c.db(), rev)
	if err != nil {
		return nil, err
	}
	q := c.r.URL.Query()
	from, _ := strconv.Atoi(q.Get("FromBlockIndex"))
	if from < 1 {
		from = 1
	}
	size, _ := strconv.Atoi(q.Get("PageSize"))
	if size < 1 || size > 500 {
		size = 500
	}
	noURLs := q.Get("NoBlockUrls") == "true" || q.Get("NoBlockUrls") == "1"
	rows, err := c.db().Query(`SELECT id, idx, hash, enc_signature, signature_email FROM blocks
		WHERE revision_id=? AND kind=0 AND uploaded=1 AND idx>=? ORDER BY idx LIMIT ?`, rev.ID, from, size)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	base := c.baseURL()
	blocks := []J{}
	for rows.Next() {
		var id, hash string
		var idx int
		var encSig, email sql.NullString
		if err := rows.Scan(&id, &idx, &hash, &encSig, &email); err != nil {
			return nil, err
		}
		b := J{"Index": idx, "Hash": hash, "Token": nil, "URL": nil, "BareURL": nil, "EncSignature": nullStr(encSig), "SignatureEmail": nullStr(email)}
		if !noURLs {
			// The SDK and web send Token in pm-storage-token to BareURL. The
			// legacy Swift downloader GETs URL verbatim with no storage header,
			// so URL carries the same token in its query string.
			bare, tok := base+"/storage/blocks/"+id, s.storageToken(c, "get", id)
			b["Token"], b["URL"], b["BareURL"] = tok, bare+"?Token="+url.QueryEscape(tok), bare
		}
		blocks = append(blocks, b)
	}
	out["Blocks"] = blocks
	return J{"Revision": out}, rows.Err()
}

func (s *Server) deleteRevision(c *ctx) (J, error) {
	err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		volumeID, l, err := c.fileLink(tx, permWrite)
		if err != nil {
			return err
		}
		rev, err := getRevision(tx, l.ID, c.r.PathValue("revisionID"))
		if err != nil {
			return err
		}
		if rev.State == revActive {
			return errf(422, codeInvalidRequirements, "The active revision cannot be deleted")
		}
		// A visitor of a public link may cancel an unfinished upload of
		// their own link session, a new version they started or a file
		// they created, not erase the owner's version history or cancel
		// someone else's upload.
		if c.publicURL != "" {
			if rev.State != revDraft {
				return errf(422, codeNotAllowed, "Only unfinished uploads can be deleted through a public link")
			}
			var n int
			if err := tx.QueryRow(`SELECT (SELECT COUNT(*) FROM revisions WHERE id=? AND public_uid=?)
				+ (SELECT COUNT(*) FROM public_created WHERE link_id=? AND uid=?)`, rev.ID, c.uid, l.ID, c.uid).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				return errf(422, codeNotAllowed, "Only uploads you started can be deleted through a public link")
			}
		}
		if rev.State != revDraft {
			if err := refuseIfVolumeHeld(tx, volumeID); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(detachBlocks+`revision_id=?`, rev.ID); err != nil {
			return err
		}
		_, err = tx.Exec(`DELETE FROM revisions WHERE id=?`, rev.ID)
		return err
	})
	s.removeOrphanBlocks()
	return J{}, err
}

// restoreRevision makes an older revision the active one again.
func (s *Server) restoreRevision(c *ctx) (J, error) {
	return J{}, s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		volumeID, l, err := c.fileLink(tx, permWrite)
		if err != nil {
			return err
		}
		rev, err := getRevision(tx, l.ID, c.r.PathValue("revisionID"))
		if err != nil {
			return err
		}
		if rev.State != revObsolete || l.State != stateActive {
			return errf(422, codeInvalidRequirements, "Only an older revision of an active file can be restored")
		}
		if _, err := tx.Exec(`UPDATE revisions SET state=2 WHERE link_id=? AND state=1`, l.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE revisions SET state=1 WHERE id=?`, rev.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE links SET active_revision_id=?, modified=? WHERE id=?`, rev.ID, store.Now(), l.ID); err != nil {
			return err
		}
		if err := addEvent(c.Context(), tx, volumeID, evUpdateContent, l); err != nil {
			return err
		}
		return linkActivity(tx, volumeID, c.userID, actRevisionRestore, l)
	})
}

func (s *Server) getThumbnails(c *ctx) (J, error) {
	a, err := c.access()
	if err != nil {
		return nil, err
	}
	volumeID := a.volumeID
	var req struct{ ThumbnailIDs []string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if len(req.ThumbnailIDs) > maxBatch {
		return nil, errBadInput
	}
	base := c.baseURL()
	thumbs, errs := []J{}, []J{}
	for _, id := range req.ThumbnailIDs {
		var n int
		if err := c.db().QueryRow(`SELECT COUNT(*) FROM blocks WHERE id=? AND volume_id=? AND kind=1 AND uploaded=1 AND revision_id<>''`, id, volumeID).Scan(&n); err != nil {
			return nil, err
		}
		if n == 1 && !a.owner {
			var linkID string
			if err := c.db().QueryRow(`SELECT r.link_id FROM revisions r JOIN blocks b ON b.revision_id=r.id WHERE b.id=?`, id).Scan(&linkID); err != nil {
				return nil, err
			}
			if a.need(c.db(), linkID, permRead) != nil {
				n = 0
			}
		}
		if n == 0 {
			errs = append(errs, J{"ThumbnailID": id, "Error": "Thumbnail not found", "Code": codeNotExists})
			continue
		}
		url := base + "/storage/blocks/" + id
		thumbs = append(thumbs, J{"ThumbnailID": id, "BareURL": url, "Token": s.storageToken(c, "get", id)})
	}
	return J{"Thumbnails": thumbs, "Errors": errs}, nil
}

// Small uploads send the metadata, the single content block and thumbnails in
// one multipart request, and are committed in the same step.
type smallMeta struct {
	// New file.
	ParentLinkID, Name, NameHash, NodePassphrase, NodePassphraseSignature, NodeKey, MIMEType, ContentKeyPacket string
	ContentKeyPacketSignature                                                                                  *string
	// New revision of an existing file.
	CurrentRevisionID string
	// Both.
	SignatureEmail, XAttr, ContentBlockEncSignature, ContentBlockVerificationToken *string
	ManifestSignature                                                              string
	Photo                                                                          *photoCommit
	ChecksumVerified                                                               bool
}

type smallPart struct {
	kind, idx int
	id        string
	size      int64
	hash      []byte
}

func (s *Server) smallUpload(c *ctx, newFile bool) (J, error) {
	a, err := c.access()
	if err != nil {
		return nil, err
	}
	volumeID := a.volumeID
	c.r.Body = http.MaxBytesReader(c.w, c.r.Body, maxSmallFileBody)
	mr, err := c.r.MultipartReader()
	if err != nil {
		return nil, errBadInput
	}
	var meta *smallMeta
	var parts []smallPart
	cleanup := func() {
		for _, p := range parts {
			s.deleteBlock(p.id)
		}
	}
	for {
		p, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			cleanup()
			return nil, errBadInput
		}
		name := p.FormName()
		if name == "Metadata" {
			meta = &smallMeta{}
			if err := json.NewDecoder(p).Decode(meta); err != nil {
				cleanup()
				return nil, errBadInput
			}
			if err := checkLengths(meta); err != nil {
				cleanup()
				return nil, err
			}
			// A new file brings a new node key (crypto_profile.go).
			if newFile && meta.NodeKey != "" {
				if err := s.requireDriveKeysIn(c, volumeID, meta.NodeKey); err != nil {
					cleanup()
					return nil, err
				}
			}
			continue
		}
		part := smallPart{id: store.NewID()}
		switch name {
		case "ContentBlock":
			part.kind, part.idx = blockContent, 1
		case "ThumbnailBlockType_1", "ThumbnailBlockType_2", "ThumbnailBlockType_3":
			part.kind, part.idx = blockThumb, int(name[len(name)-1]-'0')
		default:
			continue
		}
		if part.size, part.hash, err = s.storeBlock(c.Context(), part.id, p); err != nil {
			cleanup()
			return nil, err
		}
		parts = append(parts, part)
	}
	if meta == nil {
		cleanup()
		return nil, errBadInput
	}
	var total int64
	for _, p := range parts {
		total += p.size
	}
	if err := s.quotaLeft(c.db(), volumeID, total); err != nil {
		cleanup()
		return nil, err
	}

	var linkID, revisionID string
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		var l *link
		if newFile {
			if err := a.need(tx, meta.ParentLinkID, permWrite); err != nil {
				return err
			}
			linkID, revisionID, err = s.insertDraftFile(c.Context(), tx, volumeID, &draftFileReq{
				ParentLinkID: meta.ParentLinkID, Name: meta.Name, Hash: meta.NameHash, MIMEType: meta.MIMEType, NodeKey: meta.NodeKey,
				NodePassphrase: meta.NodePassphrase, NodePassphraseSignature: meta.NodePassphraseSignature,
				ContentKeyPacket: meta.ContentKeyPacket, ContentKeyPacketSignature: meta.ContentKeyPacketSignature,
				SignatureAddress: meta.SignatureEmail,
			})
			if err != nil {
				return err
			}
		} else {
			linkID = c.r.PathValue("linkID")
			if l, err = a.link(tx, linkID, permWrite); err != nil {
				return err
			}
			if l.Type != linkFile {
				return errBadInput
			}
			if revisionID, err = insertDraftRevision(tx, volumeID, l, meta.CurrentRevisionID, nil, c.publicUID()); err != nil {
				return err
			}
		}
		if l, err = getLink(c.Context(), tx, volumeID, linkID); err != nil {
			return err
		}
		for _, p := range parts {
			var encSig *string
			if p.kind == blockContent {
				encSig = meta.ContentBlockEncSignature
				if meta.ContentBlockVerificationToken != nil {
					code, err := verificationCode(l.ContentKeyPacket.String)
					if err != nil {
						return err
					}
					if err := s.checkVerifier(p.id, *meta.ContentBlockVerificationToken, code); err != nil {
						return err
					}
				}
			}
			if _, err := tx.Exec(`INSERT INTO blocks(id,revision_id,volume_id,kind,idx,hash,size,enc_signature,signature_email,uploaded) VALUES(?,?,?,?,?,?,?,?,?,1)`,
				p.id, revisionID, volumeID, p.kind, p.idx, base64.StdEncoding.EncodeToString(p.hash), p.size, optStr(encSig), optStr(meta.SignatureEmail)); err != nil {
				return err
			}
		}
		rev, err := getRevision(tx, linkID, revisionID)
		if err != nil {
			return err
		}
		return commit(tx, volumeID, c.userID, l, rev, &commitReq{ManifestSignature: meta.ManifestSignature, SignatureEmail: meta.SignatureEmail,
			XAttr: meta.XAttr, ChecksumVerified: meta.ChecksumVerified, Photo: meta.Photo})
	})
	if err != nil {
		cleanup()
		return nil, err
	}
	return J{"LinkID": linkID, "RevisionID": revisionID}, nil
}

func (s *Server) uploadSmallFile(c *ctx) (J, error)     { return s.smallUpload(c, true) }
func (s *Server) uploadSmallRevision(c *ctx) (J, error) { return s.smallUpload(c, false) }
