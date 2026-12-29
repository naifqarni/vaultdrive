package store

import (
	"context"
	"database/sql"
	"errors"
)

// Functions that take a member or key ID alone trust it: the caller has
// already tied it to a calendar the user may change.

// Calendars: the calendars, their members (one per user address that has
// the calendar), each member's settings for it, the account's Calendar
// settings, and the calendar's own event loop. Who may do what is the
// server's (calendar.go); these are the rows.

// CalendarMember is one row of calendar_members.
type CalendarMember struct {
	ID, CalendarID, UserID, AddressID, Email string
	Permissions                              int
	Name, Description, Color                 string
	Display, Priority, Flags                 int
}

const calMemberCols = `id, calendar_id, user_id, address_id, email, permissions, name, description, color, display, priority, flags`

func scanCalendarMember(row interface{ Scan(...any) error }) (*CalendarMember, error) {
	var m CalendarMember
	err := row.Scan(&m.ID, &m.CalendarID, &m.UserID, &m.AddressID, &m.Email, &m.Permissions,
		&m.Name, &m.Description, &m.Color, &m.Display, &m.Priority, &m.Flags)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

func calendarMemberList(ctx context.Context, q Querier, query string, args ...any) ([]*CalendarMember, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*CalendarMember{}
	for rows.Next() {
		m, err := scanCalendarMember(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// UserCalendarMember returns a user's member of a calendar, the one with
// the most rights when they have several, or ErrNotFound.
func UserCalendarMember(ctx context.Context, q Querier, calendarID, userID string) (*CalendarMember, error) {
	return scanCalendarMember(q.QueryRowContext(ctx, `SELECT `+calMemberCols+` FROM calendar_members
		WHERE calendar_id=? AND user_id=? ORDER BY permissions DESC LIMIT 1`, calendarID, userID))
}

// GetCalendarMember returns a member by ID, or ErrNotFound.
func GetCalendarMember(ctx context.Context, q Querier, id string) (*CalendarMember, error) {
	return scanCalendarMember(q.QueryRowContext(ctx, `SELECT `+calMemberCols+` FROM calendar_members WHERE id=?`, id))
}

// CalendarMemberIn returns the member id of a calendar, or ErrNotFound.
func CalendarMemberIn(ctx context.Context, q Querier, calendarID, id string) (*CalendarMember, error) {
	return scanCalendarMember(q.QueryRowContext(ctx, `SELECT `+calMemberCols+` FROM calendar_members WHERE id=? AND calendar_id=?`, id, calendarID))
}

// CalendarMembers lists the members of a calendar, oldest first.
func CalendarMembers(ctx context.Context, q Querier, calendarID string) ([]*CalendarMember, error) {
	return calendarMemberList(ctx, q, `SELECT `+calMemberCols+` FROM calendar_members WHERE calendar_id=? ORDER BY created, id`, calendarID)
}

// CalendarMembersFlagged lists a user's members whose permissions have no
// bit of notPerm and whose flags have a bit of flag.
func CalendarMembersFlagged(ctx context.Context, q Querier, userID string, notPerm, flag int) ([]*CalendarMember, error) {
	return calendarMemberList(ctx, q, `SELECT `+calMemberCols+` FROM calendar_members WHERE user_id=? AND permissions & ? = 0 AND flags & ? <> 0`,
		userID, notPerm, flag)
}

// CalendarUserIDs lists the users with a member in a calendar.
func CalendarUserIDs(ctx context.Context, q Querier, calendarID string) ([]string, error) {
	return strings1(ctx, q, `SELECT DISTINCT user_id FROM calendar_members WHERE calendar_id=?`, calendarID)
}

// CountUserCalendarMembers is the number of a user's members in a calendar.
func CountUserCalendarMembers(ctx context.Context, q Querier, calendarID, userID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM calendar_members WHERE calendar_id=? AND user_id=?`, calendarID, userID).Scan(&n)
	return n, err
}

// NextCalendarPriority is the priority after the user's members' highest.
func NextCalendarPriority(ctx context.Context, q Querier, userID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COALESCE(MAX(priority),0)+1 FROM calendar_members WHERE user_id=?`, userID).Scan(&n)
	return n, err
}

// AddCalendarMember stores a new member.
func AddCalendarMember(ctx context.Context, q Querier, m CalendarMember, created int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO calendar_members(id,calendar_id,user_id,address_id,email,permissions,name,description,color,display,priority,flags,created)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, m.ID, m.CalendarID, m.UserID, m.AddressID, m.Email, m.Permissions,
		m.Name, m.Description, m.Color, m.Display, m.Priority, m.Flags, created)
	return err
}

// SetCalendarMemberFlags changes a member's flags.
func SetCalendarMemberFlags(ctx context.Context, q Querier, id string, flags int) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE calendar_members SET flags=? WHERE id=?`, flags, id)
	return err
}

// SetAllCalendarMemberFlags changes the flags of every member of a calendar.
func SetAllCalendarMemberFlags(ctx context.Context, q Querier, calendarID string, flags int) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE calendar_members SET flags=? WHERE calendar_id=?`, flags, calendarID)
	return err
}

// UpdateCalendarMemberLook changes how a member shows the calendar.
func UpdateCalendarMemberLook(ctx context.Context, q Querier, m *CalendarMember) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE calendar_members SET name=?, description=?, color=?, display=?, priority=? WHERE id=?`,
		m.Name, m.Description, m.Color, m.Display, m.Priority, m.ID)
	return err
}

// DeleteCalendarMemberRows deletes a member, its passphrase copies and its
// settings.
func DeleteCalendarMemberRows(ctx context.Context, q Querier, memberID string) error {
	for _, stmt := range []string{
		`DELETE FROM calendar_member_passphrases WHERE member_id=?`,
		`DELETE FROM calendar_settings WHERE member_id=?`,
		`DELETE FROM calendar_members WHERE id=?`,
	} {
		if _, err := q.ExecContext(ctxWrite(ctx), stmt, memberID); err != nil {
			return err
		}
	}
	return nil
}

// DeleteUserCalendarMemberRows deletes the passphrase copies and settings
// of all of a user's members.
func DeleteUserCalendarMemberRows(ctx context.Context, q Querier, userID string) error {
	for _, stmt := range []string{
		`DELETE FROM calendar_member_passphrases WHERE member_id IN (SELECT id FROM calendar_members WHERE user_id=?)`,
		`DELETE FROM calendar_settings WHERE member_id IN (SELECT id FROM calendar_members WHERE user_id=?)`,
	} {
		if _, err := q.ExecContext(ctxWrite(ctx), stmt, userID); err != nil {
			return err
		}
	}
	return nil
}

// CalendarHead is a calendar's type and the address of its first member
// with all of ownerPerm's bits (” when none).
func CalendarHead(ctx context.Context, q Querier, calendarID string, ownerPerm int) (typ int, ownerEmail string, err error) {
	err = q.QueryRowContext(ctx, `SELECT c.type, COALESCE((SELECT m.email FROM calendar_members m
		WHERE m.calendar_id=c.id AND m.permissions & ? <> 0 ORDER BY m.created LIMIT 1), '')
		FROM calendars c WHERE c.id=?`, ownerPerm, calendarID).Scan(&typ, &ownerEmail)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return typ, ownerEmail, err
}

// UserCalendarIDs lists the calendars a user has a member in, oldest first.
func UserCalendarIDs(ctx context.Context, q Querier, userID string) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT DISTINCT m.calendar_id, c.created FROM calendar_members m
		JOIN calendars c ON c.id=m.calendar_id WHERE m.user_id=? ORDER BY c.created, m.calendar_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		var created int64
		if err := rows.Scan(&id, &created); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// OwnedCalendarIDs lists the calendars a user owns.
func OwnedCalendarIDs(ctx context.Context, q Querier, userID string) ([]string, error) {
	return strings1(ctx, q, `SELECT id FROM calendars WHERE owner_user_id=?`, userID)
}

// CountOwnedCalendars is the number of calendars a user owns.
func CountOwnedCalendars(ctx context.Context, q Querier, userID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM calendars WHERE owner_user_id=?`, userID).Scan(&n)
	return n, err
}

// AddCalendar stores a new calendar.
func AddCalendar(ctx context.Context, q Querier, id, ownerID string, typ int, created int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO calendars(id,owner_user_id,type,created) VALUES(?,?,?,?)`, id, ownerID, typ, created)
	return err
}

// DeleteCalendarRows deletes a calendar and the rows of this file's tables
// that name it: its events, settings, passphrases, keys and members.
func DeleteCalendarRows(ctx context.Context, q Querier, calendarID string) error {
	for _, stmt := range []string{
		`DELETE FROM calendar_model_events WHERE calendar_id=?`,
		`DELETE FROM calendar_events WHERE calendar_id=?`,
		`DELETE FROM calendar_settings WHERE calendar_id=?`,
		`DELETE FROM calendar_member_passphrases WHERE passphrase_id IN (SELECT id FROM calendar_passphrases WHERE calendar_id=?)`,
		`DELETE FROM calendar_keys WHERE calendar_id=?`,
		`DELETE FROM calendar_passphrases WHERE calendar_id=?`,
		`DELETE FROM calendar_members WHERE calendar_id=?`,
		`DELETE FROM calendars WHERE id=?`,
	} {
		if _, err := q.ExecContext(ctxWrite(ctx), stmt, calendarID); err != nil {
			return err
		}
	}
	return nil
}

// OwnsPersonalCalendar reports whether a user owns calendar id and it is a
// personal one (type 0).
func OwnsPersonalCalendar(ctx context.Context, q Querier, userID, id string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM calendars WHERE id=? AND owner_user_id=? AND type=0`, id, userID).Scan(&n)
	return n > 0, err
}

// OldestPersonalCalendar is the oldest personal calendar a user owns, or
// ErrNotFound.
func OldestPersonalCalendar(ctx context.Context, q Querier, userID string) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT id FROM calendars WHERE owner_user_id=? AND type=0 ORDER BY created, id LIMIT 1`, userID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return id, err
}

// CalendarUserSettings is the account's stored Calendar settings (JSON),
// not valid when it never changed them.
func CalendarUserSettings(ctx context.Context, q Querier, userID string) (sql.NullString, error) {
	var raw sql.NullString
	err := q.QueryRowContext(ctx, `SELECT settings FROM calendar_user_settings WHERE user_id=?`, userID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return raw, nil
	}
	return raw, err
}

// PutCalendarUserSettings stores the account's Calendar settings. Run it
// in a transaction.
func PutCalendarUserSettings(ctx context.Context, q Querier, userID, settings string) error {
	w := ctxWrite(ctx)
	if _, err := q.ExecContext(w, `DELETE FROM calendar_user_settings WHERE user_id=?`, userID); err != nil {
		return err
	}
	_, err := q.ExecContext(w, `INSERT INTO calendar_user_settings(user_id,settings) VALUES(?,?)`, userID, settings)
	return err
}

// UserAddressEmail is the email of one of a user's addresses, or
// ErrNotFound.
func UserAddressEmail(ctx context.Context, q Querier, userID, addressID string) (string, error) {
	var email string
	err := q.QueryRowContext(ctx, `SELECT email FROM addresses WHERE id=? AND user_id=?`, addressID, userID).Scan(&email)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return email, err
}

// AddCalendarModelEvent records a change in a calendar's own event loop.
// memberID, when not empty, limits the entry to that member. Run it in a
// transaction: readers page by ID, so the calendar's entries are locked to
// commit in ID order.
func AddCalendarModelEvent(ctx context.Context, q Querier, calendarID string, kind int, objectID string, action int, memberID string, created int64) error {
	w := ctxWrite(ctx)
	if _, err := q.ExecContext(w, `SELECT vd_lock(?)`, "calendar_events:"+calendarID); err != nil {
		return err
	}
	_, err := q.ExecContext(w, `INSERT INTO calendar_model_events(calendar_id,kind,object_id,action,member_id,created) VALUES(?,?,?,?,?,?)`,
		calendarID, kind, objectID, action, memberID, created)
	return err
}

// CalendarSettings is a member's settings for a calendar.
type CalendarSettings struct {
	ID, MemberID     string
	CalendarID       string
	EventDuration    int
	PartDay, FullDay string // default notifications, as JSON
	MakesUserBusy    int
}

// GetCalendarSettings returns a member's settings, or ErrNotFound when it
// has no row.
func GetCalendarSettings(ctx context.Context, q Querier, memberID string) (CalendarSettings, error) {
	s := CalendarSettings{MemberID: memberID}
	err := q.QueryRowContext(ctx, `SELECT id, calendar_id, default_event_duration, default_part_day_notifications, default_full_day_notifications, makes_user_busy
		FROM calendar_settings WHERE member_id=?`, memberID).Scan(&s.ID, &s.CalendarID, &s.EventDuration, &s.PartDay, &s.FullDay, &s.MakesUserBusy)
	if errors.Is(err, sql.ErrNoRows) {
		return s, ErrNotFound
	}
	return s, err
}

// AddCalendarSettings gives a member a settings row with these default
// notifications and the column defaults for the rest.
func AddCalendarSettings(ctx context.Context, q Querier, id, memberID, calendarID, partDay, fullDay string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO calendar_settings(id,member_id,calendar_id,default_part_day_notifications,default_full_day_notifications)
		VALUES(?,?,?,?,?)`, id, memberID, calendarID, partDay, fullDay)
	return err
}

// CalendarSettingsChange is what UpdateCalendarSettings changes: the fields
// that are not nil.
type CalendarSettingsChange struct {
	EventDuration    *int
	PartDay, FullDay *string
	MakesUserBusy    *int
}

// Empty reports whether ch changes nothing.
func (ch CalendarSettingsChange) Empty() bool {
	return ch.EventDuration == nil && ch.PartDay == nil && ch.FullDay == nil && ch.MakesUserBusy == nil
}

// UpdateCalendarSettings changes a settings row.
func UpdateCalendarSettings(ctx context.Context, q Querier, id string, ch CalendarSettingsChange) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE calendar_settings SET default_event_duration=COALESCE(?, default_event_duration),
		default_part_day_notifications=COALESCE(?, default_part_day_notifications),
		default_full_day_notifications=COALESCE(?, default_full_day_notifications), makes_user_busy=COALESCE(?, makes_user_busy) WHERE id=?`,
		ch.EventDuration, ch.PartDay, ch.FullDay, ch.MakesUserBusy, id)
	return err
}
