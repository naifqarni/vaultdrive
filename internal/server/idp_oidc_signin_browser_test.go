package server_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// Login CSRF (OpenID Connect Core 15.5.2, RFC 9700 4.7): someone who signs
// in at the provider but stops before the callback, or before the Account
// app trades the response token, must not be able to send that link to
// someone else and have their browser signed in to the sender's account.
// Both steps are taken only from the browser that started the sign-in.
func TestSSOBoundToBrowser(t *testing.T) {
	idp := newFakeIdP(t)
	c, st, _, admin := newAdminServer(t, server.Config{SignupQuota: 1 << 20})
	for _, u := range []struct{ name, email string }{{"alice", "alice@acme.test"}, {"carol", "carol@acme.test"}} {
		if _, err := account.Create(st, account.Params{Name: u.name, Email: u.email, Password: []byte("correct horse"), MaxSpace: 1 << 20}); err != nil {
			t.Fatal(err)
		}
	}
	alice := c.as("", "")
	if status, res := alice.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	alice.ok("PUT", "/core/v4/organizations/name", J{"Name": "Acme"})
	acme := admin.ok("GET", "/api/organizations", nil)["Organizations"].([]any)[0].(J)["ID"].(string)
	if _, err := st.SystemQ("test").Exec(`INSERT INTO org_members(id,org_id,user_id,role,private,created) VALUES('m-carol',?,(SELECT id FROM users WHERE name='carol'),1,1,1)`, acme); err != nil {
		t.Fatal(err)
	}
	admin.ok("PUT", "/api/organizations/"+acme+"/sso", J{"Domain": "acme.test", "Issuer": idp.URL, "ClientID": "vaultdrive", "ClientSecret": "idp-secret"})
	alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
	alice.ok("PUT", "/core/v4/organizations/sso", J{"Issuer": idp.URL, "ClientID": "vaultdrive", "Required": true})
	anon := c.as("", "")

	// Carol (the sender) starts a sign-in in her browser and signs in at the
	// provider, which sends her browser back with a code and the state.
	status, loc := getNoRedirect(t, c.base+"/api/auth/sso/"+ssoChallenge(t, anon, "carol@acme.test"))
	if status != 302 {
		t.Fatalf("start: %d", status)
	}
	q := loc.Query()
	code := string(randomToken())
	idp.mu.Lock()
	idp.codes[code] = idpGrant{challenge: q.Get("code_challenge"), nonce: q.Get("nonce"), redirect: q.Get("redirect_uri"),
		claims: J{"email": "carol@acme.test", "email_verified": true}}
	idp.mu.Unlock()
	callback := c.base + "/api/auth/sso/callback?code=" + url.QueryEscape(code) + "&state=" + url.QueryEscape(q.Get("state"))

	// Another browser that opens the callback link gets nothing.
	res, err := noRedirect.Get(callback)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode == http.StatusFound {
		t.Fatalf("callback in another browser: %d %s", res.StatusCode, res.Header.Get("Location"))
	}

	// In Carol's own browser it works, and gives a response token.
	status, loc = getNoRedirect(t, callback)
	if status != 302 || !strings.HasPrefix(loc.String(), c.base+"/sso/login#") {
		t.Fatalf("callback in the browser that started: %d %v", status, loc)
	}
	frag, _ := url.ParseQuery(loc.Fragment)
	token := frag.Get("token")

	// Another browser that is given the response token is not signed in.
	b, _ := json.Marshal(J{"SSOResponseToken": token})
	req, _ := http.NewRequest("POST", c.base+"/core/v4/auth", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	res, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode == http.StatusOK {
		t.Fatal("the response token signed another browser in")
	}
	// Carol's browser is.
	anon.ok("POST", "/core/v4/auth", J{"SSOResponseToken": token})
}

// An app signs in with a web view: the web view goes to the provider and
// back, and the app trades the response token with its own session, the
// one that asked for the challenge, without the web view's cookies.
func TestSSOResponseTokenBoundToSession(t *testing.T) {
	idp := newFakeIdP(t)
	c, st, _, admin := newAdminServer(t, server.Config{SignupQuota: 1 << 20})
	for _, u := range []struct{ name, email string }{{"alice", "alice@acme.test"}, {"carol", "carol@acme.test"}} {
		if _, err := account.Create(st, account.Params{Name: u.name, Email: u.email, Password: []byte("correct horse"), MaxSpace: 1 << 20}); err != nil {
			t.Fatal(err)
		}
	}
	alice := c.as("", "")
	if status, res := alice.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	alice.ok("PUT", "/core/v4/organizations/name", J{"Name": "Acme"})
	acme := admin.ok("GET", "/api/organizations", nil)["Organizations"].([]any)[0].(J)["ID"].(string)
	if _, err := st.SystemQ("test").Exec(`INSERT INTO org_members(id,org_id,user_id,role,private,created) VALUES('m-carol',?,(SELECT id FROM users WHERE name='carol'),1,1,1)`, acme); err != nil {
		t.Fatal(err)
	}
	admin.ok("PUT", "/api/organizations/"+acme+"/sso", J{"Domain": "acme.test", "Issuer": idp.URL, "ClientID": "vaultdrive", "ClientSecret": "idp-secret"})
	alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
	alice.ok("PUT", "/core/v4/organizations/sso", J{"Issuer": idp.URL, "ClientID": "vaultdrive", "Required": true})

	anon := c.as("", "")
	g := anon.ok("POST", "/auth/v4/sessions", nil)
	app := c.as(g["UID"].(string), g["AccessToken"].(string))
	challenge := app.ok("POST", "/auth/v4/info", J{"Username": "carol@acme.test", "Intent": "Auto"})["SSOChallengeToken"].(string)
	status, loc := idp.signInAt(t, c.base, challenge, J{"email": "carol@acme.test", "email_verified": true}, nil)
	if status != 302 {
		t.Fatalf("callback: %d", status)
	}
	frag, _ := url.ParseQuery(loc.Fragment)
	ssoBrowser.Delete("token:" + frag.Get("token")) // the app has no web view cookies
	other := c.as("", "")
	other.refused("POST", "/core/v4/auth", J{"SSOResponseToken": frag.Get("token")}, 422, 8002)
	app.ok("POST", "/core/v4/auth", J{"SSOResponseToken": frag.Get("token")})
}
