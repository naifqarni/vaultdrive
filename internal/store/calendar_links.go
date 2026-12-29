package store

import (
	"context"
	"database/sql"
	"errors"
)

// CalendarLink is a public link of a calendar (calendar_urls).
type CalendarLink struct {
	ID, CalendarID                          string
	AccessLevel                             int
	Salt, Hash, EncCacheKey                 string
	EncPassphrase, PassphraseID, EncPurpose sql.NullString
	CreateTime                              int64
}

const calendarLinkCols = `id, calendar_id, access_level, cache_key_salt, cache_key_hash, encrypted_cache_key,
	encrypted_passphrase, passphrase_id, encrypted_purpose, create_time`

func scanCalendarLink(row interface{ Scan(...any) error }) (*CalendarLink, error) {
	var u CalendarLink
	if err := row.Scan(&u.ID, &u.CalendarID, &u.AccessLevel, &u.Salt, &u.Hash, &u.EncCacheKey,
		&u.EncPassphrase, &u.PassphraseID, &u.EncPurpose, &u.CreateTime); err != nil {
		return nil, err
	}
	return &u, nil
}

// GetCalendarLink returns a link of a calendar, or ErrNotFound.
func GetCalendarLink(ctx context.Context, q Querier, calendarID, id string) (*CalendarLink, error) {
	u, err := scanCalendarLink(q.QueryRowContext(ctx, `SELECT `+calendarLinkCols+` FROM calendar_urls WHERE id=? AND calendar_id=?`, id, calendarID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return u, err
}

// CalendarLinkCalendar returns the calendar a link belongs to, or
// ErrNotFound.
func CalendarLinkCalendar(ctx context.Context, q Querier, id string) (string, error) {
	var calID string
	err := q.QueryRowContext(ctx, `SELECT calendar_id FROM calendar_urls WHERE id=?`, id).Scan(&calID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return calID, err
}

// CalendarLinks lists a calendar's links, oldest first.
func CalendarLinks(ctx context.Context, q Querier, calendarID string) ([]*CalendarLink, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+calendarLinkCols+` FROM calendar_urls WHERE calendar_id=? ORDER BY create_time, id`, calendarID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*CalendarLink{}
	for rows.Next() {
		u, err := scanCalendarLink(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// CountCalendarLinks counts a calendar's links.
func CountCalendarLinks(ctx context.Context, q Querier, calendarID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM calendar_urls WHERE calendar_id=?`, calendarID).Scan(&n)
	return n, err
}

// AddCalendarLink stores a new link.
func AddCalendarLink(ctx context.Context, q Querier, u *CalendarLink) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO calendar_urls(`+calendarLinkCols+`) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		u.ID, u.CalendarID, u.AccessLevel, u.Salt, u.Hash, u.EncCacheKey, u.EncPassphrase, u.PassphraseID, u.EncPurpose, u.CreateTime)
	return err
}

// SetCalendarLinkPurpose changes a link's encrypted purpose.
func SetCalendarLinkPurpose(ctx context.Context, q Querier, calendarID, id string, purpose sql.NullString) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE calendar_urls SET encrypted_purpose=? WHERE id=? AND calendar_id=?`, purpose, id, calendarID)
	return err
}

// DeleteCalendarLink deletes a link of a calendar.
func DeleteCalendarLink(ctx context.Context, q Querier, calendarID, id string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM calendar_urls WHERE id=? AND calendar_id=?`, id, calendarID)
	return err
}

// DeleteCalendarLinks deletes every link of a calendar.
func DeleteCalendarLinks(ctx context.Context, q Querier, calendarID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM calendar_urls WHERE calendar_id=?`, calendarID)
	return err
}

// CalendarPassphraseFlagged reports whether a calendar's passphrase has
// all of the flags.
func CalendarPassphraseFlagged(ctx context.Context, q Querier, calendarID, id string, flags int) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM calendar_passphrases WHERE id=? AND calendar_id=? AND flags & ? = ?`,
		id, calendarID, flags, flags).Scan(&n)
	return n > 0, err
}

// CalendarOwnerName returns the name the owner of a calendar gave it ("" if
// the owner is not a member).
func CalendarOwnerName(ctx context.Context, q Querier, calendarID string) (string, error) {
	var name string
	err := q.QueryRowContext(ctx, `SELECT m.name FROM calendar_members m JOIN calendars c ON c.id=m.calendar_id
		WHERE m.calendar_id=? AND m.user_id=c.owner_user_id ORDER BY m.permissions DESC LIMIT 1`, calendarID).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return name, err
}

// CalendarPrivateKeys returns the armored private keys of a calendar
// locked with one passphrase, primary first.
func CalendarPrivateKeys(ctx context.Context, q Querier, calendarID, passphraseID string) ([]string, error) {
	return strings1(ctx, q, `SELECT private_key FROM calendar_keys WHERE calendar_id=? AND passphrase_id=? ORDER BY flags DESC, created`,
		calendarID, passphraseID)
}

// CalendarType returns a calendar's type, or ErrNotFound.
func CalendarType(ctx context.Context, q Querier, calendarID string) (int, error) {
	var typ int
	err := q.QueryRowContext(ctx, `SELECT type FROM calendars WHERE id=?`, calendarID).Scan(&typ)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return typ, err
}
