package server

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/naifqarni/vaultdrive/internal/keycloak"
)

// People management for organizations that sign in through our own
// single sign-on (idp_realm.go). Their administrators manage people in the
// web app's Users page, as in any organization, and the realm follows:
//
//   - Adding a user with an address on the organization's sign-in domain
//     (the app's invitation) makes them in the realm, with no password, and
//     the realm emails them a link to choose one. Their account here is made
//     at once, as it would be at their first sign-in, so the admin sees them
//     in the list; their keys are still made in their own browser.
//   - Disabling or enabling the user does the same in the realm.
//   - Deleting the user deletes them from the realm, so they cannot sign in
//     again and come back as a new member.
//
// People added in the realm's own console still get their account at their
// first sign-in, and realmSync (idp_realm.go) still follows the realm.

// realmSetupLinkTTL is how long the "choose your password" link works.
const realmSetupLinkTTL = 7 * 24 * time.Hour

// realmWelcomeURL is where a person lands after choosing their password:
// the Drive app next to the account origin.
func realmWelcomeURL(accountOrigin string) string {
	return strings.Replace(accountOrigin, "://account.", "://drive.", 1) + "/"
}

// orgRealmProvider is the realm and the sign-in settings of an organization
// that signs in through a realm we made for it. ok is false for any other,
// and for a realm the customer attached: that realm is theirs (they sign in
// to other apps with it), so nothing in Drive's Users page adds, disables or
// deletes its users.
func (s *Server) orgRealmProvider(ctx context.Context, q querier, orgID string) (realm string, p ssoProvider, ok bool, err error) {
	if s.cfg.Keycloak == nil {
		return "", p, false, nil
	}
	var attached bool
	err = q.QueryRow(`SELECT realm, attached FROM org_realms WHERE org_id=?`, orgID).Scan(&realm, &attached)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && attached) {
		return "", p, false, nil
	}
	if err != nil {
		return "", p, false, err
	}
	p, err = scanSSOProvider(q.QueryRow(`SELECT `+ssoProviderColumns+` FROM sso_providers WHERE org_id=? AND enabled=1`, orgID))
	if errors.Is(err, sql.ErrNoRows) {
		return "", p, false, nil
	}
	if err != nil {
		return "", p, false, err
	}
	return realm, p, p.issuer == s.cfg.Keycloak.Issuer(realm), nil
}

// onSignInDomain reports whether an address is one the provider signs in.
func onSignInDomain(p ssoProvider, email string) bool { return onProviderDomain(p, email) }

// realmErr turns a failure of our sign-in service into an answer for the
// web app.
func realmErr(err error) error {
	if errors.Is(err, keycloak.ErrNoMail) {
		return errf(http.StatusUnprocessableEntity, codeNotAllowed,
			"This server has no email set up (SMTP), so the new user cannot be sent their sign-in link")
	}
	return errf(http.StatusBadGateway, codeInvalidRequirements, "The sign-in service could not be reached. Try again in a moment")
}

// enrolRealmUser makes sure a person is in the realm and able to sign in,
// and emails them the link to choose their password. A user made here is
// deleted again when the email cannot be sent.
func (s *Server) enrolRealmUser(ctx context.Context, orgID, realm, email, name string) error {
	kc := s.cfg.Keycloak
	ctx = context.WithoutCancel(ctx)
	id, created := "", false
	u, err := kc.FindUser(ctx, realm, email)
	switch {
	case err == nil:
		id = u.ID
		if !u.Enabled {
			err = kc.SetEnabled(ctx, realm, id, true)
		}
	case errors.Is(err, keycloak.ErrNotFound):
		first, last, _ := strings.Cut(strings.TrimSpace(name), " ")
		id, err = kc.CreateUser(ctx, realm, keycloak.User{Email: email, FirstName: first, LastName: strings.TrimSpace(last)}, "")
		created = err == nil
	}
	if err != nil {
		s.log.Error("our single sign-on: adding a user to the realm", "org", orgID, "realm", realm, "err", err)
		return realmErr(err)
	}
	spec, err := s.realmClientSpec(ctx, orgID)
	if err == nil {
		err = kc.UpdateClient(ctx, realm, spec)
	}
	if err == nil {
		err = kc.SendSetupEmail(ctx, realm, id, realmClientID, spec.RedirectURIs[len(spec.RedirectURIs)-1], realmSetupLinkTTL)
	}
	if err != nil {
		s.log.Error("our single sign-on: sending a new user their link", "org", orgID, "realm", realm, "err", err)
		if created {
			kc.DeleteUser(ctx, realm, id)
		}
		return realmErr(err)
	}
	return nil
}

// inviteRealmMember answers the app's invitation of a person whose address
// is on the organization's sign-in domain. done is false for anyone else,
// who is invited by email as before (org_member_invite.go).
func (s *Server) inviteRealmMember(c *ctx, org orgMembership, name, address string, maxSpace, maxVPN, maxAI, maxLumo int64) (J, bool, error) {
	realm, p, ok, err := s.orgRealmProvider(c.Context(), s.st.DB, org.id)
	if err != nil || !ok || !onSignInDomain(p, address) {
		return nil, err != nil, err
	}
	var taken int
	if err := s.st.DB.QueryRowContext(c.Context(), `SELECT (SELECT COUNT(*) FROM users WHERE name=?1)+(SELECT COUNT(*) FROM addresses WHERE email=?1)`, address).Scan(&taken); err != nil {
		return nil, true, err
	}
	if taken > 0 {
		return nil, true, errf(http.StatusConflict, codeEmailTaken, "Email address already used")
	}
	// The room is checked before the person hears from us.
	if err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error { return s.checkOrgCapacity(tx, org.id, maxSpace, "") }); err != nil {
		return nil, true, err
	}
	if err := s.enrolRealmUser(c.Context(), org.id, realm, address, name); err != nil {
		return nil, true, err
	}
	var memberID string
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		_, memberIDNew, err := s.provisionSSOMember(tx, org.id, address, name, maxSpace, c.userID)
		if err != nil {
			return err
		}
		memberID = memberIDNew
		_, err = tx.Exec(`UPDATE org_members SET max_vpn=?, max_ai=?, max_lumo=? WHERE id=?`, max(maxVPN, 0), max(maxAI, 0), max(maxLumo, 0), memberID)
		return err
	})
	if err != nil {
		return nil, true, err
	}
	j, err := s.getMember(c.withPath("id", memberID))
	return j, true, err
}

// realmUserOf finds a member's user in the realm: by the subject the realm
// signed them in with, or else by their address on the sign-in domain.
func (s *Server) realmUserOf(ctx context.Context, orgID, realm string, p ssoProvider, userID string) (string, error) {
	kc := s.cfg.Keycloak
	var subject string
	err := s.st.DB.QueryRowContext(ctx, `SELECT subject FROM sso_subjects WHERE org_id=? AND user_id=? ORDER BY seen DESC LIMIT 1`, orgID, userID).Scan(&subject)
	if err == nil {
		return subject, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	rows, err := s.st.DB.QueryContext(ctx, `SELECT email FROM addresses WHERE user_id=? ORDER BY ord`, userID)
	if err != nil {
		return "", err
	}
	var emails []string
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			rows.Close()
			return "", err
		}
		emails = append(emails, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return "", err
	}
	for _, e := range emails {
		if !onSignInDomain(p, e) {
			continue
		}
		u, err := kc.FindUser(ctx, realm, e)
		if err == nil {
			return u.ID, nil
		}
		if !errors.Is(err, keycloak.ErrNotFound) {
			return "", err
		}
	}
	return "", keycloak.ErrNotFound
}

// realmFollowMember disables, enables or deletes a member's realm user, before
// the same is done here. Nothing for an organization without a realm, or a
// member the realm does not know.
func (s *Server) realmFollowMember(c *ctx, orgID string, r memberRow, action string) error {
	if !r.userID.Valid {
		return nil
	}
	realm, p, ok, err := s.orgRealmProvider(c.Context(), s.st.DB, orgID)
	if err != nil || !ok {
		return err
	}
	ctx := context.WithoutCancel(c.Context())
	id, err := s.realmUserOf(ctx, orgID, realm, p, r.userID.String)
	if errors.Is(err, keycloak.ErrNotFound) {
		return nil
	}
	if err == nil {
		switch action {
		case "disable":
			err = s.cfg.Keycloak.SetEnabled(ctx, realm, id, false)
		case "enable":
			err = s.cfg.Keycloak.SetEnabled(ctx, realm, id, true)
		case "delete":
			err = s.cfg.Keycloak.DeleteUser(ctx, realm, id)
		}
	}
	if errors.Is(err, keycloak.ErrNotFound) {
		return nil
	}
	if err == nil && action == "enable" {
		// Disabling stopped them in the realm, which the realm sync then
		// copied here; that ends now, not at the next sync.
		_, err = s.st.DB.ExecContext(ctx, `UPDATE users SET suspended=0, scim_suspended=0 WHERE id=? AND scim_suspended=1`, r.userID.String)
	}
	if err != nil {
		s.log.Error("our single sign-on: following a member change", "org", orgID, "realm", realm, "action", action, "err", err)
		return realmErr(err)
	}
	return nil
}

// enrolRealmAddress adds a password member to the realm when an admin gives
// them an address on the sign-in domain of an organization that requires
// single sign-on: they could not sign in otherwise. At their first sign-in
// there they move to it (ssoConverts).
func (s *Server) enrolRealmAddress(c *ctx, orgID, userID, email string) error {
	realm, p, ok, err := s.orgRealmProvider(c.Context(), s.st.DB, orgID)
	if err != nil || !ok || !p.required || !onSignInDomain(p, email) {
		return err
	}
	var name string
	var sso bool
	if err := s.st.DB.QueryRowContext(c.Context(), `SELECT COALESCE(display_name,''), sso FROM users WHERE id=?`, userID).Scan(&name, &sso); err != nil || sso {
		return err
	}
	var taken int
	if err := s.st.DB.QueryRowContext(c.Context(), `SELECT (SELECT COUNT(*) FROM users WHERE name=?1)+(SELECT COUNT(*) FROM addresses WHERE email=?1)`, email).Scan(&taken); err != nil {
		return err
	}
	if taken > 0 {
		return errf(http.StatusConflict, codeEmailTaken, "Email address already used")
	}
	return s.enrolRealmUser(c.Context(), orgID, realm, email, name)
}
