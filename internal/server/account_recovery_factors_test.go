package server_test

import (
	"encoding/base64"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// phraseSignIn signs name in with the recovery phrase and returns the
// limited session.
func phraseSignIn(t *testing.T, c *client, name, phrase string) *client {
	t.Helper()
	anon := c.as("", "")
	info := anon.ok("POST", "/auth/v4/mnemonic/info", J{"Username": name})
	res := anon.ok("POST", "/auth/v4/mnemonic", merge(srpAnswer(t, info, name, phrase), J{"Username": name, "PersistentCookies": 0}))
	return c.as(res["UID"].(string), res["AccessToken"].(string))
}

// phraseResetBody is the body of the reset to newPassword that m, a phrase
// session, sends.
func phraseResetBody(t *testing.T, m *client, phrase, newPassword string) J {
	t.Helper()
	mk := m.ok("GET", "/core/v4/settings/mnemonic/reset", nil)["MnemonicUserKeys"].([]any)[0].(J)
	saltRaw, _ := base64.StdEncoding.DecodeString(mk["Salt"].(string))
	pass, _ := account.KeyPassphrase([]byte(phrase), saltRaw)
	locked, _ := crypto.NewKeyFromArmored(mk["PrivateKey"].(string))
	unlocked, err := locked.Unlock(pass)
	if err != nil {
		t.Fatal(err)
	}
	arm, salt := relock(t, unlocked, newPassword)
	return J{"UserKeys": []J{{"ID": mk["ID"], "PrivateKey": arm}}, "KeysSalt": salt, "Auth": verifierFor(t, m, newPassword)}
}

func factorCounts(t *testing.T, st *store.Store, name string) (totp, codes, keys int) {
	t.Helper()
	err := st.DB.QueryRow(`SELECT (SELECT COUNT(*) FROM totp WHERE user_id=u.id), (SELECT COUNT(*) FROM totp_recovery_codes WHERE user_id=u.id),
		(SELECT COUNT(*) FROM fido2_keys WHERE user_id=u.id) FROM users u WHERE u.name=?`, name).Scan(&totp, &codes, &keys)
	if err != nil {
		t.Fatal(err)
	}
	return
}

// A phrase reset removes every second factor, and only the reset does:
// signing in with the phrase, or a reset that fails, leaves them. The
// removal is in the user's security log next to the reset.
func TestRecoveryPhraseResetRemovesFactors(t *testing.T) {
	c, st := newAlice(t)
	c.ok("PUT", "/core/v4/settings/logauth", J{"LogAuth": 2})
	phrase := setPhrase(t, c, "/core/v4/settings/mnemonic", c.proof("correct horse"))
	enableTOTP(t, c, totpStep())
	if _, err := st.DB.Exec(`INSERT INTO fido2_keys(id,user_id,public_key,name,format,sign_count,created)
		SELECT 'key1', id, ?, 'Key', 'none', 0, ? FROM users WHERE name='alice'`, []byte{0}, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	if totp, codes, keys := factorCounts(t, st, "alice"); totp != 1 || codes == 0 || keys != 1 {
		t.Fatalf("factors before: %d %d %d", totp, codes, keys)
	}

	m := phraseSignIn(t, c, "alice", phrase)
	if totp, codes, keys := factorCounts(t, st, "alice"); totp != 1 || codes == 0 || keys != 1 {
		t.Fatalf("the phrase sign-in removed factors: %d %d %d", totp, codes, keys)
	}
	body := phraseResetBody(t, m, phrase, "new horse")
	bad := merge(body, J{"KeysSalt": "not a salt"})
	m.refused("POST", "/core/v4/settings/mnemonic/reset", bad, 422, 2001)
	if totp, codes, keys := factorCounts(t, st, "alice"); totp != 1 || codes == 0 || keys != 1 {
		t.Fatalf("a failed reset removed factors: %d %d %d", totp, codes, keys)
	}
	m.ok("POST", "/core/v4/settings/mnemonic/reset", body)
	if totp, codes, keys := factorCounts(t, st, "alice"); totp+codes+keys != 0 {
		t.Fatalf("factors after the reset: %d %d %d", totp, codes, keys)
	}
	got := eventsOf(authLogEvents(t, m))
	if !slices.Contains(got, 24) || !slices.Contains(got, 33) {
		t.Fatalf("security log after the reset: %v, want the reset (24) and the factors off (33)", got)
	}
}

// A member of an organization that requires two-factor authentication
// who resets their password with the phrase loses their factor, so the
// session the reset leaves can only set one up again.
func TestRecoveryPhraseResetOrganizationRequires2FA(t *testing.T) {
	alice, bob, st, acme := acmeWith(t, server.Config{}, true)
	phrase := setPhrase(t, bob, "/core/v4/settings/mnemonic", bob.proof("correct horse"))
	alice.ok("PUT", "/core/v4/organizations/require2fa", J{"Require": 2})
	passGrace(t, st, acme)
	enableTOTP(t, bob, totpStep())
	fullAccess(t, "bob with a factor", bob)

	m := phraseSignIn(t, bob, "bob", phrase)
	m.ok("POST", "/core/v4/settings/mnemonic/reset", phraseResetBody(t, m, phrase, "new horse"))
	enrollOnly(t, "bob after the phrase reset", m)
}

// After a phrase reset the account's owner is told by email, at its
// addresses and at its verified recovery email: when, from where, and that
// two-factor authentication went with it. The notice signs nothing in and
// carries no secret. A reset that fails sends nothing.
func TestRecoveryPhraseResetNotice(t *testing.T) {
	mails := make(fakeMailer, 8)
	c, _ := newAliceWith(t, server.Config{Mailer: mails, Domain: "drive.test", BrandName: "Vault"})
	c.ok("PUT", "/core/v4/settings/email", merge(J{"Email": "alice@recovery.test"}, c.proof("correct horse")))
	c.ok("POST", "/core/v4/verify/send", J{"Type": "recovery_email"})
	link := verifyLink.FindStringSubmatch(mails.next(t).body)
	if link == nil {
		t.Fatal("no verification link")
	}
	c.as("", "").ok("POST", "/core/v4/verify/validate", J{"JWT": link[1]})
	phrase := setPhrase(t, c, "/core/v4/settings/mnemonic", c.proof("correct horse"))
	enableTOTP(t, c, totpStep())

	m := phraseSignIn(t, c, "alice", phrase)
	body := phraseResetBody(t, m, phrase, "new horse")
	m.refused("POST", "/core/v4/settings/mnemonic/reset", merge(body, J{"KeysSalt": "not a salt"}), 422, 2001)
	mails.none(t)
	m.ok("POST", "/core/v4/settings/mnemonic/reset", body)

	got := map[string]sentMail{}
	for range 2 {
		n := mails.next(t)
		got[n.to] = n
	}
	mails.none(t)
	for _, to := range []string{"alice@example.test", "alice@recovery.test"} {
		n, ok := got[to]
		if !ok {
			t.Fatalf("no notice to %s: %v", to, got)
		}
		if n.subject != "Your Vault password was reset with your recovery phrase" ||
			!strings.Contains(n.body, "Vault account (alice) was reset with its recovery phrase on ") ||
			!strings.Contains(n.body, "From: 127.0.0.1\n") ||
			!strings.Contains(n.body, "Two-factor authentication was turned off") ||
			!strings.Contains(n.body, "Contact the administrator of Vault") ||
			strings.Contains(n.body, "http") || strings.Contains(n.body, phrase) {
			t.Fatalf("notice to %s: %+v", to, n)
		}
	}

	// Without factors to remove, the notice does not say they were.
	m = phraseSignIn(t, c, "alice", phrase)
	m.ok("POST", "/core/v4/settings/mnemonic/reset", phraseResetBody(t, m, phrase, "newer horse"))
	for range 2 {
		if n := mails.next(t); strings.Contains(n.body, "Two-factor") {
			t.Fatalf("second notice: %+v", n)
		}
	}
	mails.none(t)
}

// For a member of an organization, the organization's administrators are
// told of the reset too, and the member is told that they were.
func TestRecoveryPhraseResetNoticeOrganization(t *testing.T) {
	mails := make(fakeMailer, 8)
	_, bob, _, _ := acmeWith(t, server.Config{Mailer: mails, Domain: "drive.test", BrandName: "Vault"}, false)
	phrase := setPhrase(t, bob, "/core/v4/settings/mnemonic", bob.proof("correct horse"))
	m := phraseSignIn(t, bob, "bob", phrase)
	m.ok("POST", "/core/v4/settings/mnemonic/reset", phraseResetBody(t, m, phrase, "new horse"))

	// Other mail (the invitation into the organization) may still be on
	// its way; only the notices count.
	got := map[string]sentMail{}
	for len(got) < 2 {
		if n := mails.next(t); strings.Contains(n.subject, "reset with") {
			got[n.to] = n
		}
	}
	member, admin := got["bob@acme.test"], got["alice@acme.test"]
	if !strings.Contains(member.body, "Tell your organization's administrators") {
		t.Fatalf("notice to the member: %+v", member)
	}
	if admin.subject != "A member's Vault password was reset with a recovery phrase" ||
		!strings.Contains(admin.body, "The password of bob, a member of \"Acme\" on Vault") ||
		!strings.Contains(admin.body, "suspend the account") || strings.Contains(admin.body, "http") {
		t.Fatalf("notice to the administrator: %+v", admin)
	}
}
