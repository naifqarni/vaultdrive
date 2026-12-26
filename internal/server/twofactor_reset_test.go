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
func acmeLockedOut(t *testing.T, mails fakeMailer) (alice, bob *client, st *store.Store, a *adminClient, acme, bobSecret string) {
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
	enableTOTP(t, alice, step)
	bobSecret, _ = enableTOTP(t, bob, step)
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
	token := a.ok("POST", "/api/tokens", J{"Label": "script"})["Token"].(string)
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
	var target string
	st.DB.QueryRow(`SELECT target FROM audit_events WHERE tenant_id=? AND action='operator.user_2fa_reset'`, acme).Scan(&target)
	if !strings.Contains(target, "user="+bobID) || !strings.Contains(target, "reason=lost phone called back") || strings.Contains(target, "ticket=") {
		t.Fatalf("audit target: %q", target)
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
