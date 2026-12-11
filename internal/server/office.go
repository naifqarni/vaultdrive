package server

import (
	"database/sql"
	"errors"
	"net/http"

	"github.com/naifqarni/vaultdrive/internal/officerelay"
)

// Office co-editing: a relay for the web app's office editor (.xlsx, .docx,
// .pptx), so that several people can edit one file at once. See
// docs/office-relay.md.
//
// Proton's clients have no such feature and no such route, so this is a
// vaultdrive extension. The browsers encrypt every message with a key derived
// from the file's content session key, which the server never has: the
// relay orders and forwards ciphertext. It keeps the messages since the last
// saved revision in memory only (internal/officerelay), never in the
// database.

const officeWSPath = "/drive/v2/office/ws"

func (s *Server) officeRoutes() {
	if s.officeSecret == nil {
		secret, err := s.st.Secret("office-relay-token-key")
		if err != nil {
			panic(err)
		}
		s.officeSecret = secret
	}
	s.office = officerelay.NewHub()
	s.office.Allowed = s.officeAllowed
	if s.cfg.RealtimeRecheck > 0 {
		s.office.RecheckInterval = s.cfg.RealtimeRecheck
	}

	s.handle("POST /drive/v2/volumes/{volumeID}/links/{linkID}/office/token", true, s.officeToken)
	// The connection is authenticated by the token alone, like the Docs relay.
	s.routes = append(s.routes, "GET "+officeWSPath)
	s.mux.HandleFunc("GET "+officeWSPath, s.officeConnect)
}

// officeToken issues a token for one connection to a file's room. Anyone who
// can read the file may join; only those who can change it may send edits.
func (s *Server) officeToken(c *ctx) (J, error) {
	volumeID := c.r.PathValue("volumeID")
	a, err := c.accessTo(volumeID)
	if err != nil {
		return nil, err
	}
	l, err := a.link(s.st.DB, c.r.PathValue("linkID"), permRead)
	if err != nil {
		return nil, err
	}
	if l.Type != 2 || l.State == stateDraft {
		return nil, errNotFound
	}
	perms, err := a.perms(s.st.DB, l.ID)
	if err != nil {
		return nil, err
	}
	if l.State != stateActive {
		perms &= permRead // as in Docs, a trashed file opens read-only
	}
	write := perms&permWrite == permWrite
	name, err := s.officeName(c.userID)
	if err != nil {
		return nil, err
	}
	token := officerelay.SignToken(s.officeSecret, officerelay.Claims{VolumeID: volumeID, LinkID: l.ID,
		UserID: c.userID, Write: write, Name: name})
	return J{"Token": token, "Write": write, "Path": officeWSPath}, nil
}

// officeName is how the other editors see a user: the display name, else the
// first address, else the user name.
func (s *Server) officeName(userID string) (string, error) {
	var name, display string
	if err := s.st.DB.QueryRow(`SELECT name, display_name FROM users WHERE id=?`, userID).Scan(&name, &display); err != nil {
		return "", err
	}
	if display != "" {
		return display, nil
	}
	email, err := s.primaryEmail(userID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if email != "" {
		return email, nil
	}
	return name, nil
}

func (s *Server) officeConnect(w http.ResponseWriter, r *http.Request) {
	claims, err := officerelay.VerifyToken(s.officeSecret, r.URL.Query().Get("token"))
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, J{"Code": 401, "Error": "Invalid token"})
		return
	}
	if s.OnSuccess != nil {
		s.OnSuccess("GET " + officeWSPath)
	}
	s.office.Serve(w, r, officerelay.Key{VolumeID: claims.VolumeID, LinkID: claims.LinkID}, claims.UserID, claims.Name, claims.Write)
}
