package server

import (
	"context"
	"database/sql"
	"sort"
	"strconv"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// CalendarAlarms entries of a calendar's own event loop (modelevents).
//
// The web client fetches each calendar's alarms once for the next two days
// (GET /calendar/v1/{calendarID}/alarms, useCalendarsAlarms) and then keeps
// that cache up to date only from the CalendarAlarms entries of the
// calendar loop (useCalendarAlarmsEventListener): a DELETE drops the alarm
// with that ID, a CREATE adds the Alarm when it fires between now and the
// end of the cache.
//
// Alarms are computed, not stored (calendar_busy.go), so a write that can
// change them takes a snapshot of the near-term alarms it touches first
// (trackEventAlarms, trackCalendarAlarms) and, once written, compares it
// with the alarms as they are now (flush): every alarm that went away gets
// a DELETE entry and every new one a CREATE entry. A rescheduled event thus
// stops firing at its old time, and an edited or new one fires without a
// reload. Alarm IDs are alarmID's, the same as the alarms route gives.
//
// Alarms are a member's own (their default reminders, their personal part,
// their time zone), so each entry is limited to its member (member_id), and
// a member is only ever sent their own: the one the alarms route answers
// for (calendarMember, the user's member with the most rights).

const (
	// alarmLoopAhead is how far ahead alarm entries are written: the
	// client's cache covers two days from when it was filled, and it
	// ignores entries past its end.
	alarmLoopAhead = 2*86400 + 15*60
	// alarmLoopBehind keeps alarms that fired a moment ago in the
	// comparison, so one the client has not shown yet is still deleted.
	alarmLoopBehind = 5 * 60
	// alarmLoopMax bounds the alarms compared per member and write, the
	// earliest first (the client's page size): an event cannot sensibly
	// remind anyone more often than that in two days.
	alarmLoopMax = alarmPageSize
	// alarmLoopMemberMax bounds the alarm entries one write makes for one
	// member, and alarmLoopWriteMax those it makes in all (flush): an edit
	// of an event with many reminders and occurrences, in a calendar shared
	// with many members, would otherwise write thousands of entries.
	alarmLoopMemberMax = 20
	alarmLoopWriteMax  = 400
)

// alarmTracker is a snapshot of the near-term alarms of some events of a
// calendar, for all its members or one of them.
type alarmTracker struct {
	calID    string
	uids     []string // the events with these UIDs (unless all)
	all      bool     // every event of the calendar
	memberID string   // only this member's alarms; "" for every member
	lo, hi   int64
	before   map[string]bool // alarmObject keys
}

// trackEventAlarms snapshots the alarms of the events with these UIDs in a
// calendar (a series and its single edits go together), for every member.
// Call it before the events change and flush after.
func trackEventAlarms(q querier, calID string, uids ...string) (*alarmTracker, error) {
	return newAlarmTracker(q, &alarmTracker{calID: calID, uids: uids})
}

// trackMemberEventAlarms is trackEventAlarms for one member's alarms only:
// a change to their personal part.
func trackMemberEventAlarms(q querier, calID, memberID string, uids ...string) (*alarmTracker, error) {
	return newAlarmTracker(q, &alarmTracker{calID: calID, uids: uids, memberID: memberID})
}

// trackCalendarAlarms snapshots the alarms of every event of a calendar, for
// one member (memberID) or all (""): for a change of default reminders, or
// a subscription sync that rewrites many events.
func trackCalendarAlarms(q querier, calID, memberID string) (*alarmTracker, error) {
	return newAlarmTracker(q, &alarmTracker{calID: calID, all: true, memberID: memberID})
}

func newAlarmTracker(q querier, t *alarmTracker) (*alarmTracker, error) {
	now := store.Now()
	t.lo, t.hi = now-alarmLoopBehind, now+alarmLoopAhead
	var err error
	t.before, err = t.alarms(q)
	return t, err
}

// flush writes the loop entries for the alarms that changed since the
// snapshot: deletions first, then creations.
//
// The entries a write makes are bounded (limitAlarmChanges): at most
// alarmLoopMemberMax per member and alarmLoopWriteMax in all, the soonest
// to fire first. The client has no signal that reloads its alarm cache
// (useCalendarsAlarms refetches a calendar's alarms only when the cache
// runs out, every two days, or on a reload; the calendar loop's Refresh is
// not read for alarms), so the changes past the bound are left for that
// refetch: the reminders about to fire are the ones kept up to date.
func (t *alarmTracker) flush(q dbQuerier) error {
	if t == nil {
		return nil
	}
	after, err := t.alarms(q)
	if err != nil {
		return err
	}
	var changes []alarmChange
	for _, pass := range []struct {
		from, other map[string]bool
		action      int
	}{{t.before, after, calActionDelete}, {after, t.before, calActionCreate}} {
		for key := range pass.from {
			if !pass.other[key] {
				changes = append(changes, alarmChange{key: key, action: pass.action})
			}
		}
	}
	for _, ch := range limitAlarmChanges(changes) {
		member, _, _ := strings.Cut(ch.key, " ")
		if err := addCalendarModelEvent(context.TODO(), q, t.calID, calModelAlarm, ch.key, ch.action, member); err != nil {
			return err
		}
	}
	return nil
}

// alarmChange is an alarm entry to write: an alarmObject key and its action.
type alarmChange struct {
	key    string
	action int
}

// limitAlarmChanges keeps, of the changes of one write, the soonest to
// fire of each member: alarmLoopMemberMax each, or fewer when that many
// for every member with changes would pass alarmLoopWriteMax (but at least
// one). They come back deletions first, then creations, each by key.
func limitAlarmChanges(changes []alarmChange) []alarmChange {
	type fired struct {
		alarmChange
		fire int64
	}
	byMember := map[string][]fired{}
	for _, ch := range changes {
		member, _, fire, _, _ := parseAlarmObject(ch.key)
		byMember[member] = append(byMember[member], fired{ch, fire})
	}
	per := alarmLoopMemberMax
	if len(byMember) > 0 && per*len(byMember) > alarmLoopWriteMax {
		per = max(1, alarmLoopWriteMax/len(byMember))
	}
	var out []alarmChange
	for _, list := range byMember {
		sort.Slice(list, func(i, j int) bool {
			if list[i].fire != list[j].fire {
				return list[i].fire < list[j].fire
			}
			if list[i].action != list[j].action {
				return list[i].action < list[j].action // the deletion first
			}
			return list[i].key < list[j].key
		})
		for _, f := range list[:min(len(list), per)] {
			out = append(out, f.alarmChange)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].action != out[j].action {
			return out[i].action < out[j].action
		}
		return out[i].key < out[j].key
	})
	return out
}

// alarmObject is the object_id of an alarm entry: what the alarm is made
// from, so that a CREATE can be answered without computing it again.
// The trigger comes last and may hold anything.
func alarmObject(memberID, eventID string, fire int64, trigger string) string {
	return memberID + " " + eventID + " " + strconv.FormatInt(fire, 10) + " " + trigger
}

// parseAlarmObject reads an alarmObject.
func parseAlarmObject(s string) (memberID, eventID string, fire int64, trigger string, ok bool) {
	parts := strings.SplitN(s, " ", 4)
	if len(parts) != 4 {
		return "", "", 0, "", false
	}
	fire, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil {
		return "", "", 0, "", false
	}
	return parts[0], parts[1], fire, parts[3], true
}

// alarms computes the tracked alarms as they are now, as alarmObject keys.
func (t *alarmTracker) alarms(q querier) (map[string]bool, error) {
	out := map[string]bool{}
	if !t.all && len(t.uids) == 0 {
		return out, nil
	}
	events, err := t.events(q)
	if err != nil || len(events) == 0 {
		return out, err
	}
	members, err := alarmMembers(q, t.calID, t.memberID)
	if err != nil || len(members) == 0 {
		return out, err
	}
	ids := make([]string, len(events))
	for i, e := range events {
		ids[i] = e.ID
	}
	own, err := personalNotificationsByMember(q, ids)
	if err != nil {
		return nil, err
	}
	for _, m := range members {
		list := computeAlarms(events, own[m.id], m.defaults, t.lo, t.hi, m.tz)
		for _, a := range list[:min(len(list), alarmLoopMax)] {
			out[alarmObject(m.id, a.EventID, a.Fire, a.Trigger)] = true
		}
	}
	return out, nil
}

// events reads the tracked events.
func (t *alarmTracker) events(q querier) ([]busyEvent, error) {
	if t.all {
		lo, hi := t.lo-alarmMaxLag-calWindowSlack, t.hi+alarmMaxLead+calWindowSlack
		rows, err := q.Query(`SELECT `+busyEventCols+` FROM calendar_events
			WHERE calendar_id=?1 AND (
				(start_time < ?3 AND COALESCE(series_end, CASE WHEN COALESCE(rrule,'')='' THEN end_time END, ?2) >= ?2)
				OR (recurrence_id IS NOT NULL AND recurrence_id >= ?2 AND recurrence_id < ?3))
			ORDER BY start_time, id`, t.calID, lo, hi)
		if err != nil {
			return nil, err
		}
		return scanBusyEvents(rows)
	}
	uids := dedupe(t.uids)
	args := []any{t.calID}
	for _, u := range uids {
		args = append(args, u)
	}
	rows, err := q.Query(`SELECT `+busyEventCols+` FROM calendar_events
		WHERE calendar_id=? AND uid IN (?`+strings.Repeat(",?", len(uids)-1)+`) ORDER BY start_time, id`, args...)
	if err != nil {
		return nil, err
	}
	return scanBusyEvents(rows)
}

func dedupe(list []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range list {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// alarmMember is what one member's alarms are computed with.
type alarmMember struct {
	id, userID string
	defaults   map[bool][]string
	tz         string
}

// alarmMembers reads the members of a calendar (or the one named) who may
// read its events, as GET .../alarms requires, with their default reminders
// and the time zone of their account, in one query.
func alarmMembers(q querier, calID, memberID string) ([]alarmMember, error) {
	where, args := "", []any{calID, calPermRead}
	if memberID != "" {
		where, args = " AND m.id=?", append(args, memberID)
	}
	rows, err := q.Query(`SELECT m.id, m.user_id, cs.default_part_day_notifications, cs.default_full_day_notifications, us.settings
		FROM calendar_members m
		LEFT JOIN calendar_settings cs ON cs.member_id=m.id
		LEFT JOIN calendar_user_settings us ON us.user_id=m.user_id
		WHERE m.calendar_id=? AND m.permissions & ? <> 0`+where+` ORDER BY m.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []alarmMember
	for rows.Next() {
		var m alarmMember
		var part, full, settings sql.NullString
		if err := rows.Scan(&m.id, &m.userID, &part, &full, &settings); err != nil {
			return nil, err
		}
		// A member without a settings row has the defaults (alarmDefaults).
		if !part.Valid {
			part.String, full.String = calDefaultPartDayNotifications, calDefaultFullDayNotifications
		}
		m.defaults = map[bool][]string{false: deviceTriggers(part.String), true: deviceTriggers(full.String)}
		// As alarmViewerTZ without a Timezone parameter.
		m.tz, _ = mergeCalendarUserSettings(settings)["PrimaryTimezone"].(string)
		out = append(out, m)
	}
	return out, rows.Err()
}

// personalNotificationsByMember returns the reminders members set for some
// events (their personal parts), by member and event ID.
func personalNotificationsByMember(q querier, eventIDs []string) (map[string]map[string]sql.NullString, error) {
	out := map[string]map[string]sql.NullString{}
	const chunk = 200
	for len(eventIDs) > 0 {
		ids := eventIDs[:min(chunk, len(eventIDs))]
		eventIDs = eventIDs[len(ids):]
		args := make([]any, len(ids))
		for i, id := range ids {
			args[i] = id
		}
		rows, err := q.Query(`SELECT p.member_id, p.event_id, p.notifications FROM calendar_event_personal p
			WHERE p.event_id IN (?`+strings.Repeat(",?", len(ids)-1)+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var member, id string
			var n sql.NullString
			if err := rows.Scan(&member, &id, &n); err != nil {
				rows.Close()
				return nil, err
			}
			if out[member] == nil {
				out[member] = map[string]sql.NullString{}
			}
			out[member][id] = n
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// calendarAlarmEntries answers a page's alarm entries for the caller's
// member self: [{ID, Action}] for a deleted alarm, [{ID, Action, Alarm}]
// for a new one. Other members' entries were dropped already; an entry
// for another member of the same user is dropped here.
func calendarAlarmEntries(calID string, self *calMember, co *coalesced) []J {
	out := []J{}
	if self.Permissions&calPermRead == 0 {
		return out // as GET .../alarms refuses them
	}
	for _, obj := range co.ids {
		member, eventID, fire, trigger, ok := parseAlarmObject(obj)
		if !ok || member != self.ID {
			continue
		}
		a := alarmJSON(calID, member, eventID, fire, trigger)
		item := J{"ID": a["ID"], "Action": co.actions[obj]}
		if co.actions[obj] != calActionDelete {
			item["Alarm"] = a
		}
		out = append(out, item)
	}
	return out
}

// withEventAlarms runs fn, a change to the events with these UIDs in a
// calendar, and writes the alarm entries it caused.
func withEventAlarms(q dbQuerier, calID string, uids []string, fn func() error) error {
	t, err := trackEventAlarms(q, calID, uids...)
	if err != nil {
		return err
	}
	if err := fn(); err != nil {
		return err
	}
	return t.flush(q)
}
