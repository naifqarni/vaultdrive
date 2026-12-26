package server_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// mailTo waits for an email to addr whose subject contains subject,
// skipping the others (invitations and the like).
func (f fakeMailer) mailTo(t *testing.T, addr, subject string) sentMail {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case m := <-f:
			if m.to == addr && strings.Contains(m.subject, subject) {
				return m
			}
		case <-deadline:
			t.Fatalf("no email to %s about %q", addr, subject)
			return sentMail{}
		}
	}
}

// acmeLockedOut is Acme with alice (owner, with an authenticator app) and
// bob (member, with one too), two-factor required of everyone with
// lock-out, and the grace period over.
func acmeLockedOut(t *testing.T, mails fakeMailer) (alice, bob *client, st *store.Store, a *adminClient, acme, aliceSecret string) {
	t.Helper()
	alice, st, _, a = newAdminServer(t, server.Config{SignupQuota: 1 << 20, Mailer: mails, Domain: "vault.test", PublicURL: "https://drive.vault.test"})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@acme.test", Password: []byte("correct horse"), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	alice.login("alice", "correct horse")
	giveOrgKey(t, alice, "correct horse", "Acme")
	bob = signedIn(t, alice, st, "bob", "bob@acme.test")
	inviteIntoOrg(t, alice, bob, "bob@acme.test")
	step := totpStep()
	aliceSecret, _ = enableTOTP(t, alice, step)
	enableTOTP(t, bob, step)
	alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
	alice.ok("PUT", "/core/v4/organizations/require2fa", J{"Require": 2})
	alice.ok("PUT", "/core/v4/organizations/settings", J{"TwoFactorLockout": true})
	st.DB.QueryRow(`SELECT org_id FROM org_members WHERE user_id=(SELECT id FROM users WHERE name='alice')`).Scan(&acme)
	passGrace(t, st, acme)
	return
}

// The operator removes the second factor of someone who lost it.
func TestOperatorResetsTwoFactor(t *testing.T) {
	mails := make(fakeMailer, 64)
	alice, bob, st, a, acme, _ := acmeLockedOut(t, mails)
	var bobID string
	st.DB.QueryRow(`SELECT id FROM users WHERE name='bob'`).Scan(&bobID)
	path := "/api/users/" + bobID + "/2fa/reset"

	// The list says who has a factor.
	for _, x := range a.ok("GET", "/api/users?q=bob", nil)["Users"].([]any) {
		if u := x.(J); u["ID"] == bobID && u["Authenticator"] != true {
			t.Fatalf("users list: %v", u)
		}
	}

	// It needs a reason, the operator's password and a fresh code, and a
	// session: an API token cannot.
	a.want(400, "POST", path, nil)
	a.want(400, "POST", path, a.confirm(st, J{"Reason": "  \n "}))
	a.want(403, "POST", path, J{"Password": operatorPassword, "Code": "000000", "Reason": "lost phone"})
	a.want(403, "POST", path, J{"Password": "not the password", "Code": totpAt(t, a.secret, totpStep()), "Reason": "lost phone"})
	token := a.ok("POST", "/api/tokens", a.confirm(st, J{"Label": "script"}))["Token"].(string)
	script := &adminClient{t: t, base: a.base, hc: &http.Client{}, bearer: token}
	script.want(403, "POST", path, a.confirm(st, J{"Reason": "lost phone"}))
	a.want(404, "POST", "/api/users/nobody/2fa/reset", a.confirm(st, J{"Reason": "lost phone"}))
	fullAccess(t, "bob before the reset", bob)

	res := a.ok("POST", path, a.confirm(st, J{"Reason": "lost phone, called back on the number HR has, ticket=42"}))
	if res["MustSetUp"] != true {
		t.Fatalf("reset: %v", res)
	}
	// Signed out everywhere.
	if status, _ := bob.call("GET", "/core/v4/users", nil); status != 401 {
		t.Fatalf("bob's old session after the reset: %d", status)
	}
	// Signing in again takes the password alone, and the session can only
	// set up a new factor, though the organization locks out those without
	// one.
	bob2 := bob.as("", "")
	if status, res := bob2.login("bob", "correct horse"); status != 200 || res["TwoFactor"] != 0.0 {
		t.Fatalf("bob signs in after the reset: %d %v", status, res)
	}
	enrollOnly(t, "bob after the reset", bob2)

	// Bob is told, and so is the audit log, with the reason.
	m := mails.mailTo(t, "bob@acme.test", "Two-factor sign-in was removed")
	if !strings.Contains(m.body, "operator") || !strings.Contains(m.body, "https://account.vault.test") {
		t.Fatalf("email: %s", m.body)
	}
	// The organization's log names the user; the reason, which may hold a
	// phone number, stays in the operator log.
	var target, opTarget string
	st.DB.QueryRow(`SELECT target FROM audit_events WHERE tenant_id=? AND action='operator.user_2fa_reset'`, acme).Scan(&target)
	if target != "user="+bobID {
		t.Fatalf("audit target: %q", target)
	}
	st.DB.QueryRow(`SELECT target FROM operator_audit WHERE action='operator.user_2fa_reset'`).Scan(&opTarget)
	if !strings.Contains(opTarget, "user="+bobID) || !strings.Contains(opTarget, "reason=lost phone called back") || strings.Contains(opTarget, "ticket=") {
		t.Fatalf("operator log target: %q", opTarget)
	}
	if res["Emailed"] != true {
		t.Fatalf("reset: %v", res)
	}
	if log := logActions(t, st); !strings.Contains(log, "operator.user_2fa_reset") || !strings.Contains(log, "operator.confirm_failed") {
		t.Fatalf("operator log: %s", log)
	}

	// Nothing left to reset.
	a.want(409, "POST", path, a.confirm(st, J{"Reason": "again"}))

	// A new factor gives full access again, and the reset is forgotten.
	enableTOTP(t, bob2, totpStep())
	fullAccess(t, "bob with a new factor", bob2)
	var reset int64
	st.DB.QueryRow(`SELECT two_factor_reset FROM org_members WHERE user_id=?`, bobID).Scan(&reset)
	if reset != 0 {
		t.Fatalf("reset marker kept: %d", reset)
	}
	_ = alice
}

// Accounts that sign in through an identity provider are reset there.
func TestOperatorTwoFactorResetRefusesSSO(t *testing.T) {
	_, st, _, a := newAdminServer(t, server.Config{})
	id, err := account.Create(st, account.Params{Name: "erin", Email: "erin@acme.test", Password: []byte("correct horse"), MaxSpace: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	st.DB.Exec(`UPDATE users SET sso=1 WHERE id=?`, id)
	st.DB.Exec(`INSERT INTO fido2_keys(id,user_id,public_key,name,format,sign_count,created) VALUES('k',?,'','key','',0,0)`, id)
	a.want(409, "POST", "/api/users/"+id+"/2fa/reset", a.confirm(st, J{"Reason": "lost key"}))
	var n int
	st.DB.QueryRow(`SELECT COUNT(*) FROM fido2_keys WHERE user_id=?`, id).Scan(&n)
	if n != 1 {
		t.Fatal("an SSO account's key was removed")
	}
}

// Turning off an organization's network list emails its administrators.
func TestOperatorNetworksOffEmailsAdmins(t *testing.T) {
	mails := make(fakeMailer, 64)
	alice, _, st, a, acme, _ := acmeLockedOut(t, mails)
	from(alice, "198.51.100.20").ok("PUT", "/core/v4/organizations/networks", J{"Enabled": 1, "Networks": []J{{"CIDR": "198.51.100.0/24"}}})
	a.ok("DELETE", "/api/organizations/"+acme+"/networks", a.confirm(st, nil))
	m := mails.mailTo(t, "alice@acme.test", "Allowed networks were turned off")
	if !strings.Contains(m.body, `"Acme"`) {
		t.Fatalf("email: %s", m.body)
	}
}

// The "set up a new factor now" rule after a reset lasts the grace period
// and only counts for resets made while the requirement was on: it is no
// lasting way around the organization's lock-out.
func TestTwoFactorResetMarkerIsBounded(t *testing.T) {
	mails := make(fakeMailer, 64)
	_, bob, st, a, acme, _ := acmeLockedOut(t, mails)
	var bobID string
	st.DB.QueryRow(`SELECT id FROM users WHERE name='bob'`).Scan(&bobID)
	a.ok("POST", "/api/users/"+bobID+"/2fa/reset", a.confirm(st, J{"Reason": "lost phone"}))
	bob2 := bob.as("", "")
	bob2.login("bob", "correct horse")
	enrollOnly(t, "bob just after the reset", bob2)

	// A month later, without a new factor: locked out like anyone else.
	st.DB.Exec(`UPDATE org_members SET two_factor_reset=two_factor_reset-? WHERE user_id=?`, 30*24*3600, bobID)
	if status, res := bob.as("", "").login("bob", "correct horse"); status != 422 || res["Code"] != 2011.0 {
		t.Fatalf("bob's sign-in a month after the reset: %d %v", status, res)
	}

	// A reset from before the requirement was switched on counts for
	// nothing either.
	since := int64(orgSettingsJSON(t, st, acme)["_TwoFactorRequiredSince"].(float64))
	st.DB.Exec(`UPDATE org_members SET two_factor_reset=? WHERE user_id=?`, since-60, bobID)
	if status, res := bob.as("", "").login("bob", "correct horse"); status != 422 || res["Code"] != 2011.0 {
		t.Fatalf("a reset from before the requirement still counts: %d %v", status, res)
	}
}

// The command line's reset is the same reset.
func TestCLITwoFactorResetMarks(t *testing.T) {
	mails := make(fakeMailer, 64)
	_, bob, st, _, _, _ := acmeLockedOut(t, mails)
	if err := server.DisableTwoFactor(st, "bob"); err != nil {
		t.Fatal(err)
	}
	bob2 := bob.as("", "")
	bob2.login("bob", "correct horse")
	enrollOnly(t, "bob after the command line's reset", bob2)
}

// A few wrong confirmations end the panel session, and they do not lock
// the operator's name out of signing in again.
func TestConfirmFailuresEndSession(t *testing.T) {
	_, st, _, a := newAdminServer(t, server.Config{})
	bad := J{"Password": operatorPassword, "Code": "000000"}
	for i := 0; i < 4; i++ {
		a.want(403, "POST", "/api/tokens", bad)
	}
	a.want(401, "POST", "/api/tokens", bad)
	a.want(401, "GET", "/api/me", nil)
	if log := logActions(t, st); !strings.Contains(log, "operator.sign_out") {
		t.Fatalf("operator log: %s", log)
	}
	st.DB.Exec(`UPDATE operators SET totp_last_step=0 WHERE name='root'`)
	a.signIn("root", a.secret, totpStep())
	a.ok("GET", "/api/me", nil)
}
