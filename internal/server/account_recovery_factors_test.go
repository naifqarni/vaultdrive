package server_test

import (
	"encoding/base64"
	"slices"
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
		SELECT 'key1', id, x'00', 'Key', 'none', 0, ? FROM users WHERE name='alice'`, time.Now().Unix()); err != nil {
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
