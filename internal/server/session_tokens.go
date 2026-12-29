package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"time"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Session tokens (docs/architecture.md, section 3).
//
// A session holds the hashes of its current access and refresh tokens and of
// the pair the last refresh replaced. Refreshing is idempotent: the new pair
// is an HMAC of the refresh token presented, so every caller that presents
// the same refresh token gets the same new pair. Two browser tabs, or Drive
// and Docs on one host sharing the REFRESH- cookie, that refresh at the same
// moment therefore both end up with tokens that work, and so does a client
// whose refresh response was lost and that retries with the old token.
//
// The previous refresh token may be replayed while the grace window is open
// or until the new pair is used for the first time (which shows the client
// received it). Presenting it later means someone else holds a copy, and the
// session is ended. The previous access token keeps working for the grace
// window, so requests already in flight when a refresh lands do not fail.

const (
	// refreshGrace is how long the previous token pair keeps working
	// after a refresh.
	refreshGrace = 2 * time.Minute
	// defaultSessionIdle is how long a session may go without refreshing
	// before it ends. A client in use refreshes at least once per access
	// token lifetime (24 hours).
	defaultSessionIdle = 90 * 24 * time.Hour
)

var errInvalidRefresh = errf(422, codeInvalidSession, "Invalid refresh token")

func (s *Server) sessionIdle() time.Duration {
	if s.cfg.SessionIdleTimeout > 0 {
		return s.cfg.SessionIdleTimeout
	}
	return defaultSessionIdle
}

// nextTokens derives the token pair that replaces the one whose refresh
// token is given.
func (s *Server) nextTokens(uid, refresh string) (access, newRefresh string) {
	derive := func(kind string) string {
		m := hmac.New(sha256.New, s.sessionKey)
		m.Write([]byte(kind))
		m.Write([]byte{0})
		m.Write([]byte(uid))
		m.Write([]byte{0})
		m.Write([]byte(refresh))
		return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
	}
	return derive("access"), derive("refresh")
}

func hashEq(a, b string) bool { return a != "" && hmac.Equal([]byte(a), []byte(b)) }

// sessionTokens is the token state of one row of sessions or guest_sessions.
type sessionTokens struct {
	accessHash, prevAccessHash string
	accessExpires, rotatedAt   int64
	currentUsed                bool
}

// fromStoreTokens is a session's token state as the store reads it.
func fromStoreTokens(t store.SessionTokens) sessionTokens {
	return sessionTokens{accessHash: t.AccessHash, prevAccessHash: t.PrevAccessHash,
		accessExpires: t.AccessExpires, rotatedAt: t.RotatedAt, currentUsed: t.CurrentUsed}
}

// checkAccess reports whether token is a valid access token of the session,
// and whether it is the current one (rather than the previous one in its
// grace window).
func (t sessionTokens) checkAccess(token string, now int64) (ok, current bool) {
	h := hashToken(token)
	if hashEq(t.accessHash, h) {
		return t.accessExpires >= now, true
	}
	if hashEq(t.prevAccessHash, h) && now <= t.rotatedAt+int64(refreshGrace/time.Second) {
		return true, false
	}
	return false, false
}

// markUsed records that the current token pair of a session reached the
// client. It writes only once per refresh.
func (s *Server) markUsed(ctx context.Context, table, uid string, t sessionTokens) {
	if t.currentUsed {
		return
	}
	if err := store.MarkSessionTokensUsed(ctx, s.st.DB, table, uid); err != nil {
		s.log.Warn("mark session used", "err", err)
	}
}

// refreshResult says how a refresh was answered, for the metrics.
type refreshResult string

const (
	refreshRotated  refreshResult = "ok"
	refreshReplayed refreshResult = "replayed" // previous token, answered with the same new pair
	refreshReused   refreshResult = "reuse"    // previous token after its window: the session is ended
	refreshInvalid  refreshResult = "invalid"
	refreshExpired  refreshResult = "expired"
	refreshIdle     refreshResult = "idle"
	refreshUnknown  refreshResult = "unknown_session"
	// The account may no longer hold a session: the session is ended.
	refreshSuspended refreshResult = "suspended"
	refreshDisabled  refreshResult = "disabled"
)

// rotateSession refreshes a session of the given table (sessions or
// guest_sessions) with the refresh token presented. On success it returns
// the new pair. Otherwise the result says why, and for refreshReused,
// refreshExpired and refreshIdle the caller ends the session.
func (s *Server) rotateSession(ctx context.Context, table, uid, presented string) (access, refresh string, res refreshResult, err error) {
	if presented == "" {
		return "", "", refreshInvalid, nil
	}
	now := s.now()
	nowUnix := now.Unix()
	presentedHash := hashToken(presented)
	access, refresh = s.nextTokens(uid, presented)
	err = s.st.TxContext(store.WithLocks(ctx, "session:"+uid), func(tx *sql.Tx) error {
		state, err := store.SessionRefreshState(ctx, tx, table, uid)
		if errors.Is(err, store.ErrNotFound) {
			res = refreshUnknown
			return nil
		}
		if err != nil {
			return err
		}
		curRefresh, created, rotatedAt, used := state.RefreshHash, state.Created, state.RotatedAt, state.Used
		isCurrent := hashEq(curRefresh, presentedHash)
		isPrev := hashEq(state.PrevRefreshHash, presentedHash)
		if !isCurrent && !isPrev {
			res = refreshInvalid
			return nil
		}
		// A suspended account or a disabled member keeps no session.
		if table == "sessions" {
			userID, err := store.SessionOwner(ctx, tx, uid)
			if errors.Is(err, store.ErrNotFound) {
				// Ended (signed out) since the first read.
				res = refreshUnknown
				return nil
			}
			if err != nil {
				return err
			}
			switch err := signInRefusal(tx, userID); {
			case err == nil:
			case errors.Is(err, errSuspended):
				res = refreshSuspended
				return nil
			case errors.Is(err, errMemberDisabled):
				res = refreshDisabled
				return nil
			default:
				return err
			}
		}
		// Lifetimes: refreshing cannot keep a session alive past its
		// absolute lifetime (security review, finding 7), nor revive one
		// that has not been used for the idle timeout. An organization can
		// shorten both (org_sessions.go).
		maxAge, idle, lastSeen, err := s.refreshLimits(ctx, tx, table, uid)
		if err != nil {
			return err
		}
		if time.Unix(created, 0).Add(maxAge).Before(now) {
			res = refreshExpired
			return nil
		}
		if time.Unix(max(created, rotatedAt, lastSeen), 0).Add(idle).Before(now) {
			res = refreshIdle
			return nil
		}
		if isCurrent {
			rotated, err := store.RotateSessionTokens(ctx, tx, table, uid, curRefresh, hashToken(access), hashToken(refresh),
				now.Add(accessTokenTTL).Unix(), nowUnix)
			if err != nil {
				return err
			}
			if rotated {
				res = refreshRotated
				return nil
			}
			// Rotated concurrently (possible under READ COMMITTED):
			// the token is now the previous one.
			again, err := store.SessionRefreshState(ctx, tx, table, uid)
			if errors.Is(err, store.ErrNotFound) {
				// Not rotated but ended, since the first read.
				res = refreshUnknown
				return nil
			}
			if err != nil {
				return err
			}
			curRefresh, rotatedAt, used = again.RefreshHash, again.RotatedAt, again.Used
		}
		// The previous token: a replay of the last refresh. Its new pair
		// is the current one exactly when no later refresh happened.
		if !hashEq(curRefresh, hashToken(refresh)) {
			res = refreshInvalid
			return nil
		}
		if nowUnix <= rotatedAt+int64(refreshGrace/time.Second) || !used {
			res = refreshReplayed
			return nil
		}
		res = refreshReused
		return nil
	})
	if err != nil || (res != refreshRotated && res != refreshReplayed) {
		return "", "", res, err
	}
	return access, refresh, res, nil
}

// refreshFailed ends the session when a refresh result calls for it, counts
// the result, and returns the error the client gets.
func (s *Server) refreshFailed(c *ctx, table, uid string, res refreshResult) error {
	ctx := c.Context()
	s.m.refreshes.With(string(res)).Inc()
	switch res {
	case refreshSuspended, refreshDisabled:
		// The forks made from the session end with it.
		s.m.sessionsEnded.With(string(res)).Inc()
		if err := s.endSession(c, uid, true); err != nil {
			return err
		}
		if res == refreshSuspended {
			return errSuspended
		}
		return errMemberDisabled
	case refreshExpired, refreshIdle, refreshReused:
		if table == "guest_sessions" {
			if err := store.DeleteGuestSession(ctx, c.db(), uid); err != nil {
				return err
			}
			break
		}
		reason := string(res)
		if res == refreshReused {
			// A copied refresh token: end the forks made from this
			// session too.
			s.log.Warn("refresh token reused after its grace window; ending the session", "request_id", requestID(c.r), "uid_hash", hashToken(uid)[:16])
		}
		s.m.sessionsEnded.With(reason).Inc()
		if err := s.endSession(c, uid, res == refreshReused); err != nil {
			return err
		}
	}
	return errInvalidRefresh
}
