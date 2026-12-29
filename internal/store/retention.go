package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// Retention: trimming the sync event logs, organizations' audit log
// retention, and deleting dead sessions and expired rows
// (internal/server/retention.go).

// SyncLog describes one sync event table.
type SyncLog struct {
	table  string
	stream string // column naming the stream
	prefix string // of the stream's key in event_floors
	keep   string // condition on e: the rows that must stay apart from age
}

// The sync event logs. Their fields can't be set outside this package, so
// the SQL they hold is always one of these.
var (
	DriveSyncLog = SyncLog{table: "events", stream: "volume_id", prefix: "v:",
		keep: `e.id = (SELECT MAX(x.id) FROM events x WHERE x.volume_id=e.volume_id)
			OR (e.id = (SELECT MAX(y.id) FROM events y WHERE y.volume_id=e.volume_id AND y.link_id=e.link_id)
				AND EXISTS (SELECT 1 FROM links l WHERE l.volume_id=e.volume_id AND l.id=e.link_id))`}
	CoreSyncLog = SyncLog{table: "user_events", stream: "user_id", prefix: "u:",
		keep: `e.id = (SELECT MAX(x.id) FROM user_events x WHERE x.user_id=e.user_id)`}
	CalendarSyncLog = SyncLog{table: "calendar_model_events", stream: "calendar_id", prefix: "c:",
		keep: `e.id = (SELECT MAX(x.id) FROM calendar_model_events x WHERE x.calendar_id=e.calendar_id)`}
)

// Table is the log's table.
func (l SyncLog) Table() string { return l.table }

// WindowEnd is the highest ID among the next window of at most size events
// created before cutoff with an ID above after; false when there are none.
func (l SyncLog) WindowEnd(ctx context.Context, q Querier, cutoff, after int64, size int) (int64, bool, error) {
	var end sql.NullInt64
	err := q.QueryRowContext(ctx, `SELECT MAX(id) FROM (SELECT id FROM `+l.table+` WHERE created < ? AND id > ? ORDER BY id LIMIT ?) w`,
		cutoff, after, size).Scan(&end)
	return end.Int64, end.Valid, err
}

// SyncEvent is an event's ID and its stream.
type SyncEvent struct {
	ID     int64
	Stream string
}

// Prunable lists the events with an ID in (after, end] created before cutoff
// that need not stay.
func (l SyncLog) Prunable(ctx context.Context, q Querier, after, end, cutoff int64) ([]SyncEvent, error) {
	rows, err := q.QueryContext(ctx, `SELECT e.id, e.`+l.stream+` FROM `+l.table+` e
		WHERE e.id > ? AND e.id <= ? AND e.created < ? AND NOT (`+l.keep+`)`, after, end, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SyncEvent{}
	for rows.Next() {
		var e SyncEvent
		if err := rows.Scan(&e.ID, &e.Stream); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// RaiseFloor raises a stream's floor to at least floor.
func (l SyncLog) RaiseFloor(ctx context.Context, q Querier, stream string, floor int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO event_floors(stream, floor_id) VALUES(?,?)
		ON CONFLICT(stream) DO UPDATE SET floor_id = CASE WHEN excluded.floor_id > event_floors.floor_id
			THEN excluded.floor_id ELSE event_floors.floor_id END`, l.prefix+stream, floor)
	return err
}

// Delete deletes events by ID and returns how many went.
func (l SyncLog) Delete(ctx context.Context, q Querier, ids []any) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	res, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM `+l.table+` WHERE id IN (?`+strings.Repeat(",?", len(ids)-1)+`)`, ids...)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// Floor is the highest event ID deleted from a stream, 0 when none was.
func (l SyncLog) Floor(ctx context.Context, q Querier, stream string) (int64, error) {
	var floor int64
	err := q.QueryRowContext(ctx, `SELECT floor_id FROM event_floors WHERE stream=?`, l.prefix+stream).Scan(&floor)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return floor, err
}

// OrgAuditRetentions maps each organization that does not keep its audit
// log for the server's retention to its audit_retention_days (negative:
// forever).
func OrgAuditRetentions(ctx context.Context, q Querier) (map[string]int64, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, audit_retention_days FROM organizations WHERE audit_retention_days<>0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var id string
		var days int64
		if err := rows.Scan(&id, &days); err != nil {
			return nil, err
		}
		out[id] = days
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// OrgAuditRetentionDays is an organization's audit_retention_days.
func OrgAuditRetentionDays(ctx context.Context, q Querier, orgID string) (int64, error) {
	var d int64
	err := q.QueryRowContext(ctx, `SELECT audit_retention_days FROM organizations WHERE id=?`, orgID).Scan(&d)
	return d, err
}

// SetOrgAuditRetentionDays changes an organization's audit retention from
// prev to days. It reports false when the value was no longer prev.
func SetOrgAuditRetentionDays(ctx context.Context, q Querier, orgID string, days, prev int64) (bool, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE organizations SET audit_retention_days=? WHERE id=? AND audit_retention_days=?`, days, orgID, prev)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// PruneActivity deletes, in batches of batch rows, the activity rows created
// before cutoff, and returns how many went. It stops between batches once
// ctx is done.
func PruneActivity(ctx context.Context, q Querier, cutoff int64, batch int) (int64, error) {
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		res, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM activity WHERE id IN (SELECT id FROM activity WHERE created < ? ORDER BY id LIMIT ?)`,
			cutoff, batch)
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += n
		if n < int64(batch) {
			return total, nil
		}
	}
}

// deadSession selects sessions that a refresh would refuse and whose
// access token has run out: nothing can use them again. Its arguments are
// the oldest creation time, the oldest last use, and now.
const deadSession = `(created < ? OR (CASE WHEN rotated_at > created THEN rotated_at ELSE created END) < ?) AND access_expires < ?`

// DeadSessionUIDs lists up to limit sessions nothing can use again.
func DeadSessionUIDs(ctx context.Context, q Querier, createdBefore, usedBefore, now int64, limit int) ([]string, error) {
	return strings1(ctx, q, `SELECT uid FROM sessions WHERE `+deadSession+` ORDER BY uid LIMIT ?`, createdBefore, usedBefore, now, limit)
}

// DeleteDeadGuestSessions deletes up to limit guest sessions nothing can use
// again and returns how many went.
func DeleteDeadGuestSessions(ctx context.Context, q Querier, createdBefore, usedBefore, now int64, limit int) (int64, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM guest_sessions WHERE uid IN (SELECT uid FROM guest_sessions WHERE `+deadSession+` LIMIT ?)`,
		createdBefore, usedBefore, now, limit)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// PruneExpired deletes rows that are refused once their time has passed,
// and returns how many went.
func PruneExpired(ctx context.Context, q Querier, now int64) (int64, error) {
	var total int64
	for _, s := range []string{
		`DELETE FROM share_url_codes WHERE expires < ?`,  // public_email.go
		`DELETE FROM share_url_grants WHERE expires < ?`, // public_email.go
		// public.go: a visitor's session past its time is refused. Opening
		// a link prunes its own organization's only, and a session that
		// lost its link shows to none, so this is what removes those.
		`DELETE FROM public_sessions WHERE expires < ?`,
		// org_member_invite.go: "invalid or has expired". An invitation the
		// operator has not sent yet (sent_at 0) waits for them however long.
		`DELETE FROM org_join_tokens WHERE expires < ? AND sent_at <> 0`,
		`DELETE FROM search_leases WHERE deadline < ?`, // misc.go: a lease past its deadline is ignored
	} {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		res, err := q.ExecContext(ctxWrite(ctx), s, now)
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += n
	}
	return total, nil
}
