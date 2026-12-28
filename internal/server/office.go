package server

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"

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
// saved revision in the database (office_rooms.go), so that the editors of
// one file can be connected to different servers.

const officeWSPath = "/drive/v2/office/ws"

func (s *Server) officeRoutes() {
	if s.officeSecret == nil {
		secret, err := s.st.Secret("office-relay-token-key")
		if err != nil {
			panic(err)
		}
		s.officeSecret = secret
	}
	s.officeRooms = newOfficeRooms(s)
	s.office = officerelay.NewHub(s.officeRooms)
	if s.cfg.RealtimeRecheck > 0 {
		s.office.RecheckInterval = s.cfg.RealtimeRecheck
	}

	s.handle("POST /drive/v2/volumes/{volumeID}/links/{linkID}/office/token", true, s.officeToken)
	s.officeFileRoutes() // the Docs page's list, see office_files.go
	// The connection is authenticated by the token alone, like the Docs relay.
	s.routes = append(s.routes, "GET "+officeWSPath)
	s.mux.HandleFunc("GET "+officeWSPath, s.officeConnect)
}

// officeToken issues a token for one connection to a file's room. Anyone who
// can read the file may join; only those who can change it may send edits.
func (s *Server) officeToken(c *ctx) (J, error) {
	volumeID := c.r.PathValue("volumeID")
	l, write, err := s.officeRights(c.userID, volumeID, c.r.PathValue("linkID"))
	if err != nil {
		return nil, err
	}
	name, err := s.officeName(c.userID)
	if err != nil {
		return nil, err
	}
	token := officerelay.SignToken(s.officeSecret, officerelay.Claims{VolumeID: volumeID, LinkID: l.ID,
		UserID: c.userID, SessionUID: c.uid, Write: write, Name: name})
	return J{"Token": token, "Write": write, "Path": officeWSPath}, nil
}

// officeRights is what a user may do with a file in the office editor right
// now: open it (else an error), and change it.
func (s *Server) officeRights(userID, volumeID, linkID string) (*link, bool, error) {
	// The relay asks outside any request; the user's own access decides,
	// with their own scope (actingQ).
	q, err := s.actingQ(context.Background(), userID, "")
	if err != nil {
		return nil, false, err
	}
	a, err := s.volumeAccessIn(q, userID, volumeID)
	if err != nil {
		return nil, false, err
	}
	l, err := a.link(q, linkID, permRead)
	if err != nil {
		return nil, false, err
	}
	if l.Type != 2 || l.State == stateDraft {
		return nil, false, errNotFound
	}
	perms, err := a.perms(q, l.ID)
	if err != nil {
		return nil, false, err
	}
	if l.State != stateActive {
		perms &= permRead // as in Docs, a trashed file opens read-only
	}
	return l, perms&permWrite == permWrite, nil
}

// officeCheck reads again what a connection's token was issued for: that the
// session it was issued to still exists (not signed out, the user not
// disabled or deleted) and what the user may do with the file now. The relay
// asks when the connection opens and regularly while it stays open
// (officerelay.Session), so a token or a connection does not outlive the
// rights behind it.
func (s *Server) officeCheck(claims *officerelay.Claims) (bool, error) {
	var n int
	if err := s.st.DB.QueryRow(`SELECT COUNT(*) FROM sessions WHERE uid=? AND user_id=?`, claims.SessionUID, claims.UserID).Scan(&n); err != nil {
		return false, err
	}
	if n == 0 {
		return false, officerelay.ErrRevoked
	}
	_, write, err := s.officeRights(claims.UserID, claims.VolumeID, claims.LinkID)
	var refused *apiError
	if errors.As(err, &refused) {
		return false, officerelay.ErrRevoked
	}
	return write, err
}

// officeRevision reports whether rev, a revision UID as the web app's Drive
// SDK writes it ("volume~link~revision"), names a stored revision of the
// file. Editors download the revision a checkpoint names, so a checkpoint
// must not name another file's.
func (s *Server) officeRevision(volumeID, linkID, rev string) bool {
	id, ok := strings.CutPrefix(rev, volumeID+"~"+linkID+"~")
	if !ok {
		return false
	}
	var n int
	err := s.st.SystemQ("office editor: checkpoint revision").QueryRow(`SELECT COUNT(*) FROM revisions WHERE id=? AND volume_id=? AND link_id=? AND state<>0`, id, volumeID, linkID).Scan(&n)
	return err == nil && n == 1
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
	// The token says what its user could do when it was issued; what counts
	// is what they can do now.
	write, err := s.officeCheck(claims)
	if errors.Is(err, officerelay.ErrRevoked) {
		writeJSON(w, http.StatusUnauthorized, J{"Code": 401, "Error": "Invalid token"})
		return
	}
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	// The rooms' events reach this server's connections through its
	// listener (RunOfficeSync); without it an editor would hear nothing.
	if !s.officeRooms.listening.Load() {
		writeJSON(w, http.StatusServiceUnavailable, J{"Code": 503, "Error": "Office editing is starting, try again"})
		return
	}
	if s.OnSuccess != nil {
		s.OnSuccess("GET " + officeWSPath)
	}
	s.office.Serve(w, r, officerelay.Session{
		Key:    officerelay.Key{VolumeID: claims.VolumeID, LinkID: claims.LinkID},
		UserID: claims.UserID, Name: claims.Name, Write: write,
		Check:    func() (bool, error) { return s.officeCheck(claims) },
		ValidRev: func(rev string) bool { return s.officeRevision(claims.VolumeID, claims.LinkID, rev) },
	})
}
