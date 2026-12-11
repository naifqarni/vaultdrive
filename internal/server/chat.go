package server

import (
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// vaultdrive Chat (deploy/chat, docs/chat.md) keeps its end-to-end encryption
// behind one Matrix recovery key. The browser encrypts that key to the user's
// primary user key and keeps the result here, so the person never handles a
// second recovery phrase: unlocking Drive unlocks chat. The server sees only
// an armored OpenPGP message and the Matrix key ID it belongs to.
//
//	GET    /drive/v2/chat/config     {ChatURL: "https://chat.example.com" | null}
//	GET    /drive/v2/chat/recovery   {Recovery: {KeyID, Blob, UpdateTime} | null}
//	PUT    /drive/v2/chat/recovery   {KeyID, Blob, ReplaceKeyID?}
//	DELETE /drive/v2/chat/recovery
//
// The recovery key is the member's alone. A session an organization admin
// opened as the member (authAsMember) can't read, replace or delete it, even
// though the admin's client can unlock a managed member's keys: otherwise the
// admin could read the member's encrypted chats.
//
// PUT never silently replaces a kept key with another one: a different KeyID
// is refused unless ReplaceKeyID names the key kept now. Replacing it by
// mistake (an error read as "no key yet") would cut the person off from
// every message encrypted before.
//
// A vaultdrive extension: no Proton client calls these.

const (
	chatRecoveryMaxBlob  = 16 << 10
	chatRecoveryMaxKeyID = 255
)

func (s *Server) chatRoutes() {
	s.handle("GET /drive/v2/chat/config", true, s.getChatConfig)
	s.handle("GET /drive/v2/chat/recovery", true, s.getChatRecovery)
	s.handle("PUT /drive/v2/chat/recovery", true, s.putChatRecovery)
	s.handle("DELETE /drive/v2/chat/recovery", true, s.deleteChatRecovery)
}

// ChatOrigin checks the configured address of vaultdrive Chat
// (Config.ChatURL) and returns its origin, scheme://host[:port]: Drive frames
// chat from it and talks to no other origin. It must be https, or http on a
// loopback host for local testing, with no path, query, fragment or user.
// An empty address means chat is not set up and gives "".
func ChatOrigin(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Hostname() == "" {
		return "", fmt.Errorf("chat URL %q: want an address like https://chat.example.com", raw)
	}
	if u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return "", fmt.Errorf("chat URL %q: only scheme, host and port, no path, query or user", raw)
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !isLoopbackHost(u.Hostname()) {
			return "", fmt.Errorf("chat URL %q: must be https (http only on localhost)", raw)
		}
	default:
		return "", fmt.Errorf("chat URL %q: must be https", raw)
	}
	return strings.ToLower(u.Scheme + "://" + u.Host), nil
}

func isLoopbackHost(h string) bool {
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// getChatConfig tells Drive where chat is. Only this configured origin is
// framed and given the key; Drive never derives one from its own host name.
func (s *Server) getChatConfig(c *ctx) (J, error) {
	origin, err := ChatOrigin(s.cfg.ChatURL)
	if err != nil || origin == "" {
		return J{"ChatURL": nil}, nil
	}
	return J{"ChatURL": origin}, nil
}

// sessionByAdmin reports whether the request's session is one an
// organization admin opened as a member, or a fork of one.
func (s *Server) sessionByAdmin(c *ctx) (int, error) {
	if c.uid == "" {
		return 0, nil
	}
	var byAdmin int
	err := s.st.DB.QueryRowContext(c.Context(), `SELECT by_admin FROM session_info WHERE uid=?`, c.uid).Scan(&byAdmin)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if byAdmin != 0 {
		return 1, nil
	}
	return 0, nil
}

var errChatKeyAdmin = errf(http.StatusForbidden, codeNotAllowed, "An administrator signed in as this user can't reach their chat key")

// ownChatKey refuses sessions an admin opened as the user.
func (s *Server) ownChatKey(c *ctx) error {
	byAdmin, err := s.sessionByAdmin(c)
	if err != nil {
		return err
	}
	if byAdmin != 0 {
		return errChatKeyAdmin
	}
	return nil
}

func (s *Server) getChatRecovery(c *ctx) (J, error) {
	if err := s.ownChatKey(c); err != nil {
		return nil, err
	}
	var keyID, blob string
	var at int64
	err := s.st.DB.QueryRowContext(c.Context(), `SELECT storage_key, message, update_time FROM chat_recovery WHERE user_id=?`, c.userID).
		Scan(&keyID, &blob, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return J{"Recovery": nil}, nil
	}
	if err != nil {
		return nil, err
	}
	return J{"Recovery": J{"KeyID": keyID, "Blob": blob, "UpdateTime": at}}, nil
}

func validChatKeyID(id string) bool {
	return id != "" && len(id) <= chatRecoveryMaxKeyID && !strings.ContainsAny(id, "\x00\r\n")
}

func (s *Server) putChatRecovery(c *ctx) (J, error) {
	if err := s.ownChatKey(c); err != nil {
		return nil, err
	}
	var req struct{ KeyID, Blob, ReplaceKeyID string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if !validChatKeyID(req.KeyID) || (req.ReplaceKeyID != "" && !validChatKeyID(req.ReplaceKeyID)) {
		return nil, errBadInput
	}
	// An armored OpenPGP message, never a bare key.
	if len(req.Blob) > chatRecoveryMaxBlob || !strings.HasPrefix(strings.TrimSpace(req.Blob), "-----BEGIN PGP MESSAGE-----") {
		return nil, errBadInput
	}
	now := store.Now()
	// The same key ID may be written again (the key encrypted anew, say to a
	// new primary key); another one only replaces the kept key when the
	// client names that key. One statement, so two browsers can't race past
	// the check.
	res, err := s.st.DB.ExecContext(c.Context(), `INSERT INTO chat_recovery(user_id,storage_key,message,update_time) VALUES(?,?,?,?)
		ON CONFLICT(user_id) DO UPDATE SET storage_key=excluded.storage_key, message=excluded.message, update_time=excluded.update_time
		WHERE chat_recovery.storage_key=excluded.storage_key OR chat_recovery.storage_key=?`,
		c.userID, req.KeyID, req.Blob, now, req.ReplaceKeyID)
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err != nil {
		return nil, err
	} else if n == 0 {
		return nil, errf(http.StatusConflict, codeAlreadyExists, "A different chat recovery key is already kept for this account")
	}
	return J{"Recovery": J{"KeyID": req.KeyID, "Blob": req.Blob, "UpdateTime": now}}, nil
}

func (s *Server) deleteChatRecovery(c *ctx) (J, error) {
	if err := s.ownChatKey(c); err != nil {
		return nil, err
	}
	if _, err := s.st.DB.ExecContext(c.Context(), `DELETE FROM chat_recovery WHERE user_id=?`, c.userID); err != nil {
		return nil, err
	}
	return J{}, nil
}
