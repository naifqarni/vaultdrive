package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Proton Calendar (docs/calendar.md).
//
// The routes are split by owner so that work on them can go on in parallel:
//
//   - calendar_core.go: calendars, keys, passphrases, the owner's member,
//     calendar and user settings, bootstrap, time zones.
//   - calendar_events.go: encrypted events (list, get, count, ids, sync),
//     recurrence, the per-calendar event loop (modelevents) and the
//     calendar/v6 account event loop.
//   - calendar_collab.go: sharing (members, invitations), attendees and
//     invites, public links, subscriptions, busy schedules, alarms.
//
// This file holds what they share: permission bits, the member check, the
// JSON of a member, and the two event loops' writers.

// Calendar permission bits (CALENDAR_PERMISSIONS in the web client).
const (
	calPermSuperOwner     = 1
	calPermOwner          = 2
	calPermAdmin          = 4
	calPermReadMemberList = 8
	calPermWrite          = 16
	calPermRead           = 32
	calPermAvailability   = 64

	// calPermOwns is MEMBER_PERMISSIONS.OWNS, the owner's member.
	calPermOwns = calPermSuperOwner | calPermOwner | calPermAdmin | calPermReadMemberList | calPermWrite | calPermRead | calPermAvailability
)

// Calendar flags (CALENDAR_FLAGS), on members and passphrases.
const (
	calFlagActive           = 1
	calFlagUpdatePassphrase = 2
	calFlagResetNeeded      = 4
	calFlagIncompleteSetup  = 8
	calFlagLostAccess       = 16
)

// Calendar key flags (CalendarKeyFlags).
const (
	calKeyInactive = 0
	calKeyActive   = 1
	calKeyPrimary  = 2
)

// Event actions (EVENT_ACTIONS), in both event loops.
const (
	calActionDelete = 0
	calActionCreate = 1
	calActionUpdate = 2
)

// Kinds of entries in a calendar's own event loop (calendar_model_events).
const (
	calModelEvent        = 1 // CalendarEvents
	calModelKey          = 2 // CalendarKeys
	calModelSettings     = 3 // CalendarSettings (one member's)
	calModelAlarm        = 4 // CalendarAlarms
	calModelURL          = 5 // CalendarURL
	calModelSubscription = 6 // CalendarSubscriptions
)

// Kinds of account events (user_events) about calendars. Their target is
// "<action>:<id>" (calendarUserEventTarget).
const (
	userEventCalendar             = 10 // Calendars: a calendar the user has
	userEventCalendarMember       = 11 // CalendarMembers: a member of one
	userEventCalendarUserSettings = 12 // CalendarUserSettings
)

// errCalendarNotFound answers any call about a calendar the caller has no
// member in, including one just deleted, with Proton's code for a missing
// calendar (2501, HTTP 422). The apps poll each calendar's model event loop
// silently and stop it on any 4xx, so the last poll after a deletion ends
// the loop without a message.
var errCalendarNotFound = errf(http.StatusUnprocessableEntity, codeNotExists, "Calendar does not exist")

// errCalendarPermission answers a member who lacks the right for a write.
var errCalendarPermission = errf(http.StatusUnprocessableEntity, codeNotAllowed, "Insufficient permissions")

func (s *Server) calendarRoutes() {
	s.calendarCoreRoutes()
	s.calendarEventRoutes()
	s.calendarCollabRoutes()
}

// calMember is one row of calendar_members.
type calMember struct {
	ID, CalendarID, UserID, AddressID, Email string
	Permissions                              int
	Name, Description, Color                 string
	Display, Priority, Flags                 int
}

const calMemberCols = `id, calendar_id, user_id, address_id, email, permissions, name, description, color, display, priority, flags`

func scanCalMember(row interface{ Scan(...any) error }) (*calMember, error) {
	var m calMember
	err := row.Scan(&m.ID, &m.CalendarID, &m.UserID, &m.AddressID, &m.Email, &m.Permissions,
		&m.Name, &m.Description, &m.Color, &m.Display, &m.Priority, &m.Flags)
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// calendarMember returns the signed-in user's member of a calendar. A user
// with no member there gets errCalendarNotFound, as if the calendar did not exist;
// one whose member lacks any bit of perm gets errCalendarPermission. A user
// with several members (two of their addresses) gets the one with the most
// rights.
func (c *ctx) calendarMember(q querier, calendarID string, perm int) (*calMember, error) {
	m, err := scanCalMember(q.QueryRow(`SELECT `+calMemberCols+` FROM calendar_members
		WHERE calendar_id=? AND user_id=? ORDER BY permissions DESC LIMIT 1`, calendarID, c.userID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errCalendarNotFound
	}
	if err != nil {
		return nil, err
	}
	if m.Permissions&perm != perm {
		return nil, errCalendarPermission
	}
	return m, nil
}

// calendarMembers lists the members of a calendar, oldest first.
func calendarMembers(q querier, calendarID string) ([]*calMember, error) {
	rows, err := q.Query(`SELECT `+calMemberCols+` FROM calendar_members WHERE calendar_id=? ORDER BY created, id`, calendarID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*calMember
	for rows.Next() {
		m, err := scanCalMember(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// calendarMemberJSON is a member as the client reads it (CalendarMember).
func calendarMemberJSON(m *calMember) J {
	return J{
		"ID": m.ID, "CalendarID": m.CalendarID, "AddressID": m.AddressID, "Email": m.Email,
		"Permissions": m.Permissions, "Name": m.Name, "Description": m.Description, "Color": m.Color,
		"Display": m.Display, "Priority": m.Priority, "Flags": m.Flags,
	}
}

// addCalendarModelEvent records a change in a calendar's own event loop
// (calendar/v1/{calendarID}/modelevents). memberID, when not empty, limits
// the entry to that member (their settings, personal part or alarms).
func addCalendarModelEvent(q querier, calendarID string, kind int, objectID string, action int, memberID string) error {
	// Readers page by ID, so one calendar's entries commit in ID order.
	if err := store.Lock(q, "calendar_events:"+calendarID); err != nil {
		return err
	}
	_, err := q.Exec(`INSERT INTO calendar_model_events(calendar_id,kind,object_id,action,member_id,created) VALUES(?,?,?,?,?,?)`,
		calendarID, kind, objectID, action, memberID, store.Now())
	return err
}

// calendarUserEventTarget is the target of a calendar account event.
func calendarUserEventTarget(action int, id string) string { return strconv.Itoa(action) + ":" + id }

// addCalendarUserEvent records an account event about a calendar, one of
// its members, or the Calendar user settings (userEventCalendar...).
func addCalendarUserEvent(q querier, userID string, kind, action int, id string) error {
	return addUserEventTarget(q, userID, kind, calendarUserEventTarget(action, id))
}

// notifyCalendarUsers records an account event for every user with a
// member in the calendar.
func notifyCalendarUsers(q querier, calendarID string, kind, action int, id string) error {
	rows, err := q.Query(`SELECT DISTINCT user_id FROM calendar_members WHERE calendar_id=?`, calendarID)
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
		if err := addCalendarUserEvent(q, u, kind, action, id); err != nil {
			return err
		}
	}
	return nil
}

// calendarEventHook describes one event written by events/sync, for the
// attendee and invitation code (calendar_collab.go). Raw is the Event object
// of the sync request as the client sent it.
type calendarEventHook struct {
	CalendarID, EventID, SharedEventID, UID, MemberID string
	Created                                           bool
	Raw                                               json.RawMessage
}

// calendarSyncHooks let calendar_collab.go act inside the events/sync
// transaction. A nil hook does nothing.
var calendarSyncHooks struct {
	// onEventSaved runs after an event was created or updated.
	onEventSaved func(c *ctx, q querier, ev calendarEventHook) error
	// onAttendeesAdded runs when the Event named AddedProtonAttendees or
	// RemovedAttendeeAddresses.
	onAttendeesAdded func(c *ctx, q querier, ev calendarEventHook) error
	// onEventDeleted runs before an event is deleted.
	onEventDeleted func(c *ctx, q querier, ev calendarEventHook) error
	// eventJSON adds fields to an event's JSON, such as AttendeesInfo.
	eventJSON func(q querier, eventID string, out J) error
}

// calendarCoreEvents adds the calendar fields of an account event page
// (core/v4, v5 events): Calendars [{ID, Action, Calendar}], CalendarMembers
// [{ID, Action, Member}] and CalendarUserSettings. targets holds the
// targets of the page's calendar events by kind, oldest first. Each object
// is described as it is now, once: an object that is gone, or no longer the
// user's, is reported deleted.
func (s *Server) calendarCoreEvents(q querier, userID string, targets map[int][]string, res J) error {
	latest := func(list []string) (ids []string, actions map[string]int) {
		actions = map[string]int{}
		for _, t := range list {
			a, id, ok := strings.Cut(t, ":")
			if !ok {
				continue
			}
			n, _ := strconv.Atoi(a)
			if _, seen := actions[id]; !seen {
				ids = append(ids, id)
			} else if actions[id] == calActionCreate && n == calActionUpdate {
				n = calActionCreate // still new to the client
			}
			actions[id] = n
		}
		return ids, actions
	}
	if list := targets[userEventCalendar]; len(list) > 0 {
		ids, actions := latest(list)
		out := []J{}
		for _, id := range ids {
			cal, err := s.calendarJSON(q, userID, id)
			if errors.Is(err, errNotFound) || actions[id] == calActionDelete {
				out = append(out, J{"ID": id, "Action": calActionDelete})
				continue
			}
			if err != nil {
				return err
			}
			out = append(out, J{"ID": id, "Action": actions[id], "Calendar": cal})
		}
		res["Calendars"] = out
	}
	if list := targets[userEventCalendarMember]; len(list) > 0 {
		ids, actions := latest(list)
		out := []J{}
		for _, id := range ids {
			m, err := scanCalMember(q.QueryRow(`SELECT `+calMemberCols+` FROM calendar_members WHERE id=?`, id))
			if errors.Is(err, sql.ErrNoRows) || (err == nil && m.UserID != userID) || actions[id] == calActionDelete {
				out = append(out, J{"ID": id, "Action": calActionDelete})
				continue
			}
			if err != nil {
				return err
			}
			out = append(out, J{"ID": id, "Action": actions[id], "Member": calendarMemberJSON(m)})
		}
		res["CalendarMembers"] = out
	}
	if len(targets[userEventCalendarUserSettings]) > 0 {
		set, err := calendarUserSettingsJSON(q, userID)
		if err != nil {
			return err
		}
		res["CalendarUserSettings"] = set
	}
	return nil
}
