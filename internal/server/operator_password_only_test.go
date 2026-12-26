package server_test

import (
	"strings"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/server"
)

// AdminPasswordOnly (a development setting) lets operators set up and sign
// in without an authenticator code. Turned off again, every session and
// token signed in without a code stops working, and an operator set up
// without an authenticator cannot sign in until reset.
func TestAdminPasswordOnly(t *testing.T) {
	dir := t.TempDir()
	st := openTestStore(t, dir)
	on, err := server.New(testConfig(t, server.Config{DataDir: dir, AdminPasswordOnly: true}), st)
	if err != nil {
		t.Fatal(err)
	}
	off, err := server.New(testConfig(t, server.Config{DataDir: dir}), st)
	if err != nil {
		t.Fatal(err)
	}

	// An operator with an authenticator, set up while the setting is off.
	root := newAdminNoToken(t, off)
	root.newOperator(st, "root")
	if s := root.ok("GET", "/api/state", nil); s["PasswordOnly"] != false {
		t.Fatalf("state off: %v", s)
	}
	rootToken := root.ok("POST", "/api/tokens", root.confirm(st, J{"Label": "with code"}))["Token"].(string)
	// Off, enrolling needs the code, and signing in needs it.
	code := root.ok("POST", "/api/operators", root.confirm(st, J{"Name": "strict"}))["SetupCode"].(string)
	strict := newAdminNoToken(t, off)
	strict.ok("POST", "/api/enroll", J{"SetupCode": code, "Password": operatorPassword})
	strict.want(401, "POST", "/api/enroll/confirm", J{"SetupCode": code, "Code": ""})
	root.want(401, "POST", "/api/login", J{"Name": "root", "Password": operatorPassword})

	// On: a new operator sets up with a password alone and signs in with it.
	devCode := root.ok("POST", "/api/operators", root.confirm(st, J{"Name": "dev"}))["SetupCode"].(string)
	dev := newAdminNoToken(t, on)
	if s := dev.ok("GET", "/api/state", nil); s["PasswordOnly"] != true {
		t.Fatalf("state on: %v", s)
	}
	if res := dev.ok("POST", "/api/enroll", J{"SetupCode": devCode, "Password": operatorPassword}); res["PasswordOnly"] != true {
		t.Fatalf("enroll: %v", res)
	}
	dev.ok("POST", "/api/enroll/confirm", J{"SetupCode": devCode, "Code": ""})
	dev.want(401, "POST", "/api/login", J{"Name": "dev", "Password": "wrong password here"})
	dev.ok("POST", "/api/login", J{"Name": "dev", "Password": operatorPassword})
	if me := dev.ok("GET", "/api/me", nil); me["Name"] != "dev" || me["PasswordOnly"] != true {
		t.Fatalf("me: %v", me)
	}
	devToken := dev.ok("POST", "/api/tokens", J{"Label": "no code", "Password": operatorPassword})["Token"].(string)

	// On: an operator with an authenticator may leave the code out, but a
	// code given must be right.
	rootOn := newAdminNoToken(t, on)
	rootOn.want(401, "POST", "/api/login", J{"Name": "root", "Password": operatorPassword, "Code": "000000"})
	rootOn.ok("POST", "/api/login", J{"Name": "root", "Password": operatorPassword})
	rootOn.ok("GET", "/api/me", nil)

	// Off again: what was signed in without a code stops working.
	devOff := newAdminNoToken(t, off)
	devOff.hc = dev.hc // the same browser (cookies are kept per host, not port)
	devOff.want(401, "GET", "/api/me", nil)
	devOff.want(401, "POST", "/api/login", J{"Name": "dev", "Password": operatorPassword})
	if actions := logActions(t, st); !strings.Contains(actions, "dev operator.sign_in_failed") {
		t.Fatalf("operator log: %s", actions)
	}
	devOff.bearer = devToken
	devOff.want(401, "GET", "/api/me", nil)
	rootOff := newAdminNoToken(t, off)
	rootOff.hc = rootOn.hc
	rootOff.want(401, "GET", "/api/me", nil)
	// What was signed in with a code still works.
	root.ok("GET", "/api/me", nil)
	rootOff.bearer = rootToken
	rootOff.ok("GET", "/api/me", nil)
	// On again, the password-only session works again (until it expires).
	dev.ok("GET", "/api/me", nil)

	// The account set up without an authenticator can still be disabled and
	// enabled, and a reset makes its owner add one.
	var devID string
	st.DB.QueryRow(`SELECT id FROM operators WHERE name='dev'`).Scan(&devID)
	root.ok("POST", "/api/operators/"+devID+"/disable", root.confirm(st, nil))
	root.ok("POST", "/api/operators/"+devID+"/enable", root.confirm(st, nil))
	reset := root.ok("POST", "/api/operators/"+devID+"/reset", root.confirm(st, nil))["SetupCode"].(string)
	fresh := newAdminNoToken(t, off)
	secret, step := fresh.enroll(reset)
	fresh.signIn("dev", secret, step+1)

	// A setup started but not finished, then disabled, cannot be enabled
	// into an account without an authenticator.
	halfCode := root.ok("POST", "/api/operators", root.confirm(st, J{"Name": "half"}))["SetupCode"].(string)
	newAdminNoToken(t, on).ok("POST", "/api/enroll", J{"SetupCode": halfCode, "Password": operatorPassword})
	var halfID string
	st.DB.QueryRow(`SELECT id FROM operators WHERE name='half'`).Scan(&halfID)
	root.ok("POST", "/api/operators/"+halfID+"/disable", root.confirm(st, nil))
	root.want(409, "POST", "/api/operators/"+halfID+"/enable", root.confirm(st, nil))
	newAdminNoToken(t, on).want(401, "POST", "/api/login", J{"Name": "half", "Password": operatorPassword})

	actions := logActions(t, st)
	if !strings.Contains(actions, "dev operator.sign_in") {
		t.Fatalf("operator log: %s", actions)
	}
}
