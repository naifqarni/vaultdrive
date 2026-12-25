package server_test

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// rcUser makes an account with the password "correct horse" on alice's
// server and signs it in.
func rcUser(t *testing.T, st *store.Store, alice *client, name string) *client {
	t.Helper()
	if _, err := account.Create(st, account.Params{Name: name, Email: name + "@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	c := alice.as("", "")
	if status, res := c.login(name, "correct horse"); status != 200 {
		t.Fatalf("login %s: %v", name, res)
	}
	return c
}

// rcPublicKey is the primary public key of an address, as the clients get
// it to encrypt to.
func rcPublicKey(t *testing.T, c *client, email string) *crypto.KeyRing {
	t.Helper()
	keys := c.ok("GET", "/core/v4/keys/all?Email="+email, nil)["Address"].(J)["Keys"].([]any)
	k, err := crypto.NewKeyFromArmored(keys[0].(J)["PublicKey"].(string))
	if err != nil {
		t.Fatal(err)
	}
	kr, _ := crypto.NewKeyRing(k)
	return kr
}

// rcAddressKey unlocks the signed-in user's primary address key with their
// password, and returns it with its ID.
func rcAddressKey(t *testing.T, c *client, password string) (*crypto.KeyRing, string) {
	t.Helper()
	userKey, err := c.unlockUserKey(password)
	if err != nil {
		t.Fatal(err)
	}
	userKR, _ := crypto.NewKeyRing(userKey)
	for _, k := range c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["Keys"].([]any) {
		kj := k.(J)
		if kj["Primary"] != 1.0 {
			continue
		}
		locked, err := crypto.NewKeyFromArmored(kj["PrivateKey"].(string))
		if err != nil {
			t.Fatal(err)
		}
		unlocked, err := locked.Unlock([]byte(decryptToken(t, kj["Token"].(string), userKR)))
		if err != nil {
			t.Fatal(err)
		}
		kr, _ := crypto.NewKeyRing(unlocked)
		return kr, kj["ID"].(string)
	}
	t.Fatal("no primary address key")
	return nil, ""
}

// rcPayload is what the owner's client sends to add contactEmail as a
// recovery contact (getAddDelegatedAccessPayload): a random token encrypted
// to the contact and signed by the owner, and the owner's user key locked
// with it. encryptTo is whose key the token goes to (the contact's, unless
// a test says otherwise).
func rcPayload(t *testing.T, owner *client, password, contactEmail, encryptTo string) (J, string) {
	t.Helper()
	raw := make([]byte, 32)
	rand.Read(raw)
	token := hex.EncodeToString(raw)
	signer, _ := rcAddressKey(t, owner, password)
	enc, err := rcPublicKey(t, owner, encryptTo).Encrypt(crypto.NewPlainMessageFromString(token), signer)
	if err != nil {
		t.Fatal(err)
	}
	encArm, _ := enc.GetArmored()
	userKey, err := owner.unlockUserKey(password)
	if err != nil {
		t.Fatal(err)
	}
	locked, err := userKey.Lock([]byte(token))
	if err != nil {
		t.Fatal(err)
	}
	lockedArm, _ := locked.Armor()
	keyID := owner.ok("GET", "/core/v4/users", nil)["User"].(J)["Keys"].([]any)[0].(J)["ID"].(string)
	return J{
		"Types": 2, "TargetEmail": contactEmail, "SourceAddressID": owner.primaryAddressID(),
		"UserKeys":     []J{{"UserKeyID": keyID, "PrivateKey": lockedArm}},
		"UserKeyToken": encArm, "TriggerDelay": 0,
	}, token
}

// rcMail waits for the next email whose subject contains want, skipping
// others (notices are sent in the background, in no set order).
func rcMail(t *testing.T, mails fakeMailer, to, want string) sentMail {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case m := <-mails:
			if m.to == to && strings.Contains(m.subject, want) {
				return m
			}
		case <-deadline:
			t.Fatalf("no email to %s about %q", to, want)
			return sentMail{}
		}
	}
}

// rcResetAlice resets alice's password by email to "new password" and
// signs her in again; it returns the reset info the page got.
func rcResetAlice(t *testing.T, alice *client, mails fakeMailer) J {
	t.Helper()
	anon := &client{t: t, base: alice.base}
	anon.ok("POST", "/core/v4/reset", J{"Username": "alice", "Method": "email"})
	code := resetCode(t, mails)
	info := anon.ok("GET", "/core/v4/reset/alice/"+code, nil)
	body, _ := newResetKeys(t, anon, info, "new password")
	anon.ok("POST", "/core/v4/keys/reset", merge(body, J{"Username": "alice", "Token": code}))
	rcMail(t, mails, "alice@recovery.test", "password was reset")
	if status, res := alice.login("alice", "new password"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	info["KeySalt"] = body["KeySalt"]
	return info
}

// The whole recovery: alice adds bob, resets her password by email (the
// reset page lists bob), asks bob for help, bob approves by re-encrypting
// the token to alice's new key, and alice's client unlocks her old key with
// it and reactivates it. Each side gets only its part, and nobody else any.
func TestRecoveryContacts(t *testing.T) {
	mails := make(fakeMailer, 64)
	alice, st := newAliceWith(t, server.Config{Mailer: mails, Domain: "example.test", BrandName: "Vault", EmailReset: true})
	bob, eve := rcUser(t, st, alice, "bob"), rcUser(t, st, alice, "eve")
	resetReady(t, alice, mails)
	oldUser := alice.ok("GET", "/core/v4/users", nil)["User"].(J)["Keys"].([]any)[0].(J)
	oldAddrKeyID := alice.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["Keys"].([]any)[0].(J)["ID"].(string)
	bobCursor := bob.ok("GET", "/core/v6/events/latest", nil)["EventID"].(string)

	// Not without the password, never emergency access, only accounts of
	// this server other than alice, with the token encrypted to them.
	payload, token := rcPayload(t, alice, "correct horse", "bob@example.test", "bob@example.test")
	alice.ok("PUT", "/core/v4/users/lock", nil)
	alice.refused("POST", "/account/v1/access", payload, 403, 9101)
	alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
	for _, types := range []int{1, 3, 5} {
		alice.refused("POST", "/account/v1/access", merge(payload, J{"Types": types}), 422, 2011)
	}
	alice.refused("POST", "/account/v1/access", merge(payload, J{"TriggerDelay": 86400}), 422, 2011)
	alice.refused("POST", "/account/v1/access", merge(payload, J{"TargetEmail": "alice@example.test"}), 422, 2011)
	alice.refused("POST", "/account/v1/access", merge(payload, J{"TargetEmail": "nobody@example.test"}), 422, 2501)
	toEve, _ := rcPayload(t, alice, "correct horse", "bob@example.test", "eve@example.test")
	alice.refused("POST", "/account/v1/access", toEve, 422, 2001)
	alice.refused("POST", "/account/v1/access", merge(payload, J{"UserKeyToken": "not a message"}), 422, 2001)
	_, otherKey := lockedKey(t, "alice@example.test", []byte(token))
	alice.refused("POST", "/account/v1/access", merge(payload, J{"UserKeys": []J{{"UserKeyID": oldUser["ID"], "PrivateKey": otherKey}}}), 422, 2001)

	added := alice.ok("POST", "/account/v1/access", payload)["DelegatedAccess"].(J)
	id := added["DelegatedAccessID"].(string)
	if added["State"] != 1.0 || added["Types"] != 2.0 || added["TargetEmail"] != "bob@example.test" || added["RecoveryToken"] != nil {
		t.Fatalf("added: %v", added)
	}
	alice.refused("POST", "/account/v1/access", payload, 422, 2500)
	rcMail(t, mails, "alice@recovery.test", "bob@example.test is now your Vault recovery contact")

	// Each side sees its own view; eve sees nothing.
	if l := alice.ok("GET", "/account/v1/access/outgoing", nil)["DelegatedAccesses"].([]any); len(l) != 1 {
		t.Fatalf("outgoing: %v", l)
	}
	in := bob.ok("GET", "/account/v1/access/incoming", nil)["DelegatedAccesses"].([]any)
	if len(in) != 1 || in[0].(J)["SourceEmail"] != "alice@example.test" || in[0].(J)["TargetAddressID"] != bob.primaryAddressID() {
		t.Fatalf("incoming: %v", in)
	}
	if l := eve.ok("GET", "/account/v1/access/incoming", nil)["DelegatedAccesses"].([]any); len(l) != 0 {
		t.Fatalf("eve's incoming: %v", l)
	}
	bob.ok("GET", "/account/v1/access/incoming/"+id, nil)
	alice.ok("GET", "/account/v1/access/outgoing/"+id, nil)
	bob.refused("GET", "/account/v1/access/outgoing/"+id, nil, 422, 2501)
	alice.refused("GET", "/account/v1/access/incoming/"+id, nil, 422, 2501)
	eve.refused("GET", "/account/v1/access/incoming/"+id, nil, 422, 2501)
	// Bob's event loop hears of it.
	ev := bob.ok("GET", "/core/v6/events/"+bobCursor, nil)
	if l, _ := ev["IncomingDelegatedAccess"].([]any); len(l) != 1 || l[0].(J)["ID"] != id || l[0].(J)["Action"] != 2.0 {
		t.Fatalf("bob's events: %v", ev)
	}

	// Nothing to help with before a reset.
	alice.refused("PUT", "/account/v1/access/"+id+"/recover", nil, 422, 2011)
	bob.refused("GET", "/account/v1/access/"+id+"/token", nil, 422, 2011)
	alice.refused("GET", "/account/v1/access/"+id+"/keys", nil, 422, 2011)

	// The reset page offers bob.
	info := rcResetAlice(t, alice, mails)
	if l := info["DelegatedAccesses"].([]any); len(l) != 1 || l[0].(J)["TargetEmail"] != "bob@example.test" || l[0].(J)["Types"] != 2.0 {
		t.Fatalf("reset info: %v", info["DelegatedAccesses"])
	}

	asked := alice.ok("PUT", "/account/v1/access/"+id+"/recover", nil)["DelegatedAccess"].(J)
	if asked["State"] != 3.0 || asked["RecoverableTime"] == nil {
		t.Fatalf("asked: %v", asked)
	}
	rcMail(t, mails, "alice@recovery.test", "You asked bob@example.test")
	alice.ok("PUT", "/account/v1/access/"+id+"/recover", nil)

	// Nobody but bob gets the token, nobody but alice the keys.
	eve.refused("GET", "/account/v1/access/"+id+"/token", nil, 422, 2501)
	eve.refused("GET", "/account/v1/access/"+id+"/keys", nil, 422, 2501)
	eve.refused("PUT", "/account/v1/access/"+id+"/token", J{"RecoveryToken": "x"}, 422, 2501)
	bob.refused("GET", "/account/v1/access/"+id+"/keys", nil, 422, 2501)
	alice.refused("GET", "/account/v1/access/"+id+"/token", nil, 422, 2501)
	alice.refused("PUT", "/account/v1/access/"+id+"/token", J{"RecoveryToken": "x"}, 422, 2501)
	alice.refused("GET", "/account/v1/access/"+id+"/keys", nil, 422, 2011)
	// Emergency sign-in stays refused.
	bob.refused("POST", "/account/v1/access/"+id+"/auth", nil, 422, 2011)
	bob.refused("PUT", "/account/v1/access/"+id+"/trigger", nil, 422, 2011)

	// Bob opens the token and re-encrypts it to alice's new key, with the
	// original signature.
	bobKR, _ := rcAddressKey(t, bob, "correct horse")
	got := decryptToken(t, bob.ok("GET", "/account/v1/access/"+id+"/token", nil)["UserKeyToken"].(string), bobKR)
	if got != token {
		t.Fatal("bob's token")
	}
	toBob, _ := rcPublicKey(t, bob, "bob@example.test").Encrypt(crypto.NewPlainMessageFromString(token), nil)
	toBobArm, _ := toBob.GetArmored()
	bob.refused("PUT", "/account/v1/access/"+id+"/token", J{"RecoveryToken": toBobArm}, 422, 2001)
	toAlice, _ := rcPublicKey(t, bob, "alice@example.test").Encrypt(crypto.NewPlainMessageFromString(token), nil)
	toAliceArm, _ := toAlice.GetArmored()
	approved := bob.ok("PUT", "/account/v1/access/"+id+"/token", J{"RecoveryToken": toAliceArm})["DelegatedAccess"].(J)
	if approved["RecoveryToken"] != "sent" || approved["State"] != 3.0 {
		t.Fatalf("approved: %v", approved)
	}
	bob.refused("PUT", "/account/v1/access/"+id+"/token", J{"RecoveryToken": toAliceArm}, 422, 2011)
	rcMail(t, mails, "alice@recovery.test", "bob@example.test approved")
	if out := alice.ok("GET", "/account/v1/access/outgoing/"+id, nil)["DelegatedAccess"].(J); out["RecoveryToken"] != toAliceArm {
		t.Fatalf("alice's view: %v", out)
	}

	// Alice's client opens her old key and reactivates it.
	keys := alice.ok("GET", "/account/v1/access/"+id+"/keys", nil)
	if keys["SignatureAddressKeyID"] != oldAddrKeyID {
		t.Fatalf("keys: %v", keys)
	}
	aliceKR, _ := rcAddressKey(t, alice, "new password")
	recovered := decryptToken(t, keys["RecoveryToken"].(string), aliceKR)
	copyJ := keys["UserKeys"].([]any)[0].(J)
	locked, err := crypto.NewKeyFromArmored(copyJ["PrivateKey"].(string))
	if err != nil {
		t.Fatal(err)
	}
	oldKey, err := locked.Unlock([]byte(recovered))
	if err != nil || copyJ["UserKeyID"] != oldUser["ID"] {
		t.Fatalf("unlock the copy: %v", err)
	}
	rcReactivate(t, alice, info, oldUser["ID"].(string), oldKey)
	if ks := alice.ok("GET", "/core/v4/users", nil)["User"].(J)["Keys"].([]any); len(ks) != 2 || ks[1].(J)["Active"] != 1.0 {
		t.Fatalf("user keys: %v", ks)
	}

	// The client renews the access, which ends the request.
	renewed, _ := rcPayload(t, alice, "new password", "bob@example.test", "bob@example.test")
	alice.refused("PUT", "/account/v1/access/"+id, merge(renewed, J{"TargetEmail": "eve@example.test"}), 422, 2001)
	alice.refused("PUT", "/account/v1/access/"+id, merge(renewed, J{"Types": 1}), 422, 2011)
	bob.refused("PUT", "/account/v1/access/"+id, renewed, 422, 2501)
	if r := alice.ok("PUT", "/account/v1/access/"+id, renewed)["DelegatedAccess"].(J); r["State"] != 1.0 || r["RecoveryToken"] != nil {
		t.Fatalf("renewed: %v", r)
	}
	bob.refused("GET", "/account/v1/access/"+id+"/token", nil, 422, 2011)

	// Asked and declined: back to enabled.
	if r := bob.ok("PUT", "/account/v1/access/"+id+"/reset", nil)["IncomingDelegatedAccess"].(J); r["State"] != 1.0 {
		t.Fatalf("reset: %v", r)
	}
	if r := alice.ok("PUT", "/account/v1/access/"+id+"/reset", nil)["OutgoingDelegatedAccess"].(J); r["State"] != 1.0 {
		t.Fatalf("reset: %v", r)
	}

	// Each step is in the audit log.
	for _, action := range []string{"account.recovery_contact_add", "account.recovery_contact_request",
		"account.recovery_contact_approve", "account.recovery_contact_recover"} {
		var n int
		if err := st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM audit_events WHERE action=? AND target=?`, action, id).Scan(&n); err != nil || n == 0 {
			t.Errorf("%s not audited: %v", action, err)
		}
	}

	// Bob stops being her contact; alice is told, and he can no longer help.
	eve.refused("PUT", "/account/v1/access/"+id+"/delete", J{"Types": 2}, 422, 2501)
	bob.refused("PUT", "/account/v1/access/"+id+"/delete", J{"Types": 1}, 422, 2001)
	bob.ok("PUT", "/account/v1/access/"+id+"/delete", J{"Types": 2})
	rcMail(t, mails, "alice@recovery.test", "bob@example.test is no longer your Vault recovery contact")
	if l := alice.ok("GET", "/account/v1/access/outgoing", nil)["DelegatedAccesses"].([]any); len(l) != 0 {
		t.Fatalf("outgoing after removal: %v", l)
	}
	bob.refused("PUT", "/account/v1/access/"+id+"/token", J{"RecoveryToken": toAliceArm}, 422, 2501)
	var n int
	st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM audit_events WHERE action='account.recovery_contact_remove' AND target=?`, id).Scan(&n)
	if n != 1 {
		t.Error("removal not audited")
	}
}

// rcReactivate does what the web client's reactivateKeysThunk does with a
// recovered user key: lock it with the current password and send it with
// the address's new signed key list (as in TestReactivateOldKeysAfterReset).
func rcReactivate(t *testing.T, c *client, info J, keyID string, oldKey *crypto.Key) {
	t.Helper()
	newSalt, _ := base64.StdEncoding.DecodeString(info["KeySalt"].(string))
	newPass, _ := account.KeyPassphrase([]byte("new password"), newSalt)
	relocked, err := oldKey.Lock(newPass)
	if err != nil {
		t.Fatal(err)
	}
	arm, _ := relocked.Armor()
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
	var fingerprints []string
	for _, k := range addr["Keys"].([]any) {
		kj := k.(J)
		primary := int(kj["Primary"].(float64))
		entries = append(entries, sklEntry{kj["PublicKey"].(string), primary, 3})
		if primary == 1 {
			signer = unlocked[kj["ID"].(string)]
		} else {
			pub, _ := crypto.NewKeyFromArmored(kj["PublicKey"].(string))
			fingerprints = append(fingerprints, pub.GetFingerprint())
		}
	}
	skl := signedKeyListOf(t, entries, v3Key(t, signer))
	c.ok("PUT", "/core/v4/users/unlock", c.proof("new password"))
	c.ok("PUT", "/core/v4/keys/user/"+keyID, J{"PrivateKey": arm, "AddressKeyFingerprints": fingerprints, "SignedKeyLists": J{addrID: skl}})
}

// Who can't have recovery contacts, or have whom.
func TestRecoveryContactsRefusals(t *testing.T) {
	t.Run("organization", func(t *testing.T) {
		alice, _, carol, mallory, st, _ := newOrgWithMembers(t)
		// Mallory is outside alice's organization.
		outside, _ := rcPayload(t, alice, "correct horse", "mallory@example.test", "mallory@example.test")
		alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
		alice.refused("POST", "/account/v1/access", outside, 422, 2011)
		inside, _ := rcPayload(t, alice, "correct horse", "carol@example.test", "carol@example.test")
		// Nor a member whose organization manages their keys, with the
		// answer any other unreachable account gets.
		if _, err := st.SystemQ("test").Exec(`UPDATE org_members SET private=0 WHERE id='m-carol'`); err != nil {
			t.Fatal(err)
		}
		alice.refused("POST", "/account/v1/access", inside, 422, 2501)
		if _, err := st.SystemQ("test").Exec(`UPDATE org_members SET private=1 WHERE id='m-carol'`); err != nil {
			t.Fatal(err)
		}
		id := alice.ok("POST", "/account/v1/access", inside)["DelegatedAccess"].(J)["DelegatedAccessID"].(string)
		// Mallory, the third account, can't read or change it.
		for _, r := range []struct{ method, path string }{
			{"GET", "/account/v1/access/incoming/" + id}, {"GET", "/account/v1/access/outgoing/" + id},
			{"GET", "/account/v1/access/" + id + "/keys"}, {"GET", "/account/v1/access/" + id + "/token"},
			{"PUT", "/account/v1/access/" + id + "/reset"}, {"PUT", "/account/v1/access/" + id + "/recover"},
		} {
			mallory.refused(r.method, r.path, nil, 422, 2501)
		}
		// A member the organization manages has none.
		carolPayload, _ := rcPayload(t, carol, "correct horse", "alice@example.test", "alice@example.test")
		carol.ok("PUT", "/core/v4/users/unlock", carol.proof("correct horse"))
		if _, err := st.SystemQ("test").Exec(`UPDATE org_members SET private=0 WHERE id='m-carol'`); err != nil {
			t.Fatal(err)
		}
		carol.refused("POST", "/account/v1/access", carolPayload, 422, 2011)
		// Nor an account that signs in through single sign-on.
		if _, err := st.SystemQ("test").Exec(`UPDATE org_members SET private=1 WHERE id='m-carol'`); err != nil {
			t.Fatal(err)
		}
		if _, err := st.SystemQ("test").Exec(`UPDATE users SET sso=1 WHERE name='carol'`); err != nil {
			t.Fatal(err)
		}
		carol.refused("POST", "/account/v1/access", carolPayload, 422, 2011)
	})

	t.Run("limit and deletion", func(t *testing.T) {
		alice, st := newAlice(t)
		alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
		for i := range 6 {
			name := "contact" + string(rune('a'+i))
			rcUser(t, st, alice, name)
			p, _ := rcPayload(t, alice, "correct horse", name+"@example.test", name+"@example.test")
			if i < 5 {
				alice.ok("POST", "/account/v1/access", p)
			} else {
				alice.refused("POST", "/account/v1/access", p, 422, 2011)
			}
		}
		// Deleting a contact's account removes the access.
		if err := server.DeleteUser(st, "contacta"); err != nil {
			t.Fatal(err)
		}
		if l := alice.ok("GET", "/account/v1/access/outgoing", nil)["DelegatedAccesses"].([]any); len(l) != 4 {
			t.Fatalf("after deleting a contact: %d", len(l))
		}
		// And deleting the owner's removes it from the contacts' lists.
		contact := alice.as("", "")
		contact.login("contactb", "correct horse")
		if l := contact.ok("GET", "/account/v1/access/incoming", nil)["DelegatedAccesses"].([]any); len(l) != 1 {
			t.Fatalf("incoming: %v", l)
		}
		if err := server.DeleteUser(st, "alice"); err != nil {
			t.Fatal(err)
		}
		if l := contact.ok("GET", "/account/v1/access/incoming", nil)["DelegatedAccesses"].([]any); len(l) != 0 {
			t.Fatalf("incoming after deleting the owner: %v", l)
		}
	})
}

// rcAudited counts the audit rows of an action on an access.
func rcAudited(t *testing.T, st *store.Store, action, id string) int {
	t.Helper()
	var n int
	if err := st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM audit_events WHERE action=? AND target=?`, action, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// What a stolen session, or another account, can't do with an access: store
// the owner's password-locked key as a copy, end a request for help while
// old keys are still locked, renew it unseen, look up addresses through it,
// read it as an administrator; and a later password reset drops any
// approval given before.
func TestRecoveryContactHardening(t *testing.T) {
	mails := make(fakeMailer, 64)
	alice, st := newAliceWith(t, server.Config{Mailer: mails, Domain: "example.test", BrandName: "Vault", EmailReset: true})
	bob := rcUser(t, st, alice, "bob")
	resetReady(t, alice, mails)
	alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))

	// The stored key, locked with the password, is no copy.
	payload, _ := rcPayload(t, alice, "correct horse", "bob@example.test", "bob@example.test")
	stored := alice.ok("GET", "/core/v4/users", nil)["User"].(J)["Keys"].([]any)[0].(J)
	asStored := merge(payload, J{"UserKeys": []J{{"UserKeyID": stored["ID"], "PrivateKey": stored["PrivateKey"]}}})
	alice.refused("POST", "/account/v1/access", asStored, 422, 2001)
	id := alice.ok("POST", "/account/v1/access", payload)["DelegatedAccess"].(J)["DelegatedAccessID"].(string)
	rcMail(t, mails, "alice@recovery.test", "is now your Vault recovery contact")
	alice.refused("PUT", "/account/v1/access/"+id, asStored, 422, 2001)

	// Renewing names the contact the access has: any other address, on
	// this server or not, gets the same answer.
	for _, email := range []string{"nobody@example.test", "alice@example.test", "", "bob@elsewhere.test"} {
		alice.refused("PUT", "/account/v1/access/"+id, merge(payload, J{"TargetEmail": email}), 422, 2001)
	}

	// A session an administrator opened as bob finds no access.
	if _, err := st.SystemQ("test").Exec(`UPDATE session_info SET by_admin=1 WHERE uid=?`, bob.uid); err != nil {
		t.Fatal(err)
	}
	bob.refused("GET", "/account/v1/access/incoming/"+id, nil, 422, 2501)
	bob.refused("GET", "/account/v1/access/outgoing/"+id, nil, 422, 2501)
	if _, err := st.SystemQ("test").Exec(`UPDATE session_info SET by_admin=0 WHERE uid=?`, bob.uid); err != nil {
		t.Fatal(err)
	}
	bob.ok("GET", "/account/v1/access/incoming/"+id, nil)

	// While alice's old key is locked, a pending request can't be ended
	// by renewing: only by calling it off, which is audited.
	rcResetAlice(t, alice, mails)
	alice.ok("PUT", "/account/v1/access/"+id+"/recover", nil)
	rcMail(t, mails, "alice@recovery.test", "You asked bob@example.test")
	renewed, _ := rcPayload(t, alice, "new password", "bob@example.test", "bob@example.test")
	alice.refused("PUT", "/account/v1/access/"+id, renewed, 422, 2011)

	// Bob approves; a second reset drops the approval and the request.
	bobKR, _ := rcAddressKey(t, bob, "correct horse")
	token := decryptToken(t, bob.ok("GET", "/account/v1/access/"+id+"/token", nil)["UserKeyToken"].(string), bobKR)
	toAlice, _ := rcPublicKey(t, bob, "alice@example.test").Encrypt(crypto.NewPlainMessageFromString(token), nil)
	toAliceArm, _ := toAlice.GetArmored()
	bob.ok("PUT", "/account/v1/access/"+id+"/token", J{"RecoveryToken": toAliceArm})
	rcMail(t, mails, "alice@recovery.test", "bob@example.test approved")
	rcResetAlice(t, alice, mails)
	if out := alice.ok("GET", "/account/v1/access/outgoing/"+id, nil)["DelegatedAccess"].(J); out["State"] != 1.0 || out["RecoveryToken"] != nil {
		t.Fatalf("after a second reset: %v", out)
	}
	alice.refused("GET", "/account/v1/access/"+id+"/keys", nil, 422, 2011)
	bob.refused("GET", "/account/v1/access/"+id+"/token", nil, 422, 2011)

	alice.ok("PUT", "/account/v1/access/"+id+"/recover", nil)
	alice.ok("PUT", "/account/v1/access/"+id+"/reset", nil)
	if n := rcAudited(t, st, "account.recovery_contact_reset", id); n != 1 {
		t.Fatalf("reset audit rows: %d", n)
	}
	// A reset with nothing to call off isn't audited again.
	alice.ok("PUT", "/account/v1/access/"+id+"/reset", nil)
	if n := rcAudited(t, st, "account.recovery_contact_reset", id); n != 1 {
		t.Fatalf("reset audit rows: %d", n)
	}

	// Renewing is audited and told to alice.
	renewed, _ = rcPayload(t, alice, "new password", "bob@example.test", "bob@example.test")
	alice.ok("PUT", "/account/v1/access/"+id, renewed)
	if n := rcAudited(t, st, "account.recovery_contact_update", id); n != 1 {
		t.Fatalf("update audit rows: %d", n)
	}
	rcMail(t, mails, "alice@recovery.test", "recovery contact bob@example.test was renewed")
}

// Adding contacts is limited per owner, so it can't be used to look up
// addresses one after another.
func TestRecoveryContactAddLimit(t *testing.T) {
	alice, _ := newAlice(t)
	alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
	payload, _ := rcPayload(t, alice, "correct horse", "nobody@example.test", "alice@example.test")
	for range 10 {
		alice.refused("POST", "/account/v1/access", payload, 422, 2501)
	}
	alice.refused("POST", "/account/v1/access", payload, 422, 2028)
}
