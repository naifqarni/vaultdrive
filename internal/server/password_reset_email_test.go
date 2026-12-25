package server_test

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

var resetCodeRE = regexp.MustCompile(`\n    (\d{8})\n`)

// resetReady gives alice a verified recovery email with "Allow recovery by
// email" on.
func resetReady(t *testing.T, c *client, mails fakeMailer) {
	t.Helper()
	c.ok("PUT", "/core/v4/settings/email", merge(J{"Email": "alice@recovery.test"}, c.proof("correct horse")))
	// Not before the address is verified.
	c.ok("POST", "/core/v4/verify/send", J{"Type": "recovery_email"})
	token := verifyLink.FindStringSubmatch(mails.next(t).body)[1]
	(&client{t: t, base: c.base}).ok("POST", "/core/v4/verify/validate", J{"JWT": token})
	// Turning it on needs the password.
	c.ok("PUT", "/core/v4/users/lock", nil)
	c.refused("PUT", "/core/v4/settings/email/reset", J{"Reset": 1}, 403, 9101)
	if st := c.ok("PUT", "/core/v4/settings/email/reset", merge(J{"Reset": 1}, c.proof("correct horse")))["UserSettings"].(J); st["Email"].(J)["Reset"] != 1.0 {
		t.Fatalf("settings: %v", st["Email"])
	} else if st["Email"].(J)["VDResetAvailable"] != true {
		t.Fatalf("reset by email not offered: %v", st["Email"])
	}
}

func resetCode(t *testing.T, mails fakeMailer) string {
	t.Helper()
	m := mails.next(t)
	match := resetCodeRE.FindStringSubmatch(m.body)
	if m.to != "alice@recovery.test" || match == nil {
		t.Fatalf("reset mail: %+v", m)
	}
	return match[1]
}

// newResetKeys is what the web client sends to POST core/v4/keys/reset: a
// new user key and a new key for each address, under a new password.
func newResetKeys(t *testing.T, c *client, info J, password string) (J, *crypto.Key) {
	t.Helper()
	salt := make([]byte, 16)
	rand.Read(salt)
	pass, _ := account.KeyPassphrase([]byte(password), salt)
	userKey, userArm := lockedKey(t, "alice@example.test", pass)
	userKR, _ := crypto.NewKeyRing(userKey)
	var aks []J
	for _, a := range info["Addresses"].([]any) {
		a := a.(J)
		aks = append(aks, addressKey(t, userKR, a["ID"].(string), a["Email"].(string), 1))
	}
	return J{"KeySalt": base64.StdEncoding.EncodeToString(salt), "PrimaryKey": userArm, "AddressKeys": aks,
		"Auth": verifierFor(t, c, password)}, userKey
}

func TestPasswordResetByEmail(t *testing.T) {
	mails := make(fakeMailer, 16)
	c, st := newAliceWith(t, server.Config{Mailer: mails, Domain: "example.test", BrandName: "Vault", EmailReset: true})
	anon := &client{t: t, base: c.base}
	oldKeyID := c.ok("GET", "/core/v4/users", nil)["User"].(J)["Keys"].([]any)[0].(J)["ID"].(string)
	oldSalt := c.ok("GET", "/core/v4/keys/salts", nil)["KeySalts"].([]any)[0].(J)["KeySalt"]
	v, _ := c.bootstrap()

	// Every username gets the same answer, before and after the owner
	// turns it on, without even a masked address.
	methods := func(name string) string {
		t.Helper()
		m := anon.ok("GET", "/core/v4/users/reset?Username="+name, nil)
		delete(m, "Code")
		return fmt.Sprint(m)
	}
	nobody := methods("nobody")
	if m := methods("alice"); m != nobody || !strings.Contains(m, "Email: ") {
		t.Fatalf("methods: %v %v", m, nobody)
	}
	anon.ok("POST", "/core/v4/reset", J{"Username": "alice", "Method": "email"})

	resetReady(t, c, mails)
	if m := methods("alice@example.test"); m != nobody {
		t.Fatalf("methods: %v %v", m, nobody)
	}
	// Unknown accounts, and text messages.
	anon.ok("POST", "/core/v4/reset", J{"Username": "nobody", "Method": "email"})
	anon.refused("POST", "/core/v4/reset", J{"Username": "alice", "Method": "phone"}, 422, 2011)
	// Another address than the recovery email gets nothing.
	anon.ok("POST", "/core/v4/reset", J{"Username": "alice", "Email": "eve@evil.test"})

	anon.ok("POST", "/core/v4/reset", J{"Username": "alice", "Method": "email"})
	code := resetCode(t, mails)
	anon.refused("GET", "/core/v4/reset/alice/00000000", nil, 422, 2001)
	anon.refused("GET", "/core/v4/reset/nobody/"+code, nil, 422, 2001)
	info := anon.ok("GET", "/core/v4/reset/alice/"+code, nil)
	keys := info["UserKeys"].([]any)
	if len(keys) != 1 || keys[0].(J)["Fingerprint"] == "" || keys[0].(J)["Active"] != 1.0 || len(info["Addresses"].([]any)) != 1 ||
		len(info["Sessions"].([]any)) != 1 {
		t.Fatalf("reset info: %v", info)
	}

	body, newKey := newResetKeys(t, anon, info, "new password")
	anon.refused("POST", "/core/v4/keys/reset", merge(body, J{"Username": "alice", "Token": "12345678"}), 422, 2001)
	anon.refused("POST", "/core/v4/keys/reset", merge(body, J{"Username": "alice", "Token": code, "AddressKeys": []J{}}), 422, 2000)
	anon.ok("POST", "/core/v4/keys/reset", merge(body, J{"Username": "alice", "Token": code}))
	// Used up.
	anon.refused("POST", "/core/v4/keys/reset", merge(body, J{"Username": "alice", "Token": code}), 422, 2001)

	// Everyone is signed out and told, at the recovery email (the account's
	// own address is on this server's domain, which receives no mail).
	if status, _ := c.call("GET", "/core/v4/users", nil); status != 401 {
		t.Fatalf("old session after the reset: %d", status)
	}
	if m := mails.next(t); m.subject != "Your Vault password was reset" || m.to != "alice@recovery.test" {
		t.Fatalf("mail: %+v", m)
	}

	// The new password signs in; the old one does not.
	if status, _ := anon.as("", "").login("alice", "correct horse"); status == 200 {
		t.Fatal("old password still works")
	}
	if status, res := c.login("alice", "new password"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	k, err := c.unlockUserKey("new password")
	if err != nil || k.GetFingerprint() != newKey.GetFingerprint() {
		t.Fatalf("new key: %v", err)
	}
	// The old key stays, inactive, under the old salt.
	user := c.ok("GET", "/core/v4/users", nil)["User"].(J)
	if ks := user["Keys"].([]any); len(ks) != 2 || ks[1].(J)["ID"] != oldKeyID || ks[1].(J)["Active"] != 0.0 || ks[0].(J)["Active"] != 1.0 {
		t.Fatalf("user keys: %v", ks)
	}
	for _, s := range c.ok("GET", "/core/v4/keys/salts", nil)["KeySalts"].([]any) {
		if s.(J)["ID"] == oldKeyID && s.(J)["KeySalt"] != oldSalt {
			t.Fatalf("old key's salt: %v", s)
		}
	}
	ak := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["Keys"].([]any)
	if len(ak) != 2 || ak[0].(J)["Active"] != 1.0 || ak[1].(J)["Active"] != 0.0 {
		t.Fatalf("address keys: %v", ak)
	}
	// The old volume is locked away; Drive makes a new one.
	if vols := c.ok("GET", "/drive/volumes", nil)["Volumes"].([]any); len(vols) != 0 {
		t.Fatalf("volumes after the reset: %v", vols)
	}
	var locked int
	if err := st.SystemQ("test").QueryRow(`SELECT locked FROM volumes WHERE id=?`, v).Scan(&locked); err != nil || locked != 1 {
		t.Fatalf("old volume: %d %v", locked, err)
	}
	// A password change now relocks the active key only.
	c.bootstrap()
}

// After a reset by email the old user key comes back with the old password
// (or a recovery file or device backup, which give the same key): the
// client sends it locked with the current password, and the address keys
// locked to it become active again (account_extras.go reactivateUserKey).
func TestReactivateOldKeysAfterReset(t *testing.T) {
	mails := make(fakeMailer, 16)
	c, _ := newAliceWith(t, server.Config{Mailer: mails, Domain: "example.test", EmailReset: true})
	anon := &client{t: t, base: c.base}
	oldUser := c.ok("GET", "/core/v4/users", nil)["User"].(J)["Keys"].([]any)[0].(J)
	oldSalt, _ := base64.StdEncoding.DecodeString(c.ok("GET", "/core/v4/keys/salts", nil)["KeySalts"].([]any)[0].(J)["KeySalt"].(string))
	oldAddrKey := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["Keys"].([]any)[0].(J)
	resetReady(t, c, mails)
	anon.ok("POST", "/core/v4/reset", J{"Username": "alice", "Method": "email"})
	code := resetCode(t, mails)
	info := anon.ok("GET", "/core/v4/reset/alice/"+code, nil)
	body, _ := newResetKeys(t, anon, info, "new password")
	anon.ok("POST", "/core/v4/keys/reset", merge(body, J{"Username": "alice", "Token": code}))
	mails.next(t)
	if status, res := c.login("alice", "new password"); status != 200 {
		t.Fatalf("login: %v", res)
	}

	// The client opens the old key with the old password and its old salt,
	// and locks it with the current key password.
	oldPass, _ := account.KeyPassphrase([]byte("correct horse"), oldSalt)
	oldKey, err := crypto.NewKeyFromArmored(oldUser["PrivateKey"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if oldKey, err = oldKey.Unlock(oldPass); err != nil {
		t.Fatal(err)
	}
	newSalt, _ := base64.StdEncoding.DecodeString(body["KeySalt"].(string))
	newPass, _ := account.KeyPassphrase([]byte("new password"), newSalt)
	relocked, err := oldKey.Lock(newPass)
	if err != nil {
		t.Fatal(err)
	}
	arm, _ := relocked.Armor()
	addrPub, _ := crypto.NewKeyFromArmored(oldAddrKey["PrivateKey"].(string))
	// The address's new list: its new primary key, and the old one back.
	newUserKey, err := c.unlockUserKey("new password")
	if err != nil {
		t.Fatal(err)
	}
	kr, _ := crypto.NewKeyRing(newUserKey)
	if err := kr.AddKey(oldKey); err != nil {
		t.Fatal(err)
	}
	addr := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)
	addrID := addr["ID"].(string)
	unlocked := unlockedAddressKeys(t, c, kr, addrID)
	var entries []sklEntry
	var signer *crypto.Key
	for _, k := range addr["Keys"].([]any) {
		kj := k.(J)
		primary := int(kj["Primary"].(float64))
		entries = append(entries, sklEntry{kj["PublicKey"].(string), primary, 3})
		if primary == 1 {
			signer = unlocked[kj["ID"].(string)]
		}
	}
	skl := signedKeyListOf(t, entries, v3Key(t, signer))
	req := J{"PrivateKey": arm, "AddressKeyFingerprints": []string{addrPub.GetFingerprint()}, "SignedKeyLists": J{addrID: skl}}
	path := "/core/v4/keys/user/" + oldUser["ID"].(string)

	// Not without the password, and only the same key.
	c.ok("PUT", "/core/v4/users/lock", nil)
	c.refused("PUT", path, req, 403, 9101)
	c.ok("PUT", "/core/v4/users/unlock", c.proof("new password"))
	_, other := lockedKey(t, "alice@example.test", newPass)
	c.refused("PUT", path, merge(req, J{"PrivateKey": other}), 422, 2001)
	c.ok("PUT", path, req)
	c.refused("PUT", path, req, 422, 2000)

	ks := c.ok("GET", "/core/v4/users", nil)["User"].(J)["Keys"].([]any)
	if len(ks) != 2 || ks[0].(J)["Active"] != 1.0 || ks[1].(J)["Active"] != 1.0 {
		t.Fatalf("user keys: %v", ks)
	}
	ak := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["Keys"].([]any)
	if len(ak) != 2 || ak[0].(J)["Active"] != 1.0 || ak[1].(J)["Active"] != 1.0 {
		t.Fatalf("address keys: %v", ak)
	}
	// Both keys open with the current password now.
	for _, s := range c.ok("GET", "/core/v4/keys/salts", nil)["KeySalts"].([]any) {
		if s.(J)["KeySalt"] != body["KeySalt"] {
			t.Fatalf("salts: %v", s)
		}
	}
}

// A code is good for five tries, then gone.
func TestPasswordResetCodeTries(t *testing.T) {
	mails := make(fakeMailer, 16)
	c, _ := newAliceWith(t, server.Config{Mailer: mails, Domain: "example.test", EmailReset: true})
	anon := &client{t: t, base: c.base}
	resetReady(t, c, mails)
	anon.ok("POST", "/core/v4/reset", J{"Username": "alice", "Method": "email"})
	code := resetCode(t, mails)
	for range 5 {
		anon.refused("GET", "/core/v4/reset/alice/99999999", nil, 422, 2001)
	}
	if status, _ := anon.call("GET", "/core/v4/reset/alice/"+code, nil); status == 200 {
		t.Fatal("the right code worked after five wrong ones")
	}
}

// Without mail, or with the option off, only the recovery phrase is
// offered and "Allow recovery by email" cannot be turned on.
func TestPasswordResetByEmailOff(t *testing.T) {
	mails := make(fakeMailer, 16)
	c, _ := newAliceWith(t, server.Config{Mailer: mails, Domain: "example.test"})
	anon := &client{t: t, base: c.base}
	anon.refused("GET", "/core/v4/users/reset?Username=alice", nil, 422, 2029)
	anon.refused("POST", "/core/v4/reset", J{"Username": "alice", "Method": "email"}, 422, 2011)
	c.refused("PUT", "/core/v4/settings/email/reset", merge(J{"Reset": 1}, c.proof("correct horse")), 422, 2011)
	if st := c.ok("PUT", "/core/v4/settings/email/reset", J{"Reset": 0})["UserSettings"].(J); st["Email"].(J)["VDResetAvailable"] != false {
		t.Fatalf("reset by email offered: %v", st["Email"])
	}
}

// A reset by email leaves two-factor authentication on: the new password
// alone does not sign in.
func TestPasswordResetKeepsSecondFactor(t *testing.T) {
	mails := make(fakeMailer, 16)
	c, _ := newAliceWith(t, server.Config{Mailer: mails, Domain: "example.test", EmailReset: true})
	anon := &client{t: t, base: c.base}
	resetReady(t, c, mails)
	enableTOTPWith(t, c, "correct horse", totpStep())
	anon.ok("POST", "/core/v4/reset", J{"Username": "alice", "Method": "email"})
	code := resetCode(t, mails)
	info := anon.ok("GET", "/core/v4/reset/alice/"+code, nil)
	if info["2FA"].(J)["Enabled"] == 0.0 {
		t.Fatalf("2FA in the reset info: %v", info["2FA"])
	}
	body, _ := newResetKeys(t, anon, info, "new password")
	anon.ok("POST", "/core/v4/keys/reset", merge(body, J{"Username": "alice", "Token": code}))
	status, res := c.login("alice", "new password")
	if status != 200 || res["2FA"].(J)["Enabled"] == 0.0 {
		t.Fatalf("login after the reset: %d %v", status, res)
	}
	if st, _ := c.call("GET", "/core/v4/users", nil); st == 200 {
		t.Fatal("signed in without the second factor")
	}
}

// A member whose organization manages their keys is reset by an
// administrator, never by email: no code is sent, and the option cannot be
// turned on.
func TestPasswordResetByEmailNotForManagedMembers(t *testing.T) {
	mails := make(fakeMailer, 16)
	c, st := newAliceWith(t, server.Config{Mailer: mails, Domain: "example.test", EmailReset: true})
	anon := &client{t: t, base: c.base}
	resetReady(t, c, mails)
	c.ok("GET", "/core/v4/members/me", nil)
	if _, err := st.DB.Exec(`UPDATE org_members SET private=0`); err != nil {
		t.Fatal(err)
	}
	masked := anon.ok("GET", "/core/v4/users/reset?Username=alice", nil)["Email"]
	if masked == "a***@r***.test" {
		t.Fatal("a managed member's recovery email is offered")
	}
	anon.ok("POST", "/core/v4/reset", J{"Username": "alice", "Method": "email"})
	select {
	case m := <-mails:
		t.Fatalf("mail to a managed member: %+v", m)
	default:
	}
	if st := c.ok("PUT", "/core/v4/settings/email/reset", J{"Reset": 0})["UserSettings"].(J); st["Email"].(J)["VDResetAvailable"] != false {
		t.Fatalf("reset by email offered to a managed member: %v", st["Email"])
	}
	c.refused("PUT", "/core/v4/settings/email/reset", merge(J{"Reset": 1}, c.proof("correct horse")), 422, 2011)
}

// Findings of the security review: who can never be reset by email, and
// what voids a code.
func TestPasswordResetByEmailRefusals(t *testing.T) {
	noMail := func(t *testing.T, mails fakeMailer) {
		t.Helper()
		select {
		case m := <-mails:
			t.Fatalf("mail: %+v", m)
		default:
		}
	}
	setup := func(t *testing.T) (*client, *client, fakeMailer, *store.Store) {
		mails := make(fakeMailer, 16)
		c, st := newAliceWith(t, server.Config{Mailer: mails, Domain: "example.test", EmailReset: true})
		resetReady(t, c, mails)
		return c, &client{t: t, base: c.base}, mails, st
	}
	exec := func(t *testing.T, st *store.Store, q string, args ...any) {
		t.Helper()
		if _, err := st.DB.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}

	// An administrator of an organization with a key: a reset would leave
	// the organization's key locked, or hand the organization to whoever
	// reads the mailbox.
	t.Run("organization admin", func(t *testing.T) {
		c, anon, mails, st := setup(t)
		c.ok("GET", "/core/v4/members/me", nil)
		exec(t, st, `UPDATE organizations SET private_key='key'`)
		anon.ok("POST", "/core/v4/reset", J{"Username": "alice", "Method": "email"})
		noMail(t, mails)
		c.refused("PUT", "/core/v4/settings/email/reset", merge(J{"Reset": 1}, c.proof("correct horse")), 422, 2011)
	})
	// An organization can turn reset by code off for its members: nothing is
	// sent, a code sent before stops working, and turning it back on asks
	// for the password again.
	t.Run("turned off by the organization", func(t *testing.T) {
		c, anon, mails, st := setup(t)
		anon.ok("POST", "/core/v4/reset", J{"Username": "alice", "Method": "email"})
		code := resetCode(t, mails)
		c.ok("PUT", "/core/v4/organizations/settings", J{"PasswordResetByCodeDisabled": true})
		if o := c.ok("GET", "/core/v4/organizations/settings", nil); o["PasswordResetByCodeDisabled"] != true {
			t.Fatalf("organization settings: %v", o)
		}
		if status, _ := anon.call("GET", "/core/v4/reset/alice/"+code, nil); status == 200 {
			t.Fatal("a code sent before the organization turned reset off still works")
		}
		anon.ok("POST", "/core/v4/reset", J{"Username": "alice", "Method": "email"})
		noMail(t, mails)
		// The switch stays shown, to turn it off, but doesn't count as a way in.
		if e := c.ok("GET", "/core/v4/settings", nil)["UserSettings"].(J)["Email"].(J); e["Reset"] != 0.0 {
			t.Fatalf("settings: %v", e)
		}
		c.refused("PUT", "/core/v4/organizations/settings", J{"PasswordResetByCodeDisabled": false}, 403, 9101)
		c.ok("PUT", "/core/v4/users/unlock", c.proof("correct horse"))
		c.ok("PUT", "/core/v4/organizations/settings", J{"PasswordResetByCodeDisabled": false})
		// The code sent while it was off doesn't come back to life.
		if status, _ := anon.call("GET", "/core/v4/reset/alice/"+code, nil); status == 200 {
			t.Fatal("a code from before the switch works again")
		}
		anon.ok("POST", "/core/v4/reset", J{"Username": "alice", "Method": "email"})
		resetCode(t, mails)
		for _, a := range []string{"organization.password_reset_by_code_off", "organization.password_reset_by_code_on", "account.recovery_reset_option"} {
			var n int
			if err := st.DB.QueryRow(`SELECT COUNT(*) FROM audit_events WHERE action=?`, a).Scan(&n); err != nil || n == 0 {
				t.Errorf("no %s in the audit log (%v)", a, err)
			}
		}
	})
	// A real organization (with a key or other members) has it off unless
	// it turns it on.
	t.Run("off by default in an organization", func(t *testing.T) {
		c, _, _, st := setup(t)
		if o := c.ok("GET", "/core/v4/organizations/settings", nil); o["PasswordResetByCodeDisabled"] != false {
			t.Fatalf("an account's own organization: %v", o["PasswordResetByCodeDisabled"])
		}
		exec(t, st, `UPDATE organizations SET private_key='key'`)
		if o := c.ok("GET", "/core/v4/organizations/settings", nil); o["PasswordResetByCodeDisabled"] != true {
			t.Fatalf("a real organization: %v", o["PasswordResetByCodeDisabled"])
		}
	})
	// A closed account (removed from its organization) does not open again.
	t.Run("closed account", func(t *testing.T) {
		_, anon, mails, st := setup(t)
		var id string
		if err := st.DB.QueryRow(`SELECT id FROM users WHERE name='alice'`).Scan(&id); err != nil {
			t.Fatal(err)
		}
		exec(t, st, `UPDATE users SET name=?, closed_org='org' WHERE id=?`, "deleted-"+id, id)
		anon.ok("POST", "/core/v4/reset", J{"Username": "deleted-" + id, "Method": "email"})
		noMail(t, mails)
	})
	// A stored Reset of 1 without the password (from a version without reset
	// by email) does not count.
	t.Run("old setting", func(t *testing.T) {
		c, anon, mails, st := setup(t)
		exec(t, st, `UPDATE user_settings SET data=replace(data, '"_emailResetOptIn":true', '"_emailResetOptIn":false')`)
		if e := c.ok("GET", "/core/v4/settings", nil)["UserSettings"].(J)["Email"].(J); e["Reset"] != 0.0 {
			t.Fatalf("settings: %v", e)
		}
		anon.ok("POST", "/core/v4/reset", J{"Username": "alice", "Method": "email"})
		noMail(t, mails)
	})
	// A code is for the address it went to, and the password it replaces.
	t.Run("address changed", func(t *testing.T) {
		c, anon, mails, _ := setup(t)
		anon.ok("POST", "/core/v4/reset", J{"Username": "alice", "Method": "email"})
		code := resetCode(t, mails)
		c.ok("PUT", "/core/v4/settings/email", merge(J{"Email": "alice@new.test"}, c.proof("correct horse")))
		c.ok("POST", "/core/v4/verify/send", J{"Type": "recovery_email"})
		token := verifyLink.FindStringSubmatch(mails.next(t).body)[1]
		anon.ok("POST", "/core/v4/verify/validate", J{"JWT": token})
		anon.refused("GET", "/core/v4/reset/alice/"+code, nil, 422, 2001)
	})
	t.Run("turned off and on", func(t *testing.T) {
		c, anon, mails, _ := setup(t)
		anon.ok("POST", "/core/v4/reset", J{"Username": "alice", "Method": "email"})
		code := resetCode(t, mails)
		c.ok("PUT", "/core/v4/settings/email/reset", J{"Reset": 0})
		c.ok("PUT", "/core/v4/settings/email/reset", merge(J{"Reset": 1}, c.proof("correct horse")))
		anon.refused("GET", "/core/v4/reset/alice/"+code, nil, 422, 2001)
	})
	// An account's own limit, shared by its names, answers like any other
	// name: only the client address's limit says it is used up.
	t.Run("account limit hides", func(t *testing.T) {
		_, anon, mails, _ := setup(t)
		for range 3 {
			anon.ok("POST", "/core/v4/reset", J{"Username": "alice", "Method": "email"})
			mails.next(t)
		}
		anon.ok("POST", "/core/v4/reset", J{"Username": "alice@example.test", "Method": "email"})
		noMail(t, mails)
	})
	// Parallel guesses get no more than five tries.
	t.Run("parallel guesses", func(t *testing.T) {
		_, anon, mails, _ := setup(t)
		anon.ok("POST", "/core/v4/reset", J{"Username": "alice", "Method": "email"})
		code := resetCode(t, mails)
		var wg sync.WaitGroup
		for range 20 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				anon.call("GET", "/core/v4/reset/alice/99999999", nil)
			}()
		}
		wg.Wait()
		if status, _ := anon.call("GET", "/core/v4/reset/alice/"+code, nil); status == 200 {
			t.Fatal("the right code worked after twenty wrong ones")
		}
	})
}
