package server

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// OpenID Connect Back-Channel Logout 1.0: when someone's session ends at the
// identity provider (they sign out there, or an administrator signs them
// out), the provider posts a signed logout token here and the server ends
// that person's sessions too. Our single sign-on (idp_realm.go) registers
// this address on every realm's client; another provider can be pointed at
// it as well.
//
// The token names the person by the provider's subject, which the server
// learns at each sign-in (recordSSOSubject).

const backchannelLogoutEvent = "http://schemas.openid.net/event/backchannel-logout"

type logoutClaims struct {
	Issuer   string                     `json:"iss"`
	Audience any                        `json:"aud"`
	IssuedAt int64                      `json:"iat"`
	Expires  int64                      `json:"exp"`
	Subject  string                     `json:"sub"`
	Session  string                     `json:"sid"`
	Nonce    *string                    `json:"nonce"`
	Events   map[string]json.RawMessage `json:"events"`
}

// recordSSOSubject remembers who the provider's subject is.
func recordSSOSubject(tx *sql.Tx, orgID, subject, userID string) error {
	if subject == "" {
		return nil
	}
	_, err := tx.Exec(`INSERT INTO sso_subjects(org_id,subject,user_id,seen) VALUES(?,?,?,?)
		ON CONFLICT(org_id,subject) DO UPDATE SET user_id=excluded.user_id, seen=excluded.seen`, orgID, subject, userID, store.Now())
	return err
}

// endSessionsTx ends every session of an account.
func endSessionsTx(tx *sql.Tx, userID string) (int64, error) {
	for _, q := range []string{
		`DELETE FROM session_limits WHERE uid IN (SELECT uid FROM sessions WHERE user_id=?)`,
		`DELETE FROM session_scope_2fa WHERE uid IN (SELECT uid FROM sessions WHERE user_id=?)`,
		`DELETE FROM session_info WHERE uid IN (SELECT uid FROM sessions WHERE user_id=?)`,
	} {
		if _, err := tx.Exec(q, userID); err != nil {
			return 0, err
		}
	}
	res, err := tx.Exec(`DELETE FROM sessions WHERE user_id=?`, userID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ssoBackchannelLogout serves POST /auth/sso/backchannel-logout.
func (s *Server) ssoBackchannelLogout(c *ctx) {
	w := c.w
	w.Header().Set("Cache-Control", "no-store")
	fail := func(status int, desc string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(J{"error": "invalid_request", "error_description": desc})
	}
	if err := c.r.ParseForm(); err != nil || len(c.r.PostForm.Get("logout_token")) > 16<<10 {
		fail(http.StatusBadRequest, "unreadable request")
		return
	}
	token := c.r.PostForm.Get("logout_token")
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		fail(http.StatusBadRequest, "logout_token is not a signed token")
		return
	}
	// The issuer is read before the signature is checked, only to pick
	// which configured provider's keys to check it with: an issuer no
	// organization uses is refused without any request to it.
	var unverified logoutClaims
	if raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "=")); err != nil || json.Unmarshal(raw, &unverified) != nil {
		fail(http.StatusBadRequest, "logout_token claims are unreadable")
		return
	}
	issuer := strings.TrimRight(unverified.Issuer, "/")
	rows, err := s.st.DB.QueryContext(c.Context(), `SELECT `+ssoProviderColumns+` FROM sso_providers WHERE issuer=? OR issuer=?`, issuer, issuer+"/")
	if err != nil {
		s.writeErr(w, c.r, err)
		return
	}
	var providers []ssoProvider
	for rows.Next() {
		p, err := scanSSOProvider(rows)
		if err == nil {
			providers = append(providers, p)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		s.writeErr(w, c.r, err)
		return
	}
	if len(providers) == 0 {
		fail(http.StatusBadRequest, "unknown issuer")
		return
	}
	// The keys are fetched the way sign-in fetches them for that provider
	// (oidcContext): one an organization's administrator set is reached at
	// public addresses only, so that this unauthenticated endpoint cannot
	// have the server request addresses on its own network. Only the
	// providers the token claims to be for are tried.
	unverifiedAud := oidcClaims{Audience: unverified.Audience}
	var p *ssoProvider
	var payload []byte
	for i := range providers {
		if !unverifiedAud.hasAudience(providers[i].clientID) {
			continue
		}
		ctx := s.oidcContext(c.Context(), providers[i])
		m, err := s.oidc.discover(ctx, providers[i].issuer)
		if err != nil {
			continue
		}
		if payload, err = s.oidc.verifyJWT(ctx, m, token); err == nil {
			p = &providers[i]
			break
		}
	}
	if p == nil {
		fail(http.StatusBadRequest, "logout_token signature does not verify for any client it names")
		return
	}
	var cl logoutClaims
	if err := json.Unmarshal(payload, &cl); err != nil {
		fail(http.StatusBadRequest, "logout_token claims are unreadable")
		return
	}
	now := s.now()
	if aud := (oidcClaims{Audience: cl.Audience}); !aud.hasAudience(p.clientID) {
		p = nil
	}
	_, isLogout := cl.Events[backchannelLogoutEvent]
	switch {
	case strings.TrimRight(cl.Issuer, "/") != issuer:
		fail(http.StatusBadRequest, "issuer mismatch")
		return
	case p == nil:
		fail(http.StatusBadRequest, "logout_token is for another client")
		return
	case !isLogout:
		fail(http.StatusBadRequest, "logout_token has no back-channel logout event")
		return
	case cl.Nonce != nil:
		fail(http.StatusBadRequest, "logout_token must not carry a nonce")
		return
	case cl.IssuedAt == 0 || cl.IssuedAt > now.Add(time.Minute).Unix() || cl.IssuedAt < now.Add(-10*time.Minute).Unix():
		fail(http.StatusBadRequest, "logout_token is too old or from the future")
		return
	case cl.Expires != 0 && cl.Expires < now.Add(-time.Minute).Unix():
		fail(http.StatusBadRequest, "logout_token has expired")
		return
	case cl.Subject == "":
		// Sessions here are not tied to the provider's session IDs, so a
		// token that names only a session cannot be acted on.
		fail(http.StatusBadRequest, "logout_token names no subject")
		return
	}
	var ended int64
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		var userID string
		err := tx.QueryRow(`SELECT user_id FROM sso_subjects WHERE org_id=? AND subject=?`, p.orgID, cl.Subject).Scan(&userID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil // never signed in here: nothing to end
		}
		if err != nil {
			return err
		}
		if ended, err = endSessionsTx(tx, userID); err != nil {
			return err
		}
		return appendAuditTx(tx, auditRecord{tenant: p.orgID, at: s.now().Unix(), user: userID, action: "sso.backchannel_logout",
			target: "sessions=" + strconv.FormatInt(ended, 10), ip: s.clientIP(c.r)})
	})
	if err != nil {
		s.writeErr(w, c.r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}
