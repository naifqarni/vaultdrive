package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/calrecur"
)

// BusyEvent is one calendar event as busy times and device reminders read
// it: its times, repetition and the reminders on the event itself.
type BusyEvent struct {
	ID            string
	Event         calrecur.Event
	Notifications sql.NullString
}

const busyEventCols = `id, uid, start_time, end_time, start_timezone, end_timezone, full_day,
		COALESCE(rrule,''), recurrence_id, exdates, notifications`

// CalendarEventsInWindow returns the events of a calendar that may have an
// occurrence starting in [lo, hi): those starting before hi whose series
// (series_end, NULL for one that repeats forever; end_time for a single
// event) ends at or after lo, and the single edits replacing an occurrence
// in the window (so that the series' occurrence is dropped even when the
// edit moved it elsewhere).
func CalendarEventsInWindow(ctx context.Context, q Querier, calendarID string, lo, hi int64) ([]BusyEvent, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+busyEventCols+` FROM calendar_events
		WHERE calendar_id=?1 AND (
			(start_time < ?3 AND COALESCE(series_end, CASE WHEN COALESCE(rrule,'')='' THEN end_time END, ?2) >= ?2)
			OR (recurrence_id IS NOT NULL AND recurrence_id >= ?2 AND recurrence_id < ?3))
		ORDER BY start_time, id`, calendarID, lo, hi)
	if err != nil {
		return nil, err
	}
	return scanBusyEvents(rows)
}

// CalendarEventsWithUIDs returns the events of a calendar with these UIDs:
// series and their single edits.
func CalendarEventsWithUIDs(ctx context.Context, q Querier, calendarID string, uids []string) ([]BusyEvent, error) {
	if len(uids) == 0 {
		return nil, nil
	}
	args := []any{calendarID}
	for _, u := range uids {
		args = append(args, u)
	}
	rows, err := q.QueryContext(ctx, `SELECT `+busyEventCols+` FROM calendar_events
		WHERE calendar_id=? AND uid IN (?`+strings.Repeat(",?", len(uids)-1)+`) ORDER BY start_time, id`, args...)
	if err != nil {
		return nil, err
	}
	return scanBusyEvents(rows)
}

func scanBusyEvents(rows *sql.Rows) ([]BusyEvent, error) {
	defer rows.Close()
	out := []BusyEvent{}
	for rows.Next() {
		var e BusyEvent
		var fullDay int
		var recurrenceID sql.NullInt64
		var exdates string
		if err := rows.Scan(&e.ID, &e.Event.UID, &e.Event.StartTime, &e.Event.EndTime, &e.Event.StartTZ, &e.Event.EndTZ,
			&fullDay, &e.Event.RRule, &recurrenceID, &exdates, &e.Notifications); err != nil {
			return nil, err
		}
		e.Event.FullDay = fullDay != 0
		if recurrenceID.Valid {
			e.Event.RecurrenceID = &recurrenceID.Int64
		}
		// A malformed list excludes nothing.
		_ = json.Unmarshal([]byte(exdates), &e.Event.Exdates)
		out = append(out, e)
	}
	return out, rows.Err()
}

// BusyCalendars lists the personal calendars a user owns and marked as
// making them busy (MakesUserBusy on any of their members' settings).
func BusyCalendars(ctx context.Context, q Querier, userID string) ([]string, error) {
	return strings1(ctx, q, `SELECT DISTINCT c.id FROM calendars c
		JOIN calendar_members m ON m.calendar_id=c.id AND m.user_id=?1
		JOIN calendar_settings cs ON cs.member_id=m.id
		WHERE c.owner_user_id=?1 AND c.type=0 AND cs.makes_user_busy=1 ORDER BY c.id`, userID)
}

// MemberDefaultNotifications returns a member's default reminders for
// part-day and full-day events, and false when they have no settings row.
func MemberDefaultNotifications(ctx context.Context, q Querier, memberID string) (partDay, fullDay string, ok bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT default_part_day_notifications, default_full_day_notifications
		FROM calendar_settings WHERE member_id=?`, memberID).Scan(&partDay, &fullDay)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	return partDay, fullDay, err == nil, err
}

// AlarmMember is a calendar member as device reminders need them: default
// reminders (not Valid without a settings row) and account calendar
// settings (JSON, not Valid without a row).
type AlarmMember struct {
	ID, UserID       string
	PartDay, FullDay sql.NullString
	UserSettings     sql.NullString
}

// AlarmMembers reads the members of a calendar holding any of the perm
// bits (only memberID when it is not ""), by ID.
func AlarmMembers(ctx context.Context, q Querier, calendarID string, perm int, memberID string) ([]AlarmMember, error) {
	where, args := "", []any{calendarID, perm}
	if memberID != "" {
		where, args = " AND m.id=?", append(args, memberID)
	}
	rows, err := q.QueryContext(ctx, `SELECT m.id, m.user_id, cs.default_part_day_notifications, cs.default_full_day_notifications, us.settings
		FROM calendar_members m
		LEFT JOIN calendar_settings cs ON cs.member_id=m.id
		LEFT JOIN calendar_user_settings us ON us.user_id=m.user_id
		WHERE m.calendar_id=? AND m.permissions & ? <> 0`+where+` ORDER BY m.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AlarmMember{}
	for rows.Next() {
		var m AlarmMember
		if err := rows.Scan(&m.ID, &m.UserID, &m.PartDay, &m.FullDay, &m.UserSettings); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// PersonalNotificationsByMember returns the reminders members set on these
// events (their personal parts), by member and event ID.
func PersonalNotificationsByMember(ctx context.Context, q Querier, eventIDs []string) (map[string]map[string]sql.NullString, error) {
	out := map[string]map[string]sql.NullString{}
	const chunk = 200
	for len(eventIDs) > 0 {
		ids := eventIDs[:min(chunk, len(eventIDs))]
		eventIDs = eventIDs[len(ids):]
		args := make([]any, len(ids))
		for i, id := range ids {
			args[i] = id
		}
		if err := func() error {
			rows, err := q.QueryContext(ctx, `SELECT p.member_id, p.event_id, p.notifications FROM calendar_event_personal p
				WHERE p.event_id IN (?`+strings.Repeat(",?", len(ids)-1)+`)`, args...)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var member, id string
				var n sql.NullString
				if err := rows.Scan(&member, &id, &n); err != nil {
					return err
				}
				if out[member] == nil {
					out[member] = map[string]sql.NullString{}
				}
				out[member][id] = n
			}
			return rows.Err()
		}(); err != nil {
			return nil, err
		}
	}
	return out, nil
}
