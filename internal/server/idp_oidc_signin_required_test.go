package server_test

import (
	"net/url"
	"sort"
	"strings"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// An organization requires single sign-on: members with an address on its
// domain who had a password are moved to the provider at their next
// sign-in, and their password stops working. The owner keeps a password,
// and so does everyone the policy is not about.
func TestRequireSingleSignOn(t *testing.T) {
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
	alice := signIn("alice", "alice@acme.test")       // the owner
	carol := signIn("carol", "carol@acme.test")       // a member on the domain
	signIn("dave", "dave@contractor.test")            // a member on another domain
	mallory := signIn("mallory", "mallory@acme.test") // the same domain, another organization
	alice.ok("PUT", "/core/v4/organizations/name", J{"Name": "Acme"})
	mallory.ok("PUT", "/core/v4/organizations/name", J{"Name": "Rival"})
	var acme string
	for _, o := range admin.ok("GET", "/api/organizations", nil)["Organizations"].([]any) {
		if o.(J)["Name"] == "Acme" {
			acme = o.(J)["ID"].(string)
		}
	}
	for _, name := range []string{"carol", "dave"} {
		if _, err := st.SystemQ("test").Exec(`INSERT INTO org_members(id,org_id,user_id,role,private,created) VALUES(?,?,(SELECT id FROM users WHERE name=?),1,1,1)`,
			"m-"+name, acme, name); err != nil {
			t.Fatal(err)
		}
	}
	provider := J{"Domain": "acme.test", "Issuer": idp.URL, "ClientID": "vaultdrive", "ClientSecret": "idp-secret"}
	if set := admin.ok("PUT", "/api/organizations/"+acme+"/sso", provider)["SSO"].(J); set["Required"] != false {
		t.Fatalf("a new provider: %v", set)
	}
	anon := c.as("", "")
	password := func(email string) bool {
		anon.t.Helper()
		return anon.ok("POST", "/auth/v4/info", J{"Username": email, "Intent": "Auto"})["Modulus"] != nil
	}

	// With the provider on but not required, accounts keep their passwords.
	for _, email := range []string{"alice@acme.test", "carol@acme.test", "dave@contractor.test", "mallory@acme.test"} {
		if !password(email) {
			t.Fatalf("%s is sent to the provider without the policy", email)
		}
	}

	phrase := setPhrase(t, carol, "/core/v4/settings/mnemonic", carol.proof("correct horse"))
	// Dave's session is not about the policy and stays.
	dave := c.as("", "")
	if status, res := dave.login("dave", "correct horse"); status != 200 {
		t.Fatalf("login dave: %v", res)
	}

	// An administrator turns the policy on; the other settings stay.
	change := J{"Issuer": idp.URL, "ClientID": "vaultdrive", "ClientSecret": ""}
	carol.refused("PUT", "/core/v4/organizations/sso", merge(change, J{"Required": true}), 403, 2011)
	alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
	if set := alice.ok("PUT", "/core/v4/organizations/sso", merge(change, J{"Required": true}))["SSO"].(J); set["Required"] != true || set["Enabled"] != true {
		t.Fatalf("required: %v", set)
	}
	if set := alice.ok("PUT", "/core/v4/organizations/sso", change)["SSO"].(J); set["Required"] != true {
		t.Fatalf("left out, the policy changed: %v", set)
	}
	if set := admin.ok("PUT", "/api/organizations/"+acme+"/sso", provider)["SSO"].(J); set["Required"] != true {
		t.Fatalf("the operator's change dropped the policy: %v", set)
	}

	dave.ok("GET", "/core/v4/users", nil)
	alice.ok("GET", "/core/v4/users", nil)

	// Who it is about: carol, and nobody else.
	for _, email := range []string{"alice@acme.test", "dave@contractor.test", "mallory@acme.test"} {
		if !password(email) {
			t.Fatalf("%s lost their password sign-in", email)
		}
	}
	if password("carol@acme.test") {
		t.Fatal("carol can still ask for a password sign-in")
	}
	// A client that insists on a password gets what an unknown name gets: the
	// same answer, with parameters that stay the same from one request to the
	// next, and her right password then fails like any wrong one. So the
	// refusal says nothing about who the organization's members are.
	for _, names := range [][2]string{{"carol", "nobody"}, {"carol@acme.test", "nobody@acme.test"}} {
		var keys [2]string
		for i, name := range names {
			first := anon.ok("POST", "/core/v4/auth/info", J{"Username": name, "Intent": "Proton"})
			again := anon.ok("POST", "/core/v4/auth/info", J{"Username": name, "Intent": "Proton"})
			if first["Salt"] != again["Salt"] || first["Modulus"] != again["Modulus"] || first["Version"] != again["Version"] {
				t.Fatalf("%s: parameters change between requests: %v, %v", name, first, again)
			}
			got := make([]string, 0, len(first))
			for k := range first {
				got = append(got, k)
			}
			sort.Strings(got)
			keys[i] = strings.Join(got, ",")
			status, res := anon.call("POST", "/core/v4/auth", merge(srpAnswer(t, first, name, "correct horse"), J{"Username": name}))
			if status != 422 || code(res) != 8002 || res["Error"] != "Incorrect login credentials. Please try again" {
				t.Fatalf("%s: password sign-in answered %d %v", name, status, res)
			}
		}
		if keys[0] != keys[1] {
			t.Fatalf("a member's answer differs from an unknown name's: %s, %s", keys[0], keys[1])
		}
	}
	// The owner still signs in with a password.
	if status, res := c.as("", "").login("alice", "correct horse"); status != 200 {
		t.Fatalf("the owner's password sign-in: %v", res)
	}
	// Her open password session ended when the policy came on.
	carol.refused("GET", "/core/v4/users", nil, 401, 401)
	// Nor does a recovery phrase she set while she still had a password.
	minfo := anon.ok("POST", "/auth/v4/mnemonic/info", J{"Username": "carol"})
	anon.refused("POST", "/auth/v4/mnemonic", merge(srpAnswer(t, minfo, "carol", phrase), J{"Username": "carol"}), 422, 2011)
	// The provider vouching for someone in another organization changes nothing.
	anon.refused("POST", "/auth/v4/info", J{"Username": "mallory@acme.test", "Intent": "SSO"}, 422, 8100)

	// Carol signs in through the provider and is moved to it.
	ssoSignIn := func() J {
		t.Helper()
		status, loc := idp.signInAt(t, c.base, ssoChallenge(t, anon, "carol@acme.test"), J{"email": "carol@acme.test", "email_verified": true, "name": "Carol"}, nil)
		if status != 302 || !strings.HasPrefix(loc.String(), c.base+"/sso/login#") {
			t.Fatalf("callback: %d %v", status, loc)
		}
		frag, _ := url.ParseQuery(loc.Fragment)
		return anon.ok("POST", "/core/v4/auth", J{"SSOResponseToken": frag.Get("token"), "PersistentCookies": 0})
	}
	sess := ssoSignIn()
	if sess["FirstLoginAfterConversion"] != true {
		t.Fatalf("first sign-in after the move: %v", sess)
	}
	moved := anon.as(sess["UID"].(string), sess["AccessToken"].(string))
	u := moved.ok("GET", "/core/v4/users", nil)["User"].(J)
	if u["Flags"].(J)["sso"] != true || len(u["Keys"].([]any)) != 1 || u["Email"] != "carol@acme.test" {
		t.Fatalf("moved member: %v", u)
	}
	if n := countUsers(t, st); n != 4 {
		t.Fatalf("%d accounts", n)
	}
	// The password is gone for good, policy or not.
	alice.ok("PUT", "/core/v4/organizations/sso", merge(change, J{"Required": false}))
	if status, _ := c.as("", "").login("carol", "correct horse"); status == 200 {
		t.Fatal("the old password still signs carol in")
	}
	if password("carol@acme.test") {
		t.Fatal("carol went back to a password when the policy was turned off")
	}
	alice.ok("PUT", "/core/v4/organizations/sso", merge(change, J{"Required": true}))

	// Her keys did not change: the old password opens them on her device,
	// as the backup password. Once a device is active, the welcome is over.
	if again := ssoSignIn(); again["FirstLoginAfterConversion"] != true {
		t.Fatalf("before a device is active: %v", again)
	}
	dev := moved.ok("POST", "/auth/v4/devices", J{"Name": "Firefox, Linux", "ConfirmationCodeVersion": 1})["AuthDevice"].(J)
	moved.ok("POST", "/auth/v4/devices/"+dev["ID"].(string), J{"EncryptedSecret": "ciphertext"})
	if again := ssoSignIn(); again["FirstLoginAfterConversion"] != false {
		t.Fatalf("after a device is active: %v", again)
	}

	// It is in the organization's audit log.
	var logged int
	st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM audit_events WHERE tenant_id=? AND action='sso.member_converted'`, acme).Scan(&logged)
	if logged != 1 {
		t.Fatalf("%d audit rows for the move", logged)
	}
	// With the provider switched off, the policy is not in force: nobody
	// who still has a password is kept out.
	if _, err := st.SystemQ("test").Exec(`INSERT INTO org_members(id,org_id,user_id,role,private,created) VALUES('m-erin',?,?,1,1,1)`, acme, func() string {
		id, err := account.Create(st, account.Params{Name: "erin", Email: "erin@acme.test", Password: []byte("correct horse"), MaxSpace: 1 << 20})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}()); err != nil {
		t.Fatal(err)
	}
	if password("erin@acme.test") {
		t.Fatal("a new member on the domain is not sent to the provider")
	}
	alice.ok("PUT", "/core/v4/organizations/sso", merge(change, J{"Enabled": false}))
	if !password("erin@acme.test") {
		t.Fatal("with the provider off, erin cannot use her password")
	}
	if status, _ := c.as("", "").login("erin", "correct horse"); status != 200 {
		t.Fatal("with the provider off, erin's password is refused")
	}
}
