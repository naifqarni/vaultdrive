package server

// Routes the Drive web client calls while starting up, after sign-in. They
// describe products this server does not offer (paid plans, the mail
// importer, organisation invitations, other Proton apps). The client treats
// some of them as required: a 404 from payments/v6/plans/entitlements, for
// one, crashes the app ("Something went wrong"). Each answers with the
// empty value the client expects.
// noProductEvents is the event cursor of the apps this server does not serve.
const noProductEvents = "vaultdrive-none"

// switcherApps are the products GET /core/v4/users/apps lists, in the
// names of @protontech/proton-apps.
var switcherApps = []string{"Drive", "Calendar", "Docs"}

func (s *Server) webBootstrapRoutes() {
	// The last cancelled subscription, for win-back offers: none.
	s.handle("GET /payments/v6/subscription/latest", true, func(c *ctx) (J, error) {
		return J{"Subscription": nil}, nil
	})
	// The apps the account can switch to: the web apps this server has
	// (web/build.sh). The web apps' app switcher lists exactly these, and
	// hides itself when there is only one.
	s.handle("GET /core/v4/users/apps", true, func(c *ctx) (J, error) {
		apps := []J{}
		for _, product := range switcherApps {
			apps = append(apps, J{"Product": product, "Tier": nil})
		}
		return J{"Apps": apps}, nil
	})
	// OAuth tokens for other providers (Easy Switch imports, Zoom links in
	// Calendar events): none. Calendar's event form asks for them and
	// reloads the app on a 404.
	s.handle("GET /oauth-token/v1/tokens", true, func(c *ctx) (J, error) {
		return J{"Tokens": []J{}}, nil
	})
	// End-to-end encrypted mail forwardings, which the Account app's
	// Encryption and keys page lists (they pause post-quantum keys). Mail is
	// not served, so there are none; without these the page fails to load.
	s.handle("GET /mail/v4/forwardings/outgoing", true, func(c *ctx) (J, error) {
		return J{"OutgoingAddressForwardings": []any{}, "Total": 0}, nil
	})
	s.handle("GET /mail/v4/forwardings/incoming", true, func(c *ctx) (J, error) {
		return J{"IncomingAddressForwardings": []any{}, "Total": 0}, nil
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
	// Invoices: none, nothing is ever billed. The Account dashboard shows
	// "Unknown endpoint" when this is missing (found on the live alpha).
	for _, v := range []string{"v4", "v5"} {
		s.handle("GET /payments/"+v+"/invoices", true, func(c *ctx) (J, error) {
			return J{"Invoices": []J{}, "Total": 0}, nil
		})
	}
	// Event loops of Mail and Contacts, which this server does not serve,
	// and the older Calendar ones: a fixed cursor that never has news. The
	// calendar/v6 loop is served in calendar_events.go.
	for _, app := range []string{"mail", "contacts", "calendar"} {
		for _, v := range []string{"v4", "v5", "v6"} {
			if app == "calendar" && v == "v6" {
				continue
			}
			s.handle("GET /"+app+"/"+v+"/events/latest", true, func(c *ctx) (J, error) {
				return J{"EventID": noProductEvents}, nil
			})
			s.handle("GET /"+app+"/"+v+"/events/{id}", true, func(c *ctx) (J, error) {
				if c.r.PathValue("id") != noProductEvents {
					return nil, errNotFound
				}
				return J{"EventID": noProductEvents, "More": 0, "Refresh": 0}, nil
			})
		}
	}
	// Mail settings, which the Contacts panel reads for the most addresses
	// a contact group may hold (RecipientLimit). Mail is not served, so
	// these are Proton's defaults and never change.
	s.handle("GET /mail/v4/settings", true, func(c *ctx) (J, error) {
		return J{"MailSettings": J{"DisplayName": "", "Signature": "", "Theme": "", "RecipientLimit": 100,
			"AutoSaveContacts": 1, "ComposerMode": 0, "ViewMode": 0, "ViewLayout": 0, "PageSize": 50,
			"NumMessagePerPage": 50, "Shortcuts": 1, "ConfirmLink": 1, "DelaySendSeconds": 10, "HideRemoteImages": 0,
			"HideEmbeddedImages": 0, "ImageProxy": 1, "Sign": 0, "AttachPublicKey": 0, "RightToLeft": 0, "KT": s.ktMailSetting()}}, nil
	})
	// Client-side usage metrics: accepted and dropped.
	s.handle("POST /feature/v2/frontend/client/metrics", false, func(c *ctx) (J, error) {
		return J{}, nil
	})
}
