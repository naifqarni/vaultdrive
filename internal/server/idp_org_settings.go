package server

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Single sign-on as an organization's administrators see it in the web app
// (idp_oidc_signin.go has the sign-in itself, operator_panel.go the server operator's side).
//
// The operator decides which email domain an organization signs in, since
// nothing here proves that an organization owns a domain. Within that, the
// organization's administrators see the state of their sign-in and keep the
// provider's details: its issuer, the client and its secret, and whether
// sign-in through it is on.
func (s *Server) orgSSORoutes() {
	s.handle("GET /core/v4/organizations/sso", true, s.getOrgSSO)
	s.handle("PUT /core/v4/organizations/sso", true, s.putOrgSSO)
}

// ssoStatus is an organization's identity provider, without its secret,
// and what is needed to finish setting it up. A nil SSO means that the
// operator has not given the organization a domain to sign in.
func (s *Server) ssoStatus(ctx context.Context, orgID string) (J, error) {
	var orgKey, fpSig sql.NullString
	err := s.st.DB.QueryRowContext(ctx, `SELECT private_key, fingerprint_signature FROM organizations WHERE id=?`, orgID).Scan(&orgKey, &fpSig)
	if err != nil {
		return nil, err
	}
	out := J{"SSO": nil, "Ready": orgKey.Valid && fpSig.Valid, "CallbackPath": "/api/auth/sso/callback", "CallbackURL": ""}
	if base := s.orgSiteURLOrServer(ctx, orgID); base != "" {
		out["CallbackURL"] = ssoRedirectURI(appURLFrom(base, "account"))
	}
	p, err := scanSSOProvider(s.st.DB.QueryRowContext(ctx, `SELECT `+ssoProviderColumns+` FROM sso_providers WHERE org_id=?`, orgID))
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	var members int64
	if err := s.st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE tenant_id=? AND sso=1`, orgID).Scan(&members); err != nil {
		return nil, err
	}
	match := ssoMatchDomain
	if p.byRealm {
		match = ssoMatchRealm
	}
	out["SSO"] = J{"Domain": p.domain, "Issuer": p.issuer, "ClientID": p.clientID, "Enabled": p.enabled, "Members": members,
		"Required": p.required, "MatchBy": match, "RealmDomains": orEmpty(p.realmDomains)}
	return out, nil
}

func (s *Server) getOrgSSO(c *ctx) (J, error) {
	org, err := c.requireOrgAdminFor("account.sso_config.read")
	if err != nil {
		return nil, err
	}
	return s.ssoStatus(c.r.Context(), org.id)
}

// putOrgSSO changes the provider of the caller's organization. The domain
// stays the operator's: there has to be a provider already, and its domain
// is not in the request. As for the operator, the provider is asked for its
// metadata first, and an empty secret keeps the stored one.
func (s *Server) putOrgSSO(c *ctx) (J, error) {
	org, err := c.requireOrgAdminFor("account.sso_config.update")
	if err != nil {
		return nil, err
	}
	var req struct {
		Issuer, ClientID, ClientSecret string
		Enabled                        *bool
		// Required: everyone on the domain signs in through the provider,
		// accounts that had a password too (idp_oidc_signin.go, ssoConverts).
		Required *bool
		srpProof
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	issuer := strings.TrimRight(strings.TrimSpace(req.Issuer), "/")
	clientID := strings.TrimSpace(req.ClientID)
	switch {
	case !validIssuer(issuer):
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "The issuer must be the provider's https URL, such as https://keycloak.example.com/realms/acme")
	case clientID == "" || len(clientID) > 255 || len(req.ClientSecret) > 1024:
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "The client ID is required")
	}
	current, err := scanSSOProvider(c.db().QueryRowContext(c.r.Context(), `SELECT `+ssoProviderColumns+` FROM sso_providers WHERE org_id=?`, org.id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "Single sign-on is not set up for your organization. Ask the server's operator to set its email domain first")
	}
	if err != nil {
		return nil, err
	}
	// Whoever controls the provider can sign in as every member on its
	// domain, so changing it asks for the admin's password, as the other
	// sensitive organization changes do: a stolen session alone is not
	// enough to take over the organization.
	if err := c.requirePasswordScope(req.srpProof); err != nil {
		return nil, err
	}
	// An issuer the administrator chose is reached at public addresses only
	// (oidcContext); one the operator set stays as it is.
	next := current
	next.issuer, next.orgSet = issuer, current.orgSet || issuer != strings.TrimRight(current.issuer, "/")
	if _, err := s.oidc.discover(s.oidcContext(c.r.Context(), next), issuer); errors.Is(err, errPrivate) {
		return nil, errPrivateAddr
	} else if err != nil {
		// The reason goes to the log, not to the caller: the error text
		// (status codes, connection errors) would tell an organization's
		// administrator what answers at addresses of their choosing.
		s.log.Info("single sign-on: issuer check failed", "org", org.id, "issuer", issuer, "err", err)
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "The provider did not answer as an OpenID Connect issuer at "+issuer+"/.well-known/openid-configuration")
	}
	enabled := current.enabled
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	required := current.required
	if req.Required != nil {
		required = *req.Required
	}
	secret := req.ClientSecret
	if secret == "" {
		// The stored secret is the current provider's: it is never sent
		// to another issuer's token endpoint, where whoever runs that one
		// would read it.
		if issuer != strings.TrimRight(current.issuer, "/") {
			return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Enter the client secret: a new issuer needs the secret of its own client")
		}
		secret = current.sealedSecret
	} else if secret, err = s.st.SealString(store.SealSSOClientSecret, org.id, secret); err != nil {
		return nil, err
	}
	res, err := s.st.DB.ExecContext(c.r.Context(), `UPDATE sso_providers SET issuer=?, client_id=?, client_secret=?, enabled=?, required=?, org_set=? WHERE org_id=?`,
		issuer, clientID, secret, boolInt(enabled), boolInt(required), boolInt(next.orgSet), org.id)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 { // the operator removed it meanwhile
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "Single sign-on is not set up for your organization")
	}
	if enabled && required {
		if err := s.endPasswordSessions(c.r.Context(), org.id, current.domain); err != nil {
			return nil, err
		}
	}
	return s.ssoStatus(c.r.Context(), org.id)
}

// endPasswordSessions signs out the members who still sign in with a
// password when the organization starts to require single sign-on: the
// accounts passwordRefusedBySSO would refuse from now on (active members
// other than the owner, with an address on the provider's domain, that have
// not moved to the provider yet). Their next sign-in goes through the
// provider. Sessions of accounts already on the provider are kept.
func (s *Server) endPasswordSessions(ctx context.Context, orgID, domain string) error {
	if domain == "" {
		return nil
	}
	_, err := s.st.DB.ExecContext(ctx, `DELETE FROM sessions WHERE user_id IN (
		SELECT m.user_id FROM org_members m JOIN users u ON u.id=m.user_id
		WHERE m.org_id=? AND m.state=1 AND m.owner=0 AND u.sso=0
		AND EXISTS (SELECT 1 FROM addresses a WHERE a.user_id=m.user_id AND LOWER(a.email) COLLATE "C" ILIKE ?))`,
		orgID, "%@"+strings.ToLower(domain))
	return err
}

func orEmpty(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}
