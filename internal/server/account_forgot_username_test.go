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
