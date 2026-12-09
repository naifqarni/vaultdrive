package server

// Routes the Drive web client calls while starting up, after sign-in. They
// describe products this server does not offer (paid plans, the mail
// importer, organisation invitations, other Proton apps). The client treats
// some of them as required: a 404 from payments/v6/plans/entitlements, for
// one, crashes the app ("Something went wrong"). Each answers with the
// empty value the client expects.
func (s *Server) webBootstrapRoutes() {
	// The plans and add-ons with what each grants: none.
	s.handle("GET /payments/v6/plans/entitlements", true, func(c *ctx) (J, error) {
		return J{"Plans": []J{}, "Addons": []J{}}, nil
	})
	// What this account is entitled to beyond the defaults: nothing.
	s.handle("GET /core/v5/entitlements", true, func(c *ctx) (J, error) {
		return J{"UserEntitlements": []J{}, "OrganizationEntitlements": []J{}, "MemberEntitlements": []J{}}, nil
	})
	// The last cancelled subscription, for win-back offers: none.
	s.handle("GET /payments/v6/subscription/latest", true, func(c *ctx) (J, error) {
		return J{"Subscription": nil}, nil
	})
	// Invitations to join an organisation.
	s.handle("GET /core/v4/users/invitations", true, func(c *ctx) (J, error) {
		return J{"UserInvitations": []J{}}, nil
	})
	// Organisations here have one member, so no invitation can be opened,
	// accepted or rejected.
	s.handle("GET /core/v4/users/invitations/{id}", true, func(c *ctx) (J, error) { return nil, errNotFound })
	s.handle("POST /core/v4/users/invitations/{id}/accept", true, func(c *ctx) (J, error) { return nil, errNotFound })
	s.handle("POST /core/v4/users/invitations/{id}/reject", true, func(c *ctx) (J, error) { return nil, errNotFound })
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
	// Client-side usage metrics: accepted and dropped.
	s.handle("POST /feature/v2/frontend/client/metrics", false, func(c *ctx) (J, error) {
		return J{}, nil
	})
	// The public link page (no account) loads the plans and payment methods
	// for its sign-up offer and shows "Something went wrong" on a 404.
	s.handle("GET /payments/v4/plans", false, func(c *ctx) (J, error) {
		return J{"Plans": []J{}}, nil
	})
	s.handle("GET /payments/v5/status", false, s.paymentStatus)
}
