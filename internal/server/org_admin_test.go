package server_test

import (
	"bytes"
	"encoding/base64"
	"testing"

	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/account"
)

// TestOrganizationAdministration covers the organization routes beyond
// creating sub-users: a legacy key migrated to passwordless, inviting an
// existing account, letting the organization manage a private member's keys
// and back, signing in as a member, two-factor requirement, logo, search,
// and the refused reminder emails.
func TestOrganizationAdministration(t *testing.T) {
	alice, st := newAlice(t)
	aliceKey, err := alice.unlockUserKey("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	aliceKR, _ := crypto.NewKeyRing(aliceKey)
	alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
	alice.ok("PUT", "/core/v4/organizations/name", J{"Name": "Team"})
	aliceMember := alice.ok("GET", "/core/v4/members/me", nil)["Member"].(J)["ID"].(string)

	// A legacy organization key (locked with a password, plus a backup key),
	// then migrated to the passwordless format.
	orgToken := randomToken()
	orgKey, orgArm := lockedKey(t, "org", orgToken)
	orgKR, _ := crypto.NewKeyRing(orgKey)
	_, backupArm := lockedKey(t, "backup", []byte("backup"))
	alice.ok("POST", "/core/v4/organizations/keys", J{"PrivateKey": orgArm, "BackupPrivateKey": backupArm, "BackupKeySalt": "c2FsdA==", "Tokens": []J{}})
	if k := alice.ok("GET", "/core/v4/organizations/keys", nil); k["Passwordless"] != false {
		t.Fatalf("legacy key: %v", k)
	}
	tokenArm, tokenSig := encryptSigned(t, aliceKR, aliceKR, orgToken)
	migrate := J{"PrivateKey": orgArm, "Token": tokenArm, "Signature": tokenSig, "AdminActivations": []J{}, "AdminInvitations": []J{}}
	alice.refused("POST", "/core/v4/organizations/keys/migrate", merge(migrate, J{"Token": ""}), 422, 2000)
	if k := alice.ok("POST", "/core/v4/organizations/keys/migrate", migrate); k["Passwordless"] != true || decryptToken(t, k["Token"].(string), aliceKR) != string(orgToken) {
		t.Fatalf("migrated key: %v", k)
	}
	alice.refused("POST", "/core/v4/organizations/keys/migrate", migrate, 422, 2011)

	// Carol has an account of her own on the server.
	if _, err := account.Create(st, account.Params{Name: "carol", Email: "carol@example.test", Password: []byte("carol password"), MaxSpace: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	carol := alice.as("", "")
	if status, res := carol.login("carol", "carol password"); status != 200 {
		t.Fatalf("carol login: %v", res)
	}
	carolKey, err := carol.unlockUserKey("carol password")
	if err != nil {
		t.Fatal(err)
	}
	carolKR, _ := crypto.NewKeyRing(carolKey)
	if l := carol.ok("GET", "/core/v4/users/invitations", nil)["UserInvitations"].([]any); len(l) != 0 {
		t.Fatalf("invitations before: %v", l)
	}

	// Inviting: only accounts on this server, once.
	alice.refused("POST", "/core/v4/members/invitations", J{"Email": "nobody@example.test", "MaxSpace": 1 << 30}, 422, 2501)
	alice.refused("POST", "/core/v4/members/invitations", J{"Email": "alice@example.test", "MaxSpace": 1 << 30}, 422, 2011)
	alice.refused("POST", "/core/v4/members/invitations", J{"Email": "carol@example.test", "MaxSpace": 1 << 50}, 422, 2011)
	inv := alice.ok("POST", "/core/v4/members/invitations", J{"Email": "Carol@example.test", "MaxSpace": 1 << 30})["Member"].(J)
	carolID := inv["ID"].(string)
	if inv["State"].(float64) != 2 || inv["Private"].(float64) != 1 || inv["MaxSpace"].(float64) != 1<<30 {
		t.Fatalf("invited member: %v", inv)
	}
	alice.refused("POST", "/core/v4/members/invitations", J{"Email": "carol@example.test", "MaxSpace": 1 << 30}, 422, 2500)
	if m := alice.ok("PUT", "/core/v4/members/invitations/"+carolID, J{"MaxSpace": 2 << 30, "MaxVPN": 1})["Member"].(J); m["MaxSpace"].(float64) != 2<<30 {
		t.Fatalf("edited invitation: %v", m)
	}
	alice.refused("PUT", "/core/v4/members/invitations/nope", J{"MaxSpace": 1}, 422, 2501)

	// Carol sees it in her account and accepts.
	l := carol.ok("GET", "/core/v4/users/invitations", nil)["UserInvitations"].([]any)
	if len(l) != 1 || l[0].(J)["ID"] != carolID || l[0].(J)["OrganizationName"] != "Team" || l[0].(J)["InviterEmail"] != "alice@example.test" ||
		l[0].(J)["Validation"].(J)["Valid"] != true || l[0].(J)["MaxSpace"].(float64) != 2<<30 {
		t.Fatalf("carol's invitations: %v", l)
	}
	if one := carol.ok("GET", "/core/v4/users/invitations/"+carolID, nil)["UserInvitation"].(J); one["ID"] != carolID {
		t.Fatalf("one invitation: %v", one)
	}
	alice.refused("GET", "/core/v4/users/invitations/"+carolID, nil, 422, 2501)
	alice.refused("POST", "/core/v4/users/invitations/"+carolID+"/accept", nil, 422, 2501)
	carol.ok("POST", "/core/v4/users/invitations/"+carolID+"/accept", nil)
	carol.refused("POST", "/core/v4/users/invitations/"+carolID+"/accept", nil, 422, 2501)
	if m := carol.ok("GET", "/core/v4/members/me", nil)["Member"].(J); m["ID"] != carolID || m["Role"].(float64) != 1 || m["Private"].(float64) != 1 {
		t.Fatalf("carol's membership: %v", m)
	}
	if o := carol.ok("GET", "/core/v4/organizations", nil)["Organization"].(J); o["Name"] != "Team" || o["UsedMembers"].(float64) != 2 {
		t.Fatalf("carol's organization: %v", o)
	}
	if u := carol.ok("GET", "/core/v4/users", nil)["User"].(J); u["MaxSpace"].(float64) != 2<<30 {
		t.Fatalf("carol's quota: %v", u)
	}
	// Private: the admin sees that keys exist, not the organization's copy.
	if m := alice.ok("GET", "/core/v4/members/"+carolID, nil)["Member"].(J); m["State"].(float64) != 1 || m["Keys"].([]any)[0].(J)["Token"] != nil {
		t.Fatalf("carol as the admin sees her: %v", m)
	}
	alice.refused("POST", "/core/v4/members/"+carolID+"/auth", J{}, 422, 2011)

	// Members search.
	if s := alice.ok("GET", "/core/v4/members/search/summary?q=car&limit=20", nil)["MemberSummaries"].([]any); len(s) != 1 || s[0].(J)["Email"] != "carol@example.test" || s[0].(J)["ID"] != carolID {
		t.Fatalf("search: %v", s)
	}
	carol.refused("GET", "/core/v4/members/search/summary?q=a", nil, 403, 2011)

	// Unprivatization: the admin asks, Carol accepts with her key locked
	// with an activation token for the organization key, the admin's client
	// stores the organization's copies.
	carol.refused("GET", "/core/v4/members/me/unprivatize", nil, 422, 2501)
	alice.refused("POST", "/core/v4/members/"+carolID+"/unprivatize", J{"InvitationData": ""}, 422, 2000)
	alice.ok("POST", "/core/v4/members/"+carolID+"/unprivatize", J{"InvitationData": "data", "InvitationSignature": "sig"})
	alice.refused("POST", "/core/v4/members/"+carolID+"/unprivatize/resend", nil, 422, 2011)
	alice.ok("DELETE", "/core/v4/members/"+carolID+"/unprivatize", nil)
	carol.refused("GET", "/core/v4/members/me/unprivatize", nil, 422, 2501)
	alice.ok("POST", "/core/v4/members/"+carolID+"/unprivatize", J{"InvitationData": "data", "InvitationSignature": "sig"})
	req := carol.ok("GET", "/core/v4/members/me/unprivatize", nil)
	if req["State"].(float64) != 1 || req["AdminEmail"] != "alice@example.test" || req["InvitationEmail"] != "carol@example.test" || req["OrgPublicKey"] == nil || req["InvitationData"] != "data" {
		t.Fatalf("unprivatization request: %v", req)
	}
	// Declining removes it; ask again and accept.
	carol.ok("DELETE", "/core/v4/members/me/unprivatize", nil)
	alice.ok("POST", "/core/v4/members/"+carolID+"/unprivatize", J{"InvitationData": "data", "InvitationSignature": "sig"})
	activation := randomToken()
	carolActLocked, _ := carolKey.Lock(activation)
	carolActArm, _ := carolActLocked.Armor()
	actToken, _ := encryptSigned(t, orgKR, carolKR, activation)
	_, strangerArm := lockedKey(t, "stranger", activation)
	carol.refused("POST", "/core/v4/members/me/unprivatize", J{"OrgUserKeys": []string{strangerArm}, "OrgActivationToken": actToken}, 422, 2001)
	carol.ok("POST", "/core/v4/members/me/unprivatize", J{"OrgUserKeys": []string{carolActArm}, "OrgActivationToken": actToken})
	carol.refused("POST", "/core/v4/members/me/unprivatize", J{"OrgUserKeys": []string{carolActArm}, "OrgActivationToken": actToken}, 422, 2011)
	un := alice.ok("GET", "/core/v4/members/"+carolID, nil)["Member"].(J)["Unprivatization"].(J)
	if un["State"].(float64) != 2 || un["ActivationToken"] != actToken || un["PrivateKeys"].([]any)[0] != carolActArm {
		t.Fatalf("ready unprivatization: %v", un)
	}
	// The admin's client: decrypt the activation token, re-lock Carol's key
	// with a member token for the organization key, add a key packet for the
	// organization key to each address key token.
	if decryptToken(t, un["ActivationToken"].(string), orgKR) != string(activation) {
		t.Fatal("activation token not readable with the organization key")
	}
	memberToken := randomToken()
	carolOrgLocked, _ := carolKey.Lock(memberToken)
	carolOrgArm, _ := carolOrgLocked.Armor()
	orgTokenForCarol, _ := encryptSigned(t, orgKR, orgKR, memberToken)
	addrs := alice.ok("GET", "/core/v4/members/"+carolID+"/addresses", nil)["Addresses"].([]any)
	ak := addrs[0].(J)["Keys"].([]any)[0].(J)
	akToken := ak["Token"].(string)
	unpriv := J{
		"UserKeys":    []J{{"OrgPrivateKey": carolOrgArm, "OrgToken": orgTokenForCarol}},
		"AddressKeys": []J{{"AddressKeyID": ak["ID"], "OrgSignature": "org-sig", "OrgTokenKeyPacket": keyPacketFor(t, akToken, carolKR, orgKR)}},
	}
	alice.refused("POST", "/core/v4/members/"+carolID+"/keys/unprivatize", merge(unpriv, J{"UserKeys": []J{{"OrgPrivateKey": strangerArm, "OrgToken": "t"}}}), 422, 2001)
	m := alice.ok("POST", "/core/v4/members/"+carolID+"/keys/unprivatize", unpriv)["Member"].(J)
	if m["Private"].(float64) != 0 || m["Unprivatization"] != nil || m["Keys"].([]any)[0].(J)["Token"] != orgTokenForCarol {
		t.Fatalf("unprivatized member: %v", m)
	}
	alice.refused("POST", "/core/v4/members/"+carolID+"/keys/unprivatize", unpriv, 422, 2011)
	addrs = alice.ok("GET", "/core/v4/members/"+carolID+"/addresses", nil)["Addresses"].([]any)
	ak = addrs[0].(J)["Keys"].([]any)[0].(J)
	if ak["OrgSignature"] != "org-sig" || decryptToken(t, ak["Token"].(string), orgKR) != decryptToken(t, ak["Token"].(string), carolKR) {
		t.Fatalf("address key token after unprivatization: %v", ak)
	}

	// Signing in as Carol, as the "access account" button does.
	sess := alice.ok("POST", "/core/v4/members/"+carolID+"/auth", J{})
	asCarol := alice.as(sess["UID"].(string), sess["AccessToken"].(string))
	if u := asCarol.ok("GET", "/core/v4/users", nil)["User"].(J); u["Name"] != "carol" {
		t.Fatalf("session as member: %v", u)
	}
	if _, ok := sess["LocalID"]; !ok {
		t.Fatalf("member session: %v", sess)
	}
	alice.refused("POST", "/core/v4/members/"+aliceMember+"/auth", J{}, 422, 2011)
	carol.refused("POST", "/core/v4/members/"+aliceMember+"/auth", J{}, 403, 2011)

	// "Change password" on a user: the app's password prompt sends the
	// admin's proof inline with Unlock, and checks the server proof. Without
	// a proof or the password scope the answer asks for the password (the
	// prompt opens only when MissingScopes says so), and no session is made.
	countSessions := func() int {
		var n int
		if err := st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM sessions s JOIN org_members m ON m.user_id=s.user_id WHERE m.id=?`, carolID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	alice.ok("PUT", "/core/v4/users/lock", nil)
	before := countSessions()
	if st, res := alice.call("POST", "/core/v4/members/"+carolID+"/auth", J{"Unlock": true}); st != 403 || res["Code"] != 9101.0 ||
		res["Details"].(J)["MissingScopes"].([]any)[0] != "password" {
		t.Fatalf("unlock without a proof: %d %v", st, res)
	}
	if n := countSessions(); n != before {
		t.Fatalf("a refused sign-in as the member left %d sessions, had %d", n, before)
	}
	wrongProof, _ := inlineProof(t, alice, "not the password")
	alice.refused("POST", "/core/v4/members/"+carolID+"/auth", merge(wrongProof, J{"Unlock": true}), 422, 8002)
	proof, serverProof := inlineProof(t, alice, "correct horse")
	unlocked := alice.ok("POST", "/core/v4/members/"+carolID+"/auth", merge(proof, J{"Unlock": true}))
	if unlocked["ServerProof"] != serverProof {
		t.Fatalf("server proof: %v", unlocked)
	}
	asCarol = alice.as(unlocked["UID"].(string), unlocked["AccessToken"].(string))
	if s := asCarol.ok("GET", "/auth/v4/scopes", nil); !hasScope(s, "password") {
		t.Fatalf("member session for a password change: %v", s)
	}
	alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))

	// Migrating Carol's address key to a new token, done by the admin.
	addrToken := decryptToken(t, ak["Token"].(string), carolKR)
	akLocked, _ := crypto.NewKeyFromArmored(ak["PrivateKey"].(string))
	akKey, err := akLocked.Unlock([]byte(addrToken))
	if err != nil {
		t.Fatal(err)
	}
	newAddrToken := randomToken()
	relocked, _ := akKey.Lock(newAddrToken)
	relockedArm, _ := relocked.Armor()
	newAddrTokenArm, newAddrTokenSig := encryptSigned(t, carolKR, carolKR, newAddrToken)
	mig := J{
		"AddressKeys":    []J{{"ID": ak["ID"], "PrivateKey": relockedArm, "Token": newAddrTokenArm, "Signature": newAddrTokenSig, "OrgSignature": "org-sig-2"}},
		"SignedKeyLists": J{addrs[0].(J)["ID"].(string): signedKeyListOf(t, []sklEntry{{ak["PublicKey"].(string), 1, 3}}, v3Key(t, akKey))},
	}
	stale := merge(mig, J{"SignedKeyLists": J{addrs[0].(J)["ID"].(string): signedKeyListOf(t, []sklEntry{{ak["PublicKey"].(string), 0, 3}}, v3Key(t, akKey))}})
	alice.refused("POST", "/members/"+carolID+"/keys/migrate", stale, 422, 2000)
	alice.refused("POST", "/members/"+carolID+"/keys/migrate", J{"AddressKeys": []J{}}, 422, 2000)
	alice.refused("POST", "/members/"+carolID+"/keys/migrate", merge(mig, J{"SignedKeyLists": J{}}), 422, 2000)
	alice.ok("POST", "/members/"+carolID+"/keys/migrate", mig)
	ak = alice.ok("GET", "/core/v4/members/"+carolID+"/addresses", nil)["Addresses"].([]any)[0].(J)["Keys"].([]any)[0].(J)
	if ak["Token"] != newAddrTokenArm || ak["OrgSignature"] != "org-sig-2" {
		t.Fatalf("migrated member address key: %v", ak)
	}

	// Privatizing takes the organization's copies away again.
	alice.refused("PUT", "/core/v4/members/"+aliceMember+"/privatize", nil, 422, 2011)
	if m := alice.ok("PUT", "/core/v4/members/"+carolID+"/privatize", nil)["Member"].(J); m["Private"].(float64) != 1 || m["Keys"].([]any)[0].(J)["Token"] != nil {
		t.Fatalf("privatized member: %v", m)
	}
	alice.refused("PUT", "/core/v4/members/"+carolID+"/privatize", nil, 422, 2011)
	ak = carol.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["Keys"].([]any)[0].(J)
	if msg, err := crypto.NewPGPMessageFromArmored(ak["Token"].(string)); err != nil {
		t.Fatal(err)
	} else if _, err := orgKR.Decrypt(msg, nil, 0); err == nil {
		t.Fatal("the organization key still opens a private member's address key token")
	}
	if decryptToken(t, ak["Token"].(string), carolKR) != string(newAddrToken) {
		t.Fatal("carol lost her address key token")
	}
	alice.refused("POST", "/core/v4/members/"+carolID+"/auth", J{}, 422, 2011)

	// SCIM demotions: nobody is flagged, the IDs are checked.
	alice.ok("POST", "/core/v4/members/org-key-demotions", J{"MemberIDs": []string{carolID}})
	alice.refused("POST", "/core/v4/members/org-key-demotions", J{"MemberIDs": []string{"nope"}}, 422, 2501)

	// Two-factor requirement.
	alice.refused("PUT", "/core/v4/organizations/require2fa", J{"Require": 3}, 422, 2001)
	if o := alice.ok("PUT", "/core/v4/organizations/require2fa", J{"Require": 2})["Organization"].(J); o["TwoFactorRequired"].(float64) != 2 || o["TwoFactorGracePeriod"] == nil {
		t.Fatalf("2FA required: %v", o)
	}
	if m := carol.ok("GET", "/core/v4/members/me", nil)["Member"].(J); m["TwoFactorRequiredTime"] == nil {
		t.Fatalf("member 2FA requirement: %v", m)
	}
	carol.refused("PUT", "/core/v4/organizations/require2fa", J{"Require": 1}, 403, 2011)
	if o := alice.ok("DELETE", "/core/v4/organizations/require2fa", nil)["Organization"].(J); o["TwoFactorRequired"].(float64) != 0 {
		t.Fatalf("2FA no longer required: %v", o)
	}

	// Members change their password without an admin.
	if s := alice.ok("PUT", "/core/v4/organizations/settings/admin-optional-for-password-change", J{"AdminOptionalForPasswordChange": true}); s["AdminOptionalForPasswordChange"] != true {
		t.Fatalf("admin optional: %v", s)
	}
	alice.refused("PUT", "/core/v4/organizations/settings/admin-optional-for-password-change", J{}, 422, 2000)

	// The logo.
	png := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{1}, 64)...)
	alice.refused("POST", "/core/v4/organizations/settings/logo", J{"Image": base64.StdEncoding.EncodeToString([]byte("not an image"))}, 422, 2001)
	s := alice.ok("POST", "/core/v4/organizations/settings/logo", J{"Image": base64.StdEncoding.EncodeToString(png)})
	logoID, _ := s["LogoID"].(string)
	if logoID == "" {
		t.Fatalf("logo settings: %v", s)
	}
	status, _, body := caGetRaw(t, carol.base+"/core/v4/organizations/logo/"+logoID, carol.uid, carol.tok)
	if status != 200 || !bytes.Equal(body, png) {
		t.Fatalf("logo as a member: %d", status)
	}
	carol.refused("GET", "/core/v4/organizations/logo/other", nil, 422, 2501)
	if s := alice.ok("DELETE", "/core/v4/organizations/settings/logo", nil); s["LogoID"] != nil {
		t.Fatalf("logo removed: %v", s)
	}
	alice.refused("GET", "/core/v4/organizations/logo/"+logoID, nil, 422, 2501)

	// Reminders are emails: refused.
	alice.refused("POST", "/core/v4/organizations/2fa/remind", nil, 422, 2011)
	alice.refused("POST", "/core/v4/organizations/members/without-recovery/remind", nil, 422, 2011)

	// Removing Carol takes her out of the organization; her account stays.
	alice.ok("DELETE", "/core/v4/members/"+carolID, nil)
	if m := carol.ok("GET", "/core/v4/members/me", nil)["Member"].(J); m["ID"] == carolID || m["Role"].(float64) != 2 {
		t.Fatalf("carol after removal: %v", m)
	}
	if _, err := carol.unlockUserKey("carol password"); err != nil {
		t.Fatalf("carol's key after removal: %v", err)
	}

	// Invite again; this time she rejects.
	again := alice.ok("POST", "/core/v4/members/invitations", J{"Email": "carol@example.test", "MaxSpace": 1 << 20})["Member"].(J)["ID"].(string)
	carol.ok("POST", "/core/v4/users/invitations/"+again+"/reject", nil)
	alice.refused("GET", "/core/v4/members/"+again, nil, 422, 2501)

	// Accepted members leave on their own too.
	third := alice.ok("POST", "/core/v4/members/invitations", J{"Email": "carol@example.test", "MaxSpace": 1 << 20})["Member"].(J)["ID"].(string)
	carol.ok("POST", "/core/v4/users/invitations/"+third+"/accept", nil)
	carol.ok("DELETE", "/core/v4/organizations/membership", nil)
	if m := carol.ok("GET", "/core/v4/members/me", nil)["Member"].(J); m["ID"] == third {
		t.Fatalf("carol after leaving: %v", m)
	}

	anon := alice.as("", "")
	for _, r := range [][2]string{
		{"POST", "/core/v4/members/invitations"}, {"GET", "/core/v4/users/invitations/x"}, {"POST", "/core/v4/members/x/auth"},
		{"PUT", "/core/v4/members/x/privatize"}, {"POST", "/core/v4/organizations/settings/logo"}, {"GET", "/core/v4/organizations/logo/x"},
	} {
		anon.refused(r[0], r[1], J{}, 401, 401)
	}
}
