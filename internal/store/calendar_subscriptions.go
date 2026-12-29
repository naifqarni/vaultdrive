package store

import (
	"context"
	"database/sql"
	"errors"
)

// Calendar subscriptions: a calendar kept in sync with an iCalendar feed.
// Each feed item is one event (calendar_subscription_events), with a hash
// of what it was made from so that an unchanged item is not rewritten.

// CalendarSubscription is the feed of a subscribed calendar.
type CalendarSubscription struct {
	CalendarID, URL            string
	Status                     int
	CreateTime, LastUpdateTime int64
	KeyID                      string
}

// GetCalendarSubscription returns a calendar's subscription, or
// ErrNotFound.
func GetCalendarSubscription(ctx context.Context, q Querier, calendarID string) (CalendarSubscription, error) {
	s := CalendarSubscription{CalendarID: calendarID}
	err := q.QueryRowContext(ctx, `SELECT url, status, create_time, last_update_time, key_id FROM calendar_subscriptions WHERE calendar_id=?`,
		calendarID).Scan(&s.URL, &s.Status, &s.CreateTime, &s.LastUpdateTime, &s.KeyID)
	if errors.Is(err, sql.ErrNoRows) {
		return s, ErrNotFound
	}
	return s, err
}

// AddCalendarSubscription subscribes a calendar to a feed URL.
func AddCalendarSubscription(ctx context.Context, q Querier, calendarID, url string, status int, created int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO calendar_subscriptions(calendar_id,url,status,create_time) VALUES(?,?,?,?)`,
		calendarID, url, status, created)
	return err
}

// DeleteCalendarSubscriptionRows deletes a calendar's subscription and its
// items.
func DeleteCalendarSubscriptionRows(ctx context.Context, q Querier, calendarID string) error {
	if _, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM calendar_subscription_events WHERE calendar_id=?`, calendarID); err != nil {
		return err
	}
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM calendar_subscriptions WHERE calendar_id=?`, calendarID)
	return err
}

// CalendarLinkExists reports whether a public calendar link ID is one of
// this server's.
func CalendarLinkExists(ctx context.Context, q Querier, id string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM calendar_urls WHERE id=?`, id).Scan(&n)
	return n > 0, err
}

// DueSubscription is a subscribed calendar due for a sync.
type DueSubscription struct {
	CalendarID string
	NextSync   int64
}

// DueSubscriptions lists up to limit subscribed calendars of owners who
// are not suspended whose sync is due at now, soonest first.
func DueSubscriptions(ctx context.Context, q Querier, now int64, limit int) ([]DueSubscription, error) {
	rows, err := q.QueryContext(ctx, `SELECT s.calendar_id, s.next_sync FROM calendar_subscriptions s
		JOIN calendars c ON c.id=s.calendar_id JOIN users u ON u.id=c.owner_user_id
		WHERE s.next_sync<=? AND u.suspended=0 ORDER BY s.next_sync LIMIT ?`, now, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DueSubscription{}
	for rows.Next() {
		var d DueSubscription
		if err := rows.Scan(&d.CalendarID, &d.NextSync); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// ClaimSubscription moves a due subscription's next sync to until if it is
// still next, so that only one server syncs it. It reports whether this
// call claimed it.
func ClaimSubscription(ctx context.Context, q Querier, calendarID string, next, until int64) (bool, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE calendar_subscriptions SET next_sync=? WHERE calendar_id=? AND next_sync=?`,
		until, calendarID, next)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

// SetSubscriptionFailed records a sync that could not read the feed.
func SetSubscriptionFailed(ctx context.Context, q Querier, calendarID string, status int, next int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE calendar_subscriptions SET status=?, next_sync=? WHERE calendar_id=?`, status, next, calendarID)
	return err
}

// SetSubscriptionSynced records a sync that applied the feed with a key.
func SetSubscriptionSynced(ctx context.Context, q Querier, calendarID string, status int, now, next int64, keyID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE calendar_subscriptions SET status=?, last_update_time=?, next_sync=?, key_id=? WHERE calendar_id=?`,
		status, now, next, keyID, calendarID)
	return err
}

// LatestPrimaryCalendarKey returns the newest key of a calendar with all
// of the flags: its ID and armored private key, or ErrNotFound.
func LatestPrimaryCalendarKey(ctx context.Context, q Querier, calendarID string, flags int) (id, armored string, err error) {
	err = q.QueryRowContext(ctx, `SELECT id, private_key FROM calendar_keys WHERE calendar_id=? AND flags & ?=? ORDER BY created DESC LIMIT 1`,
		calendarID, flags, flags).Scan(&id, &armored)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return id, armored, err
}

// CalendarOwnerEmail returns the address of a member of the calendar's
// owner, or ErrNotFound.
func CalendarOwnerEmail(ctx context.Context, q Querier, calendarID string) (string, error) {
	var email string
	err := q.QueryRowContext(ctx, `SELECT m.email FROM calendar_members m JOIN calendars c ON c.id=m.calendar_id
		WHERE m.calendar_id=? AND m.user_id=c.owner_user_id LIMIT 1`, calendarID).Scan(&email)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return email, err
}

// SubscriptionItem is the event a feed item became, and the hash of what
// it was made from.
type SubscriptionItem struct {
	EventID, Hash string
}

// SubscriptionItems returns a subscribed calendar's items, by item key.
func SubscriptionItems(ctx context.Context, q Querier, calendarID string) (map[string]SubscriptionItem, error) {
	rows, err := q.QueryContext(ctx, `SELECT item, event_id, hash FROM calendar_subscription_events WHERE calendar_id=?`, calendarID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]SubscriptionItem{}
	for rows.Next() {
		var key string
		var it SubscriptionItem
		if err := rows.Scan(&key, &it.EventID, &it.Hash); err != nil {
			return nil, err
		}
		out[key] = it
	}
	return out, rows.Err()
}

// AddSubscriptionItem records the event a new feed item became.
func AddSubscriptionItem(ctx context.Context, q Querier, calendarID, key string, it SubscriptionItem) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO calendar_subscription_events(calendar_id,item,event_id,hash) VALUES(?,?,?,?)`,
		calendarID, key, it.EventID, it.Hash)
	return err
}

// SetSubscriptionItemHash records the hash of an item's new content.
func SetSubscriptionItemHash(ctx context.Context, q Querier, calendarID, key, hash string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE calendar_subscription_events SET hash=? WHERE calendar_id=? AND item=?`, hash, calendarID, key)
	return err
}

// DeleteSubscriptionItem deletes a feed item's record.
func DeleteSubscriptionItem(ctx context.Context, q Querier, calendarID, key string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM calendar_subscription_events WHERE calendar_id=? AND item=?`, calendarID, key)
	return err
}

// UpdateFeedEvent rewrites an event of a subscribed calendar from its feed
// item: its times, key packet, cards and modify time (e.ID in
// e.CalendarID).
func UpdateFeedEvent(ctx context.Context, q Querier, e *CalendarEvent) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE calendar_events SET uid=?, start_time=?, start_timezone=?, end_time=?, end_timezone=?, full_day=?,
		rrule=?, recurrence_id=?, exdates=?, series_end=?, shared_key_packet=?, calendar_cards=?, shared_cards=?, modify_time=?
		WHERE id=? AND calendar_id=?`, e.UID, e.StartTime, e.StartTimezone, e.EndTime, e.EndTimezone, e.FullDay,
		e.RRule, e.RecurrenceID, e.Exdates, e.SeriesEnd, e.SharedKeyPacket, e.CalendarCards, e.SharedCards, e.ModifyTime, e.ID, e.CalendarID)
	return err
}

// DeleteCalendarEventIn deletes an event of a calendar.
func DeleteCalendarEventIn(ctx context.Context, q Querier, calendarID, id string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM calendar_events WHERE id=? AND calendar_id=?`, id, calendarID)
	return err
}
