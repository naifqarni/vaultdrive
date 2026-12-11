package server

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Organizations in vaultdrive Chat. Each organization gets its own Matrix
// space and encrypted #general room on the chat server, and every enabled
// member gets a chat account and is joined to both, before they ever open
// chat. Chat's user directory lists only people who share a room
// (deploy/chat: search_all_users off), so each organization finds its own
// people and nobody else's. Members who leave the organization are removed
// from its rooms.
//
// The Drive server does this through Synapse's admin API as the chat
// server's admin bot (Config.ChatAdminURL, ChatAdminToken, ChatServerName),
// whenever a member signs in to chat (POST /drive/v2/chat/session), at most
// once a minute per organization, and within a minute of a change of its
// members (chat_reconcile.go).

const chatOrgSyncEvery = time.Minute

// chatSyncMu runs one sync at a time: a member's sign-in and the periodic
// reconcile (chat_reconcile.go) never change the chat server at once.
var chatSyncMu sync.Mutex

// chatSyncs (Server.chatSyncs) lets one sign-in per organization at a time wait for the sync, and
// remembers when one failed: chat sign-ins then do not try again for
// chatOrgSyncEvery. Before, every chat sign-in queued behind one
// process-wide lock and, while the chat server was down or slow, each
// retried the whole sync in turn, so a burst of sign-ins piled up
// goroutines that kept the chat server busy long after (see
// docs/performance.md, "What the load test found and fixed").
type chatSyncs struct {
	mu      sync.Mutex
	running map[string]bool
	failed  map[string]time.Time
}

// start claims an organization's sync. It answers false when a sync of it
// is running, or failed less than chatOrgSyncEvery ago.
func (cs *chatSyncs) start(orgID string, now time.Time) bool {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if cs.running == nil {
		cs.running, cs.failed = map[string]bool{}, map[string]time.Time{}
	}
	if cs.running[orgID] {
		return false
	}
	if t, ok := cs.failed[orgID]; ok {
		if now.Sub(t) < chatOrgSyncEvery {
			return false
		}
		delete(cs.failed, orgID)
	}
	cs.running[orgID] = true
	return true
}

// done releases an organization's sync.
func (cs *chatSyncs) done(orgID string, failed bool, now time.Time) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	delete(cs.running, orgID)
	if failed {
		cs.failed[orgID] = now
	}
}

type chatAdmin struct {
	base, token, server string
	client              *http.Client
}

func (s *Server) chatAdmin() *chatAdmin {
	if s.cfg.ChatAdminURL == "" || s.cfg.ChatAdminToken == "" || s.cfg.ChatServerName == "" {
		return nil
	}
	return &chatAdmin{
		base:   strings.TrimRight(s.cfg.ChatAdminURL, "/"),
		token:  s.cfg.ChatAdminToken,
		server: s.cfg.ChatServerName,
		client: &http.Client{Timeout: 10 * time.Second},
	}
}

func (a *chatAdmin) userID(localpart string) string { return "@" + localpart + ":" + a.server }

// call sends one request; any status outside want is an error.
func (a *chatAdmin) call(ctx context.Context, method, path string, body, out any, want ...int) (int, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.base+path, rd)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	req.Header.Set("Content-Type", "application/json")
	res, err := a.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if len(want) == 0 {
		want = []int{http.StatusOK}
	}
	for _, w := range want {
		if res.StatusCode == w {
			if out != nil && res.StatusCode == http.StatusOK && len(data) > 0 {
				if err := json.Unmarshal(data, out); err != nil {
					return res.StatusCode, err
				}
			}
			return res.StatusCode, nil
		}
	}
	return res.StatusCode, fmt.Errorf("chat server: %s %s: %d %s", method, path, res.StatusCode, strings.TrimSpace(string(data)))
}

type chatMember struct{ localpart, name string }

// chatSyncUserOrg syncs the organization the user is an enabled member of,
// if any. Errors are logged: chat sign-in does not depend on it.
func (s *Server) chatSyncUserOrg(ctx context.Context, userID string) {
	a := s.chatAdmin()
	if a == nil {
		return
	}
	var orgID string
	err := s.st.DB.QueryRowContext(ctx, `SELECT org_id FROM org_members WHERE user_id=? AND state=1`, userID).Scan(&orgID)
	if errors.Is(err, sql.ErrNoRows) {
		return
	}
	if err == nil {
		if !s.chatSyncs.start(orgID, time.Now()) {
			return
		}
		chatSyncMu.Lock()
		err = s.chatSyncOrg(ctx, a, orgID, false)
		chatSyncMu.Unlock()
		s.chatSyncs.done(orgID, err != nil, time.Now())
	}
	if err != nil {
		s.log.Warn("chat: organization not synced", "org", orgID, "err", err)
	}
}

// chatSyncOrg makes the organization's space and #general if needed, makes a
// chat account for each enabled member, joins them to both, and removes
// anyone else (but the bot). Without force it does nothing if it ran less
// than a minute ago.
func (s *Server) chatSyncOrg(ctx context.Context, a *chatAdmin, orgID string, force bool) error {
	var orgName string
	if err := s.st.DB.QueryRowContext(ctx, `SELECT name FROM organizations WHERE id=?`, orgID).Scan(&orgName); err != nil {
		return err
	}
	var space, room string
	var synced int64
	err := s.st.DB.QueryRowContext(ctx, `SELECT space_id, room_id, synced FROM chat_orgs WHERE org_id=?`, orgID).Scan(&space, &room, &synced)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	now := store.Now()
	if err == nil && !force && now-synced < int64(chatOrgSyncEvery/time.Second) {
		return nil
	}
	var bot struct {
		UserID string `json:"user_id"`
	}
	if _, err := a.call(ctx, "GET", "/_matrix/client/v3/account/whoami", nil, &bot); err != nil {
		return err
	}
	if space == "" {
		if space, room, err = a.createOrgRooms(ctx, orgName); err != nil {
			// A space made before #general failed is still the
			// organization's to remove one day.
			if space != "" {
				chatRecordOrgRooms(ctx, s.st.DB, orgID, space)
			}
			return err
		}
		if err := chatRecordOrgRooms(ctx, s.st.DB, orgID, space, room); err != nil {
			return err
		}
		if _, err := s.st.DB.ExecContext(ctx, `INSERT INTO chat_orgs(org_id,space_id,room_id,synced) VALUES(?,?,?,0)
			ON CONFLICT(org_id) DO UPDATE SET space_id=excluded.space_id, room_id=excluded.room_id`, orgID, space, room); err != nil {
			return err
		}
	}

	ids, names, err := s.chatOrgMembers(ctx, orgID)
	if err != nil {
		return err
	}
	want := map[string]bool{bot.UserID: true}
	var members []chatMember
	for i, id := range ids {
		display, err := s.chatName(ctx, id)
		if err != nil {
			return err
		}
		m := chatMember{localpart: chatLocalpart(names[i]), name: display}
		// Only into the chat account that is theirs (chatClaim): never the
		// bot's, or one another Drive account holds.
		if ok, err := s.chatClaim(ctx, id, m.localpart); err != nil {
			return err
		} else if !ok {
			s.log.Warn("chat: member left out, the chat name is not this account's", "org", orgID, "user", id, "localpart", m.localpart)
			continue
		}
		members = append(members, m)
		want[a.userID(m.localpart)] = true
	}
	for _, m := range members {
		if err := a.ensureUser(ctx, m); err != nil {
			return err
		}
	}
	for _, r := range []string{space, room} {
		if err := a.syncMembers(ctx, r, want); err != nil {
			return err
		}
	}
	_, err = s.st.DB.ExecContext(ctx, `UPDATE chat_orgs SET synced=?, members=? WHERE org_id=?`, now, chatMembersDigest(ids, names), orgID)
	return err
}

func (a *chatAdmin) createOrgRooms(ctx context.Context, orgName string) (space, room string, err error) {
	if orgName == "" {
		orgName = "Organization"
	}
	var r struct {
		RoomID string `json:"room_id"`
	}
	if _, err := a.call(ctx, "POST", "/_matrix/client/v3/createRoom", map[string]any{
		"name":                         orgName,
		"topic":                        "Your organization's workspace",
		"preset":                       "private_chat",
		"visibility":                   "private",
		"creation_content":             map[string]any{"type": "m.space"},
		"power_level_content_override": map[string]any{"events_default": 100, "invite": 100},
	}, &r); err != nil {
		return "", "", err
	}
	space = r.RoomID
	if _, err := a.call(ctx, "POST", "/_matrix/client/v3/createRoom", map[string]any{
		"name":       "general",
		"topic":      "Everyone in " + orgName,
		"preset":     "private_chat",
		"visibility": "private",
		"initial_state": []map[string]any{
			{"type": "m.room.encryption", "state_key": "", "content": map[string]any{"algorithm": "m.megolm.v1.aes-sha2"}},
			{"type": "m.room.history_visibility", "state_key": "", "content": map[string]any{"history_visibility": "shared"}},
			{"type": "m.space.parent", "state_key": space, "content": map[string]any{"via": []string{a.server}, "canonical": true}},
		},
		"power_level_content_override": map[string]any{"invite": 100, "kick": 100},
	}, &r); err != nil {
		return space, "", err
	}
	room = r.RoomID
	_, err = a.call(ctx, "PUT", "/_matrix/client/v3/rooms/"+url.PathEscape(space)+"/state/m.space.child/"+url.PathEscape(room),
		map[string]any{"via": []string{a.server}, "suggested": true, "order": "a"}, nil)
	return space, room, err
}

// ensureUser makes the chat account if it does not exist yet, and keeps its
// name the one Drive's Contacts show.
func (a *chatAdmin) ensureUser(ctx context.Context, m chatMember) error {
	path := "/_synapse/admin/v2/users/" + url.PathEscape(a.userID(m.localpart))
	var cur struct {
		DisplayName string `json:"displayname"`
	}
	status, err := a.call(ctx, "GET", path, nil, &cur, http.StatusOK, http.StatusNotFound)
	if err != nil || (status == http.StatusOK && cur.DisplayName == m.name) {
		return err
	}
	_, err = a.call(ctx, "PUT", path, map[string]any{"displayname": m.name}, nil, http.StatusOK, http.StatusCreated)
	return err
}

// chatName is the name a Drive user has in chat: the one Drive's Contacts
// show for them (org_contacts.go), so both list people the same way.
func (s *Server) chatName(ctx context.Context, userID string) (string, error) {
	var name string
	err := s.st.DB.QueryRowContext(ctx, `SELECT COALESCE(NULLIF(st.display_name,''), NULLIF(u.display_name,''), u.name)
		FROM users u
		LEFT JOIN addresses a ON a.user_id=u.id AND a.ord=(SELECT MIN(ord) FROM addresses WHERE user_id=u.id)
		LEFT JOIN address_settings st ON st.address_id=a.id
		WHERE u.id=?`, userID).Scan(&name)
	return name, err
}

// syncMembers joins everyone in want to the room and removes anyone else.
func (a *chatAdmin) syncMembers(ctx context.Context, room string, want map[string]bool) error {
	var cur struct {
		Members []string `json:"members"`
	}
	if _, err := a.call(ctx, "GET", "/_synapse/admin/v1/rooms/"+url.PathEscape(room)+"/members", nil, &cur); err != nil {
		return err
	}
	in := map[string]bool{}
	for _, m := range cur.Members {
		in[m] = true
		if !want[m] {
			if _, err := a.call(ctx, "POST", "/_matrix/client/v3/rooms/"+url.PathEscape(room)+"/kick",
				map[string]any{"user_id": m, "reason": "No longer in the organization"}, nil); err != nil {
				return err
			}
		}
	}
	for m := range want {
		if in[m] {
			continue
		}
		if _, err := a.call(ctx, "POST", "/_synapse/admin/v1/join/"+url.PathEscape(room), map[string]any{"user_id": m}, nil); err != nil {
			return err
		}
	}
	return nil
}
