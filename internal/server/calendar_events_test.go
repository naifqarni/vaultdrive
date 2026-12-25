package server_test

import (
	"encoding/base64"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ProtonMail/gopenpgp/v2/crypto"
)

// eventSigner signs event cards the way the web client does (signPart): a
// detached signature of the cleartext ICS by the member's address key.
type eventSigner struct {
	t  *testing.T
	kr *crypto.KeyRing
}

func newEventSigner(t *testing.T) *eventSigner {
	t.Helper()
	key, err := crypto.GenerateKey("alice", "alice@example.test", "x25519", 0)
	if err != nil {
		t.Fatal(err)
	}
	kr, err := crypto.NewKeyRing(key)
	if err != nil {
		t.Fatal(err)
	}
	return &eventSigner{t: t, kr: kr}
}

func (s *eventSigner) sign(data string) string {
	s.t.Helper()
	sig, err := s.kr.SignDetached(crypto.NewPlainMessageFromString(data))
	if err != nil {
		s.t.Fatal(err)
	}
	armored, err := sig.GetArmored()
	if err != nil {
		s.t.Fatal(err)
	}
	return armored
}

// vcalendar wraps VEVENT properties the way the client serializes a card
// (getVeventParts, wrap): CRLF lines, a PRODID, one VEVENT.
func vcalendar(props ...string) string {
	return "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Proton AG//web-calendar 5.0.101.3//EN\r\nBEGIN:VEVENT\r\n" +
		strings.Join(props, "\r\n") + "\r\nEND:VEVENT\r\nEND:VCALENDAR"
}

func randB64(n int) string { return base64.StdEncoding.EncodeToString(randBytes(n)) }

// eventData is the Event of a sync operation as createCalendarEvent and
// formatData build it: the shared part signed in clear and encrypted, the
// calendar part signed (when calendarProps is not empty), the key packets.
func (s *eventSigner) eventData(sharedProps, calendarProps []string) J {
	shared := vcalendar(sharedProps...)
	ev := J{
		"Permissions": 1, "IsPersonalSingleEdit": false, "Notifications": nil, "Color": nil,
		"SharedKeyPacket": randB64(32),
		"SharedEventContent": []J{
			{"Type": 2, "Data": shared, "Signature": s.sign(shared)},
			{"Type": 3, "Data": randB64(120), "Signature": s.sign("encrypted")},
		},
		"VideoConferencingData": nil,
	}
	if len(calendarProps) > 0 {
		cal := vcalendar(calendarProps...)
		ev["CalendarEventContent"] = []J{{"Type": 2, "Data": cal, "Signature": s.sign(cal)}}
	}
	return ev
}

// sync sends one events/sync batch and returns its responses.
func (c *client) sync(calendarID, memberID string, ops ...J) []J {
	c.t.Helper()
	res := c.ok("PUT", "/calendar/v1/"+calendarID+"/events/sync", J{"MemberID": memberID, "Events": ops})
	if res["Code"] != float64(1001) {
		c.t.Fatalf("sync: %v", res)
	}
	var out []J
	for i, r := range res["Responses"].([]any) {
		item := r.(J)
		if item["Index"] != float64(i) {
			c.t.Fatalf("sync response %d: %v", i, item)
		}
		out = append(out, item["Response"].(J))
	}
	return out
}

// created syncs one creation and returns the event.
func (c *client) created(calendarID, memberID string, ev J) J {
	c.t.Helper()
	r := c.sync(calendarID, memberID, J{"Overwrite": 0, "Event": ev})[0]
	if r["Code"] != float64(1000) {
		c.t.Fatalf("create: %v", r)
	}
	return r["Event"].(J)
}

func unix(t time.Time) float64 { return float64(t.Unix()) }

func mustZone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// window queries one type of GET events and returns the IDs it lists.
func (c *client) window(calendarID string, start, end time.Time, tz string, typ int) []string {
	c.t.Helper()
	q := url.Values{"Start": {fmt.Sprint(start.Unix())}, "End": {fmt.Sprint(end.Unix())}, "Timezone": {tz},
		"Type": {fmt.Sprint(typ)}, "PageSize": {"100"}, "Page": {"0"}, "MetaDataOnly": {"1"}}
	res := c.ok("GET", "/calendar/v1/"+calendarID+"/events?"+q.Encode(), nil)
	if res["More"] != float64(0) {
		c.t.Fatalf("window: %v", res)
	}
	ids := []string{}
	for _, e := range res["Events"].([]any) {
		ids = append(ids, e.(J)["ID"].(string))
	}
	return ids
}

func sameIDs(got []string, want ...string) bool {
	if len(got) != len(want) {
		return false
	}
	seen := map[string]bool{}
	for _, g := range got {
		seen[g] = true
	}
	for _, w := range want {
		if !seen[w] {
			return false
		}
	}
	return true
}

// events/sync: what the server reads from the signed cards, what it keeps
// and gives back, and per-operation refusals.
func TestCalendarEventsSync(t *testing.T) {
	alice, bob := twoUsers(t)
	s := newEventSigner(t)
	cal, member := alice.newCalendar("Mine")
	zurich := mustZone(t, "Europe/Zurich")

	ev := s.eventData([]string{
		"UID:a1@proton.me", "DTSTAMP:20261201T100000Z",
		"DTSTART;TZID=Europe/Zurich:20261210T090000", "DTEND;TZID=Europe/Zurich:20261210T103000",
		"ORGANIZER;CN=alice:mailto:alice@example.test", "SEQUENCE:0",
	}, []string{"UID:a1@proton.me", "DTSTAMP:20261201T100000Z", "STATUS:CONFIRMED"})
	ev["Color"] = "#DB60D6"
	ev["Notifications"] = []J{{"Type": 1, "Trigger": "-PT15M"}}
	ev["CalendarKeyPacket"] = randB64(32)
	got := alice.created(cal, member, ev)
	for k, want := range map[string]any{
		"CalendarID": cal, "UID": "a1@proton.me", "StartTimezone": "Europe/Zurich", "EndTimezone": "Europe/Zurich",
		"StartTime": unix(time.Date(2026, 12, 10, 9, 0, 0, 0, zurich)), "EndTime": unix(time.Date(2026, 12, 10, 10, 30, 0, 0, zurich)),
		"FullDay": float64(0), "RRule": nil, "RecurrenceID": nil, "Color": "#DB60D6", "Author": "alice@example.test",
		"Permissions": float64(1), "IsOrganizer": float64(1), "IsProtonProtonInvite": float64(0), "IsPersonalSingleEdit": false,
		"AddressID": nil, "AddressKeyPacket": nil, "SharedKeyPacket": ev["SharedKeyPacket"], "CalendarKeyPacket": ev["CalendarKeyPacket"],
	} {
		if fmt.Sprint(got[k]) != fmt.Sprint(want) {
			t.Fatalf("%s = %v, want %v in %v", k, got[k], want, got)
		}
	}
	if ex := got["Exdates"].([]any); len(ex) != 0 {
		t.Fatalf("Exdates: %v", ex)
	}
	if n := got["Notifications"].([]any); len(n) != 1 || n[0].(J)["Trigger"] != "-PT15M" {
		t.Fatalf("Notifications: %v", got["Notifications"])
	}
	if ai := got["AttendeesInfo"].(J); len(ai["Attendees"].([]any)) != 0 || ai["MoreAttendees"] != float64(0) {
		t.Fatalf("AttendeesInfo: %v", ai)
	}
	shared := got["SharedEvents"].([]any)
	if len(shared) != 2 || shared[0].(J)["Author"] != "alice@example.test" || shared[0].(J)["Type"] != float64(2) ||
		shared[0].(J)["Data"] != ev["SharedEventContent"].([]J)[0]["Data"] {
		t.Fatalf("SharedEvents: %v", shared)
	}
	if ce := got["CalendarEvents"].([]any); len(ce) != 1 || ce[0].(J)["Author"] != "alice@example.test" {
		t.Fatalf("CalendarEvents: %v", ce)
	}
	if ae := got["AttendeesEvents"].([]any); len(ae) != 0 {
		t.Fatalf("AttendeesEvents: %v", ae)
	}
	id := got["ID"].(string)
	if one := alice.ok("GET", "/calendar/v1/"+cal+"/events/"+id, nil)["Event"].(J); one["SharedEventID"] != got["SharedEventID"] || one["StartTime"] != got["StartTime"] {
		t.Fatalf("get: %v", one)
	}

	// A batch: a recurring all-day event with exception dates in both
	// signed parts, a duplicate UID (refused alone), an update, a bad card,
	// an unknown ID.
	series := s.eventData([]string{
		"UID:series@proton.me", "DTSTAMP:20261201T100000Z", "DTSTART;VALUE=DATE:20261201",
		"RRULE:FREQ=DAILY;UNTIL=20261231", "EXDATE;VALUE=DATE:20261203,20261205",
	}, []string{"UID:series@proton.me", "DTSTAMP:20261201T100000Z", "EXDATE;VALUE=DATE:20261207"})
	dup := s.eventData([]string{"UID:a1@proton.me", "DTSTAMP:20261201T100000Z", "DTSTART:20261211T080000Z"}, nil)
	moved := s.eventData([]string{
		"UID:a1@proton.me", "DTSTAMP:20261202T100000Z", "DTSTART;TZID=Europe/Zurich:20261211T140000",
		"DTEND;TZID=Europe/Zurich:20261211T150000", "SEQUENCE:1",
	}, nil)
	moved["Color"] = nil
	bad := s.eventData([]string{"UID:bad@proton.me", "DTSTAMP:20261201T100000Z"}, nil) // no DTSTART
	rs := alice.sync(cal, member,
		J{"Overwrite": 0, "Event": series},
		J{"Overwrite": 0, "Event": dup},
		J{"ID": id, "Event": moved},
		J{"Overwrite": 0, "Event": bad},
		J{"ID": "nope", "Event": moved},
	)
	if rs[0]["Code"] != float64(1000) || rs[1]["Code"] != float64(2500) || rs[2]["Code"] != float64(1000) ||
		rs[3]["Code"] != float64(2001) || rs[4]["Code"] != float64(2501) || rs[1]["Error"] == nil {
		t.Fatalf("batch: %v", rs)
	}
	se := rs[0]["Event"].(J)
	day := func(d int) float64 { return unix(time.Date(2026, 12, d, 0, 0, 0, 0, time.UTC)) }
	if se["FullDay"] != float64(1) || se["StartTime"] != day(1) || se["EndTime"] != day(2) || se["StartTimezone"] != "UTC" ||
		se["RRule"] != "FREQ=DAILY;UNTIL=20261231" || fmt.Sprint(se["Exdates"]) != fmt.Sprint([]any{day(3), day(5), day(7)}) {
		t.Fatalf("all-day series: %v", se)
	}
	up := rs[2]["Event"].(J)
	if up["ID"] != id || up["StartTime"] != unix(time.Date(2026, 12, 11, 14, 0, 0, 0, zurich)) || up["Color"] != nil ||
		up["CalendarKeyPacket"] != ev["CalendarKeyPacket"] || len(up["CalendarEvents"].([]any)) != 0 ||
		up["Notifications"] != nil {
		t.Fatalf("update: %v", up)
	}
	// Overwrite replaces the event with the same UID.
	over := alice.sync(cal, member, J{"Overwrite": 1, "Event": dup})[0]
	if over["Code"] != float64(1000) || over["Event"].(J)["ID"] == id {
		t.Fatalf("overwrite: %v", over)
	}
	alice.refused("GET", "/calendar/v1/"+cal+"/events/"+id, nil, 422, 2501)
	// Delete.
	if d := alice.sync(cal, member, J{"ID": se["ID"], "DeletionReason": 0})[0]; d["Code"] != float64(1000) || d["Event"] != nil {
		t.Fatalf("delete: %v", d)
	}
	alice.refused("GET", "/calendar/v1/"+cal+"/events/"+se["ID"].(string), nil, 422, 2501)
	if n := alice.ok("GET", "/calendar/v1/"+cal+"/events/count", nil)["Total"]; n != float64(1) {
		t.Fatalf("count: %v", n)
	}

	// Moving an event to another calendar links a copy to the same shared
	// part (create-linked, then delete in the source).
	other, otherMember := alice.newCalendar("Other")
	src := over["Event"].(J)
	linked := J{"Permissions": 1, "SharedKeyPacket": randB64(32), "UID": "a1@proton.me", "SharedEventID": src["SharedEventID"],
		"SourceCalendarID": cal, "Notifications": nil, "Color": "#AB2020", "IsOrganizer": 1}
	ln := alice.sync(other, otherMember, J{"Event": linked})[0]
	le, _ := ln["Event"].(J)
	if ln["Code"] != float64(1000) || le["SharedEventID"] != src["SharedEventID"] || le["StartTime"] != src["StartTime"] ||
		le["CalendarID"] != other || fmt.Sprint(le["SharedEvents"]) != fmt.Sprint(src["SharedEvents"]) {
		t.Fatalf("create linked: %v", ln)
	}
	linked["SharedEventID"] = "unknown"
	if r := alice.sync(other, otherMember, J{"Event": linked})[0]; r["Code"] != float64(2501) {
		t.Fatalf("linked to nothing: %v", r)
	}

	// Refusals: another account, a member of another calendar, a bad body.
	bobCal, bobMember := bob.newCalendar("Bob's")
	bob.refused("PUT", "/calendar/v1/"+cal+"/events/sync", J{"MemberID": member, "Events": []J{{"Event": ev}}}, 422, 2501)
	bob.refused("PUT", "/calendar/v1/"+cal+"/events/sync", J{"MemberID": bobMember, "Events": []J{{"Event": ev}}}, 422, 2501)
	alice.refused("PUT", "/calendar/v1/"+cal+"/events/sync", J{"MemberID": otherMember, "Events": []J{{"Event": ev}}}, 422, 2001)
	alice.refused("PUT", "/calendar/v1/"+bobCal+"/events/sync", J{"MemberID": bobMember, "Events": []J{{"Event": ev}}}, 422, 2501)
	alice.refused("PUT", "/calendar/v1/"+cal+"/events/sync", J{"MemberID": member, "Events": []J{}}, 422, 2001)
	for _, p := range []string{"/events/" + src["ID"].(string), "/events/count", "/events/ids", "/events?UID=a1%40proton.me"} {
		bob.refused("GET", "/calendar/v1/"+cal+p, nil, 422, 2501)
	}
	// Linking needs access to the source.
	bobLinked := J{"SharedKeyPacket": randB64(32), "UID": "a1@proton.me", "SharedEventID": src["SharedEventID"]}
	if r := bob.sync(bobCal, bobMember, J{"Event": bobLinked})[0]; r["Code"] != float64(2501) {
		t.Fatalf("bob links alice's event: %v", r)
	}
}

// GET events: the four window types the calendar app merges, recurring
// series that began long before the window, single edits sharing the
// series' UID, the UID form, export paging, ids.
func TestCalendarEventsWindows(t *testing.T) {
	alice, _ := twoUsers(t)
	s := newEventSigner(t)
	cal, member := alice.newCalendar("Mine")
	mk := func(props ...string) string {
		return alice.created(cal, member, s.eventData(append([]string{"DTSTAMP:20261201T100000Z"}, props...), nil))["ID"].(string)
	}
	inside := mk("UID:inside", "DTSTART;TZID=Europe/Zurich:20261210T090000", "DTEND;TZID=Europe/Zurich:20261210T100000")
	across := mk("UID:across", "DTSTART:20261206T200000Z", "DTEND:20261207T020000Z")
	_ = mk("UID:before", "DTSTART:20261201T100000Z", "DTEND:20261201T110000Z")
	_ = mk("UID:after", "DTSTART:20261215T100000Z", "DTEND:20261215T110000Z")
	weekly := mk("UID:weekly", "DTSTART;TZID=America/New_York:20260605T180000", "DTEND;TZID=America/New_York:20260605T190000",
		"RRULE:FREQ=WEEKLY;BYDAY=FR")
	_ = mk("UID:ended", "DTSTART:20260302T090000Z", "RRULE:FREQ=WEEKLY;UNTIL=20260601T000000Z")
	_ = mk("UID:counted-out", "DTSTART:20261101T090000Z", "RRULE:FREQ=DAILY;COUNT=10")
	counted := mk("UID:counted", "DTSTART:20260601T090000Z", "RRULE:FREQ=WEEKLY;COUNT=52")
	monthly := mk("UID:monthly", "DTSTART:20260901T090000Z", "RRULE:FREQ=MONTHLY;BYDAY=2SU;COUNT=6")
	// Single edits of the weekly series: one occurrence of the window moved
	// out of it, one from outside moved in.
	movedOut := mk("UID:weekly", "RECURRENCE-ID;TZID=America/New_York:20261211T180000",
		"DTSTART;TZID=America/New_York:20261220T180000", "DTEND;TZID=America/New_York:20261220T190000")
	movedIn := mk("UID:weekly", "RECURRENCE-ID;TZID=America/New_York:20261218T180000",
		"DTSTART;TZID=America/New_York:20261212T180000", "DTEND;TZID=America/New_York:20261212T190000")
	allDay := mk("UID:allday", "DTSTART;VALUE=DATE:20261211")
	_ = mk("UID:allday-before-tz", "DTSTART;VALUE=DATE:20261206")
	_ = mk("UID:allday-end", "DTSTART;VALUE=DATE:20261214")
	allDayAcross := mk("UID:allday-across", "DTSTART;VALUE=DATE:20261205", "DTEND;VALUE=DATE:20261209")
	allDayYearly := mk("UID:birthday", "DTSTART;VALUE=DATE:20201208", "RRULE:FREQ=YEARLY")

	// The week of Dec 7, 2026 in Riyadh (UTC+3), as the app sends it.
	riyadh := mustZone(t, "Asia/Riyadh")
	start, end := time.Date(2026, 12, 7, 0, 0, 0, 0, riyadh), time.Date(2026, 12, 14, 0, 0, 0, 0, riyadh)
	if got := alice.window(cal, start, end, "Asia/Riyadh", 0); !sameIDs(got, inside, movedOut, movedIn) {
		t.Fatalf("part-day inside: %v", got)
	}
	if got := alice.window(cal, start, end, "Asia/Riyadh", 1); !sameIDs(got, across, weekly, counted, monthly) {
		t.Fatalf("part-day before: %v", got)
	}
	if got := alice.window(cal, start, end, "Asia/Riyadh", 2); !sameIDs(got, allDay) {
		t.Fatalf("full-day inside: %v", got)
	}
	if got := alice.window(cal, start, end, "Asia/Riyadh", 3); !sameIDs(got, allDayAcross, allDayYearly) {
		t.Fatalf("full-day before: %v", got)
	}

	// Blobs unless MetaDataOnly; paging.
	q := url.Values{"Start": {fmt.Sprint(start.Unix())}, "End": {fmt.Sprint(end.Unix())}, "Timezone": {"Asia/Riyadh"},
		"Type": {"1"}, "PageSize": {"3"}, "Page": {"0"}}
	p0 := alice.ok("GET", "/calendar/v1/"+cal+"/events?"+q.Encode(), nil)
	q.Set("Page", "1")
	p1 := alice.ok("GET", "/calendar/v1/"+cal+"/events?"+q.Encode(), nil)
	if p0["More"] != float64(1) || len(p0["Events"].([]any)) != 3 || p1["More"] != float64(0) || len(p1["Events"].([]any)) != 1 {
		t.Fatalf("paging: %v / %v", p0, p1)
	}
	if e := p0["Events"].([]any)[0].(J); e["SharedEvents"] == nil || e["AttendeesInfo"] == nil {
		t.Fatalf("full event: %v", e)
	}
	q.Set("MetaDataOnly", "1")
	if e := alice.ok("GET", "/calendar/v1/"+cal+"/events?"+q.Encode(), nil)["Events"].([]any)[0].(J); e["SharedEvents"] != nil || e["StartTime"] == nil {
		t.Fatalf("metadata only: %v", e)
	}
	q.Set("Timezone", "Mars/Olympus")
	alice.refused("GET", "/calendar/v1/"+cal+"/events?"+q.Encode(), nil, 422, 2001)

	// By UID: the series and its single edits.
	byUID := alice.ok("GET", "/calendar/v1/"+cal+"/events?UID=weekly&Page=0&PageSize=100", nil)["Events"].([]any)
	if len(byUID) != 3 || byUID[0].(J)["ID"] != weekly || byUID[0].(J)["RecurrenceID"] != nil {
		t.Fatalf("by UID: %v", byUID)
	}
	ny := mustZone(t, "America/New_York")
	rid := time.Date(2026, 12, 11, 18, 0, 0, 0, ny).Unix()
	one := alice.ok("GET", fmt.Sprintf("/calendar/v1/%s/events?UID=weekly&RecurrenceID=%d", cal, rid), nil)["Events"].([]any)
	if len(one) != 1 || one[0].(J)["ID"] != movedOut || one[0].(J)["RecurrenceID"] != float64(rid) {
		t.Fatalf("by UID and RecurrenceID: %v", one)
	}

	// Every event, by ID: export paging and the ID list.
	total := int(alice.ok("GET", "/calendar/v1/"+cal+"/events/count", nil)["Total"].(float64))
	if total != 16 {
		t.Fatalf("count %d", total)
	}
	var ids []string
	after := ""
	for {
		page := alice.ok("GET", "/calendar/v1/"+cal+"/events/ids?Limit=5&AfterID="+url.QueryEscape(after), nil)["IDs"].([]any)
		if len(page) == 0 {
			break
		}
		for _, id := range page {
			ids = append(ids, id.(string))
		}
		after = ids[len(ids)-1]
	}
	if len(ids) != total {
		t.Fatalf("ids: %v", ids)
	}
	exp := alice.ok("GET", "/calendar/v1/"+cal+"/events?BeginID="+url.QueryEscape(ids[10])+"&PageSize=5&Page=0", nil)
	evs := exp["Events"].([]any)
	if exp["More"] != float64(1) || len(evs) != 5 || evs[0].(J)["ID"] != ids[10] || evs[4].(J)["ID"] != ids[14] {
		t.Fatalf("export: %v", exp)
	}
}

// The calendar's own event loop: events without their cards, keys, the
// caller's settings, paging and coalescing.
func TestCalendarEventsModelEvents(t *testing.T) {
	alice, st := newAlice(t)
	s := newEventSigner(t)
	cal, member := alice.newCalendar("Mine")
	path := "/calendar/v1/" + cal + "/modelevents/"
	// No default reminders: these events fall in the coming days, and
	// their alarm entries (TestCalendarModelEventsAlarms) are not counted.
	alice.ok("PUT", "/calendar/v1/"+cal+"/settings", J{"DefaultPartDayNotifications": []J{}, "DefaultFullDayNotifications": []J{}})
	start := alice.ok("GET", path+"latest", nil)["CalendarModelEventID"].(string)

	// 101 events, in two batches.
	var first []J
	for i := 0; i < 101; i++ {
		first = append(first, J{"Overwrite": 0, "Event": s.eventData([]string{
			fmt.Sprintf("UID:e%d", i), "DTSTAMP:20261201T100000Z", fmt.Sprintf("DTSTART:202612%02dT090000Z", i%28+1),
		}, nil)})
	}
	var ids []string
	for _, batch := range [][]J{first[:100], first[100:]} {
		for _, r := range alice.sync(cal, member, batch...) {
			ids = append(ids, r["Event"].(J)["ID"].(string))
		}
	}
	p := alice.ok("GET", path+start, nil)
	evs := p["CalendarEvents"].([]any)
	if p["More"] != float64(1) || len(evs) != 100 || p["Refresh"] != float64(0) {
		t.Fatalf("page 1: More %v, %d events", p["More"], len(evs))
	}
	e0 := evs[0].(J)
	if e0["ID"] != ids[0] || e0["Action"] != float64(1) || e0["Event"].(J)["UID"] != "e0" || e0["Event"].(J)["SharedEvents"] != nil {
		t.Fatalf("first entry: %v", e0)
	}
	p = alice.ok("GET", path+p["CalendarModelEventID"].(string), nil)
	if evs := p["CalendarEvents"].([]any); p["More"] != float64(0) || len(evs) != 1 || evs[0].(J)["ID"] != ids[100] {
		t.Fatalf("page 2: %v", p)
	}
	cursor := p["CalendarModelEventID"].(string)
	if cursor != alice.ok("GET", path+"latest", nil)["CalendarModelEventID"] {
		t.Fatalf("cursor %s is not the latest", cursor)
	}

	// Create then update in one page stays a creation; an update and a
	// delete; the member's settings, not another member's.
	n := alice.created(cal, member, s.eventData([]string{"UID:new", "DTSTAMP:20261201T100000Z", "DTSTART:20261224T180000Z"}, nil))
	alice.sync(cal, member,
		J{"ID": n["ID"], "Event": s.eventData([]string{"UID:new", "DTSTAMP:20261201T100000Z", "DTSTART:20261225T180000Z"}, nil)},
		J{"ID": ids[1], "Event": s.eventData([]string{"UID:e1", "DTSTAMP:20261201T100000Z", "DTSTART:20261230T090000Z"}, nil)},
		J{"ID": ids[2], "DeletionReason": 0},
	)
	if _, err := st.SystemQ("test").Exec(`INSERT INTO calendar_model_events(calendar_id,kind,object_id,action,member_id,created) VALUES(?,3,?,2,?,0),(?,3,?,2,'someone-else',0)`,
		cal, member, member, cal, "other-settings"); err != nil {
		t.Fatal(err)
	}
	p = alice.ok("GET", path+cursor, nil)
	evs = p["CalendarEvents"].([]any)
	if len(evs) != 3 {
		t.Fatalf("changes: %v", p)
	}
	if e := evs[0].(J); e["ID"] != n["ID"] || e["Action"] != float64(1) || e["Event"].(J)["StartTime"] != unix(time.Date(2026, 12, 25, 18, 0, 0, 0, time.UTC)) {
		t.Fatalf("created and updated: %v", e)
	}
	if e := evs[1].(J); e["ID"] != ids[1] || e["Action"] != float64(2) {
		t.Fatalf("updated: %v", e)
	}
	if e := evs[2].(J); e["ID"] != ids[2] || e["Action"] != float64(0) || e["Event"] != nil {
		t.Fatalf("deleted: %v", e)
	}
	set := p["CalendarSettings"].([]any)
	if len(set) != 1 || set[0].(J)["CalendarSettings"].(J)["CalendarID"] != cal || set[0].(J)["CalendarSettings"].(J)["DefaultEventDuration"] != float64(60) {
		t.Fatalf("settings: %v", set)
	}

	// The key created with the calendar is in its first page.
	p = alice.ok("GET", path+"0", nil)
	keys := p["CalendarKeys"].([]any)
	if len(keys) != 1 || keys[0].(J)["Key"].(J)["CalendarID"] != cal || keys[0].(J)["Key"].(J)["Flags"] != float64(3) {
		t.Fatalf("keys: %v", p["CalendarKeys"])
	}

	// A cursor this server never issued asks for a full refresh.
	for _, bad := range []string{"nope", "99999999", "-1"} {
		r := alice.ok("GET", path+bad, nil)
		if r["Refresh"] != float64(1) || r["CalendarModelEventID"] != alice.ok("GET", path+"latest", nil)["CalendarModelEventID"] {
			t.Fatalf("cursor %s: %v", bad, r)
		}
	}
}

// Another account sees nothing of a calendar's events or its loop.
func TestCalendarEventsRefusedToOthers(t *testing.T) {
	alice, bob := twoUsers(t)
	cal, _ := alice.newCalendar("Mine")
	for _, p := range []string{"/events?Start=0&End=10&Type=0", "/events/count", "/events/ids", "/modelevents/latest", "/modelevents/0"} {
		bob.refused("GET", "/calendar/v1/"+cal+p, nil, 422, 2501)
	}
}

// The calendar v6 account loop: markers for calendars, members and the
// Calendar user settings, from the same account events as core/v4 and v5.
func TestCalendarEventsV6Loop(t *testing.T) {
	alice, bob := twoUsers(t)
	latest := alice.ok("GET", "/calendar/v6/events/latest", nil)["EventID"].(string)
	bobLatest := bob.ok("GET", "/calendar/v6/events/latest", nil)["EventID"].(string)
	cal, member := alice.newCalendar("Mine")
	alice.ok("PUT", "/calendar/v1/user-settings", J{"WeekLength": 1})

	ev := alice.ok("GET", "/calendar/v6/events/"+latest, nil)
	if ev["More"] != float64(0) || ev["Refresh"] != float64(0) {
		t.Fatalf("v6: %v", ev)
	}
	if c := ev["Calendars"].([]any); len(c) != 1 || c[0].(J)["ID"] != cal || c[0].(J)["Action"] != float64(1) || c[0].(J)["Calendar"] != nil {
		t.Fatalf("Calendars: %v", ev)
	}
	if m := ev["CalendarMembers"].([]any); len(m) != 1 || m[0].(J)["ID"] != member || m[0].(J)["Action"] != float64(2) {
		t.Fatalf("CalendarMembers: %v", ev)
	}
	if u := ev["CalendarUserSettings"].([]any); len(u) != 1 || u[0].(J)["Action"] != float64(2) {
		t.Fatalf("CalendarUserSettings: %v", ev)
	}
	next := ev["EventID"].(string)
	if again := alice.ok("GET", "/calendar/v6/events/"+next, nil); len(again["Calendars"].([]any)) != 0 || again["EventID"] != next {
		t.Fatalf("nothing new: %v", again)
	}
	// Bob's loop says nothing of Alice's calendar.
	if b := bob.ok("GET", "/calendar/v6/events/"+bobLatest, nil); len(b["Calendars"].([]any)) != 0 || len(b["CalendarMembers"].([]any)) != 0 {
		t.Fatalf("bob: %v", b)
	}

	alice.ok("DELETE", "/calendar/v1/"+cal, nil)
	ev = alice.ok("GET", "/calendar/v6/events/"+next, nil)
	if c := ev["Calendars"].([]any); len(c) != 1 || c[0].(J)["Action"] != float64(0) {
		t.Fatalf("deleted: %v", ev)
	}
	// A calendar created and deleted between two polls is reported deleted.
	two, _ := alice.newCalendar("Brief")
	alice.ok("DELETE", "/calendar/v1/"+two, nil)
	ev = alice.ok("GET", "/calendar/v6/events/"+ev["EventID"].(string), nil)
	if c := ev["Calendars"].([]any); len(c) != 1 || c[0].(J)["ID"] != two || c[0].(J)["Action"] != float64(0) {
		t.Fatalf("created and deleted: %v", ev)
	}
	// The cursor the former stub handed out, and one past the newest event,
	// ask for a full refresh; anything else is not a cursor.
	for _, bad := range []string{"vaultdrive-none", "99999999"} {
		if r := alice.ok("GET", "/calendar/v6/events/"+bad, nil); r["Refresh"] != float64(1) || r["EventID"] == bad {
			t.Fatalf("unknown cursor %s: %v", bad, r)
		}
	}
	alice.refused("GET", "/calendar/v6/events/not-a-cursor", nil, 422, 2501)
}
