package server

// Routes the Drive web client calls while starting up, after sign-in. They
// describe products this server does not offer (paid plans, the mail
// importer, organisation invitations, other Proton apps). The client treats
// some of them as required: a 404 from payments/v6/plans/entitlements, for
// one, crashes the app ("Something went wrong"). Each answers with the
// empty value the client expects.
func (s *Server) webBootstrapRoutes() {
	// The last cancelled subscription, for win-back offers: none.
	s.handle("GET /payments/v6/subscription/latest", true, func(c *ctx) (J, error) {
		return J{"Subscription": nil}, nil
	})
	// Other Proton apps the account can switch to: none, only Drive is served.
	s.handle("GET /core/v4/users/apps", true, func(c *ctx) (J, error) {
		return J{"Apps": []J{}}, nil
	})
	// Settings for the mail and calendar importer (Easy Switch).
	s.handle("GET /core/v4/system/config", true, func(c *ctx) (J, error) {
		return J{"Config": J{}}, nil
	})
	// Running imports from other providers: none.
	s.handle("GET /importer/v1/importers", true, func(c *ctx) (J, error) {
		return J{"Importers": []J{}}, nil
	})
	// Emergency (delegated) access given to or by the user: none. The
	// Account app shows "Unknown endpoint" when these are missing.
	for _, p := range []string{"GET /account/v1/access/incoming", "GET /account/v1/access/outgoing"} {
		s.handle(p, true, func(c *ctx) (J, error) {
			return J{"DelegatedAccesses": []J{}}, nil
		})
	}
	// User groups of the organization, and the groups the user belongs to:
	// none, groups are not offered.
	s.handle("GET /core/v4/groups", true, func(c *ctx) (J, error) {
		return J{"Groups": []J{}, "Total": 0}, nil
	})
	s.handle("GET /core/v4/groups/members/internal", true, func(c *ctx) (J, error) {
		return J{"Memberships": []J{}}, nil
	})
	// The referral program's rewards: there is none, so every amount is 0.
	// The Account app shows "Unknown endpoint" when this is missing.
	s.handle("GET /core/v4/referrals/info", true, func(c *ctx) (J, error) {
		return J{"Currency": "USD", "RefereeRewardAmount": 0, "RefereeRewardType": "fixed",
			"ReferrerRewardAmount": 0, "MaxRewardAmount": 0}, nil
	})
	// Mail forwarding syncs from other providers: none.
	s.handle("GET /importer/v1/sync", true, func(c *ctx) (J, error) {
		return J{"Syncs": []J{}}, nil
	})
	// Addresses cannot be deleted here (only disabled with their account).
	// The Account app shows a "Not found" error when this is missing.
	s.handle("GET /core/v4/addresses/allowAddressDeletion", true, func(c *ctx) (J, error) {
		return J{"AddressDeletion": J{"Allow": false}}, nil
	})
	// Client-side usage metrics: accepted and dropped.
	s.handle("POST /feature/v2/frontend/client/metrics", false, func(c *ctx) (J, error) {
		return J{}, nil
	})
}
