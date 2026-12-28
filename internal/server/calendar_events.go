package server

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // event time zones must resolve on hosts without zoneinfo

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Encrypted events of Proton Calendar: list, get, count, ids and
// events/sync, the per-calendar event loop (modelevents) and the
// calendar/v6 account event loop. See calendar.go for how the Calendar
// routes are split.
//
// The client encrypts what is private and signs the rest. The server reads
// the times, time zones, RRULE, RECURRENCE-ID, EXDATE and UID it needs to
// answer window queries from the signed cleartext cards (CALENDAR_CARD_TYPE
// SIGNED), as Proton's server does, and keeps every card as sent.

func (s *Server) calendarEventRoutes() {
	s.handle("GET /calendar/v1/{calendarID}/events", true, s.listCalendarEvents)
	s.handle("GET /calendar/v1/{calendarID}/events/count", true, s.countCalendarEvents)
	s.handle("GET /calendar/v1/{calendarID}/events/ids", true, s.calendarEventIDs)
	s.handle("PUT /calendar/v1/{calendarID}/events/sync", true, s.syncCalendarEvents)
	s.handle("GET /calendar/v1/{calendarID}/events/{eventID}", true, s.getCalendarEvent)
	s.handle("GET /calendar/v1/{calendarID}/modelevents/latest", true, s.calendarModelLatest)
	s.handle("GET /calendar/v1/{calendarID}/modelevents/{eventID}", true, s.calendarModelEvents)
	s.handle("GET /calendar/v6/events/latest", true, s.calendarV6Latest)
	s.handle("GET /calendar/v6/events/{id}", true, s.calendarV6Events)
}

// Card types (CALENDAR_CARD_TYPE).
const (
	calCardClear     = 0
	calCardEncrypted = 1
	calCardSigned    = 2
	calCardEncSigned = 3
)

// Event window query types (CalendarEventsQueryType).
const (
	calQueryPartDayInside = 0
	calQueryPartDayBefore = 1
	calQueryFullDayInside = 2
	calQueryFullDayBefore = 3
)

const (
	calEventsPageSize    = 100  // default PageSize and ID Limit
	calEventsMaxPageSize = 1000 // largest PageSize or Limit accepted
	calSyncMaxEvents     = 100  // most operations in one events/sync
	calModelEventsPage   = 100  // entries per modelevents page
	// calRefreshAll is the calendar loop's full-refresh bit (the
	// refreshMask the calendar app gives encrypted search).
	calRefreshAll = 1
)

// calEvent is one row of calendar_events.
type calEvent struct {
	ID, CalendarID, SharedEventID, UID, Author           string
	Permissions, IsOrganizer, IsProtonProtonInvite       int
	IsPersonalSingleEdit                                 int
	StartTime                                            int64
	StartTimezone                                        string
	EndTime                                              int64
	EndTimezone                                          string
	FullDay                                              int
	RRule                                                sql.NullString
	RecurrenceID                                         sql.NullInt64
	Exdates                                              string
	SeriesEnd                                            sql.NullInt64
	CalendarKeyPacket, SharedKeyPacket, AddressKeyPacket sql.NullString
	AddressID, Color, Notifications                      sql.NullString
	CalendarCards, SharedCards, AttendeesCards           string
	CreateTime, ModifyTime                               int64
}

const calEventCols = `id, calendar_id, shared_event_id, uid, author, permissions, is_organizer, is_proton_proton_invite,
	is_personal_single_edit, start_time, start_timezone, end_time, end_timezone, full_day, rrule, recurrence_id, exdates,
	series_end, calendar_key_packet, shared_key_packet, address_key_packet, address_id, color, notifications,
	calendar_cards, shared_cards, attendees_cards, create_time, modify_time`

func scanCalEvent(row interface{ Scan(...any) error }) (*calEvent, error) {
	var e calEvent
	err := row.Scan(&e.ID, &e.CalendarID, &e.SharedEventID, &e.UID, &e.Author, &e.Permissions, &e.IsOrganizer,
		&e.IsProtonProtonInvite, &e.IsPersonalSingleEdit, &e.StartTime, &e.StartTimezone, &e.EndTime, &e.EndTimezone,
		&e.FullDay, &e.RRule, &e.RecurrenceID, &e.Exdates, &e.SeriesEnd, &e.CalendarKeyPacket, &e.SharedKeyPacket,
		&e.AddressKeyPacket, &e.AddressID, &e.Color, &e.Notifications, &e.CalendarCards, &e.SharedCards,
		&e.AttendeesCards, &e.CreateTime, &e.ModifyTime)
	if err != nil {
		return nil, err
	}
	return &e, nil
}

// queryCalEvents runs a query selecting calEventCols and reads every row
// before returning, so the caller may query again with the same querier.
func queryCalEvents(q querier, query string, args ...any) ([]*calEvent, error) {
	rows, err := q.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*calEvent
	for rows.Next() {
		e, err := scanCalEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// loadCalEvent returns one event of a calendar, or errNotFound.
func loadCalEvent(q querier, calendarID, eventID string) (*calEvent, error) {
	e, err := scanCalEvent(q.QueryRow(`SELECT `+calEventCols+` FROM calendar_events WHERE id=? AND calendar_id=?`, eventID, calendarID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	return e, err
}

// rawJSON returns stored JSON as is, or fallback when it is empty.
func rawJSON(s, fallback string) json.RawMessage {
	if strings.TrimSpace(s) == "" {
		s = fallback
	}
	return json.RawMessage(s)
}

// calendarEventMetaJSON is an event without its cards
// (CalendarEventWithoutBlob), as window queries with MetaDataOnly and the
// calendar loop give it.
func calendarEventMetaJSON(e *calEvent) J {
	exdates := []int64{}
	_ = json.Unmarshal([]byte(e.Exdates), &exdates)
	return J{
		"ID": e.ID, "SharedEventID": e.SharedEventID, "CalendarID": e.CalendarID,
		"CreateTime": e.CreateTime, "ModifyTime": e.ModifyTime, "Permissions": e.Permissions,
		"IsOrganizer": e.IsOrganizer, "IsProtonProtonInvite": e.IsProtonProtonInvite,
		"IsPersonalSingleEdit": e.IsPersonalSingleEdit != 0, "Author": e.Author, "Color": nullStr(e.Color),
		"StartTime": e.StartTime, "StartTimezone": e.StartTimezone, "EndTime": e.EndTime, "EndTimezone": e.EndTimezone,
		"FullDay": e.FullDay, "RRule": nullStr(e.RRule), "UID": e.UID, "RecurrenceID": nullInt(e.RecurrenceID),
		"Exdates": exdates,
	}
}

// calendarEventJSON is an event with its cards (CalendarEvent). The
// attendee code adds its fields through calendarSyncHooks.eventJSON.
func calendarEventJSON(q querier, e *calEvent) (J, error) {
	out := calendarEventMetaJSON(e)
	out["CalendarKeyPacket"] = nullStr(e.CalendarKeyPacket)
	out["CalendarEvents"] = rawJSON(e.CalendarCards, "[]")
	out["SharedKeyPacket"] = nullStr(e.SharedKeyPacket)
	out["SharedEvents"] = rawJSON(e.SharedCards, "[]")
	out["AddressKeyPacket"] = nullStr(e.AddressKeyPacket)
	out["AddressID"] = nullStr(e.AddressID)
	out["AttendeesEvents"] = rawJSON(e.AttendeesCards, "[]")
	out["AttendeesInfo"] = J{"Attendees": []J{}, "MoreAttendees": 0}
	if e.Notifications.Valid {
		out["Notifications"] = rawJSON(e.Notifications.String, "null")
	} else {
		out["Notifications"] = nil
	}
	if h := calendarSyncHooks.eventJSON; h != nil {
		if err := h(q, e.ID, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// calendarEventsJSON gives events as userID sees them, with their own
// reminders and colour.
func calendarEventsJSON(q querier, userID string, events []*calEvent, metaOnly bool) ([]J, error) {
	if err := personalizeEvents(q, userID, events...); err != nil {
		return nil, err
	}
	out := make([]J, 0, len(events))
	for _, e := range events {
		if metaOnly {
			out = append(out, calendarEventMetaJSON(e))
			continue
		}
		j, err := calendarEventJSON(q, e)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, nil
}

// ---- Reading the signed cards ----

// icsTime is a DTSTART, DTEND, RECURRENCE-ID or EXDATE value.
type icsTime struct {
	Unix int64
	TZ   string // IANA name, "UTC" for UTC, floating and all-day values
	Date bool   // VALUE=DATE: an all-day value, Unix is 00:00 UTC that day
	Loc  *time.Location
}

// icsEvent is what the server reads from an event's signed cards.
type icsEvent struct {
	UID          string
	Start, End   *icsTime
	RRule        string
	RecurrenceID *icsTime
	Exdates      []int64
}

var errBadCard = errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid event card")

// icsLines unfolds an iCalendar text into its content lines.
func icsLines(data string) []string {
	data = strings.ReplaceAll(data, "\r\n", "\n")
	data = strings.ReplaceAll(data, "\r", "\n")
	// A logical line is built once from its folded pieces: appending each
	// piece to a string would copy the line again for every fold, which
	// is quadratic in a hostile feed of one long folded line.
	var out []string
	var cur strings.Builder
	open := false
	flush := func() {
		if open && cur.Len() > 0 {
			out = append(out, cur.String())
		}
		cur.Reset()
		open = false
	}
	for _, l := range strings.Split(data, "\n") {
		if (strings.HasPrefix(l, " ") || strings.HasPrefix(l, "\t")) && open {
			cur.WriteString(l[1:])
			continue
		}
		if l != "" {
			flush()
			cur.WriteString(l)
			open = true
		}
	}
	flush()
	return out
}

// icsProp splits a content line into its upper-cased name, parameters and
// value.
func icsProp(line string) (name string, params map[string]string, value string) {
	params = map[string]string{}
	// The value starts at the first colon outside a quoted parameter.
	inQuote, colon := false, -1
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '"':
			inQuote = !inQuote
		case ':':
			if !inQuote {
				colon = i
			}
		}
		if colon >= 0 {
			break
		}
	}
	if colon < 0 {
		return strings.ToUpper(line), params, ""
	}
	head, value := line[:colon], line[colon+1:]
	parts := strings.Split(head, ";")
	name = strings.ToUpper(strings.TrimSpace(parts[0]))
	for _, p := range parts[1:] {
		k, v, _ := strings.Cut(p, "=")
		params[strings.ToUpper(strings.TrimSpace(k))] = strings.Trim(strings.TrimSpace(v), `"`)
	}
	return name, params, value
}

// icsParseTime reads one date or date-time value with its parameters.
func icsParseTime(params map[string]string, value string) (*icsTime, error) {
	value = strings.TrimSpace(value)
	if strings.EqualFold(params["VALUE"], "DATE") || len(value) == 8 {
		d, err := time.Parse("20060102", value)
		if err != nil {
			return nil, errBadCard
		}
		return &icsTime{Unix: d.Unix(), TZ: "UTC", Date: true, Loc: time.UTC}, nil
	}
	if strings.HasSuffix(value, "Z") {
		t, err := time.Parse("20060102T150405Z", value)
		if err != nil {
			return nil, errBadCard
		}
		return &icsTime{Unix: t.Unix(), TZ: "UTC", Loc: time.UTC}, nil
	}
	loc, tz := time.UTC, "UTC"
	if id := strings.TrimPrefix(params["TZID"], "/"); id != "" {
		l, err := time.LoadLocation(id)
		if err != nil {
			return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Unknown time zone "+id)
		}
		loc, tz = l, id
	}
	t, err := time.ParseInLocation("20060102T150405", value, loc)
	if err != nil {
		return nil, errBadCard
	}
	return &icsTime{Unix: t.Unix(), TZ: tz, Loc: loc}, nil
}

// parseEventCard reads the VEVENT of one cleartext card. Sub-components
// (alarms) are skipped.
func parseEventCard(data string, ev *icsEvent) error {
	depth, inEvent, seen := 0, false, false
	for _, line := range icsLines(data) {
		name, params, value := icsProp(line)
		switch name {
		case "BEGIN":
			if inEvent {
				depth++
			} else if strings.EqualFold(value, "VEVENT") && !seen {
				inEvent, seen = true, true
			}
			continue
		case "END":
			if inEvent {
				if depth > 0 {
					depth--
				} else {
					inEvent = false
				}
			}
			continue
		}
		if !inEvent || depth > 0 {
			continue
		}
		var err error
		switch name {
		case "UID":
			ev.UID = value
		case "DTSTART":
			ev.Start, err = icsParseTime(params, value)
		case "DTEND":
			ev.End, err = icsParseTime(params, value)
		case "RRULE":
			ev.RRule = strings.TrimSpace(value)
		case "RECURRENCE-ID":
			ev.RecurrenceID, err = icsParseTime(params, value)
		case "EXDATE":
			for _, v := range strings.Split(value, ",") {
				t, err := icsParseTime(params, v)
				if err != nil {
					return err
				}
				ev.Exdates = append(ev.Exdates, t.Unix)
			}
		}
		if err != nil {
			return err
		}
	}
	if !seen {
		return errBadCard
	}
	return nil
}

// syncCard is a card as the client sends it (CalendarEventData without
// Author).
type syncCard struct {
	Type      int
	Data      string
	Signature *string
}

// readableCards returns the cleartext data of the signed or clear cards.
func readableCards(cards []syncCard) []string {
	var out []string
	for _, c := range cards {
		if c.Type == calCardSigned || c.Type == calCardClear {
			out = append(out, c.Data)
		}
	}
	return out
}

// calEventMeta is what calendar_events keeps in clear for queries.
type calEventMeta struct {
	UID                        string
	StartTime, EndTime         int64
	StartTimezone, EndTimezone string
	FullDay                    int
	RRule                      sql.NullString
	RecurrenceID               sql.NullInt64
	Exdates                    string
	SeriesEnd                  sql.NullInt64
}

// eventMeta reads an event's times from its shared signed card, and its
// exception dates from both the shared and the calendar signed cards
// (EXDATE is in SHARED_SIGNED_FIELDS and CALENDAR_SIGNED_FIELDS).
func eventMeta(shared, calendar []syncCard) (*calEventMeta, error) {
	sharedData := readableCards(shared)
	if len(sharedData) == 0 {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "The event has no signed shared part")
	}
	var ev icsEvent
	for _, d := range sharedData {
		if err := parseEventCard(d, &ev); err != nil {
			return nil, err
		}
	}
	for _, d := range readableCards(calendar) {
		var cal icsEvent
		if err := parseEventCard(d, &cal); err != nil {
			return nil, err
		}
		ev.Exdates = append(ev.Exdates, cal.Exdates...)
	}
	if ev.UID == "" || ev.Start == nil {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "The event needs a UID and a start")
	}
	end := ev.End
	if end == nil {
		// DTEND is left out when it adds nothing (withoutRedundantDtEnd).
		e := *ev.Start
		if e.Date {
			e.Unix += 86400
		}
		end = &e
	}
	if ev.Start.Date != end.Date || end.Unix < ev.Start.Unix {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "The event ends before it starts")
	}
	m := &calEventMeta{
		UID: ev.UID, StartTime: ev.Start.Unix, EndTime: end.Unix,
		StartTimezone: ev.Start.TZ, EndTimezone: end.TZ,
	}
	if ev.Start.Date {
		m.FullDay = 1
	}
	if ev.RRule != "" {
		m.RRule = sql.NullString{String: ev.RRule, Valid: true}
		if se, ok := seriesEnd(ev.Start, end.Unix-ev.Start.Unix, ev.RRule); ok {
			m.SeriesEnd = sql.NullInt64{Int64: se, Valid: true}
		}
	}
	if ev.RecurrenceID != nil {
		m.RecurrenceID = sql.NullInt64{Int64: ev.RecurrenceID.Unix, Valid: true}
	}
	sort.Slice(ev.Exdates, func(i, j int) bool { return ev.Exdates[i] < ev.Exdates[j] })
	ex := []int64{}
	for i, x := range ev.Exdates {
		if i == 0 || x != ev.Exdates[i-1] {
			ex = append(ex, x)
		}
	}
	b, _ := json.Marshal(ex)
	m.Exdates = string(b)
	return m, nil
}

// seriesEnd bounds the end of the last occurrence of a recurring event. ok
// is false when the series has no end, or when its end cannot be bounded
// simply (a COUNT with rules that skip periods): the event is then treated
// as one that repeats forever, which only makes window queries return it
// more often. A COUNT is turned into a time by assuming every period (or
// every few periods, for rules that skip some) holds one occurrence, which
// is never earlier than the real end.
func seriesEnd(start *icsTime, duration int64, rrule string) (int64, bool) {
	parts := map[string]string{}
	for _, p := range strings.Split(rrule, ";") {
		k, v, _ := strings.Cut(p, "=")
		parts[strings.ToUpper(strings.TrimSpace(k))] = strings.ToUpper(strings.TrimSpace(v))
	}
	if u := parts["UNTIL"]; u != "" {
		params := map[string]string{}
		margin := int64(0)
		if len(u) == 8 {
			params["VALUE"] = "DATE"
			if !start.Date {
				// A date UNTIL on a timed event includes that whole day,
				// in the event's own time zone.
				margin = 2 * 86400
			}
		} else {
			if !strings.HasSuffix(u, "Z") && start.TZ != "UTC" {
				params["TZID"] = start.TZ
			}
			if start.Date {
				// A date-time UNTIL on an all-day event may fall on the
				// next date in UTC than in the user's time zone.
				margin = 86400
			}
		}
		t, err := icsParseTime(params, u)
		if err != nil {
			return 0, false
		}
		return t.Unix + duration + margin, true
	}
	count, err := strconv.ParseInt(parts["COUNT"], 10, 64)
	if err != nil || count <= 0 {
		return 0, false
	}
	interval := int64(1)
	if v := parts["INTERVAL"]; v != "" {
		if interval, err = strconv.ParseInt(v, 10, 64); err != nil || interval <= 0 {
			return 0, false
		}
	}
	period := map[string]int64{
		"SECONDLY": 1, "MINUTELY": 60, "HOURLY": 3600, "DAILY": 86400,
		"WEEKLY": 7 * 86400, "MONTHLY": 31 * 86400, "YEARLY": 366 * 86400,
	}[parts["FREQ"]]
	if period == 0 || count > 100000 || interval > 10000 {
		return 0, false
	}
	var by []string
	for k := range parts {
		if strings.HasPrefix(k, "BY") {
			by = append(by, k)
		}
	}
	sort.Strings(by)
	rule := strings.Join(by, ",")
	loc := start.Loc
	if loc == nil {
		loc = time.UTC
	}
	day := time.Unix(start.Unix, 0).In(loc).Day()
	freq := parts["FREQ"]
	// k: how many periods one occurrence may take at most.
	k := int64(0)
	switch {
	case rule == "":
		switch {
		case freq == "MONTHLY" && day > 28:
			// Months too short for the day are skipped.
			if interval == 1 {
				k = 2
			}
		case freq == "YEARLY" && day == 29 && time.Unix(start.Unix, 0).In(loc).Month() == time.February:
			if interval == 1 {
				k = 8 // leap years, with century gaps
			}
		default:
			k = 1
		}
	case rule == "BYDAY" && freq == "WEEKLY":
		k = 1
	case rule == "BYDAY" && freq == "DAILY":
		k = 7
	case rule == "BYDAY" && freq == "MONTHLY":
		if monthlyBydayEveryMonth(parts["BYDAY"]) {
			k = 1
		}
	case rule == "BYDAY,BYSETPOS" && freq == "MONTHLY":
		if !strings.ContainsAny(parts["BYDAY"], "0123456789") && setposEveryMonth(parts["BYSETPOS"]) {
			k = 1
		}
	case rule == "BYMONTHDAY" && freq == "MONTHLY":
		if monthdaysAlways(parts["BYMONTHDAY"]) {
			k = 1
		} else if interval == 1 {
			k = 2
		}
	case rule == "BYMONTH" && freq == "YEARLY":
		if day <= 28 {
			k = 1
		}
	case rule == "BYMONTH,BYMONTHDAY" && freq == "YEARLY":
		if monthdaysAlways(parts["BYMONTHDAY"]) {
			k = 1
		}
	}
	if k == 0 {
		return 0, false
	}
	// One period more than needed, for the period DTSTART falls in.
	return start.Unix + (count+1)*interval*period*k + duration, true
}

// monthlyBydayEveryMonth tells whether every month has an occurrence of a
// BYDAY list (weekdays, or 1st to 4th or last weekday).
func monthlyBydayEveryMonth(v string) bool {
	for _, d := range strings.Split(v, ",") {
		n := strings.TrimRight(d, "ABCDEFGHIJKLMNOPQRSTUVWXYZ")
		if n == "" {
			continue
		}
		i, err := strconv.Atoi(n)
		if err != nil || !ordinalEveryMonth(i) {
			return false
		}
	}
	return true
}

// ordinalEveryMonth tells whether every month has an n-th occurrence of a
// weekday (1st to 4th, or the last).
func ordinalEveryMonth(n int) bool { return (n >= 1 && n <= 4) || n == -1 }

func setposEveryMonth(v string) bool {
	for _, p := range strings.Split(v, ",") {
		i, err := strconv.Atoi(p)
		if err != nil || !ordinalEveryMonth(i) {
			return false
		}
	}
	return true
}

// monthdaysAlways tells whether every month has all the days of a
// BYMONTHDAY list.
func monthdaysAlways(v string) bool {
	for _, p := range strings.Split(v, ",") {
		i, err := strconv.Atoi(p)
		if err != nil || i == 0 || i > 28 || i < -28 {
			return false
		}
	}
	return true
}

// ---- Reading events ----

// queryInt reads an integer query parameter, or def when it is missing.
func queryInt(c *ctx, name string, def int64) (int64, error) {
	v := c.r.URL.Query().Get(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0, errBadInput
	}
	return n, nil
}

// pageParams reads Page and PageSize.
func pageParams(c *ctx) (page, size int64, err error) {
	if page, err = queryInt(c, "Page", 0); err != nil {
		return 0, 0, err
	}
	if size, err = queryInt(c, "PageSize", calEventsPageSize); err != nil {
		return 0, 0, err
	}
	if page < 0 || size < 1 || size > calEventsMaxPageSize {
		return 0, 0, errBadInput
	}
	return page, size, nil
}

// floatingTime is the Unix time of the wall-clock time t shows in loc, read
// as UTC: all-day events are stored at 00:00 UTC of their date, so a
// window in a time zone is moved this way before it is compared with them.
func floatingTime(t int64, loc *time.Location) int64 {
	_, off := time.Unix(t, 0).In(loc).Zone()
	return t + int64(off)
}

// listCalendarEvents answers the three forms of GET events:
//
//   - a window (Start, End, Timezone, Type): the calendar app sends the four
//     types for each range it shows and merges them (getPaginatedEvents).
//     Types 0 and 2 are the part-day and full-day events starting inside
//     the window, and single edits whose original occurrence is inside it;
//     types 1 and 3 are those starting before it that still overlap it,
//     including recurring series that began earlier and have not ended.
//     Full-day windows are read as wall-clock times in Timezone;
//   - by UID (and RecurrenceID): a series and its single edits
//     (getAllEventsByUID);
//   - every event, by ID from BeginID (CalendarExportEventsQuery).
//
// Each answers {Events, More}, paged by Page and PageSize.
func (s *Server) listCalendarEvents(c *ctx) (J, error) {
	calID := c.r.PathValue("calendarID")
	if _, err := c.calendarMember(c.db(), calID, calPermRead); err != nil {
		return nil, err
	}
	page, size, err := pageParams(c)
	if err != nil {
		return nil, err
	}
	q := c.r.URL.Query()
	metaOnly := q.Get("MetaDataOnly") == "1"
	var where string
	var args []any
	order := "start_time, id"
	switch {
	case q.Get("UID") != "":
		where, args = "uid=?", []any{q.Get("UID")}
		if q.Get("RecurrenceID") != "" {
			rid, err := queryInt(c, "RecurrenceID", 0)
			if err != nil {
				return nil, err
			}
			where += " AND recurrence_id=?"
			args = append(args, rid)
		}
		order = "COALESCE(recurrence_id, 0), id"
	case q.Get("Start") != "" || q.Get("Type") != "":
		start, err := queryInt(c, "Start", 0)
		if err != nil {
			return nil, err
		}
		end, err := queryInt(c, "End", 0)
		if err != nil {
			return nil, err
		}
		typ, err := queryInt(c, "Type", 0)
		if err != nil {
			return nil, err
		}
		loc := time.UTC
		if tz := q.Get("Timezone"); tz != "" {
			if loc, err = time.LoadLocation(tz); err != nil {
				return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Unknown time zone")
			}
		}
		if start < 0 || end < start || typ < calQueryPartDayInside || typ > calQueryFullDayBefore {
			return nil, errBadInput
		}
		fullDay := 0
		if typ == calQueryFullDayInside || typ == calQueryFullDayBefore {
			fullDay = 1
			start, end = floatingTime(start, loc), floatingTime(end, loc)
		}
		if typ == calQueryPartDayInside || typ == calQueryFullDayInside {
			where = `full_day=? AND ((start_time>=? AND start_time<?)
				OR (recurrence_id IS NOT NULL AND recurrence_id>=? AND recurrence_id<?))`
			args = []any{fullDay, start, end, start, end}
		} else {
			where = `full_day=? AND start_time<? AND (end_time>?
				OR (rrule IS NOT NULL AND (series_end IS NULL OR series_end>?)))`
			args = []any{fullDay, start, start, start}
		}
	default:
		where, args, order = "1=1", nil, "id"
		if b := q.Get("BeginID"); b != "" {
			where, args = "id>=?", []any{b}
		}
	}
	events, err := queryCalEvents(c.db(), `SELECT `+calEventCols+` FROM calendar_events WHERE calendar_id=? AND `+where+
		` ORDER BY `+order+` LIMIT ? OFFSET ?`, append(append([]any{calID}, args...), size+1, page*size)...)
	if err != nil {
		return nil, err
	}
	more := 0
	if int64(len(events)) > size {
		events, more = events[:size], 1
	}
	out, err := calendarEventsJSON(c.db(), c.userID, events, metaOnly)
	if err != nil {
		return nil, err
	}
	return J{"Events": out, "More": more}, nil
}

func (s *Server) getCalendarEvent(c *ctx) (J, error) {
	calID := c.r.PathValue("calendarID")
	if _, err := c.calendarMember(c.db(), calID, calPermRead); err != nil {
		return nil, err
	}
	e, err := loadCalEvent(c.db(), calID, c.r.PathValue("eventID"))
	if err != nil {
		return nil, err
	}
	if err := personalizeEvents(c.db(), c.userID, e); err != nil {
		return nil, err
	}
	out, err := calendarEventJSON(c.db(), e)
	if err != nil {
		return nil, err
	}
	return J{"Event": out}, nil
}

// countCalendarEvents counts a calendar's events, single edits included,
// for the export's progress (ExportingModalContent).
func (s *Server) countCalendarEvents(c *ctx) (J, error) {
	calID := c.r.PathValue("calendarID")
	if _, err := c.calendarMember(c.db(), calID, calPermRead); err != nil {
		return nil, err
	}
	var n int64
	if err := c.db().QueryRow(`SELECT COUNT(*) FROM calendar_events WHERE calendar_id=?`, calID).Scan(&n); err != nil {
		return nil, err
	}
	return J{"Total": n}, nil
}

// calendarEventIDs lists a calendar's event IDs in order, Limit at a time
// after AfterID (export and encrypted search page this way).
func (s *Server) calendarEventIDs(c *ctx) (J, error) {
	calID := c.r.PathValue("calendarID")
	if _, err := c.calendarMember(c.db(), calID, calPermRead); err != nil {
		return nil, err
	}
	limit, err := queryInt(c, "Limit", calEventsPageSize)
	if err != nil {
		return nil, err
	}
	if limit < 1 || limit > calEventsMaxPageSize {
		return nil, errBadInput
	}
	rows, err := c.db().Query(`SELECT id FROM calendar_events WHERE calendar_id=? AND id>? ORDER BY id LIMIT ?`,
		calID, c.r.URL.Query().Get("AfterID"), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return J{"IDs": ids}, nil
}

// ---- events/sync ----

// syncEventData is the Event of one events/sync operation
// (CreateOrUpdateCalendarEventData, and UID, SharedEventID and
// SourceCalendarID when it links to an existing event). Absent fields keep
// their stored value on update.
type syncEventData struct {
	Permissions              *int
	IsOrganizer              *int
	IsPersonalSingleEdit     *bool
	CalendarKeyPacket        *string
	SharedKeyPacket          *string
	CalendarEventContent     *[]syncCard
	SharedEventContent       *[]syncCard
	AttendeesEventContent    *[]syncCard
	Notifications            json.RawMessage
	Color                    json.RawMessage
	UID, SharedEventID       string
	SourceCalendarID         string
	AddedProtonAttendees     json.RawMessage
	RemovedAttendeeAddresses []string
}

// syncOp is one operation of events/sync: create {Overwrite, Event},
// create linked {Overwrite, Event with UID and SharedEventID}, update {ID,
// Event} or delete {ID, DeletionReason}.
type syncOp struct {
	ID             string
	Overwrite      int
	DeletionReason *int
	Event          json.RawMessage
}

// syncCalendarEvents applies a batch of creations, updates and deletions
// (syncMultipleEvents). Each operation answers on its own, as on Proton: a
// refused one does not undo the others ({Code: 1001, Responses: [{Index,
// Response: {Code, Event | Error}}]}).
func (s *Server) syncCalendarEvents(c *ctx) (J, error) {
	calID := c.r.PathValue("calendarID")
	var req struct {
		MemberID string
		IsImport int
		Events   []json.RawMessage
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if len(req.Events) == 0 || len(req.Events) > calSyncMaxEvents {
		return nil, errBadInput
	}
	var responses []J
	err := s.st.TxContext(store.WithLocks(c.Context(), requestLocks(c)...), func(tx *sql.Tx) error {
		responses = make([]J, 0, len(req.Events))
		c.heldMails = nil
		if _, err := c.calendarMember(tx, calID, calPermWrite); err != nil {
			return err
		}
		m, err := scanCalMember(tx.QueryRow(`SELECT `+calMemberCols+` FROM calendar_members WHERE id=? AND calendar_id=? AND user_id=?`,
			req.MemberID, calID, c.userID))
		if errors.Is(err, sql.ErrNoRows) {
			return errf(http.StatusUnprocessableEntity, codeInvalidValue, "Member not found")
		}
		if err != nil {
			return err
		}
		if m.Permissions&calPermWrite == 0 {
			return errCalendarPermission
		}
		for i, raw := range req.Events {
			if _, err := tx.Exec(`SAVEPOINT calendar_sync_op`); err != nil {
				return err
			}
			mails := len(c.heldMails)
			ev, err := s.syncCalendarOp(c, tx, m, raw)
			var ae *apiError
			if errors.As(err, &ae) {
				c.heldMails = c.heldMails[:mails]
				if _, err := tx.Exec(`ROLLBACK TO SAVEPOINT calendar_sync_op`); err != nil {
					return err
				}
				if _, err := tx.Exec(`RELEASE SAVEPOINT calendar_sync_op`); err != nil {
					return err
				}
				responses = append(responses, J{"Index": i, "Response": J{"Code": ae.Code, "Error": ae.Message}})
				continue
			}
			if err != nil {
				return err
			}
			if _, err := tx.Exec(`RELEASE SAVEPOINT calendar_sync_op`); err != nil {
				return err
			}
			res := J{"Code": codeOK}
			if ev != nil {
				res["Event"] = ev
			}
			responses = append(responses, J{"Index": i, "Response": res})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.sendHeldMails(c)
	return J{"Code": codeOKMany, "Responses": responses}, nil
}

// syncCalendarOp applies one operation and returns the event as it now is
// (nil for a deletion). An *apiError refuses this operation only.
func (s *Server) syncCalendarOp(c *ctx, tx *sql.Tx, m *calMember, raw json.RawMessage) (J, error) {
	var op syncOp
	if err := json.Unmarshal(raw, &op); err != nil {
		return nil, errBadInput
	}
	var data syncEventData
	hasEvent := len(op.Event) > 0 && string(op.Event) != "null"
	if hasEvent {
		if err := json.Unmarshal(op.Event, &data); err != nil {
			return nil, errBadInput
		}
		if err := checkLengths(&data); err != nil {
			return nil, err
		}
	}
	switch {
	case op.ID != "" && !hasEvent:
		return nil, s.deleteCalendarEventOp(c, tx, m, op.ID)
	case op.ID != "":
		return s.updateCalendarEventOp(c, tx, m, op.ID, &data, op.Event)
	case hasEvent:
		return s.createCalendarEventOp(c, tx, m, op.Overwrite == 1, &data, op.Event)
	}
	return nil, errBadInput
}

// checkCards refuses malformed cards and returns them as stored, with
// their author.
func checkCards(cards []syncCard, author string) (string, error) {
	out := make([]J, 0, len(cards))
	for _, cd := range cards {
		if cd.Type < calCardClear || cd.Type > calCardEncSigned || cd.Data == "" {
			return "", errBadCard
		}
		if cd.Type == calCardEncrypted || cd.Type == calCardEncSigned {
			if _, err := base64.StdEncoding.DecodeString(cd.Data); err != nil {
				return "", errBadCard
			}
		}
		var sig any
		if cd.Signature != nil {
			sig = *cd.Signature
		}
		if (cd.Type == calCardSigned || cd.Type == calCardEncSigned) && (cd.Signature == nil || *cd.Signature == "") {
			return "", errBadCard
		}
		out = append(out, J{"Type": cd.Type, "Data": cd.Data, "Signature": sig, "Author": author})
	}
	b, err := json.Marshal(out)
	return string(b), err
}

// storedCards reads stored cards back as the client sent them.
func storedCards(s string) []syncCard {
	var cards []syncCard
	_ = json.Unmarshal([]byte(s), &cards)
	return cards
}

// hasEncrypted tells whether a card list has a card encrypted with a
// session key.
func hasEncrypted(cards []syncCard) bool {
	for _, cd := range cards {
		if cd.Type == calCardEncrypted || cd.Type == calCardEncSigned {
			return true
		}
	}
	return false
}

func checkKeyPacket(p *string) error {
	if p == nil {
		return nil
	}
	if b, err := base64.StdEncoding.DecodeString(*p); err != nil || len(b) == 0 {
		return errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid key packet")
	}
	return nil
}

// checkEventNotifications reads a Notifications field: absent (keep), null
// (the calendar's defaults) or a list of {Type, Trigger}.
func checkEventNotifications(raw json.RawMessage) (set bool, v sql.NullString, err error) {
	if len(raw) == 0 {
		return false, v, nil
	}
	if string(raw) == "null" {
		return true, v, nil
	}
	var list []struct {
		Type    int
		Trigger string
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return false, v, errBadInput
	}
	for _, n := range list {
		if n.Type < 0 || n.Type > 1 || n.Trigger == "" || len(n.Trigger) > 64 {
			return false, v, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid notification")
		}
	}
	if len(list) > 10 {
		return false, v, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Too many notifications")
	}
	out := make([]J, 0, len(list))
	for _, n := range list {
		out = append(out, J{"Type": n.Type, "Trigger": n.Trigger})
	}
	b, _ := json.Marshal(out)
	return true, sql.NullString{String: string(b), Valid: true}, nil
}

// checkColor reads a Color field: absent (keep), null or a string.
func checkColor(raw json.RawMessage) (set bool, v sql.NullString, err error) {
	if len(raw) == 0 {
		return false, v, nil
	}
	if string(raw) == "null" {
		return true, v, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil || len(s) > 32 {
		return false, v, errBadInput
	}
	if s == "" {
		return true, v, nil
	}
	return true, sql.NullString{String: s, Valid: true}, nil
}

// changesAttendees tells whether an operation adds or removes attendees.
func (d *syncEventData) changesAttendees() bool {
	added := strings.TrimSpace(string(d.AddedProtonAttendees))
	return len(d.RemovedAttendeeAddresses) > 0 || (added != "" && added != "null" && added != "[]")
}

// findDuplicate returns the ID of the calendar's event with the same UID
// and RecurrenceID, or "".
func findDuplicate(q querier, calendarID string, m *calEventMeta) (string, error) {
	var id string
	var err error
	if m.RecurrenceID.Valid {
		err = q.QueryRow(`SELECT id FROM calendar_events WHERE calendar_id=? AND uid=? AND recurrence_id=? LIMIT 1`,
			calendarID, m.UID, m.RecurrenceID.Int64).Scan(&id)
	} else {
		err = q.QueryRow(`SELECT id FROM calendar_events WHERE calendar_id=? AND uid=? AND recurrence_id IS NULL LIMIT 1`,
			calendarID, m.UID).Scan(&id)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

func (s *Server) createCalendarEventOp(c *ctx, tx *sql.Tx, m *calMember, overwrite bool, d *syncEventData, raw json.RawMessage) (J, error) {
	linked := d.SharedEventID != ""
	if d.SharedKeyPacket == nil || *d.SharedKeyPacket == "" {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Missing shared key packet")
	}
	if err := checkKeyPacket(d.SharedKeyPacket); err != nil {
		return nil, err
	}
	if err := checkKeyPacket(d.CalendarKeyPacket); err != nil {
		return nil, err
	}
	var shared []syncCard
	var sharedJSON string
	var err error
	if linked {
		// A SharedEventID joins the new event to an existing one: its
		// attendees, their answers and the organizer's updates and
		// cancellation. Only someone who may write to a calendar that holds
		// the event may link to it (moving it to another calendar, or an
		// invitee's own copy). Reading a shared calendar is not enough:
		// otherwise a viewer could make their own event the organizer's
		// copy and change or delete the invitations in other calendars.
		where, args := "", []any{d.SharedEventID, c.userID, calPermWrite}
		if d.SourceCalendarID != "" {
			where, args = " AND e.calendar_id=?", append(args, d.SourceCalendarID)
		}
		err := tx.QueryRow(`SELECT e.shared_cards FROM calendar_events e WHERE e.shared_event_id=?
			AND EXISTS (SELECT 1 FROM calendar_members cm WHERE cm.calendar_id=e.calendar_id AND cm.user_id=?
				AND cm.permissions & ? <> 0)`+where+
			` ORDER BY e.create_time LIMIT 1`, args...).Scan(&sharedJSON)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errf(http.StatusUnprocessableEntity, codeNotExists, "Linked event not found")
		}
		if err != nil {
			return nil, err
		}
	}
	switch {
	case d.SharedEventContent != nil:
		shared = *d.SharedEventContent
		if sharedJSON, err = checkCards(shared, m.Email); err != nil {
			return nil, err
		}
	case linked:
		// An event moved to another calendar, or an invitee's copy, keeps the
		// shared part of the event it links to.
		shared = storedCards(sharedJSON)
	default:
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Missing shared event content")
	}
	var calCards, attCards []syncCard
	if d.CalendarEventContent != nil {
		calCards = *d.CalendarEventContent
	}
	if d.AttendeesEventContent != nil {
		attCards = *d.AttendeesEventContent
	}
	if hasEncrypted(calCards) && d.CalendarKeyPacket == nil {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Missing calendar key packet")
	}
	calJSON, err := checkCards(calCards, m.Email)
	if err != nil {
		return nil, err
	}
	attJSON, err := checkCards(attCards, m.Email)
	if err != nil {
		return nil, err
	}
	meta, err := eventMeta(shared, calCards)
	if err != nil {
		return nil, err
	}
	if linked && d.UID != "" && d.UID != meta.UID {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "UID does not match the event")
	}
	setN, notif, err := checkEventNotifications(d.Notifications)
	if err != nil {
		return nil, err
	}
	setC, color, err := checkColor(d.Color)
	if err != nil {
		return nil, err
	}
	if dup, err := findDuplicate(tx, m.CalendarID, meta); err != nil {
		return nil, err
	} else if dup != "" {
		if !overwrite {
			return nil, errf(http.StatusUnprocessableEntity, codeAlreadyExists, "An event with this UID already exists in the calendar")
		}
		if err := s.deleteCalendarEventOp(c, tx, m, dup); err != nil {
			return nil, err
		}
	}
	id, sharedID, now := store.NewID(), store.NewID(), store.Now()
	if linked {
		sharedID = d.SharedEventID
	}
	perms, isOrganizer, single := 1, 1, 0
	if d.Permissions != nil {
		perms = *d.Permissions
	}
	if d.IsOrganizer != nil {
		isOrganizer = *d.IsOrganizer
	}
	if d.IsPersonalSingleEdit != nil && *d.IsPersonalSingleEdit {
		single = 1
	}
	alarms, err := trackEventAlarms(tx, m.CalendarID, meta.UID)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`INSERT INTO calendar_events(id, calendar_id, shared_event_id, uid, author, permissions, is_organizer,
		is_personal_single_edit, start_time, start_timezone, end_time, end_timezone, full_day, rrule, recurrence_id, exdates,
		series_end, calendar_key_packet, shared_key_packet, calendar_cards, shared_cards, attendees_cards,
		create_time, modify_time) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		id, m.CalendarID, sharedID, meta.UID, m.Email, perms, isOrganizer, single, meta.StartTime, meta.StartTimezone,
		meta.EndTime, meta.EndTimezone, meta.FullDay, meta.RRule, meta.RecurrenceID, meta.Exdates, meta.SeriesEnd,
		ptrNull(d.CalendarKeyPacket), *d.SharedKeyPacket, calJSON, sharedJSON, attJSON, now, now); err != nil {
		return nil, err
	}
	// The reminders and colour sent are the creator's own.
	if err := savePersonalPart(tx, m, &calEvent{ID: id}, setN, notif, setC, color); err != nil {
		return nil, err
	}
	if err := alarms.flush(tx); err != nil {
		return nil, err
	}
	if err := addCalendarModelEvent(c.Context(), tx, m.CalendarID, calModelEvent, id, calActionCreate, ""); err != nil {
		return nil, err
	}
	hook := calendarEventHook{CalendarID: m.CalendarID, EventID: id, SharedEventID: sharedID, UID: meta.UID,
		MemberID: m.ID, Created: true, Raw: raw}
	return s.afterCalendarEventSaved(c, tx, hook, d)
}

func ptrNull(p *string) sql.NullString {
	if p == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: *p, Valid: true}
}

// afterCalendarEventSaved runs the hooks of a created or updated event and
// returns its JSON.
func (s *Server) afterCalendarEventSaved(c *ctx, tx *sql.Tx, hook calendarEventHook, d *syncEventData) (J, error) {
	if h := calendarSyncHooks.onEventSaved; h != nil {
		if err := h(c, tx, hook); err != nil {
			return nil, err
		}
	}
	if h := calendarSyncHooks.onAttendeesAdded; h != nil && d.changesAttendees() {
		if err := h(c, tx, hook); err != nil {
			return nil, err
		}
	}
	e, err := loadCalEvent(tx, hook.CalendarID, hook.EventID)
	if err != nil {
		return nil, err
	}
	if err := personalizeEvents(tx, c.userID, e); err != nil {
		return nil, err
	}
	return calendarEventJSON(tx, e)
}

func (s *Server) updateCalendarEventOp(c *ctx, tx *sql.Tx, m *calMember, id string, d *syncEventData, raw json.RawMessage) (J, error) {
	e, err := loadCalEvent(tx, m.CalendarID, id)
	if err != nil {
		return nil, err
	}
	if err := checkKeyPacket(d.SharedKeyPacket); err != nil {
		return nil, err
	}
	if err := checkKeyPacket(d.CalendarKeyPacket); err != nil {
		return nil, err
	}
	// Attendees may not change the shared part, and leave it out: the
	// stored one stays. The calendar and attendee parts are sent whole
	// whenever they hold anything, so a missing one is now empty.
	sharedJSON := e.SharedCards
	shared := storedCards(e.SharedCards)
	if d.SharedEventContent != nil {
		shared = *d.SharedEventContent
		if sharedJSON, err = checkCards(shared, m.Email); err != nil {
			return nil, err
		}
	}
	var calCards, attCards []syncCard
	if d.CalendarEventContent != nil {
		calCards = *d.CalendarEventContent
	}
	if d.AttendeesEventContent != nil {
		attCards = *d.AttendeesEventContent
	}
	calKey := e.CalendarKeyPacket
	if d.CalendarKeyPacket != nil {
		calKey = ptrNull(d.CalendarKeyPacket)
	}
	if hasEncrypted(calCards) && !calKey.Valid {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Missing calendar key packet")
	}
	sharedKey := e.SharedKeyPacket
	if d.SharedKeyPacket != nil {
		sharedKey = ptrNull(d.SharedKeyPacket)
	}
	calJSON, err := checkCards(calCards, m.Email)
	if err != nil {
		return nil, err
	}
	attJSON, err := checkCards(attCards, m.Email)
	if err != nil {
		return nil, err
	}
	meta, err := eventMeta(shared, calCards)
	if err != nil {
		return nil, err
	}
	// The reminders and colour sent are the editor's own (saved below); the
	// event's columns keep what they held for the other members.
	setN, notif, err := checkEventNotifications(d.Notifications)
	if err != nil {
		return nil, err
	}
	setC, color, err := checkColor(d.Color)
	if err != nil {
		return nil, err
	}
	if d.Permissions != nil {
		e.Permissions = *d.Permissions
	}
	if d.IsOrganizer != nil {
		e.IsOrganizer = *d.IsOrganizer
	}
	if d.IsPersonalSingleEdit != nil {
		e.IsPersonalSingleEdit = 0
		if *d.IsPersonalSingleEdit {
			e.IsPersonalSingleEdit = 1
		}
	}
	alarms, err := trackEventAlarms(tx, m.CalendarID, e.UID, meta.UID)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`UPDATE calendar_events SET uid=?, author=?, permissions=?, is_organizer=?, is_personal_single_edit=?,
		start_time=?, start_timezone=?, end_time=?, end_timezone=?, full_day=?, rrule=?, recurrence_id=?, exdates=?, series_end=?,
		calendar_key_packet=?, shared_key_packet=?, color=?, notifications=?, calendar_cards=?, shared_cards=?, attendees_cards=?,
		modify_time=? WHERE id=?`,
		meta.UID, m.Email, e.Permissions, e.IsOrganizer, e.IsPersonalSingleEdit, meta.StartTime, meta.StartTimezone,
		meta.EndTime, meta.EndTimezone, meta.FullDay, meta.RRule, meta.RecurrenceID, meta.Exdates, meta.SeriesEnd,
		calKey, sharedKey, e.Color, e.Notifications, calJSON, sharedJSON, attJSON, store.Now(), e.ID); err != nil {
		return nil, err
	}
	if err := savePersonalPart(tx, m, e, setN, notif, setC, color); err != nil {
		return nil, err
	}
	if err := alarms.flush(tx); err != nil {
		return nil, err
	}
	if err := addCalendarModelEvent(c.Context(), tx, m.CalendarID, calModelEvent, e.ID, calActionUpdate, ""); err != nil {
		return nil, err
	}
	hook := calendarEventHook{CalendarID: m.CalendarID, EventID: e.ID, SharedEventID: e.SharedEventID, UID: meta.UID,
		MemberID: m.ID, Raw: raw}
	return s.afterCalendarEventSaved(c, tx, hook, d)
}

func (s *Server) deleteCalendarEventOp(c *ctx, tx *sql.Tx, m *calMember, id string) error {
	e, err := loadCalEvent(tx, m.CalendarID, id)
	if err != nil {
		return err
	}
	alarms, err := trackEventAlarms(tx, m.CalendarID, e.UID)
	if err != nil {
		return err
	}
	if h := calendarSyncHooks.onEventDeleted; h != nil {
		hook := calendarEventHook{CalendarID: m.CalendarID, EventID: e.ID, SharedEventID: e.SharedEventID, UID: e.UID, MemberID: m.ID}
		if err := h(c, tx, hook); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM calendar_events WHERE id=?`, e.ID); err != nil {
		return err
	}
	if err := deletePersonalParts(tx, e.ID); err != nil {
		return err
	}
	if err := alarms.flush(tx); err != nil {
		return err
	}
	return addCalendarModelEvent(c.Context(), tx, m.CalendarID, calModelEvent, e.ID, calActionDelete, "")
}

// ---- The calendar's own event loop (modelevents) ----

// calendarModelEventObjects describes the kinds of calendar loop entries
// that other files serve (public links, subscriptions: calendar_collab.go),
// with the response field and the object of one entry, merged into
// {ID, Action}. errNotFound reports the object deleted. Alarms, which are
// per member, are calendarAlarmEntries'.
var calendarModelEventObjects = map[int]struct {
	Field string
	JSON  func(q querier, m *calMember, objectID string) (J, error)
}{}

// eventCursor reads an event loop cursor; ok is false for one this server
// never issued (not a number, or past the newest entry).
func eventCursor(v string, newest int64) (since int64, ok bool) {
	since, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	return since, err == nil && since >= 0 && since <= newest
}

func (s *Server) latestCalendarModelEvent(q querier, calendarID string) (string, error) {
	var id int64
	err := q.QueryRow(`SELECT COALESCE(MAX(id),0) FROM calendar_model_events WHERE calendar_id=?`, calendarID).Scan(&id)
	return strconv.FormatInt(id, 10), err
}

func (s *Server) calendarModelLatest(c *ctx) (J, error) {
	calID := c.r.PathValue("calendarID")
	if _, err := c.calendarMember(c.db(), calID, 0); err != nil {
		return nil, err
	}
	id, err := s.latestCalendarModelEvent(c.db(), calID)
	if err != nil {
		return nil, err
	}
	return J{"CalendarModelEventID": id}, nil
}

// coalesceActions folds a page's changes of each object into one, oldest
// object first: the last action wins, except that an object created and
// then updated is still new to the client.
type coalesced struct {
	ids     []string
	actions map[string]int
}

func (co *coalesced) add(id string, action int) {
	if co.actions == nil {
		co.actions = map[string]int{}
	}
	prev, seen := co.actions[id]
	if !seen {
		co.ids = append(co.ids, id)
	} else if prev == calActionCreate && action == calActionUpdate {
		action = calActionCreate
	}
	co.actions[id] = action
}

// calendarModelSettingsJSON is a member's settings of a calendar
// (CalendarSettings), looked up by the settings' or the member's ID.
func calendarModelSettingsJSON(q querier, calendarID, id string) (memberID string, out J, err error) {
	var sid, calID string
	var duration, busy int
	var part, full string
	err = q.QueryRow(`SELECT id, member_id, calendar_id, default_event_duration, default_part_day_notifications,
		default_full_day_notifications, makes_user_busy FROM calendar_settings WHERE calendar_id=? AND (id=? OR member_id=?)`,
		calendarID, id, id).Scan(&sid, &memberID, &calID, &duration, &part, &full, &busy)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, errNotFound
	}
	if err != nil {
		return "", nil, err
	}
	return memberID, J{"ID": sid, "CalendarID": calID, "MemberID": memberID, "DefaultEventDuration": duration,
		"DefaultPartDayNotifications": rawJSON(part, "[]"), "DefaultFullDayNotifications": rawJSON(full, "[]"),
		"MakesUserBusy": busy}, nil
}

// calendarModelEvents answers one page of a calendar's own event loop
// (CalendarEventLoop): CalendarEvents [{ID, Action, Event}] with events
// without their cards, CalendarKeys [{ID, Key}], and the caller's own
// CalendarSettings [{CalendarSettings}] and CalendarAlarms
// [{ID, Action, Alarm}] (calendar_alarm_events.go). A cursor this server never issued
// answers Refresh with the full-refresh bit.
func (s *Server) calendarModelEvents(c *ctx) (J, error) {
	calID := c.r.PathValue("calendarID")
	self, err := c.calendarMember(c.db(), calID, 0)
	if err != nil {
		return nil, err
	}
	latest, err := s.latestCalendarModelEvent(c.db(), calID)
	if err != nil {
		return nil, err
	}
	res := J{"CalendarEvents": []J{}, "CalendarKeys": []J{}, "CalendarSettings": []J{}, "More": 0, "Refresh": 0}
	var newest int64
	if err := c.db().QueryRow(`SELECT COALESCE(MAX(id),0) FROM calendar_model_events`).Scan(&newest); err != nil {
		return nil, err
	}
	since, ok := eventCursor(c.r.PathValue("eventID"), newest)
	if !ok {
		res["CalendarModelEventID"], res["Refresh"] = latest, calRefreshAll
		return res, nil
	}
	members, err := calendarMembersCtx(c.Context(), c.db(), calID)
	if err != nil {
		return nil, err
	}
	own := map[string]*calMember{}
	var first *calMember
	for _, m := range members {
		if m.UserID == c.userID {
			own[m.ID] = m
			if first == nil {
				first = m
			}
		}
	}
	own[self.ID] = self
	// Other members' entries (their settings and alarms) are left out in
	// the query, so that they never take up the caller's page.
	args := []any{calID, since}
	for id := range own {
		args = append(args, id)
	}
	args = append(args, calModelEventsPage+1)
	rows, err := c.db().Query(`SELECT id, kind, object_id, action, member_id FROM calendar_model_events
		WHERE calendar_id=? AND id>? AND (member_id='' OR member_id IN (?`+strings.Repeat(",?", len(own)-1)+`))
		ORDER BY id LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	last, n, more := since, 0, 0
	kinds := map[int]*coalesced{}
	var order []int
	for rows.Next() {
		var id int64
		var kind, action int
		var object, member string
		if err := rows.Scan(&id, &kind, &object, &action, &member); err != nil {
			rows.Close()
			return nil, err
		}
		if n == calModelEventsPage {
			more = 1
			break
		}
		n++
		last = id
		if kinds[kind] == nil {
			kinds[kind] = &coalesced{}
			order = append(order, kind)
		}
		kinds[kind].add(object, action)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Retention deleted entries after this cursor (retention.go): reload.
	// Read after the page, so a deletion meanwhile is noticed.
	if floor, err := eventFloor(c.db(), calendarSyncLog.prefix, calID); err != nil {
		return nil, err
	} else if since < floor {
		res["CalendarModelEventID"], res["Refresh"] = latest, calRefreshAll
		return res, nil
	}
	// Past the last page the cursor moves over the other members' entries
	// too, up to the newest entry read before the page, so that it never
	// lags behind retention for want of entries of the caller's.
	if latestID, _ := strconv.ParseInt(latest, 10, 64); more == 0 && latestID > last {
		last = latestID
	}
	res["CalendarModelEventID"], res["More"] = strconv.FormatInt(last, 10), more
	sort.Ints(order)
	for _, kind := range order {
		co := kinds[kind]
		switch kind {
		case calModelEvent:
			out := []J{}
			for _, id := range co.ids {
				e, err := loadCalEvent(c.db(), calID, id)
				if errors.Is(err, errNotFound) || co.actions[id] == calActionDelete {
					out = append(out, J{"ID": id, "Action": calActionDelete})
					continue
				}
				if err != nil {
					return nil, err
				}
				if err := personalizeEvents(c.db(), c.userID, e); err != nil {
					return nil, err
				}
				out = append(out, J{"ID": id, "Action": co.actions[id], "Event": calendarEventMetaJSON(e)})
			}
			res["CalendarEvents"] = out
		case calModelKey:
			out := []J{}
			for _, id := range co.ids {
				var passID, key string
				var flags int
				err := c.db().QueryRow(`SELECT passphrase_id, private_key, flags FROM calendar_keys WHERE id=? AND calendar_id=?`,
					id, calID).Scan(&passID, &key, &flags)
				if errors.Is(err, sql.ErrNoRows) || co.actions[id] == calActionDelete {
					out = append(out, J{"ID": id, "Action": calActionDelete})
					continue
				}
				if err != nil {
					return nil, err
				}
				out = append(out, J{"ID": id, "Action": co.actions[id], "Key": J{"ID": id, "CalendarID": calID,
					"PrivateKey": key, "PassphraseID": passID, "Flags": flags}})
			}
			res["CalendarKeys"] = out
		case calModelSettings:
			out := []J{}
			for _, id := range co.ids {
				member, set, err := calendarModelSettingsJSON(c.db(), calID, id)
				if errors.Is(err, errNotFound) {
					continue // settings go with their member
				}
				if err != nil {
					return nil, err
				}
				if own[member] == nil {
					continue
				}
				out = append(out, J{"CalendarSettings": set})
			}
			res["CalendarSettings"] = out
		case calModelAlarm:
			res["CalendarAlarms"] = calendarAlarmEntries(calID, self, co)
		default:
			obj, ok := calendarModelEventObjects[kind]
			if !ok || first == nil {
				continue
			}
			out := []J{}
			for _, id := range co.ids {
				item := J{"ID": id, "Action": co.actions[id]}
				if co.actions[id] != calActionDelete {
					j, err := obj.JSON(c.db(), first, id)
					if errors.Is(err, errNotFound) {
						item["Action"] = calActionDelete
					} else if err != nil {
						return nil, err
					}
					for k, v := range j {
						item[k] = v
					}
				}
				out = append(out, item)
			}
			res[obj.Field] = out
		}
	}
	return res, nil
}

// ---- The calendar/v6 account event loop ----

// calendarV6Latest is the newest account event of the user. The calendar
// v6 loop reads the calendar kinds of the same account events as core/v4
// and v5 (calendarCoreEvents), so it shares their cursor.
func (s *Server) calendarV6Latest(c *ctx) (J, error) {
	id, err := s.latestUserEvent(c.userID)
	if err != nil {
		return nil, err
	}
	return J{"EventID": id}, nil
}

// calendarV6Events answers one page of the calendar v6 loop
// (CalendarEventV6Response): markers {ID, Action} for Calendars,
// CalendarMembers and CalendarUserSettings, from which the client fetches
// what changed. A calendar or member that is gone, or no longer the
// user's, is reported deleted. A numeric cursor this server never issued
// answers Refresh; anything else is not a cursor and is not found.
func (s *Server) calendarV6Events(c *ctx) (J, error) {
	latest, err := s.latestUserEvent(c.userID)
	if err != nil {
		return nil, err
	}
	res := J{"Calendars": []J{}, "CalendarMembers": []J{}, "CalendarUserSettings": []J{}, "More": 0, "Refresh": 0}
	var newest int64
	if err := c.db().QueryRow(`SELECT COALESCE(MAX(id),0) FROM user_events`).Scan(&newest); err != nil {
		return nil, err
	}
	cursor := c.r.PathValue("id")
	if _, err := strconv.ParseInt(strings.TrimSpace(cursor), 10, 64); err != nil && cursor != noProductEvents {
		// Not a cursor at all. The one the stub of this loop used to hand
		// out (noProductEvents) is answered with a refresh below.
		return nil, errNotFound
	}
	since, ok := eventCursor(cursor, newest)
	if !ok {
		res["EventID"], res["Refresh"] = latest, 1
		return res, nil
	}
	rows, err := c.db().Query(`SELECT id, kind, target FROM user_events WHERE user_id=? AND id>? AND kind IN (?,?,?)
		ORDER BY id LIMIT ?`, c.userID, since, userEventCalendar, userEventCalendarMember, userEventCalendarUserSettings,
		coreEventsPage+1)
	if err != nil {
		return nil, err
	}
	last, n, more := since, 0, 0
	kinds := map[int]*coalesced{userEventCalendar: {}, userEventCalendarMember: {}, userEventCalendarUserSettings: {}}
	for rows.Next() {
		var id int64
		var kind int
		var target string
		if err := rows.Scan(&id, &kind, &target); err != nil {
			rows.Close()
			return nil, err
		}
		if n == coreEventsPage {
			more = 1
			break
		}
		n++
		last = id
		a, obj, ok := strings.Cut(target, ":")
		if !ok {
			continue
		}
		action, _ := strconv.Atoi(a)
		kinds[kind].add(obj, action)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	res["EventID"], res["More"] = strconv.FormatInt(last, 10), more
	markers := func(co *coalesced, gone func(id string) (bool, error)) ([]J, error) {
		out := []J{}
		for _, id := range co.ids {
			action := co.actions[id]
			if action != calActionDelete {
				g, err := gone(id)
				if err != nil {
					return nil, err
				}
				if g {
					action = calActionDelete
				}
			}
			out = append(out, J{"ID": id, "Action": action})
		}
		return out, nil
	}
	exists := func(query string) func(string) (bool, error) {
		return func(id string) (bool, error) {
			var n int
			if err := c.db().QueryRow(query, id, c.userID).Scan(&n); err != nil {
				return false, err
			}
			return n == 0, nil
		}
	}
	if res["Calendars"], err = markers(kinds[userEventCalendar],
		exists(`SELECT COUNT(*) FROM calendar_members WHERE calendar_id=? AND user_id=?`)); err != nil {
		return nil, err
	}
	if res["CalendarMembers"], err = markers(kinds[userEventCalendarMember],
		exists(`SELECT COUNT(*) FROM calendar_members WHERE id=? AND user_id=?`)); err != nil {
		return nil, err
	}
	if res["CalendarUserSettings"], err = markers(kinds[userEventCalendarUserSettings],
		func(string) (bool, error) { return false, nil }); err != nil {
		return nil, err
	}
	return res, nil
}
