package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Keeping the chat server in step with Drive (docs/chat.md, "Leaving").
//
// A chat account outlives the sign-in that opened it: Element holds its own
// access token, so ending someone's Drive sessions does not end their chat.
// ChatReconcile closes that gap. Every minute, through the chat server's
// admin API, it makes the chat server match what Drive holds:
//
//   - the chat account of a suspended account, or of a member their
//     organization disabled, is locked: every chat session of theirs stops
//     working at once, and nothing is lost if they come back (unlocked);
//   - the chat account of a deleted account is deactivated: signed out
//     everywhere, taken out of every room, and never signed in to again (the
//     name stays held in chat_names, so a new account with the same login
//     name does not get it);
//   - an organization whose members changed has its rooms synced again
//     (chatSyncOrg), so someone who left is out of them within the minute,
//     not at a colleague's next sign-in;
//   - the space and #general of a deleted organization are removed.
//
// It does nothing without the admin API (Config.ChatAdminURL and the rest).

const (
	chatNameActive      = 0
	chatNameLocked      = 1
	chatNameDeactivated = 2

	chatReconcileEvery = time.Minute
)

// RunChatReconcile runs ChatReconcile at an interval until ctx ends.
func (s *Server) RunChatReconcile(ctx context.Context, every time.Duration) {
	if s.chatAdmin() == nil {
		return
	}
	if every <= 0 {
		every = chatReconcileEvery
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if err := s.ChatReconcile(ctx); err != nil && ctx.Err() == nil {
			s.log.Warn("chat: not in step with Drive yet", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// ChatReconcile brings the chat server in step with Drive once. It goes on
// after a failure and returns the first one.
func (s *Server) ChatReconcile(ctx context.Context) error {
	a := s.chatAdmin()
	if a == nil {
		return nil
	}
	chatSyncMu.Lock()
	defer chatSyncMu.Unlock()
	var first error
	keep := func(err error) {
		if err != nil && first == nil {
			first = err
		}
	}
	keep(s.chatBackfillNames(ctx))
	keep(s.chatReconcileAccounts(ctx, a))
	keep(s.chatLockStrangers(ctx, a))
	keep(s.chatReconcileOrgs(ctx, a))
	keep(s.chatRemoveGoneOrgs(ctx, a))
	return first
}

// chatBackfillNames gives every Drive account its chat name, once per
// start, oldest account first: people who had a chat account before
// chat_names existed, and may be suspended or disabled already, are then
// locked like anyone else. Guests have no chat account.
func (s *Server) chatBackfillNames(ctx context.Context) error {
	s.chatBotMu.Lock()
	done := s.chatBackfilled
	s.chatBotMu.Unlock()
	if done {
		return nil
	}
	rows, err := s.st.DB.QueryContext(ctx, `SELECT id, name FROM users ORDER BY created, id`)
	if err != nil {
		return err
	}
	type user struct{ id, name string }
	var users []user
	for rows.Next() {
		var u user
		if err := rows.Scan(&u.id, &u.name); err != nil {
			rows.Close()
			return err
		}
		users = append(users, u)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, u := range users {
		if strings.HasPrefix(u.name, guestPrefix) || u.name == "deleted-"+u.id {
			continue
		}
		if _, err := s.chatClaim(ctx, u.id, chatLocalpart(u.name)); err != nil {
			return err
		}
	}
	s.chatBotMu.Lock()
	s.chatBackfilled = true
	s.chatBotMu.Unlock()
	return nil
}

// chatLockStrangers locks the chat accounts that are nobody's on Drive: ones
// of people deleted before chat names were kept, or made on the chat server
// some other way (company SSO that has since been turned off). Their
// sessions would otherwise go on for ever, with no Drive account to suspend.
// A lock loses nothing: an account whose name a Drive account holds, in use,
// is unlocked again here, so someone who gets a Drive account later is let
// back in. The chat server's admins are left alone.
//
// It only runs once every Drive account has its chat name (the backfill),
// and not at all with Config.ChatCompanySSO, where accounts without a Drive
// account are meant to be.
func (s *Server) chatLockStrangers(ctx context.Context, a *chatAdmin) error {
	s.chatBotMu.Lock()
	ready := s.chatBackfilled
	s.chatBotMu.Unlock()
	if !ready || s.cfg.ChatCompanySSO {
		return nil
	}
	var first error
	suffix := ":" + a.server
	for from, pages := "0", 0; from != "" && pages < 1000; pages++ {
		var page struct {
			Users []struct {
				Name        string `json:"name"`
				Admin       bool   `json:"admin"`
				Locked      bool   `json:"locked"`
				Deactivated bool   `json:"deactivated"`
			} `json:"users"`
			Next string `json:"next_token"`
		}
		if _, err := a.call(ctx, "GET", "/_synapse/admin/v2/users?guests=false&deactivated=false&locked=true&limit=100&from="+url.QueryEscape(from), nil, &page); err != nil {
			return err
		}
		for _, u := range page.Users {
			local, ok := strings.CutSuffix(strings.TrimPrefix(u.Name, "@"), suffix)
			if !ok || !strings.HasPrefix(u.Name, "@") || u.Admin || u.Deactivated {
				continue
			}
			var state int
			err := s.st.DB.QueryRowContext(ctx, `SELECT state FROM chat_names WHERE localpart=?`, local).Scan(&state)
			known := err == nil
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			var lock bool
			switch {
			case !known && !u.Locked:
				lock = true
			case known && state == chatNameActive && u.Locked:
				lock = false
			default:
				continue
			}
			if _, err := a.call(ctx, "PUT", "/_synapse/admin/v2/users/"+url.PathEscape(u.Name), map[string]any{"locked": lock}, nil, http.StatusOK, http.StatusCreated); err != nil {
				if first == nil {
					first = err
				}
				continue
			}
			s.log.Info("chat: account without a Drive account brought in step", "user", u.Name, "locked", lock)
		}
		from = page.Next
	}
	return first
}

// chatReconcileAccounts locks, unlocks and deactivates chat accounts.
func (s *Server) chatReconcileAccounts(ctx context.Context, a *chatAdmin) error {
	// Locked: suspended, or a member of an organization that disabled them
	// (and of none that has them enabled). Deactivated: the account is gone,
	// or was emptied and renamed by its organization (members.go).
	rows, err := s.st.DB.QueryContext(ctx, `SELECT n.localpart, n.state, u.id IS NULL, n.holder, COALESCE(u.name,''), COALESCE(u.suspended,0)<>0,
		EXISTS(SELECT 1 FROM org_members m WHERE m.user_id=n.holder AND m.state=0)
			AND NOT EXISTS(SELECT 1 FROM org_members m WHERE m.user_id=n.holder AND m.state=1)
		FROM chat_names n LEFT JOIN users u ON u.id=n.holder WHERE n.state<>?`, chatNameDeactivated)
	if err != nil {
		return err
	}
	type change struct {
		localpart string
		to        int
	}
	var changes []change
	for rows.Next() {
		var localpart, holder, name string
		var state int
		var gone, suspended, disabled bool
		if err := rows.Scan(&localpart, &state, &gone, &holder, &name, &suspended, &disabled); err != nil {
			rows.Close()
			return err
		}
		want := chatNameActive
		switch {
		case gone || name == "deleted-"+holder:
			want = chatNameDeactivated
		case suspended || disabled:
			want = chatNameLocked
		}
		if want != state {
			changes = append(changes, change{localpart, want})
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	var first error
	for _, ch := range changes {
		user := url.PathEscape(a.userID(ch.localpart))
		var err error
		switch ch.to {
		case chatNameDeactivated:
			// Signs every device out and takes the account out of its rooms.
			_, err = a.call(ctx, "POST", "/_synapse/admin/v1/deactivate/"+user, map[string]any{"erase": false}, nil, http.StatusOK, http.StatusNotFound)
		default:
			// An account Drive named but nobody opened yet does not exist
			// there (404): nothing to lock.
			var status int
			status, err = a.call(ctx, "GET", "/_synapse/admin/v2/users/"+user, nil, nil, http.StatusOK, http.StatusNotFound)
			if err == nil && status == http.StatusOK {
				_, err = a.call(ctx, "PUT", "/_synapse/admin/v2/users/"+user, map[string]any{"locked": ch.to == chatNameLocked}, nil, http.StatusOK, http.StatusCreated)
			}
		}
		if err != nil {
			if first == nil {
				first = err
			}
			continue
		}
		if _, err := s.st.DB.ExecContext(ctx, `UPDATE chat_names SET state=? WHERE localpart=?`, ch.to, ch.localpart); err != nil && first == nil {
			first = err
		}
		s.log.Info("chat: account brought in step with Drive", "localpart", ch.localpart, "state", ch.to)
	}
	return first
}

// chatOrgMembers lists the people an organization's rooms are for: its
// enabled members whose account is not suspended, guests left out.
func (s *Server) chatOrgMembers(ctx context.Context, orgID string) (ids, names []string, err error) {
	rows, err := s.st.DB.QueryContext(ctx, `SELECT u.id, u.name FROM org_members m JOIN users u ON u.id=m.user_id
		WHERE m.org_id=? AND m.state=1 AND u.suspended=0 ORDER BY u.name, u.id`, orgID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, nil, err
		}
		if strings.HasPrefix(name, guestPrefix) {
			continue // guests only see what is shared with them
		}
		ids = append(ids, id)
		names = append(names, name)
	}
	return ids, names, rows.Err()
}

// chatMembersDigest names a set of members, for chat_orgs.members.
func chatMembersDigest(ids, names []string) string {
	h := sha256.New()
	for i := range ids {
		h.Write([]byte(ids[i] + "\x00" + names[i] + "\n"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// chatReconcileOrgs syncs the rooms of every organization whose members are
// no longer the ones its rooms were last synced for.
func (s *Server) chatReconcileOrgs(ctx context.Context, a *chatAdmin) error {
	rows, err := s.st.DB.QueryContext(ctx, `SELECT org_id, members FROM chat_orgs ORDER BY org_id`)
	if err != nil {
		return err
	}
	type org struct{ id, members string }
	var orgs []org
	for rows.Next() {
		var o org
		if err := rows.Scan(&o.id, &o.members); err != nil {
			rows.Close()
			return err
		}
		orgs = append(orgs, o)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	var first error
	for _, o := range orgs {
		ids, names, err := s.chatOrgMembers(ctx, o.id)
		if err == nil && chatMembersDigest(ids, names) != o.members {
			err = s.chatSyncOrg(ctx, a, o.id, true)
		}
		if err != nil && first == nil {
			first = err
		}
	}
	return first
}

// chatRemoveGoneOrgs removes the rooms of organizations that no longer
// exist from the chat server: everyone is taken out, the history is purged,
// and the room cannot be joined again.
func (s *Server) chatRemoveGoneOrgs(ctx context.Context, a *chatAdmin) error {
	rows, err := s.st.DB.QueryContext(ctx, `SELECT room_id FROM chat_org_rooms WHERE org_id NOT IN (SELECT id FROM organizations) ORDER BY room_id`)
	if err != nil {
		return err
	}
	var rooms []string
	for rows.Next() {
		var r string
		if err := rows.Scan(&r); err != nil {
			rows.Close()
			return err
		}
		rooms = append(rooms, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	var first error
	for _, r := range rooms {
		_, err := a.call(ctx, "DELETE", "/_synapse/admin/v2/rooms/"+url.PathEscape(r), map[string]any{"block": true, "purge": true}, nil,
			http.StatusOK, http.StatusNotFound)
		if err == nil {
			_, err = s.st.DB.ExecContext(ctx, `DELETE FROM chat_org_rooms WHERE room_id=?`, r)
		}
		if err != nil && first == nil {
			first = err
		}
	}
	return first
}

// chatRecordOrgRooms remembers the rooms made for an organization.
func chatRecordOrgRooms(ctx context.Context, db *sql.DB, orgID string, rooms ...string) error {
	for _, r := range rooms {
		if _, err := db.ExecContext(ctx, `INSERT INTO chat_org_rooms(room_id,org_id) VALUES(?,?) ON CONFLICT(room_id) DO NOTHING`, r, orgID); err != nil {
			return err
		}
	}
	return nil
}
