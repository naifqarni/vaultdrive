package server

import "net/http"

// Routes the Drive web app reaches through Proton's shared packages
// (docs/inventory/web-shared-api.txt). This server has no billing, no
// organizations, no session verification and no key transparency log, so
// each one answers the way the hosted API does for an account without them.
func (s *Server) webSharedRoutes() {
	// The password reminder banner (@proton/account-recovery) records that
	// it was shown or dismissed. Nothing to remember: the server never asks.
	s.handle("POST /auth/v4/reminder", true, func(c *ctx) (J, error) {
		var body struct{}
		if err := c.bodyOpt(&body); err != nil {
			return nil, err
		}
		return J{}, nil
	})
	s.handle("DELETE /auth/v4/reminder", true, func(c *ctx) (J, error) { return J{}, nil })

	// Sign-in approval requests from new devices (@proton/account-security).
	// This server never holds a sign-in for approval, so there are none.
	s.handle("GET /account/v1/session-verifications", true, func(c *ctx) (J, error) {
		return J{"SessionVerificationRequests": []J{}}, nil
	})
	noVerification := func(c *ctx) (J, error) {
		return nil, errf(http.StatusUnprocessableEntity, codeNotExists, "Session verification request not found")
	}
	s.handle("POST /account/v1/session-verifications/{uid}/approve", true, noVerification)
	s.handle("POST /account/v1/session-verifications/{uid}/deny", true, noVerification)

	// Accounts are never members of an organization here (Role 0). The web
	// client only asks for admins and members; anyone else gets not-found.
	s.handle("GET /core/v4/members/me", true, func(c *ctx) (J, error) {
		return nil, errf(http.StatusUnprocessableEntity, codeNotExists, "You are not a member of an organization")
	})

	// Payments: no plans can be bought, every payment method is unavailable,
	// and there is no Chargebee site to configure.
	s.handle("GET /payments/v4/plans", false, func(c *ctx) (J, error) { return J{"Plans": []J{}}, nil })
	s.handle("GET /payments/v5/status", false, s.paymentStatus)
	s.handle("GET /payments/v5/init", true, func(c *ctx) (J, error) { return J{"User": nil}, nil })
	s.handle("GET /payments/v5/web-configuration", false, func(c *ctx) (J, error) {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "Payments are not available on this server")
	})

	// Key transparency, older web paths: there is no epoch log.
	s.handle("GET /kt/epochs", true, func(c *ctx) (J, error) { return J{"Total": 0, "Epochs": []J{}}, nil })
	s.handle("GET /kt/v1/epochs/{epochID}/proof", true, s.noKT)
}
