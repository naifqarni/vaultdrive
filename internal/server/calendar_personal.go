package server

import (
	"database/sql"
	"errors"
	"strings"
)

// An event's personal part, its reminders (Notifications) and colour, is
// each member's own, as in Proton: on a shared calendar, what one person
// sets for an event, with the personal part or in the events/sync that
// creates or edits it, changes it for them alone. The parts are kept in
// calendar_event_personal, one row per member who set one. A member without
// a row sees the event's own columns, which only events written before the
// table hold (store migration 20261211083240).

func init() {
	calendarDeleteHooks = append(calendarDeleteHooks, func(q dbQuerier, calendarID string) error {
		_, err := q.Exec(`DELETE FROM calendar_event_personal WHERE calendar_id=?`, calendarID)
		return err
	})
	calendarMemberDeleteHooks = append(calendarMemberDeleteHooks, func(q dbQuerier, memberID string) error {
		_, err := q.Exec(`DELETE FROM calendar_event_personal WHERE member_id=?`, memberID)
		return err
	})
}

// personalPart is one member's reminders and colour for an event.
type personalPart struct{ Notifications, Color sql.NullString }

// personalParts returns the parts a user set for some events, by event ID.
func personalParts(q querier, userID string, eventIDs []string) (map[string]personalPart, error) {
	out := map[string]personalPart{}
	const chunk = 200
	for len(eventIDs) > 0 {
		ids := eventIDs[:min(chunk, len(eventIDs))]
		eventIDs = eventIDs[len(ids):]
		args := []any{userID}
		for _, id := range ids {
			args = append(args, id)
		}
		rows, err := q.Query(`SELECT p.event_id, p.notifications, p.color FROM calendar_event_personal p
			JOIN calendar_members m ON m.id=p.member_id
			WHERE m.user_id=? AND p.event_id IN (?`+strings.Repeat(",?", len(ids)-1)+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			var p personalPart
			if err := rows.Scan(&id, &p.Notifications, &p.Color); err != nil {
				rows.Close()
				return nil, err
			}
			out[id] = p
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// personalizeEvents puts the user's own reminders and colour in events, as
// they are about to be shown to that user.
func personalizeEvents(q querier, userID string, events ...*calEvent) error {
	ids := make([]string, len(events))
	for i, e := range events {
		ids[i] = e.ID
	}
	parts, err := personalParts(q, userID, ids)
	if err != nil {
		return err
	}
	for _, e := range events {
		if p, ok := parts[e.ID]; ok {
			e.Notifications, e.Color = p.Notifications, p.Color
		}
	}
	return nil
}

// savePersonalPart sets a member's reminders, colour or both for an event
// (e as stored, not personalized). What is not set stays as the member saw
// it.
func savePersonalPart(q querier, m *calMember, e *calEvent, setN bool, notif sql.NullString, setC bool, color sql.NullString) error {
	if !setN && !setC {
		return nil
	}
	cur := personalPart{e.Notifications, e.Color}
	err := q.QueryRow(`SELECT notifications, color FROM calendar_event_personal WHERE event_id=? AND member_id=?`,
		e.ID, m.ID).Scan(&cur.Notifications, &cur.Color)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if setN {
		cur.Notifications = notif
	}
	if setC {
		cur.Color = color
	}
	_, err = q.Exec(`INSERT INTO calendar_event_personal(event_id,member_id,calendar_id,notifications,color) VALUES(?,?,?,?,?)
		ON CONFLICT(event_id,member_id) DO UPDATE SET notifications=excluded.notifications, color=excluded.color`,
		e.ID, m.ID, m.CalendarID, cur.Notifications, cur.Color)
	return err
}

// deletePersonalParts removes every member's part of a deleted event.
func deletePersonalParts(q querier, eventID string) error {
	_, err := q.Exec(`DELETE FROM calendar_event_personal WHERE event_id=?`, eventID)
	return err
}
