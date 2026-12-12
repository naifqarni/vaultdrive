package server_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/server"
)

func recoveryEmailStatus(t *testing.T, c *client) float64 {
	t.Helper()
	st := c.ok("GET", "/core/v4/settings", nil)["UserSettings"].(map[string]any)
	return st["Email"].(map[string]any)["Status"].(float64)
}

var verifyLink = regexp.MustCompile(`https?://\S+/verify-email#(\S+)`)

// "Verify with email" after saving a recovery email mails a link, and the
// Account app's /verify-email page marks the address verified with it.
func TestVerifyRecoveryEmail(t *testing.T) {
	mails := make(fakeMailer, 4)
	c, _ := newAliceWith(t, server.Config{Mailer: mails, Domain: "drive.test", BrandName: "Vault"})
	anon := &client{t: t, base: c.base}

	// Nothing to verify yet.
	c.refused("POST", "/core/v4/verify/send", J{"Type": "recovery_email"}, 422, 2001)

	c.ok("PUT", "/core/v4/settings/email", merge(J{"Email": "Alice@Recovery.test"}, c.proof("correct horse")))
	if s := recoveryEmailStatus(t, c); s != 0 {
		t.Fatalf("status before verifying: %v", s)
	}
	// Other kinds of verification are not offered.
	c.refused("POST", "/core/v4/verify/send", J{"Type": "external_email", "Destination": "x@y.test"}, 422, 2011)

	c.ok("POST", "/core/v4/verify/send", J{"Type": "recovery_email"})
	m := mails.next(t)
	match := verifyLink.FindStringSubmatch(m.body)
	if m.to != "alice@recovery.test" || m.subject != "Verify your Vault recovery email address" || match == nil {
		t.Fatalf("mail: %+v", m)
	}
	token := match[1]

	// A changed token is refused, and so is no token.
	anon.refused("POST", "/core/v4/verify/validate", J{"JWT": token + "x"}, 422, 2001)
	anon.refused("POST", "/core/v4/verify/validate", J{"JWT": ""}, 422, 2001)
	if s := recoveryEmailStatus(t, c); s != 0 {
		t.Fatalf("status after bad links: %v", s)
	}

	anon.ok("POST", "/core/v4/verify/validate", J{"JWT": token})
	if s := recoveryEmailStatus(t, c); s != 1 {
		t.Fatalf("status after verifying: %v", s)
	}
	// Opening the link again does no harm; asking again is refused.
	anon.ok("POST", "/core/v4/verify/validate", J{"JWT": token})
	c.refused("POST", "/core/v4/verify/send", J{"Type": "recovery_email"}, 422, 2011)

	// A new address is unverified, and the old link does not verify it.
	c.ok("PUT", "/core/v4/settings/email", merge(J{"Email": "alice@other.test"}, c.proof("correct horse")))
	if s := recoveryEmailStatus(t, c); s != 0 {
		t.Fatalf("status after changing the address: %v", s)
	}
	anon.refused("POST", "/core/v4/verify/validate", J{"JWT": token}, 422, 2001)

	// Links are limited per account: three, counting the first one.
	c.ok("POST", "/core/v4/verify/send", J{"Type": "recovery_email"})
	c.ok("POST", "/core/v4/verify/send", J{"Type": "recovery_email"})
	for range 2 {
		if !strings.Contains(mails.next(t).body, "/verify-email#") {
			t.Fatal("no link")
		}
	}
	c.refused("POST", "/core/v4/verify/send", J{"Type": "recovery_email"}, 422, 2028)
	mails.none(t)

	// An address on the server's own domain gets no mail.
	c.ok("PUT", "/core/v4/settings/email", merge(J{"Email": "alice2@drive.test"}, c.proof("correct horse")))
	c.refused("POST", "/core/v4/verify/send", J{"Type": "recovery_email"}, 422, 2001)
}

// Without mail set up the modal gets a plain error instead of a promise.
func TestVerifyRecoveryEmailWithoutMail(t *testing.T) {
	c, _ := newAlice(t)
	c.ok("PUT", "/core/v4/settings/email", merge(J{"Email": "alice@recovery.test"}, c.proof("correct horse")))
	c.refused("POST", "/core/v4/verify/send", J{"Type": "recovery_email"}, 422, 2011)
}
