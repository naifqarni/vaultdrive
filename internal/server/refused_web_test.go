package server_test

import "testing"

// The web apps' routes for features this server does not offer answer a
// deliberate 422 with code 2011, which the client shows as a toast, never
// "Unknown endpoint". Anonymous callers are turned away first.
func TestRefusedWebRoutes(t *testing.T) {
	alice, _ := newAlice(t)
	for _, r := range []struct{ method, path string }{
		{"POST", "/account/v1/access"},
		{"GET", "/account/v1/access/incoming/abc"},
		{"GET", "/account/v1/access/outgoing/abc"},
		{"GET", "/account/v1/access/abc/keys"},
		{"GET", "/account/v1/access/abc/token"},
		{"PUT", "/account/v1/access/abc"},
		{"PUT", "/account/v1/access/abc/delete"},
		{"PUT", "/account/v1/access/abc/reset"},
		{"PUT", "/account/v1/access/abc/recover"},
		{"PUT", "/account/v1/access/abc/trigger"},
		{"PUT", "/account/v1/access/abc/token"},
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
	// The two lists the apps read on load still answer, empty.
	for _, p := range []string{"/account/v1/access/incoming", "/account/v1/access/outgoing"} {
		alice.ok("GET", p, nil)
	}
}
