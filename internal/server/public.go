package server

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/srpmod"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// Public links ("share URLs").
//
// The owner of a share creates a URL with a random password, optionally plus
// a custom one. The client derives an SRP verifier from that password and a
// key that unlocks the share passphrase, so the server can check a visitor's
// password without learning it. A visitor who proves the password gets a
// short-lived public session that can read, and with editor rights write,
// below the shared link through the /drive/unauth/ routes.

const (
	publicSessionTTL = 12 * time.Hour
	maxURLLifetime   = 90 * 24 * time.Hour
	crockford        = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
)

func (s *Server) publicRoutes() {
	s.handle("GET /drive/shares/{shareID}/urls", true, s.listShareURLs)
	s.handle("POST /drive/shares/{shareID}/urls", true, s.createShareURL)
	s.handle("PUT /drive/shares/{shareID}/urls/{urlID}", true, s.updateShareURL)
	s.handle("DELETE /drive/shares/{shareID}/urls/{urlID}", true, s.deleteShareURL)
	s.handle("POST /drive/shares/{shareID}/urls/delete_multiple", true, s.deleteShareURLs)
	s.handle("GET /drive/volumes/{volumeID}/urls", true, s.listVolumeURLs)

	s.handle("GET /drive/urls/{token}/info", false, s.publicInfo)
	s.handle("POST /drive/urls/{token}/auth", false, s.publicAuth)
	s.handlePublic("GET /drive/urls/{token}/links/{linkID}/path", s.publicPath)
	s.publicEmailRoutes()

	// The same operations as the signed-in routes, for public-link sessions.
	u := "/drive/unauth/v2/volumes/{volumeID}"
	s.handlePublic("POST "+u+"/links", s.loadLinks)
	s.handlePublic("GET "+u+"/folders/{linkID}/children", s.listChildren)
	s.handlePublic("POST "+u+"/folders", s.recordCreator(s.createFolder))
	s.handlePublic("PUT "+u+"/links/{linkID}/rename", s.renameLink)
	s.handlePublic("POST "+u+"/links/{linkID}/checkAvailableHashes", s.checkAvailableHashes)
	s.handlePublic("POST "+u+"/delete_multiple", s.deleteDraftLinks)
	s.handlePublic("POST "+u+"/files", s.recordCreator(s.createDraftFile))
	s.handlePublic("POST "+u+"/files/small", s.recordCreator(s.uploadSmallFile))
	s.handlePublic("POST "+u+"/files/{linkID}/revisions", s.createDraftRevision)
	s.handlePublic("POST "+u+"/files/{linkID}/revisions/small", s.uploadSmallRevision)
	s.handlePublic("GET "+u+"/files/{linkID}/revisions/{revisionID}", s.getRevisionDetails)
	s.handlePublic("PUT "+u+"/files/{linkID}/revisions/{revisionID}", s.commitRevision)
	s.handlePublic("DELETE "+u+"/files/{linkID}/revisions/{revisionID}", s.deleteRevision)
	s.handlePublic("GET "+u+"/links/{linkID}/revisions/{revisionID}/verification", s.getVerification)
	s.handlePublic("POST /drive/unauth/blocks", s.requestBlockUpload)
	s.handlePublic("POST /drive/unauth/volumes/{volumeID}/thumbnails", s.getThumbnails)
}

// authenticateAny accepts a user session or a public-link session.
func (s *Server) authenticateAny(c *ctx) error {
	uid := c.r.Header.Get("x-pm-uid")
	var urlID, accessHash string
	var expires int64
	// Before the session is known there is no organization to scope to.
	err := s.st.SystemQ("public link session: find the session").QueryRowContext(c.Context(),
		`SELECT share_url_id, access_hash, expires FROM public_sessions WHERE uid=?`, uid).Scan(&urlID, &accessHash, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return s.authenticate(c)
	}
	if err != nil {
		return err
	}
	token, _ := strings.CutPrefix(c.r.Header.Get("Authorization"), "Bearer ")
	if !hmac.Equal([]byte(accessHash), []byte(hashToken(token))) || expires < store.Now() {
		return errf(http.StatusUnauthorized, 401, "Invalid access token")
	}
	if _, err := s.activeURLIn(s.st.SystemQ("public link session: is the link still usable"), urlID); err != nil {
		return errf(422, codeNotExists, "The link is no longer available")
	}
	c.uid, c.publicURL = uid, urlID
	return nil
}

type shareURL struct {
	ID, ShareID, Token, CreatorEmail                                   string
	Permissions, Flags                                                 int
	URLPasswordSalt, SharePasswordSalt, Verifier, ModulusID, KeyPacket string
	Password                                                           string
	Name                                                               sql.NullString
	MaxAccesses, NumAccesses                                           int
	Expires, LastAccess                                                sql.NullInt64
	Created                                                            int64
	// From the share.
	VolumeID, LinkID, ShareKey, SharePassphrase string
}

const shareURLCols = `u.id, u.share_id, u.token, u.creator_email, u.permissions, u.flags, u.url_password_salt, u.share_password_salt,
	u.srp_verifier, u.srp_modulus_id, u.share_passphrase_key_packet, u.password, u.name, u.max_accesses, u.num_accesses, u.expires,
	u.last_access, u.created, s.volume_id, s.link_id, s.key, s.passphrase`

func scanShareURL(r scanner) (*shareURL, error) {
	u := &shareURL{}
	err := r.Scan(&u.ID, &u.ShareID, &u.Token, &u.CreatorEmail, &u.Permissions, &u.Flags, &u.URLPasswordSalt, &u.SharePasswordSalt,
		&u.Verifier, &u.ModulusID, &u.KeyPacket, &u.Password, &u.Name, &u.MaxAccesses, &u.NumAccesses, &u.Expires,
		&u.LastAccess, &u.Created, &u.VolumeID, &u.LinkID, &u.ShareKey, &u.SharePassphrase)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	return u, err
}

func (s *Server) getShareURLIn(q querier, where string, args ...any) (*shareURL, error) {
	return scanShareURL(q.QueryRow(`SELECT `+shareURLCols+` FROM share_urls u JOIN shares s ON s.id=u.share_id WHERE `+where, args...))
}

// activeURLIn loads a share URL that can still be used.
func (s *Server) activeURLIn(q querier, id string) (*shareURL, error) {
	u, err := s.getShareURLIn(q, `u.id=?`, id)
	if err != nil {
		return nil, err
	}
	if u.Expires.Valid && u.Expires.Int64 < store.Now() {
		return nil, errf(422, codeNotExists, "This link has expired")
	}
	// The link must be active; neither the owner of its volume nor the
	// person who made it may be suspended (operator_panel.go), disabled in
	// their organization (setMemberState) or closed by the organization
	// that removed them (deleteMember): linkHolderOff. A link someone made
	// on a shared drive or a colleague's folder is their way of handing it
	// out, as removeLeaverPublicLinks has it. And the organization of its
	// volume must allow public links (org_links.go). ca.email=? ignores case:
	// addresses.email is COLLATE NOCASE, and its unique index serves the
	// lookup, which LOWER() on the column would not.
	var state int
	var off, creatorOff bool
	var tenant string
	if err := q.QueryRow(`SELECT l.state, `+linkHolderOff("u")+`, `+linkPolicyTenant("u", "v.tenant_id")+`,
		EXISTS (SELECT 1 FROM addresses ca JOIN users cu ON cu.id=ca.user_id WHERE ca.email=? AND `+linkHolderOff("cu")+`)
		FROM links l JOIN volumes v ON v.id=l.volume_id JOIN users u ON u.id=v.user_id
		WHERE l.id=?`, u.CreatorEmail, u.LinkID).Scan(&state, &off, &tenant, &creatorOff); err != nil || state != stateActive || off || creatorOff {
		return nil, errNotFound
	}
	// Nor in a folder the owner has trashed.
	if trashed, err := underTrashedFolder(q, u.VolumeID, u.LinkID); err != nil {
		return nil, err
	} else if trashed {
		return nil, errNotFound
	}
	if on, err := publicLinksAllowed(q, tenant); err != nil {
		return nil, err
	} else if !on {
		return nil, errNotFound
	}
	return u, nil
}

// publicAccessIn gives a public-link session the URL's rights below its link.
func (s *Server) publicAccessIn(q querier, urlID, volumeID string) (*access, error) {
	u, err := s.activeURLIn(q, urlID)
	if err != nil {
		return nil, err
	}
	if u.VolumeID != volumeID {
		return nil, errNotFound
	}
	return &access{volumeID: volumeID, public: true, roots: map[string]int{u.LinkID: u.Permissions}}, nil
}

func (c *ctx) shareURLJSON(u *shareURL) J {
	return J{
		"Token": u.Token, "ShareURLID": u.ID, "ShareID": u.ShareID, "PublicUrl": c.baseURL() + "/urls/" + u.Token,
		"ExpirationTime": nullInt(u.Expires), "LastAccessTime": nullInt(u.LastAccess), "CreateTime": u.Created,
		"MaxAccesses": u.MaxAccesses, "NumAccesses": u.NumAccesses, "CreatorEmail": u.CreatorEmail, "Permissions": u.Permissions,
		"Flags": u.Flags, "UrlPasswordSalt": u.URLPasswordSalt, "SharePasswordSalt": u.SharePasswordSalt, "SRPVerifier": u.Verifier,
		"SRPModulusID": u.ModulusID, "Password": u.Password, "SharePassphraseKeyPacket": u.KeyPacket, "Name": nullStr(u.Name),
	}
}

func newURLToken() string {
	b := make([]byte, 10)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	out := make([]byte, len(b))
	for i, x := range b {
		out[i] = crockford[int(x)%len(crockford)]
	}
	return string(out)
}

func (s *Server) listShareURLs(c *ctx) (J, error) {
	sh, err := s.manageShare(c.db(), c.userID, c.r.PathValue("shareID"))
	if err != nil {
		return nil, err
	}
	rows, err := c.db().Query(`SELECT `+shareURLCols+` FROM share_urls u JOIN shares s ON s.id=u.share_id WHERE u.share_id=? ORDER BY u.created`, sh.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []J{}
	for rows.Next() {
		u, err := scanShareURL(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c.shareURLJSON(u))
	}
	return J{"ShareURLs": out, "Links": J{}}, rows.Err()
}

type shareURLReq struct {
	CreatorEmail                                                  string
	Permissions, Flags, MaxAccesses                               *int
	UrlPasswordSalt, SharePasswordSalt, SRPVerifier, SRPModulusID *string
	SharePassphraseKeyPacket, Password, Name                      *string
	ExpirationTime, ExpirationDuration                            *int64
}

// expiry turns the request's expiration fields into a unix time, or nil.
func (r *shareURLReq) expiry() (any, error) {
	now := time.Now()
	var t time.Time
	switch {
	case r.ExpirationDuration != nil && *r.ExpirationDuration > 0:
		t = now.Add(time.Duration(*r.ExpirationDuration) * time.Second)
	case r.ExpirationTime != nil && *r.ExpirationTime > 0:
		t = time.Unix(*r.ExpirationTime, 0)
	default:
		return nil, nil
	}
	if t.Before(now) || t.After(now.Add(maxURLLifetime+time.Hour)) {
		return nil, errf(422, codeInvalidValue, "The expiration time must be within the next 90 days")
	}
	return t.Unix(), nil
}

func validVerifier(b64 string) bool {
	v, err := base64.StdEncoding.DecodeString(b64)
	return err == nil && len(v) == 256
}

func (s *Server) createShareURL(c *ctx) (J, error) {
	var req shareURLReq
	if err := c.body(&req); err != nil {
		return nil, err
	}
	str := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	if req.Permissions == nil || (*req.Permissions != permRead && *req.Permissions != permWrite) || req.Flags == nil ||
		str(req.UrlPasswordSalt) == "" || str(req.SharePasswordSalt) == "" || !validVerifier(str(req.SRPVerifier)) ||
		str(req.SharePassphraseKeyPacket) == "" || str(req.Password) == "" {
		return nil, errBadInput
	}
	if str(req.SRPModulusID) != srpmod.ID {
		return nil, errf(422, codeInvalidValue, "Unknown SRP modulus")
	}
	exp, err := req.expiry()
	if err != nil {
		return nil, err
	}
	sh, err := s.manageShare(c.db(), c.userID, c.r.PathValue("shareID"))
	if err != nil {
		return nil, err
	}
	if err := c.notGuest(); err != nil {
		return nil, err
	}
	if err := s.checkPublicLink(c, c.db(), sh.ID); err != nil {
		return nil, err
	}
	if mine, err := ownsAddress(c.db(), c.userID, req.CreatorEmail); err != nil || !mine {
		return nil, errf(422, codeInvalidValue, "The creator address is not yours")
	}
	var n int
	if err := c.db().QueryRow(`SELECT COUNT(*) FROM share_urls WHERE share_id=?`, sh.ID).Scan(&n); err != nil {
		return nil, err
	}
	if n > 0 {
		return nil, errf(422, codeAlreadyExists, "This item already has a public link")
	}
	maxAcc := 0
	if req.MaxAccesses != nil {
		maxAcc = *req.MaxAccesses
	}
	id := store.NewID()
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO share_urls(id,share_id,token,creator_email,permissions,flags,url_password_salt,share_password_salt,
			srp_verifier,srp_modulus_id,share_passphrase_key_packet,password,name,max_accesses,expires,created) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			id, sh.ID, newURLToken(), req.CreatorEmail, *req.Permissions, *req.Flags, *req.UrlPasswordSalt, *req.SharePasswordSalt,
			*req.SRPVerifier, *req.SRPModulusID, *req.SharePassphraseKeyPacket, *req.Password, optStr(req.Name), maxAcc, exp, store.Now()); err != nil {
			return err
		}
		l, err := getLink(c.Context(), tx, sh.VolumeID, sh.LinkID)
		if err != nil {
			return err
		}
		if err := addEvent(c.Context(), tx, sh.VolumeID, evUpdateMeta, l); err != nil {
			return err
		}
		return linkActivity(tx, sh.VolumeID, c.userID, actPublicLink, l)
	})
	if err != nil {
		return nil, err
	}
	u, err := s.getShareURLIn(c.db(), `u.id=?`, id)
	if err != nil {
		return nil, err
	}
	return J{"ShareURL": c.shareURLJSON(u)}, nil
}

func (s *Server) updateShareURL(c *ctx) (J, error) {
	raw, err := io.ReadAll(http.MaxBytesReader(c.w, c.r.Body, 8<<20))
	if err != nil {
		return nil, errBadInput
	}
	var req shareURLReq
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &req) != nil || json.Unmarshal(raw, &fields) != nil {
		return nil, errBadInput
	}
	if err := checkLengths(&req); err != nil {
		return nil, err
	}
	// The expiration changes only when the request names it. The web client
	// always sends ExpirationTime (null for "never"); iOS sends
	// ExpirationDuration (null for "never") only when the expiration is edited,
	// and leaves it out of a permissions-only or password-only update.
	_, hasTime := fields["ExpirationTime"]
	_, hasDuration := fields["ExpirationDuration"]
	editExpiry := hasTime || hasDuration
	sh, err := s.manageShare(c.db(), c.userID, c.r.PathValue("shareID"))
	if err != nil {
		return nil, err
	}
	u, err := s.getShareURLIn(c.db(), `u.id=? AND u.share_id=?`, c.r.PathValue("urlID"), sh.ID)
	if err != nil {
		return nil, err
	}
	exp := nullInt(u.Expires)
	if editExpiry {
		if exp, err = req.expiry(); err != nil {
			return nil, err
		}
	}
	set := func(dst *string, p *string) {
		if p != nil && *p != "" {
			*dst = *p
		}
	}
	if req.Permissions != nil {
		if *req.Permissions != permRead && *req.Permissions != permWrite {
			return nil, errBadInput
		}
		u.Permissions = *req.Permissions
	}
	oldFlags := u.Flags
	if req.Flags != nil {
		u.Flags = *req.Flags
	}
	if req.MaxAccesses != nil {
		u.MaxAccesses = *req.MaxAccesses
	}
	if req.SRPVerifier != nil && *req.SRPVerifier != "" && !validVerifier(*req.SRPVerifier) {
		return nil, errBadInput
	}
	if req.SRPModulusID != nil && *req.SRPModulusID != "" && *req.SRPModulusID != srpmod.ID {
		return nil, errf(422, codeInvalidValue, "Unknown SRP modulus")
	}
	// A new verifier is a new password, except in a full save. The Drive SDK
	// (and so the web app) sends every field on each save of the link's
	// settings, the password fields with a fresh salt even when the password
	// is the same, so treating that as a new password signed visitors out in
	// the middle of a visit whenever the owner changed the expiry or the
	// permissions. The server cannot read the password from the verifier, so
	// in a full save it counts as new only when the custom password is added
	// or removed (Flags). The Android and iOS apps send the password fields
	// only when the password changes, and never the full set.
	_, hasPerms := fields["Permissions"]
	_, hasMax := fields["MaxAccesses"]
	fullSave := hasPerms && hasTime && hasMax
	newPassword := req.SRPVerifier != nil && *req.SRPVerifier != "" && *req.SRPVerifier != u.Verifier &&
		(!fullSave || u.Flags != oldFlags)
	set(&u.URLPasswordSalt, req.UrlPasswordSalt)
	set(&u.SharePasswordSalt, req.SharePasswordSalt)
	set(&u.Verifier, req.SRPVerifier)
	set(&u.KeyPacket, req.SharePassphraseKeyPacket)
	set(&u.Password, req.Password)
	if req.Name != nil {
		u.Name = sql.NullString{String: *req.Name, Valid: *req.Name != ""}
	}
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE share_urls SET permissions=?, flags=?, max_accesses=?, url_password_salt=?, share_password_salt=?, srp_verifier=?,
			share_passphrase_key_packet=?, password=?, name=?, expires=? WHERE id=?`, u.Permissions, u.Flags, u.MaxAccesses, u.URLPasswordSalt,
			u.SharePasswordSalt, u.Verifier, u.KeyPacket, u.Password, nullStr(u.Name), exp, u.ID); err != nil {
			return err
		}
		if newPassword {
			// Visitors who signed in with the old password lose access. The
			// session stays so that it answers 2501 rather than 401: a 401
			// makes clients try a token refresh that public sessions lack.
			// Such a session belongs to no link, and so to no
			// organization: row-level security lets only a system scope
			// make one. u is the caller's own link (checked above).
			_, err := tx.ExecContext(store.System(c.Context(), "public link: end the sessions of a changed link"),
				`UPDATE public_sessions SET share_url_id='' WHERE share_url_id=?`, u.ID)
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if u, err = s.getShareURLIn(c.db(), `u.id=?`, u.ID); err != nil {
		return nil, err
	}
	return J{"ShareURL": c.shareURLJSON(u)}, nil
}

// removeShareURL deletes a public link and what hangs off it.
func removeShareURL(tx *sql.Tx, shareID, urlID string) error {
	// Open sessions stay until they expire and answer 2501 from then on.
	// What hangs off the link goes first: row-level security shows those
	// rows through the link, so once it is gone a tenant cannot reach them.
	for _, t := range []string{"share_url_emails", "share_url_codes", "share_url_grants"} {
		if _, err := tx.Exec(`DELETE FROM `+t+` WHERE share_url_id=? AND share_url_id IN (SELECT id FROM share_urls WHERE share_id=?)`, urlID, shareID); err != nil {
			return err
		}
	}
	if err := changed(tx.Exec(`DELETE FROM share_urls WHERE id=? AND share_id=?`, urlID, shareID)); err != nil {
		return err
	}
	// The shared item no longer has a link (Sharing.ShareURLID): clients
	// refetch it, as they do when the link is created.
	var volumeID, linkID string
	if err := tx.QueryRow(`SELECT volume_id, link_id FROM shares WHERE id=?`, shareID).Scan(&volumeID, &linkID); err != nil {
		return err
	}
	l, err := getLink(context.TODO(), tx, volumeID, linkID)
	if err != nil {
		return err
	}
	return addEvent(context.TODO(), tx, volumeID, evUpdateMeta, l)
}

func (s *Server) deleteShareURL(c *ctx) (J, error) {
	return J{}, s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		sh, err := s.manageShare(tx, c.userID, c.r.PathValue("shareID"))
		if err != nil {
			return err
		}
		if err := removeShareURL(tx, sh.ID, c.r.PathValue("urlID")); err != nil {
			return err
		}
		return shareActivity(tx, sh.ID, activity{Action: actPublicLinkStop, Actor: c.userID})
	})
}

func (s *Server) deleteShareURLs(c *ctx) (J, error) {
	var req struct{ ShareURLIDs []string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	sh, err := s.manageShare(c.db(), c.userID, c.r.PathValue("shareID"))
	if err != nil {
		return nil, err
	}
	responses := []J{}
	for _, id := range req.ShareURLIDs {
		err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
			if err := removeShareURL(tx, sh.ID, id); err != nil {
				return err
			}
			return shareActivity(tx, sh.ID, activity{Action: actPublicLinkStop, Actor: c.userID})
		})
		resp := J{"Code": codeOK}
		var ae *apiError
		if errors.As(err, &ae) {
			resp = J{"Code": ae.Code, "Error": ae.Message}
		} else if err != nil {
			return nil, err
		}
		responses = append(responses, J{"ShareURLID": id, "Response": resp})
	}
	return J{"Code": codeOKMany, "Responses": responses}, nil
}

func (s *Server) listVolumeURLs(c *ctx) (J, error) {
	a, err := c.access()
	if err != nil {
		return nil, err
	}
	if err := a.ownerOnly(); err != nil {
		return nil, err
	}
	var mainShare string
	if err := c.db().QueryRow(`SELECT share_id FROM volumes WHERE id=?`, a.volumeID).Scan(&mainShare); err != nil {
		return nil, err
	}
	rows, err := c.db().Query(`SELECT `+shareURLCols+` FROM share_urls u JOIN shares s ON s.id=u.share_id JOIN links l ON l.id=s.link_id
		WHERE s.volume_id=? AND l.state=1 ORDER BY u.created`, a.volumeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []J{}
	for rows.Next() {
		u, err := scanShareURL(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, J{"ContextShareID": mainShare, "ShareURLs": []J{c.shareURLJSON(u)}, "LinkIDs": []string{u.LinkID}})
	}
	return J{"ShareURLContexts": out, "More": false}, rows.Err()
}

// publicURLByToken loads a usable share URL by its public token.
//
// Finding the link is a crossing: the visitor has no organization yet. Once
// it is found, the rest of the request runs in the scope of the
// organization that owns the link, unless it already has a scope of its own.
func (s *Server) publicURLByToken(c *ctx, token string) (*shareURL, error) {
	q := s.st.SystemQ("public link: find the link by its token")
	u, err := s.getShareURLIn(q, `u.token=?`, token)
	if err != nil {
		return nil, err
	}
	if u, err = s.activeURLIn(q, u.ID); err != nil {
		return nil, err
	}
	if err := s.scopeToVolume(c, u.VolumeID); err != nil {
		return nil, err
	}
	return u, nil
}

// scopeToVolume adds the organization that owns volumeID to the request's
// scope: a visitor gets that organization's scope, and a signed-in caller
// keeps theirs with it added. A system scope is left as it is.
func (s *Server) scopeToVolume(c *ctx, volumeID string) error {
	cur := store.ScopeOf(c.Context())
	if _, sys := cur.System(); sys {
		return nil
	}
	var tenant string
	err := s.st.SystemQ("public link: the organization that owns the link").
		QueryRowContext(c.Context(), `SELECT tenant_id FROM volumes WHERE id=?`, volumeID).Scan(&tenant)
	if errors.Is(err, sql.ErrNoRows) {
		return errNotFound
	}
	if err != nil {
		return err
	}
	// A signed-in caller keeps their own organizations and adds the link's:
	// the link's token is what lets them in.
	c.r = c.r.WithContext(store.WithScope(c.r.Context(), store.TenantScope(tenant, cur.Tenants()...).ForPerson(cur.User())))
	return nil
}

var errAccessLimit = errf(422, codeNotExists, "This link has reached its access limit")

func (s *Server) publicInfo(c *ctx) (J, error) {
	u, err := s.publicURLByToken(c, c.r.PathValue("token"))
	if err != nil {
		return nil, err
	}
	if u.MaxAccesses > 0 && u.NumAccesses >= u.MaxAccesses {
		return nil, errAccessLimit
	}
	if _, err := s.emailGate(c, u); err != nil {
		return nil, err // public_email.go
	}
	verifier, err := base64.StdEncoding.DecodeString(u.Verifier)
	if err != nil {
		return nil, err
	}
	srv, srpSecret, err := newSRPServer(verifier)
	if err != nil {
		return nil, err
	}
	challenge, err := srv.GenerateChallenge()
	if err != nil {
		return nil, err
	}
	session := newToken()
	if err := s.putSRP(c.Context(), session, &srpSession{server: srv, secret: srpSecret, verifier: verifier, user: "url:" + u.ID, name: "url:" + u.Token, expires: time.Now().Add(srpSessionTTL)}); err != nil {
		return nil, err
	}

	// A signed-in user who can already reach the link is told so.
	var direct any
	if s.authenticate(&ctx{s: s, w: c.w, r: c.r}) == nil {
		cc := &ctx{s: s, w: c.w, r: c.r}
		s.authenticate(cc)
		if a, err := s.volumeAccessIn(c.db(), cc.userID, u.VolumeID); err == nil {
			if p, err := a.perms(c.db(), u.LinkID); err == nil && p != 0 {
				direct = J{"VolumeID": u.VolumeID, "LinkID": u.LinkID, "DirectPermissions": p, "PublicPermissions": u.Permissions}
			}
		}
	}
	return J{
		"Modulus": srpmod.Signed, "ServerEphemeral": base64.StdEncoding.EncodeToString(challenge), "UrlPasswordSalt": u.URLPasswordSalt,
		"SRPSession": session, "Version": 4, "Flags": u.Flags, "IsDoc": false, "VendorType": 0, "DirectAccess": direct,
	}, nil
}

func (s *Server) publicAuth(c *ctx) (J, error) {
	var req struct{ ClientEphemeral, ClientProof, SRPSession string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	token := c.r.PathValue("token")
	limits := s.loginLimits(c.r, "url:"+token)
	wrong := errf(422, codeNotAllowedToGrant, "Incorrect password")

	sess := s.takeSRP(c.Context(), req.SRPSession)
	if s.limited(limits) {
		return nil, errf(422, codeTooManyAttempts, "Too many failed attempts. Please try again later")
	}
	fail := func() (J, error) {
		s.failedAll(limits)
		return nil, wrong
	}
	u, err := s.publicURLByToken(c, token)
	if err != nil {
		return nil, err
	}
	email, err := s.emailGate(c, u)
	if err != nil {
		return nil, err // public_email.go
	}
	if sess == nil || sess.user != "url:"+u.ID || sess.expires.Before(time.Now()) {
		return fail()
	}
	eph, err1 := base64.StdEncoding.DecodeString(req.ClientEphemeral)
	proof, err2 := base64.StdEncoding.DecodeString(req.ClientProof)
	if err1 != nil || err2 != nil {
		return fail()
	}
	serverProof, err := sess.server.VerifyProofs(eph, proof)
	if err != nil {
		return fail()
	}
	s.succeededAll(limits)

	uid, access := newToken(), newToken()
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		// Count the access and check the limit in one statement, so visitors
		// who all fetched /info before anyone signed in cannot pass it.
		res, err := tx.Exec(`UPDATE share_urls SET num_accesses=num_accesses+1, last_access=? WHERE id=? AND (max_accesses<=0 OR num_accesses<max_accesses)`,
			store.Now(), u.ID)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return errAccessLimit
		}
		if _, err := tx.Exec(`DELETE FROM public_sessions WHERE expires<?`, store.Now()); err != nil {
			return err
		}
		_, err = tx.Exec(`INSERT INTO public_sessions(uid,share_url_id,access_hash,expires,email) VALUES(?,?,?,?,?)`,
			uid, u.ID, hashToken(access), time.Now().Add(publicSessionTTL).Unix(), email)
		return err
	})
	if err != nil {
		return nil, err
	}
	return J{
		"UID": uid, "AccessToken": access, "ExpiresIn": int(publicSessionTTL.Seconds()), "TokenType": "Bearer",
		"ServerProof": base64.StdEncoding.EncodeToString(serverProof),
		"Share": J{"VolumeID": u.VolumeID, "LinkID": u.LinkID, "SharePasswordSalt": u.SharePasswordSalt,
			"SharePassphrase": withKeyPacket(u.SharePassphrase, u.KeyPacket), "ShareKey": u.ShareKey, "PublicPermissions": u.Permissions},
	}, nil
}

// withKeyPacket puts keyPacketB64 in place of the key packets of an armored
// message, keeping its data packet, as Proton's API does. Clients send such
// key packets when they share something:
//   - a public URL's SharePassphraseKeyPacket is the share passphrase's
//     session key encrypted with the URL password (SKESK), so a visitor can
//     open the share passphrase with the password alone;
//   - a share's PassphraseKeyPacket and NameKeyPacket are the root link's
//     passphrase and name session keys encrypted to the share key, for
//     callers who unlock the root through the share rather than its parent.
//
// If either value is not valid OpenPGP the message is returned unchanged.
func withKeyPacket(armored, keyPacketB64 string) string {
	keyPacket, err := base64.StdEncoding.DecodeString(keyPacketB64)
	if err != nil || len(keyPacket) == 0 {
		return armored
	}
	msg, err := crypto.NewPGPMessageFromArmored(armored)
	if err != nil {
		return armored
	}
	split, err := msg.SplitMessage()
	if err != nil {
		return armored
	}
	out, err := crypto.NewPGPSplitMessage(keyPacket, split.GetBinaryDataPacket()).GetPGPMessage().GetArmored()
	if err != nil {
		return armored
	}
	return out
}

// withExtraKeyPacket adds keyPacketB64 to the key packets of an armored message,
// keeping the ones it has. See shareJSON for why.
func withExtraKeyPacket(armored, keyPacketB64 string) string {
	keyPacket, err := base64.StdEncoding.DecodeString(keyPacketB64)
	if err != nil || len(keyPacket) == 0 {
		return armored
	}
	msg, err := crypto.NewPGPMessageFromArmored(armored)
	if err != nil {
		return armored
	}
	split, err := msg.SplitMessage()
	if err != nil {
		return armored
	}
	packets := append(append([]byte{}, keyPacket...), split.GetBinaryKeyPacket()...)
	out, err := crypto.NewPGPSplitMessage(packets, split.GetBinaryDataPacket()).GetPGPMessage().GetArmored()
	if err != nil {
		return armored
	}
	return out
}

// armoredSignature returns a detached signature in armored form. Clients
// send invitation and acceptance signatures as base64 binary, and the
// membership on a link carries them armored, as Proton's API does. A value
// that is already armored, or is not a signature, is returned unchanged.
func armoredSignature(sig string) string {
	if sig == "" || strings.HasPrefix(sig, "-----BEGIN") {
		return sig
	}
	raw, err := base64.StdEncoding.DecodeString(sig)
	if err != nil || len(raw) == 0 {
		return sig
	}
	out, err := crypto.NewPGPSignature(raw).GetArmored()
	if err != nil {
		return sig
	}
	return out
}

// publicPath lists the IDs from a link up to the top of the public link.
func (s *Server) publicPath(c *ctx) (J, error) {
	u, err := s.publicURLByToken(c, c.r.PathValue("token"))
	if err != nil {
		return nil, err
	}
	if err := s.tokenGate(c, u); err != nil {
		return nil, err
	}
	a, err := c.accessTo(u.VolumeID)
	if err != nil {
		return nil, err
	}
	if a.public && a.roots[u.LinkID] == 0 {
		return nil, errNotFound // a session for another link
	}
	linkID := c.r.PathValue("linkID")
	if err := a.need(c.db(), linkID, permRead); err != nil {
		return nil, err
	}
	ids := []string{}
	for cur, depth := linkID, 0; cur != "" && depth < 1000; depth++ {
		var parent sql.NullString
		err := c.db().QueryRow(`SELECT parent_id FROM links WHERE volume_id=? AND id=?`, u.VolumeID, cur).Scan(&parent)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errNotFound
		}
		if err != nil {
			return nil, err
		}
		// Stop at the public link, the volume root, or, for someone who is
		// not the owner, the top of whatever was shared with them: the IDs
		// above it are folders they cannot see.
		if cur == u.LinkID || !parent.Valid || (!a.owner && a.roots[cur] != 0) {
			break
		}
		ids = append(ids, parent.String)
		cur = parent.String
	}
	return J{"ParentLinkIDs": ids}, nil
}
