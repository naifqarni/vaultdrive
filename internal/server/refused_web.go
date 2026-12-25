package server

import "net/http"

// Routes the Account and Calendar web apps can reach for features this server
// does not offer. Each answers a deliberate error the client already handles
// (it shows the message in a toast) instead of "Unknown endpoint", and the
// web build hides the buttons that lead to them (web/scripts/minimal.mjs).
// They are listed in docs/inventory/refused.txt.
var (
	errNoDelegatedAccess   = errf(http.StatusUnprocessableEntity, codeNotAllowed, "Emergency access and data recovery contacts are not available on this server")
	errNoSignInRestriction = errf(http.StatusUnprocessableEntity, codeNotAllowed, "Sign-in protection is not available on this server")
	errNoEmailCodeVerify   = errf(http.StatusUnprocessableEntity, codeNotAllowed, "Verify your recovery email from Recovery > Email, with the link we send")
	errNoVideoConferences  = errf(http.StatusUnprocessableEntity, codeNotAllowed, "Video conferencing links are not available on this server")
)

func (s *Server) refusedWebRoutes() {
	refuse := func(e *apiError) func(c *ctx) (J, error) {
		return func(c *ctx) (J, error) { return nil, e }
	}
	// Delegated access (packages/account/delegatedAccess): handing an
	// account's keys to an emergency or recovery contact. The two lists
	// answer empty (web_bootstrap.go); everything that would create, use or
	// change an access is refused. {a}/{b} covers incoming/{id},
	// outgoing/{id}, {id}/keys and {id}/token, which Go's router cannot
	// register side by side.
	da := refuse(errNoDelegatedAccess)
	s.handle("POST /account/v1/access", true, da)
	s.handle("GET /account/v1/access/{accessA}/{accessB}", true, da)
	s.handle("PUT /account/v1/access/{id}", true, da)
	s.handle("PUT /account/v1/access/{accessA}/{accessB}", true, da)
	s.handle("POST /account/v1/access/{id}/auth", true, da)
	// Account > Sign-in protection (restrict sign-in to some addresses).
	s.handle("PUT /core/v4/settings/loginidentifierpolicy", true, refuse(errNoSignInRestriction))
	// The safety review's code-based recovery email check; the link-based
	// check (POST core/v4/verify/send) is served.
	s.handle("POST /core/v4/verify/email", true, refuse(errNoEmailCodeVerify))
	// Zoom links in the event form (packages/calendar-video-conferencing).
	s.handle("POST /calendar/v1/videoconferences", true, refuse(errNoVideoConferences))
}
