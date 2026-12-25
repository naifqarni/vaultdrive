package server_test

import (
	"encoding/base64"
	"strconv"
	"testing"

	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/server"
)

// firstAddressID is the ID of the signed-in user's first address.
func (c *client) firstAddressID() string {
	c.t.Helper()
	addrs := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)
	return addrs[0].(J)["ID"].(string)
}

// calendarSetupBody is what the web client sends to set up a calendar's
// key (generateCalendarKeyPayload): a fresh key locked with a random
// passphrase, and the passphrase split into a key packet and a data packet.
func calendarSetupBody(t testing.TB, addressID string) J {
	t.Helper()
	body, _, _ := calendarSetupKey(t, addressID)
	return body
}

// calendarSetupKey is calendarSetupBody with the calendar key, unlocked,
// and its passphrase.
func calendarSetupKey(t testing.TB, addressID string) (body J, key *crypto.Key, pass []byte) {
	t.Helper()
	pass = randBytes(32)
	key, armoredKey := lockedKey(t.(*testing.T), "calendar@example.test", pass)
	encKey, err := crypto.GenerateKey("address", "address@example.test", "x25519", 0)
	if err != nil {
		t.Fatal(err)
	}
	kr, _ := crypto.NewKeyRing(encKey)
	msg, err := kr.Encrypt(crypto.NewPlainMessage(pass), nil)
	if err != nil {
		t.Fatal(err)
	}
	split, err := msg.SplitMessage()
	if err != nil {
		t.Fatal(err)
	}
	sig, err := kr.SignDetached(crypto.NewPlainMessage(pass))
	if err != nil {
		t.Fatal(err)
	}
	armSig, _ := sig.GetArmored()
	return J{"AddressID": addressID, "Signature": armSig, "PrivateKey": armoredKey, "Passphrase": J{
		"KeyPacket":  base64.StdEncoding.EncodeToString(split.GetBinaryKeyPacket()),
		"DataPacket": base64.StdEncoding.EncodeToString(split.GetBinaryDataPacket()),
	}}, key, pass
}

// newCalendar creates and sets up a calendar the way the web client does on
// first start (setupCalendarHelper), and returns its ID and the owner's
// member ID.
func (c *client) newCalendar(name string) (calendarID, memberID string) {
	c.t.Helper()
	addr := c.firstAddressID()
	cal := c.ok("POST", "/calendar/v1", J{"Name": name, "Description": "", "Color": "#8080FF", "Display": 1, "AddressID": addr})["Calendar"].(J)
	calendarID = cal["ID"].(string)
	memberID = cal["Members"].([]any)[0].(J)["ID"].(string)
	c.ok("POST", "/calendar/v1/"+calendarID+"/keys", calendarSetupBody(c.t, addr))
	return calendarID, memberID
}

// Calendars (calendar_core.go): create, set up, list, get, delete, and the
// account event loop's Calendars, CalendarMembers and CalendarUserSettings.
func TestCalendarLifecycle(t *testing.T) {
	alice, bob := twoUsers(t)
	latest := alice.ok("GET", "/core/v4/events/latest", nil)["EventID"].(string)

	if cals := alice.ok("GET", "/calendar/v1?OrderBy=0&ReturnFlags=1", nil)["Calendars"].([]any); len(cals) != 0 {
		t.Fatalf("new account has calendars: %v", cals)
	}
	addr := alice.firstAddressID()
	alice.refused("POST", "/calendar/v1", J{"Name": " ", "AddressID": addr}, 422, 2001)
	alice.refused("POST", "/calendar/v1", J{"Name": "x", "AddressID": "nope"}, 422, 2001)
	alice.refused("POST", "/calendar/v1", J{"Name": "x", "Color": "red;background:url(x)", "AddressID": addr}, 422, 2001)
	alice.refused("POST", "/calendar/v1", J{"Name": "x", "Color": "#8080FF", "Display": 7, "AddressID": addr}, 422, 2001)

	cal := alice.ok("POST", "/calendar/v1", J{"Name": "My calendar", "Description": "d", "Color": "#8080FF", "Display": 1, "AddressID": addr})["Calendar"].(J)
	id := cal["ID"].(string)
	m := cal["Members"].([]any)[0].(J)
	if cal["Type"] != float64(0) || cal["Owner"].(J)["Email"] != "alice@example.test" || m["Permissions"] != float64(127) ||
		m["Flags"] != float64(8) || m["Name"] != "My calendar" || m["AddressID"] != addr {
		t.Fatalf("created calendar: %v", cal)
	}

	setup := alice.ok("POST", "/calendar/v1/"+id+"/keys", calendarSetupBody(t, addr))
	key, pass := setup["Key"].(J), setup["Passphrase"].(J)
	if key["Flags"] != float64(3) || key["PassphraseID"] != pass["ID"] || pass["Flags"] != float64(1) {
		t.Fatalf("setup: %v", setup)
	}
	mp := pass["MemberPassphrases"].([]any)[0].(J)
	if _, err := crypto.NewPGPMessageFromArmored(mp["Passphrase"].(string)); err != nil || mp["MemberID"] != m["ID"] {
		t.Fatalf("member passphrase: %v %v", mp, err)
	}
	alice.refused("POST", "/calendar/v1/"+id+"/keys", calendarSetupBody(t, addr), 422, 2500)

	got := alice.ok("GET", "/calendar/v1/"+id, nil)["Calendar"].(J)
	if got["Members"].([]any)[0].(J)["Flags"] != float64(1) {
		t.Fatalf("set up calendar still incomplete: %v", got)
	}
	if cals := alice.ok("GET", "/calendar/v1", nil)["Calendars"].([]any); len(cals) != 1 || cals[0].(J)["ID"] != id {
		t.Fatalf("list: %v", cals)
	}

	// Settings of the account.
	us := alice.ok("GET", "/calendar/v1/user-settings", nil)["CalendarUserSettings"].(J)
	if us["ViewPreference"] != float64(1) || us["DefaultCalendarID"] != id {
		t.Fatalf("default user settings: %v", us)
	}
	alice.refused("PUT", "/calendar/v1/user-settings", J{"DefaultCalendarID": "nope"}, 422, 2001)
	us = alice.ok("PUT", "/calendar/v1/user-settings", J{"PrimaryTimezone": "Asia/Riyadh", "AutoDetectPrimaryTimezone": 1, "DefaultCalendarID": id, "Bogus": 1})["CalendarUserSettings"].(J)
	if us["PrimaryTimezone"] != "Asia/Riyadh" || us["DefaultCalendarID"] != id || us["Bogus"] != nil {
		t.Fatalf("updated user settings: %v", us)
	}
	if us["DisplayHijri"] != float64(0) || us["DisplayWeekNumber"] != float64(0) {
		t.Fatalf("Hijri dates or week numbers on by default: %v", us)
	}
	if us = alice.ok("PUT", "/calendar/v1/user-settings", J{"DisplayHijri": 1})["CalendarUserSettings"].(J); us["DisplayHijri"] != float64(1) {
		t.Fatalf("Hijri dates setting not kept: %v", us)
	}
	for _, bad := range []any{2, -1, "1", true} {
		alice.refused("PUT", "/calendar/v1/user-settings", J{"DisplayHijri": bad}, 422, 2001)
	}

	// The account event loop announces the calendar, its member and the settings.
	ev := alice.ok("GET", "/core/v4/events/"+latest, nil)
	cs, ms := ev["Calendars"].([]any), ev["CalendarMembers"].([]any)
	if len(cs) != 1 || cs[0].(J)["Action"] != float64(1) || cs[0].(J)["Calendar"].(J)["ID"] != id {
		t.Fatalf("Calendars event: %v", ev)
	}
	if len(ms) != 1 || ms[0].(J)["Member"].(J)["Flags"] != float64(1) {
		t.Fatalf("CalendarMembers event: %v", ev)
	}
	if ev["CalendarUserSettings"].(J)["PrimaryTimezone"] != "Asia/Riyadh" {
		t.Fatalf("CalendarUserSettings event: %v", ev)
	}
	latest = ev["EventID"].(string)

	// Another account sees nothing of it.
	bob.refused("GET", "/calendar/v1/"+id, nil, 422, 2501)
	bob.refused("DELETE", "/calendar/v1/"+id, nil, 422, 2501)
	bob.refused("POST", "/calendar/v1/"+id+"/keys", calendarSetupBody(t, bob.firstAddressID()), 422, 2501)

	alice.ok("DELETE", "/calendar/v1/"+id, nil)
	alice.refused("GET", "/calendar/v1/"+id, nil, 422, 2501)
	ev = alice.ok("GET", "/core/v4/events/"+latest, nil)
	if cs := ev["Calendars"].([]any); len(cs) != 1 || cs[0].(J)["Action"] != float64(0) || cs[0].(J)["ID"] != id {
		t.Fatalf("delete event: %v", ev)
	}
	// A second calendar gets the next priority.
	_, _ = alice.newCalendar("Work")
	two, _ := alice.newCalendar("Home")
	got = alice.ok("GET", "/calendar/v1/"+two, nil)["Calendar"].(J)
	if p := got["Members"].([]any)[0].(J)["Priority"].(float64); p < 2 {
		t.Fatalf("priority %s", strconv.FormatFloat(p, 'f', 0, 64))
	}
}

// Deleting an account deletes its calendars.
func TestCalendarDeletedWithUser(t *testing.T) {
	alice, st := newAlice(t)
	alice.newCalendar("Mine")
	if err := server.DeleteUser(st, "alice"); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"calendars", "calendar_members", "calendar_keys", "calendar_passphrases", "calendar_member_passphrases", "calendar_settings", "calendar_user_settings"} {
		if n := countRows(t, st, `SELECT COUNT(*) FROM `+table); n != 0 {
			t.Fatalf("%s: %d rows left", table, n)
		}
	}
}

// The first calendar becomes the default; later ones do not take it, and
// deleting the default hands it to the oldest calendar left.
func TestCalendarDefault(t *testing.T) {
	alice, _ := newAlice(t)
	def := func() any {
		return alice.ok("GET", "/calendar/v1/user-settings", nil)["CalendarUserSettings"].(J)["DefaultCalendarID"]
	}
	first, _ := alice.newCalendar("My calendar")
	if def() != first {
		t.Fatalf("first calendar is not the default: %v", def())
	}
	work, _ := alice.newCalendar("Work")
	home, _ := alice.newCalendar("Home")
	if def() != first {
		t.Fatalf("a new calendar took the default: %v", def())
	}
	alice.ok("PUT", "/calendar/v1/user-settings", J{"DefaultCalendarID": home})
	alice.ok("DELETE", "/calendar/v1/"+work, nil)
	if def() != home {
		t.Fatalf("deleting another calendar moved the default: %v", def())
	}
	alice.ok("DELETE", "/calendar/v1/"+home, nil)
	if def() != first {
		t.Fatalf("default after deleting it: %v", def())
	}
	alice.ok("DELETE", "/calendar/v1/"+first, nil)
	if def() != nil {
		t.Fatalf("default with no calendars: %v", def())
	}
}

// A calendar's model event loop answers Proton's "calendar does not exist"
// (HTTP 422, code 2501) once the calendar is deleted, so the app's last poll
// stops the loop quietly. A stranger gets the same answer.
func TestCalendarModelEventsAfterDelete(t *testing.T) {
	alice, bob := twoUsers(t)
	id, _ := alice.newCalendar("Gone soon")
	latest := alice.ok("GET", "/calendar/v1/"+id+"/modelevents/latest", nil)["CalendarModelEventID"].(string)
	bob.refused("GET", "/calendar/v1/"+id+"/modelevents/latest", nil, 422, 2501)
	alice.ok("DELETE", "/calendar/v1/"+id, nil)
	for _, path := range []string{"/modelevents/latest", "/modelevents/" + latest} {
		status, res := alice.call("GET", "/calendar/v1/"+id+path, nil)
		if status != 422 || res["Code"] != float64(2501) || res["Error"] != "Calendar does not exist" {
			t.Fatalf("%s after delete: %d %v", path, status, res)
		}
	}
}
