package server_test

import (
	"io"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/server"
)

// TestSignupWebClient covers what the web sign-up page (Proton's Account app)
// calls beyond the core sign-up routes: the domain list without the /core/v4
// prefix, the anti-abuse challenge frame, a sign-up that names the address
// domain, and the sign-in with the full address straight after it.
func TestSignupWebClient(t *testing.T) {
	c, _ := newServerCfg(t, server.Config{AllowSignup: true, Domain: "drive.test"})
	guest := c.ok("POST", "/auth/v4/sessions", nil)
	g := c.as(guest["UID"].(string), guest["AccessToken"].(string))

	if d := g.ok("GET", "/domains/available?Type=signup", nil)["Domains"].([]any); len(d) != 1 || d[0] != "drive.test" {
		t.Fatalf("domains: %v", d)
	}
	g.ok("POST", "/data/v1/telemetry", J{"MeasurementGroup": "account.any.signup", "Event": "x"})

	// Version 4 (sign-up) and version 5 (sign-in).
	for _, path := range []string{"/challenge/v4/html?Type=0&Name=email&Lang=en-US&Dir=ltr", "/challenge/v5/html?Type=0&Name=login&Lang=en-US"} {
		res, err := http.Get(c.base + path)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") ||
			!strings.Contains(string(body), "submit.broadcast") {
			t.Fatalf("challenge frame %s: %d %s", path, res.StatusCode, res.Header.Get("Content-Type"))
		}
	}

	g.refused("POST", "/core/v4/users", J{"Username": "carol", "Type": 1, "Domain": "elsewhere.test", "Auth": verifierFor(t, c, "pw")}, 422, 2001)
	g.ok("POST", "/core/v4/users", J{"Username": "carol", "Type": 1, "Domain": "drive.test", "Auth": verifierFor(t, c, "pw")})
	g.refused("GET", "/core/v4/users/available?Name=carol@drive.test&ParseDomain=1", nil, 409, 12106)

	// The form signs in with the full address.
	if status, res := c.login("carol@drive.test", "pw"); status != 200 {
		t.Fatalf("login with address: %v", res)
	}
	addrs := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)
	if len(addrs) != 1 || addrs[0].(J)["Email"] != "carol@drive.test" {
		t.Fatalf("addresses: %v", addrs)
	}
	// The address exists already, so the later setup call is refused.
	c.refused("POST", "/core/v4/addresses/setup", J{"Domain": "drive.test"}, 422, 2500)

	// Without the address, name@domain still signs in as the account "dave".
	g.ok("POST", "/core/v4/users", J{"Username": "dave", "Type": 1, "Auth": verifierFor(t, c, "pw2")})
	if status, res := c.login("dave@drive.test", "pw2"); status != 200 {
		t.Fatalf("login as name@domain before the address exists: %v", res)
	}
	if status, _ := c.login("dave@elsewhere.test", "pw2"); status == 200 {
		t.Fatal("another domain signed in")
	}
}

// TestForkToSiblingApp is the hand-over between Proton's web apps on sibling
// hosts (account.<domain> and drive.<domain>): cookies are per host, so the
// signed-in Account app forks its session through the API and Drive pulls the
// fork, moves it to its own cookies, and refreshes it there.
func TestForkToSiblingApp(t *testing.T) {
	c, _ := newServerCfg(t, server.Config{AllowSignup: true, Domain: "drive.test"})
	guest := c.ok("POST", "/auth/v4/sessions", nil)
	g := c.as(guest["UID"].(string), guest["AccessToken"].(string))
	g.ok("POST", "/core/v4/users", J{"Username": "erin", "Type": 1, "Domain": "drive.test", "Auth": verifierFor(t, c, "pw")})
	if status, res := c.login("erin@drive.test", "pw"); status != 200 {
		t.Fatalf("login: %v", res)
	}

	// Account app (its own cookie jar) forks for Drive.
	sel := c.ok("POST", "/auth/v4/sessions/forks", J{"Payload": "key-password-blob", "ChildClientID": "web-drive", "Independent": 0})["Selector"].(string)

	// Drive: a fresh browser host with no cookies pulls the fork without credentials.
	driveJar, _ := cookiejar.New(nil)
	drive := &browser{t: t, base: c.base, hc: &http.Client{Jar: driveJar}}
	status, pulled := drive.call("GET", "/auth/v4/sessions/forks/"+sel, nil, nil)
	if status != 200 || pulled["Payload"] != "key-password-blob" || pulled["UID"] == c.uid || pulled["LocalID"] == nil {
		t.Fatalf("pull: %d %v", status, pulled)
	}
	drive.uid = pulled["UID"].(string)
	if status, out := drive.call("POST", "/auth/v4/cookies", J{"UID": drive.uid, "RefreshToken": pulled["RefreshToken"], "State": "d", "Persistent": 0},
		map[string]string{"Authorization": "Bearer " + pulled["AccessToken"].(string)}); status != 200 || out["UID"] != drive.uid {
		t.Fatalf("child cookies: %d %v", status, out)
	}
	if status, out := drive.call("GET", "/core/v4/users", nil, nil); status != 200 || out["User"].(J)["Name"] != "erin" {
		t.Fatalf("child on cookies: %d %v", status, out)
	}
	if status, out := drive.call("POST", "/auth/refresh", J{}, nil); status != 200 || out["UID"] != drive.uid {
		t.Fatalf("child cookie refresh: %d %v", status, out)
	}
	if status, _ := drive.call("GET", "/core/v4/users", nil, nil); status != 200 {
		t.Fatal("child after refresh")
	}
	// The fork is single use, and the child does not outlive the parent's sign-out.
	if status, _ := drive.call("GET", "/auth/v4/sessions/forks/"+sel, nil, nil); status == 200 {
		t.Fatal("fork pulled twice")
	}
	c.ok("DELETE", "/auth/v4", nil)
	if status, _ := drive.call("GET", "/core/v4/users", nil, nil); status != 401 {
		t.Fatal("child survived the parent's sign-out")
	}
}
