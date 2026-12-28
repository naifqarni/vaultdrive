package server_test

import (
	"context"
	"fmt"
	"net/http/httptest"
	"sort"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/server"
)

// icsUTC formats a time as an iCalendar UTC date-time.
func icsUTC(t time.Time) string { return t.UTC().Format("20060102T150405Z") }

// loopAlarm is one CalendarAlarms entry of a calendar's event loop.
type loopAlarm struct {
	ID     string
	Action int
	Alarm  J
}

// alarmEntries reads the calendar loop from cursor and returns its
// CalendarAlarms entries and the next cursor. Every Alarm is checked to be
// the member's.
func alarmEntries(t *testing.T, c *client, calID, memberID, cursor string) ([]loopAlarm, string) {
	t.Helper()
	res := c.ok("GET", "/calendar/v1/"+calID+"/modelevents/"+cursor, nil)
	if res["More"] != float64(0) {
		t.Fatalf("loop has more: %v", res)
	}
	var out []loopAlarm
	list, _ := res["CalendarAlarms"].([]any)
	for _, x := range list {
		e := x.(J)
		la := loopAlarm{ID: e["ID"].(string), Action: int(e["Action"].(float64))}
		if a, ok := e["Alarm"].(J); ok {
			la.Alarm = a
			if a["ID"] != la.ID || a["MemberID"] != memberID || a["CalendarID"] != calID || a["Action"] != float64(1) {
				t.Fatalf("alarm entry %v (member %s)", e, memberID)
			}
		} else if la.Action != 0 {
			t.Fatalf("entry without an alarm: %v", e)
		}
		out = append(out, la)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Action < out[j].Action })
	return out, res["CalendarModelEventID"].(string)
}

func latestCursor(c *client, calID string) string {
	return c.ok("GET", "/calendar/v1/"+calID+"/modelevents/latest", nil)["CalendarModelEventID"].(string)
}

// nearAlarms is GET /alarms for the next two days, as the client asks.
func nearAlarms(t *testing.T, c *client, calID, memberID string) []alarm {
	t.Helper()
	now := time.Now().Unix()
	return alarms(t, c.ok("GET", alarmQuery(calID, now, now+2*86400, 100, ""), nil), calID, memberID)
}

// The calendar loop carries CalendarAlarms entries (useCalendarAlarmsEventListener):
// a CREATE with the Alarm for each new near-term reminder, a DELETE for each
// one that went away, with the IDs of GET /alarms, each to its own member.
func TestCalendarModelEventsAlarms(t *testing.T) {
	alice, bob, st := calendarUsers(t)
	s := newEventSigner(t)
	cal, aliceMember := alice.newCalendar("Team")
	bobMember := addCalendarMember(t, st, bob, cal) // no settings row: the defaults
	if _, err := st.SystemQ("test").Exec(`UPDATE calendar_members SET permissions=? WHERE id=?`, 16|32|64, bobMember); err != nil {
		t.Fatal(err)
	}
	aliceCur, bobCur := latestCursor(alice, cal), latestCursor(bob, cal)
	// A member without a settings row has the client's defaults.
	if set := bob.ok("GET", "/calendar/v2/"+cal+"/bootstrap", nil)["CalendarSettings"].(J); set["ID"] != "" ||
		fmt.Sprint(set["DefaultPartDayNotifications"]) != "[map[Trigger:-PT15M Type:1] map[Trigger:-PT15M Type:0]]" {
		t.Fatalf("bob's settings without a row: %v", set)
	}

	start := time.Now().Add(3 * time.Hour).Truncate(time.Minute)
	event := func(at time.Time, seq int) J {
		return s.eventData([]string{"UID:alarm@example.test", "DTSTAMP:20261201T100000Z", "DTSTART:" + icsUTC(at),
			"DTEND:" + icsUTC(at.Add(time.Hour)), fmt.Sprintf("SEQUENCE:%d", seq)}, nil)
	}

	// Created: both members get their own 15-minute reminder.
	id := alice.created(cal, aliceMember, event(start, 0))["ID"].(string)
	var aliceAlarm, bobAlarm string
	for _, u := range []struct {
		c      *client
		member string
		cursor *string
		id     *string
	}{{alice, aliceMember, &aliceCur, &aliceAlarm}, {bob, bobMember, &bobCur, &bobAlarm}} {
		got, next := alarmEntries(t, u.c, cal, u.member, *u.cursor)
		*u.cursor = next
		if len(got) != 1 || got[0].Action != 1 || got[0].Alarm["EventID"] != id || got[0].Alarm["Trigger"] != "-PT15M" ||
			int64(got[0].Alarm["Occurrence"].(float64)) != start.Unix()-900 {
			t.Fatalf("%s's entries after the creation: %+v", u.member, got)
		}
		near := nearAlarms(t, u.c, cal, u.member)
		if len(near) != 1 || near[0].ID != got[0].ID {
			t.Fatalf("%s: loop alarm %s, GET /alarms %v", u.member, got[0].ID, near)
		}
		*u.id = got[0].ID
	}
	if aliceAlarm == bobAlarm {
		t.Fatal("two members share an alarm ID")
	}

	// Rescheduled: the old alarm is deleted, the new one created.
	later := start.Add(2 * time.Hour)
	if r := alice.sync(cal, aliceMember, J{"ID": id, "Event": event(later, 1)})[0]; r["Code"] != float64(1000) {
		t.Fatalf("update: %v", r)
	}
	for _, u := range []struct {
		c           *client
		member, old string
		cursor      *string
	}{{alice, aliceMember, aliceAlarm, &aliceCur}, {bob, bobMember, bobAlarm, &bobCur}} {
		got, next := alarmEntries(t, u.c, cal, u.member, *u.cursor)
		*u.cursor = next
		if len(got) != 2 || got[0].Action != 0 || got[0].ID != u.old || got[1].Action != 1 ||
			int64(got[1].Alarm["Occurrence"].(float64)) != later.Unix()-900 {
			t.Fatalf("%s's entries after the move: %+v", u.member, got)
		}
		if near := nearAlarms(t, u.c, cal, u.member); len(near) != 1 || near[0].ID != got[1].ID {
			t.Fatalf("%s after the move: %v", u.member, near)
		}
	}

	// Bob's own reminder changes his alarms only.
	bob.ok("PUT", "/calendar/v1/"+cal+"/events/"+id+"/personal", J{"Notifications": []J{{"Type": 1, "Trigger": "-PT1H"}}})
	if got, next := alarmEntries(t, alice, cal, aliceMember, aliceCur); len(got) != 0 {
		t.Fatalf("alice hears of bob's reminder: %+v", got)
	} else {
		aliceCur = next
	}
	got, next := alarmEntries(t, bob, cal, bobMember, bobCur)
	bobCur = next
	if len(got) != 2 || got[0].Action != 0 || got[1].Action != 1 || got[1].Alarm["Trigger"] != "-PT1H" ||
		int64(got[1].Alarm["Occurrence"].(float64)) != later.Unix()-3600 {
		t.Fatalf("bob's entries after his reminder: %+v", got)
	}
	bobAlarm = got[1].ID

	// Alice drops her default reminders: her alarm goes, bob's stays.
	alice.ok("PUT", "/calendar/v1/"+cal+"/settings", J{"DefaultPartDayNotifications": []J{}})
	got, aliceCur = alarmEntries(t, alice, cal, aliceMember, aliceCur)
	if len(got) != 1 || got[0].Action != 0 {
		t.Fatalf("alice's entries after dropping her defaults: %+v", got)
	}
	if got, _ := alarmEntries(t, bob, cal, bobMember, bobCur); len(got) != 0 {
		t.Fatalf("bob hears of alice's settings: %+v", got)
	}

	// An event past the client's two days makes no entry.
	far := s.eventData([]string{"UID:far@example.test", "DTSTAMP:20261201T100000Z", "DTSTART:" + icsUTC(start.Add(10*24*time.Hour))}, nil)
	alice.created(cal, aliceMember, far)
	if got, next := alarmEntries(t, bob, cal, bobMember, bobCur); len(got) != 0 {
		t.Fatalf("entries for a far event: %+v", got)
	} else {
		bobCur = next
	}

	// Deleted: the alarm is deleted.
	if r := alice.sync(cal, aliceMember, J{"ID": id, "DeletionReason": 0})[0]; r["Code"] != float64(1000) {
		t.Fatalf("delete: %v", r)
	}
	got, _ = alarmEntries(t, bob, cal, bobMember, bobCur)
	if len(got) != 1 || got[0].Action != 0 || got[0].ID != bobAlarm {
		t.Fatalf("bob's entries after the deletion: %+v", got)
	}
	// A member who may only see availability gets no alarms, as from
	// GET /alarms.
	if _, err := st.SystemQ("test").Exec(`UPDATE calendar_members SET permissions=? WHERE id=?`, 64, bobMember); err != nil {
		t.Fatal(err)
	}
	bobCur = latestCursor(bob, cal)
	alice.ok("PUT", "/calendar/v1/"+cal+"/settings", J{"DefaultPartDayNotifications": []J{{"Type": 1, "Trigger": "-PT15M"}}})
	alice.created(cal, aliceMember, s.eventData([]string{"UID:soon@example.test", "DTSTAMP:20261201T100000Z", "DTSTART:" + icsUTC(start)}, nil))
	if got, _ := alarmEntries(t, bob, cal, bobMember, bobCur); len(got) != 0 {
		t.Fatalf("an availability-only member gets alarms: %+v", got)
	}
	if got, _ := alarmEntries(t, alice, cal, aliceMember, aliceCur); len(got) != 1 || got[0].Action != 1 {
		t.Fatalf("alice's entries for the new event: %+v", got)
	}
	// Entries are limited to their member in the store too.
	if n := countRows(t, st, `SELECT COUNT(*) FROM calendar_model_events WHERE calendar_id=? AND kind=4 AND member_id NOT IN (?,?)`,
		cal, aliceMember, bobMember); n != 0 {
		t.Fatalf("%d alarm entries without their member", n)
	}
}

// A subscription sync that moves an event writes its alarm entries.
func TestCalendarSubscriptionAlarms(t *testing.T) {
	feed := &feedServer{}
	ts := httptest.NewServer(feed)
	defer ts.Close()
	base, st, srv := newServerWith(t, server.Config{CalendarFetchPrivate: true})
	alice := newPerson(t, st, base, "alice", "alice@example.test")
	start := time.Now().Add(3 * time.Hour).Truncate(time.Minute)
	item := func(at time.Time) string {
		return icsFeed(vevent("UID:soon@feed", "DTSTAMP:20261201T000000Z", "DTSTART:"+icsUTC(at), "DTEND:"+icsUTC(at.Add(time.Hour)), "SUMMARY:Soon"))
	}
	feed.set(200, item(start))
	cal := alice.subscribe(ts.URL + "/cal.ics")
	near := nearAlarms(t, alice, cal.ID, cal.MemberID)
	if len(near) != 1 {
		t.Fatalf("alarms of the feed: %v", near)
	}
	cursor := latestCursor(alice, cal.ID)

	// Unchanged: nothing.
	if err := srv.SyncCalendarSubscription(context.Background(), cal.ID); err != nil {
		t.Fatal(err)
	}
	got, cursor := alarmEntries(t, alice, cal.ID, cal.MemberID, cursor)
	if len(got) != 0 {
		t.Fatalf("entries after an unchanged sync: %+v", got)
	}

	feed.set(200, item(start.Add(time.Hour)))
	if err := srv.SyncCalendarSubscription(context.Background(), cal.ID); err != nil {
		t.Fatal(err)
	}
	got, _ = alarmEntries(t, alice, cal.ID, cal.MemberID, cursor)
	if len(got) != 2 || got[0].Action != 0 || got[0].ID != near[0].ID || got[1].Action != 1 ||
		int64(got[1].Alarm["Occurrence"].(float64)) != start.Add(time.Hour).Unix()-900 {
		t.Fatalf("entries after the feed moved the event: %+v", got)
	}
}

// One write makes at most 20 alarm entries per member, the soonest to fire:
// a change to many near-term alarms at once does not flood the loop.
func TestCalendarModelEventsAlarmsCap(t *testing.T) {
	alice, bob, st := calendarUsers(t)
	s := newEventSigner(t)
	cal, aliceMember := alice.newCalendar("Team")
	bobMember := addCalendarMember(t, st, bob, cal)

	// 25 events in the next two days, one reminder each.
	start := time.Now().Add(time.Hour).Truncate(time.Minute)
	for i := 0; i < 25; i++ {
		at := start.Add(time.Duration(i) * time.Hour)
		alice.created(cal, aliceMember, s.eventData([]string{fmt.Sprintf("UID:e%d@example.test", i), "DTSTAMP:20261201T100000Z",
			"DTSTART:" + icsUTC(at), "DTEND:" + icsUTC(at.Add(30*time.Minute))}, nil))
	}
	if near := nearAlarms(t, alice, cal, aliceMember); len(near) != 25 {
		t.Fatalf("GET /alarms: %d alarms", len(near))
	}
	cursor := latestCursor(alice, cal)
	before := countRows(t, st, `SELECT COUNT(*) FROM calendar_model_events WHERE calendar_id=? AND kind=4`, cal)

	// New default reminders change all 25: 50 changes, the 20 soonest
	// written (the new reminder and the old one of the first 10 events).
	alice.ok("PUT", "/calendar/v1/"+cal+"/settings", J{"DefaultPartDayNotifications": []J{{"Type": 1, "Trigger": "-PT30M"}}})
	got, _ := alarmEntries(t, alice, cal, aliceMember, cursor)
	if len(got) != 20 {
		t.Fatalf("%d entries for 50 changes", len(got))
	}
	near := nearAlarms(t, alice, cal, aliceMember)
	created := map[string]bool{}
	for _, a := range near {
		created[a.ID] = true
	}
	dels, creates := 0, 0
	for _, a := range got {
		if a.Action == 0 {
			dels++
			continue
		}
		creates++
		if !created[a.ID] || a.Alarm["Trigger"] != "-PT30M" || int64(a.Alarm["Occurrence"].(float64)) >= start.Add(10*time.Hour).Unix()-1800 {
			t.Fatalf("created %+v: not among the soonest", a)
		}
	}
	if dels != 10 || creates != 10 {
		t.Fatalf("%d deletions, %d creations", dels, creates)
	}
	if n := countRows(t, st, `SELECT COUNT(*) FROM calendar_model_events WHERE calendar_id=? AND kind=4`, cal) - before; n != 20 {
		t.Fatalf("%d alarm entries written", n)
	}
	if n := countRows(t, st, `SELECT COUNT(*) FROM calendar_model_events WHERE calendar_id=? AND kind=4 AND member_id=?`, cal, bobMember); n != 25 {
		t.Fatalf("bob: %d alarm entries, want one per event", n)
	}
}

// Other members' entries do not take up the caller's page of the calendar
// loop, and the cursor still moves past them.
func TestCalendarModelEventsOtherMembersFlood(t *testing.T) {
	alice, bob, st := calendarUsers(t)
	s := newEventSigner(t)
	cal, aliceMember := alice.newCalendar("Team")
	bobMember := addCalendarMember(t, st, bob, cal)
	cursor := latestCursor(alice, cal)
	for i := 0; i < 250; i++ {
		if _, err := st.SystemQ("test").Exec(`INSERT INTO calendar_model_events(calendar_id,kind,object_id,action,member_id,created)
			VALUES(?,4,?,0,?,?)`, cal, fmt.Sprintf("%s ev %d -PT15M", bobMember, i), bobMember, time.Now().Unix()); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Now().Add(3 * time.Hour).Truncate(time.Minute)
	alice.created(cal, aliceMember, s.eventData([]string{"UID:mine@example.test", "DTSTAMP:20261201T100000Z",
		"DTSTART:" + icsUTC(start), "DTEND:" + icsUTC(start.Add(time.Hour))}, nil))
	for i := 0; i < 250; i++ {
		if _, err := st.SystemQ("test").Exec(`INSERT INTO calendar_model_events(calendar_id,kind,object_id,action,member_id,created)
			VALUES(?,4,?,0,?,?)`, cal, fmt.Sprintf("%s ev2 %d -PT15M", bobMember, i), bobMember, time.Now().Unix()); err != nil {
			t.Fatal(err)
		}
	}
	// One page, without More, holds alice's event and alarm.
	res := alice.ok("GET", "/calendar/v1/"+cal+"/modelevents/"+cursor, nil)
	if res["More"] != float64(0) || len(res["CalendarEvents"].([]any)) != 1 || len(res["CalendarAlarms"].([]any)) != 1 {
		t.Fatalf("alice's page after bob's flood: %v", res)
	}
	if res["CalendarModelEventID"] != latestCursor(alice, cal) {
		t.Fatalf("cursor %v, newest %v", res["CalendarModelEventID"], latestCursor(alice, cal))
	}
	// Bob reads his own entries, a page at a time.
	if res := bob.ok("GET", "/calendar/v1/"+cal+"/modelevents/"+cursor, nil); res["More"] != float64(1) {
		t.Fatalf("bob's first page: More %v", res["More"])
	}
}

// Personal reminders are a member's: those a user set as another member of
// the same calendar do not change the alarms of the member the loop is for.
func TestCalendarModelEventsAlarmsPersonalByMember(t *testing.T) {
	alice, _, st := calendarUsers(t)
	s := newEventSigner(t)
	cal, aliceMember := alice.newCalendar("Team")
	var userID string
	if err := st.SystemQ("test").QueryRow(`SELECT user_id FROM calendar_members WHERE id=?`, aliceMember).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	other := "second-" + aliceMember
	if _, err := st.SystemQ("test").Exec(`INSERT INTO addresses(id,user_id,email,ord) VALUES('second-address',?,'alice2@example.test',5)`, userID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SystemQ("test").Exec(`INSERT INTO calendar_members(id,calendar_id,user_id,address_id,email,permissions,name,color,flags,created)
		VALUES(?,?,?,?,?,?,?,?,?,?)`, other, cal, userID, "second-address", "alice2@example.test", 16|32, "Second", "#DB60D6", 1, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	start := time.Now().Add(3 * time.Hour).Truncate(time.Minute)
	event := func(at time.Time, seq int) J {
		return s.eventData([]string{"UID:twice@example.test", "DTSTAMP:20261201T100000Z", "DTSTART:" + icsUTC(at),
			"DTEND:" + icsUTC(at.Add(time.Hour)), fmt.Sprintf("SEQUENCE:%d", seq)}, nil)
	}
	id := alice.created(cal, aliceMember, event(start, 0))["ID"].(string)
	if _, err := st.SystemQ("test").Exec(`INSERT INTO calendar_event_personal(event_id,member_id,calendar_id,notifications,color)
		VALUES(?,?,?,?,NULL)`, id, other, cal, `[{"Type":1,"Trigger":"-PT1H"}]`); err != nil {
		t.Fatal(err)
	}
	cursor := latestCursor(alice, cal)
	later := start.Add(time.Hour)
	if r := alice.sync(cal, aliceMember, J{"ID": id, "Event": event(later, 1)})[0]; r["Code"] != float64(1000) {
		t.Fatalf("update: %v", r)
	}
	got, _ := alarmEntries(t, alice, cal, aliceMember, cursor)
	if len(got) != 2 || got[0].Action != 0 || got[1].Action != 1 || got[1].Alarm["Trigger"] != "-PT15M" ||
		int64(got[1].Alarm["Occurrence"].(float64)) != later.Unix()-900 {
		t.Fatalf("alice's entries: %+v", got)
	}
	// The other member's own reminder is theirs.
	if n := countRows(t, st, `SELECT COUNT(*) FROM calendar_model_events WHERE calendar_id=? AND kind=4 AND member_id=? AND object_id COLLATE "C" ILIKE '% -PT1H'`,
		cal, other); n != 2 {
		t.Fatalf("%d entries for the other member's reminder", n)
	}
}
