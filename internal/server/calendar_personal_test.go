package server_test

import (
	"fmt"
	"testing"
)

// triggersOf reads an event's Notifications as their triggers, or nil when
// they are null (the calendar's defaults).
func triggersOf(ev J) []string {
	n, ok := ev["Notifications"].([]any)
	if !ok {
		return nil
	}
	out := []string{}
	for _, x := range n {
		out = append(out, x.(J)["Trigger"].(string))
	}
	return out
}

// An event's reminders and colour are each member's own, as in Proton: on a
// shared calendar, what one person sets for an event changes it for them
// alone, whether they set it with the personal part, when they create the
// event or when they edit it.
func TestCalendarEventPersonalPartPerMember(t *testing.T) {
	alice, bob, st := calendarUsers(t)
	s := newEventSigner(t)
	cal, aliceMember := alice.newCalendar("Team")
	bobMember := addCalendarMember(t, st, bob, cal)
	if _, err := st.SystemQ("test").Exec(`UPDATE calendar_members SET permissions=? WHERE id=?`, 16|32|64, bobMember); err != nil {
		t.Fatal(err)
	}
	get := func(c *client, id string) J {
		return c.ok("GET", "/calendar/v1/"+cal+"/events/"+id, nil)["Event"].(J)
	}
	check := func(label string, c *client, id string, wantColor any, wantTriggers ...string) {
		t.Helper()
		ev := get(c, id)
		got := triggersOf(ev)
		if fmt.Sprint(ev["Color"]) != fmt.Sprint(wantColor) || fmt.Sprint(got) != fmt.Sprint(wantTriggers) ||
			(wantTriggers == nil) != (got == nil) {
			t.Fatalf("%s: Color %v Notifications %v, want %v %v", label, ev["Color"], ev["Notifications"], wantColor, wantTriggers)
		}
	}

	ev := s.eventData([]string{"UID:team@proton.me", "DTSTAMP:20261201T100000Z", "DTSTART:20270110T090000Z",
		"DTEND:20270110T100000Z", "ORGANIZER;CN=alice:mailto:alice@example.test"}, nil)
	ev["Color"] = "#DB60D6"
	ev["Notifications"] = []J{{"Type": 1, "Trigger": "-PT15M"}}
	id := alice.created(cal, aliceMember, ev)["ID"].(string)
	check("alice after creating", alice, id, "#DB60D6", "-PT15M")
	check("bob before setting anything", bob, id, nil)

	// Bob sets his own reminder and colour.
	pers := bob.ok("PUT", "/calendar/v1/"+cal+"/events/"+id+"/personal",
		J{"Notifications": []J{{"Type": 1, "Trigger": "-PT1H"}}, "Color": "#F78400"})["Event"].(J)
	if pers["Color"] != "#F78400" || fmt.Sprint(triggersOf(pers)) != "[-PT1H]" {
		t.Fatalf("bob's personal part answer: %v", pers)
	}
	check("alice after bob's personal part", alice, id, "#DB60D6", "-PT15M")
	check("bob after his personal part", bob, id, "#F78400", "-PT1H")

	// Bob moves the event: the shared part changes for both, the personal
	// part he sends with it is his.
	moved := s.eventData([]string{"UID:team@proton.me", "DTSTAMP:20261202T100000Z", "DTSTART:20270111T090000Z",
		"DTEND:20270111T100000Z", "ORGANIZER;CN=alice:mailto:alice@example.test", "SEQUENCE:1"}, nil)
	moved["Notifications"] = []J{{"Type": 1, "Trigger": "-PT5M"}}
	delete(moved, "Color") // left out: kept
	if r := bob.sync(cal, bobMember, J{"ID": id, "Event": moved})[0]; r["Code"] != float64(1000) {
		t.Fatalf("bob's edit: %v", r)
	}
	check("alice after bob's edit", alice, id, "#DB60D6", "-PT15M")
	check("bob after his edit", bob, id, "#F78400", "-PT5M")
	if a := get(alice, id); a["StartTime"] != get(bob, id)["StartTime"] {
		t.Fatal("the shared part differs between members")
	}

	// Alice goes back to her calendar's defaults; bob keeps his.
	alice.ok("PUT", "/calendar/v1/"+cal+"/events/"+id+"/personal", J{"Notifications": nil, "Color": nil})
	check("alice after clearing", alice, id, nil)
	check("bob after alice cleared", bob, id, "#F78400", "-PT5M")

	// Lists and the device reminders follow the same split: alice has her
	// calendar's defaults, the client's (a device reminder 15 minutes before).
	for _, u := range []struct {
		c      *client
		member string
		want   string
	}{{alice, aliceMember, "[-PT15M]"}, {bob, bobMember, "[-PT5M]"}} {
		res := u.c.ok("GET", "/calendar/v1/"+cal+"/events?Start=1799000000&End=1800000000&Timezone=UTC&Type=0&PageSize=100&Page=0", nil)
		for _, e := range res["Events"].([]any) {
			if e.(J)["ID"] == id && u.c == bob && e.(J)["Color"] != "#F78400" {
				t.Fatalf("bob's list: %v", e)
			}
			if e.(J)["ID"] == id && u.c == alice && e.(J)["Color"] != nil {
				t.Fatalf("alice's list: %v", e)
			}
		}
		triggers := []string{}
		for _, a := range alarms(t, u.c.ok("GET", alarmQuery(cal, busyUnix("2027-01-11T00:00:00Z"), busyUnix("2027-01-12T00:00:00Z"), 100, "UTC"), nil), cal, u.member) {
			triggers = append(triggers, a.Trigger)
		}
		if fmt.Sprint(triggers) != u.want {
			t.Fatalf("alarms of %s: %v, want %s", u.member, triggers, u.want)
		}
	}

	// An event saved before parts were per member keeps its reminders for
	// everyone until each person sets their own.
	t0 := busyUnix("2027-01-20T09:00:00Z")
	old := insertCalEvent(t, st, cal, calEventRow{UID: "old", Start: t0, End: t0 + 3600, Notifications: strp(`[{"Type":1,"Trigger":"-PT10M"}]`)})
	check("alice on an older event", alice, old, nil, "-PT10M")
	check("bob on an older event", bob, old, nil, "-PT10M")
	bob.ok("PUT", "/calendar/v1/"+cal+"/events/"+old+"/personal", J{"Color": "#F78400"})
	check("bob after colouring an older event", bob, old, "#F78400", "-PT10M")
	check("alice after bob coloured an older event", alice, old, nil, "-PT10M")

	// Deleting the event deletes everyone's part.
	if r := alice.sync(cal, aliceMember, J{"ID": id, "DeletionReason": 0})[0]; r["Code"] != float64(1000) {
		t.Fatalf("delete: %v", r)
	}
	var n int
	if err := st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM calendar_event_personal WHERE event_id=?`, id).Scan(&n); err != nil || n != 0 {
		t.Fatalf("personal parts left after the event was deleted: %d %v", n, err)
	}
}
