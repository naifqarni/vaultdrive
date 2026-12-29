package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"

	"github.com/naifqarni/vaultdrive/internal/srpmod"
)

// Compatibility routes: older spellings of routes the server already has,
// kept for the native apps that still call them. Each one is an alias or a
// thin wrapper around the handler of the current route. Nothing here has
// behaviour of its own beyond renaming request fields and reshaping a
// response into the layout the older route used.
//
// Dates: the Apple apps decode a few Date fields (invitation and member
// CreateTime, ShareURL CreateTime, photo AddedTime, device times) with
// Foundation's default strategy, which reads a number as seconds since
// 2001-01-01. The Proton API sends Unix seconds there, as this server does,
// and the apps only sort by those fields, so the 31-year offset is invisible.
// The server keeps Unix seconds for every client; see docs/server-behavior.md.

func (s *Server) compatRoutes() {
	s.compatAccountRoutes()
	s.compatDriveRoutes()
}

// compatAccountRoutes registers the unversioned account paths that the
// Apple apps' ProtonCore sends without the /core/v4 or /auth/v4 prefix, and
// small platform-only account routes.
func (s *Server) compatAccountRoutes() {
	s.handle("GET /users", true, s.getUser)
	s.handle("GET /addresses", true, s.getAddresses)
	s.handle("GET /keys/salts", true, s.getSalts)
	s.handle("POST /keys/setup", true, s.setupKeys)
	s.handle("POST /keys/address", true, s.createAddressKey)
	s.handle("PUT /keys/private", true, s.updatePrivateKeys)
	s.handle("PUT /settings/password", true, s.updateLoginPassword)
	s.handle("GET /users/available", false, s.usernameAvailable)
	s.handle("GET /users/availableExternal", false, s.emailAvailable)
	s.handle("POST /users/external", false, s.createUserExternal)
	s.handle("POST /v4/users", false, s.createUser)
	s.handle("GET /auth/modulus", false, func(c *ctx) (J, error) {
		return J{"Modulus": srpmod.Signed, "ModulusID": srpmod.ID}, nil
	})
	// Sign-up email codes (email_verify.go). Without a mailer any code is
	// accepted. The check also refuses an address that is already taken,
	// which is the one answer (2500) the apps act on.
	s.handle("POST /users/code", false, s.sendSignupCode)
	s.handle("PUT /users/check", false, s.checkSignupCode)

	// HEAD is how the Apple apps test reachability.
	s.handle("HEAD /core/v4/tests/ping", false, func(c *ctx) (J, error) { return J{}, nil })
	// The legacy rating flag of the iOS app. The general feature route
	// answers it already; the literal path keeps it visible in the coverage.
	s.handle("GET /core/v4/features/RatingIOSDrive", true, func(c *ctx) (J, error) {
		return J{"Feature": featureJSON("RatingIOSDrive")}, nil
	})
	s.handle("PUT /core/v4/features/RatingIOSDrive/value", true, func(c *ctx) (J, error) {
		return J{"Feature": featureJSON("RatingIOSDrive")}, nil
	})
	// The StoreKit account token of the iOS payment screens: a stable UUID
	// per user that reveals nothing about the user ID.
	s.handle("GET /auth/v4/sessions/uuid", true, func(c *ctx) (J, error) {
		h := sha256.Sum256([]byte("vaultdrive-user-uuid\x00" + c.userID))
		h[6], h[8] = h[6]&0x0f|0x40, h[8]&0x3f|0x80
		x := hex.EncodeToString(h[:16])
		return J{"UUID": x[0:8] + "-" + x[8:12] + "-" + x[12:16] + "-" + x[16:20] + "-" + x[20:32]}, nil
	})
	// Push registration and removal, crash and TLS reports, and statistics are
	// accepted and dropped, like the other reports: nothing leaves the server.
	s.handle("POST /core/v4/devices", true, func(c *ctx) (J, error) { return J{}, nil })
	s.handle("DELETE /core/v4/pushes/{id}", true, func(c *ctx) (J, error) { return J{}, nil })
	for _, p := range []string{"POST /data/v1/stats", "POST /core/v4/reports/tls", "POST /core/v4/reports/sentry/api/{projectID}/envelope"} {
		s.handle(p, false, func(c *ctx) (J, error) { return J{}, nil })
	}
}

func (s *Server) checkSignupCode(c *ctx) (J, error) {
	var req struct{ Token, TokenType string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	email, _, _ := emailToken(req.Token)
	// Where sign-up is not open, whether an address has an account is only
	// told to someone holding its code (signupVerifiedFirst).
	first, err := s.signupVerifiedFirst(c)
	if err != nil {
		return nil, err
	}
	checkCode := func() error {
		if s.emailVerificationOn() && (req.TokenType == "" || req.TokenType == "email") {
			return s.checkEmailCode(email, req.Token, false)
		}
		return nil
	}
	if first {
		if err := checkCode(); err != nil {
			return nil, err
		}
	}
	if email != "" {
		taken, err := s.nameTaken(c.Context(), email)
		if err != nil {
			return nil, err
		}
		if taken {
			return nil, errf(422, codeAlreadyExists, "Email address already used")
		}
	}
	if !first {
		if err := checkCode(); err != nil {
			return nil, err
		}
	}
	return J{}, nil
}

// compatDriveRoutes registers the share-scoped write routes of the older
// clients (Windows, Android and iOS with their SDK flags off, and the Go
// client) on top of the volume handlers. The share-scoped read routes are
// in legacy.go, the per-share event routes beside the other events.
func (s *Server) compatDriveRoutes() {
	sh := "/drive/shares/{shareID}"
	// Older bodies name the signer SignatureAddress.
	s.handle("POST "+sh+"/folders", true, s.viaShare(withFields(s.createFolder, "SignatureAddress", "SignatureEmail")))
	s.handle("PUT "+sh+"/links/{linkID}/rename", true, s.viaShare(withFields(s.renameLink, "SignatureAddress", "NameSignatureEmail")))
	// The parent folder in the path is informational: each link is checked
	// on its own, as on the volume route.
	s.handle("POST "+sh+"/folders/{parentLinkID}/trash_multiple", true, s.viaShare(s.trashLinks))

	s.handle("GET "+sh+"/trash", true, s.viaShare(s.legacyTrash))
	s.handle("DELETE "+sh+"/trash", true, s.viaShare(s.emptyTrash))
	s.handle("PUT "+sh+"/trash/restore_multiple", true, s.viaShare(s.restoreLinks))
	s.handle("POST "+sh+"/trash/delete_multiple", true, s.viaShare(s.deleteTrashedLinks))

	s.handle("POST "+sh+"/files", true, s.viaShare(s.createDraftFile))
	s.handle("GET "+sh+"/files/{linkID}/revisions", true, s.viaShare(s.listRevisions))
	s.handle("POST "+sh+"/files/{linkID}/revisions", true, s.viaShare(s.createDraftRevision))
	s.handle("PUT "+sh+"/files/{linkID}/revisions/{revisionID}", true, s.viaShare(s.commitRevision))
	s.handle("DELETE "+sh+"/files/{linkID}/revisions/{revisionID}", true, s.viaShare(s.deleteRevision))
	s.handle("POST "+sh+"/files/{linkID}/revisions/{revisionID}/restore", true, s.viaShare(s.restoreRevision))
	s.handle("GET "+sh+"/links/{linkID}/revisions/{revisionID}/verification", true, s.viaShare(s.getVerification))

	s.handle("PUT /drive/volumes/{volumeID}/links/move-multiple", true, s.moveMultiple)
}

// withFields copies a request field to the name the handler reads, when
// the request has the old name and not the new one.
func withFields(h handler, from, to string) handler {
	return func(c *ctx) (J, error) {
		raw, err := io.ReadAll(io.LimitReader(c.r.Body, 8<<20))
		if err != nil {
			return nil, errBadInput
		}
		var m map[string]json.RawMessage
		if json.Unmarshal(raw, &m) == nil && m != nil {
			if _, has := m[to]; !has {
				if v, ok := m[from]; ok {
					m[to] = v
					raw, _ = json.Marshal(m)
				}
			}
		}
		c.r.Body = io.NopCloser(bytes.NewReader(raw))
		return h(c)
	}
}

// legacyTrash lists the trash of a share's volume as whole links, with
// their parents keyed by link ID.
func (s *Server) legacyTrash(c *ctx) (J, error) {
	res, err := s.listTrash(c)
	if err != nil {
		return nil, err
	}
	a, err := c.access()
	if err != nil {
		return nil, err
	}
	email, err := s.ownerEmail(c.db(), a.volumeID)
	if err != nil {
		return nil, err
	}
	links, parents := []J{}, J{}
	for _, group := range res["Trash"].([]J) {
		ids, parentIDs := group["LinkIDs"].([]string), group["ParentIDs"].([]string)
		for i, id := range ids {
			for _, x := range []struct {
				id     string
				parent bool
			}{{id, false}, {parentIDs[i], true}} {
				if x.parent && (x.id == "" || parents[x.id] != nil) {
					continue
				}
				l, err := getLink(c.Context(), c.db(), a.volumeID, x.id)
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
				if x.parent {
					parents[x.id] = j
				} else {
					links = append(links, j)
				}
			}
		}
	}
	return J{"Links": links, "Parents": parents}, nil
}

// moveMultiple is the batch move of the iOS move picker and the Android
// apps: one moveLink per link, with the batch-wide signer fields, and one
// result per link.
func (s *Server) moveMultiple(c *ctx) (J, error) {
	var req struct {
		ParentLinkID       string
		NameSignatureEmail *string
		SignatureEmail     *string
		Links              []struct {
			LinkID, Name, NodePassphrase, Hash    string
			OriginalHash, NodePassphraseSignature *string
		}
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.ParentLinkID == "" || len(req.Links) == 0 || len(req.Links) > maxBatch {
		return nil, errBadInput
	}
	responses := []J{}
	for _, l := range req.Links {
		one := J{
			"ParentLinkID": req.ParentLinkID, "Name": l.Name, "NodePassphrase": l.NodePassphrase, "Hash": l.Hash,
			"OriginalHash": l.OriginalHash, "NodePassphraseSignature": l.NodePassphraseSignature,
			"NameSignatureEmail": req.NameSignatureEmail, "SignatureEmail": req.SignatureEmail,
		}
		b, _ := json.Marshal(one)
		r := c.r.Clone(c.r.Context())
		r.Body = io.NopCloser(bytes.NewReader(b))
		r.SetPathValue("linkID", l.LinkID)
		sub := *c
		sub.r = r
		resp := J{"Code": codeOK}
		if _, err := s.moveLink(&sub); err != nil {
			var ae *apiError
			if !errors.As(err, &ae) {
				return nil, err
			}
			resp = J{"Code": ae.Code, "Error": ae.Message}
			if ae.Details != nil {
				resp["Details"] = ae.Details
			}
		}
		responses = append(responses, J{"LinkID": l.LinkID, "Response": resp})
	}
	return J{"Code": codeOKMany, "Responses": responses}, nil
}
