package keycloak

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// TestAgainstKeycloak runs every call against a real Keycloak. It is
// skipped unless VAULTDRIVE_TEST_KEYCLOAK_ADMIN_URL is set, with a master
// realm service account in VAULTDRIVE_TEST_KEYCLOAK_ADMIN_CLIENT_ID and
// _SECRET, for example:
//
//	docker run -p 8180:8080 -e KC_BOOTSTRAP_ADMIN_CLIENT_ID=vd-admin \
//	  -e KC_BOOTSTRAP_ADMIN_CLIENT_SECRET=vd-secret keycloak/keycloak:26.4.7 start-dev
func TestAgainstKeycloak(t *testing.T) {
	base := os.Getenv("VAULTDRIVE_TEST_KEYCLOAK_ADMIN_URL")
	if base == "" {
		t.Skip("VAULTDRIVE_TEST_KEYCLOAK_ADMIN_URL is not set")
	}
	c := &Client{URL: base, ClientID: os.Getenv("VAULTDRIVE_TEST_KEYCLOAK_ADMIN_CLIENT_ID"), Secret: os.Getenv("VAULTDRIVE_TEST_KEYCLOAK_ADMIN_CLIENT_SECRET")}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	realm := "vd-test-" + time.Now().Format("150405")
	t.Cleanup(func() { c.DeleteRealm(context.Background(), realm) })

	if err := c.CreateRealm(ctx, RealmSpec{Name: realm, DisplayName: "Test Org", TwoFactor: true}); err != nil {
		t.Fatal(err)
	}
	if err := c.CreateRealm(ctx, RealmSpec{Name: realm}); !errors.Is(err, ErrConflict) {
		t.Fatalf("second realm with the name: %v", err)
	}
	if on, err := c.TwoFactor(ctx, realm); err != nil || !on {
		t.Fatalf("two-factor: %v %v", on, err)
	}
	// Names are optional in the realm's user profile, so Keycloak does not
	// stop a person made without them at an "Update your profile" page.
	var profile struct {
		Attributes []struct {
			Name     string
			Required any
		}
	}
	if _, err := c.do(ctx, http.MethodGet, rp(realm, "users", "profile"), nil, &profile); err != nil {
		t.Fatal(err)
	}
	for _, a := range profile.Attributes {
		if (a.Name == "firstName" || a.Name == "lastName") && a.Required != nil {
			t.Fatalf("the realm requires %s: %v", a.Name, a.Required)
		}
	}
	if err := c.OptionalNames(ctx, realm); err != nil { // again: nothing to change
		t.Fatal(err)
	}
	if err := c.SetTwoFactor(ctx, realm, false); err != nil {
		t.Fatal(err)
	}
	if on, _ := c.TwoFactor(ctx, realm); on {
		t.Fatal("two-factor still on")
	}
	spec := ClientSpec{ClientID: "vaultdrive", RedirectURIs: []string{"https://account.example.test/api/auth/sso/callback"},
		BackchannelLogoutURL: "https://account.example.test/api/auth/sso/backchannel-logout"}
	secret, err := c.CreateClient(ctx, realm, spec)
	if err != nil || len(secret) < 16 {
		t.Fatalf("client: %q %v", secret, err)
	}
	spec.RedirectURIs = append(spec.RedirectURIs, "https://account.acme.test/api/auth/sso/callback")
	if err := c.UpdateClient(ctx, realm, spec); err != nil {
		t.Fatal(err)
	}
	id, err := c.CreateUser(ctx, realm, User{Email: "dana@acme.test", FirstName: "Dana", LastName: "Scully"}, "Vd1-temporary-password")
	if err != nil || id == "" {
		t.Fatalf("user: %q %v", id, err)
	}
	if _, err := c.CreateUser(ctx, realm, User{Email: "dana@acme.test"}, "Vd1-temporary-password"); !errors.Is(err, ErrConflict) {
		t.Fatalf("second user with the address: %v", err)
	}
	u, err := c.FindUser(ctx, realm, "DANA@acme.test")
	if err != nil || u.ID != id || !u.Enabled || !u.EmailVerified {
		t.Fatalf("find: %+v %v", u, err)
	}
	if _, err := c.FindUser(ctx, realm, "nobody@acme.test"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("find nobody: %v", err)
	}
	if err := c.ResetPassword(ctx, realm, id, "Vd1-another-password"); err != nil {
		t.Fatal(err)
	}
	users, err := c.Users(ctx, realm)
	if err != nil || len(users) != 1 || users[0].Email != "dana@acme.test" || !users[0].Enabled {
		t.Fatalf("users: %+v %v", users, err)
	}

	// Groups: the team group's subgroups and their members, as the sync
	// reads them.
	parentLoc, err := c.do(ctx, "POST", rp(realm, "groups"), map[string]any{"name": "drive-teams"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	parentID := parentLoc[strings.LastIndex(parentLoc, "/")+1:]
	childLoc, err := c.do(ctx, "POST", rp(realm, "groups", parentID, "children"), map[string]any{"name": "Sales"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	childID := childLoc[strings.LastIndex(childLoc, "/")+1:]
	if _, err := c.do(ctx, "PUT", rp(realm, "users", id, "groups", childID), nil, nil); err != nil {
		t.Fatal(err)
	}
	if g, err := c.TopGroup(ctx, realm, "drive-teams"); err != nil || g.ID != parentID {
		t.Fatalf("top group: %+v %v", g, err)
	}
	if _, err := c.TopGroup(ctx, realm, "Sales"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a subgroup found as a top-level group: %v", err)
	}
	if subs, err := c.SubGroups(ctx, realm, parentID, 10); err != nil || len(subs) != 1 || subs[0].Name != "Sales" || subs[0].ID != childID {
		t.Fatalf("subgroups: %+v %v", subs, err)
	}
	if m, err := c.Members(ctx, realm, childID); err != nil || len(m) != 1 || m[0].Email != "dana@acme.test" {
		t.Fatalf("members: %+v %v", m, err)
	}
	if m, err := c.GroupMembers(ctx, realm, "drive-teams"); err != nil || len(m) != 0 {
		t.Fatalf("direct members of the parent: %+v %v", m, err)
	}

	// A user with no password, who is sent the link to choose one; then
	// disabled, enabled and deleted.
	bob, err := c.CreateUser(ctx, realm, User{Email: "bob@acme.test", FirstName: "Bob"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SendSetupEmail(ctx, realm, bob, "vaultdrive", "https://account.example.test/api/auth/sso/callback", time.Hour); !errors.Is(err, ErrNoMail) {
		t.Fatalf("setup email without mail: %v", err)
	}
	if smtp := os.Getenv("VAULTDRIVE_TEST_KEYCLOAK_SMTP_HOST"); smtp != "" {
		host, port, _ := strings.Cut(smtp, ":")
		c.SMTP = map[string]string{"host": host, "port": port, "from": "drive@example.test", "fromDisplayName": "Vault", "auth": "false", "ssl": "false", "starttls": "false"}
		if err := c.SendSetupEmail(ctx, realm, bob, "vaultdrive", "https://account.example.test/api/auth/sso/callback", time.Hour); err != nil {
			t.Fatal(err)
		}
		c.SMTP = nil
	}
	if err := c.SetEnabled(ctx, realm, bob, false); err != nil {
		t.Fatal(err)
	}
	if u, err := c.FindUser(ctx, realm, "bob@acme.test"); err != nil || u.Enabled || u.FirstName != "Bob" {
		t.Fatalf("disabled bob: %+v %v", u, err)
	}
	if err := c.SetEnabled(ctx, realm, bob, true); err != nil {
		t.Fatal(err)
	}
	if u, _ := c.FindUser(ctx, realm, "bob@acme.test"); !u.Enabled {
		t.Fatal("bob is not enabled again")
	}
	if err := c.DeleteUser(ctx, realm, bob); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteUser(ctx, realm, bob); err != nil {
		t.Fatalf("deleting again: %v", err)
	}
	if _, err := c.FindUser(ctx, realm, "bob@acme.test"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted bob: %v", err)
	}
	// Setting the mail server left the realm's other settings alone.
	var rep map[string]any
	if _, err := c.do(ctx, "GET", rp(realm), nil, &rep); err != nil || rep["passwordPolicy"] == nil || rep["bruteForceProtected"] != true || rep["registrationAllowed"] != false {
		t.Fatalf("realm after the mail server was set: %v %v", rep["passwordPolicy"], err)
	}
	if err := c.DeleteRealm(ctx, realm); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Users(ctx, realm); !errors.Is(err, ErrNotFound) {
		t.Fatalf("users of a deleted realm: %v", err)
	}
}
