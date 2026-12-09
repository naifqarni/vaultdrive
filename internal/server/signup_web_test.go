package server_test

import (
	"io"
	"net/http"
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

	res, err := http.Get(c.base + "/challenge/v4/html?Type=0&Name=email&Lang=en-US&Dir=ltr")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") ||
		!strings.Contains(string(body), "submit.broadcast") {
		t.Fatalf("challenge frame: %d %s", res.StatusCode, res.Header.Get("Content-Type"))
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
