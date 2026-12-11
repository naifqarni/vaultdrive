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

// An organization's identity provider provisions its users over SCIM: it
// decides who gets an account at their first single sign-on, and
// deactivating a user there ends their access here at once.
func TestSCIMProvisioning(t *testing.T) {
	idp := newFakeIdP(t)
	c, st, _, admin := newAdminServer(t, server.Config{SignupQuota: 1 << 20})
	signIn := func(name, email string) *client {
		if _, err := account.Create(st, account.Params{Name: name, Email: email, Password: []byte("correct horse"), MaxSpace: 1 << 20}); err != nil {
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
	mallory := signIn("mallory", "mallory@rival.test")
	signIn("zed", "zed@acme.test") // on the domain, in no organization
	alice.ok("PUT", "/core/v4/organizations/name", J{"Name": "Acme"})
	mallory.ok("PUT", "/core/v4/organizations/name", J{"Name": "Rival"})
	var acme, rival string
	for _, o := range admin.ok("GET", "/api/organizations", nil)["Organizations"].([]any) {
		if o.(J)["Name"] == "Acme" {
			acme = o.(J)["ID"].(string)
		} else {
			rival = o.(J)["ID"].(string)
		}
	}
	if _, err := st.SystemQ("test").Exec(`INSERT INTO org_members(id,org_id,user_id,role,private,created) VALUES('m-carol',?,(SELECT id FROM users WHERE name='carol'),1,1,1)`, acme); err != nil {
		t.Fatal(err)
	}
	anon := c.as("", "")
	token, rivalToken := "acme-scim-token-0123456789abcdef", "rival-scim-token-0123456789abcdef"

	// The settings are the administrators'.
	anon.refused("GET", "/core/v4/organizations/scim", nil, 401, 401)
	anon.refused("POST", "/core/v4/organizations/scim", J{"Password": token}, 401, 401)
	anon.refused("PUT", "/core/v4/organizations/scim", J{"State": 0}, 401, 401)
	carol.refused("GET", "/core/v4/organizations/scim", nil, 403, 2011)
	carol.refused("POST", "/core/v4/organizations/scim", J{"Password": token}, 403, 2011)
	carol.refused("PUT", "/core/v4/organizations/scim", J{"State": 0}, 403, 2011)
	if got := alice.ok("GET", "/core/v4/organizations/scim", nil); got["State"].(float64) != 0 || got["SCIMBaseURL"] != c.base+"/api/scim/v2" {
		t.Fatalf("before: %v", got)
	}
	// Provisioning makes single sign-on users, so that comes first.
	alice.refused("POST", "/core/v4/organizations/scim", J{"Password": token}, 422, 2011)
	admin.ok("PUT", "/api/organizations/"+acme+"/sso", J{"Domain": "acme.test", "Issuer": idp.URL, "ClientID": "vaultdrive", "ClientSecret": "idp-secret"})
	admin.ok("PUT", "/api/organizations/"+rival+"/sso", J{"Domain": "rival.test", "Issuer": idp.URL, "ClientID": "vaultdrive", "ClientSecret": "idp-secret"})
	alice.refused("POST", "/core/v4/organizations/scim", J{"Password": "short"}, 422, 2001)
	alice.refused("PUT", "/core/v4/organizations/scim", J{"State": 7}, 422, 2001)

	scim := func(tok, method, path string, body any) (int, J) {
		t.Helper()
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		status, hdr, res := anon.callRaw(method, "/scim/v2"+path, raw, map[string]string{"Authorization": "Bearer " + tok})
		out := J{}
		if len(res) > 0 {
			if ct := hdr.Get("Content-Type"); ct != "application/scim+json" {
				t.Fatalf("%s %s: content type %q", method, path, ct)
			}
			if err := json.Unmarshal(res, &out); err != nil {
				t.Fatalf("%s %s: %d %q", method, path, status, res)
			}
		}
		return status, out
	}
	want := func(status int, scimType, tok, method, path string, body any) J {
		t.Helper()
		got, res := scim(tok, method, path, body)
		if got != status || (scimType != "" && res["scimType"] != scimType) {
			t.Fatalf("%s %s: %d %v, want %d %s", method, path, got, res, status, scimType)
		}
		return res
	}
	// Every route wants a token; before provisioning is on there is none.
	routes := [][2]string{{"GET", "/ServiceProviderConfig"}, {"GET", "/ResourceTypes"}, {"GET", "/Schemas"}, {"GET", "/Users"},
		{"POST", "/Users"}, {"GET", "/Users/x"}, {"PUT", "/Users/x"}, {"PATCH", "/Users/x"}, {"DELETE", "/Users/x"}, {"GET", "/Groups"}}
	for _, r := range routes {
		for _, tok := range []string{"", token, "not-the-token-0123456789abcdef"} {
			if res := want(401, "", tok, r[0], r[1], J{}); res["status"] != "401" || res["schemas"].([]any)[0] != "urn:ietf:params:scim:api:messages:2.0:Error" {
				t.Fatalf("%v unauthorized: %v", r, res)
			}
		}
	}

	// A token can deactivate every member, so making one asks for the
	// administrator's password.
	alice.refused("POST", "/core/v4/organizations/scim", J{"Password": token}, 403, 9101)
	alice.refused("PUT", "/core/v4/organizations/scim", J{"State": 1, "Password": token}, 403, 9101)
	alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
	mallory.ok("PUT", "/core/v4/users/unlock", mallory.proof("correct horse"))
	if got := alice.ok("POST", "/core/v4/organizations/scim", J{"Password": token}); got["State"].(float64) != 1 || got["SCIMBaseURL"] != c.base+"/api/scim/v2" {
		t.Fatalf("on: %v", got)
	}
	mallory.ok("POST", "/core/v4/organizations/scim", J{"Password": rivalToken})
	var stored string
	st.SystemQ("test").QueryRow(`SELECT token_hash FROM scim_tokens WHERE org_id=?`, acme).Scan(&stored)
	if stored == "" || strings.Contains(stored, token) {
		t.Fatalf("the token is stored as %q", stored)
	}

	// What the provider can discover.
	if got := want(200, "", token, "GET", "/ServiceProviderConfig", nil); got["patch"].(J)["supported"] != true || got["bulk"].(J)["supported"] != false {
		t.Fatalf("config: %v", got)
	}
	if got := want(200, "", token, "GET", "/ResourceTypes", nil); got["totalResults"].(float64) != 1 || got["Resources"].([]any)[0].(J)["endpoint"] != "/Users" {
		t.Fatalf("resource types: %v", got)
	}
	if got := want(200, "", token, "GET", "/Schemas", nil); got["Resources"].([]any)[0].(J)["id"] != "urn:ietf:params:scim:schemas:core:2.0:User" {
		t.Fatalf("schemas: %v", got)
	}
	if got := want(200, "", token, "GET", "/Groups", nil); got["totalResults"].(float64) != 0 || len(got["Resources"].([]any)) != 0 {
		t.Fatalf("groups: %v", got)
	}

	// The members who were here already are in the directory, to be matched.
	list := want(200, "", token, "GET", "/Users", nil)
	if list["totalResults"].(float64) != 2 || list["startIndex"].(float64) != 1 || list["itemsPerPage"].(float64) != 2 {
		t.Fatalf("directory: %v", list)
	}
	find := func(tok, userName string) J {
		t.Helper()
		got := want(200, "", tok, "GET", "/Users?filter="+url.QueryEscape(`userName eq "`+userName+`"`), nil)
		if got["totalResults"].(float64) == 0 {
			return nil
		}
		return got["Resources"].([]any)[0].(J)
	}
	carolEntry := find(token, "Carol@acme.test")
	if carolEntry == nil || carolEntry["userName"] != "carol@acme.test" || carolEntry["active"] != true ||
		carolEntry["emails"].([]any)[0].(J)["value"] != "carol@acme.test" ||
		carolEntry["meta"].(J)["location"] != c.base+"/api/scim/v2/Users/"+carolEntry["id"].(string) {
		t.Fatalf("carol: %v", carolEntry)
	}
	carolID := carolEntry["id"].(string)
	if find(token, "nobody@acme.test") != nil || find(token, "zed@acme.test") != nil {
		t.Fatal("the directory lists someone who is not a member")
	}
	if got := want(200, "", token, "GET", "/Users?startIndex=2&count=1", nil); got["itemsPerPage"].(float64) != 1 || got["totalResults"].(float64) != 2 {
		t.Fatalf("second page: %v", got)
	}
	want(400, "invalidFilter", token, "GET", "/Users?filter="+url.QueryEscape(`title co "x"`), nil)

	// Provisioning a user.
	bob := J{"schemas": []string{"urn:ietf:params:scim:schemas:core:2.0:User"}, "userName": "Bob@acme.test", "externalId": "idp-7",
		"name": J{"givenName": "Bob", "familyName": "Builder"}, "emails": []J{{"value": "bob@acme.test", "primary": true}}, "active": true}
	want(400, "invalidSyntax", token, "POST", "/Users", nil)
	want(400, "invalidValue", token, "POST", "/Users", J{})
	want(400, "invalidValue", token, "POST", "/Users", J{"userName": "bob"})
	want(400, "invalidValue", token, "POST", "/Users", J{"userName": "bob@rival.test"})
	want(409, "uniqueness", token, "POST", "/Users", J{"userName": "carol@acme.test"})
	want(409, "uniqueness", token, "POST", "/Users", J{"userName": "zed@acme.test"}) // somebody's own account
	made := want(201, "", token, "POST", "/Users", bob)
	bobID, _ := made["id"].(string)
	if bobID == "" || made["userName"] != "bob@acme.test" || made["externalId"] != "idp-7" || made["active"] != true ||
		made["name"].(J)["givenName"] != "Bob" || made["meta"].(J)["resourceType"] != "User" {
		t.Fatalf("provisioned: %v", made)
	}
	want(409, "uniqueness", token, "POST", "/Users", bob)
	if got := want(200, "", token, "GET", "/Users/"+bobID, nil); got["userName"] != "bob@acme.test" {
		t.Fatalf("read: %v", got)
	}
	if got := want(200, "", token, "GET", "/Users?filter="+url.QueryEscape(`externalId eq "idp-7"`), nil); got["totalResults"].(float64) != 1 {
		t.Fatalf("by external id: %v", got)
	}
	want(404, "", token, "GET", "/Users/nope", nil)
	// No account yet: that is made in bob's browser.
	if n := countUsers(t, st); n != 4 {
		t.Fatalf("%d accounts after provisioning", n)
	}

	// The other organization's token sees and changes none of it.
	if got := want(200, "", rivalToken, "GET", "/Users", nil); got["totalResults"].(float64) != 1 {
		t.Fatalf("rival directory: %v", got)
	}
	if find(rivalToken, "bob@acme.test") != nil {
		t.Fatal("another organization's token finds bob")
	}
	for _, r := range [][2]string{{"GET", ""}, {"PUT", ""}, {"PATCH", ""}, {"DELETE", ""}} {
		want(404, "", rivalToken, r[0], "/Users/"+bobID, J{"userName": "bob@acme.test", "active": false,
			"Operations": []J{{"op": "replace", "path": "active", "value": false}}})
	}
	want(400, "invalidValue", rivalToken, "POST", "/Users", J{"userName": "eve@acme.test"})

	// The organization gets its key, so that new members can get theirs.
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
	alice.ok("PUT", "/core/v4/organizations/keys/signature", J{"AddressID": alice.primaryAddressID(), "Signature": "fp-signature"})

	ssoSignIn := func(email string) (int, J) {
		t.Helper()
		status, loc := idp.signInAt(t, c.base, ssoChallenge(t, anon, email), J{"email": email, "email_verified": true, "name": "From The Token"}, nil)
		if status != 302 {
			return status, nil
		}
		frag, _ := url.ParseQuery(loc.Fragment)
		return anon.call("POST", "/core/v4/auth", J{"SSOResponseToken": frag.Get("token"), "PersistentCookies": 0})
	}
	// With provisioning on, the provider vouching for an address is not
	// enough: it has to have provisioned it.
	if status, _ := ssoSignIn("dave@acme.test"); status != 403 {
		t.Fatalf("an address that was not provisioned signed in: %d", status)
	}
	// A provisioned, deactivated address gets no account either.
	want(200, "", token, "PATCH", "/Users/"+bobID, J{"schemas": []string{"urn:ietf:params:scim:api:messages:2.0:PatchOp"},
		"Operations": []J{{"op": "Replace", "path": "active", "value": "False"}}})
	if status, _ := ssoSignIn("bob@acme.test"); status != 403 {
		t.Fatalf("a deactivated address signed in: %d", status)
	}
	if got := want(200, "", token, "PATCH", "/Users/"+bobID, J{"Operations": []J{{"op": "replace", "value": J{"active": true}}}}); got["active"] != true {
		t.Fatalf("reactivated: %v", got)
	}
	status, sess := ssoSignIn("bob@acme.test")
	if status != 200 {
		t.Fatalf("bob's first sign-in: %d %v", status, sess)
	}
	bobClient := anon.as(sess["UID"].(string), sess["AccessToken"].(string))
	if u := bobClient.ok("GET", "/core/v4/users", nil)["User"].(J); u["DisplayName"] != "Bob Builder" || u["Email"] != "bob@acme.test" {
		t.Fatalf("bob's account: %v", u)
	}

	// Changes to an entry.
	want(400, "mutability", token, "PATCH", "/Users/"+bobID, J{"Operations": []J{{"op": "replace", "path": "userName", "value": "robert@acme.test"}}})
	want(400, "mutability", token, "PUT", "/Users/"+bobID, merge(bob, J{"userName": "robert@acme.test"}))
	want(400, "invalidSyntax", token, "PATCH", "/Users/"+bobID, J{"Operations": []J{}})
	want(400, "invalidSyntax", token, "PATCH", "/Users/"+bobID, J{"Operations": []J{{"op": "move", "path": "active", "value": true}}})
	want(400, "invalidValue", token, "PATCH", "/Users/"+bobID, J{"Operations": []J{{"op": "replace", "path": "active", "value": 3}}})
	want(404, "", token, "PATCH", "/Users/nope", J{"Operations": []J{{"op": "replace", "path": "active", "value": false}}})
	want(404, "", token, "PUT", "/Users/nope", bob)
	if got := want(200, "", token, "PATCH", "/Users/"+bobID, J{"Operations": []J{
		{"op": "replace", "path": "name.familyName", "value": "Baumeister"},
		{"op": "add", "path": "title", "value": "Site lead"}, // not kept, not an error
	}}); got["name"].(J)["familyName"] != "Baumeister" || got["name"].(J)["givenName"] != "Bob" {
		t.Fatalf("renamed: %v", got)
	}
	if u := bobClient.ok("GET", "/core/v4/users", nil)["User"].(J); u["DisplayName"] != "Bob Baumeister" {
		t.Fatalf("the account did not follow the rename: %v", u["DisplayName"])
	}
	// Carol has a password: her name is her own.
	want(200, "", token, "PATCH", "/Users/"+carolID, J{"Operations": []J{{"op": "replace", "path": "displayName", "value": "C. From The Directory"}}})
	if u := carol.ok("GET", "/core/v4/users", nil)["User"].(J); u["DisplayName"] == "C. From The Directory" {
		t.Fatal("the provider renamed an account that has a password")
	}

	// Deactivating ends access at once; reactivating gives it back.
	if got := want(200, "", token, "PUT", "/Users/"+bobID, merge(bob, J{"active": false})); got["active"] != false {
		t.Fatalf("deactivated: %v", got)
	}
	bobClient.refused("GET", "/core/v4/users", nil, 401, 401)
	if status, _ := ssoSignIn("bob@acme.test"); status == 200 {
		t.Fatal("a deactivated user signed in")
	}
	want(200, "", token, "PATCH", "/Users/"+carolID, J{"Operations": []J{{"op": "replace", "value": J{"active": false}}}})
	carol.refused("GET", "/core/v4/users", nil, 401, 401)
	if status, _ := c.as("", "").login("carol", "correct horse"); status == 200 {
		t.Fatal("a deactivated member signed in with her password")
	}
	// The operator unsuspending the organization does not undo the provider.
	admin.ok("POST", "/api/organizations/"+acme+"/unsuspend", nil)
	if status, _ := c.as("", "").login("carol", "correct horse"); status == 200 {
		t.Fatal("unsuspending the organization reactivated a user the provider deactivated")
	}
	want(200, "", token, "PUT", "/Users/"+bobID, bob)
	if status, _ := ssoSignIn("bob@acme.test"); status != 200 {
		t.Fatalf("a reactivated user is refused: %d", status)
	}
	want(200, "", token, "PATCH", "/Users/"+carolID, J{"Operations": []J{{"op": "replace", "path": "active", "value": true}}})
	if status, _ := c.as("", "").login("carol", "correct horse"); status != 200 {
		t.Fatal("a reactivated member cannot sign in")
	}
	// Reactivating does not lift a suspension the operator made.
	var carolUser string
	st.SystemQ("test").QueryRow(`SELECT id FROM users WHERE name='carol'`).Scan(&carolUser)
	admin.ok("POST", "/api/users/"+carolUser+"/suspend", nil)
	want(200, "", token, "PATCH", "/Users/"+carolID, J{"Operations": []J{{"op": "replace", "path": "active", "value": true}}})
	if status, _ := c.as("", "").login("carol", "correct horse"); status == 200 {
		t.Fatal("the provider lifted the operator's suspension")
	}
	admin.ok("POST", "/api/users/"+carolUser+"/unsuspend", nil)

	// The owner cannot be locked out by the provider.
	aliceID := find(token, "alice@acme.test")["id"].(string)
	want(400, "mutability", token, "PATCH", "/Users/"+aliceID, J{"Operations": []J{{"op": "replace", "path": "active", "value": false}}})
	want(400, "mutability", token, "DELETE", "/Users/"+aliceID, nil)
	if alice.ok("GET", "/core/v4/users", nil)["User"] == nil {
		t.Fatal("the owner lost access")
	}

	// Deleting an entry suspends the account and keeps its data.
	if status, res := scim(token, "DELETE", "/Users/"+bobID, nil); status != 204 || len(res) != 0 {
		t.Fatalf("delete: %d %v", status, res)
	}
	want(404, "", token, "GET", "/Users/"+bobID, nil)
	want(404, "", token, "DELETE", "/Users/"+bobID, nil)
	if status, _ := ssoSignIn("bob@acme.test"); status == 200 {
		t.Fatal("a removed user signed in")
	}
	if n := countUsers(t, st); n != 5 {
		t.Fatalf("%d accounts after the removal", n)
	}
	// Still a member, so still in the directory, inactive.
	if again := find(token, "bob@acme.test"); again == nil || again["active"] != false {
		t.Fatalf("bob after the removal: %v", again)
	}

	// The audit log has the provider's changes and the administrators'.
	for action, n := range map[string]int{"scim.user_provision": 1, "scim.user_deactivate": 3, "scim.user_reactivate": 3, "scim.user_remove": 1,
		"organization.scim_change": 1} {
		var logged int
		st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM audit_events WHERE tenant_id=? AND action=?`, acme, action).Scan(&logged)
		if logged != n {
			t.Errorf("%d audit rows for %s, want %d", logged, action, n)
		}
	}

	// A new token replaces the old one; off refuses both and keeps the directory.
	alice.ok("PUT", "/core/v4/organizations/scim", J{"State": 1, "Password": token + "-second"})
	want(401, "", token, "GET", "/Users", nil)
	want(200, "", token+"-second", "GET", "/Users", nil)
	if got := alice.ok("PUT", "/core/v4/organizations/scim", J{"State": 0}); got["State"].(float64) != 0 || got["Users"].(float64) != 3 {
		t.Fatalf("off: %v", got)
	}
	want(401, "", token+"-second", "GET", "/Users", nil)
	// Off, single sign-on makes accounts for new addresses again.
	if status, _ := ssoSignIn("dave@acme.test"); status != 200 {
		t.Fatalf("with provisioning off, a new address is refused: %d", status)
	}
	// The other organization's provisioning is untouched.
	want(200, "", rivalToken, "GET", "/Users", nil)

	// While the operator has an organization suspended, its provider can
	// neither change its directory nor bring in a new user.
	admin.ok("POST", "/api/organizations/"+rival+"/suspend", nil)
	want(403, "", rivalToken, "GET", "/Users", nil)
	admin.ok("POST", "/api/organizations/"+rival+"/unsuspend", nil)
	want(200, "", rivalToken, "GET", "/Users", nil)
	admin.ok("POST", "/api/organizations/"+acme+"/suspend", nil)
	if status, _ := ssoSignIn("erin@acme.test"); status == 200 {
		t.Fatal("a new user joined a suspended organization")
	}
	if status, _ := ssoSignIn("dave@acme.test"); status == 200 {
		t.Fatal("a member of a suspended organization signed in")
	}
	admin.ok("POST", "/api/organizations/"+acme+"/unsuspend", nil)
	if status, _ := ssoSignIn("erin@acme.test"); status != 200 {
		t.Fatalf("after the suspension, a new address is refused: %d", status)
	}
}
