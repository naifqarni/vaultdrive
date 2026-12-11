package server

import (
	"database/sql"
	"errors"

	"github.com/naifqarni/vaultdrive/internal/officerelay"
	"github.com/naifqarni/vaultdrive/internal/rts"
)

// Access of open realtime connections (Docs relay, office editor relay).
//
// A connection opens with a token issued after the access checks, and then
// outlives the token. Without another look, someone taken off a share, or
// out of the organization that owns the file, would keep receiving every
// edit, and keep sending edits with a token that had write access. The hubs
// ask these functions before a connection joins and periodically after
// (Config.RealtimeRecheck), and close a connection they refuse.

// fileAccessNow is the access a user, or a public-link session, has to a
// file now. ok is false when it is gone; a database error keeps the
// connection (err), since refusing would drop every editor on a hiccup.
func (s *Server) fileAccessNow(userID, urlID, volumeID, linkID string) (perms int, ok bool, err error) {
	var a *access
	if urlID != "" {
		a, err = s.publicAccessIn(s.st.SystemQ("live editing: re-check access"), urlID, volumeID)
	} else {
		a, err = s.volumeAccessIn(s.st.SystemQ("live editing: re-check access"), userID, volumeID)
	}
	var api *apiError
	if errors.As(err, &api) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	var state int
	if err := s.st.SystemQ("live editing: re-check access").QueryRow(`SELECT state FROM links WHERE volume_id=? AND id=?`, volumeID, linkID).Scan(&state); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, false, nil
		}
		return 0, false, err
	}
	perms, err = a.perms(s.st.SystemQ("live editing: re-check access"), linkID)
	if err != nil {
		return 0, false, err
	}
	if state != stateActive {
		perms &= permRead // a trashed file opens read-only
	}
	return perms, perms != 0, nil
}

// docTokenAllowed keeps a Docs connection while its token's permissions
// still hold.
func (s *Server) docTokenAllowed(cl *rts.Claims) bool {
	perms, ok, err := s.fileAccessNow(cl.UserID, cl.ShareURLID, cl.VolumeID, cl.LinkID)
	if err != nil {
		s.log.Warn("realtime access check", "err", err)
		return true
	}
	return ok && perms&cl.Permissions == cl.Permissions
}

// officeAllowed keeps an office editor connection while its user may still
// read the file, and change it if the connection may.
func (s *Server) officeAllowed(key officerelay.Key, userID string, write bool) bool {
	perms, ok, err := s.fileAccessNow(userID, "", key.VolumeID, key.LinkID)
	if err != nil {
		s.log.Warn("realtime access check", "err", err)
		return true
	}
	want := permRead
	if write {
		want |= permWrite
	}
	return ok && perms&want == want
}
