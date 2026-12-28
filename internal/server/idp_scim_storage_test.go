package server_test

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

const (
	enterpriseSchema = "urn:ietf:params:scim:schemas:extension:enterprise:2.0:User"
	driveSchema      = "urn:ietf:params:scim:schemas:extension:vaultdrive:2.0:User"
	mib              = int64(1) << 20
)

// The identity provider chooses each member's storage tier; Drive decides
// what a tier is, checks it against the organization's storage, applies it
// to the member's open apps and records it. HR attributes are kept so that
// the provider reads back what it wrote.
func TestSCIMStorageTiers(t *testing.T) {
	idp := newFakeIdP(t)
	c, st, _, admin := newAdminServer(t, server.Config{SignupQuota: mib})
	signIn := func(name, email string) *client {
		if _, err := account.Create(st, account.Params{Name: name, Email: email, Password: []byte("correct horse"), MaxSpace: mib}); err != nil {
			t.Fatal(err)
		}
		u := c.as("", "")
		if status, res := u.login(name, "correct horse"); status != 200 {
			t.Fatalf("login %s: %v", name, res)
		}
		return u
	}
	alice := signIn("alice", "alice@acme.test") // the owner
	carol := signIn("carol", "carol@acme.test") // a member with a password
	alice.ok("PUT", "/core/v4/organizations/name", J{"Name": "Acme"})
	var acme string
	for _, o := range admin.ok("GET", "/api/organizations", nil)["Organizations"].([]any) {
		if o.(J)["Name"] == "Acme" {
			acme = o.(J)["ID"].(string)
		}
	}
	if _, err := st.SystemQ("test").Exec(`INSERT INTO org_members(id,org_id,user_id,role,private,created) VALUES('m-carol',?,(SELECT id FROM users WHERE name='carol'),1,1,1)`, acme); err != nil {
		t.Fatal(err)
	}
	admin.ok("PUT", "/api/organizations/"+acme+"/limits", J{"MaxSpace": 40 * mib, "MaxMembers": 10})
	admin.ok("PUT", "/api/organizations/"+acme+"/sso", J{"Domain": "acme.test", "Issuer": idp.URL, "ClientID": "vaultdrive", "ClientSecret": "idp-secret"})
	alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
	token := "acme-scim-token-0123456789abcdef"
	alice.ok("POST", "/core/v4/organizations/scim", J{"Password": token})
	aliceKey, err := alice.unlockUserKey("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	aliceKR, _ := crypto.NewKeyRing(aliceKey)
	orgToken := randomToken()
	_, orgArm := lockedKey(t, "org", orgToken)
	tokenArm, tokenSig := encryptSigned(t, aliceKR, aliceKR, orgToken)
	alice.ok("POST", "/core/v4/organizations/keys", J{"PrivateKey": orgArm, "Signature": tokenSig, "Token": tokenArm, "Members": []J{},
		"AdminInvitations": []J{}, "AdminActivations": []J{}, "GroupAddressKeyTokens": []J{}, "IsKeyReset": false})
	alice.ok("PUT", "/core/v4/organizations/keys/signature", J{"AddressID": alice.primaryAddressID(), "Signature": "fp-signature"})

	anon := c.as("", "")
	scim := func(method, path string, body any) (int, J) {
		t.Helper()
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		status, _, res := anon.callRaw(method, "/scim/v2"+path, raw, map[string]string{"Authorization": "Bearer " + token})
		out := J{}
		if len(res) > 0 {
			if err := json.Unmarshal(res, &out); err != nil {
				t.Fatalf("%s %s: %d %q", method, path, status, res)
			}
		}
		return status, out
	}
	want := func(status int, scimType, method, path string, body any) J {
		t.Helper()
		got, res := scim(method, path, body)
		if got != status || (scimType != "" && res["scimType"] != scimType) {
			t.Fatalf("%s %s: %d %v, want %d %s", method, path, got, res, status, scimType)
		}
		return res
	}
	patch := func(id string, ops ...J) J {
		t.Helper()
		return want(200, "", "PATCH", "/Users/"+id, J{"schemas": []string{"urn:ietf:params:scim:api:messages:2.0:PatchOp"}, "Operations": ops})
	}
	maxSpace := func(name string) int64 {
		t.Helper()
		var n int64
		if err := st.SystemQ("test").QueryRow(`SELECT max_space FROM users WHERE name=?`, name).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	audits := func(action string) int {
		var n int
		st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM audit_events WHERE tenant_id=? AND action=?`, acme, action).Scan(&n)
		return n
	}

	// The tiers are the administrators'.
	const tiers = "/core/v4/organizations/storage-tiers"
	anon.refused("GET", tiers, nil, 401, 401)
	anon.refused("POST", tiers, J{"Name": "Standard", "MaxSpace": 2 * mib}, 401, 401)
	carol.refused("GET", tiers, nil, 403, 2011)
	carol.refused("POST", tiers, J{"Name": "Standard", "MaxSpace": 2 * mib}, 403, 2011)
	carol.refused("PUT", tiers+"/standard", J{"MaxSpace": mib}, 403, 2011)
	carol.refused("DELETE", tiers+"/standard", nil, 403, 2011)
	// The operator's per-user change is refused for a member on a tier
	// (checked below); for others it works as before.
	// A User Admin sees the tiers but does not change them: a tier sets
	// administrators' storage too.
	if _, err := st.SystemQ("test").Exec(`UPDATE org_members SET role=2 WHERE id='m-carol'`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SystemQ("test").Exec(`INSERT INTO org_role_assignments(member_id, role_id, created) VALUES('m-carol','predefined-user-admin',1)`); err != nil {
		t.Fatal(err)
	}
	carol.ok("GET", tiers, nil)
	carol.refused("POST", tiers, J{"Name": "Standard", "MaxSpace": 2 * mib}, 403, 2011)
	carol.refused("PUT", tiers+"/standard", J{"Default": 1}, 403, 2011)
	carol.refused("DELETE", tiers+"/standard", nil, 403, 2011)
	if got := alice.ok("GET", tiers, nil); len(got["Tiers"].([]any)) != 0 {
		t.Fatalf("before: %v", got)
	}
	alice.refused("POST", tiers, J{"Name": "", "MaxSpace": 2 * mib}, 422, 2001)
	alice.refused("POST", tiers, J{"Name": "Gold\u202e", "MaxSpace": 2 * mib}, 422, 2001) // a bidi override
	alice.refused("POST", tiers, J{"Name": strings.Repeat("x", 65), "MaxSpace": 2 * mib}, 422, 2001)
	alice.refused("POST", tiers, J{"Name": "Standard", "MaxSpace": 0}, 422, 2001)
	alice.refused("POST", tiers, J{"Name": "Standard", "MaxSpace": 41 * mib}, 422, 2011) // more than the organization has
	alice.refused("POST", tiers, J{"Name": "Standard", "MaxSpace": 2 * mib, "Default": 3}, 422, 2001)
	alice.ok("POST", tiers, J{"Name": "Standard", "MaxSpace": 2 * mib})
	alice.refused("POST", tiers, J{"Name": " STANDARD ", "MaxSpace": 3 * mib}, 422, 2500)
	got := alice.ok("POST", tiers, J{"Name": "Power users", "MaxSpace": 8 * mib})
	if list := got["Tiers"].([]any); len(list) != 2 || list[1].(J)["Name"] != "Power users" || list[1].(J)["MaxSpace"].(float64) != float64(8*mib) {
		t.Fatalf("tiers: %v", got)
	}
	alice.refused("PUT", tiers+"/nope", J{"MaxSpace": mib}, 422, 2501)
	alice.refused("PUT", tiers+"/standard", J{}, 422, 2001)

	// The provider names a tier Drive has, in any case; another is refused
	// with the names of those there are.
	bob := J{"schemas": []string{"urn:ietf:params:scim:schemas:core:2.0:User", driveSchema}, "userName": "bob@acme.test",
		"name": J{"givenName": "Bob", "familyName": "Builder"}, "active": true, driveSchema: J{"storageTier": "Gold"}}
	if res := want(400, "invalidValue", "POST", "/Users", bob); !strings.Contains(res["detail"].(string), "Power users") {
		t.Fatalf("unknown tier: %v", res)
	}
	bob[driveSchema] = J{"storageTier": "power USERS"}
	made := want(201, "", "POST", "/Users", bob)
	bobID := made["id"].(string)
	if made[driveSchema].(J)["storageTier"] != "power USERS" {
		t.Fatalf("provisioned: %v", made)
	}

	// Bob's account is made at his first sign-in, on his tier.
	ssoSignIn := func(email string) (int, J) {
		t.Helper()
		status, loc := idp.signInAt(t, c.base, ssoChallenge(t, anon, email), J{"email": email, "email_verified": true, "name": "From The Token"}, nil)
		if status != 302 {
			return status, nil
		}
		frag, _ := url.ParseQuery(loc.Fragment)
		return anon.call("POST", "/core/v4/auth", J{"SSOResponseToken": frag.Get("token"), "PersistentCookies": 0})
	}
	status, sess := ssoSignIn("bob@acme.test")
	if status != 200 {
		t.Fatalf("bob's first sign-in: %d %v", status, sess)
	}
	bobClient := anon.as(sess["UID"].(string), sess["AccessToken"].(string))
	if u := bobClient.ok("GET", "/core/v4/users", nil)["User"].(J); u["MaxSpace"].(float64) != float64(8*mib) {
		t.Fatalf("bob's storage: %v", u["MaxSpace"])
	}
	var bobMember string
	st.SystemQ("test").QueryRow(`SELECT id FROM org_members WHERE user_id=(SELECT id FROM users WHERE name='bob@acme.test')`).Scan(&bobMember)

	// Microsoft Entra ID: a path with the extension in front.
	patch(bobID, J{"op": "Replace", "path": driveSchema + ":storageTier", "value": "Standard"})
	if n := maxSpace("bob@acme.test"); n != 2*mib {
		t.Fatalf("after the Entra-style change: %d", n)
	}
	// Okta: no path, the extension's object.
	patch(bobID, J{"op": "replace", "value": J{driveSchema: J{"storageTier": "Power users"}}})
	if n := maxSpace("bob@acme.test"); n != 8*mib {
		t.Fatalf("after the Okta-style change: %d", n)
	}
	// Bob's open apps hear of it, with no sign-out.
	if ev := bobClient.ok("GET", "/core/v4/events/latest", nil); ev["EventID"] == nil {
		t.Fatalf("events: %v", ev)
	}

	// While a tier sets bob's storage, it is not changed by hand.
	alice.refused("PUT", "/core/v4/members/"+bobMember+"/quota", J{"MaxSpace": 3 * mib}, 422, 2011)
	alice.ok("PUT", "/core/v4/members/m-carol/quota", J{"MaxSpace": 3 * mib})

	// Resizing a tier resizes everyone on it.
	if got := alice.ok("PUT", tiers+"/Power%20users", J{"MaxSpace": 4 * mib}); got["Tiers"].([]any)[1].(J)["Members"].(float64) != 1 {
		t.Fatalf("after the resize: %v", got)
	}
	if n := maxSpace("bob@acme.test"); n != 4*mib {
		t.Fatalf("after the resize: %d", n)
	}
	// A tier the organization has no room for is refused whole.
	alice.refused("PUT", tiers+"/Power%20users", J{"MaxSpace": 40 * mib}, 422, 2011)
	alice.ok("POST", tiers, J{"Name": "Huge", "MaxSpace": 39 * mib})
	if res := want(403, "", "PATCH", "/Users/"+bobID, J{"Operations": []J{{"op": "replace", "path": driveSchema + ":storageTier", "value": "Huge"}}}); !strings.Contains(res["detail"].(string), "storage") {
		t.Fatalf("too large: %v", res)
	}
	if n := maxSpace("bob@acme.test"); n != 4*mib {
		t.Fatalf("a refused tier changed bob's storage: %d", n)
	}
	if got := want(200, "", "GET", "/Users/"+bobID, nil); got[driveSchema].(J)["storageTier"] != "Power users" {
		t.Fatalf("a refused tier was kept: %v", got)
	}
	// A storage check never holds back a deactivation: the tier waits
	// until the entry is active again, and then has to fit.
	// A tier sent with a deactivation, even one Drive does not have, is
	// left for the activation.
	if got := patch(bobID, J{"op": "replace", "value": J{"active": false, driveSchema: J{"storageTier": "Gold"}}}); got[driveSchema].(J)["storageTier"] != "Power users" {
		t.Fatalf("an inactive entry's tier changed: %v", got)
	}
	bobClient.refused("GET", "/core/v4/users", nil, 401, 401)
	want(403, "", "PATCH", "/Users/"+bobID, J{"Operations": []J{{"op": "replace", "value": J{"active": true, driveSchema: J{"storageTier": "Huge"}}}}})
	patch(bobID, J{"op": "replace", "value": J{"active": true, driveSchema: J{"storageTier": "Power users"}}})
	if status, sess = ssoSignIn("bob@acme.test"); status != 200 {
		t.Fatalf("bob after reactivation: %d", status)
	}
	bobClient = anon.as(sess["UID"].(string), sess["AccessToken"].(string))
	if u := bobClient.ok("GET", "/core/v4/users", nil)["User"].(J); u["MaxSpace"].(float64) != float64(4*mib) {
		t.Fatalf("bob's storage after reactivation: %v", u["MaxSpace"])
	}
	if n := maxSpace("bob@acme.test"); n != 4*mib {
		t.Fatalf("after reactivation: %d", n)
	}
	// The operator does not change it behind the tier's back.
	var bobUser string
	st.SystemQ("test").QueryRow(`SELECT id FROM users WHERE name='bob@acme.test'`).Scan(&bobUser)
	admin.want(409, "PUT", "/api/users/"+bobUser+"/quota", J{"MaxSpace": 3 * mib})
	// The same attribute twice is refused; two spellings resolve the same
	// way every time.
	want(400, "invalidSyntax", "PATCH", "/Users/"+bobID, J{"Operations": []J{{"op": "replace", "value": J{"active": true, "Active": true}}}})
	want(400, "invalidValue", "PATCH", "/Users/"+bobID, J{"Operations": []J{{"op": "replace", "path": "displayName", "value": "Pay\u202egnp.exe"}}})

	// No tier from the provider: the default, for members who sign in
	// through it. Carol has a password: her storage stays hers.
	alice.ok("PUT", tiers+"/standard", J{"Default": 1})
	if n := maxSpace("carol"); n != 3*mib {
		t.Fatalf("the default changed carol's storage: %d", n)
	}
	patch(bobID, J{"op": "remove", "path": driveSchema + ":storageTier"})
	if n := maxSpace("bob@acme.test"); n != 2*mib {
		t.Fatalf("on the default: %d", n)
	}
	alice.ok("PUT", tiers+"/Power%20users", J{"Default": 1})
	if n := maxSpace("bob@acme.test"); n != 4*mib {
		t.Fatalf("on the new default: %d", n)
	}
	// A tier in use, or the default, is not removed.
	alice.refused("DELETE", tiers+"/Power%20users", nil, 422, 2011)
	alice.ok("PUT", tiers+"/standard", J{"Default": 1})
	patch(bobID, J{"op": "add", "path": driveSchema + ":storageTier", "value": "Power users"})
	alice.ok("PUT", tiers+"/standard", J{"Default": 0})
	alice.refused("DELETE", tiers+"/Power%20users", nil, 422, 2011)
	alice.ok("DELETE", tiers+"/huge", nil)
	alice.refused("DELETE", tiers+"/huge", nil, 422, 2501)
	// No tier at all: the storage stays as it is, and is set by hand again.
	patch(bobID, J{"op": "remove", "path": driveSchema})
	if n := maxSpace("bob@acme.test"); n != 4*mib {
		t.Fatalf("leaving every tier changed bob's storage: %d", n)
	}
	alice.ok("PUT", "/core/v4/members/"+bobMember+"/quota", J{"MaxSpace": 5 * mib})
	alice.ok("DELETE", tiers+"/Power%20users", nil)

	// The owner's storage is never the provider's.
	aliceEntry := want(200, "", "GET", "/Users?filter="+url.QueryEscape(`userName eq "alice@acme.test"`), nil)["Resources"].([]any)[0].(J)
	before := maxSpace("alice")
	patch(aliceEntry["id"].(string), J{"op": "replace", "path": driveSchema + ":storageTier", "value": "standard"})
	if n := maxSpace("alice"); n != before {
		t.Fatalf("the provider changed the owner's storage: %d", n)
	}
	// Null removes, as a remove does.
	patch(aliceEntry["id"].(string), J{"op": "replace", "path": driveSchema, "value": nil})
	if got := want(200, "", "GET", "/Users/"+aliceEntry["id"].(string), nil); got[driveSchema] != nil {
		t.Fatalf("null did not clear: %v", got)
	}

	// Lowering a tier below what someone stores keeps their files: only
	// new uploads stop.
	patch(bobID, J{"op": "replace", "path": driveSchema + ":storageTier", "value": "standard"})
	alice.ok("PUT", tiers+"/standard", J{"MaxSpace": 1})
	if n := maxSpace("bob@acme.test"); n != 1 {
		t.Fatalf("after lowering: %d", n)
	}

	// HR attributes, as Entra ID sends them (flattened keys, a manager as a
	// string) and as Okta does (the extension's object).
	got = patch(bobID,
		J{"op": "Add", "value": J{enterpriseSchema + ":department": "Sales", "title": "Lead", "name.givenName": "Robert"}},
		J{"op": "Add", "path": enterpriseSchema + ":manager", "value": "mgr-1"})
	ent, _ := got[enterpriseSchema].(J)
	if ent == nil || ent["department"] != "Sales" || ent["manager"].(J)["value"] != "mgr-1" || got["title"] != "Lead" ||
		got["name"].(J)["givenName"] != "Robert" || !strings.Contains(strings.Join(toStrings(got["schemas"]), " "), enterpriseSchema) {
		t.Fatalf("enterprise attributes: %v", got)
	}
	got = patch(bobID, J{"op": "replace", "value": J{enterpriseSchema: J{"employeeNumber": "42", "manager": J{"value": "mgr-2"}}}})
	if ent := got[enterpriseSchema].(J); ent["employeeNumber"] != "42" || ent["manager"].(J)["value"] != "mgr-2" || ent["department"] != "Sales" {
		t.Fatalf("enterprise object: %v", got)
	}
	want(400, "invalidValue", "PATCH", "/Users/"+bobID, J{"Operations": []J{{"op": "replace", "path": "title", "value": "a\u0000b"}}})
	want(400, "invalidValue", "PATCH", "/Users/"+bobID, J{"Operations": []J{{"op": "replace", "path": enterpriseSchema + ":department", "value": 7}}})
	want(400, "invalidValue", "PATCH", "/Users/"+bobID, J{"Operations": []J{{"op": "replace", "path": enterpriseSchema, "value": "x"}}})
	got = patch(bobID, J{"op": "remove", "path": enterpriseSchema + ":manager"})
	if _, ok := got[enterpriseSchema].(J)["manager"]; ok {
		t.Fatalf("manager removed: %v", got)
	}
	// PUT replaces everything: what it leaves out is cleared.
	got = want(200, "", "PUT", "/Users/"+bobID, J{"userName": "bob@acme.test", "name": J{"givenName": "Bob"}, "active": true})
	if got[enterpriseSchema] != nil || got[driveSchema] != nil || got["title"] != nil {
		t.Fatalf("after PUT: %v", got)
	}

	// The provider can discover the extensions.
	if got := want(200, "", "GET", "/Schemas", nil); got["totalResults"].(float64) != 3 || got["Resources"].([]any)[2].(J)["id"] != driveSchema {
		t.Fatalf("schemas: %v", got)
	}
	if got := want(200, "", "GET", "/ResourceTypes", nil); len(got["Resources"].([]any)[0].(J)["schemaExtensions"].([]any)) != 2 {
		t.Fatalf("resource types: %v", got)
	}

	// Everything is in the audit log.
	for action, n := range map[string]int{"storage.tier_create": 3, "storage.tier_update": 6, "storage.tier_delete": 2,
		"scim.user_storage_tier": 10} {
		if got := audits(action); got != n {
			t.Errorf("%d audit rows for %s, want %d", got, action, n)
		}
	}
	if audits("storage.tier_applied") < 8 || audits("storage.tier_released") != 2 {
		t.Errorf("applied %d, released %d", audits("storage.tier_applied"), audits("storage.tier_released"))
	}
	var over int
	st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM audit_events WHERE tenant_id=? AND action='storage.tier_applied' AND target COLLATE "C" ILIKE '%max_space=1,%'`, acme).Scan(&over)
	if over != 1 {
		t.Errorf("the lowering is not in the audit log: %d", over)
	}
}
