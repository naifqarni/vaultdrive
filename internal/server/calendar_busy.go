package server

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/naifqarni/vaultdrive/internal/calrecur"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// Busy schedules and alarms (calendar_collab.go's share of the Calendar
// routes). Both are computed from the cleartext metadata of events (times,
// time zones, RRULE, exdates, recurrence IDs) with internal/calrecur; nothing
// is stored.
//
// GET /calendar/v1/{emailAddress}/busy-schedule shows a colleague's busy
// times in the event editor. Only times leave the server, and only to a
// signed-in non-guest user of the same organization as the address's owner,
// or of an organization linked to it (org_links.go) when neither
// organization's sharing policy is internal only. Anyone else gets
// IsDataAccessible false, the same answer as for an address that does not
// exist here.
//
// GET /calendar/v1/{calendarID}/alarms lists the signed-in member's device
// reminders by fire time, for the web client's alarm watcher.
func (s *Server) calendarBusyRoutes() {
	s.handle("GET /calendar/v1/{emailAddress}/busy-schedule", true, s.busySchedule)
	s.handle("GET /calendar/v1/{calendarID}/alarms", true, s.calendarAlarms)
}

const (
	// busyPageSize is the default and largest busy-schedule PageSize.
	busyPageSize = 100
	// busyMaxWindow bounds one busy-schedule query (the client asks for the
	// visible view: a day, a week or a month).
	busyMaxWindow = 400 * 86400
	// calWindowSlack widens a window for the SQL candidates: full-day
	// events are floating dates (midnight UTC) read on a viewer's wall clock.
	calWindowSlack = 2 * 86400

	// alarmPageSize is the default and largest alarms PageSize.
	alarmPageSize = 100
	// alarmMaxLead is how long before an occurrence a reminder can fire:
	// the client's editor allows up to 999 weeks (NOTIFICATION_UNITS_MAX).
	alarmMaxLead = 1000 * 7 * 86400
	// alarmMaxLag is how long after an occurrence starts a reminder can fire
	// and still be found: full-day reminders "on the day at 09:00" are
	// PT9H; a week covers what the editor and common imports produce.
	alarmMaxLag = 7 * 86400

	// notificationDevice is NOTIFICATION_TYPE_API.DEVICE, the only kind the
	// web client's alarm watcher shows (email reminders are sent by Proton's
	// servers, which this server does not do).
	notificationDevice = 1
)

var errBadTimeRange = errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid time range")

// queryInt reads an optional integer query parameter in [lo, hi].
func busyQueryInt(v url.Values, name string, def, lo, hi int64) (int64, error) {
	raw := v.Get(name)
	if raw == "" {
		return def, nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < lo || n > hi {
		return 0, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid "+name)
	}
	return n, nil
}

// queryWindow reads the required Start and End (unix seconds, End after
// Start).
func queryWindow(v url.Values) (start, end int64, err error) {
	start, err1 := strconv.ParseInt(v.Get("Start"), 10, 64)
	end, err2 := strconv.ParseInt(v.Get("End"), 10, 64)
	if err1 != nil || err2 != nil || end <= start {
		return 0, 0, errBadTimeRange
	}
	return start, end, nil
}

// busyEvent is one calendar event as the window queries read it.
type busyEvent = store.BusyEvent

// busyTarget returns the owner of a hosted address if the signed-in user may
// see their busy times: a non-guest in the same organization, or in an
// organization linked to it. ok is false otherwise, and for an address that
// is not hosted here.
func (s *Server) busyTarget(c *ctx, email string) (userID string, ok bool, err error) {
	q := c.db()
	if g, err := guestHost(q, c.userID); err != nil || g != "" {
		return "", false, err
	}
	owners, err := store.AddressOwners(c.Context(), q, normEmail(email))
	if err != nil {
		return "", false, err
	}
	if len(owners) != 1 {
		return "", false, nil // not hosted here (addresses are unique, case ignored; more than one would be a guess)
	}
	userID = owners[0]
	if g, err := guestHost(q, userID); err != nil || g != "" {
		return "", false, err
	}
	tenant, err := tenantOf(q, userID)
	if err != nil {
		return "", false, err
	}
	if tenant == c.tenantID {
		return userID, true, nil
	}
	linked, err := orgsLinked(q, c.tenantID, tenant)
	if err != nil || !linked {
		return userID, false, err
	}
	// Either organization's "nobody outside" policy keeps busy times in,
	// as it keeps its members out of the other's contacts (org_contacts.go).
	for _, t := range []string{c.tenantID, tenant} {
		p, err := externalSharing(q, t)
		if err != nil {
			return "", false, err
		}
		if p >= sharingInternalOnly {
			return userID, false, nil
		}
	}
	return userID, true, nil
}

// busySchedule answers GET /calendar/v1/{emailAddress}/busy-schedule
// (getBusySlots): the busy intervals of one BUSY_TIME_SLOT_TYPE (all four
// when Type is absent) overlapping [Start, End), seen from Timezone, a page
// at a time.
func (s *Server) busySchedule(c *ctx) (J, error) {
	v := c.r.URL.Query()
	start, end, err := queryWindow(v)
	if err != nil {
		return nil, err
	}
	if end-start > busyMaxWindow {
		return nil, errBadTimeRange
	}
	typ, err := busyQueryInt(v, "Type", -1, calrecur.TypePartialDayIn, calrecur.TypeFullDayBefore)
	if err != nil {
		return nil, err
	}
	page, err := busyQueryInt(v, "Page", 0, 0, 1<<20)
	if err != nil {
		return nil, err
	}
	pageSize, err := busyQueryInt(v, "PageSize", busyPageSize, 0, busyPageSize)
	if err != nil {
		return nil, err
	}
	userID, ok, err := s.busyTarget(c, c.r.PathValue("emailAddress"))
	if err != nil {
		return nil, err
	}
	if !ok {
		return J{"BusySchedule": J{"IsDataAccessible": false, "BusyTimeSlots": nil, "More": false}}, nil
	}
	calendars, err := store.BusyCalendars(c.Context(), c.db(), userID)
	if err != nil {
		return nil, err
	}
	var slots []calrecur.Slot
	for _, calID := range calendars {
		events, err := store.CalendarEventsInWindow(c.Context(), c.db(), calID, start-calWindowSlack, end+calWindowSlack)
		if err != nil {
			return nil, err
		}
		// Each calendar on its own: a UID's single edits replace occurrences
		// of the series in the same calendar only.
		evs := make([]calrecur.Event, len(events))
		for i, e := range events {
			evs[i] = e.Event
		}
		for _, sl := range calrecur.BusySlots(evs, start, end, v.Get("Timezone")) {
			if typ < 0 || int64(sl.Type()) == typ {
				slots = append(slots, sl)
			}
		}
	}
	// The same time in two calendars (an invitation copy next to the
	// user's own event) is one busy slot.
	slices.SortFunc(slots, func(a, b calrecur.Slot) int {
		return cmp.Or(cmp.Compare(a.Start, b.Start), cmp.Compare(a.End, b.End))
	})
	slots = slices.CompactFunc(slots, func(a, b calrecur.Slot) bool { return a.Start == b.Start && a.End == b.End })

	from := min(page*pageSize, int64(len(slots)))
	to := min(from+pageSize, int64(len(slots)))
	out := make([]J, 0, to-from)
	for _, sl := range slots[from:to] {
		out = append(out, J{"Start": sl.Start, "End": sl.End})
	}
	return J{"BusySchedule": J{"IsDataAccessible": true, "BusyTimeSlots": out, "More": to < int64(len(slots))}}, nil
}

// calNotification is one entry of a notifications list (an event's own, or
// a calendar's defaults).
type calNotification struct {
	Type    int
	Trigger string
}

// deviceTriggers returns the triggers of a notifications list's device
// reminders. A malformed list has none.
func deviceTriggers(raw string) []string {
	var list []calNotification
	if json.Unmarshal([]byte(raw), &list) != nil {
		return nil
	}
	var out []string
	for _, n := range list {
		if n.Type == notificationDevice && n.Trigger != "" {
			out = append(out, n.Trigger)
		}
	}
	return out
}

// alarmID names a computed alarm: the same member, event, fire time and
// trigger always get the same ID, so the client can tell alarms it has
// already shown.
func alarmID(memberID, eventID string, fire int64, trigger string) string {
	sum := sha256.Sum256([]byte(memberID + "\x00" + eventID + "\x00" + strconv.FormatInt(fire, 10) + "\x00" + trigger))
	return base64.URLEncoding.EncodeToString(sum[:])
}

// alarmViewerTZ is the time zone full-day reminders are read in: the
// Timezone the request names, else the account's primary time zone.
func alarmViewerTZ(q dbQuerier, userID, requested string) (string, error) {
	if requested != "" {
		return requested, nil
	}
	set, err := calendarUserSettingsJSON(context.TODO(), q, userID)
	if err != nil {
		return "", err
	}
	tz, _ := set["PrimaryTimezone"].(string)
	return tz, nil
}

// memberAlarm is one computed device reminder of an event.
type memberAlarm struct {
	EventID string
	calrecur.Alarm
}

// alarmDefaults returns a member's default device reminders, by full day:
// their CalendarSettings, or the defaults when they have no row.
func alarmDefaults(cx context.Context, q store.Querier, memberID string) (map[bool][]string, error) {
	partDay, fullDay, ok, err := store.MemberDefaultNotifications(cx, q, memberID)
	if err != nil {
		return nil, err
	}
	if !ok {
		partDay, fullDay = calDefaultPartDayNotifications, calDefaultFullDayNotifications
	}
	return map[bool][]string{false: deviceTriggers(partDay), true: deviceTriggers(fullDay)}, nil
}

// computeAlarms returns the device reminders firing in [start, end) of
// events (of one calendar; a UID's single edits replace occurrences of its
// series), sorted by fire time. own holds the member's reminders by event
// ID where they set some; an event without either uses defaults.
func computeAlarms(events []busyEvent, own map[string]sql.NullString, defaults map[bool][]string, start, end int64, tz string) []memberAlarm {
	evs := make([]calrecur.Event, len(events))
	for i, e := range events {
		evs[i] = e.Event
	}
	var all []memberAlarm
	for i, ev := range calrecur.ApplyOverrides(evs) {
		n := events[i].Notifications
		if p, ok := own[events[i].ID]; ok {
			n = p
		}
		triggers := defaults[ev.FullDay]
		if n.Valid && n.String != "" && n.String != "null" {
			triggers = deviceTriggers(n.String)
		}
		if len(triggers) == 0 {
			continue
		}
		for _, a := range calrecur.AlarmTimes(ev, triggers, start, end, tz) {
			all = append(all, memberAlarm{events[i].ID, a})
		}
	}
	slices.SortFunc(all, func(a, b memberAlarm) int {
		return cmp.Or(cmp.Compare(a.Fire, b.Fire), cmp.Compare(a.EventID, b.EventID),
			cmp.Compare(a.Start, b.Start), cmp.Compare(a.Trigger, b.Trigger))
	})
	return all
}

// alarmJSON is an alarm as the client reads it (CalendarAlarm).
func alarmJSON(calendarID, memberID, eventID string, fire int64, trigger string) J {
	return J{
		"ID": alarmID(memberID, eventID, fire, trigger), "CalendarID": calendarID, "Occurrence": fire,
		"Trigger": trigger, "Action": notificationDevice, "EventID": eventID, "MemberID": memberID,
	}
}

// calendarAlarms answers GET /calendar/v1/{calendarID}/alarms
// (queryCalendarAlarms): the member's device reminders firing in
// [Start, End), by fire time, at most PageSize of them. The client pages by
// asking again from the last Occurrence (Start is inclusive).
func (s *Server) calendarAlarms(c *ctx) (J, error) {
	m, err := c.calendarMember(c.db(), c.r.PathValue("calendarID"), calPermRead)
	if err != nil {
		return nil, err
	}
	v := c.r.URL.Query()
	start, end, err := queryWindow(v)
	if err != nil {
		return nil, err
	}
	// The alarm watcher asks for the next few days; a window of years
	// would expand every series of the calendar over all of it.
	if end-start > busyMaxWindow {
		return nil, errBadTimeRange
	}
	pageSize, err := busyQueryInt(v, "PageSize", alarmPageSize, 1, alarmPageSize)
	if err != nil {
		return nil, err
	}
	defaults, err := alarmDefaults(c.Context(), c.db(), m.ID)
	if err != nil {
		return nil, err
	}
	tz, err := alarmViewerTZ(c.db(), c.userID, v.Get("Timezone"))
	if err != nil {
		return nil, err
	}
	events, err := store.CalendarEventsInWindow(c.Context(), c.db(), m.CalendarID, start-alarmMaxLag-calWindowSlack, end+alarmMaxLead+calWindowSlack)
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(events))
	for i, e := range events {
		ids[i] = e.ID
	}
	// The caller's own reminders, where they set some (calendar_personal.go).
	parts, err := store.UserPersonalParts(c.Context(), c.db(), c.userID, ids)
	if err != nil {
		return nil, err
	}
	own := make(map[string]sql.NullString, len(parts))
	for id, p := range parts {
		own[id] = p.Notifications
	}
	all := computeAlarms(events, own, defaults, start, end, tz)
	out := make([]J, 0, min(len(all), int(pageSize)))
	for _, a := range all[:min(len(all), int(pageSize))] {
		out = append(out, alarmJSON(m.CalendarID, m.ID, a.EventID, a.Fire, a.Trigger))
	}
	return J{"Alarms": out}, nil
}
