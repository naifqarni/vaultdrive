package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Sessions beyond the plain SRP login: sessions without a user (for sign-up),
// web cookie sessions, the per-browser session list and session management.

const (
	authCookie        = "AUTH-"
	refreshCookie     = "REFRESH-"
	persistentMaxAge  = 180 * 24 * time.Hour
	passwordScopeTTL  = 10 * time.Minute
	maxBrowserSession = 64
)

func (s *Server) accountSessionRoutes() {
	s.handle("POST /auth/v4/sessions", false, s.guestSession)
	s.handle("GET /auth/v4/sessions", true, s.listSessions)
	s.handle("DELETE /auth/v4/sessions", true, s.revokeOtherSessions)
	s.handle("DELETE /auth/v4/sessions/{uid}", true, s.revokeSession)
	s.handle("POST /auth/v4/cookies", false, s.setCookies)
	// The older path of the same call, still used by the Docs web client.
	s.handle("POST /core/v4/auth/cookies", false, s.setCookies)
	s.handle("GET /auth/v4/sessions/local", false, s.localSessions)
	s.handle("GET /auth/v4/sessions/local/key", true, s.getLocalKey)
	s.handle("PUT /auth/v4/sessions/local/key", true, s.setLocalKey)
	s.handle("POST /auth/v4/sessions/payload", false, func(c *ctx) (J, error) { return J{}, nil })
}

// bodyOpt is body for requests whose body may be empty.
func (c *ctx) bodyOpt(v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(c.w, c.r.Body, 8<<20))
	if err := dec.Decode(v); err != nil && !errors.Is(err, io.EOF) {
		return errBadInput
	}
	return checkLengths(v)
}

// newSession stores a new session for a user and returns its tokens.
func (s *Server) newSession(userID string) (uid, access, refresh string, err error) {
	return s.newSessionWithUID(newToken(), userID)
}

// newSessionWithUID is newSession with a given UID. Signing in over a guest
// session keeps the guest session's UID (see authLogin).
func (s *Server) newSessionWithUID(id, userID string) (uid, access, refresh string, err error) {
	uid = id
	access, refresh = newToken(), newToken()
	err = s.st.Tx(func(tx *sql.Tx) error {
		// A suspended account, or a disabled member, gets no session,
		// however it signs in (password, single sign-on, invitation link,
		// fork, recovery or an admin's sign-in as a member).
		if err := signInRefusal(tx, userID); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM guest_sessions WHERE uid=?`, uid); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO sessions(uid,user_id,access_hash,refresh_hash,access_expires,created) VALUES(?,?,?,?,?,?)`,
			uid, userID, hashToken(access), hashToken(refresh), time.Now().Add(accessTokenTTL).Unix(), store.Now()); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO session_info(uid) VALUES(?)`, uid)
		return err
	})
	return
}

// browserSessions returns the sessions whose AUTH cookies this request
// carries and that are still valid, keyed by UID.
func (s *Server) browserSessions(r *http.Request) map[string]string {
	out := map[string]string{}
	for _, ck := range r.Cookies() {
		uid, ok := strings.CutPrefix(ck.Name, authCookie)
		if !ok || len(out) >= maxBrowserSession {
			continue
		}
		var userID string
		var t sessionTokens
		if err := s.st.DB.QueryRow(`SELECT user_id, access_hash, access_expires, prev_access_hash, rotated_at FROM sessions WHERE uid=?`, uid).
			Scan(&userID, &t.accessHash, &t.accessExpires, &t.prevAccessHash, &t.rotatedAt); err != nil {
			continue
		}
		if ok, _ := t.checkAccess(ck.Value, store.Now()); ok {
			out[uid] = userID
		}
	}
	return out
}

// assignLocalID gives a new session the lowest local ID that no other
// session of this browser uses. Web clients use it in their URLs (/u/0/).
func (s *Server) assignLocalID(c *ctx, uid, userID string) (int, error) {
	used := map[int]bool{}
	for other := range s.browserSessions(c.r) {
		var id int
		if c.db().QueryRowContext(c.Context(), `SELECT local_id FROM session_info WHERE uid=?`, other).Scan(&id) == nil {
			used[id] = true
		}
	}
	id := 0
	for used[id] {
		id++
	}
	_, err := c.db().ExecContext(c.Context(), `UPDATE session_info SET local_id=? WHERE uid=?`, id, uid)
	return id, err
}

// endSession removes a session and its cookies. With cascade, which is for
// a user who signs out or revokes the session, the sessions forked from it
// (the other apps opened from it) end too; a session that ends by itself,
// by expiring or idling, ends alone, except for the sessions an
// administrator opened from it as a member (by_admin, authAsMember) and
// their forks: those are the administrator's, and end with the session
// they were opened from.
// endSessionTimeout bounds ending a session.
const endSessionTimeout = 30 * time.Second

func (s *Server) endSession(c *ctx, uid string, cascade bool) error {
	// Ending a session is never cut off by the client leaving: a sign-out,
	// a revocation or a reused refresh token must take effect.
	ctx := context.Background()
	if c != nil {
		ctx = context.WithoutCancel(c.Context())
	}
	// Bounded all the same, so a lock wait cannot hold the request forever.
	ctx, cancel := context.WithTimeout(ctx, endSessionTimeout)
	defer cancel()
	err := s.st.TxContext(ctx, func(tx *sql.Tx) error {
		children := []string{uid}
		for i := 0; i < len(children); i++ {
			q := `SELECT uid FROM session_info WHERE parent_uid=?`
			if !cascade && i == 0 {
				q += ` AND by_admin=1` // forks of those are by_admin too
			}
			rows, err := tx.QueryContext(ctx, q, children[i])
			if err != nil {
				return err
			}
			for rows.Next() {
				var u string
				if err := rows.Scan(&u); err != nil {
					rows.Close()
					return err
				}
				children = append(children, u)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
		}
		if !cascade {
			// Forks outlive a parent that ended by itself.
			if _, err := tx.ExecContext(ctx, `UPDATE session_info SET parent_uid=NULL WHERE parent_uid=?`, uid); err != nil {
				return err
			}
		}
		for _, u := range children {
			if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE uid=?`, u); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM session_info WHERE uid=?`, u); err != nil {
				return err
			}
			for _, t := range []string{"session_limits", "session_scope_2fa"} {
				if _, err := tx.ExecContext(ctx, `DELETE FROM `+t+` WHERE uid=?`, u); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if c != nil && c.uid == uid {
		s.clearSessionCookies(c, uid)
	}
	return nil
}

func (s *Server) guestSession(c *ctx) (J, error) {
	var req struct{ ClientSecret string }
	if err := c.bodyOpt(&req); err != nil {
		return nil, err
	}
	uid, access, refresh := newToken(), newToken(), newToken()
	if _, err := c.db().ExecContext(c.Context(), `INSERT INTO guest_sessions(uid,access_hash,refresh_hash,access_expires,created) VALUES(?,?,?,?,?)`,
		uid, hashToken(access), hashToken(refresh), time.Now().Add(accessTokenTTL).Unix(), store.Now()); err != nil {
		return nil, err
	}
	res := sessionJSON(uid, access, refresh)
	res["Scope"], res["Scopes"] = "", []string{}
	res["LocalID"] = 0
	return res, nil
}

// listSessions lists the user's sessions oldest first, as Proton's API does:
// the web client reverses the list to show the newest first.
func (s *Server) listSessions(c *ctx) (J, error) {
	rows, err := s.st.DB.QueryContext(c.Context(), `SELECT s.uid, s.created, COALESCE(i.parent_uid,''), COALESCE(i.app_version,'') FROM sessions s
		LEFT JOIN session_info i ON i.uid=s.uid WHERE s.user_id=? ORDER BY s.created, s.uid`, c.userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []J{}
	for rows.Next() {
		var uid, parent, appVersion string
		var created int64
		if err := rows.Scan(&uid, &created, &parent, &appVersion); err != nil {
			return nil, err
		}
		revocable := 1
		if uid == c.uid {
			revocable = 0
		}
		clientID, clientName := clientName(s.brand(), appVersion)
		out = append(out, J{
			"UID": uid, "CreateTime": created, "ClientID": clientID, "LocalizedClientName": clientName,
			"MemberID": nil, "Revocable": revocable, "Current": uid == c.uid, "ParentUID": nilIfEmpty(parent),
			"PgpV6Capable": pgpV6Capable(appVersion),
		})
	}
	return J{"Sessions": out}, rows.Err()
}

func nilIfEmpty(v string) any {
	if v == "" {
		return nil
	}
	return v
}

func (s *Server) revokeOtherSessions(c *ctx) (J, error) {
	return J{}, s.endOtherSessions(c)
}

// endOtherSessions ends every session of the user except the current one.
func (s *Server) endOtherSessions(c *ctx) error {
	rows, err := c.db().QueryContext(c.Context(), `SELECT uid FROM sessions WHERE user_id=? AND uid<>?`, c.userID, c.uid)
	if err != nil {
		return err
	}
	var uids []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			rows.Close()
			return err
		}
		uids = append(uids, u)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	// The current session stays, even if it was forked from one of the others.
	if _, err := c.db().ExecContext(c.Context(), `UPDATE session_info SET parent_uid=NULL WHERE uid=?`, c.uid); err != nil {
		return err
	}
	for _, u := range uids {
		s.m.sessionsEnded.With("revoked").Inc()
		if err := s.endSession(nil, u, true); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) revokeSession(c *ctx) (J, error) {
	uid := c.r.PathValue("uid")
	var owner string
	err := c.db().QueryRowContext(c.Context(), `SELECT user_id FROM sessions WHERE uid=?`, uid).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) || owner != c.userID {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	s.m.sessionsEnded.With("revoked").Inc()
	return J{}, s.endSession(c, uid, true)
}

func (c *ctx) secure() bool {
	return c.r.TLS != nil || c.r.Header.Get("X-Forwarded-Proto") == "https" || strings.HasPrefix(c.s.cfg.PublicURL, "https:")
}

func (s *Server) setSessionCookies(c *ctx, uid, access, refresh string) error {
	var persistent int
	if err := c.db().QueryRowContext(c.Context(), `SELECT persistent FROM session_info WHERE uid=?`, uid).Scan(&persistent); ignoreNoRows(err) != nil {
		return err
	}
	maxAge := 0
	if persistent == 1 {
		maxAge = int(persistentMaxAge.Seconds())
	}
	for _, ck := range []*http.Cookie{
		{Name: authCookie + uid, Value: access, Path: "/api/"},
		{Name: refreshCookie + uid, Value: refresh, Path: "/api/auth/refresh"},
	} {
		ck.HttpOnly, ck.Secure, ck.SameSite, ck.MaxAge = true, c.secure(), http.SameSiteLaxMode, maxAge
		http.SetCookie(c.w, ck)
	}
	return nil
}

func (s *Server) clearSessionCookies(c *ctx, uid string) {
	for _, ck := range []*http.Cookie{
		{Name: authCookie + uid, Path: "/api/"},
		{Name: refreshCookie + uid, Path: "/api/auth/refresh"},
	} {
		ck.MaxAge, ck.HttpOnly, ck.Secure = -1, true, c.secure()
		http.SetCookie(c.w, ck)
	}
}

func refreshCookieToken(r *http.Request, uid string) string {
	if uid == "" {
		return ""
	}
	if ck, err := r.Cookie(refreshCookie + uid); err == nil {
		return ck.Value
	}
	return ""
}

// setCookies turns a token session into a cookie session: the tokens are
// rotated and handed back only as HttpOnly cookies. Web clients call it first
// with the guest session they sign in over (auth/v4/sessions), then with the
// signed-in session core/v4/auth returns.
func (s *Server) setCookies(c *ctx) (J, error) {
	var req struct {
		UID, RefreshToken, State string
		Persistent               int
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	table := "sessions"
	if err := s.authenticate(c); err != nil {
		if !s.authenticateGuest(c) {
			return nil, err
		}
		table = "guest_sessions"
	}
	if req.UID != c.uid {
		return nil, errBadInput
	}
	access, refresh, result, err := s.rotateSession(c.Context(), table, c.uid, req.RefreshToken)
	if err != nil {
		return nil, err
	}
	if result != refreshRotated && result != refreshReplayed {
		return nil, s.refreshFailed(c, table, c.uid, result)
	}
	if table == "sessions" {
		if _, err := c.db().ExecContext(c.Context(), `UPDATE session_info SET persistent=? WHERE uid=?`, boolInt(req.Persistent == 1), c.uid); err != nil {
			return nil, err
		}
	}
	if err := s.setSessionCookies(c, c.uid, access, refresh); err != nil {
		return nil, err
	}
	var localID int
	if err := c.db().QueryRowContext(c.Context(), `SELECT local_id FROM session_info WHERE uid=?`, c.uid).Scan(&localID); ignoreNoRows(err) != nil {
		return nil, err
	}
	return J{"UID": c.uid, "LocalID": localID, "RefreshCounter": 0, "State": req.State}, nil
}

// authenticateGuest accepts the access token of a guest session (one without
// a user), from the Authorization header or the AUTH cookie. Only setCookies
// and authLogin use it: a guest session reaches no account data.
func (s *Server) authenticateGuest(c *ctx) bool {
	uid := c.r.Header.Get("x-pm-uid")
	token, ok := strings.CutPrefix(c.r.Header.Get("Authorization"), "Bearer ")
	if !ok && uid != "" {
		if ck, err := c.r.Cookie(authCookie + uid); err == nil {
			token, ok = ck.Value, true
		}
	}
	if uid == "" || !ok || token == "" {
		return false
	}
	var t sessionTokens
	if err := c.db().QueryRowContext(c.Context(), `SELECT access_hash, access_expires, prev_access_hash, rotated_at, current_used FROM guest_sessions WHERE uid=?`, uid).
		Scan(&t.accessHash, &t.accessExpires, &t.prevAccessHash, &t.rotatedAt, &t.currentUsed); err != nil {
		return false
	}
	ok, current := t.checkAccess(token, store.Now())
	if !ok {
		return false
	}
	if current {
		s.markUsed(c.Context(), "guest_sessions", uid, t)
	}
	c.uid = uid
	return true
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// localSessions lists the signed-in accounts of this browser.
func (s *Server) localSessions(c *ctx) (J, error) {
	email := c.r.URL.Query().Get("Email")
	out := []J{}
	for uid, userID := range s.browserSessions(c.r) {
		// Not the accounts that may not sign in on this host (org_home.go).
		if ok, err := s.mayUseHost(c.r, userID); err != nil {
			return nil, err
		} else if !ok {
			continue
		}
		var name, display string
		var localID int
		if err := c.db().QueryRowContext(c.Context(), `SELECT u.name, u.display_name, COALESCE(i.local_id,0) FROM users u
			LEFT JOIN session_info i ON i.uid=? WHERE u.id=?`, uid, userID).Scan(&name, &display, &localID); err != nil {
			return nil, err
		}
		primary, _ := s.primaryEmail(userID)
		if email != "" && !strings.EqualFold(email, primary) && !strings.EqualFold(email, name) {
			continue
		}
		out = append(out, J{
			"UID": uid, "UserID": userID, "LocalID": localID, "Username": name,
			"DisplayName": display, "PrimaryEmail": primary, "AccessType": 0,
		})
	}
	return J{"Sessions": out}, nil
}

func (s *Server) getLocalKey(c *ctx) (J, error) {
	var key sql.NullString
	if err := c.db().QueryRowContext(c.Context(), `SELECT client_key FROM session_info WHERE uid=?`, c.uid).Scan(&key); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if !key.Valid {
		return nil, errNotFound
	}
	return J{"ClientKey": key.String}, nil
}

func (s *Server) setLocalKey(c *ctx) (J, error) {
	var req struct{ Key string }
	if err := c.body(&req); err != nil || req.Key == "" || len(req.Key) > 4096 {
		return nil, errBadInput
	}
	_, err := c.db().ExecContext(c.Context(), `INSERT INTO session_info(uid,client_key) VALUES(?,?)
		ON CONFLICT(uid) DO UPDATE SET client_key=excluded.client_key`, c.uid, req.Key)
	return J{}, err
}
