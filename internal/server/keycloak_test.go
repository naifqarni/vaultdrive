package server_test

import (
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

var keycloakFormAction = regexp.MustCompile(`<form[^>]+id="kc-form-login"[^>]+action="([^"]+)"`)

// keycloakSignIn goes from the server's sign-in address to Keycloak's own
// login page, signs in there, and returns where the server sends the
// browser in the end. With VAULTDRIVE_TEST_KEYCLOAK_BROWSER set to a
// script (e2e/scripts/keycloak-login.mjs) a headless browser does it;
// otherwise an HTTP client fills in the form.
func keycloakSignIn(t *testing.T, start, user, password string) *url.URL {
	t.Helper()
	if script := os.Getenv("VAULTDRIVE_TEST_KEYCLOAK_BROWSER"); script != "" {
		out, err := exec.Command("node", script, start, user, password).CombinedOutput()
		if err != nil {
			t.Fatalf("browser sign-in: %v\n%s", err, out)
		}
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		loc, err := url.Parse(lines[len(lines)-1])
		if err != nil {
			t.Fatal(err)
		}
		return loc
	}
	jar, _ := cookiejar.New(nil)
	hc := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	follow := func(res *http.Response) *http.Response {
		for i := 0; i < 10 && res.StatusCode >= 300 && res.StatusCode < 400; i++ {
			loc, err := res.Location()
			if err != nil {
				t.Fatal(err)
			}
			if loc.Path == "/sso/login" {
				return res
			}
			res.Body.Close()
			if res, err = hc.Get(loc.String()); err != nil {
				t.Fatal(err)
			}
		}
		return res
	}
	res, err := hc.Get(start)
	if err != nil {
		t.Fatal(err)
	}
	res = follow(res)
	page, _ := io.ReadAll(res.Body)
	res.Body.Close()
	m := keycloakFormAction.FindSubmatch(page)
	if m == nil {
		t.Fatalf("no Keycloak login form (status %d): %.300s", res.StatusCode, page)
	}
	action := strings.ReplaceAll(string(m[1]), "&amp;", "&")
	res, err = hc.PostForm(action, url.Values{"username": {user}, "password": {password}, "credentialId": {""}})
	if err != nil {
		t.Fatal(err)
	}
	res = follow(res)
	defer res.Body.Close()
	loc, err := res.Location()
	if err != nil {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("after the Keycloak form (status %d): %.300s", res.StatusCode, body)
	}
	return loc
}

// TestKeycloakSignIn signs a new member in through a real Keycloak. It
// needs one running, so it is skipped unless VAULTDRIVE_TEST_KEYCLOAK_ISSUER
// names a realm (docs/admin.md, "Trying it with Keycloak"). The realm has a
// confidential client that accepts this test server's redirect address,
// and a user with a verified address on acme.test.
func TestKeycloakSignIn(t *testing.T) {
	issuer := os.Getenv("VAULTDRIVE_TEST_KEYCLOAK_ISSUER")
	if issuer == "" {
		t.Skip("VAULTDRIVE_TEST_KEYCLOAK_ISSUER is not set")
	}
	env := func(name, def string) string {
		if v := os.Getenv("VAULTDRIVE_TEST_KEYCLOAK_" + name); v != "" {
			return v
		}
		return def
	}
	user, password, email := env("USER", "bob"), env("PASSWORD", "bob-password"), env("EMAIL", "bob@acme.test")
	_, domain, _ := strings.Cut(email, "@")

	alice, st, _, admin := newAdminServer(t, server.Config{SignupQuota: 1 << 20})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@" + domain, Password: []byte("correct horse"), MaxSpace: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	if status, _ := alice.login("alice", "correct horse"); status != 200 {
		t.Fatal("alice login")
	}
	giveOrgKey(t, alice, "correct horse", "Acme")
	orgID := admin.ok("GET", "/api/organizations", nil)["Organizations"].([]any)[0].(J)["ID"].(string)
	admin.ok("PUT", "/api/organizations/"+orgID+"/sso", J{"Domain": domain, "Issuer": issuer,
		"ClientID": env("CLIENT_ID", "vaultdrive"), "ClientSecret": env("CLIENT_SECRET", "kc-test-secret")})

	anon := alice.as("", "")
	signIn := func() J {
		loc := keycloakSignIn(t, alice.base+"/api/auth/sso/"+ssoChallenge(t, anon, email), user, password)
		frag, _ := url.ParseQuery(loc.Fragment)
		if loc.Path != "/sso/login" || frag.Get("token") == "" {
			t.Fatalf("sent to %s", loc)
		}
		return anon.ok("POST", "/core/v4/auth", J{"SSOResponseToken": frag.Get("token")})
	}
	sess := signIn()
	bob := anon.as(sess["UID"].(string), sess["AccessToken"].(string))
	u := bob.ok("GET", "/core/v4/users", nil)["User"].(J)
	if u["Email"] != email || u["Flags"].(J)["sso"] != true {
		t.Fatalf("the new member: %v", u)
	}
	// The second time it is the same account.
	if again := signIn(); again["UserID"] != sess["UserID"] {
		t.Fatalf("a second sign-in made another account: %v", again["UserID"])
	}
	if n := countUsers(t, st); n != 2 {
		t.Fatalf("%d accounts", n)
	}
}
