package server_test

import (
	"crypto/sha256"
	"encoding/base64"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/server"
)

// linkCalendar is a calendar set up the way the web client does, with the
// key and passphrase kept so that a test can encrypt events and links.
type linkCalendar struct {
	ID, MemberID, PassphraseID string
	Passphrase                 string // base64 of 32 random bytes, as the client makes it
	Key                        *crypto.KeyRing
}

func (c *client) newKeyedCalendar(name string) *linkCalendar {
	c.t.Helper()
	t := c.t.(*testing.T)
	addr := c.firstAddressID()
	cal := c.ok("POST", "/calendar/v1", J{"Name": name, "Description": "", "Color": "#8080FF", "Display": 1, "AddressID": addr})["Calendar"].(J)
	lc := &linkCalendar{ID: cal["ID"].(string), MemberID: cal["Members"].([]any)[0].(J)["ID"].(string)}
	lc.Passphrase = base64.StdEncoding.EncodeToString(randBytes(32))
	key, armored := lockedKey(t, "calendar@example.test", []byte(lc.Passphrase))
	lc.Key, _ = crypto.NewKeyRing(key)
	body := calendarSetupBody(t, addr)
	body["PrivateKey"] = armored
	c.ok("POST", "/calendar/v1/"+lc.ID+"/keys", body)
	keys := listOf(c.ok("GET", "/calendar/v1/"+lc.ID+"/keys/all", nil), "Keys")
	lc.PassphraseID = keys[0].(J)["PassphraseID"].(string)
	return lc
}

// encryptedEvent is an event whose shared part is encrypted to the
// calendar key, as the client writes one.
func (lc *linkCalendar) encryptedEvent(t *testing.T, s *eventSigner, signed, encrypted []string) J {
	t.Helper()
	sk, err := crypto.GenerateSessionKey()
	if err != nil {
		t.Fatal(err)
	}
	packet, err := lc.Key.EncryptSessionKey(sk)
	if err != nil {
		t.Fatal(err)
	}
	signedCard := vcalendar(signed...)
	secret := vcalendar(encrypted...)
	data, err := sk.Encrypt(crypto.NewPlainMessageFromString(secret))
	if err != nil {
		t.Fatal(err)
	}
	return J{
		"Permissions": 1, "IsPersonalSingleEdit": false, "Notifications": nil, "Color": nil,
		"SharedKeyPacket": base64.StdEncoding.EncodeToString(packet),
		"SharedEventContent": []J{
			{"Type": 2, "Data": signedCard, "Signature": s.sign(signedCard)},
			{"Type": 3, "Data": base64.StdEncoding.EncodeToString(data), "Signature": s.sign(secret)},
		},
	}
}

// linkPayload is getCreatePublicLinkPayload: the cache key and, for a full
// link, the passphrase key, with what the server keeps of them.
func (lc *linkCalendar) linkPayload(t *testing.T, full bool) (body J, cacheKey, passphraseKey string) {
	t.Helper()
	cacheKey = base64.RawURLEncoding.EncodeToString(randBytes(16))
	salt := base64.StdEncoding.EncodeToString(randBytes(8))
	sum := sha256.Sum256([]byte(salt + cacheKey))
	encCache, err := lc.Key.Encrypt(crypto.NewPlainMessageFromString(cacheKey), nil)
	if err != nil {
		t.Fatal(err)
	}
	armCache, _ := encCache.GetArmored()
	body = J{"AccessLevel": 0, "CacheKeySalt": salt, "CacheKeyHash": base64.StdEncoding.EncodeToString(sum[:]),
		"EncryptedPassphrase": nil, "EncryptedPurpose": nil, "EncryptedCacheKey": armCache, "PassphraseID": nil}
	if full {
		key := randBytes(32)
		raw, _ := base64.StdEncoding.DecodeString(lc.Passphrase)
		x := make([]byte, len(raw))
		for i := range raw {
			x[i] = raw[i] ^ key[i]
		}
		body["AccessLevel"] = 1
		body["EncryptedPassphrase"] = base64.StdEncoding.EncodeToString(x)
		body["PassphraseID"] = lc.PassphraseID
		passphraseKey = base64.URLEncoding.EncodeToString(key)
	}
	return body, cacheKey, passphraseKey
}

func feed(t *testing.T, base, urlID, cacheKey, passphraseKey string) (int, string) {
	t.Helper()
	q := url.Values{"CacheKey": {cacheKey}}
	if passphraseKey != "" {
		q.Set("PassphraseKey", passphraseKey)
	}
	res, err := http.Get(base + "/api/calendar/v1/url/" + urlID + "/calendar.ics?" + q.Encode())
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode == 200 && !strings.HasPrefix(res.Header.Get("Content-Type"), "text/calendar") {
		t.Fatalf("feed content type: %s", res.Header.Get("Content-Type"))
	}
	return res.StatusCode, string(b)
}

// Public links of a calendar (calendar_links.go): make, list, rename and
// delete them, and read their feeds, full and busy-only.
func TestCalendarPublicLinks(t *testing.T) {
	alice, bob := twoUsers(t)
	cal := alice.newKeyedCalendar("Team")
	s := newEventSigner(t)
	path := "/calendar/v1/" + cal.ID + "/urls"

	alice.created(cal.ID, cal.MemberID, cal.encryptedEvent(t, s,
		[]string{"UID:meet-1@example.test", "DTSTAMP:20261201T090000Z", "DTSTART;TZID=Europe/Paris:20261215T100000",
			"DTEND;TZID=Europe/Paris:20261215T110000", "ORGANIZER:mailto:alice@example.test"},
		[]string{"UID:meet-1@example.test", "DTSTAMP:20261201T090000Z", "SUMMARY:Budget review", "LOCATION:Room 4",
			"ATTENDEE;CN=Bob;X-PM-TOKEN=abc123:mailto:bob@example.test"}))

	if l := listOf(alice.ok("GET", path, nil), "CalendarUrls"); len(l) != 0 {
		t.Fatalf("links of a new calendar: %v", l)
	}
	bob.refused("GET", path, nil, 422, 2501)

	// A full link.
	body, cacheKey, passKey := cal.linkPayload(t, true)
	bob.refused("POST", path, body, 422, 2501)
	bad := J{}
	for k, v := range body {
		bad[k] = v
	}
	bad["PassphraseID"] = "nope"
	alice.refused("POST", path, bad, 422, 2501)
	full := alice.ok("POST", path, body)["CalendarUrl"].(J)
	fullID := full["CalendarUrlID"].(string)
	if full["AccessLevel"] != float64(1) || full["PassphraseID"] != cal.PassphraseID || full["EncryptedPassphrase"] != body["EncryptedPassphrase"] ||
		full["EncryptedCacheKey"] != body["EncryptedCacheKey"] || full["CalendarID"] != cal.ID {
		t.Fatalf("full link: %v", full)
	}
	status, ics := feed(t, alice.base, fullID, cacheKey, passKey)
	if status != 200 || !strings.Contains(ics, "SUMMARY:Budget review") || !strings.Contains(ics, "LOCATION:Room 4") ||
		!strings.Contains(ics, "DTSTART;TZID=Europe/Paris:20261215T100000") || !strings.Contains(ics, "BEGIN:VTIMEZONE\r\nTZID:Europe/Paris") ||
		!strings.Contains(ics, "ATTENDEE;CN=Bob:mailto:bob@example.test") || !strings.Contains(ics, "ORGANIZER:mailto:alice@example.test") ||
		strings.Contains(ics, "X-PM-") || !strings.Contains(ics, "X-WR-CALNAME:Team") ||
		strings.Count(ics, "UID:meet-1@example.test") != 1 {
		t.Fatalf("full feed (%d):\n%s", status, ics)
	}
	if st, _ := feed(t, alice.base, fullID, cacheKey, ""); st != 404 {
		t.Fatalf("full feed without its passphrase key: %d", st)
	}
	if st, _ := feed(t, alice.base, fullID, cacheKey, base64.URLEncoding.EncodeToString(randBytes(32))); st != 404 {
		t.Fatalf("full feed with a wrong passphrase key: %d", st)
	}
	if st, _ := feed(t, alice.base, fullID, "wrong", passKey); st != 404 {
		t.Fatalf("feed with a wrong cache key: %d", st)
	}
	if st, _ := feed(t, alice.base, "nope", cacheKey, passKey); st != 404 {
		t.Fatalf("feed of no link: %d", st)
	}

	// A busy-times link: times only.
	body, busyKey, _ := cal.linkPayload(t, false)
	busy := alice.ok("POST", path, body)["CalendarUrl"].(J)
	if busy["AccessLevel"] != float64(0) || busy["PassphraseID"] != nil || busy["EncryptedPassphrase"] != nil {
		t.Fatalf("busy link: %v", busy)
	}
	status, ics = feed(t, alice.base, busy["CalendarUrlID"].(string), busyKey, "")
	if status != 200 || !strings.Contains(ics, "SUMMARY:Busy") || strings.Contains(ics, "Budget") || strings.Contains(ics, "ORGANIZER") ||
		!strings.Contains(ics, "DTEND;TZID=Europe/Paris:20261215T110000") || strings.Contains(ics, "X-WR-CALNAME") {
		t.Fatalf("busy feed (%d):\n%s", status, ics)
	}

	// The owner's note, the calendar loop, the limit, deletion.
	latest := alice.ok("GET", "/calendar/v1/"+cal.ID+"/modelevents/latest", nil)["CalendarModelEventID"].(string)
	note, _ := cal.Key.Encrypt(crypto.NewPlainMessageFromString("For the team site"), nil)
	armNote, _ := note.GetArmored()
	alice.refused("PUT", path+"/"+fullID, J{"EncryptedPurpose": "not pgp"}, 422, 2001)
	if p := alice.ok("PUT", path+"/"+fullID, J{"EncryptedPurpose": armNote})["CalendarUrl"].(J)["EncryptedPurpose"]; p != armNote {
		t.Fatalf("purpose: %v", p)
	}
	ev := alice.ok("GET", "/calendar/v1/"+cal.ID+"/modelevents/"+latest, nil)
	if l := listOf(ev, "CalendarURL"); len(l) != 1 || l[0].(J)["Action"] != float64(2) || l[0].(J)["CalendarUrl"].(J)["CalendarUrlID"] != fullID {
		t.Fatalf("CalendarURL loop: %v", ev)
	}
	for i := 0; i < 3; i++ {
		b, _, _ := cal.linkPayload(t, false)
		alice.ok("POST", path, b)
	}
	b, _, _ := cal.linkPayload(t, false)
	alice.refused("POST", path, b, 422, 2011)
	if l := listOf(alice.ok("GET", path, nil), "CalendarUrls"); len(l) != 5 {
		t.Fatalf("links: %d", len(l))
	}
	bob.refused("DELETE", path+"/"+fullID, nil, 422, 2501)
	alice.ok("DELETE", path+"/"+fullID, nil)
	alice.refused("DELETE", path+"/"+fullID, nil, 422, 2501)
	if st, _ := feed(t, alice.base, fullID, cacheKey, passKey); st != 404 {
		t.Fatalf("feed of a deleted link: %d", st)
	}
	ev = alice.ok("GET", "/calendar/v1/"+cal.ID+"/modelevents/"+latest, nil)
	found := false
	for _, x := range listOf(ev, "CalendarURL") {
		if x.(J)["ID"] == fullID && x.(J)["Action"] == float64(0) {
			found = true
		}
	}
	if !found {
		t.Fatalf("deletion on the loop: %v", ev)
	}

	// Deleting the calendar takes its links.
	alice.ok("DELETE", "/calendar/v1/"+cal.ID, nil)
	if st, _ := feed(t, alice.base, busy["CalendarUrlID"].(string), busyKey, ""); st != 404 {
		t.Fatalf("feed of a deleted calendar: %d", st)
	}
}

// Calendar links follow the organization's public link policy and the
// owner's suspension, as Drive's links do.
func TestCalendarLinksPolicy(t *testing.T) {
	base, st, _ := newServerWith(t, server.Config{})
	alice := newPerson(t, st, base, "alice", "alice@acme.test")
	giveOrgKey(t, alice, "password alice", "Acme")
	cal := alice.newKeyedCalendar("Team")
	path := "/calendar/v1/" + cal.ID + "/urls"
	body, cacheKey, _ := cal.linkPayload(t, false)
	urlID := alice.ok("POST", path, body)["CalendarUrl"].(J)["CalendarUrlID"].(string)
	if st, _ := feed(t, alice.base, urlID, cacheKey, ""); st != 200 {
		t.Fatalf("feed: %d", st)
	}

	alice.ok("PUT", "/core/v4/organizations/sharing-policy", J{"PublicLinks": 0})
	b, _, _ := cal.linkPayload(t, false)
	alice.refused("POST", path, b, 422, 2011)
	if st, _ := feed(t, alice.base, urlID, cacheKey, ""); st != 404 {
		t.Fatalf("feed with links turned off: %d", st)
	}
	alice.ok("PUT", "/core/v4/organizations/sharing-policy", J{"PublicLinks": 1})
	if st, _ := feed(t, alice.base, urlID, cacheKey, ""); st != 200 {
		t.Fatalf("feed with links back on: %d", st)
	}

	if _, err := st.DB.Exec(`UPDATE users SET suspended=1 WHERE name='alice'`); err != nil {
		t.Fatal(err)
	}
	if st, _ := feed(t, alice.base, urlID, cacheKey, ""); st != 404 {
		t.Fatalf("feed of a suspended owner: %d", st)
	}
}
