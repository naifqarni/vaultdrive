package server_test

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/ProtonMail/gopenpgp/v2/crypto"
)

// holidayEntry finds a country and language in the holidays directory.
func holidayEntry(t *testing.T, c *client, code, lang string) J {
	t.Helper()
	for _, e := range listOf(c.ok("GET", "/calendar/v1/directory?Type=2", nil), "Calendars") {
		if e := e.(J); e["CountryCode"] == code && e["LanguageCode"] == lang {
			return e
		}
	}
	t.Fatalf("no holidays calendar for %s:%s", code, lang)
	return nil
}

// joinHolidays is getJoinHolidaysCalendarData: the offered session key
// encrypted to the caller's key, and their signature of the passphrase.
func joinHolidays(t *testing.T, c *client, e J, kr *crypto.KeyRing) (int, J) {
	t.Helper()
	sk := e["SessionKey"].(J)
	raw, _ := base64.StdEncoding.DecodeString(sk["Key"].(string))
	packet, err := kr.EncryptSessionKey(crypto.NewSessionKeyFromToken(raw, sk["Algorithm"].(string)))
	if err != nil {
		t.Fatal(err)
	}
	sig, err := kr.SignDetached(crypto.NewPlainMessageFromString(e["Passphrase"].(string)))
	if err != nil {
		t.Fatal(err)
	}
	armSig, _ := sig.GetArmored()
	return c.call("POST", "/calendar/v1/"+e["CalendarID"].(string)+"/invitations/"+c.firstAddressID()+"/join", J{
		"PassphraseKeyPacket": base64.StdEncoding.EncodeToString(packet), "Signature": armSig, "Color": "#DA6B9A",
		"DefaultFullDayNotifications": []J{{"Type": 1, "Trigger": "-PT15H"}}, "Priority": 3,
	})
}

// Holidays calendars (calendar_holidays.go): the directory, joining a
// country's calendar, its events, and removing it.
func TestCalendarHolidays(t *testing.T) {
	alice, bob := twoUsers(t)

	// Other directory types are empty.
	if cals := listOf(alice.ok("GET", "/calendar/v1/directory?Type=1", nil), "Calendars"); len(cals) != 0 {
		t.Fatalf("directory type 1: %v", cals)
	}
	// The offer stays the same between loads, and is the caller's own.
	e := holidayEntry(t, alice, "SA", "en")
	if again := holidayEntry(t, alice, "SA", "en"); again["CalendarID"] != e["CalendarID"] || again["Passphrase"] != e["Passphrase"] {
		t.Fatalf("offer changed: %v / %v", e, again)
	}
	if other := holidayEntry(t, bob, "SA", "en"); other["CalendarID"] == e["CalendarID"] {
		t.Fatal("two users were offered the same calendar")
	}
	if e["Timezones"].([]any)[0] != "Asia/Riyadh" || e["SessionKey"].(J)["Algorithm"] != "aes256" {
		t.Fatalf("entry: %v", e)
	}

	addrKey, err := crypto.GenerateKey("alice", "alice@example.test", "x25519", 0)
	if err != nil {
		t.Fatal(err)
	}
	kr, _ := crypto.NewKeyRing(addrKey)

	// Bob can't join Alice's offer.
	if code, _ := joinHolidays(t, bob, e, kr); code != 422 {
		t.Fatalf("join of another's offer: %d", code)
	}
	code, r := joinHolidays(t, alice, e, kr)
	if code != 200 {
		t.Fatalf("join: %d %v", code, r)
	}
	calID := e["CalendarID"].(string)
	if cal := r["Calendar"].(J); cal["ID"] != calID || cal["Type"] != float64(2) {
		t.Fatalf("joined: %v", r)
	}
	// Holidays keep the reminders the client sent, and no part-day ones
	// (not the defaults of other calendars).
	if set := r["CalendarSettings"].(J); set["MakesUserBusy"] != float64(0) || len(set["DefaultFullDayNotifications"].([]any)) != 1 ||
		len(set["DefaultPartDayNotifications"].([]any)) != 0 {
		t.Fatalf("settings: %v", set)
	}
	if code, _ := joinHolidays(t, alice, e, kr); code != 422 {
		t.Fatalf("second join: %d", code)
	}
	// The directory now lists the calendar Alice has.
	if got := holidayEntry(t, alice, "SA", "en"); got["CalendarID"] != calID {
		t.Fatalf("directory after join: %v", got)
	}

	// Alice's copy of the passphrase opens with her key and unlocks the
	// calendar key.
	pass := listOf(alice.ok("GET", "/calendar/v1/"+calID+"/passphrases", nil), "Passphrases")[0].(J)
	mp := pass["MemberPassphrases"].([]any)[0].(J)
	msg, err := crypto.NewPGPMessageFromArmored(mp["Passphrase"].(string))
	if err != nil {
		t.Fatal(err)
	}
	plain, err := kr.Decrypt(msg, nil, 0)
	if err != nil || plain.GetString() != e["Passphrase"].(string) {
		t.Fatalf("member passphrase: %v %q", err, plain.GetString())
	}
	keys := listOf(alice.ok("GET", "/calendar/v1/"+calID+"/keys/all", nil), "Keys")
	locked, err := crypto.NewKeyFromArmored(keys[0].(J)["PrivateKey"].(string))
	if err != nil {
		t.Fatal(err)
	}
	calKey, err := locked.Unlock([]byte(e["Passphrase"].(string)))
	if err != nil {
		t.Fatalf("calendar key: %v", err)
	}
	lc := &linkCalendar{ID: calID}
	lc.Key, _ = crypto.NewKeyRing(calKey)

	// The server fills it with the country's holidays.
	alice.waitSubscription(calID, func(s J) bool { return s["Status"] == float64(0) })
	events := lc.feedEvents(t, alice)
	var founding, eid int
	for uid, text := range events {
		if !strings.HasSuffix(uid, "@holidays") {
			t.Fatalf("uid: %s", uid)
		}
		if strings.Contains(text, "SUMMARY:Founding Day") {
			founding++
			if !strings.Contains(text, "0222") {
				t.Fatalf("founding day: %s", text)
			}
		}
		if strings.Contains(text, "SUMMARY:Eid al-Fitr") {
			eid++
		}
	}
	if founding < 3 || eid < 3 {
		t.Fatalf("holidays: %d founding days, %d eids in %d events", founding, eid, len(events))
	}

	// Removing: not by Bob, not for another calendar, then by Alice.
	if code, _ := bob.call("DELETE", "/calendar/v1/"+calID+"/managed", nil); code == 200 {
		t.Fatal("bob removed alice's holidays calendar")
	}
	own := alice.newKeyedCalendar("Mine")
	if code, _ := alice.call("DELETE", "/calendar/v1/"+own.ID+"/managed", nil); code != 422 {
		t.Fatalf("managed delete of a personal calendar: %d", code)
	}
	alice.ok("DELETE", "/calendar/v1/"+calID+"/managed", nil)
	for _, c := range listOf(alice.ok("GET", "/calendar/v1", nil), "Calendars") {
		if c.(J)["ID"] == calID {
			t.Fatal("holidays calendar still listed")
		}
	}
	// It is offered again.
	if got := holidayEntry(t, alice, "SA", "en"); got["CalendarID"] == calID {
		t.Fatalf("directory after removal: %v", got)
	}
}
