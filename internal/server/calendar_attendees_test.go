package server_test

import (
	"crypto/sha1" //nolint:gosec // Proton's attendee token
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// attToken is generateAttendeeToken: SHA-1 of the UID and the canonical email.
func attToken(uid, email string) string {
	sum := sha1.Sum([]byte(uid + strings.ToLower(email))) //nolint:gosec
	return hex.EncodeToString(sum[:])
}

// attendeeUsers signs in alice (Acme's administrator), bob (in Acme),
// mallory (another organization) and dave (an organization linked to
// Acme), each with a calendar.
func attendeeUsers(t *testing.T) (st *store.Store, users map[string]*client, cals, members map[string]string) {
	base, st, _ := newServerWith(t, server.Config{})
	users = map[string]*client{}
	cals, members = map[string]string{}, map[string]string{}
	domains := map[string]string{"alice": "acme.test", "bob": "acme.test", "mallory": "rival.test", "dave": "partner.test"}
	for _, name := range []string{"alice", "bob", "mallory", "dave"} {
		if _, err := account.Create(st, account.Params{Name: name, Email: name + "@" + domains[name], Password: []byte("password " + name), MaxSpace: 64 << 20}); err != nil {
			t.Fatal(err)
		}
		c := base.as("", "")
		if status, res := c.login(name, "password "+name); status != 200 {
			t.Fatalf("login %s: %v", name, res)
		}
		users[name] = c
	}
	giveOrgKey(t, users["alice"], "password alice", "Acme")
	giveOrgKey(t, users["mallory"], "password mallory", "Rival")
	giveOrgKey(t, users["dave"], "password dave", "Partner")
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
	if _, err := st.SystemQ("test").Exec(`INSERT INTO org_links(id,org_a,org_b,state,created) VALUES('link-att',?,?,2,1)`, tenant("alice"), tenant("dave")); err != nil {
		t.Fatal(err)
	}
	for name, c := range users {
		cals[name], members[name] = c.newCalendar(name + "'s calendar")
	}
	return st, users, cals, members
}

// invite is the Event of an organizer's sync operation with attendees:
// the clear answers (Attendees), the encrypted attendee part and, for the
// Proton attendees, the shared session key encrypted to their address.
func invite(s *eventSigner, props []string, attendees []string, statuses map[string]int, added ...string) J {
	uid := strings.TrimPrefix(props[0], "UID:")
	ev := s.eventData(props, nil)
	ev["AttendeesEventContent"] = []J{{"Type": 3, "Data": randB64(64), "Signature": s.sign("attendees")}}
	list := []J{}
	for _, a := range attendees {
		list = append(list, J{"Token": attToken(uid, a), "Status": statuses[a], "Comment": nil})
	}
	ev["Attendees"] = list
	if len(added) > 0 {
		var ap []J
		for _, a := range added {
			ap = append(ap, J{"Email": a, "AddressKeyPacket": randB64(48)})
		}
		ev["AddedProtonAttendees"] = ap
	}
	return ev
}

// calEvents lists every event of a calendar.
func (c *client) calEvents(calendarID string) []J {
	c.t.Helper()
	var out []J
	for _, e := range listOf(c.ok("GET", "/calendar/v1/"+calendarID+"/events?PageSize=100", nil), "Events") {
		out = append(out, e.(J))
	}
	return out
}

// attendee finds an attendee in an event's AttendeesInfo by token.
func attendee(ev J, tok string) J {
	for _, a := range listOf(ev["AttendeesInfo"].(J), "Attendees") {
		if a.(J)["Token"] == tok {
			return a.(J)
		}
	}
	return nil
}

// Invitations between accounts of this server: the organizer's sync puts
// a copy in each reachable attendee's calendar; answers, updates, removals
// and deletion flow between the copies.
func TestCalendarAttendeesInvitations(t *testing.T) {
	st, u, cals, members := attendeeUsers(t)
	alice, bob, mallory, dave := u["alice"], u["bob"], u["mallory"], u["dave"]
	s := newEventSigner(t)
	uid := "meet-1@proton.me"
	props := []string{"UID:" + uid, "DTSTAMP:20261201T100000Z", "DTSTART:20270104T090000Z", "DTEND:20270104T100000Z",
		"ORGANIZER:mailto:alice@acme.test", "SEQUENCE:0"}
	everyone := []string{"bob@acme.test", "mallory@rival.test", "dave@partner.test", "gina@outside.test"}
	org := alice.created(cals["alice"], members["alice"], invite(s, props, everyone, nil,
		"bob@acme.test", "mallory@rival.test", "dave@partner.test", "nobody@acme.test"))
	orgID, sharedID := org["ID"].(string), org["SharedEventID"].(string)
	if info := org["AttendeesInfo"].(J); len(listOf(info, "Attendees")) != 4 || info["MoreAttendees"] != float64(0) {
		t.Fatalf("organizer's AttendeesInfo: %v", info)
	}

	// Bob (same organization) and dave (linked) get a copy; mallory does not.
	bobEvents := bob.calEvents(cals["bob"])
	if len(bobEvents) != 1 {
		t.Fatalf("bob's calendar: %v", bobEvents)
	}
	cp := bobEvents[0]
	if cp["SharedEventID"] != sharedID || cp["IsProtonProtonInvite"] != float64(1) || cp["IsOrganizer"] != float64(0) ||
		cp["AddressKeyPacket"] == nil || cp["AddressID"] != bob.firstAddressID() || cp["SharedKeyPacket"] != nil ||
		cp["UID"] != uid || cp["StartTime"] != org["StartTime"] || len(listOf(cp, "SharedEvents")) != 2 ||
		len(listOf(cp, "AttendeesEvents")) != 1 || len(listOf(cp["AttendeesInfo"].(J), "Attendees")) != 4 {
		t.Fatalf("bob's invitation: %v", cp)
	}
	cpID := cp["ID"].(string)
	if n := len(dave.calEvents(cals["dave"])); n != 1 {
		t.Fatalf("dave (linked organization) has %d events", n)
	}
	if n := len(mallory.calEvents(cals["mallory"])); n != 0 {
		t.Fatalf("mallory (unlinked organization) has %d events", n)
	}
	var created int
	if err := st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM calendar_model_events WHERE calendar_id=? AND object_id=? AND action=1`, cals["bob"], cpID).Scan(&created); err != nil || created != 1 {
		t.Fatalf("bob's calendar loop: %d %v", created, err)
	}

	// Bob accepts from his copy; alice sees it.
	bobTok := attToken(uid, "bob@acme.test")
	attID := attendee(cp, bobTok)["ID"].(string)
	path := "/calendar/v1/" + cals["bob"] + "/events/" + cpID + "/attendees/" + attID
	res := bob.ok("PUT", path, J{"Status": 3, "UpdateTime": 1800000000, "Comment": J{"Message": "see you", "Type": 0}})
	if a := attendee(res["Event"].(J), bobTok); a["Status"] != float64(3) || a["UpdateTime"] != float64(1800000000) ||
		a["Comment"].(J)["Message"] != "see you" {
		t.Fatalf("answer: %v", a)
	}
	got := alice.ok("GET", "/calendar/v1/"+cals["alice"]+"/events/"+orgID, nil)["Event"].(J)
	if a := attendee(got, bobTok); a["Status"] != float64(3) {
		t.Fatalf("alice does not see bob's answer: %v", a)
	}
	// An older answer is ignored; someone else's answer is refused.
	bob.ok("PUT", path, J{"Status": 2, "UpdateTime": 1700000000})
	davesCopy := dave.calEvents(cals["dave"])[0]["ID"].(string)
	dave.refused("PUT", "/calendar/v1/"+cals["dave"]+"/events/"+davesCopy+"/attendees/"+attID, J{"Status": 2, "UpdateTime": 1900000000}, 422, 2011)
	mallory.refused("PUT", path, J{"Status": 2, "UpdateTime": 1900000000}, 422, 2501)
	bob.refused("PUT", path, J{"Status": 9, "UpdateTime": 1900000000}, 422, 2001)
	if a := attendee(alice.ok("GET", "/calendar/v1/"+cals["alice"]+"/events/"+orgID, nil)["Event"].(J), bobTok); a["Status"] != float64(3) {
		t.Fatalf("bob's answer changed: %v", a)
	}

	// The organizer moves the meeting (not a breaking change for the
	// answers she has): the copies follow, bob's answer stays.
	moved := []string{"UID:" + uid, "DTSTAMP:20261202T100000Z", "DTSTART:20270105T140000Z", "DTEND:20270105T150000Z",
		"ORGANIZER:mailto:alice@acme.test", "SEQUENCE:1"}
	upd := invite(s, moved, everyone, nil)
	r := alice.sync(cals["alice"], members["alice"], J{"ID": orgID, "Event": upd})[0]
	if r["Code"] != float64(1000) {
		t.Fatalf("update: %v", r)
	}
	cp = bob.ok("GET", "/calendar/v1/"+cals["bob"]+"/events/"+cpID, nil)["Event"].(J)
	if cp["StartTime"] != r["Event"].(J)["StartTime"] || attendee(cp, bobTok)["Status"] != float64(3) {
		t.Fatalf("bob's copy after the update: %v", cp)
	}
	// A breaking change asks again.
	upd = invite(s, moved, everyone, nil)
	upd["IsBreakingChange"] = 1
	alice.sync(cals["alice"], members["alice"], J{"ID": orgID, "Event": upd})
	cp = bob.ok("GET", "/calendar/v1/"+cals["bob"]+"/events/"+cpID, nil)["Event"].(J)
	if a := attendee(cp, bobTok); a["Status"] != float64(0) || a["UpdateTime"] != nil || a["ID"] != attID {
		t.Fatalf("after a breaking change: %v", a)
	}

	// Bob moves the invitation to his calendar's key, and sets his own
	// reminder and colour.
	up := bob.ok("PUT", "/calendar/v1/"+cals["bob"]+"/events/"+cpID+"/upgrade", J{"SharedKeyPacket": randB64(48)})["Event"].(J)
	if up["AddressKeyPacket"] != nil || up["AddressID"] != nil || up["SharedKeyPacket"] == nil || up["IsProtonProtonInvite"] != float64(1) {
		t.Fatalf("upgraded: %v", up)
	}
	bob.refused("PUT", "/calendar/v1/"+cals["bob"]+"/events/"+cpID+"/upgrade", J{"SharedKeyPacket": randB64(48)}, 422, 2011)
	mallory.refused("PUT", "/calendar/v1/"+cals["bob"]+"/events/"+cpID+"/upgrade", J{"SharedKeyPacket": randB64(48)}, 422, 2501)
	pers := bob.ok("PUT", "/calendar/v1/"+cals["bob"]+"/events/"+cpID+"/personal",
		J{"Notifications": []J{{"Type": 1, "Trigger": "-PT15M"}}, "Color": "#FF0000"})["Event"].(J)
	if pers["Color"] != "#FF0000" || len(listOf(pers, "Notifications")) != 1 {
		t.Fatalf("personal part: %v", pers)
	}
	pers = bob.ok("PUT", "/calendar/v1/"+cals["bob"]+"/events/"+cpID+"/personal", J{"Notifications": nil, "Color": nil})["Event"].(J)
	if pers["Color"] != nil || pers["Notifications"] != nil {
		t.Fatalf("personal part reset: %v", pers)
	}

	// The account-wide lookup by UID.
	byUID := func(c *client, q string) []any {
		return listOf(c.ok("GET", "/calendar/v1/events?UID="+url.QueryEscape(uid)+q, nil), "Events")
	}
	if l := byUID(bob, "&Page=0&PageSize=100"); len(l) != 1 || l[0].(J)["ID"] != cpID {
		t.Fatalf("bob by UID: %v", l)
	}
	if l := byUID(alice, "&CalendarType=0"); len(l) != 1 || l[0].(J)["ID"] != orgID {
		t.Fatalf("alice by UID: %v", l)
	}
	if l := byUID(alice, "&CalendarType=1"); len(l) != 0 {
		t.Fatalf("subscribed calendars by UID: %v", l)
	}
	if l := byUID(alice, "&RecurrenceID=1800000000&CalendarType=0"); len(l) != 0 {
		t.Fatalf("single edits by UID: %v", l)
	}
	if l := byUID(mallory, ""); len(l) != 0 {
		t.Fatalf("mallory by UID: %v", l)
	}
	alice.refused("GET", "/calendar/v1/events", nil, 422, 2001)

	// Alice removes dave: his copy goes.
	upd = invite(s, moved, []string{"bob@acme.test", "gina@outside.test"}, nil)
	upd["RemovedAttendeeAddresses"] = []string{"dave@partner.test", "mallory@rival.test"}
	alice.sync(cals["alice"], members["alice"], J{"ID": orgID, "Event": upd})
	if n := len(dave.calEvents(cals["dave"])); n != 0 {
		t.Fatalf("dave still has %d events", n)
	}
	if l := listOf(alice.ok("GET", "/calendar/v1/"+cals["alice"]+"/events/"+orgID+"/attendees?Page=0", nil), "Attendees"); len(l) != 2 {
		t.Fatalf("attendees after the removal: %v", l)
	}
	if n := len(bob.calEvents(cals["bob"])); n != 1 {
		t.Fatalf("bob lost his invitation: %d", n)
	}

	// Bob deleting his copy cancels nothing; alice deleting hers cancels.
	alice.sync(cals["alice"], members["alice"], J{"ID": orgID})
	if n := len(bob.calEvents(cals["bob"])); n != 0 {
		t.Fatalf("bob still has %d events after the cancellation", n)
	}
	var left int
	if err := st.SystemQ("test").QueryRow(`SELECT (SELECT COUNT(*) FROM calendar_event_attendees WHERE shared_event_id=?1) +
		(SELECT COUNT(*) FROM calendar_shared_events WHERE shared_event_id=?1)`, sharedID).Scan(&left); err != nil || left != 0 {
		t.Fatalf("rows left: %d %v", left, err)
	}

	// Deleting the organizer's calendar cancels its invitations too.
	other := alice.created(cals["alice"], members["alice"], invite(s, []string{"UID:meet-2@proton.me", "DTSTAMP:20261201T100000Z",
		"DTSTART:20270201T090000Z", "DTEND:20270201T100000Z"}, []string{"bob@acme.test"}, nil, "bob@acme.test"))
	bobCopy := bob.calEvents(cals["bob"])
	if len(bobCopy) != 1 || bobCopy[0]["SharedEventID"] != other["SharedEventID"] {
		t.Fatalf("second invitation: %v", bobCopy)
	}
	bob.sync(cals["bob"], members["bob"], J{"ID": bobCopy[0]["ID"]})
	if n := len(alice.calEvents(cals["alice"])); n != 1 {
		t.Fatalf("bob's deletion touched alice's event: %d", n)
	}
	alice.created(cals["alice"], members["alice"], invite(s, []string{"UID:meet-3@proton.me", "DTSTAMP:20261201T100000Z",
		"DTSTART:20270301T090000Z", "DTEND:20270301T100000Z"}, []string{"bob@acme.test"}, nil, "bob@acme.test"))
	if n := len(bob.calEvents(cals["bob"])); n != 1 {
		t.Fatalf("third invitation: %d", n)
	}
	alice.ok("DELETE", "/calendar/v1/"+cals["alice"], nil)
	if n := len(bob.calEvents(cals["bob"])); n != 0 {
		t.Fatalf("invitations of a deleted calendar: %d", n)
	}
}

// The organizer moving an invitation's event to another calendar keeps
// the invitations; the attendee hides one occurrence of a series.
func TestCalendarAttendeesMoveAndSingleEdit(t *testing.T) {
	_, u, cals, members := attendeeUsers(t)
	alice, bob := u["alice"], u["bob"]
	s := newEventSigner(t)
	uid := "weekly@proton.me"
	series := alice.created(cals["alice"], members["alice"], invite(s, []string{"UID:" + uid, "DTSTAMP:20261201T100000Z",
		"DTSTART:20270104T090000Z", "DTEND:20270104T100000Z", "RRULE:FREQ=WEEKLY"}, []string{"bob@acme.test"}, nil, "bob@acme.test"))
	edit := alice.created(cals["alice"], members["alice"], invite(s, []string{"UID:" + uid, "DTSTAMP:20261201T100000Z",
		"DTSTART:20270111T100000Z", "DTEND:20270111T110000Z", "RECURRENCE-ID:20270111T090000Z"}, []string{"bob@acme.test"}, nil, "bob@acme.test"))
	evs := bob.calEvents(cals["bob"])
	if len(evs) != 2 {
		t.Fatalf("bob's copies: %v", evs)
	}
	var editCopy, seriesCopy string
	for _, e := range evs {
		if e["RecurrenceID"] != nil {
			editCopy = e["ID"].(string)
		} else {
			seriesCopy = e["ID"].(string)
		}
	}
	cal := []string{"UID:" + uid, "DTSTAMP:20261201T100000Z", "EXDATE:20270111T090000Z"}
	data := vcalendar(cal...)
	res := bob.ok("PUT", "/calendar/v1/"+cals["bob"]+"/events/"+editCopy+"/attendee_delete_single_edit",
		J{"CalendarEventContent": []J{{"Type": 2, "Data": data, "Signature": s.sign(data)}}})["Event"].(J)
	exdate := float64(time.Date(2027, 1, 11, 9, 0, 0, 0, time.UTC).Unix())
	if ex := listOf(res, "Exdates"); res["ID"] != seriesCopy || len(ex) != 1 || ex[0] != exdate {
		t.Fatalf("series after deleting an occurrence: %v", res)
	}
	if n := len(bob.calEvents(cals["bob"])); n != 1 {
		t.Fatalf("bob's copies after deleting the occurrence: %d", n)
	}
	bob.refused("PUT", "/calendar/v1/"+cals["bob"]+"/events/"+seriesCopy+"/attendee_delete_single_edit",
		J{"CalendarEventContent": []J{}}, 422, 2011)
	// The single edit is alice's: she deletes it, bob has nothing more to lose.
	alice.sync(cals["alice"], members["alice"], J{"ID": edit["ID"]})

	// Alice moves the series to another calendar: a linked copy there,
	// then the old one deleted. Bob keeps his invitation and alice keeps
	// organizing it.
	work, workMember := alice.newCalendar("Work")
	linked := s.eventData([]string{"UID:" + uid, "DTSTAMP:20261201T100000Z", "DTSTART:20270104T090000Z", "DTEND:20270104T100000Z",
		"RRULE:FREQ=WEEKLY"}, nil)
	linked["UID"], linked["SharedEventID"], linked["SourceCalendarID"] = uid, series["SharedEventID"], cals["alice"]
	newSeries := alice.created(work, workMember, linked)
	alice.sync(cals["alice"], members["alice"], J{"ID": series["ID"], "DeletionReason": 1})
	if n := len(bob.calEvents(cals["bob"])); n != 1 {
		t.Fatalf("bob lost his invitation when alice moved the event: %d", n)
	}
	alice.sync(work, workMember, J{"ID": newSeries["ID"]})
	if n := len(bob.calEvents(cals["bob"])); n != 0 {
		t.Fatalf("bob kept the invitation after alice deleted the moved event: %d", n)
	}
}

// AttendeesInfo holds the first page; GET .../attendees pages the rest.
func TestCalendarAttendeesPages(t *testing.T) {
	alice, _ := twoUsers(t)
	calID, member := alice.newCalendar("Big")
	s := newEventSigner(t)
	var many []string
	for i := 0; i < 150; i++ {
		many = append(many, fmt.Sprintf("guest%03d@outside.test", i))
	}
	ev := alice.created(calID, member, invite(s, []string{"UID:big@proton.me", "DTSTAMP:20261201T100000Z",
		"DTSTART:20270104T090000Z", "DTEND:20270104T100000Z"}, many, nil))
	info := ev["AttendeesInfo"].(J)
	if len(listOf(info, "Attendees")) != 100 || info["MoreAttendees"] != float64(1) {
		t.Fatalf("first page: %d %v", len(listOf(info, "Attendees")), info["MoreAttendees"])
	}
	path := "/calendar/v1/" + calID + "/events/" + ev["ID"].(string) + "/attendees"
	p1 := alice.ok("GET", path+"?Page=1", nil)
	l := listOf(p1, "Attendees")
	if len(l) != 50 || p1["MoreAttendees"] != float64(0) || l[49].(J)["Token"] != attToken("big@proton.me", many[149]) {
		t.Fatalf("second page: %d %v", len(l), p1["MoreAttendees"])
	}
	alice.refused("GET", path+"?Page=-1", nil, 422, 2001)

	// The canonical form of addresses, from which tokens are made.
	can := alice.ok("GET", "/core/v4/addresses/canonical?Emails[]=Bob%40Acme.test&Emails[]=x%40y.test", nil)
	resp := listOf(can, "Responses")
	if can["Code"] != float64(1001) || len(resp) != 2 || resp[0].(J)["Email"] != "Bob@Acme.test" ||
		resp[0].(J)["Response"].(J)["CanonicalEmail"] != "bob@acme.test" {
		t.Fatalf("canonical: %v", can)
	}
	alice.refused("GET", "/core/v4/addresses/canonical", nil, 422, 2001)
}

// An attendee who is also a member of the organizer's calendar (shared
// with them) sees the organizer's event there and still gets the
// invitation in their own calendar, to answer from.
func TestCalendarAttendeeAlsoMember(t *testing.T) {
	_, u, cals, members := attendeeUsers(t)
	alice, bob := u["alice"], u["bob"]
	cal := "/calendar/v1/" + cals["alice"]
	alice.ok("POST", cal+"/members", shareCalendarBody(alice.firstAddressID(), 96, "bob@acme.test"))
	bob.ok("PUT", cal+"/invitations/"+bob.firstAddressID()+"/accept", J{"Signature": "bob-signature"})

	s := newEventSigner(t)
	uid := "shared-meet@proton.me"
	props := []string{"UID:" + uid, "DTSTAMP:20261201T100000Z", "DTSTART:20270104T090000Z", "DTEND:20270104T100000Z",
		"ORGANIZER:mailto:alice@acme.test", "SEQUENCE:0"}
	org := alice.created(cals["alice"], members["alice"], invite(s, props, []string{"bob@acme.test"}, nil, "bob@acme.test"))
	if l := bob.calEvents(cals["alice"]); len(l) != 1 || l[0]["ID"] != org["ID"] {
		t.Fatalf("bob in alice's calendar: %v", l)
	}
	own := bob.calEvents(cals["bob"])
	if len(own) != 1 || own[0]["SharedEventID"] != org["SharedEventID"] || own[0]["IsProtonProtonInvite"] != float64(1) {
		t.Fatalf("bob's invitation: %v", own)
	}
	// The same invitation again (an update) adds no second copy.
	alice.sync(cals["alice"], members["alice"], J{"ID": org["ID"], "Event": invite(s, props, []string{"bob@acme.test"}, nil, "bob@acme.test")})
	if n := len(bob.calEvents(cals["bob"])); n != 1 {
		t.Fatalf("bob has %d copies", n)
	}
}

// Linking a new event to an existing one (SharedEventID) joins its
// attendees and the organizer's cancellation, so it takes the right to
// write to a calendar that holds the event. Someone who only views a shared
// calendar cannot make their own event the organizer's copy of an event in
// it, and so cannot delete or rewrite the invitations kept there.
func TestCalendarLinkNeedsWrite(t *testing.T) {
	_, u, cals, members := attendeeUsers(t)
	alice, bob, mallory := u["alice"], u["bob"], u["mallory"]
	s := newEventSigner(t)

	// Alice's calendar holds an invitation she received from outside (she
	// is not its organizer), and an event of her own. Bob views the
	// calendar.
	props := func(uid string) []string {
		return []string{"UID:" + uid, "DTSTAMP:20261201T100000Z", "DTSTART:20270104T090000Z", "DTEND:20270104T100000Z"}
	}
	received := s.eventData(props("outside@proton.me"), nil)
	received["IsOrganizer"] = 0
	invitation := alice.created(cals["alice"], members["alice"], received)
	own := alice.created(cals["alice"], members["alice"], s.eventData(props("own@proton.me"), nil))
	cal := "/calendar/v1/" + cals["alice"]
	alice.ok("POST", cal+"/members", shareCalendarBody(alice.firstAddressID(), 96, "bob@acme.test"))
	bob.ok("PUT", cal+"/invitations/"+bob.firstAddressID()+"/accept", J{"Signature": "bob-signature"})
	if n := len(bob.calEvents(cals["alice"])); n != 2 {
		t.Fatalf("bob sees %d of alice's events", n)
	}

	// Bob, a viewer, links an event of his own to each of them, with
	// attendees, to become their organizer: refused, with or without the
	// shared part, and whether or not he names alice's calendar.
	link := func(uid string, sharedID any, source string, withContent bool) J {
		ev := invite(s, props(uid), []string{"carol@outside.test"}, nil)
		if !withContent {
			delete(ev, "SharedEventContent")
		}
		ev["UID"], ev["SharedEventID"] = uid, sharedID
		if source != "" {
			ev["SourceCalendarID"] = source
		}
		return ev
	}
	for _, target := range []struct {
		uid string
		ev  J
	}{{"outside@proton.me", invitation}, {"own@proton.me", own}} {
		for _, source := range []string{"", cals["alice"]} {
			for _, withContent := range []bool{true, false} {
				r := bob.sync(cals["bob"], members["bob"], J{"Overwrite": 0, "Event": link(target.uid, target.ev["SharedEventID"], source, withContent)})[0]
				if r["Code"] != float64(2501) {
					t.Fatalf("viewer linked to %s (source %q, content %v): %v", target.uid, source, withContent, r)
				}
			}
		}
	}
	// Someone with no access at all who learned the ID is refused the same way.
	r := mallory.sync(cals["mallory"], members["mallory"], J{"Overwrite": 0, "Event": link("outside@proton.me", invitation["SharedEventID"], "", true)})[0]
	if r["Code"] != float64(2501) {
		t.Fatalf("stranger linked to alice's event: %v", r)
	}
	if n := len(bob.calEvents(cals["bob"])) + len(mallory.calEvents(cals["mallory"])); n != 0 {
		t.Fatalf("refused links left %d events", n)
	}
	// Alice's events are untouched: no attendees appeared on them, and she
	// still organizes her own.
	for _, e := range alice.calEvents(cals["alice"]) {
		if a := listOf(e["AttendeesInfo"].(J), "Attendees"); len(a) != 0 {
			t.Fatalf("attendees appeared on %v: %v", e["UID"], a)
		}
	}
	withBob := invite(s, props("own@proton.me"), []string{"bob@acme.test"}, nil, "bob@acme.test")
	if r := alice.sync(cals["alice"], members["alice"], J{"ID": own["ID"], "Event": withBob})[0]; r["Code"] != float64(1000) {
		t.Fatalf("alice invites bob to her own event: %v", r)
	}
	if n := len(bob.calEvents(cals["bob"])); n != 1 {
		t.Fatalf("bob's invitation from alice: %d", n)
	}

	// Bob may link from his own invitation copy (moving it to another of
	// his calendars), which he can write to.
	copyOf := bob.calEvents(cals["bob"])[0]
	other, otherMember := bob.newCalendar("Other")
	moved := s.eventData(props("own@proton.me"), nil)
	delete(moved, "SharedEventContent")
	moved["UID"], moved["SharedEventID"], moved["SourceCalendarID"], moved["IsOrganizer"] = "own@proton.me", copyOf["SharedEventID"], cals["bob"], 0
	if r := bob.sync(other, otherMember, J{"Overwrite": 0, "Event": moved})[0]; r["Code"] != float64(1000) {
		t.Fatalf("bob moves his invitation: %v", r)
	}
}
