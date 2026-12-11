package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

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
// Chat signs people in with their Drive session, not a second password:
//
//	POST   /drive/v2/chat/session    {Token, Localpart, DisplayName, ExpiresIn}
//	POST   /drive/v2/chat/people     {Email} -> {UserID, Name}: start a chat from Contacts
//
// Token is a JWT (HS256, Config.ChatSecret) that Synapse's jwt_config
// accepts for one minute as an org.matrix.login.jwt login. Its subject is the
// Matrix localpart, derived from the Drive user name; its name claim the
// display name Synapse gives a new chat account.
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
	s.handle("POST /drive/v2/chat/session", true, s.postChatSession)
	s.handle("POST /drive/v2/chat/people", true, s.postChatPerson)
}

// postChatPerson finds the chat account of someone in the caller's Contacts
// (a member of their organization or a linked one, or a personal contact who
// has a Drive account the caller's organization may share with), making it
// if needed, so Contacts can start a chat with them. Anyone else is "not
// found": the route does not reveal who has an account.
//
//	POST /drive/v2/chat/people {Email}  ->  {UserID, Name}
func (s *Server) postChatPerson(c *ctx) (J, error) {
	if s.cfg.ChatServerName == "" {
		return nil, errChatOff
	}
	if err := c.notGuest(); err != nil {
		return nil, err
	}
	var req struct{ Email string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	email := strings.TrimSpace(req.Email)
	if email == "" || len(email) > 320 {
		return nil, errBadInput
	}
	var personID string
	if list, err := orgContacts(s.st.DB, c.userID, email); err != nil {
		return nil, err
	} else if len(list) > 0 {
		personID = list[0].UserID
	} else {
		err := s.st.DB.QueryRowContext(c.Context(), `SELECT a.user_id FROM contact_emails ce
			JOIN addresses a ON a.email=ce.email COLLATE NOCASE
			JOIN users u ON u.id=a.user_id AND u.suspended=0
			WHERE ce.user_id=? AND ce.email=? COLLATE NOCASE LIMIT 1`, c.userID, email).Scan(&personID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		// A personal contact is only an address the caller typed in: it
		// reaches no further than a Drive invitation would (org_links.go),
		// or adding any address to Contacts would tell who has an account
		// and make a chat account for people of another organization.
		if personID != "" {
			reach, err := s.userReachable(s.st.DB, c.tenantID, personID)
			if err != nil {
				return nil, err
			}
			if !reach {
				personID = ""
			}
		}
	}
	var login string
	if personID != "" {
		if err := s.st.DB.QueryRowContext(c.Context(), `SELECT name FROM users WHERE id=?`, personID).Scan(&login); err != nil {
			return nil, err
		}
	}
	if personID == "" || personID == c.userID || strings.HasPrefix(login, guestPrefix) {
		return nil, errf(http.StatusUnprocessableEntity, codeNotExists, "This person is not on Drive yet")
	}
	name, err := s.chatName(c.Context(), personID)
	if err != nil {
		return nil, err
	}
	m := chatMember{localpart: chatLocalpart(login), name: name}
	// Only the chat account that is theirs (chatClaim).
	if ok, err := s.chatClaim(c.Context(), personID, m.localpart); err != nil {
		return nil, err
	} else if !ok {
		return nil, errf(http.StatusUnprocessableEntity, codeNotExists, "This person is not on Drive yet")
	}
	if a := s.chatAdmin(); a != nil {
		if err := a.ensureUser(c.Context(), m); err != nil {
			s.log.Warn("chat: account not made", "err", err)
			return nil, errf(http.StatusBadGateway, codeNotAllowed, "Conversations is not reachable right now")
		}
	}
	return J{"UserID": "@" + m.localpart + ":" + s.cfg.ChatServerName, "Name": name}, nil
}

const (
	chatTokenIssuer   = "vaultdrive"
	chatTokenAudience = "vaultdrive-chat"
	chatTokenTTL      = time.Minute
)

var errChatOff = errf(http.StatusNotFound, codeNotAllowed, "Chat sign-in is not set up on this server.")

func (s *Server) postChatSession(c *ctx) (J, error) {
	if s.cfg.ChatSecret == "" {
		return nil, errChatOff
	}
	if err := c.notGuest(); err != nil {
		return nil, err
	}
	var name string
	if err := s.st.DB.QueryRowContext(c.Context(), `SELECT name FROM users WHERE id=?`, c.userID).Scan(&name); err != nil {
		return nil, err
	}
	display, err := s.chatName(c.Context(), c.userID)
	if err != nil {
		return nil, err
	}
	local := chatLocalpart(name)
	// A token names a chat account, and whoever holds it is that account:
	// only for the name that is this account's, never the chat server's own
	// bot or a name another account holds (chatClaim).
	if ok, err := s.chatClaim(c.Context(), c.userID, local); err != nil {
		return nil, err
	} else if !ok {
		s.log.Warn("chat: sign-in refused, the chat name is not this account's", "user", c.userID, "localpart", local)
		return nil, errChatNameTaken
	}
	// A member their organization disabled keeps their Drive session for
	// now, but their chat account is locked (chat_reconcile.go).
	var state int
	if err := s.st.DB.QueryRowContext(c.Context(), `SELECT state FROM chat_names WHERE localpart=?`, local).Scan(&state); err != nil {
		return nil, err
	}
	var disabled bool
	if err := s.st.DB.QueryRowContext(c.Context(), `SELECT EXISTS(SELECT 1 FROM org_members WHERE user_id=?1 AND state=0)
		AND NOT EXISTS(SELECT 1 FROM org_members WHERE user_id=?1 AND state=1)`, c.userID).Scan(&disabled); err != nil {
		return nil, err
	}
	if state == chatNameDeactivated || disabled {
		return nil, errf(http.StatusForbidden, codeNotAllowed, "Conversations is not available for this account")
	}
	// The person's organization in chat: its rooms and people (chat_org.go). In
	// the background: sign-in does not wait for it.
	go s.chatSyncUserOrg(context.WithoutCancel(c.Context()), c.userID)
	now := time.Now()
	token, err := signChatToken(s.cfg.ChatSecret, local, display, now)
	if err != nil {
		return nil, err
	}
	return J{"Token": token, "Localpart": local, "DisplayName": display, "ExpiresIn": int(chatTokenTTL / time.Second)}, nil
}

// chatLocalpart maps a Drive user name to a Matrix localpart the way Synapse
// maps SSO names: ASCII letters in lower case, and any other byte as =xx (in
// hex). "Naif" is @naif, "ann@acme.com" is @ann=40acme.com.
//
// Two login names give the same localpart only when they differ in the case
// of ASCII letters, which is when the store holds them to be one name
// (users.name is unique without regard to case). Letters outside ASCII are
// never folded: Unicode's lower case maps "K" (the Kelvin sign) to "k" and
// "İ" to "i", so folding them would give the account "franK@acme.com"
// the chat account of frank@acme.com.
func chatLocalpart(name string) string {
	var b strings.Builder
	for _, x := range []byte(name) {
		if x >= 'A' && x <= 'Z' {
			x += 'a' - 'A'
		}
		switch {
		case x >= 'a' && x <= 'z', x >= '0' && x <= '9', x == '.', x == '_', x == '-':
			b.WriteByte(x)
		default:
			fmt.Fprintf(&b, "=%02x", x)
		}
	}
	return b.String()
}

// chatDefaultBot is the localpart of the chat server's admin bot as
// deploy/chat/scripts/bootstrap.py names it.
const chatDefaultBot = "vaultdrive"

var (
	errChatNameTaken = errf(http.StatusConflict, codeNotAllowed,
		"Conversations can't be opened for this account: its name belongs to another chat account. Ask your administrator")
	errChatUnreachable = errf(http.StatusBadGateway, codeNotAllowed, "Conversations is not reachable right now")
)

// chatReserved reports whether a localpart is the chat server's own: its
// admin bot, which owns every organization's rooms. A Drive account may be
// called the same ("vaultdrive" is a valid user name, and an account that
// signed up with an email address may pick one), and must never get a token
// for it: the token is the bot.
func (s *Server) chatReserved(ctx context.Context, localpart string) (bool, error) {
	if localpart == "" || localpart == chatDefaultBot {
		return true, nil
	}
	a := s.chatAdmin()
	if a == nil {
		return false, nil
	}
	s.chatBotMu.Lock()
	bot := s.chatBot
	s.chatBotMu.Unlock()
	if bot == "" {
		var who struct {
			UserID string `json:"user_id"`
		}
		if _, err := a.call(ctx, "GET", "/_matrix/client/v3/account/whoami", nil, &who); err != nil || who.UserID == "" {
			s.log.Warn("chat: the chat server did not say who its bot is", "err", err)
			return false, errChatUnreachable
		}
		bot = who.UserID
		s.chatBotMu.Lock()
		s.chatBot = bot
		s.chatBotMu.Unlock()
	}
	return strings.EqualFold(a.userID(localpart), bot), nil
}

// chatClaim reports whether the chat account localpart is userID's: not the
// chat server's own (chatReserved), and not held by another Drive account.
// The first account to come under a name holds it from then on
// (chat_names), also after that account is renamed or deleted: its chat
// account still has its rooms and its messages, which are not for whoever
// gets the login name next.
func (s *Server) chatClaim(ctx context.Context, userID, localpart string) (bool, error) {
	if reserved, err := s.chatReserved(ctx, localpart); err != nil || reserved {
		return false, err
	}
	if _, err := s.st.DB.ExecContext(ctx, `INSERT INTO chat_names(localpart,holder) VALUES(?,?) ON CONFLICT(localpart) DO NOTHING`, localpart, userID); err != nil {
		return false, err
	}
	var holder string
	if err := s.st.DB.QueryRowContext(ctx, `SELECT holder FROM chat_names WHERE localpart=?`, localpart).Scan(&holder); err != nil {
		return false, err
	}
	return holder == userID, nil
}

func signChatToken(secret, sub, name string, now time.Time) (string, error) {
	enc := base64.RawURLEncoding
	head := enc.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	body, err := json.Marshal(map[string]any{
		"sub":  sub,
		"name": name, // the Matrix display name on first sign-in
		"iss":  chatTokenIssuer,
		"aud":  chatTokenAudience,
		"iat":  now.Unix(),
		"nbf":  now.Add(-30 * time.Second).Unix(),
		"exp":  now.Add(chatTokenTTL).Unix(),
	})
	if err != nil {
		return "", err
	}
	msg := head + "." + enc.EncodeToString(body)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(msg))
	return msg + "." + enc.EncodeToString(mac.Sum(nil)), nil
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
