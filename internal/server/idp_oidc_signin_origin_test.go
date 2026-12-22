package server_test

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// startWithHost opens an SSO challenge's start URL with the given Host
// header and returns the redirect_uri the server sent to the provider.
func startWithHost(t *testing.T, base, challenge, host string) string {
	t.Helper()
	req, err := http.NewRequest("GET", base+"/api/auth/sso/"+challenge, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = host
	res, err := noRedirect.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusFound {
		t.Fatalf("start with Host %s: %d", host, res.StatusCode)
	}
	loc, err := url.Parse(res.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	return loc.Query().Get("redirect_uri")
}

// The provider's redirect, and the response token after it, must not go to
// a host the client chose with its Host header.
func TestSSORedirectIgnoresForeignHost(t *testing.T) {
	idp := newFakeIdP(t)
	c, st, _, admin := newAdminServer(t, server.Config{SignupQuota: 1 << 20, PublicURL: "https://drive.vault.test"})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@acme.test", Password: []byte("correct horse"), MaxSpace: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	if status, _ := c.login("alice", "correct horse"); status != 200 {
		t.Fatal("alice login")
	}
	c.ok("PUT", "/core/v4/organizations/name", J{"Name": "Acme"})
	orgID := admin.ok("GET", "/api/organizations", nil)["Organizations"].([]any)[0].(J)["ID"].(string)
	admin.ok("PUT", "/api/organizations/"+orgID+"/sso",
		J{"Domain": "acme.test", "Issuer": idp.URL, "ClientID": "vaultdrive", "ClientSecret": "idp-secret"})
	anon := c.as("", "")

	if got := startWithHost(t, c.base, ssoChallenge(t, anon, "bob@acme.test"), "evil.example"); got != "https://drive.vault.test/api/auth/sso/callback" {
		t.Fatalf("foreign host: redirect_uri %q", got)
	}
	// The server's own app hosts keep working, so the tab that opened the
	// sign-in still gets the answer on its own origin.
	if got := startWithHost(t, c.base, ssoChallenge(t, anon, "bob@acme.test"), "account.vault.test"); got != "https://account.vault.test/api/auth/sso/callback" {
		t.Fatalf("own host: redirect_uri %q", got)
	}
}
