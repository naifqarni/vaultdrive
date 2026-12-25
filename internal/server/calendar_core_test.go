package server_test

import (
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// calendarUsers is twoUsers with the store, to add a member to a calendar
// directly (sharing is calendar_collab.go's).
func calendarUsers(t *testing.T) (alice, bob *client, st *store.Store) {
	t.Helper()
	alice, st = newServer(t)
	bob = &client{t: t, base: alice.base}
	for _, u := range []struct {
		c    *client
		name string
	}{{alice, "alice"}, {bob, "bob"}} {
		if _, err := account.Create(st, account.Params{Name: u.name, Email: u.name + "@example.test", Password: []byte("password " + u.name), MaxSpace: 64 << 20}); err != nil {
			t.Fatal(err)
		}
		if status, res := u.c.login(u.name, "password "+u.name); status != 200 {
			t.Fatalf("login: %v", res)
		}
	}
	return alice, bob, st
}

// addCalendarMember gives bob a read-only member of a calendar, as an
// accepted invitation would, and returns its ID.
func addCalendarMember(t *testing.T, st *store.Store, bob *client, calendarID string) string {
	t.Helper()
	var userID string
	if err := st.SystemQ("test").QueryRow(`SELECT id FROM users WHERE name='bob'`).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	id := store.NewID()
	if _, err := st.SystemQ("test").Exec(`INSERT INTO calendar_members(id,calendar_id,user_id,address_id,email,permissions,name,color,flags,created)
		VALUES(?,?,?,?,?,?,?,?,?,?)`, id, calendarID, userID, bob.firstAddressID(), "bob@example.test", 96, "Alice's", "#DB60D6", 1, store.Now()); err != nil {
		t.Fatal(err)
	}
	return id
}

// Bootstrap, keys, passphrases, the caller's settings and own member
// (calendar_core.go).
func TestCalendarBootstrapAndSettings(t *testing.T) {
	alice, bob, st := calendarUsers(t)
	calID, memberID := alice.newCalendar("Mine")
	latest := alice.ok("GET", "/core/v4/events/latest", nil)["EventID"].(string)

	boot := alice.ok("GET", "/calendar/v2/"+calID+"/bootstrap", nil)
	keys, pass := boot["Keys"].([]any), boot["Passphrase"].(J)
	members, set := boot["Members"].([]any), boot["CalendarSettings"].(J)
	if len(keys) != 1 || keys[0].(J)["Flags"] != float64(3) || keys[0].(J)["PassphraseID"] != pass["ID"] {
		t.Fatalf("bootstrap keys: %v", boot)
	}
	mps := pass["MemberPassphrases"].([]any)
	if pass["Flags"] != float64(1) || len(mps) != 1 || mps[0].(J)["MemberID"] != memberID || len(pass["Invitations"].([]any)) != 0 {
		t.Fatalf("bootstrap passphrase: %v", pass)
	}
	if len(members) != 1 || members[0].(J)["ID"] != memberID || members[0].(J)["Flags"] != float64(1) {
		t.Fatalf("bootstrap members: %v", members)
	}
	// A new calendar has the client's default reminders
	// (DEFAULT_PART_DAY_NOTIFICATIONS, DEFAULT_FULL_DAY_NOTIFICATIONS).
	if set["CalendarID"] != calID || set["DefaultEventDuration"] != float64(60) || set["MakesUserBusy"] != float64(1) ||
		fmt.Sprint(set["DefaultPartDayNotifications"]) != "[map[Trigger:-PT15M Type:1] map[Trigger:-PT15M Type:0]]" ||
		fmt.Sprint(set["DefaultFullDayNotifications"]) != "[map[Trigger:-PT15H Type:1] map[Trigger:-PT15H Type:0]]" {
		t.Fatalf("bootstrap settings: %v", set)
	}

	// A calendar not set up yet: the client reads INCOMPLETE_SETUP from
	// the first member and sets it up.
	cal := alice.ok("POST", "/calendar/v1", J{"Name": "Bare", "Color": "#8080FF", "AddressID": alice.firstAddressID()})["Calendar"].(J)
	bare := alice.ok("GET", "/calendar/v2/"+cal["ID"].(string)+"/bootstrap", nil)
	if bare["Passphrase"].(J)["ID"] != "" || bare["Members"].([]any)[0].(J)["Flags"] != float64(8) || len(bare["Keys"].([]any)) != 0 {
		t.Fatalf("bootstrap of a calendar not set up: %v", bare)
	}

	if k := alice.ok("GET", "/calendar/v1/"+calID+"/keys/all", nil)["Keys"].([]any); len(k) != 1 || k[0].(J)["ID"] != keys[0].(J)["ID"] {
		t.Fatalf("keys/all: %v", k)
	}
	if p := alice.ok("GET", "/calendar/v1/"+calID+"/passphrases", nil)["Passphrases"].([]any); len(p) != 1 || p[0].(J)["ID"] != pass["ID"] ||
		len(p[0].(J)["MemberPassphrases"].([]any)) != 1 {
		t.Fatalf("passphrases: %v", p)
	}

	// ReturnFlags=0 (the Calendar app) leaves the flags out.
	for flags, want := range map[string]bool{"0": false, "1": true} {
		cals := alice.ok("GET", "/calendar/v1?OrderBy=0&ReturnFlags="+flags, nil)["Calendars"].([]any)
		_, has := cals[0].(J)["Members"].([]any)[0].(J)["Flags"]
		if has != want {
			t.Fatalf("ReturnFlags=%s: %v", flags, cals)
		}
	}

	// Settings: partial, checked, on the calendar's loop for this member only.
	notif := []J{{"Type": 1, "Trigger": "-PT15M"}, {"Type": 0, "Trigger": "PT0S"}}
	set = alice.ok("PUT", "/calendar/v1/"+calID+"/settings", J{"DefaultEventDuration": 30, "DefaultPartDayNotifications": notif,
		"DefaultFullDayNotifications": []J{{"Type": 1, "Trigger": "-P1DT15H"}}, "MakesUserBusy": 0})["CalendarSettings"].(J)
	if set["DefaultEventDuration"] != float64(30) || set["MakesUserBusy"] != float64(0) || len(set["DefaultPartDayNotifications"].([]any)) != 2 ||
		set["DefaultFullDayNotifications"].([]any)[0].(J)["Trigger"] != "-P1DT15H" {
		t.Fatalf("settings: %v", set)
	}
	set = alice.ok("PUT", "/calendar/v1/"+calID+"/settings", J{"DefaultEventDuration": 90})["CalendarSettings"].(J)
	if set["DefaultEventDuration"] != float64(90) || len(set["DefaultPartDayNotifications"].([]any)) != 2 {
		t.Fatalf("partial settings: %v", set)
	}
	for _, bad := range []J{
		{"DefaultEventDuration": 0},
		{"MakesUserBusy": 2},
		{"DefaultPartDayNotifications": []J{{"Type": 1, "Trigger": "soon"}}},
		{"DefaultPartDayNotifications": []J{{"Type": 7, "Trigger": "-PT1H"}}},
		{"DefaultPartDayNotifications": []J{{"Type": 1, "Trigger": "-PT"}}},
		{"DefaultFullDayNotifications": []J{{"Type": 1, "Trigger": "-PT1M"}, {"Type": 1, "Trigger": "-PT2M"}, {"Type": 1, "Trigger": "-PT3M"},
			{"Type": 1, "Trigger": "-PT4M"}, {"Type": 1, "Trigger": "-PT5M"}, {"Type": 1, "Trigger": "-PT6M"}}},
	} {
		alice.refused("PUT", "/calendar/v1/"+calID+"/settings", bad, 422, 2001)
	}
	if n := countRows(t, st, `SELECT COUNT(*) FROM calendar_model_events WHERE calendar_id=? AND kind=3 AND member_id=?`, calID, memberID); n != 2 {
		t.Fatalf("settings model events: %d", n)
	}

	// The owner's own member.
	m := alice.ok("PUT", "/calendar/v1/"+calID+"/members/"+memberID, J{"Name": " Renamed ", "Color": "#DB60D6", "Display": 0, "Description": "d"})["Member"].(J)
	if m["Name"] != "Renamed" || m["Color"] != "#DB60D6" || m["Display"] != float64(0) || m["Description"] != "d" || m["Permissions"] != float64(127) {
		t.Fatalf("member: %v", m)
	}
	alice.refused("PUT", "/calendar/v1/"+calID+"/members/"+memberID, J{"Name": " "}, 422, 2001)
	alice.refused("PUT", "/calendar/v1/"+calID+"/members/"+memberID, J{"Color": "red"}, 422, 2001)
	alice.refused("PUT", "/calendar/v1/"+calID+"/members/"+memberID, J{"Display": 3}, 422, 2001)
	alice.refused("PUT", "/calendar/v1/"+calID+"/members/"+memberID, J{"Permissions": 96}, 422, 2011)
	ev := alice.ok("GET", "/core/v4/events/"+latest, nil)
	if ms := ev["CalendarMembers"].([]any); len(ms) != 1 || ms[0].(J)["Member"].(J)["Name"] != "Renamed" {
		t.Fatalf("member event: %v", ev)
	}

	// Another account sees none of it.
	for _, r := range []struct{ method, path string }{
		{"GET", "/calendar/v2/" + calID + "/bootstrap"},
		{"GET", "/calendar/v1/" + calID + "/keys/all"},
		{"GET", "/calendar/v1/" + calID + "/passphrases"},
		{"PUT", "/calendar/v1/" + calID + "/settings"},
		{"PUT", "/calendar/v1/" + calID + "/members/" + memberID},
	} {
		bob.refused(r.method, r.path, J{"DefaultEventDuration": 30, "Name": "x"}, 422, 2501)
	}

	// A member of a shared calendar sees their own member and settings,
	// and may rename and recolour their view of it, but not the owner's.
	bobMember := addCalendarMember(t, st, bob, calID)
	bobLatest := bob.ok("GET", "/core/v4/events/latest", nil)["EventID"].(string)
	boot = bob.ok("GET", "/calendar/v2/"+calID+"/bootstrap", nil)
	if ms := boot["Members"].([]any); len(ms) != 1 || ms[0].(J)["ID"] != bobMember ||
		len(boot["Passphrase"].(J)["MemberPassphrases"].([]any)) != 0 || boot["CalendarSettings"].(J)["DefaultEventDuration"] != float64(60) {
		t.Fatalf("member's bootstrap: %v", boot)
	}
	if m := bob.ok("PUT", "/calendar/v1/"+calID+"/members/"+bobMember, J{"Name": "Alice's work", "Color": "#F78400", "Priority": 4})["Member"].(J); m["Name"] != "Alice's work" || m["Priority"] != float64(4) {
		t.Fatalf("member's own member: %v", m)
	}
	bob.refused("PUT", "/calendar/v1/"+calID+"/members/"+memberID, J{"Name": "Hijacked"}, 422, 2011)
	bob.ok("PUT", "/calendar/v1/"+calID+"/settings", J{"MakesUserBusy": 0})
	if n := countRows(t, st, `SELECT COUNT(*) FROM calendar_model_events WHERE calendar_id=? AND kind=3 AND member_id=?`, calID, bobMember); n != 1 {
		t.Fatalf("member's settings model events: %d", n)
	}
	if s := alice.ok("GET", "/calendar/v2/"+calID+"/bootstrap", nil)["CalendarSettings"].(J); s["MakesUserBusy"] != float64(0) || s["DefaultEventDuration"] != float64(90) {
		t.Fatalf("owner's settings changed: %v", s)
	}
	ev = bob.ok("GET", "/core/v4/events/"+bobLatest, nil)
	if ms := ev["CalendarMembers"].([]any); len(ms) != 1 || ms[0].(J)["ID"] != bobMember {
		t.Fatalf("member's event: %v", ev)
	}
}

// Resetting calendar keys after a password reset, then reactivating an old
// key, and the cleanup of calendars the user lost access to.
func TestCalendarKeysResetAndReactivate(t *testing.T) {
	alice, bob, st := calendarUsers(t)
	addr := alice.firstAddressID()
	cal := alice.ok("POST", "/calendar/v1", J{"Name": "Mine", "Color": "#8080FF", "Display": 1, "AddressID": addr})["Calendar"].(J)
	calID, memberID := cal["ID"].(string), cal["Members"].([]any)[0].(J)["ID"].(string)
	body, oldKey, _ := calendarSetupKey(t, addr)
	oldKeyID := alice.ok("POST", "/calendar/v1/"+calID+"/keys", body)["Key"].(J)["ID"].(string)
	bobMember := addCalendarMember(t, st, bob, calID)
	bobLatest := bob.ok("GET", "/core/v4/events/latest", nil)["EventID"].(string)

	// Only the owner resets.
	bob.refused("POST", "/calendar/v1/keys/reset", J{"CalendarKeys": J{calID: calendarSetupBody(t, bob.firstAddressID())}}, 422, 2011)
	alice.refused("POST", "/calendar/v1/keys/reset", J{"CalendarKeys": J{"nope": calendarSetupBody(t, addr)}}, 422, 2501)
	bad := calendarSetupBody(t, addr)
	bad["PrivateKey"] = "not a key"
	alice.refused("POST", "/calendar/v1/keys/reset", J{"CalendarKeys": J{calID: bad}}, 422, 2001)

	body, _, newPass := calendarSetupKey(t, addr)
	res := alice.ok("POST", "/calendar/v1/keys/reset", J{"CalendarKeys": J{calID: body}})["CalendarKeys"].(J)[calID].(J)
	newKeyID, newPassID := res["Key"].(J)["ID"].(string), res["Passphrase"].(J)["ID"].(string)
	keys := alice.ok("GET", "/calendar/v1/"+calID+"/keys/all", nil)["Keys"].([]any)
	if len(keys) != 2 || keys[0].(J)["ID"] != newKeyID || keys[0].(J)["Flags"] != float64(3) || keys[1].(J)["Flags"] != float64(0) {
		t.Fatalf("keys after reset: %v", keys)
	}
	passes := alice.ok("GET", "/calendar/v1/"+calID+"/passphrases", nil)["Passphrases"].([]any)
	if len(passes) != 2 || passes[0].(J)["ID"] != newPassID || passes[0].(J)["Flags"] != float64(1) || passes[1].(J)["Flags"] != float64(0) {
		t.Fatalf("passphrases after reset: %v", passes)
	}
	boot := alice.ok("GET", "/calendar/v2/"+calID+"/bootstrap", nil)
	if boot["Passphrase"].(J)["ID"] != newPassID || boot["Members"].([]any)[0].(J)["Flags"] != float64(1) {
		t.Fatalf("bootstrap after reset: %v", boot)
	}
	if n := countRows(t, st, `SELECT COUNT(*) FROM calendar_model_events WHERE calendar_id=? AND kind=2`, calID); n != 3 {
		t.Fatalf("key model events: %d", n)
	}
	// The other member lost access, and hears of it.
	if f := bob.ok("GET", "/calendar/v2/"+calID+"/bootstrap", nil)["Members"].([]any)[0].(J)["Flags"]; f != float64(16) {
		t.Fatalf("member after reset: %v", f)
	}
	ev := bob.ok("GET", "/core/v4/events/"+bobLatest, nil)
	if ms := ev["CalendarMembers"].([]any); len(ms) != 1 || ms[0].(J)["Member"].(J)["Flags"] != float64(16) {
		t.Fatalf("member's reset event: %v", ev)
	}
	bobLatest = ev["EventID"].(string)

	// Reactivation: the old key, unlocked with the old passphrase, locked
	// with the new one.
	if _, err := st.SystemQ("test").Exec(`UPDATE calendar_members SET flags=3 WHERE id=?`, memberID); err != nil {
		t.Fatal(err)
	}
	relocked, err := oldKey.Lock(newPass)
	if err != nil {
		t.Fatal(err)
	}
	armored, _ := relocked.Armor()
	other, _ := lockedKey(t, "other@example.test", newPass)
	otherLocked, _ := other.Lock(newPass)
	otherArmored, _ := otherLocked.Armor()
	alice.refused("PUT", "/calendar/v1/"+calID+"/keys/"+oldKeyID, J{"PrivateKey": otherArmored}, 422, 2001)
	bob.refused("PUT", "/calendar/v1/"+calID+"/keys/"+oldKeyID, J{"PrivateKey": armored}, 422, 2011)
	alice.refused("PUT", "/calendar/v1/"+calID+"/keys/nope", J{"PrivateKey": armored}, 422, 2501)
	key := alice.ok("PUT", "/calendar/v1/"+calID+"/keys/"+oldKeyID, J{"PrivateKey": armored})["Key"].(J)
	if key["Flags"] != float64(1) || key["PassphraseID"] != newPassID {
		t.Fatalf("reactivated key: %v", key)
	}
	k, err := crypto.NewKeyFromArmored(key["PrivateKey"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.Unlock(newPass); err != nil {
		t.Fatalf("reactivated key does not open with the new passphrase: %v", err)
	}
	alice.refused("PUT", "/calendar/v1/"+calID+"/keys/"+oldKeyID, J{"PrivateKey": armored}, 422, 2011)
	if f := alice.ok("GET", "/calendar/v1/"+calID, nil)["Calendar"].(J)["Members"].([]any)[0].(J)["Flags"]; f != float64(1) {
		t.Fatalf("UPDATE_PASSPHRASE left after reactivation: %v", f)
	}

	// The member cleans up: the calendar they lost leaves their list.
	bob.ok("POST", "/calendar/v1/keys/reset", J{"CalendarKeys": J{}})
	bob.refused("GET", "/calendar/v1/"+calID, nil, 422, 2501)
	if n := countRows(t, st, `SELECT COUNT(*) FROM calendar_members WHERE id=?`, bobMember); n != 0 {
		t.Fatalf("lost member left: %d", n)
	}
	ev = bob.ok("GET", "/core/v4/events/"+bobLatest, nil)
	if cs := ev["Calendars"].([]any); len(cs) != 1 || cs[0].(J)["ID"] != calID || cs[0].(J)["Action"] != float64(0) {
		t.Fatalf("cleanup event: %v", ev)
	}
	// The owner keeps the calendar.
	alice.ok("GET", "/calendar/v1/"+calID, nil)
}

// Time zones the client may offer, and their VTIMEZONE.
func TestCalendarTimezones(t *testing.T) {
	alice, _ := newAlice(t)
	zones := alice.ok("GET", "/calendar/v1/timezones", nil)["Timezones"].([]any)
	has := map[any]bool{}
	for _, z := range zones {
		has[z] = true
	}
	if len(zones) < 300 || !has["Europe/Zurich"] || !has["Asia/Riyadh"] || !has["UTC"] {
		t.Fatalf("time zones: %d %v", len(zones), zones[:5])
	}
	q := "Timezones[]=" + url.QueryEscape("Europe/Zurich") + "&Timezones[]=" + url.QueryEscape("Asia/Riyadh") + "&Timezones[]=" + url.QueryEscape("Nowhere/Land")
	tz := alice.ok("GET", "/calendar/v1/vtimezones?"+q, nil)["Timezones"].(J)
	if len(tz) != 2 {
		t.Fatalf("vtimezones: %v", tz)
	}
	zurich := tz["Europe/Zurich"].(string)
	for _, want := range []string{"BEGIN:VTIMEZONE\r\nTZID:Europe/Zurich\r\n", "TZOFFSETTO:+0200\r\nDTSTART:19700329T020000\r\nRRULE:FREQ=YEARLY;BYMONTH=3;BYDAY=-1SU\r\n",
		"TZOFFSETTO:+0100\r\nDTSTART:19701025T030000\r\nRRULE:FREQ=YEARLY;BYMONTH=10;BYDAY=-1SU\r\n", "END:VTIMEZONE\r\n"} {
		if !strings.Contains(zurich, want) {
			t.Fatalf("Europe/Zurich lacks %q:\n%s", want, zurich)
		}
	}
	if r := tz["Asia/Riyadh"].(string); !strings.Contains(r, "TZOFFSETFROM:+0300\r\nTZOFFSETTO:+0300\r\n") || strings.Contains(r, "DAYLIGHT") {
		t.Fatalf("Asia/Riyadh:\n%s", r)
	}
	many := strings.Repeat("Timezones[]=UTC&", 11)
	alice.refused("GET", "/calendar/v1/vtimezones?"+many, nil, 422, 2001)
}

// Booking pages are not offered: the user has none, and the other routes
// answer errors the client shows.
func TestCalendarBookings(t *testing.T) {
	alice, _ := newAlice(t)
	if pages := alice.ok("GET", "/calendar/v1/booking", nil)["BookingPages"].([]any); len(pages) != 0 {
		t.Fatalf("booking pages: %v", pages)
	}
	alice.refused("POST", "/calendar/v1/booking", J{"CalendarID": "x"}, 422, 2011)
	for _, m := range []string{"GET", "PUT", "DELETE"} {
		alice.refused(m, "/calendar/v1/booking/abc", J{}, 422, 2501)
	}
	visitor := &client{t: t, base: alice.base}
	visitor.refused("GET", "/calendar/v1/booking/external/abc?Start=1&End=2", nil, 422, 2501)
	visitor.refused("GET", "/calendar/v1/booking/external/abc/next-slot?StartTime=1", nil, 422, 2501)
	visitor.refused("POST", "/calendar/v1/booking/external/abc/slots/s/confirm", J{}, 422, 2501)
	// The per-calendar routes of the same shape are still served.
	calID, _ := alice.newCalendar("Mine")
	alice.ok("GET", "/calendar/v1/"+calID+"/passphrases", nil)
	alice.ok("PUT", "/calendar/v1/"+calID+"/settings", J{"MakesUserBusy": 1})
	if s, _ := alice.call("GET", "/calendar/v1/"+calID+"/unknown", nil); s != 404 {
		t.Fatalf("unknown calendar route: %d", s)
	}
}

// The own member's Name and Description are limited in characters, as at
// creation (MAX_CHARS_API), not in bytes: an 80-character Arabic name is
// 160 bytes, and the edit modal sends it back on every change.
func TestCalendarMemberNameCountsCharacters(t *testing.T) {
	alice, _ := newAlice(t)
	name := strings.Repeat("تقويم", 16) // 80 characters
	cal := alice.ok("POST", "/calendar/v1", J{"Name": name, "Color": "#8080FF", "AddressID": alice.firstAddressID()})["Calendar"].(J)
	calID, memberID := cal["ID"].(string), cal["Members"].([]any)[0].(J)["ID"].(string)
	path := "/calendar/v1/" + calID + "/members/" + memberID
	desc := strings.Repeat("و", 255)
	m := alice.ok("PUT", path, J{"Name": name, "Description": desc, "Color": "#DB60D6", "Display": 1})["Member"].(J)
	if m["Name"] != name || m["Description"] != desc || m["Color"] != "#DB60D6" {
		t.Fatalf("member: %v", m)
	}
	alice.refused("PUT", path, J{"Name": strings.Repeat("ع", 101)}, 422, 2001)
	alice.refused("PUT", path, J{"Description": strings.Repeat("و", 256)}, 422, 2001)
}

// An account that never changed its Calendar settings has the client's
// defaults: a 7-day week (packages/calendar/calendar.ts).
func TestCalendarUserSettingsDefaults(t *testing.T) {
	alice, _ := newAlice(t)
	set := alice.ok("GET", "/calendar/v1/user-settings", nil)["CalendarUserSettings"].(J)
	if set["WeekLength"] != float64(7) || set["PrimaryTimezone"] != "UTC" {
		t.Fatalf("user settings: %v", set)
	}
	alice.ok("PUT", "/calendar/v1/user-settings", J{"WeekLength": 5})
	if set := alice.ok("GET", "/calendar/v1/user-settings", nil)["CalendarUserSettings"].(J); set["WeekLength"] != float64(5) {
		t.Fatalf("user settings after a change: %v", set)
	}
}
