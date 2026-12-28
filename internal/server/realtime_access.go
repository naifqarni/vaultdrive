package server

import (
	"context"
	"database/sql"
	"errors"

	"github.com/naifqarni/vaultdrive/internal/rts"
	"github.com/naifqarni/vaultdrive/internal/store"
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
	// With the person's own scope, as their requests have: someone who
	// left the organization that owns the file is refused by row-level
	// security too, not only by the membership checks.
	q, err := s.actingQ(context.Background(), userID, urlID)
	var api *apiError
	if errors.As(err, &api) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	var a *access
	if urlID != "" {
		a, err = s.publicAccessIn(q, urlID, volumeID)
	} else {
		a, err = s.volumeAccessIn(q, userID, volumeID)
	}
	if errors.As(err, &api) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	_, state, err := store.LinkParent(context.Background(), q, volumeID, linkID)
	if errors.Is(err, store.ErrNotFound) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	perms, err = a.perms(q, linkID)
	if err != nil {
		return 0, false, err
	}
	if state != stateActive {
		perms &= permRead // a trashed file opens read-only
	}
	return perms, perms != 0, nil
}

// docsCheck reads again what a Docs real-time token was issued for: that
// its session still exists and is the token's (docsSessionAlive) and what the
// holder may do with the document now. The relay asks when a connection
// opens, every RecheckInterval while it stays open, and before taking
// updates or events (rts.Hub.Check). A database error is returned as an
// error, so a busy database does not cut editors off for good.
func (s *Server) docsCheck(cl *rts.Claims) (int, error) {
	alive, err := s.docsSessionAlive(cl)
	if err != nil {
		return 0, err
	}
	if !alive {
		return 0, rts.ErrRevoked
	}
	perms, ok, err := s.fileAccessNow(cl.UserID, cl.ShareURLID, cl.VolumeID, cl.LinkID)
	if err != nil {
		return 0, err
	}
	if !ok || perms&permRead != permRead {
		return 0, rts.ErrRevoked
	}
	return perms, nil
}

// docsSessionAlive reports whether the session a token was issued to still
// exists and is the one the token names: the user's own session (not signed
// out, the user not suspended or deleted), or a public-link session for the
// token's link that has not expired.
func (s *Server) docsSessionAlive(cl *rts.Claims) (bool, error) {
	if cl.SessionUID == "" {
		return false, nil
	}
	q := s.st.SystemQ("live editing: re-check session")
	if cl.ShareURLID == "" {
		var n int
		err := q.QueryRow(`SELECT COUNT(*) FROM sessions WHERE uid=? AND user_id=?`, cl.SessionUID, cl.UserID).Scan(&n)
		return n > 0, err
	}
	var urlID string
	var expires int64
	err := q.QueryRow(`SELECT share_url_id, expires FROM public_sessions WHERE uid=?`, cl.SessionUID).Scan(&urlID, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return urlID == cl.ShareURLID && expires >= store.Now(), nil
}
