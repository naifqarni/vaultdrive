package server_test

import (
	"strings"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/server"
)

// Reminders go out at most once an hour per kind, and never to an address
// on the server's own domain.
func TestOrganizationReminders(t *testing.T) {
	mails := make(fakeMailer, 8)
	alice := newOrgAdmin(t, server.Config{Mailer: mails, PublicURL: "https://drive.example.test", Domain: "example.test"})
	alice.ok("PUT", "/core/v4/organizations/name", J{"Name": "Acme"})

	// Alice's own address is on the server's domain, which receives no mail.
	if res := alice.ok("POST", "/core/v4/organizations/2fa/remind", nil); res["Sent"] != float64(0) {
		t.Fatalf("reminded an address on the server's own domain: %v", res)
	}
	// Once an hour.
	alice.refused("POST", "/core/v4/organizations/2fa/remind", nil, 422, 2028)
	// The other kind has its own hour.
	if res := alice.ok("POST", "/core/v4/organizations/members/without-recovery/remind", nil); res["Sent"] != float64(0) {
		t.Fatalf("recovery reminder: %v", res)
	}
	select {
	case m := <-mails:
		t.Fatalf("unexpected email to %s: %s", m.to, m.subject)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestOrganizationRemindersReachMembers(t *testing.T) {
	mails := make(fakeMailer, 8)
	now := time.Now()
	alice, st := newAliceWith(t, server.Config{Mailer: mails, PublicURL: "https://drive.example.com", Domain: "example.com",
		Now: func() time.Time { return now },
		// The clock moves past organizations' default idle timeout
		// (org_sessions.go), which this test is not about.
		OrgSessionMaxAge: -1, OrgSessionIdleTimeout: -1, OrgAdminMaxAge: -1, OrgAdminIdleTimeout: -1})
	// alice@example.test is outside the server's domain, so she can be mailed.
	if res := alice.ok("POST", "/core/v4/organizations/2fa/remind", nil); res["Sent"] != float64(1) {
		t.Fatalf("2FA reminder: %v", res)
	}
	m := mails.next(t)
	if m.to != "alice@example.test" || !strings.Contains(m.subject, "two-factor") || !strings.Contains(m.body, "https://account.example.com") {
		t.Fatalf("2FA reminder email: %+v", m)
	}
	if res := alice.ok("POST", "/core/v4/organizations/members/without-recovery/remind", nil); res["Sent"] != float64(1) {
		t.Fatalf("recovery reminder: %v", res)
	}
	if m := mails.next(t); !strings.Contains(m.subject, "recover") {
		t.Fatalf("recovery reminder email: %+v", m)
	}
	// With a recovery phrase set, and an hour later, nobody is left to remind.
	var id string
	st.SystemQ("test").QueryRow(`SELECT id FROM users WHERE name='alice'`).Scan(&id)
	if _, err := st.SystemQ("test").Exec(`INSERT INTO mnemonics(user_id,status) VALUES(?,3) ON CONFLICT(user_id) DO UPDATE SET status=3`, id); err != nil {
		t.Fatal(err)
	}
	now = now.Add(61 * time.Minute)
	if res := alice.ok("POST", "/core/v4/organizations/members/without-recovery/remind", nil); res["Sent"] != float64(0) {
		t.Fatalf("recovery reminder with a phrase set: %v", res)
	}
	var kinds int
	st.SystemQ("test").QueryRow(`SELECT COUNT(DISTINCT kind) FROM mail_outbox WHERE kind COLLATE "C" ILIKE 'reminder_%'`).Scan(&kinds)
	if kinds != 2 {
		t.Fatalf("reminder kinds in the outbox: %d", kinds)
	}
}
