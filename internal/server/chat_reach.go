package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"
)

// Who may reach whom in Conversations.
//
// Every organization shares one chat server, and a chat ID follows from an
// email address, so without a rule anyone could invite or message anyone
// else's people. The chat server asks Drive before it lets an invitation
// through (deploy/chat/synapse/vaultdrive_reach.py, a Synapse module):
//
//	POST /chat/v1/reach {From, To}  ->  {Allowed: true|false}
//
// From and To are chat IDs (@localpart:server). Allowed is true when both
// are Drive people and From's organization may share with To: the same
// reach as a Drive invitation (org_links.go), so the same organization, a
// linked one, or two people neither of whom is in a real organization.
// Anyone unknown, suspended or a guest is not reachable.
//
// The caller is the chat server, not a person: it sends
// "Authorization: Bearer <ChatReachToken(Config.ChatSecret)>", a key derived
// from the secret the two already share. A vaultdrive extension.

func (s *Server) chatReachRoutes() {
	s.mux.HandleFunc("POST /chat/v1/reach", s.wrapWith("POST /chat/v1/reach", s.chatServerOnly, s.postChatReach))
}

// ChatReachToken is the bearer token the chat server presents to
// POST /chat/v1/reach: HMAC-SHA256 of a fixed label under the chat
// secret, in hex. Knowing it does not give the secret that signs sign-in
// tokens.
func ChatReachToken(secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("vaultdrive-chat-reach"))
	return hex.EncodeToString(mac.Sum(nil))
}

// chatServerOnly lets only the chat server in.
func (s *Server) chatServerOnly(c *ctx) error {
	if s.cfg.ChatSecret == "" || s.cfg.ChatServerName == "" {
		return errChatOff
	}
	got, ok := strings.CutPrefix(c.r.Header.Get("Authorization"), "Bearer ")
	if !ok || subtle.ConstantTimeCompare([]byte(got), []byte(ChatReachToken(s.cfg.ChatSecret))) != 1 {
		return errf(http.StatusUnauthorized, 401, "Invalid access token")
	}
	return nil
}

func (s *Server) postChatReach(c *ctx) (J, error) {
	var req struct{ From, To string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.From == "" || req.To == "" || len(req.From) > 512 || len(req.To) > 512 {
		return nil, errBadInput
	}
	from, err := s.chatPerson(c, req.From)
	if err != nil {
		return nil, err
	}
	to, err := s.chatPerson(c, req.To)
	if err != nil {
		return nil, err
	}
	if from == "" || to == "" {
		return J{"Allowed": false}, nil
	}
	if from == to {
		return J{"Allowed": true}, nil
	}
	tenant, err := tenantOf(s.st.DB, from)
	if err != nil {
		return nil, err
	}
	ok, err := s.chatReachable(tenant, to)
	if err != nil {
		return nil, err
	}
	return J{"Allowed": ok}, nil
}

// chatReachable is the reach of a Drive invitation (checkDirectShareFrom),
// without its audit: from's tenant may reach the person, and neither
// organization's external sharing policy keeps them apart ("internal only"
// on either side, or "linked only" between organizations that are not).
func (s *Server) chatReachable(from, userID string) (bool, error) {
	q := s.st.DB
	to, err := tenantOf(q, userID)
	if err != nil {
		return false, err
	}
	if from == to {
		return true, nil
	}
	if ok, err := s.userReachable(q, from, userID); err != nil || !ok {
		return false, err
	}
	linked, err := orgsLinked(q, from, to)
	if err != nil {
		return false, err
	}
	for _, t := range []string{from, to} {
		policy, err := externalSharing(q, t)
		if err != nil {
			return false, err
		}
		if policy == sharingInternalOnly || (policy == sharingLinkedOnly && !linked) {
			return false, nil
		}
	}
	return true, nil
}

// chatPerson finds the Drive account behind a chat ID of this chat server:
// "" for another server, a guest, a suspended account or nobody.
func (s *Server) chatPerson(c *ctx, matrixID string) (string, error) {
	local, server, ok := strings.Cut(strings.TrimPrefix(matrixID, "@"), ":")
	if !ok || !strings.HasPrefix(matrixID, "@") || server != s.cfg.ChatServerName {
		return "", nil
	}
	login, ok := chatLogin(local)
	if !ok || strings.HasPrefix(strings.ToLower(login), guestPrefix) {
		return "", nil
	}
	var userID, name string
	err := s.st.DB.QueryRowContext(c.Context(), `SELECT id, name FROM users WHERE name=? COLLATE NOCASE AND suspended=0`, login).Scan(&userID, &name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	// Only the exact chat account Drive signs this person in to.
	if chatLocalpart(name) != local {
		return "", nil
	}
	// And theirs, not that of an earlier account with the same login name,
	// nor one Drive has locked or closed (chat_names, chat_reconcile.go).
	var holder string
	var state int
	err = s.st.DB.QueryRowContext(c.Context(), `SELECT holder, state FROM chat_names WHERE localpart=?`, local).Scan(&holder, &state)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if err == nil && (holder != userID || state != chatNameActive) {
		return "", nil
	}
	if g, err := guestHost(s.st.DB, userID); err != nil || g != "" {
		return "", err
	}
	// A member their organization disabled reaches nobody, even before the
	// chat server locks their account (chat_reconcile.go), and without its
	// admin API, when nothing locks it.
	var disabled bool
	if err := s.st.DB.QueryRowContext(c.Context(), `SELECT EXISTS(SELECT 1 FROM org_members WHERE user_id=?1 AND state=0)
		AND NOT EXISTS(SELECT 1 FROM org_members WHERE user_id=?1 AND state=1)`, userID).Scan(&disabled); err != nil {
		return "", err
	}
	if disabled {
		return "", nil
	}
	return userID, nil
}

// chatLogin undoes chatLocalpart: "ann=40acme.com" is "ann@acme.com".
func chatLogin(local string) (string, bool) {
	if local == "" || len(local) > 255 {
		return "", false
	}
	var b []byte
	for i := 0; i < len(local); i++ {
		if local[i] != '=' {
			b = append(b, local[i])
			continue
		}
		if i+2 >= len(local) {
			return "", false
		}
		x, err := strconv.ParseUint(local[i+1:i+3], 16, 8)
		if err != nil {
			return "", false
		}
		b = append(b, byte(x))
		i += 2
	}
	return string(b), true
}
