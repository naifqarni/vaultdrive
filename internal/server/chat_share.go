package server

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
)

// Sharing a Drive file in Conversations (docs/chat.md, "Share from Drive").
//
// The file is shared the Drive way, not copied into chat: the web client
// invites the room's people to the file with the Drive SDK (the invitation
// route enforces the organization's sharing policy and is audited as
// drive.share_invite), then posts a link to it in the room. These two
// routes are the chat side of that:
//
//	POST /drive/v2/chat/recipients {UserIDs}  ->  {Recipients: [{UserID, Email, Name}], Unknown: [UserID]}
//
// turns the room's chat accounts back into Drive people the caller may
// share with, for the confirmation that names who gets access. Anyone the
// caller cannot reach (another organization, a guest, a suspended account,
// another chat server) is listed as Unknown and is not shared with.
//
//	POST /drive/v2/chat/shares/{volumeID}/{linkID} {RoomID, Recipients}
//
// records, in the audit log as chat.file_share, that the caller posted the
// file in a room, once the invitations went out.
func (s *Server) chatShareRoutes() {
	s.handle("POST /drive/v2/chat/recipients", true, s.postChatRecipients)
	s.handle("POST /drive/v2/chat/shares/{volumeID}/{linkID}", true, s.postChatShare)
}

const chatRecipientsMax = 200

func (s *Server) postChatRecipients(c *ctx) (J, error) {
	if s.cfg.ChatServerName == "" {
		return nil, errChatOff
	}
	if err := c.notGuest(); err != nil {
		return nil, err
	}
	var req struct{ UserIDs []string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if len(req.UserIDs) > chatRecipientsMax {
		return nil, errBadInput
	}
	recipients := []J{}
	unknown := []string{}
	seen := map[string]bool{}
	for _, id := range req.UserIDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		r, err := s.chatRecipient(c, id)
		if err != nil {
			return nil, err
		}
		if r == nil {
			unknown = append(unknown, id)
			continue
		}
		recipients = append(recipients, r)
	}
	return J{"Recipients": recipients, "Unknown": unknown}, nil
}

// chatRecipient finds the Drive person behind a chat account, as seen from
// the caller: nil when it is the caller, or someone they may not share with.
func (s *Server) chatRecipient(c *ctx, matrixID string) (J, error) {
	local, server, ok := strings.Cut(strings.TrimPrefix(matrixID, "@"), ":")
	if !ok || !strings.HasPrefix(matrixID, "@") || server != s.cfg.ChatServerName {
		return nil, nil
	}
	login, ok := chatLogin(local)
	if !ok || strings.HasPrefix(login, guestPrefix) {
		return nil, nil
	}
	var userID, email string
	err := s.st.DB.QueryRowContext(c.Context(), `SELECT u.id, a.email FROM users u
		JOIN addresses a ON a.user_id=u.id AND a.ord=(SELECT MIN(ord) FROM addresses WHERE user_id=u.id)
		WHERE u.name=? COLLATE NOCASE AND u.suspended=0`, login).Scan(&userID, &email)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if userID == c.userID || chatLocalpart(login) != local {
		return nil, nil
	}
	// The chat account is theirs, not that of an earlier account with the
	// same login name (chat_names).
	var holder string
	if err := s.st.DB.QueryRowContext(c.Context(), `SELECT holder FROM chat_names WHERE localpart=?`, local).Scan(&holder); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	} else if err == nil && holder != userID {
		return nil, nil
	}
	// The same reach as a Drive invitation: the caller's organization and
	// the ones it may share with (guests.go, org_links.go).
	found, _, ok, err := s.addressFor(s.st.DB, c.tenantID, email)
	if err != nil {
		return nil, err
	}
	if !ok || found != userID {
		return nil, nil
	}
	name, err := s.chatName(c.Context(), userID)
	if err != nil {
		return nil, err
	}
	return J{"UserID": matrixID, "Email": email, "Name": name}, nil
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

func (s *Server) postChatShare(c *ctx) (J, error) {
	if s.cfg.ChatServerName == "" {
		return nil, errChatOff
	}
	if err := c.notGuest(); err != nil {
		return nil, err
	}
	var req struct {
		RoomID     string
		Recipients int
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if !strings.HasPrefix(req.RoomID, "!") || len(req.RoomID) > 255 || req.Recipients < 0 || req.Recipients > chatRecipientsMax {
		return nil, errBadInput
	}
	ok, err := s.canRead(readRights{}, s.st.DB, c.userID, c.r.PathValue("volumeID"), c.r.PathValue("linkID"))
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errf(http.StatusUnprocessableEntity, codeNotExists, "File not found")
	}
	return J{}, nil
}
