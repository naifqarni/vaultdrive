package server

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"math/big"
	"net/http"
	"time"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Session forks hand a signed-in session to another app or device.
//
// Two flows exist. In the web flow a signed-in app pushes a fork (with a
// client-encrypted payload) and passes the selector to the child app, which
// pulls it. In the device flow (CLI, TV) the child first asks for a selector
// and a short user code, the user types the code into a signed-in app, which
// pushes into that selector, and the child polls until the pull succeeds.

const (
	forkTTL      = 10 * time.Minute
	userCodeSize = 8
	// Shown to a child that polls a device-flow fork nobody has approved yet.
	codeForkPending = 9300
)

// No 0/O or 1/I, so the code is easy to read out and type.
const userCodeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

func (s *Server) accountForkRoutes() {
	s.handle("POST /auth/v4/sessions/forks", true, s.pushFork)
	s.handle("GET /auth/v4/sessions/forks", false, s.startDeviceFork)
	s.handle("GET /auth/v4/sessions/forks/code/{code}", true, s.forkCodeLocation)
	s.handle("GET /auth/v4/sessions/forks/{selector}", false, s.pullFork)
	s.handle("DELETE /auth/v4/sessions/forks/{selector}", true, func(c *ctx) (J, error) {
		// Cancels a fork this user pushed, or a device-flow fork nobody approved.
		res, err := c.db().Exec(`DELETE FROM session_forks WHERE selector=? AND (user_id=? OR user_id IS NULL)`,
			c.r.PathValue("selector"), c.userID)
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil, errNotFound
		}
		return J{}, nil
	})
}

func newUserCode() string {
	b := make([]byte, userCodeSize)
	for i := range b {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(userCodeAlphabet))))
		if err != nil {
			panic(err)
		}
		b[i] = userCodeAlphabet[n.Int64()]
	}
	return string(b)
}

func (s *Server) pruneForks() {
	s.st.DB.Exec(`DELETE FROM session_forks WHERE expires<?`, store.Now())
}

func (s *Server) pushFork(c *ctx) (J, error) {
	var req struct {
		Payload       string
		ChildClientID string
		Independent   int
		UserCode      string
		Selector      string
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if len(req.Payload) > 64<<10 {
		return nil, errBadInput
	}
	// The organization's session limits (org_session_limits.go).
	if err := s.checkForkLimit(c, req.Independent == 1, req.ChildClientID); err != nil {
		return nil, err
	}
	s.pruneForks()
	// A fork of a session an admin opened as a member stays the admin's.
	byAdmin, adminUserID, err := s.sessionByAdmin(c)
	if err != nil {
		return nil, err
	}
	if req.UserCode != "" {
		// Device flow: fill the fork the child started.
		if err := s.checkCodeGuesses(c); err != nil {
			return nil, err
		}
		res, err := c.db().Exec(`UPDATE session_forks SET user_id=?, parent_uid=?, payload=?, independent=?, by_admin=?, admin_user_id=?, child_kind=?
			WHERE user_code=? AND user_id IS NULL AND expires>=?`,
			c.userID, c.uid, req.Payload, boolInt(req.Independent == 1), byAdmin, adminUserID, signInKindOf(req.ChildClientID), normalizeUserCode(req.UserCode), store.Now())
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			s.failed(codeGuessKey(c), maxCodeGuesses)
			return nil, errf(http.StatusUnprocessableEntity, codeNotExists, "This code is invalid or has expired")
		}
		var sel string
		if err := c.db().QueryRow(`SELECT selector FROM session_forks WHERE user_code=?`, normalizeUserCode(req.UserCode)).Scan(&sel); err != nil {
			return nil, err
		}
		return J{"Selector": sel}, nil
	}
	sel := newToken()
	if _, err := c.db().Exec(`INSERT INTO session_forks(selector,user_id,parent_uid,payload,independent,by_admin,admin_user_id,child_kind,expires) VALUES(?,?,?,?,?,?,?,?,?)`,
		sel, c.userID, c.uid, req.Payload, boolInt(req.Independent == 1), byAdmin, adminUserID, signInKindOf(req.ChildClientID), time.Now().Add(forkTTL).Unix()); err != nil {
		return nil, err
	}
	return J{"Selector": sel}, nil
}

func normalizeUserCode(code string) string {
	out := make([]byte, 0, len(code))
	for i := 0; i < len(code); i++ {
		ch := code[i]
		if ch >= 'a' && ch <= 'z' {
			ch -= 'a' - 'A'
		}
		if ch != '-' && ch != ' ' {
			out = append(out, ch)
		}
	}
	return string(out)
}

func (s *Server) startDeviceFork(c *ctx) (J, error) {
	s.pruneForks()
	for range 5 {
		sel, code := newToken(), newUserCode()
		_, err := c.db().Exec(`INSERT INTO session_forks(selector,user_code,expires) VALUES(?,?,?)`,
			sel, code, time.Now().Add(forkTTL).Unix())
		if err == nil {
			return J{"Selector": sel, "UserCode": code}, nil
		}
	}
	return nil, errors.New("could not allocate a fork user code")
}

// maxCodeGuesses is how many unknown device codes one account may try per
// login-limit window. A code has 40 bits, so this keeps a hit out of reach.
const maxCodeGuesses = 10

func codeGuessKey(c *ctx) string { return "forkcode:" + c.userID }

func (s *Server) checkCodeGuesses(c *ctx) error {
	if s.blocked(codeGuessKey(c), maxCodeGuesses) {
		return errf(http.StatusUnprocessableEntity, codeTooManyAttempts, "Too many wrong codes. Please try again later")
	}
	return nil
}

func (s *Server) forkCodeLocation(c *ctx) (J, error) {
	if err := s.checkCodeGuesses(c); err != nil {
		return nil, err
	}
	var sel string
	err := c.db().QueryRow(`SELECT selector FROM session_forks WHERE user_code=? AND user_id IS NULL AND expires>=?`,
		normalizeUserCode(c.r.PathValue("code")), store.Now()).Scan(&sel)
	if errors.Is(err, sql.ErrNoRows) {
		s.failed(codeGuessKey(c), maxCodeGuesses)
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	// The server keeps no record of where the device is.
	return J{"IP": nil, "CountryCode": nil}, nil
}

// pullFork consumes a fork once and starts the child session.
func (s *Server) pullFork(c *ctx) (J, error) {
	sel := c.r.PathValue("selector")
	var userID, parentUID, payload sql.NullString
	var independent, byAdmin int
	var adminUserID, childKind string
	var expires int64
	err := c.db().QueryRow(`SELECT user_id, parent_uid, payload, independent, by_admin, admin_user_id, child_kind, expires FROM session_forks WHERE selector=?`, sel).
		Scan(&userID, &parentUID, &payload, &independent, &byAdmin, &adminUserID, &childKind, &expires)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && expires < store.Now()) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	if !userID.Valid {
		return nil, errf(http.StatusUnprocessableEntity, codeForkPending, "The fork has not been approved yet")
	}
	// A fork starts a session only where the account may use one
	// (mayUseHost, org_home.go): not another organization's address, and
	// not the main address for an organization whose own address works.
	if ok, err := s.mayUseHost(c.r, userID.String); err != nil {
		return nil, err
	} else if !ok {
		return nil, errNotFound
	}
	res, err := c.db().Exec(`DELETE FROM session_forks WHERE selector=?`, sel)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, errNotFound // pulled concurrently
	}
	if parentUID.Valid {
		// A fork is only as good as the session that pushed it: once that
		// one is signed out, revoked or ended by a password change, the
		// fork must not start a new session.
		var n int
		if err := c.db().QueryRow(`SELECT COUNT(*) FROM sessions WHERE uid=? AND user_id=?`, parentUID.String, userID.String).Scan(&n); err != nil {
			return nil, err
		}
		if n == 0 {
			return nil, errNotFound
		}
	}
	// The organization's session limits, by the app that pulls
	// (org_session_limits.go).
	defer s.lockSignIns(userID.String)()
	join, kind, err := s.forkPullLimit(c, userID.String, parentUID.String, childKind, independent != 0, byAdmin != 0)
	if err != nil {
		return nil, err
	}
	uid, access, refresh, err := s.newSession(userID.String)
	if err != nil {
		return nil, err
	}
	if parentUID.Valid {
		// A fork keeps the sign-in time of its parent, so that forking
		// cannot stretch a session past its absolute lifetime.
		if _, err := c.db().Exec(`UPDATE sessions SET created=COALESCE((SELECT created FROM sessions WHERE uid=?1), created) WHERE uid=?2`,
			parentUID.String, uid); err != nil {
			return nil, err
		}
	}
	if byAdmin != 0 {
		if _, err := c.db().Exec(`UPDATE session_info SET by_admin=1, admin_user_id=? WHERE uid=?`, adminUserID, uid); err != nil {
			return nil, err
		}
	}
	if parentUID.Valid {
		// And what is left of its post-quantum upgrade window (keys_pqc.go).
		if err := s.inheritPQUpgrade(parentUID.String, uid); err != nil {
			return nil, err
		}
	}
	if independent == 0 && parentUID.Valid {
		if _, err := c.db().Exec(`UPDATE session_info SET parent_uid=? WHERE uid=?`, parentUID.String, uid); err != nil {
			return nil, err
		}
	}
	// Which sign-in it counts as (org_session_limits.go).
	if err := s.markFork(c, uid, join, kind); err != nil {
		return nil, err
	}

	localID, err := s.assignLocalID(c, uid, userID.String)
	if err != nil {
		return nil, err
	}
	out := sessionJSON(uid, access, refresh)
	out["UserID"] = userID.String
	out["LocalID"] = localID
	out["Payload"] = payload.String
	return out, nil
}

// sessionByAdmin reports whether the request's session is one an
// organization admin opened as a member, or a fork of one, and which
// administrator opened it.
func (s *Server) sessionByAdmin(c *ctx) (int, string, error) {
	if c.uid == "" {
		return 0, "", nil
	}
	var byAdmin int
	var adminUserID string
	err := s.st.DB.QueryRowContext(c.Context(), `SELECT by_admin, admin_user_id FROM session_info WHERE uid=?`, c.uid).Scan(&byAdmin, &adminUserID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", nil
	}
	if err != nil {
		return 0, "", err
	}
	if byAdmin != 0 {
		return 1, adminUserID, nil
	}
	return 0, "", nil
}
