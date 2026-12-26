package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// The operator's admin panel (docs/admin.md).
//
// It is for whoever runs the server, not for the organizations on it (those
// manage their users in the Account app). It lists accounts and
// organizations with their storage, suspends, deletes and resizes accounts,
// and sets who may sign up. It only ever sees what the server already
// stores in the clear: login names, addresses, sizes and dates. Files,
// names of files and keys stay encrypted, and nothing here can decrypt them.
//
// It is off unless the operator gives it an address (-admin-addr), and it is
// served on that address only, never on the public API listener. Each
// person signs in with their own operator account: name, password and a
// code from an authenticator app (operator_accounts.go, operator_signin.go). The
// browser then holds a session cookie; scripts send a personal API token.
// Everything an operator does is written to the append-only operator log
// (operator_audit.go). The old shared token (VAULTDRIVE_ADMIN_TOKEN) only
// sets up the first operator account, and stops working once one is active.

//go:embed admin
var adminFiles embed.FS

// sharedOrg selects, on organizations aliased o, the organizations the panel
// lists: every account that has used the apps has one of its own (orgOf), so
// only those with a name or more than one user are shown as organizations.
const sharedOrg = `(o.name<>'' OR (SELECT COUNT(*) FROM org_members x WHERE x.org_id=o.id) > 1)`

const (
	adminCookie     = "vd_admin"
	adminSessionTTL = 12 * time.Hour
	// adminHeader must be on every request that changes something. A page
	// on another site cannot add it without a CORS preflight, which this
	// handler never answers, so it stops cross-site request forgery even if
	// a browser ignores SameSite.
	adminHeader = "X-Vaultdrive-Admin"
	// Failed sign-ins allowed per address, and in total, per loginFailWindow.
	adminFailsPerIP = 10
	adminFailsTotal = 100
	// minAdminToken is the shortest token accepted, in bytes.
	minAdminToken   = 24
	adminPageSize   = 50
	maxAdminQuota   = int64(1) << 50 // 1 PiB
	maxAdminMembers = 1_000_000
)

var errSuspended = errf(http.StatusUnprocessableEntity, codeAccountSuspended, "This account has been suspended by the server administrator")

// errMemberDisabled answers a member whom their organization's
// administrator disabled, until an administrator enables them again.
var errMemberDisabled = errf(http.StatusUnprocessableEntity, codeAccountSuspended, "Your organization's administrator has disabled your account")

// codeAccountSuspended is the code of Proton's "account disabled" answer.
const codeAccountSuspended = 10003

// adminError is an admin API failure: an HTTP status and a message.
type adminError struct {
	status int
	msg    string
}

func (e *adminError) Error() string { return e.msg }

func adminErr(status int, msg string) error { return &adminError{status, msg} }

// AdminHandler serves the admin panel and its API. token is the old shared
// admin token, or empty: when set it must be at least 24 characters long,
// and it can only set up the first operator account.
func (s *Server) AdminHandler(token string) (http.Handler, error) {
	if token != "" && len(token) < minAdminToken {
		return nil, errors.New("the admin token (VAULTDRIVE_ADMIN_TOKEN) must be at least 24 characters long")
	}
	a := &adminAPI{s: s, legacy: token != ""}
	a.tokenHash = sha256.Sum256([]byte(token))
	if a.legacy {
		if n, err := activeOperators(s.st.DB); err != nil {
			return nil, err
		} else if n > 0 {
			s.log.Warn("admin: VAULTDRIVE_ADMIN_TOKEN is set but no longer signs in, because operator accounts exist; remove it")
		}
	}
	if s.cfg.AdminPasswordOnly {
		s.log.Warn("admin: VAULTDRIVE_ADMIN_PASSWORD_ONLY is on: operators sign in to the admin panel with a password alone, without an authenticator code. Use this only on a development server")
	}
	static, err := fs.Sub(adminFiles, "admin")
	if err != nil {
		return nil, err
	}
	mux := &adminMux{ServeMux: http.NewServeMux()}
	files := http.FileServer(http.FS(static))
	mux.Handle("GET /{$}", files)
	mux.Handle("GET /app.js", files)
	mux.Handle("GET /app.css", files)
	mux.Handle("GET /ledger-themes.css", files)
	// The Ledger fonts, one route each, so that the folder itself is never listed.
	fonts, err := fs.Glob(static, "fonts/*.woff2")
	if err != nil {
		return nil, err
	}
	for _, f := range fonts {
		mux.Handle("GET /"+f, files)
	}
	a.operatorRoutes(mux)
	a.handle(mux, "GET /api/overview", a.overview)
	a.handle(mux, "GET /api/users", a.users)
	a.handle(mux, "POST /api/users/{id}/suspend", a.suspend)
	a.handle(mux, "POST /api/users/{id}/unsuspend", a.unsuspend)
	a.handle(mux, "PUT /api/users/{id}/quota", a.quota)
	a.handle(mux, "DELETE /api/users/{id}", a.deleteUser)
	a.handle(mux, "POST /api/users/{id}/2fa/reset", a.resetUserTwoFactor)
	a.handle(mux, "GET /api/organizations", a.organizations)
	a.handle(mux, "POST /api/organizations", a.createOrg)
	a.handle(mux, "PUT /api/organizations/{id}/limits", a.orgLimits)
	a.handle(mux, "POST /api/organizations/{id}/suspend", a.orgSuspend(true))
	a.handle(mux, "POST /api/organizations/{id}/unsuspend", a.orgSuspend(false))
	a.handle(mux, "DELETE /api/organizations/{id}", a.deleteOrg)
	a.handle(mux, "POST /api/organizations/{id}/deletion", a.scheduleOrgDelete)
	a.handle(mux, "DELETE /api/organizations/{id}/deletion", a.cancelOrgDelete)
	a.handleStream(mux, "GET /api/organizations/{id}/export", a.exportOrg)
	a.handle(mux, "POST /api/organizations/{id}/invite", a.sendOrgInvite)
	a.handle(mux, "GET /api/organizations/{id}/sso", a.orgSSO)
	a.handle(mux, "PUT /api/organizations/{id}/sso", a.setOrgSSO)
	a.handle(mux, "DELETE /api/organizations/{id}/sso", a.deleteOrgSSO)
	a.handle(mux, "GET /api/organizations/{id}/networks", a.orgNetworks)
	a.handle(mux, "DELETE /api/organizations/{id}/networks", a.disableOrgNetworks)
	a.domainRoutes(mux)
	a.realmRoutes(mux)
	a.handle(mux, "GET /api/audit", a.auditLog)
	a.mailRoutes(mux)
	a.handle(mux, "GET /api/signup", a.signup)
	a.handle(mux, "PUT /api/signup", a.setSignup)
	a.handle(mux, "POST /api/signup/invites", a.addInvite)
	a.handle(mux, "DELETE /api/signup/invites/{pattern}", a.removeInvite)
	s.adminPatterns = mux.patterns
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self' data:; font-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=(), serial=(), hid=(), display-capture=()")
		h.Set("Cache-Control", "no-store")
		if s.OnSuccess == nil {
			mux.ServeHTTP(w, r)
			return
		}
		_, pattern := mux.Handler(r)
		sw := &statusWriter{ResponseWriter: w}
		mux.ServeHTTP(sw, r)
		if pattern != "" && sw.status < 300 { // 0: nothing written, a 200
			s.OnSuccess(AdminRoutePrefix + pattern)
		}
	}), nil
}

// AdminRoutePrefix marks an operator console route in Routes, AdminRoutes and
// the patterns given to OnSuccess, apart from the client API on the main port.
const AdminRoutePrefix = "ADMIN "

// adminMux is the operator console's router. It remembers every pattern so
// that the coverage report can list the console's routes.
type adminMux struct {
	*http.ServeMux
	patterns []string
}

func (m *adminMux) Handle(pattern string, h http.Handler) {
	m.patterns = append(m.patterns, pattern)
	m.ServeMux.Handle(pattern, h)
}

func (m *adminMux) HandleFunc(pattern string, h func(http.ResponseWriter, *http.Request)) {
	m.patterns = append(m.patterns, pattern)
	m.ServeMux.HandleFunc(pattern, h)
}

// AdminRoutes lists the operator console's API routes, each prefixed with
// AdminRoutePrefix. The static files of the console are left out.
func (s *Server) AdminRoutes() ([]string, error) {
	if _, err := s.AdminHandler(""); err != nil {
		return nil, err
	}
	var out []string
	for _, p := range s.adminPatterns {
		if strings.Contains(p, " /api/") {
			out = append(out, AdminRoutePrefix+p)
		}
	}
	return out, nil
}

type adminAPI struct {
	s *Server
	// legacy is set when the old shared token is configured; tokenHash is
	// its hash.
	legacy    bool
	tokenHash [sha256.Size]byte
}

type adminHandler func(r *http.Request) (any, error)

// handle registers an API route that needs a signed-in operator.
func (a *adminAPI) handle(mux *adminMux, pattern string, h adminHandler) {
	mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		op, msg := a.authorize(r)
		if op == nil {
			writeJSON(w, http.StatusUnauthorized, J{"Error": msg})
			return
		}
		r = r.WithContext(withOperator(r.Context(), op))
		if r.Method != http.MethodGet && r.Header.Get(adminHeader) != "1" {
			writeJSON(w, http.StatusForbidden, J{"Error": "Missing " + adminHeader + " header"})
			return
		}
		// The operator console acts on every organization.
		res, err := h(r.WithContext(store.System(r.Context(), "operator console")))
		if err != nil {
			var ae *adminError
			if !errors.As(err, &ae) {
				a.s.log.Error("admin: internal error", "method", r.Method, "path", redactPath(r.URL.Path), "err", err)
				ae = &adminError{http.StatusInternalServerError, "Internal error"}
			}
			writeJSON(w, ae.status, J{"Error": ae.msg})
			return
		}
		if res == nil {
			res = J{}
		}
		writeJSON(w, http.StatusOK, res)
	})
}

func isHTTPS(r *http.Request) bool {
	return r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
}

// record writes an operator action to the operator log, with the operator
// who took it, and to the audit log, under the tenant of the account it
// touched ("operator" for server-wide actions).
func (a *adminAPI) record(r *http.Request, tenant, action, target string) {
	a.logOperator(r, nil, tenant, action, target)
	if tenant == "" {
		tenant = "operator"
	}
	ctx := context.WithoutCancel(r.Context())
	a.s.appendAudit(ctx, auditRecord{tenant: tenant, user: "operator", action: action, target: target, ip: a.clientIP(r)})
}

func (a *adminAPI) overview(r *http.Request) (any, error) {
	ctx := r.Context()
	var users, suspended, orgs, sessions, used, allocated, invites int64
	err := a.s.st.SystemQ("operator console").QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM users),
		(SELECT COUNT(*) FROM users WHERE suspended<>0),
		(SELECT COUNT(*) FROM organizations o WHERE `+sharedOrg+`),
		(SELECT COUNT(*) FROM sessions),
		COALESCE((SELECT SUM(bytes) FROM volume_usage),0),
		COALESCE((SELECT SUM(max_space) FROM users),0),
		(SELECT COUNT(*) FROM signup_invites)`).
		Scan(&users, &suspended, &orgs, &sessions, &used, &allocated, &invites)
	if err != nil {
		return nil, err
	}
	mode, err := a.s.signupMode(ctx)
	if err != nil {
		return nil, err
	}
	mailCounts, err := a.s.mailCounts(ctx)
	if err != nil {
		return nil, err
	}
	return J{"Mail": mailCounts, "MailConfigured": a.s.cfg.Mailer != nil,
		"Users": users, "Suspended": suspended, "Organizations": orgs, "Sessions": sessions,
		"UsedSpace": used, "AllocatedSpace": allocated, "SignupMode": mode, "Invites": invites,
		"SingleSignOnService": a.s.cfg.Keycloak != nil, "CustomerDomain": a.s.customerParent(),
		"KeyTransparency": a.s.ktCTStatus()}, nil
}

// page reads the offset and the search text of a list request.
func page(r *http.Request) (offset int, q string) {
	offset, _ = strconv.Atoi(r.URL.Query().Get("offset"))
	if offset < 0 {
		offset = 0
	}
	return offset, strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
}

func likePattern(q string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q) + "%"
}

func (a *adminAPI) users(r *http.Request) (any, error) {
	offset, q := page(r)
	where, args := "", []any{}
	if q != "" {
		// A name or address containing q, or an exact user or organization ID.
		where = `WHERE LOWER(u.name) LIKE ? ESCAPE '\' OR u.id=? OR u.tenant_id=? OR u.id IN (SELECT user_id FROM addresses WHERE LOWER(email) LIKE ? ESCAPE '\')`
		args = append(args, likePattern(q), r.URL.Query().Get("q"), r.URL.Query().Get("q"), likePattern(q))
	}
	var total int64
	if err := a.s.st.SystemQ("operator console").QueryRowContext(r.Context(), `SELECT COUNT(*) FROM users u `+where, args...).Scan(&total); err != nil {
		return nil, err
	}
	rows, err := a.s.st.SystemQ("operator console").QueryContext(r.Context(), `SELECT u.id, u.name, u.max_space, u.created, u.suspended,
		COALESCE((SELECT email FROM addresses a WHERE a.user_id=u.id ORDER BY a.ord LIMIT 1),''),
		COALESCE((SELECT SUM(vu.bytes) FROM volume_usage vu JOIN volumes v ON v.id=vu.volume_id WHERE v.user_id=u.id AND v.org_id=''),0),
		COALESCE((SELECT o.id FROM org_members m JOIN organizations o ON o.id=m.org_id WHERE m.user_id=u.id AND `+sharedOrg+`),''),
		COALESCE((SELECT o.name FROM org_members m JOIN organizations o ON o.id=m.org_id WHERE m.user_id=u.id),''),
		COALESCE((SELECT m.role FROM org_members m JOIN organizations o ON o.id=m.org_id WHERE m.user_id=u.id AND `+sharedOrg+`),0),
		(SELECT COUNT(*) FROM sessions s WHERE s.user_id=u.id),
		COALESCE((SELECT MAX(s.created) FROM sessions s WHERE s.user_id=u.id),0),
		(SELECT COUNT(*) FROM totp t WHERE t.user_id=u.id AND t.secret IS NOT NULL), (SELECT COUNT(*) FROM fido2_keys k WHERE k.user_id=u.id), u.sso
		FROM users u `+where+` ORDER BY u.created DESC, u.id LIMIT ? OFFSET ?`, append(args, adminPageSize, offset)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []J{}
	for rows.Next() {
		var id, name, email, orgID, orgName string
		var maxSpace, created, suspended, used, role, sessions, lastLogin, totp, keys int64
		var sso bool
		if err := rows.Scan(&id, &name, &maxSpace, &created, &suspended, &email, &used, &orgID, &orgName, &role, &sessions, &lastLogin, &totp, &keys, &sso); err != nil {
			return nil, err
		}
		list = append(list, J{"ID": id, "Name": name, "Email": email, "MaxSpace": maxSpace, "UsedSpace": used,
			"CreateTime": created, "Suspended": suspended, "OrganizationID": orgID, "Organization": orgName,
			"OrgAdmin": role == 2, "Sessions": sessions, "LastSignIn": lastLogin,
			"Authenticator": totp > 0, "SecurityKeys": keys, "SSO": sso})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return J{"Users": list, "Total": total, "Offset": offset, "PageSize": adminPageSize}, nil
}

// target loads the account a user route names.
func (a *adminAPI) target(r *http.Request) (id, name, tenant string, err error) {
	id = r.PathValue("id")
	err = a.s.st.SystemQ("operator console").QueryRowContext(r.Context(), `SELECT name, tenant_id FROM users WHERE id=?`, id).Scan(&name, &tenant)
	if errors.Is(err, sql.ErrNoRows) {
		err = adminErr(http.StatusNotFound, "No such user")
	}
	return
}

func (a *adminAPI) suspend(r *http.Request) (any, error) {
	id, _, tenant, err := a.target(r)
	if err != nil {
		return nil, err
	}
	// Signed out everywhere; their block URLs stop working with the sessions.
	err = a.s.st.TxContext(r.Context(), func(tx *sql.Tx) error { return suspendUserTx(tx, id) })
	if err != nil {
		return nil, err
	}
	a.record(r, tenant, "operator.user_suspend", "user="+id)
	return J{}, nil
}

func (a *adminAPI) unsuspend(r *http.Request) (any, error) {
	id, _, tenant, err := a.target(r)
	if err != nil {
		return nil, err
	}
	if _, err := a.s.st.SystemQ("operator console").ExecContext(r.Context(), `UPDATE users SET suspended=0, scim_suspended=0 WHERE id=?`, id); err != nil {
		return nil, err
	}
	a.record(r, tenant, "operator.user_unsuspend", "user="+id)
	return J{}, nil
}

func (a *adminAPI) quota(r *http.Request) (any, error) {
	id, _, tenant, err := a.target(r)
	if err != nil {
		return nil, err
	}
	var req struct{ MaxSpace int64 }
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4096)).Decode(&req); err != nil || req.MaxSpace < 0 || req.MaxSpace > maxAdminQuota {
		return nil, adminErr(http.StatusBadRequest, "MaxSpace must be a number of bytes between 0 and 1 PiB")
	}
	err = a.s.st.TxContext(r.Context(), func(tx *sql.Tx) error {
		// In an organization the quota comes out of the organization's
		// pool, as when its own admin sets it (checkOrgCapacity). An
		// account on its own has no pool to share.
		var orgID, memberID string
		err := tx.QueryRow(`SELECT o.id, m.id FROM org_members m JOIN organizations o ON o.id=m.org_id
			WHERE m.user_id=? AND `+sharedOrg, id).Scan(&orgID, &memberID)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return err
		default:
			// Storage from a tier is changed where the tier comes from
			// (org_storage_tiers.go); otherwise the next tier change undoes it.
			if err := store.Lock(tx, "org:"+orgID); err != nil {
				return err
			}
			if err := memberOnTier(tx, memberID); err != nil {
				return adminErr(http.StatusConflict, "This user's storage comes from a storage tier of their organization: change the tier, or take them off it in the organization's sign-in service")
			}
			if err := a.s.checkOrgCapacity(tx, orgID, req.MaxSpace, memberID); err != nil {
				var ae *apiError
				if errors.As(err, &ae) {
					return adminErr(http.StatusConflict, "The user's organization has too little storage left for this quota. Raise the organization's storage first")
				}
				return err
			}
		}
		if _, err := tx.Exec(`UPDATE users SET max_space=? WHERE id=?`, req.MaxSpace, id); err != nil {
			return err
		}
		// The apps reload the user, and with it the quota, on this event.
		return addUserEvent(tx, id, userEventUser)
	})
	if err != nil {
		return nil, err
	}
	a.record(r, tenant, "operator.user_quota", "user="+id+",max_space="+strconv.FormatInt(req.MaxSpace, 10))
	return J{}, nil
}

func (a *adminAPI) deleteUser(r *http.Request) (any, error) {
	id, name, tenant, err := a.target(r)
	if err != nil {
		return nil, err
	}
	// The name must be confirmed, so a stale page cannot delete the wrong account.
	if r.URL.Query().Get("confirm") != name {
		return nil, adminErr(http.StatusBadRequest, "Confirm the deletion with the account's login name")
	}
	if err := a.s.st.TxContext(r.Context(), func(tx *sql.Tx) error { return deleteAccountTx(tx, id) }); err != nil {
		if errors.Is(err, errInOrganization) {
			return nil, adminErr(http.StatusConflict, "This user shares an organization with other users. An organization admin must remove them first, or suspend them instead")
		}
		return nil, err
	}
	a.record(r, tenant, "operator.user_delete", "user="+id)
	return J{}, nil
}

// auditLog lists the audit log, newest first: what was done, when, by whom
// and in which organization (audit.go). It holds IDs and addresses only,
// never names of files. q matches an organization ID, a user ID, a login
// name, or the start of an action such as "operator." or "share".
func (a *adminAPI) auditLog(r *http.Request) (any, error) {
	offset, q := page(r)
	where, args := "", []any{}
	if q != "" {
		raw := strings.TrimSpace(r.URL.Query().Get("q"))
		where = `WHERE e.tenant_id=? OR e.actor_user=? OR LOWER(e.action) LIKE ? ESCAPE '\' OR LOWER(COALESCE(u.name,'')) LIKE ? ESCAPE '\'`
		args = append(args, raw, raw, strings.TrimPrefix(likePattern(q), "%"), likePattern(q))
	}
	const from = ` FROM audit_events e LEFT JOIN users u ON u.id=e.actor_user LEFT JOIN organizations o ON o.id=e.tenant_id `
	var total int64
	if err := a.s.st.SystemQ("operator console").QueryRowContext(r.Context(), `SELECT COUNT(*)`+from+where, args...).Scan(&total); err != nil {
		return nil, err
	}
	rows, err := a.s.st.SystemQ("operator console").QueryContext(r.Context(), `SELECT e.id, e.time, e.tenant_id, COALESCE(o.name,''), e.actor_user, COALESCE(u.name,''),
		e.action, e.target, e.client_ip, e.request_id`+from+where+` ORDER BY e.id DESC LIMIT ? OFFSET ?`, append(args, adminPageSize, offset)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []J{}
	for rows.Next() {
		var id, at int64
		var tenant, org, actor, actorName, action, target, ip, reqID string
		if err := rows.Scan(&id, &at, &tenant, &org, &actor, &actorName, &action, &target, &ip, &reqID); err != nil {
			return nil, err
		}
		list = append(list, J{"ID": id, "Time": at, "TenantID": tenant, "Organization": org, "ActorID": actor, "Actor": actorName,
			"Action": action, "Target": target, "ClientIP": ip, "RequestID": reqID})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return J{"Events": list, "Total": total, "Offset": offset, "PageSize": adminPageSize}, nil
}

// orgSuspended reports whether the operator has suspended an organization.
func orgSuspended(q querier, orgID string) (bool, error) {
	var on bool
	err := q.QueryRow(`SELECT suspended FROM organizations WHERE id=?`, orgID).Scan(&on)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return on, err
}

var errOrgSuspended = errf(http.StatusForbidden, codeAccountSuspended, "This organization has been suspended by the server administrator")

// suspendUserTx suspends an account and ends its sessions.
func suspendUserTx(tx *sql.Tx, id string) error {
	if _, err := tx.Exec(`UPDATE users SET suspended=? WHERE id=? AND suspended=0`, store.Now(), id); err != nil {
		return err
	}
	return endUserSessionsTx(tx, id)
}

// endUserSessionsTx ends every session of an account, with the rows kept
// beside each one, and drops the forks it approved that no app has pulled
// yet.
func endUserSessionsTx(tx querier, id string) error {
	// The sessions they opened as members of their organization go first,
	// while their own still lead to them (org_sessions.go).
	if err := endSessionsOpenedAsMembers(tx, id); err != nil {
		return err
	}
	for _, q := range []string{
		`DELETE FROM session_limits WHERE uid IN (SELECT uid FROM sessions WHERE user_id=?)`,
		`DELETE FROM session_scope_2fa WHERE uid IN (SELECT uid FROM sessions WHERE user_id=?)`,
		`DELETE FROM session_info WHERE uid IN (SELECT uid FROM sessions WHERE user_id=?)`,
		`DELETE FROM sessions WHERE user_id=?`,
		`DELETE FROM session_forks WHERE user_id=?`,
	} {
		if _, err := tx.Exec(q, id); err != nil {
			return err
		}
	}
	return nil
}

// signInRefusal says why an account may not hold a session, or nil when
// it may: suspended by the server's operator, or a member whom their
// organization's administrator disabled. Every way of getting a session
// (password, single sign-on, recovery phrase, invitation link, fork, an
// admin's sign-in as a member) and of keeping one (each request, each
// refresh) asks it.
func signInRefusal(q querier, userID string) error {
	var suspended, state int64
	err := q.QueryRow(`SELECT u.suspended, COALESCE(m.state, ?) FROM users u LEFT JOIN org_members m ON m.user_id=u.id WHERE u.id=?`,
		memberStateEnabled, userID).Scan(&suspended, &state)
	if err != nil {
		return err
	}
	return refusalFor(suspended, state)
}

// refusalFor is signInRefusal for values already read.
func refusalFor(suspended, memberState int64) error {
	switch {
	case suspended != 0:
		return errSuspended
	case memberState == memberStateDisabled:
		return errMemberDisabled
	}
	return nil
}

// orgName loads the organization a route names.
func (a *adminAPI) orgName(r *http.Request) (id, name string, err error) {
	id = r.PathValue("id")
	err = a.s.st.SystemQ("operator console").QueryRowContext(r.Context(), `SELECT name FROM organizations WHERE id=?`, id).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		err = adminErr(http.StatusNotFound, "No such organization")
	}
	return
}

// orgSuspend suspends, or unsuspends, every account of an organization.
// Suspended, none of them can sign in, their sessions end and their public
// links stop working; with its admins locked out, nobody can add users
// either. Unsuspending lifts the suspension of every account in it, also of
// one the operator had suspended by itself before, but not of one that the
// organization's identity provider deactivated (idp_scim.go).
func (a *adminAPI) orgSuspend(on bool) adminHandler {
	return func(r *http.Request) (any, error) {
		id, _, err := a.orgName(r)
		if err != nil {
			return nil, err
		}
		err = a.s.st.TxContext(r.Context(), func(tx *sql.Tx) error { return suspendOrgTx(tx, id, on) })
		if err != nil {
			return nil, err
		}
		action := "operator.org_unsuspend"
		if on {
			action = "operator.org_suspend"
		}
		a.record(r, id, action, "organization="+id)
		return J{}, nil
	}
}

// suspendOrgTx sets an organization's suspended flag and suspends every
// account in it, or lifts the suspension (orgSuspend).
func suspendOrgTx(tx *sql.Tx, id string, on bool) error {
	if _, err := tx.Exec(`UPDATE organizations SET suspended=? WHERE id=?`, boolInt(on), id); err != nil {
		return err
	}
	if !on {
		_, err := tx.Exec(`UPDATE users SET suspended=0 WHERE scim_suspended=0 AND id IN (SELECT user_id FROM org_members WHERE org_id=? AND user_id IS NOT NULL)`, id)
		return err
	}
	rows, err := tx.Query(`SELECT user_id FROM org_members WHERE org_id=? AND user_id IS NOT NULL`, id)
	if err != nil {
		return err
	}
	var users []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			rows.Close()
			return err
		}
		users = append(users, u)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, u := range users {
		if err := suspendUserTx(tx, u); err != nil {
			return err
		}
	}
	return nil
}

// deleteOrg deletes an organization with all of its accounts and their
// data. The organization's name (its ID while it has none) must be
// confirmed, so a stale page cannot delete the wrong one.
func (a *adminAPI) deleteOrg(r *http.Request) (any, error) {
	id, name, err := a.orgName(r)
	if err != nil {
		return nil, err
	}
	want := name
	if want == "" {
		want = id
	}
	if !strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("confirm")), want) {
		return nil, adminErr(http.StatusBadRequest, "Confirm the deletion with the organization's name")
	}
	if err := a.s.deleteOrganization(r.Context(), id); err != nil {
		var ae *apiError
		if errors.As(err, &ae) {
			return nil, adminErr(http.StatusConflict, ae.Message)
		}
		return nil, err
	}
	a.record(r, id, "operator.org_delete", "organization="+id)
	return J{}, nil
}

// orgLimits sets an organization's storage pool and member limit. Zero puts
// a limit back to the server's default. Neither may go below what the
// organization already uses: the storage shared out among its members, and
// its members and pending invitations.
func (a *adminAPI) orgLimits(r *http.Request) (any, error) {
	id := r.PathValue("id")
	var req struct{ MaxSpace, MaxMembers int64 }
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4096)).Decode(&req); err != nil ||
		req.MaxSpace < 0 || req.MaxSpace > maxAdminQuota || req.MaxMembers < 0 || req.MaxMembers > maxAdminMembers {
		return nil, adminErr(http.StatusBadRequest, "MaxSpace must be a number of bytes between 0 and 1 PiB, and MaxMembers a number between 0 and 1,000,000")
	}
	err := a.s.st.TxContext(r.Context(), func(tx *sql.Tx) error {
		// The same lock as an admin sharing out storage (checkOrgCapacity).
		if err := store.Lock(tx, "org:"+id); err != nil {
			return err
		}
		var members, assigned int64
		var found int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM organizations WHERE id=?`, id).Scan(&found); err != nil {
			return err
		}
		if found == 0 {
			return adminErr(http.StatusNotFound, "No such organization")
		}
		if err := tx.QueryRow(`SELECT COUNT(*), COALESCE(SUM(COALESCE(u.max_space, m.invite_max_space, 0)),0) FROM org_members m
			LEFT JOIN users u ON u.id=m.user_id WHERE m.org_id=?`, id).Scan(&members, &assigned); err != nil {
			return err
		}
		def := a.s.plan()
		space, seats := req.MaxSpace, req.MaxMembers
		if space == 0 {
			space = def.OrgMaxSpace
		}
		if seats == 0 {
			seats = def.MaxMembers
		}
		if space < assigned {
			return adminErr(http.StatusConflict, "The organization's users already have more storage than that between them")
		}
		if seats < members {
			return adminErr(http.StatusConflict, "The organization already has more users and invitations than that")
		}
		if _, err := tx.Exec(`UPDATE organizations SET max_space=?, max_members=? WHERE id=?`, req.MaxSpace, req.MaxMembers, id); err != nil {
			return err
		}
		// The apps reload the organization, and with it its limits, on this event.
		return a.s.notifyOrg(tx, id)
	})
	if err != nil {
		return nil, err
	}
	a.record(r, id, "operator.org_limits", "organization="+id+",max_space="+strconv.FormatInt(req.MaxSpace, 10)+",max_members="+strconv.FormatInt(req.MaxMembers, 10))
	return J{}, nil
}

func (a *adminAPI) organizations(r *http.Request) (any, error) {
	offset, q := page(r)
	where, args := "WHERE "+sharedOrg, []any{}
	if q != "" {
		where += ` AND (LOWER(o.name) LIKE ? ESCAPE '\' OR o.id=?)`
		args = append(args, likePattern(q), r.URL.Query().Get("q"))
	}
	var total int64
	if err := a.s.st.SystemQ("operator console").QueryRowContext(r.Context(), `SELECT COUNT(*) FROM organizations o `+where, args...).Scan(&total); err != nil {
		return nil, err
	}
	def := a.s.plan()
	rows, err := a.s.st.SystemQ("operator console").QueryContext(r.Context(), `SELECT o.id, o.name, o.created, o.max_space, o.max_members,
		(SELECT COUNT(*) FROM org_members m WHERE m.org_id=o.id AND m.user_id IS NOT NULL),
		(SELECT COUNT(*) FROM org_members m WHERE m.org_id=o.id AND m.user_id IS NULL),
		(SELECT COUNT(*) FROM org_members m JOIN users u ON u.id=m.user_id WHERE m.org_id=o.id AND u.suspended<>0),
		COALESCE((SELECT SUM(vu.bytes) FROM volume_usage vu JOIN volumes v ON v.id=vu.volume_id WHERE v.tenant_id=o.id),0),
		COALESCE((SELECT SUM(u.max_space) FROM users u WHERE u.tenant_id=o.id),0),
		COALESCE((SELECT a.email FROM org_members m JOIN addresses a ON a.user_id=m.user_id WHERE m.org_id=o.id AND m.owner=1 ORDER BY a.ord LIMIT 1),''),
		(SELECT COUNT(*) FROM org_members m JOIN org_join_tokens t ON t.member_id=m.id WHERE m.org_id=o.id AND m.owner=1),
		COALESCE((SELECT MAX(t.sent_at) FROM org_members m JOIN org_join_tokens t ON t.member_id=m.id WHERE m.org_id=o.id AND m.owner=1),0),
		COALESCE((SELECT MAX(t.expires) FROM org_members m JOIN org_join_tokens t ON t.member_id=m.id WHERE m.org_id=o.id AND m.owner=1),0),
		o.suspended, o.delete_at, o.delete_by, o.delete_error
		FROM organizations o `+where+` ORDER BY o.created DESC, o.id LIMIT ? OFFSET ?`, append(args, adminPageSize, offset)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []J{}
	for rows.Next() {
		var id, name, owner string
		var created, maxSpace, maxMembers, members, invited, suspended, used, allocated, ownerPending, inviteSent, inviteExpires int64
		var orgSuspended bool
		var deleteAt int64
		var deleteBy, deleteErr string
		if err := rows.Scan(&id, &name, &created, &maxSpace, &maxMembers, &members, &invited, &suspended, &used, &allocated, &owner, &ownerPending, &inviteSent, &inviteExpires, &orgSuspended,
			&deleteAt, &deleteBy, &deleteErr); err != nil {
			return nil, err
		}
		// CustomLimits tells the panel which limits are the organization's
		// own and which are the server's defaults.
		custom := J{"MaxSpace": maxSpace > 0, "MaxMembers": maxMembers > 0}
		if maxSpace == 0 {
			maxSpace = def.OrgMaxSpace
		}
		if maxMembers == 0 {
			maxMembers = def.MaxMembers
		}
		list = append(list, J{"ID": id, "Name": name, "CreateTime": created, "Members": members, "Invited": invited,
			"SuspendedMembers": suspended,
			// Suspended: the operator suspended the organization (its flag),
			// not every member happening to be suspended one by one.
			"Suspended": orgSuspended,
			"UsedSpace": used, "AllocatedSpace": allocated, "MaxSpace": maxSpace, "MaxMembers": maxMembers,
			"CustomLimits": custom, "Owner": owner,
			// OwnerPending: the first administrator was invited by email and
			// has not chosen a password yet.
			"OwnerPending": ownerPending > 0,
			// InviteSentTime: when that administrator's invitation was last
			// emailed, 0 while the operator has not sent it yet; its link
			// works until InviteExpireTime.
			"InviteSentTime": inviteSent, "InviteExpireTime": inviteExpires,
			// DeleteTime: when a scheduled deletion happens, 0 if none
			// (operator_org_offboard.go).
			"DeleteTime": deleteAt, "DeleteBy": deleteBy, "DeleteError": deleteErr})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return J{"Organizations": list, "Total": total, "Offset": offset, "PageSize": adminPageSize}, nil
}

// ---- Single sign-on (idp_oidc_signin.go) ----

// orgSSO shows an organization's identity provider, without its secret,
// and what the operator needs to finish setting it up.
func (a *adminAPI) orgSSO(r *http.Request) (any, error) {
	out, err := a.s.ssoStatus(r.Context(), r.PathValue("id"))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, adminErr(http.StatusNotFound, "No such organization")
	}
	return out, err
}

// setOrgSSO sets an organization's OpenID Connect provider. The provider
// is asked for its metadata first, so a wrong issuer fails here and not at
// the first sign-in. An empty secret keeps the one already stored.
func (a *adminAPI) setOrgSSO(r *http.Request) (any, error) {
	id := r.PathValue("id")
	var req struct {
		Domain, Issuer, ClientID, ClientSecret string
		// MatchBy: "domain" (the default) or "realm", for a provider that
		// signs in only on the organization's own web address, with no
		// email domain (idp_oidc_signin.go, ssoAddressAllowed).
		MatchBy string
		// RealmDomains: for MatchBy "realm", the email domains whose
		// addresses the provider may vouch for (several organizations may
		// share one, such as gmail.com).
		RealmDomains      string
		Enabled, Required *bool
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 16<<10)).Decode(&req); err != nil {
		return nil, adminErr(http.StatusBadRequest, "Invalid request")
	}
	domain := strings.ToLower(strings.TrimSpace(req.Domain))
	issuer := strings.TrimRight(strings.TrimSpace(req.Issuer), "/")
	clientID := strings.TrimSpace(req.ClientID)
	match := orDefault(strings.TrimSpace(req.MatchBy), ssoMatchDomain)
	switch {
	case match != ssoMatchDomain && match != ssoMatchRealm:
		return nil, adminErr(http.StatusBadRequest, "MatchBy must be domain or realm")
	case match == ssoMatchRealm && domain != "":
		return nil, adminErr(http.StatusBadRequest, "A provider matched by realm has no email domain: leave Domain empty")
	case match == ssoMatchRealm && !validRealmDomains(req.RealmDomains):
		return nil, adminErr(http.StatusBadRequest, "List the email domains whose addresses this provider signs in, such as gmail.com")
	case match == ssoMatchDomain && !validEmailDomain(domain):
		return nil, adminErr(http.StatusBadRequest, "Domain must be an email domain, such as example.com")
	case !validIssuer(issuer):
		return nil, adminErr(http.StatusBadRequest, "Issuer must be the provider's https URL, such as https://keycloak.example.com/realms/acme")
	case clientID == "" || len(clientID) > 255 || len(req.ClientSecret) > 1024:
		return nil, adminErr(http.StatusBadRequest, "The client ID is required")
	}
	var realmDomains []string
	if match == ssoMatchRealm {
		domain = realmMatchDomain(id)
		realmDomains, _ = parseRealmDomains(req.RealmDomains)
	}
	if _, err := a.s.oidc.discover(r.Context(), issuer); err != nil {
		return nil, adminErr(http.StatusBadGateway, "The provider did not answer as an OpenID Connect issuer ("+plainNetErr(err)+"). Check the issuer URL: it is the realm's address, such as https://keycloak.example.com/realms/acme")
	}
	enabled := req.Enabled == nil || *req.Enabled
	endSessions := false // the policy is on: password sessions end (endPasswordSessions)
	sealedSecret, err := a.s.st.SealString(store.SealSSOClientSecret, id, req.ClientSecret)
	if err != nil {
		return nil, err
	}
	err = a.s.st.TxContext(r.Context(), func(tx *sql.Tx) error {
		var found int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM organizations WHERE id=?`, id).Scan(&found); err != nil {
			return err
		}
		if found == 0 {
			return adminErr(http.StatusNotFound, "No such organization")
		}
		var other int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM sso_providers WHERE domain=? AND org_id<>?`, domain, id).Scan(&other); err != nil {
			return err
		}
		if other > 0 {
			return adminErr(http.StatusConflict, "Another organization already signs in addresses on that domain")
		}
		if match == ssoMatchDomain {
			if listed, err := domainListedByRealm(tx, id, domain); err != nil {
				return err
			} else if listed {
				return adminErr(http.StatusConflict, "Another organization's realm signs in addresses on that domain")
			}
		}
		if err := realmDomainsFree(tx, id, realmDomains); err != nil {
			return err
		}
		// Kept as stored (sealed for this row), or the new one sealed.
		secret := sealedSecret
		if secret == "" {
			err := tx.QueryRow(`SELECT client_secret FROM sso_providers WHERE org_id=?`, id).Scan(&secret)
			if errors.Is(err, sql.ErrNoRows) {
				return adminErr(http.StatusBadRequest, "The client secret is required")
			}
			if err != nil {
				return err
			}
		}
		// Left out, the policy stays as it is (off for a new provider).
		var required bool
		if err := tx.QueryRow(`SELECT required FROM sso_providers WHERE org_id=?`, id).Scan(&required); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if req.Required != nil {
			required = *req.Required
		}
		_, err := tx.Exec(`INSERT INTO sso_providers(org_id,domain,issuer,client_id,client_secret,enabled,required,created,match_by,realm_domains) VALUES(?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT(org_id) DO UPDATE SET domain=excluded.domain, issuer=excluded.issuer, client_id=excluded.client_id,
			client_secret=excluded.client_secret, enabled=excluded.enabled, required=excluded.required, org_set=0, match_by=excluded.match_by,
			realm_domains=excluded.realm_domains`,
			id, domain, issuer, clientID, secret, boolInt(enabled), boolInt(required), store.Now(), match, strings.Join(realmDomains, " "))
		if err == nil && enabled && required {
			endSessions = true
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if endSessions && match == ssoMatchDomain { // a realm-matched provider converts no password accounts
		if err := a.s.endPasswordSessions(r.Context(), id, domain); err != nil {
			return nil, err
		}
	}
	a.record(r, id, "operator.org_sso", "organization="+id+",domain="+domain+",issuer="+issuer+",enabled="+strconv.FormatBool(enabled)+",match="+match)
	return a.orgSSO(r)
}

// deleteOrgSSO removes the provider. Members who signed in through it keep
// their accounts but cannot sign in until a provider is set again.
func (a *adminAPI) deleteOrgSSO(r *http.Request) (any, error) {
	id := r.PathValue("id")
	err := a.s.st.TxContext(r.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM sso_logins WHERE org_id=?`, id); err != nil {
			return err
		}
		res, err := tx.Exec(`DELETE FROM sso_providers WHERE org_id=?`, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return adminErr(http.StatusNotFound, "This organization has no identity provider")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	a.record(r, id, "operator.org_sso_removed", "organization="+id)
	return J{}, nil
}

func (a *adminAPI) signup(r *http.Request) (any, error) {
	mode, err := a.s.signupMode(r.Context())
	if err != nil {
		return nil, err
	}
	rows, err := a.s.st.SystemQ("operator console").QueryContext(r.Context(), `SELECT pattern, created FROM signup_invites ORDER BY created DESC, pattern`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	invites := []J{}
	for rows.Next() {
		var p string
		var created int64
		if err := rows.Scan(&p, &created); err != nil {
			return nil, err
		}
		invites = append(invites, J{"Pattern": p, "CreateTime": created})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return J{"Mode": mode, "Invites": invites, "EmailVerification": a.s.emailVerificationOn()}, nil
}

func (a *adminAPI) setSignup(r *http.Request) (any, error) {
	var req struct{ Mode string }
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4096)).Decode(&req); err != nil || !validSignupMode(req.Mode) {
		return nil, adminErr(http.StatusBadRequest, "Mode must be open, invite or closed")
	}
	if _, err := a.s.st.SystemQ("operator console").ExecContext(r.Context(), `INSERT INTO operator_settings(k,v) VALUES(?,?)
		ON CONFLICT(k) DO UPDATE SET v=excluded.v`, settingSignupMode, req.Mode); err != nil {
		return nil, err
	}
	a.record(r, "", "operator.signup_mode", "mode="+req.Mode)
	return J{"Mode": req.Mode}, nil
}

func (a *adminAPI) addInvite(r *http.Request) (any, error) {
	var req struct{ Pattern string }
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4096)).Decode(&req); err != nil {
		return nil, adminErr(http.StatusBadRequest, "Invalid request")
	}
	p, ok := normInvitePattern(req.Pattern)
	if !ok {
		return nil, adminErr(http.StatusBadRequest, "Enter an email address, or @domain for a whole domain")
	}
	if _, err := a.s.st.SystemQ("operator console").ExecContext(r.Context(), `INSERT INTO signup_invites(pattern,created) VALUES(?,?)
		ON CONFLICT(pattern) DO NOTHING`, p, store.Now()); err != nil {
		return nil, err
	}
	a.record(r, "", "operator.signup_invite_add", "pattern="+p)
	return J{"Pattern": p}, nil
}

func (a *adminAPI) removeInvite(r *http.Request) (any, error) {
	p := normEmail(r.PathValue("pattern"))
	res, err := a.s.st.SystemQ("operator console").ExecContext(r.Context(), `DELETE FROM signup_invites WHERE pattern=?`, p)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, adminErr(http.StatusNotFound, "No such invitation")
	}
	a.record(r, "", "operator.signup_invite_remove", "pattern="+p)
	return J{}, nil
}
