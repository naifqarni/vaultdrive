package server_test

import (
	"strings"
	"testing"
)

// Once an organization's own address works, its accounts sign in there only:
// the main address treats them as unknown accounts and their sessions stop
// working there. The operator can open the main address again for a while.
func TestOrgHomeOnly(t *testing.T) {
	s := newOrgDomainSetup(t)
	s.verify(t, s.acme, "acme.test")
	main := s.c.as("", "")

	// Verified but never used: a half-finished setup locks nobody out.
	mainAlice := s.c.as("", "")
	if status, res := mainAlice.login("alice", "correct horse"); status != 200 {
		t.Fatalf("alice on the main address before Acme's is used: %d %v", status, res)
	}
	_, refreshRes := s.c.as("", "").login("alice", "correct horse")
	mainAlice.ok("GET", "/core/v4/users", nil)
	if got := s.admin.ok("GET", s.domainPath(s.acme), nil)["Domain"].(J); got["HomeOnly"] != false || got["HomeUsed"] != float64(0) {
		t.Fatalf("before use: %v", got)
	}

	// Alice uses Acme's own address: from now on she signs in there only.
	home := onHost(s.c.as("", ""), "drive.acme.test")
	if status, _ := home.login("alice", "correct horse"); status != 200 {
		t.Fatal("alice on Acme's address")
	}
	home.ok("GET", "/core/v4/users", nil)
	if got := s.admin.ok("GET", s.domainPath(s.acme), nil)["Domain"].(J); got["HomeOnly"] != true || got["HomeUsed"] == float64(0) {
		t.Fatalf("after use: %v", got)
	}

	// Her session on the main address stops working, and is not renewed there.
	mainAlice.refused("GET", "/core/v4/users", nil, 401, 401)
	main.refused("POST", "/auth/v4/refresh", J{"UID": refreshUID(refreshRes), "RefreshToken": refreshRes["RefreshToken"], "GrantType": "refresh_token"}, 422, 10013)
	// On her own address the same kind of session goes on working.
	home.ok("GET", "/core/v4/users", nil)

	// The main address answers as for an unknown name: the same kind of
	// challenge, and the same refusal of the password.
	for _, name := range []string{"alice", "alice@acme.test"} {
		info := main.ok("POST", "/core/v4/auth/info", J{"Username": name, "Intent": "Proton"})
		if info["Modulus"] == nil || info["Salt"] == nil || info["SSOChallengeToken"] != nil || info["Details"] != nil {
			t.Fatalf("info for %s on the main address: %v", name, info)
		}
		if status, res := loginOn(s.c, "", name); status != 422 || res["Code"] != float64(8002) {
			t.Fatalf("%s on the main address: %d %v", name, status, res)
		}
		if status, res := loginOn(s.c, "drive.vault.test", name); status != 422 || res["Code"] != float64(8002) {
			t.Fatalf("%s on drive.vault.test: %d %v", name, status, res)
		}
	}
	// The same password still signs in on Acme's address.
	if status, _ := loginOn(s.c, "account.acme.test", "alice"); status != 200 {
		t.Fatal("alice on her own address")
	}
	// Mallory's organization has no address of its own: she keeps the main one.
	if status, _ := loginOn(s.c, "", "mallory"); status != 200 {
		t.Fatal("mallory on the main address")
	}

	// A session passed on (forked) from Acme's address does not start one on
	// the main address.
	fork := home.ok("POST", "/auth/v4/sessions/forks", J{"Payload": "", "ChildClientID": "web-drive", "Independent": 0})
	main.refused("GET", "/auth/v4/sessions/forks/"+fork["Selector"].(string), nil, 422, 2501)
	// While on Acme's address it does.
	fork = home.ok("POST", "/auth/v4/sessions/forks", J{"Payload": "", "ChildClientID": "web-drive", "Independent": 0})
	onHost(s.c.as("", ""), "drive.acme.test").ok("GET", "/auth/v4/sessions/forks/"+fork["Selector"].(string), nil)

	// The operator opens the main address for a while: recorded, and it works.
	if status, res := s.admin.call("PUT", s.domainPath(s.acme)+"/main-address", J{"Hours": 0}); status != 400 {
		t.Fatalf("0 hours: %d %v", status, res)
	}
	if status, res := s.admin.call("PUT", s.domainPath(s.acme)+"/main-address", J{"Hours": 24*7 + 1}); status != 400 {
		t.Fatalf("over a week: %d %v", status, res)
	}
	if status, _ := s.admin.call("PUT", s.domainPath(s.rival)+"/main-address", J{"Hours": 2}); status != 404 {
		t.Fatal("an organization without an address")
	}
	got := s.admin.ok("PUT", s.domainPath(s.acme)+"/main-address", J{"Hours": 2})["Domain"].(J)
	if got["HomeOnly"] != false || got["MainUntil"] == float64(0) {
		t.Fatalf("main address allowed: %v", got)
	}
	if status, res := loginOn(s.c, "", "alice"); status != 200 {
		t.Fatalf("alice on the main address while allowed: %d %v", status, res)
	}
	// And closes it again.
	if got := s.admin.ok("DELETE", s.domainPath(s.acme)+"/main-address", nil)["Domain"].(J); got["HomeOnly"] != true || got["MainUntil"] != float64(0) {
		t.Fatalf("main address closed: %v", got)
	}
	if status, _ := loginOn(s.c, "", "alice"); status != 422 {
		t.Fatal("alice on the main address once closed")
	}
	// The operator can also forget that the address was used.
	if got := s.admin.ok("DELETE", s.domainPath(s.acme)+"/home-used", nil)["Domain"].(J); got["HomeOnly"] != false || got["HomeUsed"] != float64(0) {
		t.Fatalf("home use forgotten: %v", got)
	}
	if status, _ := loginOn(s.c, "", "alice"); status != 200 {
		t.Fatal("alice on the main address once forgotten")
	}
	if status, _ := s.admin.call("DELETE", s.domainPath(s.rival)+"/home-used", nil); status != 404 {
		t.Fatal("forgetting for an organization without an address")
	}
	if got := s.admin.ok("GET", "/api/audit?q=operator.org_home_reset", nil); len(auditActions(got)) != 1 {
		t.Errorf("audit log: %v", got)
	}
	// The next full session there marks it again, recorded with who it was.
	home.ok("GET", "/core/v4/users", nil)
	if got := s.admin.ok("GET", s.domainPath(s.acme), nil)["Domain"].(J); got["HomeOnly"] != true {
		t.Fatalf("used again: %v", got)
	}
	if got := s.admin.ok("GET", "/api/audit?q=org.domain_in_use", nil); len(auditActions(got)) != 2 {
		t.Errorf("first-use audit events: %v", got)
	}
	log := s.admin.ok("GET", "/api/audit?q=operator.org_main_address", nil)
	text := strings.Join(auditActions(log), " ")
	for _, want := range []string{"operator.org_main_address_allowed", "operator.org_main_address_closed"} {
		if !strings.Contains(text, want) {
			t.Errorf("audit log has no %s: %v", want, log)
		}
	}

	// Another address starts over: nothing is closed until it is used.
	s.verify(t, s.acme, "acme2.test")
	if status, res := loginOn(s.c, "", "alice"); status != 200 {
		t.Fatalf("alice on the main address after Acme's address changed: %d %v", status, res)
	}
}

func refreshUID(res J) string {
	uid, _ := res["UID"].(string)
	return uid
}

// auditActions lists the actions of GET /api/audit's events.
func auditActions(log J) []string {
	var out []string
	events, _ := log["Events"].([]any)
	for _, e := range events {
		if m, ok := e.(J); ok {
			if a, ok := m["Action"].(string); ok {
				out = append(out, a)
			}
		}
	}
	return out
}
