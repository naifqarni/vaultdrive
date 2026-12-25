package server_test

import (
	"strings"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/server"
)

// The sign-in page's "Forgot username?" mails the usernames that use a
// recovery email address, and answers the same way when none does.
func TestForgotUsername(t *testing.T) {
	mails := make(fakeMailer, 4)
	c, _ := newAliceWith(t, server.Config{Mailer: mails, Domain: "drive.test", BrandName: "Vault"})
	c.ok("PUT", "/core/v4/settings/email", merge(J{"Email": "Alice@Recovery.test"}, c.proof("correct horse")))
	anon := &client{t: t, base: c.base}

	anon.ok("POST", "/core/v4/reset/username", J{"Email": "alice@recovery.test"})
	m := mails.next(t)
	if m.to != "alice@recovery.test" || m.subject != "Your Vault username" || !strings.Contains(m.body, "    alice\n") {
		t.Fatalf("mail: %+v", m)
	}

	// An address no account uses gets the same answer and no mail.
	anon.ok("POST", "/core/v4/reset/username", J{"Email": "nobody@recovery.test"})
	// A LIKE wildcard matches nothing.
	anon.ok("POST", "/core/v4/reset/username", J{"Email": "%@recovery.test"})
	mails.none(t)

	// The Phone tab and an empty form get a plain error.
	anon.refused("POST", "/core/v4/reset/username", J{"Phone": "+15550100"}, 422, 2011)
	anon.refused("POST", "/core/v4/reset/username", J{}, 422, 2001)

	// Asking again and again for one address is limited.
	anon.ok("POST", "/core/v4/reset/username", J{"Email": "alice@recovery.test"})
	anon.ok("POST", "/core/v4/reset/username", J{"Email": "alice@recovery.test"})
	mails.next(t)
	mails.next(t)
	anon.refused("POST", "/core/v4/reset/username", J{"Email": "alice@recovery.test"}, 422, 2028)
	mails.none(t)
}

// Without mail set up the page says so instead of promising an email.
func TestForgotUsernameWithoutMail(t *testing.T) {
	c, _ := newAlice(t)
	anon := &client{t: t, base: c.base}
	anon.refused("POST", "/core/v4/reset/username", J{"Email": "alice@example.test"}, 422, 2011)
}

// F6 (security review 2026-12-25): without a public URL, the link in the
// mail is not taken from a Host header the client chose. An anonymous
// client asking with Host: evil.example for someone's address must not get
// a genuine mail pointing there.
func TestForgotUsernameIgnoresForeignHost(t *testing.T) {
	mails := make(fakeMailer, 4)
	c, _ := newAliceWith(t, server.Config{Mailer: mails, Domain: "drive.test"})
	c.ok("PUT", "/core/v4/settings/email", merge(J{"Email": "alice@recovery.test"}, c.proof("correct horse")))
	for host, want := range map[string]string{
		"evil.example":            "http://drive.test",
		"drive.test.evil.example": "http://drive.test",
		"account.drive.test":      "http://account.drive.test",
	} {
		anon := &client{t: t, base: c.base, host: host}
		anon.ok("POST", "/core/v4/reset/username", J{"Email": "alice@recovery.test"})
		m := mails.next(t)
		if !strings.Contains(m.body, "at "+want) || strings.Contains(m.body, "evil") {
			t.Fatalf("Host %s: mail %q, want a link to %s", host, m.body, want)
		}
	}
}

// With no public URL and no domain either, a foreign Host falls back to the
// address the connection came to.
func TestForgotUsernameForeignHostWithoutDomain(t *testing.T) {
	mails := make(fakeMailer, 4)
	c, _ := newAliceWith(t, server.Config{Mailer: mails})
	c.ok("PUT", "/core/v4/settings/email", merge(J{"Email": "alice@recovery.test"}, c.proof("correct horse")))
	anon := &client{t: t, base: c.base, host: "evil.example"}
	anon.ok("POST", "/core/v4/reset/username", J{"Email": "alice@recovery.test"})
	if m := mails.next(t); strings.Contains(m.body, "evil") || !strings.Contains(m.body, "at "+c.base) {
		t.Fatalf("mail %q, want a link to %s", m.body, c.base)
	}
}

// An allowed host name keeps its port in mailed links only when the server
// is reached at that port: otherwise the client picks it
// (account.drive.test:1 would send the reader to a port of the attacker's
// choosing on a shared host).
func TestForgotUsernameDropsForeignPort(t *testing.T) {
	for host, want := range map[string]string{
		"account.drive.test:1":     "http://account.drive.test",
		"account.drive.test:LPORT": "http://account.drive.test:LPORT",
		// The reader's own computer (a test rig or a developer's machine
		// behind a local proxy): the port stays.
		"account.localhost:4173": "http://account.localhost:4173",
		"localhost:6666":         "http://localhost:6666",
		"127.0.0.1:4173":         "http://127.0.0.1:4173",
		"127.8.9.10:4173":        "http://127.8.9.10:4173",
		"[::1]:4173":             "http://[::1]:4173",
		// Only a plain port number is kept.
		"localhost:0":     "http://localhost",
		"localhost:04173": "http://localhost",
		"localhost:70000": "http://localhost",
	} {
		if got := forgotUsernameLink(t, server.Config{Domain: "drive.test"}, host); got != want {
			t.Errorf("Host %s: link %s, want %s", host, got, want)
		}
	}
}

// forgotUsernameLink is the link in the forgot-username mail sent for a
// request with the given Host ("LPORT" is the listener's port), on a server
// of its own (resets are rate limited).
func forgotUsernameLink(t *testing.T, cfg server.Config, host string) string {
	t.Helper()
	mails := make(fakeMailer, 1)
	cfg.Mailer = mails
	c, _ := newAliceWith(t, cfg)
	c.ok("PUT", "/core/v4/settings/email", merge(J{"Email": "alice@recovery.test"}, c.proof("correct horse")))
	_, listenerPort, _ := strings.Cut(strings.TrimPrefix(c.base, "http://"), ":")
	anon := &client{t: t, base: c.base, host: strings.ReplaceAll(host, "LPORT", listenerPort)}
	anon.ok("POST", "/core/v4/reset/username", J{"Email": "alice@recovery.test"})
	body := mails.next(t).body
	_, link, ok := strings.Cut(body, " at http")
	if !ok {
		t.Fatalf("Host %s: mail %q has no link", host, body)
	}
	link, _, _ = strings.Cut(link, ".\n")
	return strings.ReplaceAll("http"+link, listenerPort, "LPORT")
}

// A configured public URL names every link, whatever loopback host and port
// the request came in on.
func TestForgotUsernamePublicURLBeatsLoopbackPort(t *testing.T) {
	for _, host := range []string{"localhost:6666", "127.0.0.1:4173", "account.drive.test:1"} {
		if got := forgotUsernameLink(t, server.Config{Domain: "drive.test", PublicURL: "https://drive.example.com"}, host); got != "https://drive.example.com" {
			t.Errorf("Host %s: link %s, want the public URL", host, got)
		}
	}
}
