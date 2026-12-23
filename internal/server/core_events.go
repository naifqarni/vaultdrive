package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Account-level (core) events, served on core/v4, v5 and v6 events.
//
// Drive changes travel on the per-volume streams. The core stream tells a
// user two things (docs/server-behavior.md 5.11):
//
//   - their User object or used space changed: the response then carries
//     User, UsedSpace, UsedDriveSpace and ProductUsedSpace, which Windows uses
//     for its quota display;
//   - they gained or lost access to a share: the response then carries
//     DriveShareRefresh {Action: 2}, which makes the SDK and Android reload
//     the shared-with-me list.
//
// The fields are flat on the response, as in Proton's core events. Several
// events in one page are folded into one response.

const (
	userEventUser  = 1 // the User object or used space changed
	userEventShare = 2 // access to a share was gained, lost or changed
	userEventOrg   = 3 // the organization or its members changed
	// userEventContacts = 4 is in contact_groups.go.

	coreEventsPage  = 100
	refreshAll      = 255 // core Refresh bitmask: reload everything
	refreshContacts = 2   // core Refresh bit: reload contacts
)

// addUserEvent records an account-level event for a user.
func addUserEvent(q querier, userID string, kind int) error {
	return addUserEventTarget(q, userID, kind, "")
}

// addUserEventTarget records an account-level event about one object.
func addUserEventTarget(q querier, userID string, kind int, target string) error {
	if userID == "" {
		return nil
	}
	// Readers page by event ID, so one user's events commit in ID order.
	if err := store.Lock(q, "user_events:"+userID); err != nil {
		return err
	}
	_, err := q.Exec(`INSERT INTO user_events(user_id,kind,target,created) VALUES(?,?,?,?)`, userID, kind, target, store.Now())
	return err
}

// notifyShareMembers records a share-access event for every member of the
// shares selected by where (a condition on the shares table, aliased s).
func notifyShareMembers(q querier, where string, args ...any) error {
	return notifyUsers(q, `SELECT DISTINCT m.user_id FROM members m JOIN shares s ON s.id=m.share_id WHERE `+where, args...)
}

// notifyInvitees does the same for the people with a pending invitation to
// those shares, whose lists show the invitation.
func notifyInvitees(q querier, where string, args ...any) error {
	return notifyUsers(q, `SELECT DISTINCT i.invitee_user_id FROM invitations i JOIN shares s ON s.id=i.share_id WHERE `+where, args...)
}

// notifyUsers records a share-access event for each user the query selects.
func notifyUsers(q querier, query string, args ...any) error {
	rows, err := q.Query(query, args...)
	if err != nil {
		return err
	}
	var users []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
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
		if err := addUserEvent(q, u, userEventShare); err != nil {
			return err
		}
	}
	return nil
}

// notifySharedItemMembers tells the members of the shares on a link that it
// left or came back to their Shared with me: trashing a shared item hides
// it from them, restoring it shows it again. Their apps reload that list
// on DriveShareRefresh; they do not follow the owner's volume events.
func notifySharedItemMembers(q querier, volumeID, linkID string) error {
	return notifyShareMembers(q, `s.volume_id=? AND s.link_id=? AND s.type<>1`, volumeID, linkID)
}

// latestUserEvent is the newest core event ID of a user, as clients store it.
func (s *Server) latestUserEvent(userID string) (string, error) {
	var id int64
	err := s.st.DB.QueryRow(`SELECT COALESCE(MAX(id),0) FROM user_events WHERE user_id=?`, userID).Scan(&id)
	return strconv.FormatInt(id, 10), err
}

// checkUserChanged compares the User object with the one last announced and
// records a user event when it differs. Used space changes through uploads,
// deletes, copies and restores, and account settings change the User object;
// comparing here catches all of them without hooking every write.
func (s *Server) checkUserChanged(q store.Q, userID string) error {
	u, err := s.userJSON(q, userID)
	if err != nil {
		return err
	}
	b, err := json.Marshal(u) // map keys are sorted, so this is stable
	if err != nil {
		return err
	}
	sum := sha256.Sum256(b)
	hash := hex.EncodeToString(sum[:])
	// Most polls find nothing changed: answer those with a read, since a
	// transaction takes the database's write lock and every poll would
	// queue behind every write.
	var seen string
	if err := q.QueryRow(`SELECT hash FROM user_snapshots WHERE user_id=?`, userID).Scan(&seen); err == nil && seen == hash {
		return nil
	}
	return s.st.TxContext(store.WithLocks(context.WithoutCancel(q.Context()), "user:"+userID), func(tx *sql.Tx) error {
		var old string
		err := tx.QueryRow(`SELECT hash FROM user_snapshots WHERE user_id=?`, userID).Scan(&old)
		if errors.Is(err, sql.ErrNoRows) {
			// First look: the client fetched the user when it signed in.
			_, err = tx.Exec(`INSERT INTO user_snapshots(user_id,hash) VALUES(?,?)`, userID, hash)
			return err
		}
		if err != nil || old == hash {
			return err
		}
		if _, err := tx.Exec(`UPDATE user_snapshots SET hash=? WHERE user_id=?`, hash, userID); err != nil {
			return err
		}
		return addUserEvent(tx, userID, userEventUser)
	})
}

func (s *Server) coreLatestEvent(c *ctx) (J, error) {
	if err := s.checkUserChanged(c.db(), c.userID); err != nil {
		return nil, err
	}
	id, err := s.latestUserEvent(c.userID)
	if err != nil {
		return nil, err
	}
	return J{"EventID": id}, nil
}

func (s *Server) coreEvents(c *ctx) (J, error) {
	latest, err := s.latestUserEvent(c.userID)
	if err != nil {
		return nil, err
	}
	since, perr := strconv.ParseInt(strings.TrimSpace(c.r.PathValue("id")), 10, 64)
	// The newest event of this user, not of the server: compared with the
	// server-wide counter, a cursor would tell any user how much every
	// other tenant is doing.
	newest, _ := strconv.ParseInt(latest, 10, 64)
	if perr != nil || since < 0 || since > newest {
		// A cursor this server never issued: the client reloads everything.
		return J{"EventID": latest, "More": 0, "Refresh": refreshAll}, nil
	}
	if err := s.checkUserChanged(c.db(), c.userID); err != nil {
		return nil, err
	}
	rows, err := c.db().Query(`SELECT id, kind, target FROM user_events WHERE user_id=? AND id>? ORDER BY id LIMIT ?`,
		c.userID, since, coreEventsPage+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	last, n, more := since, 0, 0
	kinds := map[int]bool{}
	var groups []string
	calTargets := map[int][]string{}
	for rows.Next() {
		var id int64
		var kind int
		var target string
		if err := rows.Scan(&id, &kind, &target); err != nil {
			return nil, err
		}
		if n == coreEventsPage {
			more = 1
			break
		}
		n++
		last = id
		kinds[kind] = true
		if kind == userEventContacts && target != "" {
			groups = append(groups, target)
		}
		if kind >= userEventCalendar && kind <= userEventCalendarUserSettings {
			calTargets[kind] = append(calTargets[kind], target)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	// Retention deleted events after this cursor (retention.go): reload
	// everything. Read after the page, so a deletion meanwhile is noticed.
	if floor, err := eventFloor(s.st.DB, coreSyncLog.prefix, c.userID); err != nil {
		return nil, err
	} else if since < floor {
		return J{"EventID": latest, "More": 0, "Refresh": refreshAll}, nil
	}
	res := J{"EventID": strconv.FormatInt(last, 10), "More": more, "Refresh": 0}
	if kinds[userEventUser] {
		u, err := s.userJSON(c.db(), c.userID)
		if err != nil {
			return nil, err
		}
		res["User"] = u
		res["UsedSpace"] = u["UsedSpace"]
		res["UsedDriveSpace"] = u["UsedDriveSpace"]
		res["ProductUsedSpace"] = u["ProductUsedSpace"]
	}
	if kinds[userEventOrg] && s.planEnabled() {
		o, err := s.organizationJSON(c.db(), c.userID)
		if err != nil {
			return nil, err
		}
		res["Organization"] = o
	}
	if kinds[userEventShare] {
		res["DriveShareRefresh"] = J{"Action": 2}
	}
	if kinds[userEventContacts] {
		// The apps reload contacts and contact emails, and update the
		// contact groups named (contact_groups.go).
		res["Refresh"] = refreshContacts
		labels, err := s.contactGroupEvents(c.db(), c.userID, groups)
		if err != nil {
			return nil, err
		}
		if len(labels) > 0 {
			res["Labels"] = labels
		}
	}
	if len(calTargets) > 0 {
		if err := s.calendarCoreEvents(c.db(), c.userID, calTargets, res); err != nil {
			return nil, err
		}
	}
	return res, nil
}
