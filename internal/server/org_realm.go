package server

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base32"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/naifqarni/vaultdrive/internal/keycloak"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// Our single sign-on for hosted customers (docs/admin.md, "Our single
// sign-on").
//
// With Config.Keycloak set, the operator gives an organization its own realm
// in the server's Keycloak in one step: the realm, a vaultdrive client with
// the redirect and back-channel logout addresses, and the customer's first
// administrator, who manages the realm's users in its admin console. The
// organization's single sign-on is set to that realm.
//
// The server then keeps members in step with the realm:
//
//   - a user who is disabled or deleted in the realm is suspended here and
//     their sessions end (syncRealm, every minute and on demand); enabled
//     again, the suspension is lifted;
//   - when a user's session ends in Keycloak (they sign out, or an
//     administrator signs them out), Keycloak calls the back-channel logout
//     address and their sessions here end too (ssoBackchannelLogout).
//
// Files stay end-to-end encrypted: the realm vouches for who someone is, and
// their keys are still unlocked on their own devices (auth_devices.go).

const (
	realmClientID     = "vaultdrive"
	realmSyncInterval = time.Minute
)

var realmName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,38}[a-z0-9]$`)

// realmSlug makes a realm name from an organization's name.
func realmSlug(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
			dash = false
		case b.Len() > 0 && !dash:
			b.WriteByte('-')
			dash = true
		}
	}
	s := strings.Trim(b.String(), "-")
	if len(s) > 32 {
		s = strings.Trim(s[:32], "-")
	}
	if len(s) < 3 {
		s = "org-" + s
	}
	return strings.Trim(s, "-")
}

// reservedRealm reports realm names the operator may not take: Keycloak's
// own, and names that read as the operator's.
func reservedRealm(name string) bool {
	switch name {
	case "master", "admin", "realms", "resources", "account", "operator", "vaultdrive":
		return true
	}
	return false
}

// realmAccountOrigins are the Account app addresses an organization signs in
// on: the server's own, and the organization's custom domain once verified.
func (s *Server) realmAccountOrigins(ctx context.Context, orgID string) ([]string, error) {
	var out []string
	if base := strings.TrimRight(s.cfg.PublicURL, "/"); base != "" {
		out = append(out, appURLFrom(base, "account"))
	}
	var d string
	err := s.st.DB.QueryRowContext(ctx, `SELECT domain FROM org_domains WHERE org_id=? AND verified=1`, orgID).Scan(&d)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if d != "" {
		scheme := "https"
		if strings.HasPrefix(s.cfg.PublicURL, "http://") {
			scheme = "http"
		}
		out = append(out, scheme+"://account."+d)
	}
	if len(out) == 0 {
		return nil, adminErr(http.StatusConflict, "The server's public URL is not set (VAULTDRIVE_PUBLIC_URL), so the realm's redirect address cannot be made")
	}
	return out, nil
}

func (s *Server) realmClientSpec(ctx context.Context, orgID string) (keycloak.ClientSpec, error) {
	origins, err := s.realmAccountOrigins(ctx, orgID)
	if err != nil {
		return keycloak.ClientSpec{}, err
	}
	spec := keycloak.ClientSpec{ClientID: realmClientID, BackchannelLogoutURL: origins[0] + "/api/auth/sso/backchannel-logout"}
	for _, o := range origins {
		spec.RedirectURIs = append(spec.RedirectURIs, ssoRedirectURI(o))
	}
	// Where the "choose your password" link ends: the Drive app.
	for _, o := range origins {
		spec.RedirectURIs = append(spec.RedirectURIs, realmWelcomeURL(o))
	}
	return spec, nil
}

// refreshRealmClient sets the sign-in addresses of an organization's realm
// client again, after its custom domain changed. Nothing when it has no realm.
func (s *Server) refreshRealmClient(ctx context.Context, orgID string) {
	if s.cfg.Keycloak == nil {
		return
	}
	var realm string
	if err := s.st.DB.QueryRowContext(ctx, `SELECT realm FROM org_realms WHERE org_id=?`, orgID).Scan(&realm); err != nil {
		return
	}
	spec, err := s.realmClientSpec(ctx, orgID)
	if err == nil {
		err = s.cfg.Keycloak.UpdateClient(context.WithoutCancel(ctx), realm, spec)
	}
	if err != nil {
		s.log.Error("our single sign-on: updating the realm's sign-in addresses", "org", orgID, "realm", realm, "err", err)
		s.st.DB.ExecContext(ctx, `UPDATE org_realms SET sync_error=? WHERE org_id=?`, "updating the sign-in addresses: "+err.Error(), orgID)
	}
}

func (a *adminAPI) keycloak() (*keycloak.Client, error) {
	if a.s.cfg.Keycloak == nil {
		return nil, adminErr(http.StatusConflict, "This server has no single sign-on service set up (VAULTDRIVE_KEYCLOAK_URL and its service account)")
	}
	return a.s.cfg.Keycloak, nil
}

func temporaryPassword() (string, error) {
	raw := make([]byte, 10)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	// Mixed case and a digit, for realms' password policies.
	return "Vd1-" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw)), nil
}

// orgRealm serves GET /api/organizations/{id}/realm.
func (a *adminAPI) orgRealm(r *http.Request) (any, error) {
	id := r.PathValue("id")
	if _, _, err := a.orgName(r); err != nil {
		return nil, err
	}
	out := J{"Available": a.s.cfg.Keycloak != nil, "Realm": nil}
	var realm, syncErr string
	var created, synced int64
	err := a.s.st.DB.QueryRowContext(r.Context(), `SELECT realm, created, synced, sync_error FROM org_realms WHERE org_id=?`, id).
		Scan(&realm, &created, &synced, &syncErr)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	var members, suspended int64
	if err := a.s.st.DB.QueryRowContext(r.Context(), `SELECT COUNT(*), COALESCE(SUM(CASE WHEN u.scim_suspended=1 THEN 1 ELSE 0 END),0)
		FROM org_members m JOIN users u ON u.id=m.user_id WHERE m.org_id=? AND u.sso=1`, id).Scan(&members, &suspended); err != nil {
		return nil, err
	}
	info := J{"Name": realm, "CreateTime": created, "SyncTime": synced, "SyncError": syncErr,
		"Members": members, "Deactivated": suspended}
	if kc := a.s.cfg.Keycloak; kc != nil {
		info["Issuer"] = kc.Issuer(realm)
		info["ConsoleURL"] = kc.ConsoleURL(realm)
		if on, err := kc.TwoFactor(r.Context(), realm); err == nil {
			info["TwoFactor"] = on
		}
	}
	out["Realm"] = info
	return out, nil
}

// createOrgRealm serves POST /api/organizations/{id}/realm: the realm, its
// client and its first administrator, and the organization's single
// sign-on set to it.
func (a *adminAPI) createOrgRealm(r *http.Request) (any, error) {
	kc, err := a.keycloak()
	if err != nil {
		return nil, err
	}
	id, orgName, err := a.orgName(r)
	if err != nil {
		return nil, err
	}
	var req struct {
		Realm, EmailDomain, AdminEmail, AdminName string
		TwoFactor                                 *bool
		RequireSingleSignOn                       *bool
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4096)).Decode(&req); err != nil {
		return nil, adminErr(http.StatusBadRequest, "Invalid request")
	}
	domain := strings.ToLower(strings.TrimSpace(req.EmailDomain))
	if domain == "" || len(domain) > 253 || strings.ContainsAny(domain, "@/ :") || !strings.Contains(domain, ".") {
		return nil, adminErr(http.StatusBadRequest, "Enter the email domain of the organization's people, such as acme.com")
	}
	realm := strings.ToLower(strings.TrimSpace(req.Realm))
	if realm == "" {
		realm = realmSlug(orgName)
	}
	if !realmName.MatchString(realm) || reservedRealm(realm) {
		return nil, adminErr(http.StatusBadRequest, "The realm name must be 3 to 40 lower-case letters, digits and dashes, and not a reserved name")
	}
	// The customer's first realm administrator: the organization's owner
	// unless the operator names someone else on the domain.
	adminEmail := normEmail(req.AdminEmail)
	if adminEmail == "" {
		if err := a.s.st.DB.QueryRowContext(r.Context(), `SELECT a.email FROM org_members m JOIN addresses a ON a.user_id=m.user_id AND a.ord=1
			WHERE m.org_id=? AND m.owner=1`, id).Scan(&adminEmail); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	if _, d, ok := cutLastAt(adminEmail); !ok || d != domain {
		return nil, adminErr(http.StatusBadRequest, "Enter the email address of the realm's first administrator, on "+domain)
	}
	var taken int
	if err := a.s.st.DB.QueryRowContext(r.Context(), `SELECT (SELECT COUNT(*) FROM org_realms WHERE org_id=?) + (SELECT COUNT(*) FROM sso_providers WHERE org_id=?)`,
		id, id).Scan(&taken); err != nil {
		return nil, err
	}
	if taken > 0 {
		return nil, adminErr(http.StatusConflict, "This organization already has single sign-on. Remove it first")
	}
	if err := a.s.st.DB.QueryRowContext(r.Context(), `SELECT (SELECT COUNT(*) FROM org_realms WHERE realm=?) + (SELECT COUNT(*) FROM sso_providers WHERE domain=?)`,
		realm, domain).Scan(&taken); err != nil {
		return nil, err
	}
	if taken > 0 {
		return nil, adminErr(http.StatusConflict, "That realm name or email domain is already used by another organization")
	}
	spec, err := a.s.realmClientSpec(r.Context(), id)
	if err != nil {
		return nil, err
	}
	password, err := temporaryPassword()
	if err != nil {
		return nil, err
	}

	ctx := context.WithoutCancel(r.Context())
	twoFactor := req.TwoFactor == nil || *req.TwoFactor
	if err := kc.CreateRealm(ctx, keycloak.RealmSpec{Name: realm, DisplayName: orgName, TwoFactor: twoFactor}); err != nil {
		if errors.Is(err, keycloak.ErrConflict) {
			return nil, adminErr(http.StatusConflict, "A realm with that name already exists in the single sign-on service")
		}
		return nil, adminErr(http.StatusBadGateway, "The single sign-on service refused the new realm: "+err.Error())
	}
	// From here on, a failure removes the realm again, so a retry starts clean.
	undo := func(cause error) (any, error) {
		if derr := kc.DeleteRealm(ctx, realm); derr != nil {
			a.s.log.Error("our single sign-on: removing a half-made realm", "realm", realm, "err", derr)
		}
		var ae *apiError
		if errors.As(cause, &ae) {
			return nil, cause
		}
		return nil, adminErr(http.StatusBadGateway, "Setting up the realm failed: "+cause.Error())
	}
	secret, err := kc.CreateClient(ctx, realm, spec)
	if err != nil {
		return undo(err)
	}
	first, last, _ := strings.Cut(strings.TrimSpace(req.AdminName), " ")
	kcUser, err := kc.CreateUser(ctx, realm, keycloak.User{Email: adminEmail, FirstName: first, LastName: last}, password)
	if err != nil {
		return undo(err)
	}
	if err := kc.GrantRealmAdmin(ctx, realm, kcUser); err != nil {
		return undo(err)
	}
	required := req.RequireSingleSignOn == nil || *req.RequireSingleSignOn
	err = a.s.st.TxContext(ctx, func(tx *sql.Tx) error {
		now := store.Now()
		if _, err := tx.Exec(`INSERT INTO org_realms(org_id,realm,created) VALUES(?,?,?)`, id, realm, now); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO sso_providers(org_id,domain,issuer,client_id,client_secret,enabled,required,created) VALUES(?,?,?,?,?,1,?,?)`,
			id, domain, kc.Issuer(realm), realmClientID, secret, boolInt(required), now)
		return err
	})
	if err != nil {
		return undo(err)
	}
	a.record(r, id, "operator.org_realm_created", "organization="+id+",realm="+realm+",domain="+domain+",admin="+adminEmail)
	return J{"Realm": realm, "Issuer": kc.Issuer(realm), "ConsoleURL": kc.ConsoleURL(realm), "AdminEmail": adminEmail,
		"TemporaryPassword": password, "TwoFactor": twoFactor, "RequireSingleSignOn": required, "EmailDomain": domain}, nil
}

// orgRealmName is the realm made for an organization.
func (a *adminAPI) orgRealmName(r *http.Request) (string, string, error) {
	id := r.PathValue("id")
	var realm string
	err := a.s.st.DB.QueryRowContext(r.Context(), `SELECT realm FROM org_realms WHERE org_id=?`, id).Scan(&realm)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", adminErr(http.StatusNotFound, "This organization has no realm in our single sign-on")
	}
	return id, realm, err
}

// syncOrgRealm serves POST /api/organizations/{id}/realm/sync: the client's
// addresses are set again (after a custom domain is verified, say), and the
// members are brought in step with the realm's users now.
func (a *adminAPI) syncOrgRealm(r *http.Request) (any, error) {
	kc, err := a.keycloak()
	if err != nil {
		return nil, err
	}
	id, realm, err := a.orgRealmName(r)
	if err != nil {
		return nil, err
	}
	spec, err := a.s.realmClientSpec(r.Context(), id)
	if err != nil {
		return nil, err
	}
	if err := kc.UpdateClient(r.Context(), realm, spec); err != nil {
		return nil, adminErr(http.StatusBadGateway, "Updating the realm's client failed: "+err.Error())
	}
	// Realms made before names were optional get the same profile.
	if err := kc.OptionalNames(r.Context(), realm); err != nil {
		return nil, adminErr(http.StatusBadGateway, "Updating the realm's user profile failed: "+err.Error())
	}
	res, err := a.s.syncRealm(r.Context(), id, realm)
	if err != nil {
		return nil, adminErr(http.StatusBadGateway, "Syncing with the realm failed: "+err.Error())
	}
	a.record(r, id, "operator.org_realm_synced", "organization="+id+",realm="+realm)
	return J{"Deactivated": res.deactivated, "Reactivated": res.reactivated, "RedirectURIs": spec.RedirectURIs}, nil
}

// setOrgRealm serves PUT /api/organizations/{id}/realm: two-factor for the
// realm's new users, on or off.
func (a *adminAPI) setOrgRealm(r *http.Request) (any, error) {
	kc, err := a.keycloak()
	if err != nil {
		return nil, err
	}
	id, realm, err := a.orgRealmName(r)
	if err != nil {
		return nil, err
	}
	var req struct{ TwoFactor *bool }
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4096)).Decode(&req); err != nil || req.TwoFactor == nil {
		return nil, adminErr(http.StatusBadRequest, "Invalid request")
	}
	if err := kc.SetTwoFactor(r.Context(), realm, *req.TwoFactor); err != nil {
		return nil, adminErr(http.StatusBadGateway, "The single sign-on service refused the change: "+err.Error())
	}
	a.record(r, id, "operator.org_realm_two_factor", "organization="+id+",realm="+realm+",on="+strconv.FormatBool(*req.TwoFactor))
	return a.orgRealm(r)
}

// resetRealmAdmin serves POST /api/organizations/{id}/realm/admin: a new
// temporary password for a realm administrator who lost theirs, or a new
// administrator account in the realm.
func (a *adminAPI) resetRealmAdmin(r *http.Request) (any, error) {
	kc, err := a.keycloak()
	if err != nil {
		return nil, err
	}
	id, realm, err := a.orgRealmName(r)
	if err != nil {
		return nil, err
	}
	var req struct{ Email, Name string }
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4096)).Decode(&req); err != nil {
		return nil, adminErr(http.StatusBadRequest, "Invalid request")
	}
	email := normEmail(req.Email)
	var domain string
	if err := a.s.st.DB.QueryRowContext(r.Context(), `SELECT domain FROM sso_providers WHERE org_id=?`, id).Scan(&domain); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if _, d, ok := cutLastAt(email); !ok || (domain != "" && d != domain) {
		return nil, adminErr(http.StatusBadRequest, "Enter an email address on "+orDefault(domain, "the organization's domain"))
	}
	password, err := temporaryPassword()
	if err != nil {
		return nil, err
	}
	ctx := r.Context()
	created := false
	u, err := kc.FindUser(ctx, realm, email)
	switch {
	case errors.Is(err, keycloak.ErrNotFound):
		first, last, _ := strings.Cut(strings.TrimSpace(req.Name), " ")
		if u.ID, err = kc.CreateUser(ctx, realm, keycloak.User{Email: email, FirstName: first, LastName: last}, password); err != nil {
			return nil, adminErr(http.StatusBadGateway, err.Error())
		}
		created = true
	case err != nil:
		return nil, adminErr(http.StatusBadGateway, err.Error())
	default:
		if err := kc.ResetPassword(ctx, realm, u.ID, password); err != nil {
			return nil, adminErr(http.StatusBadGateway, err.Error())
		}
	}
	if err := kc.GrantRealmAdmin(ctx, realm, u.ID); err != nil {
		return nil, adminErr(http.StatusBadGateway, err.Error())
	}
	a.record(r, id, "operator.org_realm_admin", "organization="+id+",realm="+realm+",admin="+email+",created="+strconv.FormatBool(created))
	return J{"AdminEmail": email, "TemporaryPassword": password, "Created": created, "ConsoleURL": kc.ConsoleURL(realm)}, nil
}

// deleteOrgRealm serves DELETE /api/organizations/{id}/realm?confirm=<realm>:
// the organization's single sign-on and the realm with all its users. The
// members' accounts and files stay; they cannot sign in until single
// sign-on is set up again.
func (a *adminAPI) deleteOrgRealm(r *http.Request) (any, error) {
	kc, err := a.keycloak()
	if err != nil {
		return nil, err
	}
	id, realm, err := a.orgRealmName(r)
	if err != nil {
		return nil, err
	}
	if r.URL.Query().Get("confirm") != realm {
		return nil, adminErr(http.StatusBadRequest, "Type the realm's name, "+realm+", to confirm")
	}
	if err := kc.DeleteRealm(r.Context(), realm); err != nil {
		return nil, adminErr(http.StatusBadGateway, "The single sign-on service did not delete the realm: "+err.Error())
	}
	err = a.s.st.TxContext(r.Context(), func(tx *sql.Tx) error {
		for _, q := range []string{`DELETE FROM sso_logins WHERE org_id=?`, `DELETE FROM sso_providers WHERE org_id=?`,
			`DELETE FROM sso_subjects WHERE org_id=?`, `DELETE FROM org_realms WHERE org_id=?`} {
			if _, err := tx.Exec(q, id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	a.record(r, id, "operator.org_realm_deleted", "organization="+id+",realm="+realm)
	return J{}, nil
}

type realmSyncResult struct{ deactivated, reactivated int }

// syncRealm brings an organization's single sign-on members in step with its
// realm: someone disabled or deleted there is suspended here, with their
// sessions ended; someone enabled again gets back in. The owner is never
// suspended this way, and an empty answer from the realm changes nothing
// (a broken realm must not lock a whole company out).
func (s *Server) syncRealm(ctx context.Context, orgID, realm string) (realmSyncResult, error) {
	var res realmSyncResult
	kc := s.cfg.Keycloak
	if kc == nil {
		return res, errors.New("no single sign-on service")
	}
	users, err := kc.Users(ctx, realm)
	if err != nil {
		s.st.DB.ExecContext(ctx, `UPDATE org_realms SET sync_error=? WHERE org_id=?`, err.Error(), orgID)
		return res, err
	}
	enabled := map[string]bool{}
	for _, u := range users {
		if u.Email != "" {
			enabled[strings.ToLower(u.Email)] = u.Enabled
		}
	}
	type member struct {
		userID, email    string
		suspended, byIdP bool
	}
	var members []member
	rows, err := s.st.DB.QueryContext(ctx, `SELECT u.id, a.email, u.suspended<>0, u.scim_suspended FROM org_members m
		JOIN users u ON u.id=m.user_id JOIN addresses a ON a.user_id=u.id AND a.ord=1
		WHERE m.org_id=? AND m.owner=0 AND u.sso=1`, orgID)
	if err != nil {
		return res, err
	}
	for rows.Next() {
		var m member
		if err := rows.Scan(&m.userID, &m.email, &m.suspended, &m.byIdP); err != nil {
			rows.Close()
			return res, err
		}
		members = append(members, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return res, err
	}
	if len(users) == 0 && len(members) > 0 {
		err := errors.New("the realm answered with no users; nothing was changed")
		s.st.DB.ExecContext(ctx, `UPDATE org_realms SET sync_error=? WHERE org_id=?`, err.Error(), orgID)
		return res, err
	}
	now := store.Now()
	for _, m := range members {
		on := enabled[strings.ToLower(m.email)]
		switch {
		case !on && !m.suspended:
			err := s.st.TxContext(ctx, func(tx *sql.Tx) error {
				if err := suspendUserTx(tx, m.userID); err != nil {
					return err
				}
				if _, err := tx.Exec(`UPDATE users SET scim_suspended=1 WHERE id=?`, m.userID); err != nil {
					return err
				}
				_, err := tx.Exec(`INSERT INTO audit_events(tenant_id,time,actor_user,actor_session,action,target,client_ip,request_id) VALUES(?,?,'sso','',?,?,'','')`,
					orgID, now, "sso.member_deactivated", "user="+m.email)
				return err
			})
			if err != nil {
				return res, err
			}
			res.deactivated++
		case on && m.suspended && m.byIdP:
			err := s.st.TxContext(ctx, func(tx *sql.Tx) error {
				if _, err := tx.Exec(`UPDATE users SET suspended=0, scim_suspended=0 WHERE id=?`, m.userID); err != nil {
					return err
				}
				_, err := tx.Exec(`INSERT INTO audit_events(tenant_id,time,actor_user,actor_session,action,target,client_ip,request_id) VALUES(?,?,'sso','',?,?,'','')`,
					orgID, now, "sso.member_reactivated", "user="+m.email)
				return err
			})
			if err != nil {
				return res, err
			}
			res.reactivated++
		}
	}
	_, err = s.st.DB.ExecContext(ctx, `UPDATE org_realms SET synced=?, sync_error='' WHERE org_id=?`, now, orgID)
	return res, err
}

// SyncRealms syncs every organization that has a realm in our single
// sign-on.
func (s *Server) SyncRealms(ctx context.Context) {
	if s.cfg.Keycloak == nil {
		return
	}
	rows, err := s.st.DB.QueryContext(ctx, `SELECT org_id, realm FROM org_realms ORDER BY org_id`)
	if err != nil {
		s.log.Error("our single sign-on: listing realms", "err", err)
		return
	}
	type pair struct{ org, realm string }
	var all []pair
	for rows.Next() {
		var p pair
		if rows.Scan(&p.org, &p.realm) == nil {
			all = append(all, p)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		s.log.Error("our single sign-on: listing realms", "err", err)
		return
	}
	for _, p := range all {
		res, err := s.syncRealm(ctx, p.org, p.realm)
		if err != nil {
			s.log.Error("our single sign-on: sync", "org", p.org, "realm", p.realm, "err", err)
			continue
		}
		if res.deactivated+res.reactivated > 0 {
			s.log.Info("our single sign-on: sync", "org", p.org, "realm", p.realm, "deactivated", res.deactivated, "reactivated", res.reactivated)
		}
	}
}

// RunRealmSync syncs every realm at an interval until ctx ends. It does
// nothing when the server has no single sign-on service.
func (s *Server) RunRealmSync(ctx context.Context, every time.Duration) {
	if s.cfg.Keycloak == nil {
		return
	}
	if every <= 0 {
		every = realmSyncInterval
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		s.SyncRealms(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (a *adminAPI) realmRoutes(mux *http.ServeMux) {
	a.handle(mux, "GET /api/organizations/{id}/realm", a.orgRealm)
	a.handle(mux, "POST /api/organizations/{id}/realm", a.createOrgRealm)
	a.handle(mux, "PUT /api/organizations/{id}/realm", a.setOrgRealm)
	a.handle(mux, "DELETE /api/organizations/{id}/realm", a.deleteOrgRealm)
	a.handle(mux, "POST /api/organizations/{id}/realm/sync", a.syncOrgRealm)
	a.handle(mux, "POST /api/organizations/{id}/realm/admin", a.resetRealmAdmin)
}
