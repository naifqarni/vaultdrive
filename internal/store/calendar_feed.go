package store

import (
	"context"
	"database/sql"
	"errors"
)

// The public calendar feed: whether the owner's links still open, and the
// events it serves.

// CalendarLinkHolder reports, for a calendar, whether its owner's public
// links are closed (LinkHolderOff, members disabled when their state is
// disabledState) and the tenant whose public link policy covers them.
// ErrNotFound if the calendar or its owner is gone.
func CalendarLinkHolder(ctx context.Context, q Querier, calendarID string, disabledState int) (off bool, tenant string, err error) {
	err = q.QueryRowContext(ctx, `SELECT `+LinkHolderOff("u", disabledState)+`, `+LinkPolicyTenant("u", "u.tenant_id")+`
		FROM calendars c JOIN users u ON u.id=c.owner_user_id WHERE c.id=?`, calendarID).Scan(&off, &tenant)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return off, tenant, err
}

// CalendarFeedEvents are a calendar's events for its feed, by start time,
// at most limit, leaving out the personal edits of single occurrences.
func CalendarFeedEvents(ctx context.Context, q Querier, calendarID string, limit int) ([]*CalendarEvent, error) {
	return calendarEventList(ctx, q, `SELECT `+calEventCols+` FROM calendar_events WHERE calendar_id=? AND is_personal_single_edit=0
		ORDER BY start_time, id LIMIT ?`, calendarID, limit)
}
