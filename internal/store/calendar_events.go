package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// Calendar events: each event's times (to answer window queries) and its
// cards, which the clients encrypt and sign; and the calendar's own event
// loop (calendar_model_events).

// CalendarEvent is one row of calendar_events.
type CalendarEvent struct {
	ID, CalendarID, SharedEventID, UID, Author           string
	Permissions, IsOrganizer, IsProtonProtonInvite       int
	IsPersonalSingleEdit                                 int
	StartTime                                            int64
	StartTimezone                                        string
	EndTime                                              int64
	EndTimezone                                          string
	FullDay                                              int
	RRule                                                sql.NullString
	RecurrenceID                                         sql.NullInt64
	Exdates                                              string
	SeriesEnd                                            sql.NullInt64
	CalendarKeyPacket, SharedKeyPacket, AddressKeyPacket sql.NullString
	AddressID, Color, Notifications                      sql.NullString
	CalendarCards, SharedCards, AttendeesCards           string
	CreateTime, ModifyTime                               int64
}

const calEventCols = `id, calendar_id, shared_event_id, uid, author, permissions, is_organizer, is_proton_proton_invite,
	is_personal_single_edit, start_time, start_timezone, end_time, end_timezone, full_day, rrule, recurrence_id, exdates,
	series_end, calendar_key_packet, shared_key_packet, address_key_packet, address_id, color, notifications,
	calendar_cards, shared_cards, attendees_cards, create_time, modify_time`

func scanCalendarEvent(row interface{ Scan(...any) error }) (*CalendarEvent, error) {
	var e CalendarEvent
	err := row.Scan(&e.ID, &e.CalendarID, &e.SharedEventID, &e.UID, &e.Author, &e.Permissions, &e.IsOrganizer,
		&e.IsProtonProtonInvite, &e.IsPersonalSingleEdit, &e.StartTime, &e.StartTimezone, &e.EndTime, &e.EndTimezone,
		&e.FullDay, &e.RRule, &e.RecurrenceID, &e.Exdates, &e.SeriesEnd, &e.CalendarKeyPacket, &e.SharedKeyPacket,
		&e.AddressKeyPacket, &e.AddressID, &e.Color, &e.Notifications, &e.CalendarCards, &e.SharedCards,
		&e.AttendeesCards, &e.CreateTime, &e.ModifyTime)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}

func calendarEventList(ctx context.Context, q Querier, query string, args ...any) ([]*CalendarEvent, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*CalendarEvent{}
	for rows.Next() {
		e, err := scanCalendarEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// GetCalendarEvent returns an event of a calendar, or ErrNotFound.
func GetCalendarEvent(ctx context.Context, q Querier, calendarID, id string) (*CalendarEvent, error) {
	return scanCalendarEvent(q.QueryRowContext(ctx, `SELECT `+calEventCols+` FROM calendar_events WHERE id=? AND calendar_id=?`, id, calendarID))
}

// EventWindow selects the events of one kind (FullDay 0 or 1) that start
// in [Start, End), or with Before, that start before Start and are still
// going on at Start (or repeat past it). Times of full-day events are
// floating (UTC wall-clock).
type EventWindow struct {
	FullDay    int
	Start, End int64
	Before     bool
}

// EventQuery is what CalendarEventsPage lists: one UID (and with
// RecurrenceID, one occurrence), or a window, or, with neither, every event
// from BeginID on.
type EventQuery struct {
	UID          string
	RecurrenceID *int64
	Window       *EventWindow
	BeginID      string
}

// CalendarEventsPage lists a calendar's events that match f: by start time
// for a window, by occurrence for a UID, by ID otherwise.
func CalendarEventsPage(ctx context.Context, q Querier, calendarID string, f EventQuery, limit, offset int64) ([]*CalendarEvent, error) {
	where, args, order := "1=1", []any(nil), "id"
	switch {
	case f.UID != "":
		where, args, order = "uid=?", []any{f.UID}, "COALESCE(recurrence_id, 0), id"
		if f.RecurrenceID != nil {
			where += " AND recurrence_id=?"
			args = append(args, *f.RecurrenceID)
		}
	case f.Window != nil:
		w := f.Window
		order = "start_time, id"
		if !w.Before {
			where = `full_day=? AND ((start_time>=? AND start_time<?)
				OR (recurrence_id IS NOT NULL AND recurrence_id>=? AND recurrence_id<?))`
			args = []any{w.FullDay, w.Start, w.End, w.Start, w.End}
		} else {
			where = `full_day=? AND start_time<? AND (end_time>?
				OR (rrule IS NOT NULL AND (series_end IS NULL OR series_end>?)))`
			args = []any{w.FullDay, w.Start, w.Start, w.Start}
		}
	case f.BeginID != "":
		where, args = "id>=?", []any{f.BeginID}
	}
	return calendarEventList(ctx, q, `SELECT `+calEventCols+` FROM calendar_events WHERE calendar_id=? AND `+where+
		` ORDER BY `+order+` LIMIT ? OFFSET ?`, append(append([]any{calendarID}, args...), limit, offset)...)
}

// CountCalendarEvents is the number of a calendar's events, single edits
// included.
func CountCalendarEvents(ctx context.Context, q Querier, calendarID string) (int64, error) {
	var n int64
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM calendar_events WHERE calendar_id=?`, calendarID).Scan(&n)
	return n, err
}

// CalendarEventIDsAfter lists up to limit of a calendar's event IDs after
// afterID, in order.
func CalendarEventIDsAfter(ctx context.Context, q Querier, calendarID, afterID string, limit int64) ([]string, error) {
	return strings1(ctx, q, `SELECT id FROM calendar_events WHERE calendar_id=? AND id>? ORDER BY id LIMIT ?`, calendarID, afterID, limit)
}

// CalendarEventByUID is the ID of a calendar's event with that UID and
// recurrence ID (none when not valid), or "".
func CalendarEventByUID(ctx context.Context, q Querier, calendarID, uid string, recurrenceID sql.NullInt64) (string, error) {
	var id string
	var err error
	if recurrenceID.Valid {
		err = q.QueryRowContext(ctx, `SELECT id FROM calendar_events WHERE calendar_id=? AND uid=? AND recurrence_id=? LIMIT 1`,
			calendarID, uid, recurrenceID.Int64).Scan(&id)
	} else {
		err = q.QueryRowContext(ctx, `SELECT id FROM calendar_events WHERE calendar_id=? AND uid=? AND recurrence_id IS NULL LIMIT 1`,
			calendarID, uid).Scan(&id)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// LinkableSharedCards returns the shared cards of the oldest event with
// that shared event ID in a calendar where userID has a member with any bit
// of perm (in calendarID only, when it is not empty), or ErrNotFound.
func LinkableSharedCards(ctx context.Context, q Querier, sharedEventID, userID string, perm int, calendarID string) (string, error) {
	where, args := "", []any{sharedEventID, userID, perm}
	if calendarID != "" {
		where, args = " AND e.calendar_id=?", append(args, calendarID)
	}
	var cards string
	err := q.QueryRowContext(ctx, `SELECT e.shared_cards FROM calendar_events e WHERE e.shared_event_id=?
		AND EXISTS (SELECT 1 FROM calendar_members cm WHERE cm.calendar_id=e.calendar_id AND cm.user_id=?
			AND cm.permissions & ? <> 0)`+where+
		` ORDER BY e.create_time LIMIT 1`, args...).Scan(&cards)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return cards, err
}

// AddCalendarEvent stores a new event (without its address key packet,
// address, colour or notifications, which stay NULL).
func AddCalendarEvent(ctx context.Context, q Querier, e *CalendarEvent) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO calendar_events(id, calendar_id, shared_event_id, uid, author, permissions, is_organizer,
		is_personal_single_edit, start_time, start_timezone, end_time, end_timezone, full_day, rrule, recurrence_id, exdates,
		series_end, calendar_key_packet, shared_key_packet, calendar_cards, shared_cards, attendees_cards,
		create_time, modify_time) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		e.ID, e.CalendarID, e.SharedEventID, e.UID, e.Author, e.Permissions, e.IsOrganizer, e.IsPersonalSingleEdit,
		e.StartTime, e.StartTimezone, e.EndTime, e.EndTimezone, e.FullDay, e.RRule, e.RecurrenceID, e.Exdates, e.SeriesEnd,
		e.CalendarKeyPacket, e.SharedKeyPacket, e.CalendarCards, e.SharedCards, e.AttendeesCards, e.CreateTime, e.ModifyTime)
	return err
}

// UpdateCalendarEvent stores an event's new content: everything but its
// calendar, shared event ID, address key packet, address, invite flag and
// creation time.
func UpdateCalendarEvent(ctx context.Context, q Querier, e *CalendarEvent) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE calendar_events SET uid=?, author=?, permissions=?, is_organizer=?, is_personal_single_edit=?,
		start_time=?, start_timezone=?, end_time=?, end_timezone=?, full_day=?, rrule=?, recurrence_id=?, exdates=?, series_end=?,
		calendar_key_packet=?, shared_key_packet=?, color=?, notifications=?, calendar_cards=?, shared_cards=?, attendees_cards=?,
		modify_time=? WHERE id=?`,
		e.UID, e.Author, e.Permissions, e.IsOrganizer, e.IsPersonalSingleEdit, e.StartTime, e.StartTimezone,
		e.EndTime, e.EndTimezone, e.FullDay, e.RRule, e.RecurrenceID, e.Exdates, e.SeriesEnd,
		e.CalendarKeyPacket, e.SharedKeyPacket, e.Color, e.Notifications, e.CalendarCards, e.SharedCards, e.AttendeesCards,
		e.ModifyTime, e.ID)
	return err
}

// DeleteCalendarEvent deletes an event row.
func DeleteCalendarEvent(ctx context.Context, q Querier, id string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM calendar_events WHERE id=?`, id)
	return err
}

// LatestCalendarModelEvent is the ID of a calendar's newest loop entry (0
// for none).
func LatestCalendarModelEvent(ctx context.Context, q Querier, calendarID string) (int64, error) {
	var id int64
	err := q.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0) FROM calendar_model_events WHERE calendar_id=?`, calendarID).Scan(&id)
	return id, err
}

// NewestCalendarModelEvent is the ID of the newest loop entry of any
// calendar (0 for none).
func NewestCalendarModelEvent(ctx context.Context, q Querier) (int64, error) {
	var id int64
	err := q.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0) FROM calendar_model_events`).Scan(&id)
	return id, err
}

// CalendarModelEntry is one entry of a calendar's loop.
type CalendarModelEntry struct {
	ID                 int64
	Kind, Action       int
	ObjectID, MemberID string
}

// CalendarModelEntries lists up to limit of a calendar's loop entries after
// since, in order, leaving out the entries of members other than memberIDs
// (which must not be empty).
func CalendarModelEntries(ctx context.Context, q Querier, calendarID string, since int64, memberIDs []string, limit int) ([]CalendarModelEntry, error) {
	args := []any{calendarID, since}
	for _, id := range memberIDs {
		args = append(args, id)
	}
	args = append(args, limit)
	rows, err := q.QueryContext(ctx, `SELECT id, kind, object_id, action, member_id FROM calendar_model_events
		WHERE calendar_id=? AND id>? AND (member_id='' OR member_id IN (?`+strings.Repeat(",?", len(memberIDs)-1)+`))
		ORDER BY id LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CalendarModelEntry{}
	for rows.Next() {
		var e CalendarModelEntry
		if err := rows.Scan(&e.ID, &e.Kind, &e.ObjectID, &e.Action, &e.MemberID); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// CalendarSettingsOf returns the settings of a calendar whose ID or member
// ID is id, or ErrNotFound.
func CalendarSettingsOf(ctx context.Context, q Querier, calendarID, id string) (CalendarSettings, error) {
	s := CalendarSettings{CalendarID: calendarID}
	err := q.QueryRowContext(ctx, `SELECT id, member_id, default_event_duration, default_part_day_notifications,
		default_full_day_notifications, makes_user_busy FROM calendar_settings WHERE calendar_id=? AND (id=? OR member_id=?)`,
		calendarID, id, id).Scan(&s.ID, &s.MemberID, &s.EventDuration, &s.PartDay, &s.FullDay, &s.MakesUserBusy)
	if errors.Is(err, sql.ErrNoRows) {
		return s, ErrNotFound
	}
	return s, err
}

// HasCalendarMember reports whether userID has the member id.
func HasCalendarMember(ctx context.Context, q Querier, id, userID string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM calendar_members WHERE id=? AND user_id=?`, id, userID).Scan(&n)
	return n > 0, err
}

// savepointName checks a savepoint's name, which goes into the statement
// text: lower-case letters and underscores only.
func savepointName(name string) error {
	if name == "" || strings.Trim(name, "abcdefghijklmnopqrstuvwxyz_") != "" {
		return errors.New("store: bad savepoint name")
	}
	return nil
}

// Savepoint starts a savepoint in a transaction.
func Savepoint(ctx context.Context, tx Querier, name string) error {
	if err := savepointName(name); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctxWrite(ctx), `SAVEPOINT `+name)
	return err
}

// RollbackToSavepoint undoes a transaction's statements since the
// savepoint and releases it.
func RollbackToSavepoint(ctx context.Context, tx Querier, name string) error {
	if err := savepointName(name); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctxWrite(ctx), `ROLLBACK TO SAVEPOINT `+name); err != nil {
		return err
	}
	return ReleaseSavepoint(ctx, tx, name)
}

// ReleaseSavepoint ends a savepoint, keeping what was done since.
func ReleaseSavepoint(ctx context.Context, tx Querier, name string) error {
	if err := savepointName(name); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctxWrite(ctx), `RELEASE SAVEPOINT `+name)
	return err
}

// PersonalPart is one member's reminders and colour for an event.
type PersonalPart struct{ Notifications, Color sql.NullString }

// UserPersonalParts returns the parts a user set for some events, by event
// ID.
func UserPersonalParts(ctx context.Context, q Querier, userID string, eventIDs []string) (map[string]PersonalPart, error) {
	out := map[string]PersonalPart{}
	const chunk = 200
	for len(eventIDs) > 0 {
		ids := eventIDs[:min(chunk, len(eventIDs))]
		eventIDs = eventIDs[len(ids):]
		if err := userPersonalParts(ctx, q, userID, ids, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func userPersonalParts(ctx context.Context, q Querier, userID string, ids []string, out map[string]PersonalPart) error {
	args := []any{userID}
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := q.QueryContext(ctx, `SELECT p.event_id, p.notifications, p.color FROM calendar_event_personal p
		JOIN calendar_members m ON m.id=p.member_id
		WHERE m.user_id=? AND p.event_id IN (?`+strings.Repeat(",?", len(ids)-1)+`)`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var p PersonalPart
		if err := rows.Scan(&id, &p.Notifications, &p.Color); err != nil {
			return err
		}
		out[id] = p
	}
	return rows.Err()
}

// GetPersonalPart returns a member's part of an event, or ErrNotFound.
func GetPersonalPart(ctx context.Context, q Querier, eventID, memberID string) (PersonalPart, error) {
	var p PersonalPart
	err := q.QueryRowContext(ctx, `SELECT notifications, color FROM calendar_event_personal WHERE event_id=? AND member_id=?`,
		eventID, memberID).Scan(&p.Notifications, &p.Color)
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	return p, err
}

// PutPersonalPart stores a member's part of an event.
func PutPersonalPart(ctx context.Context, q Querier, eventID, memberID, calendarID string, p PersonalPart) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO calendar_event_personal(event_id,member_id,calendar_id,notifications,color) VALUES(?,?,?,?,?)
		ON CONFLICT(event_id,member_id) DO UPDATE SET notifications=excluded.notifications, color=excluded.color`,
		eventID, memberID, calendarID, p.Notifications, p.Color)
	return err
}

// DeletePersonalParts deletes the parts of an event (column "event_id"), a
// member ("member_id") or a calendar ("calendar_id").
func DeletePersonalParts(ctx context.Context, q Querier, column, id string) error {
	switch column {
	case "event_id", "member_id", "calendar_id":
	default:
		return errors.New("store: no such column")
	}
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM calendar_event_personal WHERE `+column+`=?`, id)
	return err
}
