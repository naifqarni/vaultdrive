package server

import (
	"context"
	"database/sql"
	"errors"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// An event's personal part, its reminders (Notifications) and colour, is
// each member's own, as in Proton: on a shared calendar, what one person
// sets for an event, with the personal part or in the events/sync that
// creates or edits it, changes it for them alone. The parts are kept in
// calendar_event_personal, one row per member who set one. A member without
// a row sees the event's own columns, which only events written before the
// table hold (store migration 20261211083240).

func init() {
	calendarDeleteHooks = append(calendarDeleteHooks, func(cx context.Context, q dbQuerier, calendarID string) error {
		return store.DeletePersonalParts(cx, q, "calendar_id", calendarID)
	})
	calendarMemberDeleteHooks = append(calendarMemberDeleteHooks, func(cx context.Context, q dbQuerier, memberID string) error {
		return store.DeletePersonalParts(cx, q, "member_id", memberID)
	})
}

// personalPart is one member's reminders and colour for an event.
type personalPart = store.PersonalPart

// personalizeEvents puts the user's own reminders and colour in events, as
// they are about to be shown to that user.
func personalizeEvents(cx context.Context, q store.Querier, userID string, events ...*calEvent) error {
	ids := make([]string, len(events))
	for i, e := range events {
		ids[i] = e.ID
	}
	parts, err := store.UserPersonalParts(cx, q, userID, ids)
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
func savePersonalPart(cx context.Context, q store.Querier, m *calMember, e *calEvent, setN bool, notif sql.NullString, setC bool, color sql.NullString) error {
	if !setN && !setC {
		return nil
	}
	cur, err := store.GetPersonalPart(cx, q, e.ID, m.ID)
	if errors.Is(err, store.ErrNotFound) {
		cur, err = personalPart{Notifications: e.Notifications, Color: e.Color}, nil
	}
	if err != nil {
		return err
	}
	if setN {
		cur.Notifications = notif
	}
	if setC {
		cur.Color = color
	}
	return store.PutPersonalPart(cx, q, e.ID, m.ID, m.CalendarID, cur)
}

// deletePersonalParts removes every member's part of a deleted event.
func deletePersonalParts(cx context.Context, q store.Querier, eventID string) error {
	return store.DeletePersonalParts(cx, q, "event_id", eventID)
}
