package store

import (
	"context"
	"database/sql"
	"errors"
)

// Calendar keys and passphrases. A calendar's private keys are locked with
// its passphrase, and each member holds a copy of the passphrase encrypted
// to their own address key; the server stores them as the clients send
// them and never reads them.

// CalendarKey is one of a calendar's keys.
type CalendarKey struct {
	ID, CalendarID, PassphraseID, PrivateKey string
	Flags                                    int
}

// CalendarKeys lists a calendar's keys, the primary first, then the newest.
func CalendarKeys(ctx context.Context, q Querier, calendarID string) ([]CalendarKey, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, passphrase_id, private_key, flags FROM calendar_keys
		WHERE calendar_id=? ORDER BY flags DESC, created DESC, id`, calendarID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CalendarKey{}
	for rows.Next() {
		k := CalendarKey{CalendarID: calendarID}
		if err := rows.Scan(&k.ID, &k.PassphraseID, &k.PrivateKey, &k.Flags); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// GetCalendarKey returns a key of a calendar, or ErrNotFound.
func GetCalendarKey(ctx context.Context, q Querier, calendarID, id string) (CalendarKey, error) {
	k := CalendarKey{ID: id, CalendarID: calendarID}
	err := q.QueryRowContext(ctx, `SELECT passphrase_id, private_key, flags FROM calendar_keys WHERE id=? AND calendar_id=?`, id, calendarID).
		Scan(&k.PassphraseID, &k.PrivateKey, &k.Flags)
	if errors.Is(err, sql.ErrNoRows) {
		return k, ErrNotFound
	}
	return k, err
}

// CountCalendarKeys is the number of a calendar's keys.
func CountCalendarKeys(ctx context.Context, q Querier, calendarID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM calendar_keys WHERE calendar_id=?`, calendarID).Scan(&n)
	return n, err
}

// CountCalendarKeysFlagged is the number of a calendar's keys with exactly
// these flags.
func CountCalendarKeysFlagged(ctx context.Context, q Querier, calendarID string, flags int) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM calendar_keys WHERE calendar_id=? AND flags=?`, calendarID, flags).Scan(&n)
	return n, err
}

// CalendarKeyIDsNotFlagged lists the IDs of a calendar's keys whose flags
// are not exactly these.
func CalendarKeyIDsNotFlagged(ctx context.Context, q Querier, calendarID string, flags int) ([]string, error) {
	return strings1(ctx, q, `SELECT id FROM calendar_keys WHERE calendar_id=? AND flags<>?`, calendarID, flags)
}

// AddCalendarKey stores a new key.
func AddCalendarKey(ctx context.Context, q Querier, k CalendarKey, created int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO calendar_keys(id,calendar_id,passphrase_id,private_key,flags,created) VALUES(?,?,?,?,?,?)`,
		k.ID, k.CalendarID, k.PassphraseID, k.PrivateKey, k.Flags, created)
	return err
}

// ReplaceCalendarKey stores a key again, locked with another passphrase,
// with these flags.
func ReplaceCalendarKey(ctx context.Context, q Querier, id, privateKey, passphraseID string, flags int) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE calendar_keys SET private_key=?, passphrase_id=?, flags=? WHERE id=?`,
		privateKey, passphraseID, flags, id)
	return err
}

// DeactivateCalendar clears the flags of all of a calendar's passphrases
// and keys.
func DeactivateCalendar(ctx context.Context, q Querier, calendarID string) error {
	for _, stmt := range []string{
		`UPDATE calendar_passphrases SET flags=0 WHERE calendar_id=?`,
		`UPDATE calendar_keys SET flags=0 WHERE calendar_id=?`,
	} {
		if _, err := q.ExecContext(ctxWrite(ctx), stmt, calendarID); err != nil {
			return err
		}
	}
	return nil
}

// CalendarPassphrase is one of a calendar's passphrases.
type CalendarPassphrase struct {
	ID    string
	Flags int
}

// CalendarPassphrases lists a calendar's passphrases, the active one first,
// then the newest.
func CalendarPassphrases(ctx context.Context, q Querier, calendarID string) ([]CalendarPassphrase, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, flags FROM calendar_passphrases WHERE calendar_id=? ORDER BY flags DESC, created DESC, id`, calendarID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CalendarPassphrase{}
	for rows.Next() {
		var p CalendarPassphrase
		if err := rows.Scan(&p.ID, &p.Flags); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// LatestCalendarPassphrase is the newest of a calendar's passphrases with
// exactly these flags, or ErrNotFound.
func LatestCalendarPassphrase(ctx context.Context, q Querier, calendarID string, flags int) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT id FROM calendar_passphrases WHERE calendar_id=? AND flags=? ORDER BY created DESC, id LIMIT 1`,
		calendarID, flags).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return id, err
}

// AddCalendarPassphrase stores a new passphrase of a calendar.
func AddCalendarPassphrase(ctx context.Context, q Querier, id, calendarID string, flags int, created int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO calendar_passphrases(id,calendar_id,flags,created) VALUES(?,?,?,?)`, id, calendarID, flags, created)
	return err
}

// MemberPassphrase returns a member's copy of a passphrase and its
// signature, or ErrNotFound.
func MemberPassphrase(ctx context.Context, q Querier, passphraseID, memberID string) (armored, signature string, err error) {
	err = q.QueryRowContext(ctx, `SELECT passphrase, signature FROM calendar_member_passphrases WHERE passphrase_id=? AND member_id=?`,
		passphraseID, memberID).Scan(&armored, &signature)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return armored, signature, err
}

// AddMemberPassphrase stores a member's copy of a passphrase.
func AddMemberPassphrase(ctx context.Context, q Querier, passphraseID, memberID, armored, signature string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO calendar_member_passphrases(passphrase_id,member_id,passphrase,signature) VALUES(?,?,?,?)`,
		passphraseID, memberID, armored, signature)
	return err
}
