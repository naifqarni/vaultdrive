package server

import (
	"context"
	"database/sql"
	"net/http"
	"strconv"
	"time"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Retention (docs/retention.md): everything that grows with use and is not
// the user's data is trimmed by one background run, started by RunGC.
//
//   - The sync event logs (events, user_events, calendar_model_events) keep
//     90 days. Clients hold
//     cursors into them, so the highest ID deleted from each stream is kept
//     in event_floors, and a cursor below it is answered with Refresh, which
//     makes every client reload from scratch. The newest event of each
//     stream is never deleted (it is the stream's "latest" cursor), nor the
//     newest event of a link that still exists (search extracts compare it,
//     misc.go), so a quiet client is not sent a reload it does not need.
//   - The audit log keeps the server's retention (a year by default), or
//     what the organization chose: between 90 days and 100 years, or
//     forever. An organization under a legal hold is kept forever whatever
//     it chose (auditRetentionOverrides is where a hold is honoured).
//   - The activity feed keeps the server's retention (a year by default).
//   - Sessions past their idle timeout or absolute lifetime, which nothing
//     will ever refresh again, are ended; so are such guest sessions.
//   - Expired one-time codes, link grants, join tokens and search leases go.

// DefaultEventRetention is how long sync events are kept.
const DefaultEventRetention = 90 * 24 * time.Hour

const (
	// retentionEvery spaces the retention runs out: the sync log scan
	// passes over the kept newest event of every link each time.
	retentionEvery = time.Hour
	// syncWindow is how many old sync events one transaction looks at.
	syncWindow = 2000

	minOrgAuditRetentionDays = 90
	maxOrgAuditRetentionDays = 36500
)

// RetentionStats counts what one retention run removed.
type RetentionStats struct {
	Audit          int64 // audit events
	Activity       int64 // activity entries
	Events         int64 // drive sync events
	UserEvents     int64 // account sync events
	CalendarEvents int64 // a calendar's own sync events
	Sessions       int64 // sessions that could never be refreshed again
	GuestSessions  int64 // the same, of sessions without an account
	Expired        int64 // expired codes, grants, join tokens and leases
}

func (r RetentionStats) total() int64 {
	return r.Audit + r.Activity + r.Events + r.UserEvents + r.CalendarEvents + r.Sessions + r.GuestSessions + r.Expired
}

// maybeRunRetention runs Retain when the last run is retentionEvery old.
func (s *Server) maybeRunRetention(ctx context.Context) {
	s.mu.Lock()
	due := s.retentionRan.IsZero() || s.now().Sub(s.retentionRan) >= retentionEvery
	if due {
		s.retentionRan = s.now()
	}
	s.mu.Unlock()
	if !due {
		return
	}
	st, err := s.Retain(ctx)
	if err != nil {
		s.log.Error("retention", "err", err)
	}
	if st.total() > 0 {
		s.log.Info("retention", "audit_events", st.Audit, "activity", st.Activity, "events", st.Events,
			"user_events", st.UserEvents, "calendar_model_events", st.CalendarEvents, "sessions", st.Sessions, "guest_sessions", st.GuestSessions, "expired", st.Expired)
	}
}

// Retain trims every log and table that grows with use, as described at
// the top of this file, and returns what went. It stops at the first error,
// with the counts so far.
func (s *Server) Retain(ctx context.Context) (RetentionStats, error) {
	// Retention crosses organizations on purpose (store/scope.go).
	ctx = store.System(ctx, "retention")
	var st RetentionStats
	var err error
	count := func(table string, n int64) {
		if n > 0 {
			s.m.retained.With(table).Add(uint64(n))
		}
	}
	if st.Audit, st.Activity, err = s.PruneLogs(ctx); err != nil {
		return st, err
	}
	count("audit_events", st.Audit)
	count("activity", st.Activity)
	if st.Events, st.UserEvents, st.CalendarEvents, err = s.pruneSyncEvents(ctx); err != nil {
		return st, err
	}
	count("events", st.Events)
	count("user_events", st.UserEvents)
	count("calendar_model_events", st.CalendarEvents)
	if st.Sessions, st.GuestSessions, err = s.pruneDeadSessions(ctx); err != nil {
		return st, err
	}
	count("sessions", st.Sessions)
	count("guest_sessions", st.GuestSessions)
	if st.Expired, err = s.pruneExpired(ctx); err != nil {
		return st, err
	}
	count("expired", st.Expired)
	return st, nil
}

// --- Sync event logs ---------------------------------------------------

// syncLog describes one sync event table.
type syncLog struct {
	table  string
	stream string // column naming the stream
	prefix string // of the stream's key in event_floors
	keep   string // condition on e: the rows that must stay apart from age
}

var (
	driveSyncLog = syncLog{table: "events", stream: "volume_id", prefix: "v:",
		keep: `e.id = (SELECT MAX(x.id) FROM events x WHERE x.volume_id=e.volume_id)
			OR (e.id = (SELECT MAX(y.id) FROM events y WHERE y.volume_id=e.volume_id AND y.link_id=e.link_id)
				AND EXISTS (SELECT 1 FROM links l WHERE l.volume_id=e.volume_id AND l.id=e.link_id))`}
	coreSyncLog = syncLog{table: "user_events", stream: "user_id", prefix: "u:",
		keep: `e.id = (SELECT MAX(x.id) FROM user_events x WHERE x.user_id=e.user_id)`}
	calendarSyncLog = syncLog{table: "calendar_model_events", stream: "calendar_id", prefix: "c:",
		keep: `e.id = (SELECT MAX(x.id) FROM calendar_model_events x WHERE x.calendar_id=e.calendar_id)`}
)

func (s *Server) eventRetention() time.Duration {
	return retention(s.cfg.EventRetention, DefaultEventRetention)
}

// pruneSyncEvents trims the sync event logs.
func (s *Server) pruneSyncEvents(ctx context.Context) (events, userEvents, calendar int64, err error) {
	keep := s.eventRetention()
	if keep < 0 {
		return 0, 0, 0, nil
	}
	cutoff := s.now().Add(-keep).Unix()
	if events, err = s.pruneSyncLog(ctx, driveSyncLog, cutoff); err != nil {
		return
	}
	if userEvents, err = s.pruneSyncLog(ctx, coreSyncLog, cutoff); err != nil {
		return
	}
	calendar, err = s.pruneSyncLog(ctx, calendarSyncLog, cutoff)
	return
}

// pruneSyncLog deletes the events of l created before cutoff, window by
// window in ID order, and raises the floor of every stream it deleted from
// in the same transaction, so a reader never sees the rows gone without the
// floor that tells it so.
func (s *Server) pruneSyncLog(ctx context.Context, l syncLog, cutoff int64) (int64, error) {
	var total int64
	after := int64(0)
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		var end sql.NullInt64
		if err := s.st.DB.QueryRowContext(ctx, `SELECT MAX(id) FROM (SELECT id FROM `+l.table+` WHERE created < ? AND id > ? ORDER BY id LIMIT ?) w`,
			cutoff, after, syncWindow).Scan(&end); err != nil {
			return total, err
		}
		if !end.Valid {
			return total, nil
		}
		var n int64
		err := s.st.TxContext(store.WithLocks(ctx, "retention:"+l.table), func(tx *sql.Tx) error {
			n = 0
			rows, err := tx.QueryContext(ctx, `SELECT e.id, e.`+l.stream+` FROM `+l.table+` e
				WHERE e.id > ? AND e.id <= ? AND e.created < ? AND NOT (`+l.keep+`)`, after, end.Int64, cutoff)
			if err != nil {
				return err
			}
			var ids []any
			floors := map[string]int64{}
			for rows.Next() {
				var id int64
				var stream string
				if err := rows.Scan(&id, &stream); err != nil {
					rows.Close()
					return err
				}
				ids = append(ids, id)
				floors[stream] = max(floors[stream], id)
			}
			rows.Close()
			if err := rows.Err(); err != nil || len(ids) == 0 {
				return err
			}
			for stream, floor := range floors {
				if _, err := tx.ExecContext(ctx, `INSERT INTO event_floors(stream, floor_id) VALUES(?,?)
					ON CONFLICT(stream) DO UPDATE SET floor_id = CASE WHEN excluded.floor_id > event_floors.floor_id
						THEN excluded.floor_id ELSE event_floors.floor_id END`, l.prefix+stream, floor); err != nil {
					return err
				}
			}
			res, err := tx.ExecContext(ctx, `DELETE FROM `+l.table+` WHERE id IN (`+placeholders(len(ids))+`)`, ids...)
			if err != nil {
				return err
			}
			n, _ = res.RowsAffected()
			return nil
		})
		if err != nil {
			return total, err
		}
		total += n
		after = end.Int64
	}
}

// eventFloor is the highest event ID deleted from a stream: a cursor below
// it has missed events. Readers check it after reading their page, so a
// deletion that happened in between is noticed.
func eventFloor(q querier, prefix, stream string) (int64, error) {
	var floor int64
	err := q.QueryRow(`SELECT floor_id FROM event_floors WHERE stream=?`, prefix+stream).Scan(&floor)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return floor, err
}

// --- Audit log -----------------------------------------------------------

// auditRetentionOverrides maps each tenant that does not keep the audit log
// for the server's retention to how long it keeps it (negative: forever).
// An organization under an active legal hold (org_holds.go) is reported as
// forever.
func (s *Server) auditRetentionOverrides(ctx context.Context) (map[string]time.Duration, error) {
	rows, err := s.st.DB.QueryContext(ctx, `SELECT id, audit_retention_days FROM organizations WHERE audit_retention_days<>0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]time.Duration{}
	for rows.Next() {
		var id string
		var days int64
		if err := rows.Scan(&id, &days); err != nil {
			return nil, err
		}
		if days < 0 {
			out[id] = -1
		} else {
			out[id] = time.Duration(days) * 24 * time.Hour
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// A legal hold keeps the whole log (org_holds.go).
	held, err := s.heldOrganizations(ctx)
	if err != nil {
		return nil, err
	}
	for _, id := range held {
		out[id] = -1
	}
	return out, nil
}

// auditCutoffs is each tenant's audit retention as of now: the server's for
// a tenant without an override, its own otherwise, nothing for forever.
func (s *Server) auditCutoffs(ctx context.Context) (auditCutoffs, error) {
	overrides, err := s.auditRetentionOverrides(ctx)
	if err != nil {
		return auditCutoffs{}, err
	}
	now := s.now()
	cutoff := func(keep time.Duration) int64 {
		if keep < 0 {
			return 0
		}
		return now.Add(-keep).Unix()
	}
	cut := auditCutoffs{def: cutoff(retention(s.cfg.AuditRetention, DefaultAuditRetention)), tenants: map[string]int64{}}
	for tenant, keep := range overrides {
		cut.tenants[tenant] = cutoff(keep)
	}
	return cut, nil
}

// pruneWhere deletes the rows of table (a constant of this package) that
// match where, in batches, so a first run on a large table does not hold
// the database for long.
func (s *Server) pruneWhere(ctx context.Context, table, where string, args ...any) (int64, error) {
	var total int64
	for {
		res, err := s.st.DB.ExecContext(ctx, `DELETE FROM `+table+` WHERE id IN (SELECT id FROM `+table+` WHERE `+where+` ORDER BY id LIMIT ?)`,
			append(args, pruneBatch)...)
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += n
		if n < pruneBatch {
			return total, nil
		}
	}
}

// serverAuditRetentionDays is the server's audit retention in days, -1 for
// forever.
func (s *Server) serverAuditRetentionDays() int64 {
	keep := retention(s.cfg.AuditRetention, DefaultAuditRetention)
	if keep < 0 {
		return -1
	}
	return int64(keep / (24 * time.Hour))
}

// effectiveAuditDays is how long an audit_retention_days value keeps the
// log, in days, -1 for forever: 0 stands for the server's retention.
func (s *Server) effectiveAuditDays(days int64) int64 {
	if days == 0 {
		return s.serverAuditRetentionDays()
	}
	return days
}

// setOrgAuditRetention lets an organization's administrators choose how long
// its audit log is kept: Days 0 for the server's retention, -1 for forever,
// or between 90 days and 100 years. Keeping it for less time than now, or
// for a number of days after forever, makes the next retention run destroy
// events, so it asks for the password again; keeping it longer does not.
func (s *Server) setOrgAuditRetention(c *ctx) (J, error) {
	org, err := c.requireOrgAdminFor("account.data_retention.update")
	if err != nil {
		return nil, err
	}
	var req struct {
		Days *int64
		srpProof
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.Days == nil {
		return nil, badRequest("Days is required")
	}
	d := *req.Days
	if d != 0 && d != -1 && (d < minOrgAuditRetentionDays || d > maxOrgAuditRetentionDays) {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue,
			"Keep the audit log for between "+strconv.Itoa(minOrgAuditRetentionDays)+" and "+strconv.Itoa(maxOrgAuditRetentionDays)+" days, -1 for forever, or 0 for the server's default")
	}
	var prev int64
	if err := s.st.DB.QueryRowContext(c.Context(), `SELECT audit_retention_days FROM organizations WHERE id=?`, org.id).Scan(&prev); err != nil {
		return nil, err
	}
	if was, now := s.effectiveAuditDays(prev), s.effectiveAuditDays(d); now >= 0 && (was < 0 || now < was) {
		if err := c.requirePasswordScope(req.srpProof); err != nil {
			return nil, err
		}
	}
	// Only from the value the check above saw: a change made meanwhile
	// may have made this one shorten the log without the password.
	res, err := s.st.DB.ExecContext(c.Context(), `UPDATE organizations SET audit_retention_days=? WHERE id=? AND audit_retention_days=?`, d, org.id, prev)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, errf(http.StatusConflict, codeNotAllowed, "The audit log retention was changed meanwhile. Reload and try again.")
	}
	s.auditEvent(c, org.id, "organization.audit_retention", "days="+strconv.FormatInt(d, 10)+",previous="+strconv.FormatInt(prev, 10))
	return s.orgSettings(org.id)
}

// --- Sessions and expired tokens ------------------------------------------

// deadSession selects sessions that a refresh would refuse (session_tokens.go)
// and whose access token has run out: nothing can use them again.
const deadSession = `(created < ? OR (CASE WHEN rotated_at > created THEN rotated_at ELSE created END) < ?) AND access_expires < ?`

// pruneDeadSessions ends the sessions nothing can use again, with what hangs
// off them (endSession), and deletes such guest sessions.
func (s *Server) pruneDeadSessions(ctx context.Context) (sessions, guests int64, err error) {
	now := s.now()
	args := []any{now.Add(-s.sessionMaxAge()).Unix(), now.Add(-s.sessionIdle()).Unix(), now.Unix()}
	for {
		rows, err := s.st.DB.QueryContext(ctx, `SELECT uid FROM sessions WHERE `+deadSession+` ORDER BY uid LIMIT ?`, append(args, pruneBatch)...)
		if err != nil {
			return sessions, guests, err
		}
		var uids []string
		for rows.Next() {
			var uid string
			if err := rows.Scan(&uid); err != nil {
				rows.Close()
				return sessions, guests, err
			}
			uids = append(uids, uid)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return sessions, guests, err
		}
		for _, uid := range uids {
			if err := s.endSession(nil, uid, false); err != nil {
				return sessions, guests, err
			}
			sessions++
			s.m.sessionsEnded.With("retention").Inc()
		}
		if len(uids) < pruneBatch {
			break
		}
	}
	for {
		res, err := s.st.DB.ExecContext(ctx, `DELETE FROM guest_sessions WHERE uid IN (SELECT uid FROM guest_sessions WHERE `+deadSession+` LIMIT ?)`,
			append(args, pruneBatch)...)
		if err != nil {
			return sessions, guests, err
		}
		n, _ := res.RowsAffected()
		guests += n
		if n < pruneBatch {
			return sessions, guests, nil
		}
	}
}

// pruneExpired deletes rows that are refused once their time has passed, so
// keeping them changes nothing a client sees.
func (s *Server) pruneExpired(ctx context.Context) (int64, error) {
	now := s.now().Unix()
	var total int64
	for _, q := range []string{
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
		res, err := s.st.DB.ExecContext(ctx, q, now)
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += n
	}
	return total, nil
}

// pruneAuthState deletes expired sign-in state (limit_srp.go): counters
// are otherwise only cleared by the next try of the same key, so a session
// that gave up would keep its row.
func (s *Server) pruneAuthState(ctx context.Context) error {
	ctx, q, done := s.authQ(ctx)
	defer done()
	now := time.Now().Unix()
	return store.PruneAuthState(ctx, q, now, now-failWindow())
}
