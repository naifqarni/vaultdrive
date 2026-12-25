package server_test

import (
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// calEventRow is a calendar_events row for tests: events/sync writes them in
// production; the busy schedule and alarms only read the cleartext columns.
type calEventRow struct {
	UID, StartTZ, RRule string
	Start, End          int64
	FullDay             bool
	RecurrenceID        *int64
	SeriesEnd           *int64
	Notifications       *string
	Organizer           bool
}

func insertCalEvent(t *testing.T, st *store.Store, calendarID string, e calEventRow) string {
	t.Helper()
	id := fmt.Sprintf("ev-%s-%d-%d", e.UID, e.Start, time.Now().UnixNano())
	tz := e.StartTZ
	if tz == "" {
		tz = "UTC"
	}
	var rrule any
	if e.RRule != "" {
		rrule = e.RRule
	}
	full, org := 0, 0
	if e.FullDay {
		full = 1
	}
	if e.Organizer {
		org = 1
	}
	seriesEnd := any(nil)
	if e.SeriesEnd != nil {
		seriesEnd = *e.SeriesEnd
	} else if e.RRule == "" {
		seriesEnd = e.End
	}
	_, err := st.SystemQ("test").Exec(`INSERT INTO calendar_events(id,calendar_id,shared_event_id,uid,is_organizer,start_time,start_timezone,end_time,end_timezone,
		full_day,rrule,recurrence_id,series_end,notifications,create_time,modify_time) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,1,1)`,
		id, calendarID, "shared-"+id, e.UID, org, e.Start, tz, e.End, tz, full, rrule, e.RecurrenceID, seriesEnd, e.Notifications)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func busyUnix(s string) int64 {
	tm, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return tm.Unix()
}

func strp(s string) *string { return &s }

// busyUsers signs in alice, bob (alice's organization), carol (another
// organization) and dave (an organization linked to alice's).
func busyUsers(t *testing.T) (alice, bob, carol, dave *client, st *store.Store) {
	alice, st = newServer(t)
	clients := map[string]*client{"alice": alice}
	for _, name := range []string{"alice", "bob", "carol", "dave"} {
		if clients[name] == nil {
			clients[name] = alice.as("", "")
		}
		if _, err := account.Create(st, account.Params{Name: name, Email: name + "@example.test", Password: []byte("password " + name), MaxSpace: 64 << 20}); err != nil {
			t.Fatal(err)
		}
	}
	tenant := func(name string) string {
		var id string
		if err := st.SystemQ("test").QueryRow(`SELECT tenant_id FROM users WHERE name=?`, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	if _, err := st.SystemQ("test").Exec(`UPDATE users SET tenant_id=? WHERE name='bob'`, tenant("alice")); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SystemQ("test").Exec(`INSERT INTO org_links(id,org_a,org_b,state,created) VALUES('link-1',?,?,2,1)`, tenant("alice"), tenant("dave")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"alice", "bob", "carol", "dave"} {
		if status, res := clients[name].login(name, "password "+name); status != 200 {
			t.Fatalf("login %s: %v", name, res)
		}
	}
	return alice, clients["bob"], clients["carol"], clients["dave"], st
}

func busyQuery(email string, start, end int64, typ, page, size int) string {
	v := url.Values{"Start": {fmt.Sprint(start)}, "End": {fmt.Sprint(end)}, "Timezone": {"Europe/Paris"},
		"Type": {fmt.Sprint(typ)}, "Page": {fmt.Sprint(page)}, "PageSize": {fmt.Sprint(size)}}
	return "/calendar/v1/" + url.PathEscape(email) + "/busy-schedule?" + v.Encode()
}

func busySlots(t *testing.T, res J) (accessible bool, slots [][2]int64, more bool) {
	t.Helper()
	b := res["BusySchedule"].(J)
	if list, ok := b["BusyTimeSlots"].([]any); ok {
		for _, s := range list {
			slots = append(slots, [2]int64{int64(s.(J)["Start"].(float64)), int64(s.(J)["End"].(float64))})
		}
	}
	return b["IsDataAccessible"].(bool), slots, b["More"].(bool)
}

// GET /calendar/v1/{emailAddress}/busy-schedule: a colleague's busy times,
// paged, by slot type; nothing for other organizations.
func TestCalendarBusySchedule(t *testing.T) {
	alice, bob, carol, dave, st := busyUsers(t)
	work, _ := alice.newCalendar("Work")
	hidden, hiddenMember := alice.newCalendar("Private")
	if _, err := st.SystemQ("test").Exec(`UPDATE calendar_settings SET makes_user_busy=0 WHERE member_id=?`, hiddenMember); err != nil {
		t.Fatal(err)
	}

	// Mondays 09:00-10:00 in Paris (08:00 UTC in winter), from 2027-01-04.
	weekly := busyUnix("2027-01-04T08:00:00Z")
	insertCalEvent(t, st, work, calEventRow{UID: "weekly", StartTZ: "Europe/Paris", RRule: "FREQ=WEEKLY", Start: weekly, End: weekly + 3600, Organizer: true})
	// Its 2027-01-11 occurrence moved to Tuesday 14:00 UTC.
	rid := busyUnix("2027-01-11T08:00:00Z")
	moved := busyUnix("2027-01-12T14:00:00Z")
	insertCalEvent(t, st, work, calEventRow{UID: "weekly", StartTZ: "Europe/Paris", Start: moved, End: moved + 3600, RecurrenceID: &rid, Organizer: true})
	// An invitation copy at the time of the 2027-01-18 occurrence is the same slot.
	inv := busyUnix("2027-01-18T08:00:00Z")
	insertCalEvent(t, st, work, calEventRow{UID: "invite", Start: inv, End: inv + 3600})
	// A full-day event on 2027-01-06.
	day := busyUnix("2027-01-06T00:00:00Z")
	insertCalEvent(t, st, work, calEventRow{UID: "holiday", FullDay: true, Start: day, End: day + 86400, Organizer: true})
	// The calendar that does not make alice busy.
	priv := busyUnix("2027-01-05T12:00:00Z")
	insertCalEvent(t, st, hidden, calEventRow{UID: "private", Start: priv, End: priv + 3600, Organizer: true})

	start, end := busyUnix("2027-01-01T00:00:00Z"), busyUnix("2027-04-01T00:00:00Z")
	var all [][2]int64
	for page, want := range []int{5, 5, 3} {
		ok, slots, more := busySlots(t, bob.ok("GET", busyQuery("Alice@example.test", start, end, 0, page, 5), nil))
		if !ok || len(slots) != want || more != (page < 2) {
			t.Fatalf("page %d: accessible %v, %d slots, more %v", page, ok, len(slots), more)
		}
		all = append(all, slots...)
	}
	if all[0] != [2]int64{weekly, weekly + 3600} || all[1] != [2]int64{moved, moved + 3600} {
		t.Fatalf("first slots: %v", all[:2])
	}
	for _, s := range all {
		if s[0] == priv || s[0] == rid {
			t.Fatalf("slot %v should not be busy", s)
		}
	}
	// After a daylight saving change the slot stays at 09:00 in Paris.
	if last := all[len(all)-1]; last[0] != busyUnix("2027-03-29T07:00:00Z") {
		t.Fatalf("last slot %v", last)
	}

	// Full-day slots are floating dates: midnight UTC of the start and end dates.
	_, slots, _ := busySlots(t, bob.ok("GET", busyQuery("alice@example.test", start, end, 2, 0, 100), nil))
	if len(slots) != 1 || slots[0] != [2]int64{day, day + 86400} {
		t.Fatalf("full-day slots: %v", slots)
	}
	// An occurrence that started before the window is type 1.
	mid := weekly + 1800
	_, slots, _ = busySlots(t, bob.ok("GET", busyQuery("alice@example.test", mid, mid+86400, 1, 0, 100), nil))
	if len(slots) != 1 || slots[0][0] != weekly {
		t.Fatalf("partial-day-before slots: %v", slots)
	}
	_, slots, _ = busySlots(t, bob.ok("GET", busyQuery("alice@example.test", mid, mid+86400, 0, 0, 100), nil))
	if len(slots) != 0 {
		t.Fatalf("partial-day-in slots: %v", slots)
	}

	// A linked organization sees them too; another organization, or an
	// address not hosted here, gets nothing.
	if ok, slots, _ := busySlots(t, dave.ok("GET", busyQuery("alice@example.test", start, end, 0, 0, 100), nil)); !ok || len(slots) != 13 {
		t.Fatalf("linked organization: %v %d", ok, len(slots))
	}
	// Unless either organization lets nobody outside in.
	var aliceTenant, daveTenant string
	q := st.SystemQ("test")
	if err := q.QueryRow(`SELECT tenant_id FROM users WHERE name='alice'`).Scan(&aliceTenant); err != nil {
		t.Fatal(err)
	}
	if err := q.QueryRow(`SELECT tenant_id FROM users WHERE name='dave'`).Scan(&daveTenant); err != nil {
		t.Fatal(err)
	}
	for _, closed := range []string{aliceTenant, daveTenant} {
		if _, err := q.Exec(`INSERT INTO organizations(id,name,created,external_sharing) VALUES(?,'Org',1,2)
			ON CONFLICT(id) DO UPDATE SET external_sharing=2`, closed); err != nil {
			t.Fatal(err)
		}
		if ok, slots, _ := busySlots(t, dave.ok("GET", busyQuery("alice@example.test", start, end, 0, 0, 100), nil)); ok || len(slots) != 0 {
			t.Fatalf("linked organization with an internal-only policy: %v %d", ok, len(slots))
		}
		if _, err := q.Exec(`UPDATE organizations SET external_sharing=0 WHERE id=?`, closed); err != nil {
			t.Fatal(err)
		}
	}
	for _, email := range []string{"alice@example.test", "nobody@example.test"} {
		res := carol.ok("GET", busyQuery(email, start, end, 0, 0, 100), nil)
		if ok, _, _ := busySlots(t, res); ok || res["BusySchedule"].(J)["BusyTimeSlots"] != nil {
			t.Fatalf("%s from another organization: %v", email, res)
		}
	}
	// Alice sees her own; bob, with no calendar, is free.
	if ok, slots, _ := busySlots(t, alice.ok("GET", busyQuery("alice@example.test", start, end, 0, 0, 100), nil)); !ok || len(slots) != 13 {
		t.Fatalf("own schedule: %v %d", ok, len(slots))
	}
	if ok, slots, more := busySlots(t, alice.ok("GET", busyQuery("bob@example.test", start, end, 0, 0, 100), nil)); !ok || len(slots) != 0 || more {
		t.Fatalf("free colleague: %v %v", slots, more)
	}

	bob.refused("GET", busyQuery("alice@example.test", end, start, 0, 0, 100), nil, 422, 2001)
	bob.refused("GET", busyQuery("alice@example.test", start, end, 4, 0, 100), nil, 422, 2001)
	bob.refused("GET", busyQuery("alice@example.test", start, end, 0, 0, 101), nil, 422, 2001)
	bob.refused("GET", busyQuery("alice@example.test", start, start+500*86400, 0, 0, 100), nil, 422, 2001)
}

func alarmQuery(calendarID string, start, end int64, size int, tz string) string {
	v := url.Values{"Start": {fmt.Sprint(start)}, "End": {fmt.Sprint(end)}, "PageSize": {fmt.Sprint(size)}}
	if tz != "" {
		v.Set("Timezone", tz)
	}
	return "/calendar/v1/" + calendarID + "/alarms?" + v.Encode()
}

type alarm struct {
	ID, EventID string
	Occurrence  int64
	Trigger     string
}

func alarms(t *testing.T, res J, calendarID, memberID string) []alarm {
	t.Helper()
	var out []alarm
	for _, a := range res["Alarms"].([]any) {
		m := a.(J)
		if m["CalendarID"] != calendarID || m["MemberID"] != memberID || m["Action"] != float64(1) {
			t.Fatalf("alarm: %v", m)
		}
		out = append(out, alarm{m["ID"].(string), m["EventID"].(string), int64(m["Occurrence"].(float64)), m["Trigger"].(string)})
	}
	return out
}

// GET /calendar/v1/{calendarID}/alarms: device reminders by fire time, from
// the event's own notifications or the calendar's defaults.
func TestCalendarAlarms(t *testing.T) {
	alice, st := newAlice(t)
	cal, member := alice.newCalendar("Work")
	if _, err := st.SystemQ("test").Exec(`UPDATE calendar_settings SET default_part_day_notifications=?, default_full_day_notifications=? WHERE member_id=?`,
		`[{"Type":1,"Trigger":"-PT15M"},{"Type":0,"Trigger":"-PT1H"}]`, `[{"Type":1,"Trigger":"-PT15H"}]`, member); err != nil {
		t.Fatal(err)
	}
	alice.ok("PUT", "/calendar/v1/user-settings", J{"PrimaryTimezone": "Asia/Riyadh"})

	// Daily at 10:00 UTC with the default reminders (the email one is not
	// the client's to show).
	daily := busyUnix("2027-01-01T10:00:00Z")
	dailyID := insertCalEvent(t, st, cal, calEventRow{UID: "daily", RRule: "FREQ=DAILY", Start: daily, End: daily + 1800})
	// Its own reminders: 30 minutes and a day before.
	single := busyUnix("2027-01-03T12:00:00Z")
	singleID := insertCalEvent(t, st, cal, calEventRow{UID: "single", Start: single, End: single + 3600,
		Notifications: strp(`[{"Type":1,"Trigger":"-PT30M"},{"Type":1,"Trigger":"-P1D"},{"Type":0,"Trigger":"-PT5M"}]`)})
	// Full day on 2027-01-05: -PT15H is 09:00 the day before, in Riyadh.
	day := busyUnix("2027-01-05T00:00:00Z")
	dayID := insertCalEvent(t, st, cal, calEventRow{UID: "day", FullDay: true, Start: day, End: day + 86400})
	// No reminders at all.
	quiet := busyUnix("2027-01-02T15:00:00Z")
	insertCalEvent(t, st, cal, calEventRow{UID: "quiet", Start: quiet, End: quiet + 3600, Notifications: strp(`[]`)})

	start, end := busyUnix("2027-01-01T00:00:00Z"), busyUnix("2027-01-06T00:00:00Z")
	got := alarms(t, alice.ok("GET", alarmQuery(cal, start, end, 100, ""), nil), cal, member)
	want := []alarm{
		{EventID: dailyID, Occurrence: busyUnix("2027-01-01T09:45:00Z"), Trigger: "-PT15M"},
		{EventID: dailyID, Occurrence: busyUnix("2027-01-02T09:45:00Z"), Trigger: "-PT15M"},
		{EventID: singleID, Occurrence: busyUnix("2027-01-02T12:00:00Z"), Trigger: "-P1D"},
		{EventID: dailyID, Occurrence: busyUnix("2027-01-03T09:45:00Z"), Trigger: "-PT15M"},
		{EventID: singleID, Occurrence: busyUnix("2027-01-03T11:30:00Z"), Trigger: "-PT30M"},
		{EventID: dayID, Occurrence: busyUnix("2027-01-04T06:00:00Z"), Trigger: "-PT15H"},
		{EventID: dailyID, Occurrence: busyUnix("2027-01-04T09:45:00Z"), Trigger: "-PT15M"},
		{EventID: dailyID, Occurrence: busyUnix("2027-01-05T09:45:00Z"), Trigger: "-PT15M"},
	}
	if len(got) != len(want) {
		t.Fatalf("alarms: %+v", got)
	}
	ids := map[string]bool{}
	for i := range want {
		if got[i].EventID != want[i].EventID || got[i].Occurrence != want[i].Occurrence || got[i].Trigger != want[i].Trigger || ids[got[i].ID] {
			t.Fatalf("alarm %d: got %+v want %+v", i, got[i], want[i])
		}
		ids[got[i].ID] = true
	}

	// The client pages from the last Occurrence, which is inclusive; IDs
	// are the same on every call.
	page := alarms(t, alice.ok("GET", alarmQuery(cal, start, end, 3, ""), nil), cal, member)
	if len(page) != 3 || page[2] != got[2] {
		t.Fatalf("first page: %+v", page)
	}
	page = alarms(t, alice.ok("GET", alarmQuery(cal, page[2].Occurrence, end, 3, ""), nil), cal, member)
	if len(page) != 3 || page[0] != got[2] || page[2] != got[4] {
		t.Fatalf("second page: %+v", page)
	}

	// The time zone the client names wins over the account's.
	utc := alarms(t, alice.ok("GET", alarmQuery(cal, busyUnix("2027-01-04T00:00:00Z"), busyUnix("2027-01-04T10:00:00Z"), 100, "UTC"), nil), cal, member)
	if len(utc) != 2 || utc[0].EventID != dayID || utc[0].Occurrence != busyUnix("2027-01-04T09:00:00Z") || utc[1].EventID != dailyID {
		t.Fatalf("UTC alarms: %+v", utc)
	}

	alice.refused("GET", alarmQuery(cal, end, start, 100, ""), nil, 422, 2001)
	alice.refused("GET", alarmQuery(cal, start, end, 0, ""), nil, 422, 2001)
	// A window of years would expand every series over it: refused.
	alice.refused("GET", alarmQuery(cal, start, start+500*86400, 100, ""), nil, 422, 2001)
	alice.refused("GET", alarmQuery(cal, 0, 1<<40, 100, ""), nil, 422, 2001)
	bob := alice.as("", "")
	if _, err := account.Create(st, account.Params{Name: "bob", Email: "bob@example.test", Password: []byte("password bob"), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	if status, _ := bob.login("bob", "password bob"); status != 200 {
		t.Fatal("login bob")
	}
	bob.refused("GET", alarmQuery(cal, start, end, 100, ""), nil, 422, 2501)
}
