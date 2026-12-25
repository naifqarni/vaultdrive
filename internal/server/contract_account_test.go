package server_test

import (
	"encoding/base64"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/server"
)

func caRefused(c *client, method, path string, body any, wantStatus int, wantCode float64) {
	c.t.Helper()
	status, res := c.call(method, path, body)
	errMsg, _ := res["Error"].(string)
	if status != wantStatus || code(res) != wantCode || errMsg == "" {
		c.t.Fatalf("%s %s: want %d with code %v and non-empty Error, got %d %v", method, path, wantStatus, wantCode, status, res)
	}
}

func caGetRaw(t *testing.T, rawURL, uid, tok string) (int, http.Header, []byte) {
	t.Helper()
	req, err := http.NewRequest("GET", rawURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if uid != "" {
		req.Header.Set("x-pm-uid", uid)
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, resp.Header, b
}

func caUnlockedArmoredKey(t *testing.T, email string) string {
	t.Helper()
	k, err := crypto.GenerateKey(email, email, "x25519", 0)
	if err != nil {
		t.Fatal(err)
	}
	arm, err := k.Armor()
	if err != nil {
		t.Fatal(err)
	}
	return arm
}

func TestContractAccountCreateAddressKeyLegacy(t *testing.T) {
	alice, bob := twoUsers(t)
	addr := alice.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)
	addrID := addr["ID"].(string)
	origKeyID := addr["Keys"].([]any)[0].(J)["ID"].(string)

	uk, err := alice.unlockUserKey("password alice")
	if err != nil {
		t.Fatal(err)
	}
	userKR, err := crypto.NewKeyRing(uk)
	if err != nil {
		t.Fatal(err)
	}
	bobUK, err := bob.unlockUserKey("password bob")
	if err != nil {
		t.Fatal(err)
	}
	bobKR, err := crypto.NewKeyRing(bobUK)
	if err != nil {
		t.Fatal(err)
	}

	first := addressKey(t, userKR, addrID, "alice@example.test", 1)

	// Unauthenticated, missing password proof, wrong proof, foreign address, unknown address.
	caRefused(alice.as("", ""), "POST", "/core/v4/keys", first, 401, 401)
	caRefused(alice, "POST", "/core/v4/keys", first, 403, 9101)
	caRefused(alice, "POST", "/core/v4/keys", merge(first, alice.proof("wrong password")), 422, 8002)
	caRefused(bob, "POST", "/core/v4/keys", addressKey(t, bobKR, addrID, "bob@example.test", 1), 422, 2501)
	caRefused(alice, "POST", "/core/v4/keys", addressKey(t, userKR, "no-such-address", "alice@example.test", 1), 422, 2501)

	// Creating a new primary key via the legacy POST /core/v4/keys path with an inline proof.
	res := alice.ok("POST", "/core/v4/keys", merge(first, alice.proof("password alice")))
	key, ok := res["Key"].(J)
	if !ok {
		t.Fatalf("POST /core/v4/keys: missing Key in %v", res)
	}
	keyID, _ := key["ID"].(string)
	pub, _ := key["PublicKey"].(string)
	if keyID == "" || keyID == origKeyID || key["Primary"] != 1.0 || key["Active"] != 1.0 || key["Flags"] != 3.0 ||
		key["PrivateKey"] != first["PrivateKey"] || key["Token"] != first["Token"] || key["Signature"] != first["Signature"] ||
		!strings.Contains(pub, "BEGIN PGP PUBLIC KEY BLOCK") {
		t.Fatalf("created address key: %v", key)
	}

	// The new primary key is listed first and exposed via public key lookup.
	addrKeys := alice.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["Keys"].([]any)
	if len(addrKeys) != 2 || addrKeys[0].(J)["ID"] != keyID || addrKeys[0].(J)["Primary"] != 1.0 ||
		addrKeys[1].(J)["ID"] != origKeyID || addrKeys[1].(J)["Primary"] != 0.0 {
		t.Fatalf("address keys after POST /core/v4/keys: %v", addrKeys)
	}
	pubKeys := alice.ok("GET", "/core/v4/keys/all?Email=alice@example.test", nil)["Address"].(J)["Keys"].([]any)
	if len(pubKeys) != 2 {
		t.Fatalf("public keys after POST /core/v4/keys: %v", pubKeys)
	}

	// An unlocked session can also add a non-primary key without an inline proof.
	alice.ok("PUT", "/core/v4/users/unlock", alice.proof("password alice"))
	secondary := addressKey(t, userKR, addrID, "alice@example.test", 0)
	key2, ok := alice.ok("POST", "/core/v4/keys", secondary)["Key"].(J)
	if !ok || key2["ID"] == "" || key2["Primary"] != 0.0 {
		t.Fatalf("secondary address key: %v", key2)
	}

	// Validation errors while unlocked.
	caRefused(alice, "POST", "/core/v4/keys", merge(addressKey(t, userKR, addrID, "alice@example.test", 0), J{"Token": ""}), 422, 2000)
	caRefused(alice, "POST", "/core/v4/keys", merge(addressKey(t, userKR, addrID, "alice@example.test", 0), J{"Signature": ""}), 422, 2000)
	caRefused(alice, "POST", "/core/v4/keys", merge(addressKey(t, userKR, addrID, "alice@example.test", 0), J{"PrivateKey": "not-a-pgp-key"}), 422, 2001)
	caRefused(alice, "POST", "/core/v4/keys", merge(addressKey(t, userKR, addrID, "alice@example.test", 0), J{"PrivateKey": caUnlockedArmoredKey(t, "alice@example.test")}), 422, 2001)
}

func TestContractAccountReactivateUserKey(t *testing.T) {
	alice, bob := twoUsers(t)
	aliceKeyID := alice.userKeyID()
	body := J{"PrivateKey": "locked-key", "AddressKeyFingerprints": []string{}, "SignedKeyLists": J{}}

	// Keys never become inactive on this server, so reactivation always fails:
	// 401 without auth, 2000 for an owned key (already active), 2501 for unknown or foreign keys.
	caRefused(alice.as("", ""), "PUT", "/core/v4/keys/user/"+aliceKeyID, body, 401, 401)
	caRefused(alice, "PUT", "/core/v4/keys/user/"+aliceKeyID, body, 422, 2000)
	caRefused(alice, "PUT", "/core/v4/keys/user/no-such-key", body, 422, 2501)
	caRefused(bob, "PUT", "/core/v4/keys/user/"+aliceKeyID, body, 422, 2501)
}

func TestContractAccountCaptcha(t *testing.T) {
	c, _ := newAlice(t)
	for _, path := range []string{"/core/v4/captcha?Token=hv-token-1", "/core/v4/captcha", "/api/core/v4/captcha?Token=hv-token-1"} {
		status, hdr, body := caGetRaw(t, c.base+path, "", "")
		if status != 200 {
			t.Fatalf("GET %s: status %d, want 200", path, status)
		}
		if ct := hdr.Get("Content-Type"); ct != "text/html; charset=utf-8" {
			t.Fatalf("GET %s: Content-Type %q, want text/html; charset=utf-8", path, ct)
		}
		if _, err := http.ParseTime(hdr.Get("Date")); err != nil {
			t.Fatalf("GET %s: invalid Date header %q: %v", path, hdr.Get("Date"), err)
		}
		text := string(body)
		if !strings.HasPrefix(text, "<!DOCTYPE html>") || !strings.Contains(text, "This server does not use human verification.") {
			t.Fatalf("GET %s: unexpected body %q", path, text)
		}
	}
}

func TestContractAccountAuthDevicesAndMDM(t *testing.T) {
	c, _ := newAlice(t)
	anon := c.as("", "")
	secret := base64.StdEncoding.EncodeToString([]byte("device-secret"))

	authCases := []struct {
		method, path string
		body         any
		wantCode     float64
	}{
		{"POST", "/auth/v4/devices", J{"Name": "Android Phone", "ActivationToken": "tok"}, 2011},
		// An account without single sign-on has no devices: 10300, which
		// the clients read as "forget this device".
		{"DELETE", "/auth/v4/devices/dev-1", nil, 10300},
		{"POST", "/auth/v4/devices/dev-1", J{"EncryptedSecret": secret}, 10300},
		{"PUT", "/auth/v4/devices/dev-1/admin", nil, 10300},
		{"POST", "/auth/v4/devices/dev-1/associate", J{"DeviceToken": "dev-tok"}, 10300},
		{"PUT", "/auth/v4/devices/dev-1/reject", nil, 10300},
	}
	for _, tc := range authCases {
		caRefused(anon, tc.method, tc.path, tc.body, 401, 401)
		caRefused(c, tc.method, tc.path, tc.body, 422, tc.wantCode)
	}

	// The subscription check is answered without a session too: public-link
	// pages ask it, and a 401 sends them into token refreshes they cannot make.
	for _, v := range []string{"v4", "v5"} {
		body := J{"Currency": "USD", "Cycle": 12, "Plans": J{"drive2022": 1}, "Codes": []string{}}
		caRefused(anon, "POST", "/payments/"+v+"/subscription/check", body, 422, 2011)
		caRefused(c, "POST", "/payments/"+v+"/subscription/check", body, 422, 2011)
	}

	// MDM login is unauthenticated (auth=false) and deliberately refused with 2011.
	mdmBody := J{"MdmToken": "mdm-tok", "Group": "corp", "DeviceUniqId": "dev-1"}
	caRefused(anon, "POST", "/vpn/v1/business/mdm-login", mdmBody, 422, 2011)
	caRefused(c, "POST", "/vpn/v1/business/mdm-login", mdmBody, 422, 2011)
}

func TestContractAccountOrganizationsAndDelete(t *testing.T) {
	c, _ := newAlice(t)
	anon := c.as("", "")

	cases := []struct {
		path     string
		wantCode float64
	}{
		{"/core/v4/members/me/unprivatize", 2501},
		{"/core/v4/organizations/keys", 2501},
		{"/core/v4/organizations/keys/signature", 2501},
		{"/core/v4/organizations/logo/logo-1", 2501},
	}
	for _, tc := range cases {
		caRefused(anon, "GET", tc.path, nil, 401, 401)
		caRefused(c, "GET", tc.path, nil, 422, tc.wantCode)
	}

	// An account with an organization of its own may delete itself.
	caRefused(anon, "GET", "/core/v4/users/delete", nil, 401, 401)
	c.ok("GET", "/core/v4/users/delete", nil)

	// Logo refusal is a JSON API error (not an image body).
	status, hdr, _ := caGetRaw(t, c.base+"/core/v4/organizations/logo/logo-1", c.uid, c.tok)
	if status != 422 || hdr.Get("Content-Type") != "application/json" {
		t.Fatalf("GET /core/v4/organizations/logo/logo-1: status %d Content-Type %q", status, hdr.Get("Content-Type"))
	}
}

func TestContractAccountKeyTransparency(t *testing.T) {
	c, _ := newAlice(t)
	anon := c.as("", "")

	// Before the first epoch there is none to read or prove against;
	// TestKeyTransparencyEpochs covers them once there are.
	for _, path := range []string{"/kt/epochs/1", "/kt/v1/epochs/1", "/kt/v1/epochs/1/proof/alice@example.test",
		"/kt/v1/epochs/1/proof?Identifier=alice@example.test&Revision=1"} {
		caRefused(anon, "GET", path, nil, 401, 401)
		caRefused(c, "GET", path, nil, 422, 2501)
	}
}

func TestContractAccountPayments(t *testing.T) {
	c, _ := newAlice(t)
	anon := c.as("", "")

	authCases := []struct {
		method, path string
		body         any
		wantCode     float64
	}{
		{"POST", "/payments/v4/subscription", J{"Currency": "USD", "Cycle": 12, "Plans": J{"drive2022": 1}, "PaymentToken": "tok"}, 2011},
		{"POST", "/payments/v4/tokens", J{"Amount": 499, "Currency": "USD", "Payment": J{"Type": "card"}}, 2011},
		{"GET", "/payments/v4/tokens/tok-1", nil, 2501},
		{"POST", "/payments/v5/subscription", J{"Amount": 499, "Currency": "USD", "Cycle": 12, "External": 1, "Plans": J{"drive2022": 1}, "PaymentToken": "tok"}, 2011},
		{"PUT", "/payments/v5/subscription/renew", J{"RenewalState": 1}, 2011},
		{"POST", "/payments/v5/tokens", J{"Amount": 499, "Currency": "USD", "Payment": J{"Type": "apple-iap", "Details": J{"Jws": "jws-token"}}}, 2011},
		{"GET", "/payments/v5/tokens/tok-1", nil, 2501},
	}
	for _, tc := range authCases {
		caRefused(anon, tc.method, tc.path, tc.body, 401, 401)
		caRefused(c, tc.method, tc.path, tc.body, 422, tc.wantCode)
	}

	// The subscription check is answered without a session too: public-link
	// pages ask it, and a 401 sends them into token refreshes they cannot make.
	for _, v := range []string{"v4", "v5"} {
		body := J{"Currency": "USD", "Cycle": 12, "Plans": J{"drive2022": 1}, "Codes": []string{}}
		caRefused(anon, "POST", "/payments/"+v+"/subscription/check", body, 422, 2011)
		caRefused(c, "POST", "/payments/"+v+"/subscription/check", body, 422, 2011)
	}

	// Without a plan there is no subscription to read.
	free, _ := newAliceWith(t, server.Config{Plan: server.PlanFree})
	caRefused(free.as("", ""), "GET", "/payments/v4/subscription", nil, 401, 401)
	caRefused(free, "GET", "/payments/v4/subscription", nil, 422, 22110)

	// Plan icons route is unauthenticated (auth=false) and deliberately returns JSON 422/2501.
	caRefused(anon, "GET", "/payments/v5/resources/icons/drive.svg", nil, 422, 2501)
	caRefused(c, "GET", "/payments/v5/resources/icons/drive.svg", nil, 422, 2501)
	status, hdr, _ := caGetRaw(t, c.base+"/payments/v5/resources/icons/drive.svg", "", "")
	if status != 422 || hdr.Get("Content-Type") != "application/json" {
		t.Fatalf("GET /payments/v5/resources/icons/drive.svg: status %d Content-Type %q", status, hdr.Get("Content-Type"))
	}
}

// The recovery phone routes (account_reset_sms.go).
func TestContractAccountRecoveryPhone(t *testing.T) {
	texts := make(fakeSMS, 8)
	c, _ := newAliceWith(t, server.Config{SMS: texts, SMSReset: true, BrandName: "Vault"})
	anon := c.as("", "")
	caRefused(anon, "PUT", "/core/v4/settings/phone", J{"Phone": alicePhone}, 401, 401)
	caRefused(anon, "PUT", "/core/v4/settings/phone/reset", J{"Reset": 0}, 401, 401)
	caRefused(anon, "POST", "/core/v4/verify/phone", nil, 401, 401)

	// PUT settings/phone: a number with its country code, and the password.
	caRefused(c, "PUT", "/core/v4/settings/phone", merge(J{"Phone": "12"}, c.proof("correct horse")), 422, 2001)
	c.ok("PUT", "/core/v4/users/lock", nil)
	caRefused(c, "PUT", "/core/v4/settings/phone", J{"Phone": alicePhone}, 403, 9101)
	st := c.ok("PUT", "/core/v4/settings/phone", merge(J{"Phone": "+966 50 123 4567"}, c.proof("correct horse")))
	if p := st["UserSettings"].(J)["Phone"].(J); p["Value"] != alicePhone || p["Status"] != 0.0 || p["Reset"] != 0.0 || p["VDResetAvailable"] != true {
		t.Fatalf("phone: %v", p)
	}

	// PUT settings/phone/reset: 0 or 1; 1 needs a verified phone.
	caRefused(c, "PUT", "/core/v4/settings/phone/reset", J{"Reset": 7}, 422, 2001)
	caRefused(c, "PUT", "/core/v4/settings/phone/reset", J{}, 422, 2001)
	caRefused(c, "PUT", "/core/v4/settings/phone/reset", merge(J{"Reset": 1}, c.proof("correct horse")), 422, 2011)
	c.ok("PUT", "/core/v4/settings/phone/reset", J{"Reset": 0})

	// POST verify/phone: 9001 until verified; a wrong token is 12087.
	status, _, res, _ := c.callJSON("POST", "/core/v4/verify/phone", nil, nil)
	if status != 422 || code(res) != 9001 || res["Error"] == "" {
		t.Fatalf("verify/phone: %d %v", status, res)
	}
	hv := map[string]string{"x-pm-human-verification-token": "123456", "x-pm-human-verification-token-type": "sms"}
	if status, _, res, _ := c.callJSON("POST", "/core/v4/verify/phone", nil, hv); status != 422 || code(res) != 12087 {
		t.Fatalf("verify/phone with a wrong code: %d %v", status, res)
	}
	// Without a phone there is nothing to verify.
	c.ok("PUT", "/core/v4/settings/phone", merge(J{"Phone": ""}, c.proof("correct horse")))
	caRefused(c, "POST", "/core/v4/verify/phone", nil, 422, 2011)
}

// Recovery contacts (account/v1/access, recovery_contacts.go): each route
// answers in the shape packages/account/delegatedAccess reads.
func TestContractAccountRecoveryContacts(t *testing.T) {
	mails := make(fakeMailer, 64)
	alice, st := newAliceWith(t, server.Config{Mailer: mails, Domain: "example.test", BrandName: "Vault", EmailReset: true})
	bob := rcUser(t, st, alice, "bob")
	resetReady(t, alice, mails)
	alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
	payload, _ := rcPayload(t, alice, "correct horse", "bob@example.test", "bob@example.test")
	out := alice.ok("POST", "/account/v1/access", payload)["DelegatedAccess"].(J)
	id := out["DelegatedAccessID"].(string)
	for _, f := range []string{"State", "Types", "TargetEmail", "SourceAddressID", "AccessibleTime", "TriggerDelay", "CreateTime", "RecoveryToken", "RecoverableTime"} {
		if _, ok := out[f]; !ok {
			t.Errorf("outgoing access without %s: %v", f, out)
		}
	}
	rcMail(t, mails, "alice@recovery.test", "recovery contact")
	in := bob.ok("GET", "/account/v1/access/incoming/"+id, nil)["DelegatedAccess"].(J)
	for _, f := range []string{"State", "Types", "TargetAddressID", "SourceEmail", "AccessibleTime", "TriggerDelay", "CreateTime", "RecoveryToken"} {
		if _, ok := in[f]; !ok {
			t.Errorf("incoming access without %s: %v", f, in)
		}
	}
	alice.ok("GET", "/account/v1/access/outgoing/"+id, nil)
	if len(alice.ok("GET", "/account/v1/access/outgoing", nil)["DelegatedAccesses"].([]any)) != 1 ||
		len(bob.ok("GET", "/account/v1/access/incoming", nil)["DelegatedAccesses"].([]any)) != 1 {
		t.Fatal("lists")
	}
	renewed, token := rcPayload(t, alice, "correct horse", "bob@example.test", "bob@example.test")
	alice.ok("PUT", "/account/v1/access/"+id, renewed)
	rcMail(t, mails, "alice@recovery.test", "was renewed")

	rcResetAlice(t, alice, mails)
	alice.ok("PUT", "/account/v1/access/"+id+"/recover", nil)
	alice.ok("PUT", "/account/v1/access/"+id+"/reset", nil)
	alice.ok("PUT", "/account/v1/access/"+id+"/recover", nil)
	bobKR, _ := rcAddressKey(t, bob, "correct horse")
	if decryptToken(t, bob.ok("GET", "/account/v1/access/"+id+"/token", nil)["UserKeyToken"].(string), bobKR) != token {
		t.Fatal("token")
	}
	toAlice, _ := rcPublicKey(t, bob, "alice@example.test").Encrypt(crypto.NewPlainMessageFromString(token), nil)
	arm, _ := toAlice.GetArmored()
	bob.ok("PUT", "/account/v1/access/"+id+"/token", J{"RecoveryToken": arm})
	keys := alice.ok("GET", "/account/v1/access/"+id+"/keys", nil)
	for _, f := range []string{"UserKeys", "RecoveryToken", "SignatureAddressKeyID", "SignedKeyList"} {
		if _, ok := keys[f]; !ok {
			t.Errorf("keys without %s: %v", f, keys)
		}
	}
	alice.ok("PUT", "/account/v1/access/"+id+"/delete", J{"Types": 2})
}

// A contact's own password reset leaves the tokens encrypted to their old
// keys unreadable: those accesses are disabled until the owner renews them.
func TestRecoveryContactResetDisables(t *testing.T) {
	mails := make(fakeMailer, 64)
	bob, st := newAliceWith(t, server.Config{Mailer: mails, Domain: "example.test", BrandName: "Vault", EmailReset: true})
	owner := rcUser(t, st, bob, "carol")
	owner.ok("PUT", "/core/v4/users/unlock", owner.proof("correct horse"))
	// "alice" is the contact here: resetReady and rcResetAlice reset her.
	p, _ := rcPayload(t, owner, "correct horse", "alice@example.test", "alice@example.test")
	id := owner.ok("POST", "/account/v1/access", p)["DelegatedAccess"].(J)["DelegatedAccessID"].(string)
	resetReady(t, bob, mails)
	rcResetAlice(t, bob, mails)
	if a := owner.ok("GET", "/account/v1/access/outgoing/"+id, nil)["DelegatedAccess"].(J); a["State"] != 0.0 {
		t.Fatalf("after the contact's reset: %v", a)
	}
	// Renewing it with the contact's new key turns it on again.
	p, _ = rcPayload(t, owner, "correct horse", "alice@example.test", "alice@example.test")
	if a := owner.ok("PUT", "/account/v1/access/"+id, p)["DelegatedAccess"].(J); a["State"] != 1.0 {
		t.Fatalf("renewed: %v", a)
	}
}
