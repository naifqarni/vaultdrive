package server_test

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/ProtonMail/gopenpgp/v2/crypto"
	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// giveOrgKey sets up an organization key and identity for an administrator,
// which is what makes an organization of one a real organization.
func giveOrgKey(t *testing.T, admin *client, password, name string) {
	t.Helper()
	key, err := admin.unlockUserKey(password)
	if err != nil {
		t.Fatal(err)
	}
	kr, _ := crypto.NewKeyRing(key)
	orgToken := randomToken()
	_, orgArm := lockedKey(t, "org", orgToken)
	tokenArm, tokenSig := encryptSigned(t, kr, kr, orgToken)
	admin.ok("PUT", "/core/v4/users/unlock", admin.proof(password))
	admin.ok("POST", "/core/v4/organizations/keys", J{"PrivateKey": orgArm, "Signature": tokenSig, "Token": tokenArm, "Members": []J{},
		"AdminInvitations": []J{}, "AdminActivations": []J{}, "GroupAddressKeyTokens": []J{}, "IsKeyReset": false})
	admin.ok("PUT", "/core/v4/organizations/keys/signature", J{"AddressID": admin.primaryAddressID(), "Signature": "fp-signature"})
	admin.ok("PUT", "/core/v4/organizations/name", J{"Name": name})
}

// Isolation between two organizations that each have an administrator, a
// key, and members (docs/system-map.md, step 15). TestCrossTenantIsolation
// covers files between accounts; this covers what an organization adds:
// members, their devices, the unprivatization records and the identity
// provider.
//
// Acme has an administrator (alice) and a member who signed in through its
// identity provider (bob), with a device waiting for an administrator.
// Mallory administers another organization. She calls every route with
// Acme's member and device IDs and must not succeed, nor be able to tell
// them from IDs that exist nowhere; and nothing she can list names anyone
// from Acme.
func TestCrossOrganizationIsolation(t *testing.T) {
	idp := newFakeIdP(t)
	alice, st, srv, admin := newAdminServer(t, server.Config{SignupQuota: 1 << 20})
	mallory := alice.as("", "")
	for _, u := range []struct {
		c           *client
		name, email string
	}{{alice, "alice", "alice@acme.test"}, {mallory, "mallory", "mallory@rival.test"}} {
		if _, err := account.Create(st, account.Params{Name: u.name, Email: u.email, Password: []byte("correct horse"), MaxSpace: 64 << 20}); err != nil {
			t.Fatal(err)
		}
		if status, _ := u.c.login(u.name, "correct horse"); status != 200 {
			t.Fatalf("login %s", u.name)
		}
	}
	giveOrgKey(t, alice, "correct horse", "Acme")
	giveOrgKey(t, mallory, "correct horse", "Rival")
	var acme, rival string
	st.SystemQ("test").QueryRow(`SELECT tenant_id FROM users WHERE name='alice'`).Scan(&acme)
	st.SystemQ("test").QueryRow(`SELECT tenant_id FROM users WHERE name='mallory'`).Scan(&rival)
	if acme == "" || acme == rival {
		t.Fatalf("organizations: %q %q", acme, rival)
	}

	// Bob joins Acme through its identity provider and asks for a device.
	admin.ok("PUT", "/api/organizations/"+acme+"/sso", J{"Domain": "acme.test", "Issuer": idp.URL, "ClientID": "vaultdrive", "ClientSecret": "idp-secret"})
	anon := alice.as("", "")
	_, loc := idp.signInAt(t, alice.base, ssoChallenge(t, anon, "bob@acme.test"), J{"email": "bob@acme.test", "email_verified": true, "name": "Bob"}, nil)
	frag, _ := url.ParseQuery(loc.Fragment)
	sess := anon.ok("POST", "/core/v4/auth", J{"SSOResponseToken": frag.Get("token")})
	bob := anon.as(sess["UID"].(string), sess["AccessToken"].(string))
	dev := bob.ok("POST", "/auth/v4/devices", J{"Name": "Firefox", "ConfirmationCodeVersion": 1})["AuthDevice"].(J)
	deviceID := dev["ID"].(string)
	if _, err := st.SystemQ("test").Exec(`UPDATE auth_devices SET state=3, activation_token='secret-activation' WHERE id=?`, deviceID); err != nil {
		t.Fatal(err)
	}
	var bobMember, aliceMember string
	st.SystemQ("test").QueryRow(`SELECT id FROM org_members WHERE user_id=?`, sess["UserID"]).Scan(&bobMember)
	aliceMember = alice.ok("GET", "/core/v4/members/me", nil)["Member"].(J)["ID"].(string)
	if p := alice.ok("GET", "/core/v4/members/devices/pending", nil)["MemberAuthDevices"].([]any); len(p) != 1 {
		t.Fatalf("Acme's administrator does not see the waiting device: %v", p)
	}

	// Mallory, with Acme's IDs in every path parameter.
	param := regexp.MustCompile(`\{([^}]+)\}`)
	missing := func(name string) string { return "missing-" + name + "-0000000000000000" }
	type result struct {
		status int
		code   any
	}
	call := func(method, path string) result {
		var body any
		if method != "GET" && method != "DELETE" {
			body = J{}
		}
		status, res := mallory.call(method, path, body)
		return result{status, res["Code"]}
	}
	var leaks, oracles []string
	tested := 0
	for _, member := range []string{bobMember, aliceMember} {
		ids := map[string]string{"id": member, "memberID": member, "deviceId": deviceID, "userID": sess["UserID"].(string)}
		for _, r := range srv.Routes() {
			method, path, _ := strings.Cut(r, " ")
			if _, ok := isolationNotTenantData[r]; ok || isolationPublic.MatchString(r) {
				continue
			}
			uses := false
			foreign := param.ReplaceAllStringFunc(path, func(m string) string {
				if id, ok := ids[m[1:len(m)-1]]; ok {
					uses = true
					return id
				}
				return missing(m[1 : len(m)-1])
			})
			// Only routes under the organization, account and sign-in
			// APIs: the same parameter names mean files elsewhere.
			if !uses || strings.HasPrefix(path, "/drive/") || strings.HasPrefix(path, "/docs/") || strings.HasPrefix(path, "/photos/") {
				continue
			}
			ghost := param.ReplaceAllStringFunc(path, func(m string) string { return missing(m[1 : len(m)-1]) })
			got := call(method, foreign)
			tested++
			if code, _ := got.code.(float64); got.status == 200 && (code == 1000 || code == 1001) {
				leaks = append(leaks, fmt.Sprintf("%s -> %d %v", r, got.status, got.code))
				continue
			}
			if want := call(method, ghost); got != want {
				oracles = append(oracles, fmt.Sprintf("%s: foreign %d/%v, missing %d/%v", r, got.status, got.code, want.status, want.code))
			}
		}
	}
	t.Logf("cross-organization: %d calls with another organization's member and device IDs", tested)
	if tested < 40 {
		t.Errorf("only %d routes take a member or device ID; the sweep is not reaching them", tested)
	}
	if len(leaks) > 0 {
		t.Errorf("%d routes answered another organization's IDs with success:\n  %s", len(leaks), strings.Join(leaks, "\n  "))
	}
	if len(oracles) > 0 {
		t.Errorf("%d routes tell another organization's object from a missing one:\n  %s", len(oracles), strings.Join(oracles, "\n  "))
	}

	// Nothing Mallory can list names anyone or anything of Acme.
	for _, path := range []string{
		"/core/v4/members", "/core/v4/members?Page=0&PageSize=100", "/core/v4/members/devices/pending", "/core/v4/members/search/summary?q=acme",
		"/core/v4/members/search/summary?q=bob", "/contacts/v4/contacts/emails", "/contacts/v4/contacts/emails?Email=bob@acme.test",
		"/core/v4/organizations", "/core/v4/organizations/keys", "/core/v4/organizations/settings", "/auth/v4/devices",
		"/core/v4/saml/configs", "/core/v4/organizations/keys/signature", "/core/v4/members/me",
	} {
		status, res := mallory.call("GET", path, nil)
		text := strings.ToLower(fmt.Sprint(res))
		// Whole values, not short words: armored keys are random letters.
		for _, secret := range []string{"acme.test", "name:acme", "name:bob", strings.ToLower(deviceID), strings.ToLower(bobMember), strings.ToLower(aliceMember), "secret-activation", strings.ToLower(acme)} {
			if strings.Contains(text, secret) {
				t.Errorf("GET %s (%d) shows %q of another organization", path, status, secret)
			}
		}
	}

	// The provider of one organization signs nobody in to another: an
	// address on Rival's domain from Acme's provider is refused.
	if status, _ := idp.signInAt(t, alice.base, ssoChallenge(t, anon, "eve@acme.test"), J{"email": "mallory@rival.test", "email_verified": true}, nil); status != 403 {
		t.Errorf("Acme's provider signed in an address of another organization: %d", status)
	}

	// Acme is intact after Mallory's attempts.
	if p := alice.ok("GET", "/core/v4/members/devices/pending", nil)["MemberAuthDevices"].([]any); len(p) != 1 {
		t.Errorf("Acme's waiting device after the attempts: %v", p)
	}
	if n := len(alice.ok("GET", "/core/v4/members", nil)["Members"].([]any)); n != 2 {
		t.Errorf("Acme's members after the attempts: %d", n)
	}
}
