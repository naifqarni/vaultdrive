package server_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/keycloak"
	"github.com/naifqarni/vaultdrive/internal/server"
)

var keycloakAnyForm = regexp.MustCompile(`<form[^>]+id="(kc-form-login|kc-passwd-update-form)"[^>]+action="([^"]+)"`)

// realmBrowser signs in through a realm made by the server, as a browser
// does: from the server's sign-in address to Keycloak, through the login
// form and, for a temporary password, the "choose a new password" form, and
// back to the server's callback. Requests to the server's public hosts
// (*.vault.test) go to the test server, with their Host header kept.
func realmBrowser(t *testing.T, serverBase, start, user, password, newPassword string) *url.URL {
	t.Helper()
	target := strings.TrimPrefix(serverBase, "http://")
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	jar, _ := cookiejar.New(nil)
	hc := &http.Client{
		Jar:           jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if host, _, _ := net.SplitHostPort(addr); strings.HasSuffix(host, ".vault.test") {
				addr = target
			}
			return dialer.DialContext(ctx, network, addr)
		}},
	}
	var last string
	step := func(do func() (*http.Response, error)) (int, []byte, *url.URL) {
		res, err := do()
		if err != nil {
			t.Fatal(err)
		}
		last = res.Request.Method + " " + res.Request.URL.String()
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		loc, _ := res.Location()
		return res.StatusCode, body, loc
	}
	walk := func(do func() (*http.Response, error)) (int, []byte, *url.URL) {
		status, body, loc := step(do)
		for i := 0; i < 10 && status >= 300 && status < 400 && loc != nil && loc.Path != "/sso/login"; i++ {
			next := loc.String()
			status, body, loc = step(func() (*http.Response, error) { return hc.Get(next) })
		}
		return status, body, loc
	}
	status, page, loc := walk(func() (*http.Response, error) { return hc.Get(start) })
	for i := 0; i < 3 && (loc == nil || loc.Path != "/sso/login"); i++ {
		m := keycloakAnyForm.FindSubmatch(page)
		if m == nil {
			t.Fatalf("no Keycloak form (status %d from %s): forms %s, page %.300s", status, last, regexp.MustCompile(`<form[^>]*>`).FindAll(page, -1), page)
		}
		action := strings.ReplaceAll(string(m[2]), "&amp;", "&")
		form := url.Values{"username": {user}, "password": {password}, "credentialId": {""}}
		if string(m[1]) == "kc-passwd-update-form" {
			form = url.Values{"password-new": {newPassword}, "password-confirm": {newPassword}}
		}
		status, page, loc = walk(func() (*http.Response, error) { return hc.PostForm(action, form) })
	}
	if loc == nil || loc.Path != "/sso/login" {
		t.Fatalf("not sent back to the app (status %d, %v): %.400s", status, loc, page)
	}
	return loc
}

// TestOurSignOnAgainstKeycloak runs "our single sign-on" (org_realm.go,
// docs/admin.md) against a real Keycloak: the operator makes an
// organization's realm in one step, a person the realm knows signs in to
// the server through Keycloak's own pages and becomes a member, the realm
// sync follows them being disabled and enabled in the realm, and deleting
// the realm removes it from Keycloak. TestOurSingleSignOn checks the same
// against a fake Keycloak in every run; this one checks that Keycloak
// itself accepts what the server sends.
//
// It is skipped unless VAULTDRIVE_TEST_KEYCLOAK_ADMIN_URL names a Keycloak
// with a master-realm service account (e2e/scripts/keycloak-setup.sh makes
// one and prints the variables).
func TestOurSignOnAgainstKeycloak(t *testing.T) {
	base := os.Getenv("VAULTDRIVE_TEST_KEYCLOAK_ADMIN_URL")
	if base == "" {
		t.Skip("VAULTDRIVE_TEST_KEYCLOAK_ADMIN_URL is not set")
	}
	kc := &keycloak.Client{URL: base, ClientID: os.Getenv("VAULTDRIVE_TEST_KEYCLOAK_ADMIN_CLIENT_ID"),
		Secret: os.Getenv("VAULTDRIVE_TEST_KEYCLOAK_ADMIN_CLIENT_SECRET")}
	ctx := context.Background()

	// Keycloak outlives the test: every run gets its own realm and domain.
	run := strconv.FormatInt(time.Now().UnixNano()%1e9, 36)
	domain := "r" + run + ".test"
	c, st, _, admin := newAdminServer(t, server.Config{SignupQuota: 1 << 20, PublicURL: "http://drive.vault.test", Keycloak: kc})
	// The organization's owner has set up its key, as the Account app does
	// at their first sign-in.
	if _, err := account.Create(st, account.Params{Name: "dana", Email: "dana@" + domain, Password: []byte("correct horse"), MaxSpace: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	if status, _ := c.login("dana", "correct horse"); status != 200 {
		t.Fatal("dana login")
	}
	giveOrgKey(t, c, "correct horse", "Realm "+run)
	orgID := admin.ok("GET", "/api/organizations", nil)["Organizations"].([]any)[0].(J)["ID"].(string)
	path := "/api/organizations/" + orgID + "/realm"
	created := admin.ok("POST", path, J{"EmailDomain": domain, "TwoFactor": false})
	realm := created["Realm"].(string)
	t.Cleanup(func() { _ = kc.DeleteRealm(context.Background(), realm) })
	if realm != "realm-"+run || created["TemporaryPassword"] == "" || created["Issuer"] != base+"/realms/"+realm {
		t.Fatalf("created: %v", created)
	}
	// The realm administrator is in the realm, with their temporary password.
	if u, err := kc.FindUser(ctx, realm, "dana@"+domain); err != nil || !u.Enabled {
		t.Fatalf("realm administrator: %+v %v", u, err)
	}
	if on, err := kc.TwoFactor(ctx, realm); err != nil || on {
		t.Fatalf("two-factor: %v %v", on, err)
	}
	admin.ok("PUT", path, J{"TwoFactor": true})
	if on, _ := kc.TwoFactor(ctx, realm); !on {
		t.Fatal("two-factor was not turned on in the realm")
	}
	admin.ok("PUT", path, J{"TwoFactor": false})

	// A person added with a one-word name signs in for the first time:
	// Keycloak makes them choose a password (and asks nothing else), and
	// the server makes them a member of the organization.
	email := "erin@" + domain
	erinID, err := kc.CreateUser(ctx, realm, keycloak.User{Email: email, FirstName: "Erin"}, "Temporary-pass-123")
	if err != nil {
		t.Fatal(err)
	}
	anon := c.as("", "")
	signIn := func(password, newPassword string) J {
		t.Helper()
		loc := realmBrowser(t, c.base, "http://account.vault.test/api/auth/sso/"+ssoChallenge(t, anon, email), email, password, newPassword)
		frag, _ := url.ParseQuery(loc.Fragment)
		if frag.Get("token") == "" {
			t.Fatalf("sent to %s", loc)
		}
		return anon.ok("POST", "/core/v4/auth", J{"SSOResponseToken": frag.Get("token")})
	}
	sess := signIn("Temporary-pass-123", "Erin-own-password-456")
	erin := anon.as(sess["UID"].(string), sess["AccessToken"].(string))
	if u := erin.ok("GET", "/core/v4/users", nil)["User"].(J); u["Email"] != email || u["Flags"].(J)["sso"] != true {
		t.Fatalf("the new member: %v", u)
	}
	var orgOf string
	st.DB.QueryRow(`SELECT org_id FROM org_members WHERE user_id=?`, sess["UserID"]).Scan(&orgOf)
	if orgOf != orgID {
		t.Fatalf("erin is in organization %q, want %q", orgOf, orgID)
	}
	if info := admin.ok("GET", path, nil)["Realm"].(J); info["Name"] != realm {
		t.Fatalf("realm status: %v", info)
	}

	// Disabled in the realm, the next sync ends their sessions; enabled
	// again, they can sign in with the password they chose.
	if err := kc.SetEnabled(ctx, realm, erinID, false); err != nil {
		t.Fatal(err)
	}
	admin.ok("POST", path+"/sync", nil)
	erin.refused("GET", "/core/v4/users", nil, 401, 401)
	if err := kc.SetEnabled(ctx, realm, erinID, true); err != nil {
		t.Fatal(err)
	}
	admin.ok("POST", path+"/sync", nil)
	again := signIn("Erin-own-password-456", "")
	if again["UserID"] != sess["UserID"] {
		t.Fatalf("signing in again made another account: %v", again["UserID"])
	}

	// A new temporary password for the realm administrator.
	if res := admin.ok("POST", path+"/admin", J{"Email": "dana@" + domain}); res["TemporaryPassword"] == "" {
		t.Fatalf("reset administrator: %v", res)
	}

	// Deleting the realm removes it from Keycloak and the organization's
	// single sign-on with it.
	admin.ok("DELETE", path+"?confirm="+realm, nil)
	if _, err := kc.Users(ctx, realm); err == nil {
		t.Fatal("the realm is still in Keycloak")
	}
	if got := admin.ok("GET", path, nil); got["Realm"] != nil {
		t.Fatalf("after delete: %v", got)
	}
}
