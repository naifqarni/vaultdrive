package server

import (
	"context"
	"crypto/rand"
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
		if err := store.CancelFork(c.Context(), c.db(), c.r.PathValue("selector"), c.userID); err != nil {
			return nil, notFound(err)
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
	// Expired forks can't be pulled anyway; a failed clean-up only waits
	// for the next one.
	if err := store.PruneForks(context.TODO(), s.st.DB, store.Now()); err != nil {
		s.log.Warn("pruning session forks", "err", err)
	}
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
	grant := store.ForkGrant{UserID: c.userID, ParentUID: c.uid, Payload: req.Payload, Independent: boolInt(req.Independent == 1),
		ByAdmin: byAdmin, AdminUserID: adminUserID, ChildKind: signInKindOf(req.ChildClientID)}
	if req.UserCode != "" {
		// Device flow: fill the fork the child started.
		if err := s.checkCodeGuesses(c); err != nil {
			return nil, err
		}
		// The selector comes back from the same statement that approves
		// the code, so it is the approved fork's.
		sel, err := store.ApproveDeviceFork(c.Context(), c.db(), grant, normalizeUserCode(req.UserCode), store.Now())
		if errors.Is(err, store.ErrNotFound) {
			s.failed(codeGuessKey(c), maxCodeGuesses)
			return nil, errf(http.StatusUnprocessableEntity, codeNotExists, "This code is invalid or has expired")
		}
		if err != nil {
			return nil, err
		}
		return J{"Selector": sel}, nil
	}
	sel := newToken()
	if err := store.AddFork(c.Context(), c.db(), sel, grant, time.Now().Add(forkTTL).Unix()); err != nil {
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
		err := store.AddDeviceFork(c.Context(), c.db(), sel, code, time.Now().Add(forkTTL).Unix())
		if err == nil {
			return J{"Selector": sel, "UserCode": code}, nil
		}
		// Only a code already in use is worth another try.
		if !store.IsUniqueViolation(err) {
			return nil, err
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
	_, err := store.PendingDeviceFork(c.Context(), c.db(), normalizeUserCode(c.r.PathValue("code")), store.Now())
	if errors.Is(err, store.ErrNotFound) {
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
	f, err := store.GetFork(c.Context(), c.db(), sel)
	if errors.Is(err, store.ErrNotFound) || (err == nil && f.Expires < store.Now()) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	userID, parentUID, payload := f.UserID, f.ParentUID, f.Payload
	independent, byAdmin, adminUserID, childKind := f.Independent, f.ByAdmin, f.AdminUserID, f.ChildKind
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
	if err := store.TakeFork(c.Context(), c.db(), sel); err != nil {
		return nil, notFound(err) // not found: pulled concurrently
	}
	if parentUID.Valid {
		// A fork is only as good as the session that pushed it: once that
		// one is signed out, revoked or ended by a password change, the
		// fork must not start a new session.
		live, err := store.SessionOfUser(c.Context(), c.db(), parentUID.String, userID.String)
		if err != nil {
			return nil, err
		}
		if !live {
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
		if err := store.InheritSessionCreated(c.Context(), c.db(), uid, parentUID.String); err != nil {
			return nil, err
		}
	}
	if byAdmin != 0 {
		if err := store.MarkForkByAdmin(c.Context(), c.db(), uid, adminUserID); err != nil {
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
		if err := store.SetSessionParent(c.Context(), c.db(), uid, parentUID.String); err != nil {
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
	byAdmin, adminUserID, err := store.SessionAdmin(c.Context(), s.st.DB, c.uid)
	if errors.Is(err, store.ErrNotFound) {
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
