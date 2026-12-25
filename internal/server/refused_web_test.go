package server_test

import "testing"

// The web apps' routes for features this server does not offer answer a
// deliberate 422 with code 2011, which the client shows as a toast, never
// "Unknown endpoint". Anonymous callers are turned away first.
func TestRefusedWebRoutes(t *testing.T) {
	alice, _ := newAlice(t)
	for _, r := range []struct{ method, path string }{
		// Emergency access: asking for it and signing in with it
		// (recovery contacts are served, recovery_contacts.go).
		{"PUT", "/account/v1/access/abc/trigger"},
		{"POST", "/account/v1/access/abc/auth"},
		{"PUT", "/core/v4/settings/loginidentifierpolicy"},
		{"POST", "/core/v4/verify/email"},
		{"POST", "/calendar/v1/videoconferences"},
	} {
		alice.refused(r.method, r.path, J{}, 422, 2011)
		anon := &client{t: t, base: alice.base}
		if status, _ := anon.call(r.method, r.path, J{}); status != 401 {
			t.Errorf("%s %s without a session: %d, want 401", r.method, r.path, status)
		}
	}
	// An access of the emergency type is refused the same way.
	alice.refused("POST", "/account/v1/access", J{"Types": 1}, 422, 2011)
	// The two lists the apps read on load answer, empty.
	for _, p := range []string{"/account/v1/access/incoming", "/account/v1/access/outgoing"} {
		if l := alice.ok("GET", p, nil)["DelegatedAccesses"].([]any); len(l) != 0 {
			t.Errorf("%s: %v", p, l)
		}
	}
}
