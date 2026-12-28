package store

import (
	"context"
	"database/sql"
	"errors"
)

// Holidays calendars: each user is offered one calendar per country, with
// an ID, a passphrase and a session key fixed when first listed
// (calendar_holiday_offers), and a joined one is a calendar subscribed to
// that country's feed.

// HolidayOffer is a holidays calendar offered to a user.
type HolidayOffer struct {
	Entry, CalendarID, Passphrase, SessionKey string
}

// HolidayOffers returns the offers made to a user, by entry.
func HolidayOffers(ctx context.Context, q Querier, userID string) (map[string]HolidayOffer, error) {
	rows, err := q.QueryContext(ctx, `SELECT entry, calendar_id, passphrase, session_key FROM calendar_holiday_offers WHERE user_id=?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]HolidayOffer{}
	for rows.Next() {
		var o HolidayOffer
		if err := rows.Scan(&o.Entry, &o.CalendarID, &o.Passphrase, &o.SessionKey); err != nil {
			return nil, err
		}
		out[o.Entry] = o
	}
	return out, rows.Err()
}

// HolidayOfferFor returns the offer of a calendar ID made to a user, or
// ErrNotFound.
func HolidayOfferFor(ctx context.Context, q Querier, userID, calendarID string) (HolidayOffer, error) {
	o := HolidayOffer{CalendarID: calendarID}
	err := q.QueryRowContext(ctx, `SELECT entry, passphrase, session_key FROM calendar_holiday_offers WHERE user_id=? AND calendar_id=?`,
		userID, calendarID).Scan(&o.Entry, &o.Passphrase, &o.SessionKey)
	if errors.Is(err, sql.ErrNoRows) {
		return o, ErrNotFound
	}
	return o, err
}

// AddHolidayOffer stores an offer made to a user.
func AddHolidayOffer(ctx context.Context, q Querier, userID string, o HolidayOffer, created int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO calendar_holiday_offers(user_id,entry,calendar_id,passphrase,session_key,created) VALUES(?,?,?,?,?,?)`,
		userID, o.Entry, o.CalendarID, o.Passphrase, o.SessionKey, created)
	return err
}

// DeleteHolidayOffer deletes the offer of a calendar ID made to a user.
func DeleteHolidayOffer(ctx context.Context, q Querier, userID, calendarID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM calendar_holiday_offers WHERE user_id=? AND calendar_id=?`, userID, calendarID)
	return err
}

// OwnedSubscriptionURLs returns the feed URLs of the subscribed calendars of
// one type a user owns, by calendar ID.
func OwnedSubscriptionURLs(ctx context.Context, q Querier, userID string, typ int) (map[string]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT s.calendar_id, s.url FROM calendar_subscriptions s JOIN calendars c ON c.id=s.calendar_id
		WHERE c.owner_user_id=? AND c.type=?`, userID, typ)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, u string
		if err := rows.Scan(&id, &u); err != nil {
			return nil, err
		}
		out[id] = u
	}
	return out, rows.Err()
}

// OwnsSubscriptionTo reports whether a user owns a calendar subscribed to
// this feed URL.
func OwnsSubscriptionTo(ctx context.Context, q Querier, userID, url string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM calendar_subscriptions s JOIN calendars c ON c.id=s.calendar_id
		WHERE c.owner_user_id=? AND s.url=?`, userID, url).Scan(&n)
	return n > 0, err
}

// AddCalendarSubscription subscribes a calendar to a feed URL.
func AddCalendarSubscription(ctx context.Context, q Querier, calendarID, url string, status int, created int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO calendar_subscriptions(calendar_id,url,status,create_time) VALUES(?,?,?,?)`,
		calendarID, url, status, created)
	return err
}

// AddQuietCalendarSettings gives a member a settings row with these
// default notifications that doesn't make the user busy.
func AddQuietCalendarSettings(ctx context.Context, q Querier, id, memberID, calendarID, partDay, fullDay string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO calendar_settings(id,member_id,calendar_id,default_part_day_notifications,default_full_day_notifications,makes_user_busy)
		VALUES(?,?,?,?,?,0)`, id, memberID, calendarID, partDay, fullDay)
	return err
}
