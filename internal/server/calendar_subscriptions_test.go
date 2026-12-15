package server_test

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/server"
)

// feedServer serves an ICS text that a test may change.
type feedServer struct {
	mu     sync.Mutex
	body   string
	status int
}

func (f *feedServer) set(status int, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status, f.body = status, body
}

func (f *feedServer) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "text/calendar")
	w.WriteHeader(f.status)
	_, _ = w.Write([]byte(f.body))
}

func icsFeed(events ...string) string {
	return "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Example//Feed//EN\r\n" + strings.Join(events, "") + "END:VCALENDAR\r\n"
}

func vevent(props ...string) string {
	return "BEGIN:VEVENT\r\n" + strings.Join(props, "\r\n") + "\r\nEND:VEVENT\r\n"
}

// subscribe creates a calendar from a URL and sets up its key, as the app
// does, and waits for the first sync.
func (c *client) subscribe(feedURL string) *linkCalendar {
	c.t.Helper()
	t := c.t.(*testing.T)
	addr := c.firstAddressID()
	cal := c.ok("POST", "/calendar/v1", J{"Name": "Feed", "Description": "", "Color": "#8080FF", "Display": 1, "AddressID": addr, "URL": feedURL})["Calendar"].(J)
	if cal["Type"] != float64(1) {
		t.Fatalf("subscribed calendar type: %v", cal)
	}
	lc := &linkCalendar{ID: cal["ID"].(string), MemberID: cal["Members"].([]any)[0].(J)["ID"].(string)}
	lc.Passphrase = base64.StdEncoding.EncodeToString(randBytes(32))
	key, armored := lockedKey(t, "calendar@example.test", []byte(lc.Passphrase))
	lc.Key, _ = crypto.NewKeyRing(key)
	body := calendarSetupBody(t, addr)
	body["PrivateKey"] = armored
	c.ok("POST", "/calendar/v1/"+lc.ID+"/keys", body)
	c.waitSubscription(lc.ID, func(s J) bool { return s["Status"] != float64(7) })
	return lc
}

func (c *client) waitSubscription(calID string, done func(J) bool) J {
	c.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		s := c.ok("GET", "/calendar/v1/"+calID+"/subscription", nil)["CalendarSubscription"].(J)
		if done(s) {
			return s
		}
		if time.Now().After(deadline) {
			c.t.Fatalf("subscription: %v", s)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// feedEvents reads a subscribed calendar's events as the app does: the
// cleartext card, and the encrypted card opened with the calendar key.
func (lc *linkCalendar) feedEvents(t *testing.T, c *client) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, e := range c.calEvents(lc.ID) {
		packet, _ := base64.StdEncoding.DecodeString(e["SharedKeyPacket"].(string))
		sk, err := lc.Key.DecryptSessionKey(packet)
		if err != nil {
			t.Fatalf("session key: %v", err)
		}
		var text string
		for _, cd := range listOf(e, "SharedEvents") {
			card := cd.(J)
			switch card["Type"] {
			case float64(0):
				text += card["Data"].(string)
			case float64(1):
				data, _ := base64.StdEncoding.DecodeString(card["Data"].(string))
				plain, err := sk.Decrypt(data)
				if err != nil {
					t.Fatalf("decrypt: %v", err)
				}
				text += plain.GetString()
			default:
				t.Fatalf("card type: %v", card)
			}
		}
		for _, cd := range listOf(e, "CalendarEvents") {
			text += cd.(J)["Data"].(string)
		}
		out[e["UID"].(string)] = text
	}
	return out
}

// Calendars subscribed by URL (calendar_subscriptions.go).
func TestCalendarSubscriptions(t *testing.T) {
	feed := &feedServer{}
	ts := httptest.NewServer(feed)
	defer ts.Close()
	base, st, srv := newServerWith(t, server.Config{CalendarFetchPrivate: true})
	alice := newPerson(t, st, base, "alice", "alice@example.test")
	feed.set(200, icsFeed(
		vevent("UID:a@feed", "DTSTAMP:20261201T000000Z", "DTSTART;TZID=/mozilla.org/20050126_1/Europe/Paris:20261215T100000",
			"DURATION:PT1H30M", "SUMMARY:Standup", "LOCATION:Room 1", "STATUS:CONFIRMED", "BEGIN:VALARM", "TRIGGER:-PT5M", "END:VALARM"),
		vevent("UID:b@feed", "DTSTAMP:20261201T000000Z", "DTSTART;VALUE=DATE:20261225", "DTEND;VALUE=DATE:20261226",
			"RRULE:FREQ=YEARLY", "SUMMARY:Holiday"),
		vevent("UID:c@feed", "DTSTAMP:20261201T000000Z", "DTSTART;TZID=Mars Standard Time:20261216T080000",
			"DTEND;TZID=Mars Standard Time:20261216T090000", "SUMMARY:Odd zone"),
		vevent("UID:broken@feed", "SUMMARY:No start"),
	))

	// Validation.
	v := alice.ok("POST", "/calendar/v1/subscription/validate", J{"URL": ts.URL + "/cal.ics", "Mode": 1})
	if v["ValidationResult"].(J)["Result"] != float64(0) {
		t.Fatalf("validate: %v", v)
	}
	alice.refused("POST", "/calendar/v1/subscription/validate", J{"URL": "ftp://example.test/x.ics"}, 422, 2001)
	feed.set(404, "")
	if r := alice.ok("POST", "/calendar/v1/subscription/validate", J{"URL": ts.URL}); r["ValidationResult"].(J)["Result"] != float64(24) {
		t.Fatalf("validate 404: %v", r)
	}
	feed.set(200, "not a calendar")
	if r := alice.ok("POST", "/calendar/v1/subscription/validate", J{"URL": ts.URL}); r["ValidationResult"].(J)["Result"] != float64(2) {
		t.Fatalf("validate garbage: %v", r)
	}
	if r := alice.ok("POST", "/calendar/v1/subscription/validate", J{"URL": ts.URL, "Mode": 0}); r["ValidationResult"].(J)["Result"] != float64(0) {
		t.Fatalf("validate download only: %v", r)
	}
	feed.set(200, icsFeed(
		vevent("UID:a@feed", "DTSTAMP:20261201T000000Z", "DTSTART;TZID=/mozilla.org/20050126_1/Europe/Paris:20261215T100000",
			"DURATION:PT1H30M", "SUMMARY:Standup", "LOCATION:Room 1", "STATUS:CONFIRMED", "BEGIN:VALARM", "TRIGGER:-PT5M", "END:VALARM"),
		vevent("UID:b@feed", "DTSTAMP:20261201T000000Z", "DTSTART;VALUE=DATE:20261225", "DTEND;VALUE=DATE:20261226",
			"RRULE:FREQ=YEARLY", "SUMMARY:Holiday"),
		vevent("UID:c@feed", "DTSTAMP:20261201T000000Z", "DTSTART;TZID=Mars Standard Time:20261216T080000",
			"DTEND;TZID=Mars Standard Time:20261216T090000", "SUMMARY:Odd zone"),
		vevent("UID:broken@feed", "SUMMARY:No start"),
	))

	// Subscribe: the first sync writes the events.
	alice.refused("POST", "/calendar/v1", J{"Name": "x", "AddressID": alice.firstAddressID(), "URL": "javascript:alert(1)"}, 422, 2001)
	// webcal:// is https.
	web := alice.ok("POST", "/calendar/v1", J{"Name": "w", "AddressID": alice.firstAddressID(), "URL": "webcal://feeds.example.test/a.ics"})["Calendar"].(J)
	if u := alice.ok("GET", "/calendar/v1/"+web["ID"].(string)+"/subscription", nil)["CalendarSubscription"].(J)["URL"]; u != "https://feeds.example.test/a.ics" {
		t.Fatalf("webcal: %v", u)
	}
	alice.ok("DELETE", "/calendar/v1/"+web["ID"].(string), nil)
	cal := alice.subscribe(ts.URL + "/cal.ics")
	sub := alice.ok("GET", "/calendar/v1/"+cal.ID+"/subscription", nil)["CalendarSubscription"].(J)
	if sub["Status"] != float64(0) || sub["LastUpdateTime"].(float64) == 0 || sub["URL"] != ts.URL+"/cal.ics" {
		t.Fatalf("subscription: %v", sub)
	}
	evs := cal.feedEvents(t, alice)
	if len(evs) != 3 {
		t.Fatalf("events: %v", evs)
	}
	if a := evs["a@feed"]; !strings.Contains(a, "DTSTART;TZID=Europe/Paris:20261215T100000") || !strings.Contains(a, "DTEND;TZID=Europe/Paris:20261215T113000") ||
		!strings.Contains(a, "SUMMARY:Standup") || !strings.Contains(a, "LOCATION:Room 1") || !strings.Contains(a, "STATUS:CONFIRMED") ||
		strings.Contains(a, "VALARM") {
		t.Fatalf("event a:\n%s", a)
	}
	if b := evs["b@feed"]; !strings.Contains(b, "DTSTART;VALUE=DATE:20261225") || !strings.Contains(b, "RRULE:FREQ=YEARLY") {
		t.Fatalf("event b:\n%s", b)
	}
	if c := evs["c@feed"]; !strings.Contains(c, "DTSTART:20261216T080000Z") {
		t.Fatalf("event c:\n%s", c)
	}
	// The window query finds the recurring one in a later year.
	from, to := time.Date(2028, 12, 24, 0, 0, 0, 0, time.UTC), time.Date(2028, 12, 27, 0, 0, 0, 0, time.UTC)
	if ids := alice.window(cal.ID, from, to, "UTC", 3); len(ids) != 1 {
		t.Fatalf("window: %v", ids)
	}
	ids := map[string]string{}
	for _, e := range alice.calEvents(cal.ID) {
		ids[e["UID"].(string)] = e["ID"].(string)
	}

	// The feed changes: a renamed, b unchanged, c gone, d new.
	latest := alice.ok("GET", "/calendar/v1/"+cal.ID+"/modelevents/latest", nil)["CalendarModelEventID"].(string)
	feed.set(200, icsFeed(
		vevent("UID:a@feed", "DTSTAMP:20261202T000000Z", "DTSTART;TZID=Europe/Paris:20261215T100000",
			"DTEND;TZID=Europe/Paris:20261215T110000", "SUMMARY:Standup (moved)"),
		vevent("UID:b@feed", "DTSTAMP:20261201T000000Z", "DTSTART;VALUE=DATE:20261225", "DTEND;VALUE=DATE:20261226",
			"RRULE:FREQ=YEARLY", "SUMMARY:Holiday"),
		vevent("UID:d@feed", "DTSTAMP:20261201T000000Z", "DTSTART:20261217T120000Z", "DTEND:20261217T130000Z", "SUMMARY:Lunch"),
	))
	if err := srv.SyncCalendarSubscription(context.Background(), cal.ID); err != nil {
		t.Fatal(err)
	}
	evs = cal.feedEvents(t, alice)
	if len(evs) != 3 || !strings.Contains(evs["a@feed"], "SUMMARY:Standup (moved)") || evs["c@feed"] != "" || !strings.Contains(evs["d@feed"], "SUMMARY:Lunch") {
		t.Fatalf("events after a change: %v", evs)
	}
	after := map[string]string{}
	for _, e := range alice.calEvents(cal.ID) {
		after[e["UID"].(string)] = e["ID"].(string)
	}
	if after["a@feed"] != ids["a@feed"] || after["b@feed"] != ids["b@feed"] {
		t.Fatalf("event IDs changed: %v -> %v", ids, after)
	}
	loop := alice.ok("GET", "/calendar/v1/"+cal.ID+"/modelevents/"+latest, nil)
	actions := map[string]float64{}
	for _, x := range listOf(loop, "CalendarEvents") {
		actions[x.(J)["ID"].(string)] = x.(J)["Action"].(float64)
	}
	if actions[ids["a@feed"]] != 2 || actions[ids["c@feed"]] != 0 || actions[after["d@feed"]] != 1 || len(actions) != 3 {
		t.Fatalf("event loop: %v", loop)
	}
	if s := listOf(loop, "CalendarSubscriptions"); len(s) != 1 || s[0].(J)["CalendarSubscription"].(J)["Status"] != float64(0) {
		t.Fatalf("subscription loop: %v", loop)
	}

	// A failing feed keeps the events and says why.
	feed.set(500, "")
	if err := srv.SyncCalendarSubscription(context.Background(), cal.ID); err != nil {
		t.Fatal(err)
	}
	if s := alice.ok("GET", "/calendar/v1/"+cal.ID+"/subscription", nil)["CalendarSubscription"].(J); s["Status"] != float64(25) {
		t.Fatalf("status after a 500: %v", s)
	}
	if n := len(alice.calEvents(cal.ID)); n != 3 {
		t.Fatalf("events after a failure: %d", n)
	}

	// A URL shaped like a public link of a server that is not this one is
	// fetched, not looked up here.
	feed.set(200, icsFeed(vevent("UID:x@other", "DTSTAMP:20261201T000000Z", "DTSTART:20261218T120000Z", "SUMMARY:Elsewhere")))
	if r := alice.ok("POST", "/calendar/v1/subscription/validate", J{"URL": ts.URL + "/api/calendar/v1/url/abc/calendar.ics?CacheKey=x"}); r["ValidationResult"].(J)["Result"] != float64(0) {
		t.Fatalf("another server's link: %v", r)
	}

	// Checks are limited per account.
	for i := 0; ; i++ {
		st, _ := alice.call("POST", "/calendar/v1/subscription/validate", J{"URL": ts.URL})
		if st == 429 {
			break
		}
		if i > 25 {
			t.Fatal("validation is not limited")
		}
	}

	// Deleting the calendar ends the subscription.
	alice.ok("DELETE", "/calendar/v1/"+cal.ID, nil)
	if err := srv.SyncCalendarSubscription(context.Background(), cal.ID); err != nil {
		t.Fatal(err)
	}
}

// A subscription to a public link of this server is read in process.
func TestCalendarSubscriptionToOwnLink(t *testing.T) {
	alice, bob := twoUsers(t)
	src := alice.newKeyedCalendar("Team")
	s := newEventSigner(t)
	alice.created(src.ID, src.MemberID, src.encryptedEvent(t, s,
		[]string{"UID:own@example.test", "DTSTAMP:20261201T090000Z", "DTSTART:20261215T100000Z", "DTEND:20261215T110000Z"},
		[]string{"UID:own@example.test", "DTSTAMP:20261201T090000Z", "SUMMARY:Shared plan"}))
	body, cacheKey, passKey := src.linkPayload(t, true)
	link := alice.ok("POST", "/calendar/v1/"+src.ID+"/urls", body)["CalendarUrl"].(J)
	feedURL := "https://calendar.example.test/api/calendar/v1/url/" + link["CalendarUrlID"].(string) + "/calendar.ics?CacheKey=" + cacheKey + "&PassphraseKey=" + passKey
	cal := bob.subscribe(feedURL)
	evs := cal.feedEvents(t, bob)
	if !strings.Contains(evs["own@example.test"], "SUMMARY:Shared plan") {
		t.Fatalf("events: %v", evs)
	}
}

// Fetching from private addresses is refused unless allowed.
func TestCalendarSubscriptionPrivateRefused(t *testing.T) {
	ts := httptest.NewServer(&feedServer{status: 200, body: icsFeed()})
	defer ts.Close()
	alice, _ := newAlice(t)
	r := alice.ok("POST", "/calendar/v1/subscription/validate", J{"URL": ts.URL})
	if r["ValidationResult"].(J)["Result"] != float64(20) {
		t.Fatalf("private address: %v", r)
	}
}
