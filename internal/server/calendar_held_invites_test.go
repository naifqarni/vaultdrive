package server_test

import (
	"strings"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// heldUsers signs in alice (Acme's administrator, with a calendar), bob
// and carol (in Acme) and mallory (another organization), none of whom
// has opened Calendar.
func heldUsers(t *testing.T, cfg server.Config) (st *store.Store, users map[string]*client, cal, member string) {
	base, st, _ := newServerWith(t, cfg)
	users = map[string]*client{}
	domains := map[string]string{"alice": "acme.test", "bob": "acme.test", "carol": "acme.test", "mallory": "rival.test"}
	for _, name := range []string{"alice", "bob", "carol", "mallory"} {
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
	if _, err := st.SystemQ("test").Exec(`UPDATE users SET tenant_id=(SELECT tenant_id FROM users WHERE name='alice') WHERE name IN ('bob','carol')`); err != nil {
		t.Fatal(err)
	}
	cal, member = users["alice"].newCalendar("alice's calendar")
	return st, users, cal, member
}

func heldCount(t *testing.T, st *store.Store, where string, args ...any) int {
	t.Helper()
	var n int
	if err := st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM calendar_held_invites WHERE `+where, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// An invitation to a colleague who never opened Calendar is not lost: it
// waits for them and is in their calendar the first time they set it up,
// as the organizer's event is then. Removing them or deleting the event
// withdraws it; someone the organizer may not reach gets nothing held.
func TestCalendarInviteHeldUntilFirstCalendar(t *testing.T) {
	st, u, cal, member := heldUsers(t, server.Config{})
	alice, bob, carol, mallory := u["alice"], u["bob"], u["carol"], u["mallory"]
	s := newEventSigner(t)
	uid := "held-1@proton.me"
	props := []string{"UID:" + uid, "DTSTAMP:20261201T100000Z", "DTSTART:20270104T090000Z", "DTEND:20270104T100000Z",
		"ORGANIZER:mailto:alice@acme.test", "SEQUENCE:0"}
	everyone := []string{"bob@acme.test", "mallory@rival.test"}
	ev := invite(s, props, everyone, nil, "bob@acme.test", "mallory@rival.test")
	packet := ev["AddedProtonAttendees"].([]J)[0]["AddressKeyPacket"].(string)
	org := alice.created(cal, member, ev)
	orgID, sharedID := org["ID"].(string), org["SharedEventID"].(string)

	// Held for bob, not for mallory (another organization); the organizer
	// sees bob as not answered yet.
	if n := heldCount(t, st, "shared_event_id=?", sharedID); n != 1 {
		t.Fatalf("held invitations: %d", n)
	}
	if n := heldCount(t, st, "invitee_user_id=(SELECT id FROM users WHERE name='bob')"); n != 1 {
		t.Fatalf("held for bob: %d", n)
	}
	if a := attendee(org, attToken(uid, "bob@acme.test")); a == nil || a["Status"] != float64(0) {
		t.Fatalf("bob in the organizer's attendees: %v", a)
	}
	// The row holds no event content, only the key packet for bob's address.
	var addr, held string
	if err := st.SystemQ("test").QueryRow(`SELECT invitee_address_id, address_key_packet FROM calendar_held_invites WHERE shared_event_id=?`,
		sharedID).Scan(&addr, &held); err != nil || addr != bob.firstAddressID() || held != packet {
		t.Fatalf("held row: %s %s %v", addr, held, err)
	}

	// The organizer moves the meeting before bob opens Calendar.
	moved := []string{"UID:" + uid, "DTSTAMP:20261202T100000Z", "DTSTART:20270105T140000Z", "DTEND:20270105T150000Z",
		"ORGANIZER:mailto:alice@acme.test", "SEQUENCE:1"}
	r := alice.sync(cal, member, J{"ID": orgID, "Event": invite(s, moved, everyone, nil)})[0]
	if r["Code"] != float64(1000) {
		t.Fatalf("update: %v", r)
	}

	// Bob opens Calendar for the first time: the invitation is there, as
	// the organizer's event now is.
	bobCal, _ := bob.newCalendar("My calendar")
	got := bob.calEvents(bobCal)
	if len(got) != 1 {
		t.Fatalf("bob's calendar: %v", got)
	}
	cp := got[0]
	if cp["SharedEventID"] != sharedID || cp["IsProtonProtonInvite"] != float64(1) || cp["IsOrganizer"] != float64(0) ||
		cp["AddressKeyPacket"] != packet || cp["AddressID"] != bob.firstAddressID() || cp["StartTime"] != r["Event"].(J)["StartTime"] {
		t.Fatalf("bob's invitation: %v", cp)
	}
	if n := heldCount(t, st, "1=1"); n != 0 {
		t.Fatalf("held invitations left: %d", n)
	}
	// Bob answers; alice sees it.
	bobTok := attToken(uid, "bob@acme.test")
	bob.ok("PUT", "/calendar/v1/"+bobCal+"/events/"+cp["ID"].(string)+"/attendees/"+attendee(cp, bobTok)["ID"].(string),
		J{"Status": 3, "UpdateTime": 1800000000})
	if a := attendee(alice.ok("GET", "/calendar/v1/"+cal+"/events/"+orgID, nil)["Event"].(J), bobTok); a["Status"] != float64(3) {
		t.Fatalf("alice does not see bob's answer: %v", a)
	}
	// Mallory, in another organization, got nothing.
	mallCal, _ := mallory.newCalendar("Mine")
	if n := len(mallory.calEvents(mallCal)); n != 0 {
		t.Fatalf("mallory has %d events", n)
	}

	// Removed before carol opens Calendar: nothing waits for her. Deleted
	// before: the same.
	two := alice.created(cal, member, invite(s, []string{"UID:held-2@proton.me", "DTSTAMP:20261201T100000Z",
		"DTSTART:20270201T090000Z", "DTEND:20270201T100000Z"}, []string{"carol@acme.test"}, nil, "carol@acme.test"))
	three := alice.created(cal, member, invite(s, []string{"UID:held-3@proton.me", "DTSTAMP:20261201T100000Z",
		"DTSTART:20270202T090000Z", "DTEND:20270202T100000Z"}, []string{"carol@acme.test"}, nil, "carol@acme.test"))
	if n := heldCount(t, st, "invitee_user_id=(SELECT id FROM users WHERE name='carol')"); n != 2 {
		t.Fatalf("held for carol: %d", n)
	}
	upd := invite(s, []string{"UID:held-2@proton.me", "DTSTAMP:20261202T100000Z", "DTSTART:20270201T090000Z", "DTEND:20270201T100000Z"},
		nil, nil)
	upd["RemovedAttendeeAddresses"] = []string{"carol@acme.test"}
	alice.sync(cal, member, J{"ID": two["ID"], "Event": upd})
	alice.sync(cal, member, J{"ID": three["ID"]})
	if n := heldCount(t, st, "1=1"); n != 0 {
		t.Fatalf("held invitations after removal and deletion: %d", n)
	}
	carolCal, _ := carol.newCalendar("My calendar")
	if n := len(carol.calEvents(carolCal)); n != 0 {
		t.Fatalf("carol has %d events", n)
	}
}

// A held invitation is checked again when it is delivered: one that
// expired, or whose organizer the attendee may no longer reach, is dropped.
// An oversized key packet and too many invitations waiting are refused.
func TestCalendarHeldInviteLimits(t *testing.T) {
	st, u, cal, member := heldUsers(t, server.Config{})
	alice, bob, carol := u["alice"], u["bob"], u["carol"]
	s := newEventSigner(t)
	ev := func(n string) J {
		return invite(s, []string{"UID:lim-" + n + "@proton.me", "DTSTAMP:20261201T100000Z", "DTSTART:20270104T090000Z",
			"DTEND:20270104T100000Z"}, []string{"bob@acme.test", "carol@acme.test"}, nil, "bob@acme.test", "carol@acme.test")
	}

	big := ev("big")
	big["AddedProtonAttendees"].([]J)[0]["AddressKeyPacket"] = randB64(4000)
	if r := alice.sync(cal, member, J{"Overwrite": 0, "Event": big})[0]; r["Code"] != float64(2001) {
		t.Fatalf("oversized key packet: %v", r)
	}
	if n := heldCount(t, st, "1=1"); n != 0 {
		t.Fatalf("held after a refused operation: %d", n)
	}

	// Bob has as many invitations waiting as an account may.
	if _, err := st.SystemQ("test").Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<500)
		INSERT INTO calendar_held_invites(id,shared_event_id,invitee_user_id,invitee_address_id,sender_user_id,address_key_packet,created,expires)
		SELECT 'fill-'||i, 'gone-'||i, u.id, a.id, u.id, 'AAAA', 1, 9999999999 FROM n, users u JOIN addresses a ON a.user_id=u.id
		WHERE u.name='bob'`); err != nil {
		t.Fatal(err)
	}
	// The organizer's event still saves (an error would let one sender
	// block everyone's invitations to bob, and tell that he has no
	// calendar); nothing more is held for bob, carol's is.
	if r := alice.sync(cal, member, J{"Overwrite": 0, "Event": ev("full")})[0]; r["Code"] != float64(1000) {
		t.Fatalf("over the limit: %v", r)
	}
	if n := heldCount(t, st, "id COLLATE \"C\" NOT ILIKE 'fill-%' AND invitee_user_id=(SELECT id FROM users WHERE name='bob')"); n != 0 {
		t.Fatalf("held for bob over the limit: %d", n)
	}
	if _, err := st.SystemQ("test").Exec(`DELETE FROM calendar_held_invites WHERE id COLLATE "C" ILIKE 'fill-%' OR
		invitee_user_id=(SELECT id FROM users WHERE name='carol')`); err != nil {
		t.Fatal(err)
	}

	// One sender may hold only heldInvitesPerPair for one attendee.
	if _, err := st.SystemQ("test").Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<50)
		INSERT INTO calendar_held_invites(id,shared_event_id,invitee_user_id,invitee_address_id,sender_user_id,address_key_packet,created,expires)
		SELECT 'pair-'||i, 'gone-'||i, u.id, a.id, (SELECT id FROM users WHERE name='alice'), 'AAAA', 1, 9999999999
		FROM n, users u JOIN addresses a ON a.user_id=u.id WHERE u.name='bob'`); err != nil {
		t.Fatal(err)
	}
	if r := alice.sync(cal, member, J{"Overwrite": 0, "Event": ev("pair")})[0]; r["Code"] != float64(1000) {
		t.Fatalf("over the pair limit: %v", r)
	}
	if n := heldCount(t, st, "id COLLATE \"C\" NOT ILIKE 'pair-%' AND invitee_user_id=(SELECT id FROM users WHERE name='bob')"); n != 0 {
		t.Fatalf("held for bob over the pair limit: %d", n)
	}
	if _, err := st.SystemQ("test").Exec(`DELETE FROM calendar_held_invites`); err != nil {
		t.Fatal(err)
	}

	// Held for both; bob's expires, carol leaves for another organization.
	alice.created(cal, member, ev("ok"))
	if n := heldCount(t, st, "1=1"); n != 2 {
		t.Fatalf("held: %d", n)
	}
	if _, err := st.SystemQ("test").Exec(`UPDATE calendar_held_invites SET expires=1
		WHERE invitee_user_id=(SELECT id FROM users WHERE name='bob')`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SystemQ("test").Exec(`UPDATE users SET tenant_id=(SELECT tenant_id FROM users WHERE name='mallory') WHERE name='carol'`); err != nil {
		t.Fatal(err)
	}
	for _, c := range []*client{bob, carol} {
		id, _ := c.newCalendar("My calendar")
		if n := len(c.calEvents(id)); n != 0 {
			t.Fatalf("delivered an invitation it should have dropped: %d", n)
		}
	}
	if n := heldCount(t, st, "1=1"); n != 0 {
		t.Fatalf("held left: %d", n)
	}
}

// An attendee whose address receives mail is told that an invitation
// waits for them in Calendar; one on the server's own domain is not.
func TestCalendarHeldInviteEmail(t *testing.T) {
	mails := make(fakeMailer, 4)
	base, st, _ := newServerWith(t, server.Config{Mailer: mails, BrandName: "Vault", Domain: "example.test",
		PublicURL: "https://drive.vault.test"})
	alice := newPerson(t, st, base, "alice", "alice@example.test")
	newPerson(t, st, base, "bob", "bob@example.test")
	newPerson(t, st, base, "carol", "carol@mail.test")
	cal, member := alice.newCalendar("Team plans")
	s := newEventSigner(t)
	alice.created(cal, member, invite(s, []string{"UID:mail-1@proton.me", "DTSTAMP:20261201T100000Z", "DTSTART:20270104T090000Z",
		"DTEND:20270104T100000Z"}, []string{"bob@example.test", "carol@mail.test"}, nil, "bob@example.test", "carol@mail.test"))
	if n := heldCount(t, st, "1=1"); n != 2 {
		t.Fatalf("held: %d", n)
	}
	m := mails.next(t)
	if m.to != "carol@mail.test" || m.subject != "alice@example.test invited you to an event" ||
		!strings.Contains(m.body, "https://calendar.vault.test") || !strings.Contains(m.body, "signed in as carol@mail.test") {
		t.Fatalf("email: %+v", m)
	}
	mails.none(t)

	// Removing and adding carol again, or a second event, sends no stream
	// of mail: one a day at most, to the address as stored.
	props := []string{"UID:mail-2@proton.me", "DTSTAMP:20261201T100000Z", "DTSTART:20270105T090000Z", "DTEND:20270105T100000Z"}
	two := alice.created(cal, member, invite(s, props, []string{"carol@mail.test"}, nil, "CAROL@mail.test"))
	for range 3 {
		off := invite(s, props, nil, nil)
		off["RemovedAttendeeAddresses"] = []string{"carol@mail.test"}
		alice.sync(cal, member, J{"ID": two["ID"], "Event": off})
		alice.sync(cal, member, J{"ID": two["ID"], "Event": invite(s, props, []string{"carol@mail.test"}, nil, "carol@mail.test")})
	}
	if n := heldCount(t, st, "1=1"); n != 3 {
		t.Fatalf("held: %d", n)
	}
	mails.none(t)
}

// An attendee the organizer dropped from the event's attendee list is not
// delivered the invitation held for them, even when the organizer's app
// did not name them as removed.
func TestCalendarHeldInviteAttendeeDropped(t *testing.T) {
	st, u, cal, member := heldUsers(t, server.Config{})
	alice, bob := u["alice"], u["bob"]
	s := newEventSigner(t)
	props := []string{"UID:drop-1@proton.me", "DTSTAMP:20261201T100000Z", "DTSTART:20270104T090000Z", "DTEND:20270104T100000Z"}
	org := alice.created(cal, member, invite(s, props, []string{"bob@acme.test"}, nil, "bob@acme.test"))
	if n := heldCount(t, st, "1=1"); n != 1 {
		t.Fatalf("held: %d", n)
	}
	// The attendee list loses bob, with no RemovedAttendeeAddresses.
	if r := alice.sync(cal, member, J{"ID": org["ID"], "Event": invite(s, props, []string{"carol@acme.test"}, nil)})[0]; r["Code"] != float64(1000) {
		t.Fatalf("update: %v", r)
	}
	bobCal, _ := bob.newCalendar("My calendar")
	if n := len(bob.calEvents(bobCal)); n != 0 {
		t.Fatalf("bob got an invitation he was dropped from: %d", n)
	}
	if n := heldCount(t, st, "1=1"); n != 0 {
		t.Fatalf("held left: %d", n)
	}
}
