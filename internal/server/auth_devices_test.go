package server_test

import (
	"crypto/rand"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/ProtonMail/gopenpgp/v2/crypto"
	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// newSSOAlice is alice as the administrator of an organization with a key,
// marked as an account that signs in through an identity provider.
func newSSOAlice(t *testing.T) (*client, *store.Store) {
	t.Helper()
	return newSSOAliceWith(t, server.Config{})
}

func newSSOAliceWith(t *testing.T, cfg server.Config) (*client, *store.Store) {
	t.Helper()
	alice, st := newAliceWith(t, cfg)
	aliceKey, err := alice.unlockUserKey("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	aliceKR, _ := crypto.NewKeyRing(aliceKey)
	orgToken := randomToken()
	_, orgArm := lockedKey(t, "org", orgToken)
	tokenArm, tokenSig := encryptSigned(t, aliceKR, aliceKR, orgToken)
	alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
	alice.ok("POST", "/core/v4/organizations/keys", J{"PrivateKey": orgArm, "Signature": tokenSig, "Token": tokenArm, "Members": []J{},
		"AdminInvitations": []J{}, "AdminActivations": []J{}, "GroupAddressKeyTokens": []J{}, "IsKeyReset": false})
	if _, err := st.SystemQ("test").Exec(`UPDATE users SET sso=1 WHERE name='alice'`); err != nil {
		t.Fatal(err)
	}
	return alice, st
}

// anotherSession is a second browser of alice. She has no password to sign
// in with once she is a single sign-on account, so the mark comes off for
// the moment it takes.
func anotherSession(t *testing.T, st *store.Store, alice *client) *client {
	t.Helper()
	other := &client{t: t, base: alice.base}
	if _, err := st.SystemQ("test").Exec(`UPDATE users SET sso=0 WHERE name='alice'`); err != nil {
		t.Fatal(err)
	}
	if status, _ := other.login("alice", "correct horse"); status != 200 {
		t.Fatal("second session")
	}
	if _, err := st.SystemQ("test").Exec(`UPDATE users SET sso=1 WHERE name='alice'`); err != nil {
		t.Fatal(err)
	}
	return other
}

func deviceStates(t *testing.T, c *client) map[string]float64 {
	t.Helper()
	out := map[string]float64{}
	for _, d := range c.ok("GET", "/auth/v4/devices", nil)["AuthDevices"].([]any) {
		out[d.(J)["ID"].(string)] = d.(J)["State"].(float64)
	}
	return out
}

// Device sign-in is only for accounts that use single sign-on.
func TestAuthDevicesNeedSSO(t *testing.T) {
	alice, _ := newAlice(t)
	alice.refused("POST", "/auth/v4/devices", J{"Name": "Firefox, Linux", "ConfirmationCodeVersion": 1}, 422, 2011)
	if ds := alice.ok("GET", "/auth/v4/devices", nil)["AuthDevices"].([]any); len(ds) != 0 {
		t.Fatalf("devices: %v", ds)
	}
	alice.refused("POST", "/auth/v4/devices/nope/associate", J{"DeviceToken": "x"}, 422, 10300)
	alice.refused("DELETE", "/auth/v4/devices/nope", nil, 422, 10300)
	if u := alice.ok("GET", "/core/v4/users", nil)["User"].(J)["Flags"].(J); u["sso"] != false || u["has-temporary-password"] != false {
		t.Fatalf("flags: %v", u)
	}
}

// A second browser is activated by the first, with the member's own keys.
func TestAuthDeviceActivatedByAnotherDevice(t *testing.T) {
	alice, st := newSSOAlice(t)
	if alice.ok("GET", "/core/v4/users", nil)["User"].(J)["Flags"].(J)["sso"] != true {
		t.Fatal("the account is not marked as single sign-on")
	}
	alice.refused("POST", "/auth/v4/devices", J{"Name": " ", "ConfirmationCodeVersion": 1}, 422, 2001)
	alice.refused("POST", "/auth/v4/devices", J{"Name": "Firefox", "ConfirmationCodeVersion": 9}, 422, 2001)

	// The first browser: activated in place, as after typing the backup password.
	first := alice.ok("POST", "/auth/v4/devices", J{"Name": "Firefox, Linux", "ActivationToken": "pgp-message-1", "ConfirmationCodeVersion": 1})["AuthDevice"].(J)
	id1, token1 := first["ID"].(string), first["DeviceToken"].(string)
	if first["State"] != float64(2) || token1 == "" || first["ActivationToken"] != "pgp-message-1" || first["ActivationAddressID"] != alice.primaryAddressID() {
		t.Fatalf("new device: %v", first)
	}
	alice.refused("POST", "/auth/v4/devices/"+id1+"/associate", J{"DeviceToken": "wrong"}, 422, 10302)
	alice.refused("POST", "/auth/v4/devices/"+id1+"/associate", J{"DeviceToken": token1}, 422, 10301)
	alice.refused("POST", "/auth/v4/devices/"+id1, J{"EncryptedSecret": ""}, 422, 2000)
	alice.ok("POST", "/auth/v4/devices/"+id1, J{"EncryptedSecret": "ciphertext-1"})
	got := alice.ok("POST", "/auth/v4/devices/"+id1+"/associate", J{"DeviceToken": token1})["AuthDevice"].(J)
	if got["ID"] != id1 || got["EncryptedSecret"] != "ciphertext-1" {
		t.Fatalf("associate: %v", got)
	}
	shown := alice.ok("GET", "/auth/v4/devices/"+id1, nil)["AuthDevice"].(J)
	if shown["State"] != float64(1) || shown["DeviceToken"] != "" || shown["ActivationToken"] != nil || shown["ActivateTime"] == nil {
		t.Fatalf("active device: %v", shown)
	}

	// A second browser waits; the first one sees it and lets it in.
	other := anotherSession(t, st, alice)
	second := other.ok("POST", "/auth/v4/devices", J{"Name": "Safari, macOS", "ActivationToken": "pgp-message-2", "ConfirmationCodeVersion": 2})["AuthDevice"].(J)
	id2, token2 := second["ID"].(string), second["DeviceToken"].(string)
	other.refused("POST", "/auth/v4/devices/"+id2+"/associate", J{"DeviceToken": token2}, 422, 10301)
	var pending J
	for _, d := range alice.ok("GET", "/auth/v4/devices", nil)["AuthDevices"].([]any) {
		if d.(J)["ID"] == id2 {
			pending = d.(J)
		}
	}
	if pending["ActivationToken"] != "pgp-message-2" || pending["ConfirmationCodeVersion"] != float64(2) || pending["Name"] != "Safari, macOS" {
		t.Fatalf("pending device as the first one sees it: %v", pending)
	}
	alice.ok("POST", "/auth/v4/devices/"+id2, J{"EncryptedSecret": "ciphertext-2"})
	if got := other.ok("POST", "/auth/v4/devices/"+id2+"/associate", J{"DeviceToken": token2})["AuthDevice"].(J); got["EncryptedSecret"] != "ciphertext-2" {
		t.Fatalf("associate after approval: %v", got)
	}

	// Rejecting a device takes its ciphertext away for good.
	alice.ok("PUT", "/auth/v4/devices/"+id2+"/reject", nil)
	other.refused("POST", "/auth/v4/devices/"+id2+"/associate", J{"DeviceToken": token2}, 422, 10303)
	other.refused("POST", "/auth/v4/devices/"+id2, J{"EncryptedSecret": "again"}, 422, 10303)
	if st := deviceStates(t, alice); st[id1] != 1 || st[id2] != 4 {
		t.Fatalf("states: %v", st)
	}

	// "Sign out the other devices" keeps the one this session uses.
	alice.ok("DELETE", "/auth/v4/devices", nil)
	if st := deviceStates(t, alice); len(st) != 1 || st[id1] != 1 {
		t.Fatalf("after removing the others: %v", st)
	}
	alice.ok("DELETE", "/auth/v4/devices/"+id1, nil)
	alice.refused("GET", "/auth/v4/devices/"+id1, nil, 422, 10300)

	// Another account cannot touch a device by its ID.
	third := alice.ok("POST", "/auth/v4/devices", J{"Name": "Chrome", "ActivationToken": "pgp-message-3", "ConfirmationCodeVersion": 1})["AuthDevice"].(J)
	if _, err := account.Create(st, account.Params{Name: "mallory", Email: "mallory@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	mallory := &client{t: t, base: alice.base}
	mallory.login("mallory", "correct horse")
	id3 := third["ID"].(string)
	mallory.refused("POST", "/auth/v4/devices/"+id3, J{"EncryptedSecret": "x"}, 422, 10300)
	mallory.refused("POST", "/auth/v4/devices/"+id3+"/associate", J{"DeviceToken": third["DeviceToken"]}, 422, 10300)
	mallory.refused("PUT", "/auth/v4/devices/"+id3+"/reject", nil, 422, 10300)
	mallory.refused("PUT", "/auth/v4/devices/"+id3+"/admin", nil, 422, 10300)
	mallory.refused("DELETE", "/auth/v4/devices/"+id3, nil, 422, 10300)
	mallory.refused("GET", "/core/v4/members/devices/"+id3, nil, 422, 10300)
}

// An administrator lets a member's device in by locking the member's keys
// under a new passphrase; the member then chooses a new backup password.
func TestAuthDeviceApprovedByAdmin(t *testing.T) {
	mails := make(fakeMailer, 4)
	alice, st := newSSOAliceWith(t, server.Config{Mailer: mails, Domain: "vault.test", BrandName: "Vault"})
	memberID := alice.ok("GET", "/core/v4/members/me", nil)["Member"].(J)["ID"].(string)
	user := alice.ok("GET", "/core/v4/users", nil)["User"].(J)
	keyID := user["Keys"].([]any)[0].(J)["ID"].(string)

	// The new browser asks an administrator.
	browser := anotherSession(t, st, alice)
	dev := browser.ok("POST", "/auth/v4/devices", J{"Name": "Edge, \u202eWindows\r\nBcc: x\"", "ActivationToken": "pgp-message", "ConfirmationCodeVersion": 1})["AuthDevice"].(J)
	id, token := dev["ID"].(string), dev["DeviceToken"].(string)
	if p := alice.ok("GET", "/core/v4/members/devices/pending", nil)["MemberAuthDevices"].([]any); len(p) != 0 {
		t.Fatalf("pending before asking: %v", p)
	}
	browser.ok("PUT", "/auth/v4/devices/"+id+"/admin", nil)
	p := alice.ok("GET", "/core/v4/members/devices/pending", nil)["MemberAuthDevices"].([]any)
	if len(p) != 1 || p[0].(J)["ID"] != id || p[0].(J)["MemberID"] != memberID || p[0].(J)["State"] != float64(3) || p[0].(J)["ActivationToken"] != "pgp-message" {
		t.Fatalf("pending: %v", p)
	}
	if d := alice.ok("GET", "/core/v4/members/devices/"+id, nil)["MemberAuthDevice"].(J); d["MemberID"] != memberID {
		t.Fatalf("member device: %v", d)
	}

	// The administrator locks the user key under a new passphrase.
	unlocked, err := alice.unlockUserKey("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	pass := make([]byte, 32)
	rand.Read(pass)
	relocked, _ := unlocked.Lock([]byte(base64.StdEncoding.EncodeToString(pass)))
	arm, _ := relocked.Armor()
	reset := J{"AuthDeviceID": id, "EncryptedSecret": "admin-ciphertext", "UserKeys": []J{{"ID": keyID, "PrivateKey": arm}}}
	alice.refused("POST", "/core/v4/members/"+memberID+"/devices/reset", J{"AuthDeviceID": id, "EncryptedSecret": "x", "UserKeys": []J{}}, 422, 2000)
	alice.refused("POST", "/core/v4/members/"+memberID+"/devices/reset", merge(reset, J{"AuthDeviceID": "nope"}), 422, 10300)
	alice.refused("POST", "/core/v4/members/nope/devices/reset", reset, 422, 10300)
	// An address an administrator put first, or one on the server's own
	// domain (which receives no mail), does not keep the member from hearing
	// of it: every outside address of the member is written to.
	if _, err := st.DB.Exec(`INSERT INTO addresses(id,user_id,email,ord) SELECT 'extra1', id, 'admin-inbox@evil.test', 0 FROM users WHERE name='alice'`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO addresses(id,user_id,email,ord) SELECT 'extra2', id, 'alice@vault.test', -1 FROM users WHERE name='alice'`); err != nil {
		t.Fatal(err)
	}
	alice.ok("POST", "/core/v4/members/"+memberID+"/devices/reset", reset)

	// The reset gives the device the member's keys, so it is in the audit
	// log and the member is told by email, whoever asked for it.
	var target string
	if err := st.DB.QueryRow(`SELECT target FROM audit_events WHERE action='member.device_admin_reset'`).Scan(&target); err != nil || target != "id="+memberID+",device="+id {
		t.Fatalf("audit of the reset: %q %v", target, err)
	}
	sentTo := map[string]bool{}
	var m sentMail
	for range 2 {
		next := mails.next(t)
		sentTo[next.to] = true
		if next.to == "alice@example.test" {
			m = next
		}
	}
	if !sentTo["admin-inbox@evil.test"] || m.to != "alice@example.test" || !strings.Contains(m.subject, "new device") ||
		!strings.Contains(m.body, "Device name, as the device gave it: \"Edge, Windows Bcc: x\"\n") || !strings.Contains(m.body, "an administrator of your organization") {
		t.Fatalf("email to the member: %+v", m)
	}
	mails.none(t)

	// The administrator's own session was not the device's, so it ended:
	// every session but the new browser's holds the old passphrase.
	if status, _ := alice.call("GET", "/core/v4/users", nil); status != 401 {
		t.Fatalf("a session with the old passphrase is still signed in: %d", status)
	}
	got := browser.ok("POST", "/auth/v4/devices/"+id+"/associate", J{"DeviceToken": token})["AuthDevice"].(J)
	if got["EncryptedSecret"] != "admin-ciphertext" {
		t.Fatalf("associate: %v", got)
	}
	u := browser.ok("GET", "/core/v4/users", nil)["User"].(J)
	if u["Flags"].(J)["has-temporary-password"] != true || u["Keys"].([]any)[0].(J)["PrivateKey"] != arm {
		t.Fatalf("user after the reset: %v", u["Flags"])
	}

	// The member chooses a new backup password: no proof of an old one, the
	// verifier is not kept, and the device gets the new ciphertext.
	var before []byte
	st.SystemQ("test").QueryRow(`SELECT srp_verifier FROM users WHERE name='alice'`).Scan(&before)
	salt := make([]byte, 16)
	rand.Read(salt)
	newPass, _ := account.KeyPassphrase([]byte("backup password"), salt)
	again, _ := unlocked.Lock(newPass)
	againArm, _ := again.Armor()
	change := J{"KeySalt": base64.StdEncoding.EncodeToString(salt), "UserKeys": []J{{"ID": keyID, "PrivateKey": againArm}},
		"Auth": verifierFor(t, browser, "backup password")}
	browser.refused("PUT", "/core/v4/keys/private", change, 422, 2000) // no EncryptedSecret
	browser.ok("PUT", "/core/v4/keys/private", merge(change, J{"EncryptedSecret": "member-ciphertext"}))
	var after []byte
	st.SystemQ("test").QueryRow(`SELECT srp_verifier FROM users WHERE name='alice'`).Scan(&after)
	if string(before) != string(after) {
		t.Fatal("the backup password became a sign-in password")
	}
	got = browser.ok("POST", "/auth/v4/devices/"+id+"/associate", J{"DeviceToken": token})["AuthDevice"].(J)
	if got["EncryptedSecret"] != "member-ciphertext" {
		t.Fatalf("associate after the password change: %v", got)
	}
	if browser.ok("GET", "/core/v4/users", nil)["User"].(J)["Flags"].(J)["has-temporary-password"] != false {
		t.Fatal("still marked as having a temporary password")
	}
	if _, err := browser.unlockUserKey("backup password"); err != nil {
		t.Fatalf("unlock with the backup password: %v", err)
	}

	// An administrator can also refuse.
	next := browser.ok("POST", "/auth/v4/devices", J{"Name": "Tablet", "ActivationToken": "pgp-message", "ConfirmationCodeVersion": 1})["AuthDevice"].(J)
	browser.ok("PUT", "/auth/v4/devices/"+next["ID"].(string)+"/admin", nil)
	browser.ok("PUT", "/core/v4/members/"+memberID+"/devices/"+next["ID"].(string)+"/reject", nil)
	browser.refused("POST", "/auth/v4/devices/"+next["ID"].(string)+"/associate", J{"DeviceToken": next["DeviceToken"]}, 422, 10303)
	if p := browser.ok("GET", "/core/v4/members/devices/pending", nil)["MemberAuthDevices"].([]any); len(p) != 0 {
		t.Fatalf("pending after rejecting: %v", p)
	}
}

// An administrator signing in as a member whose keys the organization
// manages can open all of the member's files, as with letting a device in,
// so the member is told by email too.
func TestAdminSignInAsMemberEmailsMember(t *testing.T) {
	mails := make(fakeMailer, 4)
	alice, st := newAliceWith(t, server.Config{Mailer: mails, Domain: "vault.test", BrandName: "Vault"})
	alice.ok("GET", "/core/v4/organizations", nil)
	var orgID string
	if err := st.DB.QueryRow(`SELECT org_id FROM org_members WHERE user_id=(SELECT id FROM users WHERE name='alice')`).Scan(&orgID); err != nil {
		t.Fatal(err)
	}
	id, err := account.Create(st, account.Params{Name: "carol", Email: "carol@mail.test", Password: []byte("correct horse"), MaxSpace: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO org_members(id,org_id,user_id,role,private,state,created) VALUES('m-carol',?,?,1,0,1,1)`, orgID, id); err != nil {
		t.Fatal(err)
	}
	alice.ok("POST", "/core/v4/members/m-carol/auth", J{})
	m := mails.next(t)
	if m.to != "carol@mail.test" || m.subject != "An administrator signed in to your Vault account" ||
		!strings.Contains(m.body, "alice@example.test, an administrator") {
		t.Fatalf("email to the member: %+v", m)
	}
	mails.none(t)
	var n int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM audit_events WHERE action='member.admin_sign_in' AND target='id=m-carol'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("audit of the sign-in: %d %v", n, err)
	}
}
