package store

import (
	"context"
	"database/sql"
	"errors"
)

// Event attendees. The organizer's copy of a shared event
// (calendar_shared_events) holds the attendee list and their answers
// (calendar_event_attendees); each attendee hosted here gets a copy of the
// event in a calendar of their own (an invitation copy,
// is_proton_proton_invite), or one held until they have a calendar
// (calendar_held_invites).

// CalendarAttendee is an attendee of a shared event.
type CalendarAttendee struct {
	ID, Token  string
	Status     int
	UpdateTime sql.NullInt64
	Comment    sql.NullString
}

// SharedAttendees lists the attendees of a shared event in the organizer's
// order, limit at a time from offset.
func SharedAttendees(ctx context.Context, q Querier, sharedID string, offset, limit int) ([]*CalendarAttendee, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, token, status, update_time, comment FROM calendar_event_attendees
		WHERE shared_event_id=? ORDER BY position, id LIMIT ? OFFSET ?`, sharedID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*CalendarAttendee{}
	for rows.Next() {
		var a CalendarAttendee
		if err := rows.Scan(&a.ID, &a.Token, &a.Status, &a.UpdateTime, &a.Comment); err != nil {
			return nil, err
		}
		out = append(out, &a)
	}
	return out, rows.Err()
}

// GetSharedAttendee returns an attendee of a shared event, or ErrNotFound.
func GetSharedAttendee(ctx context.Context, q Querier, sharedID, id string) (*CalendarAttendee, error) {
	var a CalendarAttendee
	err := q.QueryRowContext(ctx, `SELECT id, token, status, update_time, comment FROM calendar_event_attendees WHERE id=? AND shared_event_id=?`,
		id, sharedID).Scan(&a.ID, &a.Token, &a.Status, &a.UpdateTime, &a.Comment)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// AddAttendee adds an attendee to a shared event at a position.
func AddAttendee(ctx context.Context, q Querier, sharedID string, position int, token string, status int, comment sql.NullString) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO calendar_event_attendees(id,shared_event_id,position,token,status,comment) VALUES(?,?,?,?,?,?)`,
		NewID(), sharedID, position, token, status, comment)
	return err
}

// UpdateAttendee rewrites an attendee from the organizer's list. The
// caller has read id from the shared event's attendees.
func UpdateAttendee(ctx context.Context, q Querier, id string, position, status int, updated sql.NullInt64, comment sql.NullString) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE calendar_event_attendees SET position=?, status=?, update_time=?, comment=? WHERE id=?`,
		position, status, updated, comment, id)
	return err
}

// SetAttendeeAnswer records an attendee's own answer. The caller has read
// id from the shared event's attendees.
func SetAttendeeAnswer(ctx context.Context, q Querier, id string, status int, updated int64, comment sql.NullString) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE calendar_event_attendees SET status=?, update_time=?, comment=? WHERE id=?`,
		status, updated, comment, id)
	return err
}

// DeleteAttendee deletes an attendee. The caller has read id from the
// shared event's attendees.
func DeleteAttendee(ctx context.Context, q Querier, id string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM calendar_event_attendees WHERE id=?`, id)
	return err
}

// DeleteSharedAttendees deletes every attendee of a shared event.
func DeleteSharedAttendees(ctx context.Context, q Querier, sharedID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM calendar_event_attendees WHERE shared_event_id=?`, sharedID)
	return err
}

// SharedOrganizer returns the organizer's copy of a shared event: its
// event and calendar IDs, or ErrNotFound for an event without attendees.
func SharedOrganizer(ctx context.Context, q Querier, sharedID string) (eventID, calendarID string, err error) {
	err = q.QueryRowContext(ctx, `SELECT organizer_event_id, organizer_calendar_id FROM calendar_shared_events WHERE shared_event_id=?`,
		sharedID).Scan(&eventID, &calendarID)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return eventID, calendarID, err
}

// SetSharedOrganizer records the organizer's copy of a new shared event.
func SetSharedOrganizer(ctx context.Context, q Querier, sharedID, eventID, calendarID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO calendar_shared_events(shared_event_id, organizer_event_id, organizer_calendar_id) VALUES(?,?,?)`,
		sharedID, eventID, calendarID)
	return err
}

// MoveSharedOrganizer makes another event the organizer's copy.
func MoveSharedOrganizer(ctx context.Context, q Querier, sharedID, eventID, calendarID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE calendar_shared_events SET organizer_event_id=?, organizer_calendar_id=? WHERE shared_event_id=?`,
		eventID, calendarID, sharedID)
	return err
}

// DeleteSharedEvent deletes a shared event's attendees, organizer record
// and held invitations.
func DeleteSharedEvent(ctx context.Context, q Querier, sharedID string) error {
	for _, stmt := range []string{
		`DELETE FROM calendar_event_attendees WHERE shared_event_id=?`,
		`DELETE FROM calendar_shared_events WHERE shared_event_id=?`,
		`DELETE FROM calendar_held_invites WHERE shared_event_id=?`,
	} {
		if _, err := q.ExecContext(ctxWrite(ctx), stmt, sharedID); err != nil {
			return err
		}
	}
	return nil
}

// OrganizedEvents lists the organizer's copies a calendar holds.
func OrganizedEvents(ctx context.Context, q Querier, calendarID string) ([]*CalendarEvent, error) {
	return calendarEventList(ctx, q, `SELECT `+calEventCols+` FROM calendar_events WHERE id IN
		(SELECT organizer_event_id FROM calendar_shared_events WHERE organizer_calendar_id=?)`, calendarID)
}

// DeleteOrganizedEvents deletes the organizer records of a calendar.
func DeleteOrganizedEvents(ctx context.Context, q Querier, calendarID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM calendar_shared_events WHERE organizer_calendar_id=?`, calendarID)
	return err
}

// InviteCopies lists the invitation copies of a shared event other than
// the organizer's event exceptID: the rows that are not an organizer's.
// With userID, only those in calendars the user is a member of.
func InviteCopies(ctx context.Context, q Querier, sharedID, exceptID, userID string) ([]*CalendarEvent, error) {
	query, args := `SELECT `+calEventCols+` FROM calendar_events WHERE shared_event_id=? AND id<>?
		AND (is_organizer=0 OR is_proton_proton_invite=1)`, []any{sharedID, exceptID}
	if userID != "" {
		query, args = query+` AND calendar_id IN (SELECT calendar_id FROM calendar_members WHERE user_id=?)`, append(args, userID)
	}
	return calendarEventList(ctx, q, query+` ORDER BY id`, args...)
}

// SharedEventCopies lists every row of a shared event.
func SharedEventCopies(ctx context.Context, q Querier, sharedID string) ([]*CalendarEvent, error) {
	return calendarEventList(ctx, q, `SELECT `+calEventCols+` FROM calendar_events WHERE shared_event_id=? ORDER BY id`, sharedID)
}

// MovedOrganizerCopy returns the newest other row of a shared event that
// could be the organizer's after a move: same is_organizer, not an
// invitation, in a calendar where userID has a member with any perm bit;
// nil when there is none.
func MovedOrganizerCopy(ctx context.Context, q Querier, sharedID, exceptID string, isOrganizer int, userID string, perm int) (*CalendarEvent, error) {
	list, err := calendarEventList(ctx, q, `SELECT `+calEventCols+` FROM calendar_events WHERE shared_event_id=? AND id<>?
		AND is_organizer=? AND is_proton_proton_invite=0 AND address_key_packet IS NULL
		AND calendar_id IN (SELECT calendar_id FROM calendar_members WHERE user_id=? AND permissions & ? <> 0)
		ORDER BY create_time DESC, id LIMIT 1`, sharedID, exceptID, isOrganizer, userID, perm)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return list[0], nil
}

// PersonalSingleEdits lists the attendee's own single edits of a series in
// a calendar (other than the series row exceptID).
func PersonalSingleEdits(ctx context.Context, q Querier, calendarID, uid, exceptID string) ([]*CalendarEvent, error) {
	return calendarEventList(ctx, q, `SELECT `+calEventCols+` FROM calendar_events WHERE calendar_id=? AND uid=? AND id<>?
		AND is_personal_single_edit=1 AND is_organizer=0`, calendarID, uid, exceptID)
}

// SeriesEvent returns the series row of a UID in a calendar, or
// ErrNotFound.
func SeriesEvent(ctx context.Context, q Querier, calendarID, uid string) (*CalendarEvent, error) {
	list, err := calendarEventList(ctx, q, `SELECT `+calEventCols+` FROM calendar_events WHERE calendar_id=? AND uid=?
		AND recurrence_id IS NULL LIMIT 1`, calendarID, uid)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, ErrNotFound
	}
	return list[0], nil
}

// OwnsEventCopy reports whether a calendar userID owns holds the shared
// event, or an event with its UID and recurrence ID.
func OwnsEventCopy(ctx context.Context, q Querier, sharedID, uid string, recurrenceID sql.NullInt64, userID string) (bool, error) {
	same, args := "recurrence_id IS NULL", []any{sharedID, uid}
	if recurrenceID.Valid {
		same, args = "recurrence_id=?", append(args, recurrenceID.Int64)
	}
	args = append(args, userID)
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM calendar_events WHERE (shared_event_id=? OR (uid=? AND `+same+`))
		AND calendar_id IN (SELECT id FROM calendars WHERE owner_user_id=?)`, args...).Scan(&n)
	return n > 0, err
}

const ownedPersonalCalendar = `SELECT c.id FROM calendars c WHERE c.owner_user_id=?1 AND c.type=0`

// PersonalCalendarWithSeries returns the oldest personal calendar of a
// user holding a series with the UID, or ErrNotFound.
func PersonalCalendarWithSeries(ctx context.Context, q Querier, userID, uid string) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, ownedPersonalCalendar+` AND c.id IN (SELECT calendar_id FROM calendar_events WHERE uid=?2 AND recurrence_id IS NULL)
		ORDER BY c.created, c.id LIMIT 1`, userID, uid).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return id, err
}

// OwnsPersonalCalendarID returns id when it is a personal calendar of the
// user, or ErrNotFound.
func OwnsPersonalCalendarID(ctx context.Context, q Querier, userID, id string) (string, error) {
	var got string
	err := q.QueryRowContext(ctx, ownedPersonalCalendar+` AND c.id=?2`, userID, id).Scan(&got)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return got, err
}

// AddInviteCopy stores an invitation copy (is_proton_proton_invite, not
// the organizer's), with the key packet to the attendee's address.
func AddInviteCopy(ctx context.Context, q Querier, e *CalendarEvent) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO calendar_events(id, calendar_id, shared_event_id, uid, author, permissions, is_organizer,
		is_proton_proton_invite, is_personal_single_edit, start_time, start_timezone, end_time, end_timezone, full_day, rrule,
		recurrence_id, exdates, series_end, address_key_packet, address_id, shared_cards, attendees_cards, create_time, modify_time)
		VALUES(?,?,?,?,?,?,0,1,0,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		e.ID, e.CalendarID, e.SharedEventID, e.UID, e.Author, e.Permissions, e.StartTime, e.StartTimezone, e.EndTime,
		e.EndTimezone, e.FullDay, e.RRule, e.RecurrenceID, e.Exdates, e.SeriesEnd, e.AddressKeyPacket, e.AddressID,
		e.SharedCards, e.AttendeesCards, e.CreateTime, e.ModifyTime)
	return err
}

// UpdateInviteCopy copies the organizer's event to an invitation copy:
// times, recurrence, author, permissions, shared and attendee cards (e.ID
// is the copy's).
func UpdateInviteCopy(ctx context.Context, q Querier, e *CalendarEvent) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE calendar_events SET uid=?, author=?, permissions=?, start_time=?, start_timezone=?, end_time=?,
		end_timezone=?, full_day=?, rrule=?, recurrence_id=?, exdates=?, series_end=?, shared_cards=?, attendees_cards=?,
		modify_time=? WHERE id=?`,
		e.UID, e.Author, e.Permissions, e.StartTime, e.StartTimezone, e.EndTime, e.EndTimezone, e.FullDay,
		e.RRule, e.RecurrenceID, e.Exdates, e.SeriesEnd, e.SharedCards, e.AttendeesCards, e.ModifyTime, e.ID)
	return err
}

// TouchCalendarEvent sets an event's modify time.
func TouchCalendarEvent(ctx context.Context, q Querier, id string, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE calendar_events SET modify_time=? WHERE id=?`, now, id)
	return err
}

// UpgradeInviteKeys replaces an invitation's key packet to the address
// with key packets to the calendar.
func UpgradeInviteKeys(ctx context.Context, q Querier, id, sharedKeyPacket string, calendarKeyPacket sql.NullString, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE calendar_events SET shared_key_packet=?, calendar_key_packet=?, address_key_packet=NULL,
		address_id=NULL, modify_time=? WHERE id=?`, sharedKeyPacket, calendarKeyPacket, now, id)
	return err
}

// SetEventCalendarPart changes an event's calendar cards and exception
// dates.
func SetEventCalendarPart(ctx context.Context, q Querier, id, cards, exdates string, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE calendar_events SET calendar_cards=?, exdates=?, modify_time=? WHERE id=?`,
		cards, exdates, now, id)
	return err
}

// UserEventsByUID lists, limit at a time from offset, the events with a
// UID (and recurrenceID when not nil) in the calendars (of type typ when
// not nil) where userID has a member with any perm bit.
func UserEventsByUID(ctx context.Context, q Querier, userID, uid string, perm int, typ, recurrenceID *int64, limit, offset int64) ([]*CalendarEvent, error) {
	args := []any{uid, userID, perm}
	typeFilter, where := "", ""
	if typ != nil {
		typeFilter, args = " AND cal.type=?", append(args, *typ)
	}
	if recurrenceID != nil {
		where, args = " AND recurrence_id=?", append(args, *recurrenceID)
	}
	return calendarEventList(ctx, q, `SELECT `+calEventCols+` FROM calendar_events WHERE uid=? AND calendar_id IN
		(SELECT cm.calendar_id FROM calendar_members cm JOIN calendars cal ON cal.id=cm.calendar_id
		WHERE cm.user_id=? AND cm.permissions & ? <> 0`+typeFilter+`)`+where+` ORDER BY calendar_id, COALESCE(recurrence_id, 0), id LIMIT ? OFFSET ?`,
		append(args, limit, offset)...)
}

// UserIDByEmail returns the account with an address (case ignored), or
// ErrNotFound.
func UserIDByEmail(ctx context.Context, q Querier, email string) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT user_id FROM addresses WHERE email=? COLLATE NOCASE`, email).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return id, err
}

// UserEmails lists a user's addresses.
func UserEmails(ctx context.Context, q Querier, userID string) ([]string, error) {
	return strings1(ctx, q, `SELECT email FROM addresses WHERE user_id=?`, userID)
}

// DeleteHeldInvite deletes the invitation held for a user to a shared
// event.
func DeleteHeldInvite(ctx context.Context, q Querier, sharedID, userID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM calendar_held_invites WHERE shared_event_id=? AND invitee_user_id=?`, sharedID, userID)
	return err
}
