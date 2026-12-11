package server

import (
	"database/sql"
	"errors"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// vaultdrive Chat (deploy/chat, docs/chat.md) keeps its end-to-end encryption
// behind one Matrix recovery key. The browser encrypts that key to the user's
// primary user key and keeps the result here, so the person never handles a
// second recovery phrase: unlocking Drive unlocks chat. The server sees only
// an armored OpenPGP message and the Matrix key ID it belongs to.
//
//	GET    /drive/v2/chat/recovery   {Recovery: {KeyID, Blob, UpdateTime} | null}
//	PUT    /drive/v2/chat/recovery   {KeyID, Blob}
//	DELETE /drive/v2/chat/recovery
//
// A vaultdrive extension: no Proton client calls these.

const (
	chatRecoveryMaxBlob  = 16 << 10
	chatRecoveryMaxKeyID = 255
)

func (s *Server) chatRoutes() {
	s.handle("GET /drive/v2/chat/recovery", true, s.getChatRecovery)
	s.handle("PUT /drive/v2/chat/recovery", true, s.putChatRecovery)
	s.handle("DELETE /drive/v2/chat/recovery", true, s.deleteChatRecovery)
}

func (s *Server) getChatRecovery(c *ctx) (J, error) {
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

func (s *Server) putChatRecovery(c *ctx) (J, error) {
	var req struct{ KeyID, Blob string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.KeyID == "" || len(req.KeyID) > chatRecoveryMaxKeyID || strings.ContainsAny(req.KeyID, "\x00\r\n") {
		return nil, errBadInput
	}
	// An armored OpenPGP message, never a bare key.
	if len(req.Blob) > chatRecoveryMaxBlob || !strings.HasPrefix(strings.TrimSpace(req.Blob), "-----BEGIN PGP MESSAGE-----") {
		return nil, errBadInput
	}
	now := store.Now()
	if _, err := s.st.DB.ExecContext(c.Context(), `INSERT INTO chat_recovery(user_id,storage_key,message,update_time) VALUES(?,?,?,?)
		ON CONFLICT(user_id) DO UPDATE SET storage_key=excluded.storage_key, message=excluded.message, update_time=excluded.update_time`,
		c.userID, req.KeyID, req.Blob, now); err != nil {
		return nil, err
	}
	return J{"Recovery": J{"KeyID": req.KeyID, "Blob": req.Blob, "UpdateTime": now}}, nil
}

func (s *Server) deleteChatRecovery(c *ctx) (J, error) {
	if _, err := s.st.DB.ExecContext(c.Context(), `DELETE FROM chat_recovery WHERE user_id=?`, c.userID); err != nil {
		return nil, err
	}
	return J{}, nil
}
