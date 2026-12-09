package server

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"
)

// Web clients do not keep tokens in JavaScript. They work like this:
//
//  1. POST auth/v4/sessions creates an unauthenticated session, used only to
//     carry the sign-in requests (auth/v4/info, core/v4/auth).
//  2. POST auth/v4/cookies, with that session's bearer token, moves the tokens
//     into HttpOnly cookies: AUTH-<UID> holds the access token and
//     REFRESH-<UID> the refresh token.
//  3. Every later request carries only the x-pm-uid header and the cookies.
//  4. After core/v4/auth returns a signed-in session, the client calls
//     auth/v4/cookies again with the new tokens, and refreshes through
//     POST auth/refresh, which reads the REFRESH-<UID> cookie.
//
// Unauthenticated sessions carry no data, so they are kept in memory only. A
// client whose unauthenticated session is lost (after a restart) gets a 401
// and creates a new one.

const unauthSessionTTL = time.Hour

type unauthSession struct {
	accessHash, refreshHash string
	expires                 time.Time
}

type prefixKey struct{}

// apiPrefix is "/api" when the request reached the server under /api (web
// clients), "" otherwise. Cookie paths follow it.
func (c *ctx) apiPrefix() string {
	p, _ := c.r.Context().Value(prefixKey{}).(string)
	return p
}

func withAPIPrefix(r *http.Request, prefix string) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), prefixKey{}, prefix))
}

func (s *Server) webSessionRoutes() {
	s.handle("POST /auth/v4/sessions", false, s.createUnauthSession)
	s.handle("POST /auth/v4/cookies", false, s.setAuthCookies)
}

func (s *Server) createUnauthSession(c *ctx) (J, error) {
	uid, access, refresh := newToken(), newToken(), newToken()
	now := time.Now()
	s.mu.Lock()
	for k, v := range s.unauth {
		if v.expires.Before(now) {
			delete(s.unauth, k)
		}
	}
	s.unauth[uid] = &unauthSession{accessHash: hashToken(access), refreshHash: hashToken(refresh), expires: now.Add(unauthSessionTTL)}
	s.mu.Unlock()
	res := sessionJSON(uid, access, refresh)
	res["Scope"], res["Scopes"] = "", []string{}
	res["LocalID"] = 0
	return res, nil
}

// setAuthCookies stores a session's tokens in cookies. The request carries the
// session's bearer token, and the body its refresh token.
func (s *Server) setAuthCookies(c *ctx) (J, error) {
	var req struct{ UID, RefreshToken string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	uid := c.r.Header.Get("x-pm-uid")
	access, ok := strings.CutPrefix(c.r.Header.Get("Authorization"), "Bearer ")
	unauthorized := errf(http.StatusUnauthorized, 401, "Invalid access token")
	if uid == "" || !ok || access == "" || (req.UID != "" && req.UID != uid) {
		return nil, unauthorized
	}

	s.mu.Lock()
	u := s.unauth[uid]
	s.mu.Unlock()
	var accessHash, refreshHash string
	if u != nil && u.expires.After(time.Now()) {
		accessHash, refreshHash = u.accessHash, u.refreshHash
	} else {
		var expires int64
		err := s.st.DB.QueryRow(`SELECT access_hash, refresh_hash, access_expires FROM sessions WHERE uid=?`, uid).
			Scan(&accessHash, &refreshHash, &expires)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, unauthorized
		}
		if err != nil {
			return nil, err
		}
		if expires < time.Now().Unix() {
			return nil, unauthorized
		}
	}
	if !hmac.Equal([]byte(accessHash), []byte(hashToken(access))) {
		return nil, unauthorized
	}
	if !hmac.Equal([]byte(refreshHash), []byte(hashToken(req.RefreshToken))) {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidSession, "Invalid refresh token")
	}
	c.setSessionCookies(uid, access, req.RefreshToken)
	return J{"UID": uid, "LocalID": 0}, nil
}

func (c *ctx) cookie(name, value, path string, maxAge int) {
	secure := c.r.TLS != nil || c.r.Header.Get("X-Forwarded-Proto") == "https"
	http.SetCookie(c.w, &http.Cookie{
		Name: name, Value: value, Path: path, MaxAge: maxAge,
		HttpOnly: true, Secure: secure, SameSite: http.SameSiteLaxMode,
	})
}

func (c *ctx) setSessionCookies(uid, access, refresh string) {
	p := c.apiPrefix()
	c.cookie("AUTH-"+uid, access, p+"/", int(accessTokenTTL.Seconds()))
	c.cookie("REFRESH-"+uid, refresh, p+"/auth/refresh", int(refreshCookieTTL.Seconds()))
}

func (c *ctx) clearSessionCookies(uid string) {
	p := c.apiPrefix()
	c.cookie("AUTH-"+uid, "", p+"/", -1)
	c.cookie("REFRESH-"+uid, "", p+"/auth/refresh", -1)
}

const refreshCookieTTL = 180 * 24 * time.Hour

// dropUnauthSession forgets the unauthenticated session a sign-in was made
// with, once the client has a real one.
func (s *Server) dropUnauthSession(uid string) {
	if uid == "" {
		return
	}
	s.mu.Lock()
	delete(s.unauth, uid)
	s.mu.Unlock()
}
