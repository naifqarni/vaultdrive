package server

import (
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/naifqarni/vaultdrive/internal/license"
	"github.com/naifqarni/vaultdrive/internal/obs"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// SCIM 2.0 user provisioning (RFC 7643, RFC 7644): an organization's
// identity provider tells this server who its users are.
//
// What a provider can do here follows from what the server can do without a
// user's keys:
//
//   - Provision a user. The server keeps the entry; the account and its
//     keys are made in the user's browser on their first single sign-on
//     (sso.go), as for any new single sign-on member. While provisioning is
//     on, only a provisioned, active address gets a new account that way.
//   - Deactivate a user: the account is suspended and its sessions end at
//     once. Reactivating lifts that suspension. Deleting the entry
//     deactivates too; the account and its files stay until an
//     administrator deletes the user, since nobody could bring encrypted
//     files back.
//   - Read the directory, so that the provider can match the users it has
//     to those who are members already.
//
// The provider's agent sends the bearer token that the organization's
// administrator made in the web app (GET, POST and PUT
// /core/v4/organizations/scim, the Account app's own routes). The token
// names the organization: a request can only ever see and change that
// organization's users. Groups are not provisioned: GET /scim/v2/Groups
// answers an empty list for providers that ask.
func (s *Server) scimRoutes() {
	s.handle("GET /core/v4/organizations/scim", true, s.getOrgSCIM)
	s.handle("POST /core/v4/organizations/scim", true, s.setupOrgSCIM)
	s.handle("PUT /core/v4/organizations/scim", true, s.updateOrgSCIM)

	s.scimRoute("GET /scim/v2/ServiceProviderConfig", s.scimServiceProviderConfig)
	s.scimRoute("GET /scim/v2/ResourceTypes", s.scimResourceTypes)
	s.scimRoute("GET /scim/v2/Schemas", s.scimSchemas)
	s.scimRoute("GET /scim/v2/Users", s.scimListUsers)
	s.scimRoute("POST /scim/v2/Users", s.scimCreateUser)
	s.scimRoute("GET /scim/v2/Users/{id}", s.scimGetUser)
	s.scimRoute("PUT /scim/v2/Users/{id}", s.scimReplaceUser)
	s.scimRoute("PATCH /scim/v2/Users/{id}", s.scimPatchUser)
	s.scimRoute("DELETE /scim/v2/Users/{id}", s.scimDeleteUser)
	s.scimRoute("GET /scim/v2/Groups", s.scimListGroups)
}

const (
	scimUserSchema  = "urn:ietf:params:scim:schemas:core:2.0:User"
	scimListSchema  = "urn:ietf:params:scim:api:messages:2.0:ListResponse"
	scimErrorSchema = "urn:ietf:params:scim:api:messages:2.0:Error"
	// RFC 7643 section 4.3.
	scimEnterpriseSchema = "urn:ietf:params:scim:schemas:extension:enterprise:2.0:User"
	// This server's extension: the storage tier (storage_tiers.go). It is
	// spelled like an IETF extension because Microsoft Entra ID only maps
	// custom attributes under urn:ietf:params:scim:schemas:extension.
	scimDriveSchema = "urn:ietf:params:scim:schemas:extension:vaultdrive:2.0:User"

	scimPageSize    = 100
	scimMaxPageSize = 200
	// scimMinTokenLength: the Account app sends 20 random bytes in
	// base64; anything shorter is not a token to trust.
	scimMinTokenLength = 24
	scimMaxNameLength  = 255
)

// ---- The administrator's settings ----

// scimBaseURL is where the organization's provider sends SCIM requests.
func (c *ctx) scimBaseURL() string {
	origin := strings.TrimRight(c.s.cfg.PublicURL, "/")
	if origin == "" {
		origin = c.requestOrigin()
	}
	return origin + "/api/scim/v2"
}

func (s *Server) scimStatus(c *ctx, orgID string) (J, error) {
	var enabled bool
	err := c.db().QueryRowContext(c.Context(), `SELECT enabled FROM scim_tokens WHERE org_id=?`, orgID).Scan(&enabled)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	var users int64
	if err := c.db().QueryRowContext(c.Context(), `SELECT COUNT(*) FROM scim_users WHERE org_id=?`, orgID).Scan(&users); err != nil {
		return nil, err
	}
	// On the organization's own address when it has one, like its other links.
	base := c.scimBaseURL()
	if site, err := s.orgSiteURL(c.Context(), orgID); err != nil {
		return nil, err
	} else if site != "" {
		base = site + "/api/scim/v2"
	}
	return J{"State": boolInt(enabled), "SCIMBaseURL": base, "Users": users}, nil
}

func (s *Server) getOrgSCIM(c *ctx) (J, error) {
	org, err := c.requireOrgAdmin()
	if err != nil {
		return nil, err
	}
	return s.scimStatus(c, org.id)
}

// setScimToken stores a new token for the organization and turns
// provisioning on. The token is the client's: it shows it to the
// administrator once, and the server keeps its hash.
func (s *Server) setScimToken(c *ctx, orgID, token string, proof srpProof) error {
	// Both ways of turning provisioning on (POST, and PUT with State 1)
	// need the license's SCIM feature (license.go).
	if !s.featureAllowed(orgID, featureSCIM) {
		return errFeature("SCIM provisioning")
	}
	if len(token) < scimMinTokenLength || len(token) > 512 {
		return errf(http.StatusUnprocessableEntity, codeInvalidValue, "The SCIM token is too short")
	}
	var provider int
	if err := c.db().QueryRowContext(c.Context(), `SELECT COUNT(*) FROM sso_providers WHERE org_id=?`, orgID).Scan(&provider); err != nil {
		return err
	}
	if provider == 0 {
		return errf(http.StatusUnprocessableEntity, codeNotAllowed, "Set up single sign-on first: provisioning creates users who sign in through your identity provider")
	}
	// The token can deactivate every member, so making one asks for the
	// admin's password.
	if err := c.requirePasswordScope(proof); err != nil {
		return err
	}
	_, err := s.st.DB.ExecContext(c.Context(), `INSERT INTO scim_tokens(org_id,token_hash,enabled,created) VALUES(?,?,1,?)
		ON CONFLICT(org_id) DO UPDATE SET token_hash=excluded.token_hash, enabled=1, created=excluded.created`,
		orgID, hashToken(token), store.Now())
	return err
}

func (s *Server) setupOrgSCIM(c *ctx) (J, error) {
	org, err := c.requireOrgAdmin()
	if err != nil {
		return nil, err
	}
	var req struct {
		Password string // the SCIM token
		srpProof
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if err := s.setScimToken(c, org.id, req.Password, req.srpProof); err != nil {
		return nil, err
	}
	return s.scimStatus(c, org.id)
}

// updateOrgSCIM turns provisioning off (State 0: the token stops working,
// the directory is kept) or sets a new token (State 1 with Password).
func (s *Server) updateOrgSCIM(c *ctx) (J, error) {
	org, err := c.requireOrgAdmin()
	if err != nil {
		return nil, err
	}
	var req struct {
		State    int
		Password string // the SCIM token
		srpProof
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	switch req.State {
	case 0:
		if _, err := c.db().ExecContext(c.Context(), `UPDATE scim_tokens SET enabled=0 WHERE org_id=?`, org.id); err != nil {
			return nil, err
		}
	case 1:
		if err := s.setScimToken(c, org.id, req.Password, req.srpProof); err != nil {
			return nil, err
		}
	default:
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid state")
	}
	return s.scimStatus(c, org.id)
}

// scimEnabled reports whether an organization's users are provisioned by
// its identity provider.
func scimEnabled(q querier, orgID string) (bool, error) {
	var n int
	err := q.QueryRow(`SELECT COUNT(*) FROM scim_tokens WHERE org_id=? AND enabled=1`, orgID).Scan(&n)
	return n > 0, err
}

// scimAllowsNewMember is asked before single sign-on makes an account for a
// new address (sso.go): with provisioning on, the provider must have
// provisioned that address and left it active. It returns the name the
// provider gave, if any.
func scimAllowsNewMember(q querier, orgID, email string) (name string, err error) {
	on, err := scimEnabled(q, orgID)
	if err != nil || !on {
		return "", err
	}
	var active bool
	var given, family, display string
	err = q.QueryRow(`SELECT active, given_name, family_name, display_name FROM scim_users WHERE org_id=? AND user_name=?`, orgID, email).
		Scan(&active, &given, &family, &display)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !active) {
		return "", errf(http.StatusForbidden, codeNotAllowed, "Your organization has not given this address access yet. Ask your administrator.")
	}
	if err != nil {
		return "", err
	}
	return scimName(given, family, display), nil
}

func scimName(given, family, display string) string {
	if display = strings.TrimSpace(display); display != "" {
		return display
	}
	return strings.TrimSpace(given + " " + family)
}

// ---- The SCIM endpoint ----

// scimError is a refusal in SCIM's own shape.
type scimError struct {
	status   int
	scimType string
	detail   string
}

func (e *scimError) Error() string { return e.detail }

func scimErr(status int, scimType, detail string) error {
	return &scimError{status: status, scimType: scimType, detail: detail}
}

var errScimNotFound = scimErr(http.StatusNotFound, "", "No such resource")

// scimCtx is a SCIM request: the organization its token names.
type scimCtx struct {
	*ctx
	orgID  string
	domain string // the organization's single sign-on domain
	// byRealm: the provider is matched by realm, with no domain; any
	// address no other organization's domain claims is the provider's.
	byRealm      bool
	realmDomains []string
	base         string
}

// ownsAddress reports whether the organization's provider speaks for an
// address (sso.go, ssoAddressAllowed).
func (c *scimCtx) ownsAddress(q querier, email string) (bool, error) {
	return ssoAddressAllowed(q, ssoProvider{orgID: c.orgID, domain: c.domain, byRealm: c.byRealm, realmDomains: c.realmDomains}, email)
}

// scimRoute registers a SCIM route: bearer token instead of a session, and
// SCIM's media type and error shape instead of the API's.
func (s *Server) scimRoute(pattern string, h func(c *scimCtx) (int, any, error)) {
	s.rawRoute(pattern, func(c *ctx) {
		status, body, err := func() (int, any, error) {
			sc, err := s.scimAuth(c)
			if err != nil {
				return 0, nil, err
			}
			return h(sc)
		}()
		if err != nil {
			var se *scimError
			if !errors.As(err, &se) {
				s.log.Error("scim", "route", pattern, "err", err, "request_id", obs.RequestID(c.Context()))
				se = &scimError{status: http.StatusInternalServerError, detail: "Internal error"}
			}
			out := J{"schemas": []string{scimErrorSchema}, "status": strconv.Itoa(se.status), "detail": se.detail}
			if se.scimType != "" {
				out["scimType"] = se.scimType
			}
			if se.status == http.StatusUnauthorized {
				c.w.Header().Set("WWW-Authenticate", `Bearer realm="scim"`)
			}
			status, body = se.status, out
		}
		if body == nil {
			c.w.WriteHeader(status)
			return
		}
		c.w.Header().Set("Content-Type", "application/scim+json")
		c.w.WriteHeader(status)
		_ = json.NewEncoder(c.w).Encode(body)
	})
}

func (s *Server) scimAuth(c *ctx) (*scimCtx, error) {
	unauthorized := scimErr(http.StatusUnauthorized, "", "A valid SCIM token is required")
	token, ok := strings.CutPrefix(c.r.Header.Get("Authorization"), "Bearer ")
	if token = strings.TrimSpace(token); !ok || token == "" {
		return nil, unauthorized
	}
	hash := hashToken(token)
	sc := &scimCtx{ctx: c, base: c.scimBaseURL()}
	var stored, match, domains string
	err := c.db().QueryRowContext(c.Context(), `SELECT t.org_id, t.token_hash, COALESCE(p.domain,''), COALESCE(p.match_by,''), COALESCE(p.realm_domains,'') FROM scim_tokens t
		LEFT JOIN sso_providers p ON p.org_id=t.org_id WHERE t.token_hash=? AND t.enabled=1`, hash).Scan(&sc.orgID, &stored, &sc.domain, &match, &domains)
	if match == ssoMatchRealm {
		sc.byRealm, sc.domain, sc.realmDomains = true, "", strings.Fields(domains)
	}
	if errors.Is(err, sql.ErrNoRows) || (err == nil && subtle.ConstantTimeCompare([]byte(stored), []byte(hash)) != 1) {
		return nil, unauthorized
	}
	if err != nil {
		return nil, err
	}
	if sc.domain == "" && !sc.byRealm {
		return nil, scimErr(http.StatusForbidden, "", "Single sign-on is not set up for this organization")
	}
	// The token's organization is the only one the request may touch.
	c.r = c.r.WithContext(store.WithScope(c.r.Context(), store.TenantScope(sc.orgID)))
	// Reactivating a user would undo the operator's suspension.
	if off, err := orgSuspended(s.st.DB, sc.orgID); err != nil {
		return nil, err
	} else if off {
		return nil, scimErr(http.StatusForbidden, "", "This organization has been suspended by the server administrator")
	}
	return sc, nil
}

func (c *scimCtx) audit(action, target string) {
	// The actor is the provider: no user, no session.
	c.s.appendAudit(c.Context(), auditRecord{tenant: c.orgID, action: action, target: target, ip: c.s.clientIP(c.r)})
}

// scimUser is a directory entry and the account behind it, if any.
type scimUser struct {
	id, userName, externalID       string
	givenName, familyName, display string
	title, storageTier             string
	ent                            scimEnterprise
	active                         bool
	created, modified              int64
	formatted                      string // name.formatted, read but not kept
}

// scimEnterprise is the enterprise extension (RFC 7643 section 4.3). It is
// kept so that the provider reads back what it wrote; Drive grants nothing
// on it. manager is the manager's id in the provider.
type scimEnterprise struct {
	EmployeeNumber string `json:"employeeNumber,omitempty"`
	CostCenter     string `json:"costCenter,omitempty"`
	Organization   string `json:"organization,omitempty"`
	Division       string `json:"division,omitempty"`
	Department     string `json:"department,omitempty"`
	Manager        string `json:"manager,omitempty"`
}

const scimUserColumns = `id, user_name, external_id, given_name, family_name, display_name, title, storage_tier, enterprise, active, created, modified`

func scanScimUser(row interface{ Scan(...any) error }) (scimUser, error) {
	var u scimUser
	var ent string
	err := row.Scan(&u.id, &u.userName, &u.externalID, &u.givenName, &u.familyName, &u.display, &u.title, &u.storageTier, &ent,
		&u.active, &u.created, &u.modified)
	if err == nil && ent != "" {
		err = json.Unmarshal([]byte(ent), &u.ent)
	}
	return u, err
}

func (c *scimCtx) userJSON(u scimUser) J {
	stamp := func(t int64) string { return time.Unix(t, 0).UTC().Format(time.RFC3339) }
	schemas := []string{scimUserSchema}
	out := J{
		"id":       u.id,
		"userName": u.userName,
		"name":     J{"givenName": u.givenName, "familyName": u.familyName},
		"active":   u.active,
		"emails":   []J{{"value": u.userName, "type": "work", "primary": true}},
		"meta": J{"resourceType": "User", "created": stamp(u.created), "lastModified": stamp(u.modified),
			"location": c.base + "/Users/" + u.id},
	}
	if u.display != "" {
		out["displayName"] = u.display
	}
	if u.externalID != "" {
		out["externalId"] = u.externalID
	}
	if u.title != "" {
		out["title"] = u.title
	}
	if u.ent != (scimEnterprise{}) {
		e := J{}
		for k, v := range map[string]string{"employeeNumber": u.ent.EmployeeNumber, "costCenter": u.ent.CostCenter,
			"organization": u.ent.Organization, "division": u.ent.Division, "department": u.ent.Department} {
			if v != "" {
				e[k] = v
			}
		}
		if u.ent.Manager != "" {
			e["manager"] = J{"value": u.ent.Manager}
		}
		schemas = append(schemas, scimEnterpriseSchema)
		out[scimEnterpriseSchema] = e
	}
	if u.storageTier != "" {
		schemas = append(schemas, scimDriveSchema)
		out[scimDriveSchema] = J{"storageTier": u.storageTier}
	}
	out["schemas"] = schemas
	return out
}

// sync adds an entry for each member of the organization who has an
// address on its domain and none yet, so that the provider finds the people
// who were here before it and matches them instead of failing to create
// them.
func (c *scimCtx) sync(tx *sql.Tx) error {
	rows, err := tx.Query(`SELECT a.email, u.display_name, u.suspended FROM org_members m
		JOIN users u ON u.id=m.user_id
		JOIN addresses a ON a.user_id=u.id
		WHERE m.org_id=? AND NOT EXISTS (SELECT 1 FROM scim_users s WHERE s.user_name=LOWER(a.email))`, c.orgID)
	if err != nil {
		return err
	}
	type missing struct {
		email, name string
		suspended   int64
	}
	var list []missing
	for rows.Next() {
		var m missing
		if err := rows.Scan(&m.email, &m.name, &m.suspended); err != nil {
			rows.Close()
			return err
		}
		if onProviderDomain(ssoProvider{domain: c.domain, byRealm: c.byRealm, realmDomains: c.realmDomains}, m.email) {
			list = append(list, m)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	now := store.Now()
	for _, m := range list {
		if _, err := tx.Exec(`INSERT INTO scim_users(id,org_id,user_name,display_name,active,created,modified) VALUES(?,?,?,?,?,?,?)
			ON CONFLICT(user_name) DO NOTHING`, store.NewID(), c.orgID, strings.ToLower(m.email), m.name, boolInt(m.suspended == 0), now, now); err != nil {
			return err
		}
	}
	return nil
}

// account finds the member account behind an entry: the member of this
// organization who has the entry's address.
func (c *scimCtx) account(tx *sql.Tx, userName string) (userID string, owner bool, err error) {
	err = tx.QueryRow(`SELECT m.user_id, m.owner FROM org_members m JOIN addresses a ON a.user_id=m.user_id
		WHERE m.org_id=? AND LOWER(a.email)=?`, c.orgID, userName).Scan(&userID, &owner)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return
}

// apply makes the account behind an entry follow it: suspended while the
// entry is inactive, named as the provider names it.
func (c *scimCtx) apply(tx *sql.Tx, u scimUser, tier bool) error {
	userID, owner, err := c.account(tx, u.userName)
	if err != nil || userID == "" {
		return err
	}
	var suspended int64
	var bySCIM bool
	if err := tx.QueryRow(`SELECT suspended, scim_suspended FROM users WHERE id=?`, userID).Scan(&suspended, &bySCIM); err != nil {
		return err
	}
	switch {
	case !u.active && owner:
		// The owner is the one account that must outlive a broken or
		// mistaken provider.
		return scimErr(http.StatusBadRequest, "mutability", "The organization's owner cannot be deactivated through SCIM")
	case !u.active && suspended == 0:
		if err := suspendUserTx(tx, userID); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE users SET scim_suspended=1 WHERE id=?`, userID); err != nil {
			return err
		}
	case u.active && bySCIM:
		if _, err := tx.Exec(`UPDATE users SET suspended=0, scim_suspended=0 WHERE id=?`, userID); err != nil {
			return err
		}
	}
	if name := scimName(u.givenName, u.familyName, u.display); name != "" && len(name) <= maxMemberNameLength {
		// Only a single sign-on account takes its name from the provider.
		if _, err := tx.Exec(`UPDATE users SET display_name=? WHERE id=? AND sso=1`, name, userID); err != nil {
			return err
		}
	}
	// The storage tier the entry names (storage_tiers.go), only when it
	// changed or the entry came back: a storage check must never hold
	// back a deactivation or a rename.
	if !tier || !u.active {
		return nil
	}
	var memberID string
	if err := tx.QueryRow(`SELECT id FROM org_members WHERE org_id=? AND user_id=?`, c.orgID, userID).Scan(&memberID); err != nil {
		return err
	}
	ch, err := c.s.applyMemberTier(tx, c.orgID, memberID, auditRecord{user: "scim", ip: c.s.clientIP(c.r)})
	if err == nil {
		err = c.s.checkTierGrowth(tx, c.orgID, ch.growth)
	}
	var ae *apiError
	if errors.As(err, &ae) {
		return scimErr(http.StatusForbidden, "", ae.Message)
	}
	return err
}

func (c *scimCtx) load(tx *sql.Tx, id string) (scimUser, error) {
	u, err := scanScimUser(tx.QueryRow(`SELECT `+scimUserColumns+` FROM scim_users WHERE org_id=? AND id=?`, c.orgID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return u, errScimNotFound
	}
	return u, err
}

func (c *scimCtx) readBody(v any) error {
	if err := json.NewDecoder(http.MaxBytesReader(c.w, c.r.Body, 1<<20)).Decode(v); err != nil {
		return scimErr(http.StatusBadRequest, "invalidSyntax", "The request body is not valid JSON")
	}
	return nil
}

// scimBool reads a boolean that some providers send as a string.
func scimBool(v any) (b, ok bool) {
	switch t := v.(type) {
	case bool:
		return t, true
	case string:
		switch strings.ToLower(t) {
		case "true":
			return true, true
		case "false":
			return false, true
		}
	}
	return false, false
}

func scimText(dst *string, v *string) error {
	if v == nil {
		return nil
	}
	t := strings.TrimSpace(*v)
	if len(t) > scimMaxNameLength {
		return scimErr(http.StatusBadRequest, "invalidValue", "A value is too long")
	}
	if strings.ContainsFunc(t, func(r rune) bool { return unicode.IsControl(r) || isBidiControl(r) }) {
		return scimErr(http.StatusBadRequest, "invalidValue", "A value has control or text-direction characters")
	}
	*dst = t
	return nil
}

// isBidiControl reports the characters that reorder text (embeddings,
// overrides and isolates), with which a value could show as something it is
// not. Other format characters, such as the zero-width non-joiner that
// Persian names need, are allowed.
func isBidiControl(r rune) bool {
	return (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) || r == 0x200E || r == 0x200F || r == 0x061C ||
		r == 0x2028 || r == 0x2029 || r == 0xFEFF // line and paragraph separators, a stray byte-order mark
}

// scimString reads a string value. null, and a remove, clear it.
func scimString(raw json.RawMessage, remove bool) (*string, error) {
	empty := ""
	if remove || len(raw) == 0 || string(raw) == "null" {
		return &empty, nil
	}
	var v string
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, scimErr(http.StatusBadRequest, "invalidValue", "The value must be a string")
	}
	return &v, nil
}

var (
	scimEnterprisePath = strings.ToLower(scimEnterpriseSchema)
	scimDrivePath      = strings.ToLower(scimDriveSchema)
)

// set applies one attribute, named by its SCIM path ("active",
// "name.givenName", "urn:...:enterprise:2.0:User:department"), with or
// without the core schema in front, in any case. Providers write the same
// attribute several ways: as a path with a value, as a key of an object of
// attributes, or inside its schema's object; each comes here. Attributes
// this server does not keep (emails, phone numbers, addresses, roles,
// filtered paths) are accepted and dropped.
func (u *scimUser) set(path string, raw json.RawMessage, remove bool) error {
	p := strings.ToLower(strings.TrimSpace(path))
	p = strings.TrimPrefix(p, strings.ToLower(scimUserSchema)+":")
	switch p {
	case "name":
		return u.setObject(p, ".", raw, remove)
	case scimEnterprisePath, scimDrivePath:
		return u.setObject(p, ":", raw, remove)
	}
	text := func(dst *string) error {
		v, err := scimString(raw, remove)
		if err != nil {
			return err
		}
		return scimText(dst, v)
	}
	switch p {
	case "active":
		if remove {
			return scimErr(http.StatusBadRequest, "mutability", "active cannot be removed")
		}
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			return scimErr(http.StatusBadRequest, "invalidValue", "active must be true or false")
		}
		if v == nil {
			return nil
		}
		b, ok := scimBool(v)
		if !ok {
			return scimErr(http.StatusBadRequest, "invalidValue", "active must be true or false")
		}
		u.active = b
	case "username":
		v, err := scimString(raw, remove)
		if err != nil {
			return err
		}
		if remove || !strings.EqualFold(strings.TrimSpace(*v), u.userName) {
			// The address is the account: its keys and shares hang on it.
			return scimErr(http.StatusBadRequest, "mutability", "userName cannot be changed")
		}
	case "externalid":
		return text(&u.externalID)
	case "displayname":
		return text(&u.display)
	case "title":
		return text(&u.title)
	case "name.givenname":
		return text(&u.givenName)
	case "name.familyname":
		return text(&u.familyName)
	case "name.formatted":
		return text(&u.formatted)
	case scimEnterprisePath + ":employeenumber":
		return text(&u.ent.EmployeeNumber)
	case scimEnterprisePath + ":costcenter":
		return text(&u.ent.CostCenter)
	case scimEnterprisePath + ":organization":
		return text(&u.ent.Organization)
	case scimEnterprisePath + ":division":
		return text(&u.ent.Division)
	case scimEnterprisePath + ":department":
		return text(&u.ent.Department)
	case scimEnterprisePath + ":manager", scimEnterprisePath + ":manager.value":
		// Entra ID sends the manager's id as a string, others an object.
		var obj struct {
			Value *string `json:"value"`
		}
		if t := strings.TrimSpace(string(raw)); !remove && strings.HasPrefix(t, "{") {
			if err := json.Unmarshal(raw, &obj); err != nil {
				return scimErr(http.StatusBadRequest, "invalidValue", "manager must be an object with a value")
			}
			if obj.Value == nil {
				empty := ""
				obj.Value = &empty
			}
			return scimText(&u.ent.Manager, obj.Value)
		}
		return text(&u.ent.Manager)
	case scimDrivePath + ":storagetier":
		return text(&u.storageTier)
	}
	return nil
}

// setObject applies an object of attributes under prefix: name's
// sub-attributes, or a schema extension's attributes. remove clears them.
func (u *scimUser) setObject(prefix, sep string, raw json.RawMessage, remove bool) error {
	if strings.TrimSpace(string(raw)) == "null" {
		remove = true // RFC 7644 section 3.5.2.3: replacing with null removes
	}
	if remove {
		switch prefix {
		case "name":
			u.givenName, u.familyName, u.formatted = "", "", ""
		case scimEnterprisePath:
			u.ent = scimEnterprise{}
		case scimDrivePath:
			u.storageTier = ""
		}
		return nil
	}
	m, keys, err := scimObject(raw)
	if err != nil {
		return err
	}
	for _, k := range keys {
		if err := u.set(prefix+sep+k, m[k], false); err != nil {
			return err
		}
	}
	return nil
}

// scimObject reads an object of attributes, with its keys in order (case
// folded), so that a body that names an attribute in two forms always
// gives the same result. The same key twice, in any case, is refused.
func scimObject(raw json.RawMessage) (map[string]json.RawMessage, []string, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return nil, nil, scimErr(http.StatusBadRequest, "invalidValue", "The value must be an object of attributes")
	}
	keys := make([]string, 0, len(m))
	seen := map[string]bool{}
	for k := range m {
		if seen[strings.ToLower(k)] {
			return nil, nil, scimErr(http.StatusBadRequest, "invalidSyntax", "The attribute "+strconv.Quote(k)+" is named twice")
		}
		seen[strings.ToLower(k)] = true
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return strings.ToLower(keys[i]) < strings.ToLower(keys[j]) })
	return m, keys, nil
}

// setAll applies an object of attributes: a whole User (POST, PUT) or a
// PATCH operation without a path. replace is PUT: what the body leaves out
// is cleared.
func (u *scimUser) setAll(raw json.RawMessage, replace bool) error {
	m, keys, err := scimObject(raw)
	if err != nil {
		return err
	}
	if replace {
		u.externalID, u.givenName, u.familyName, u.display, u.formatted, u.active = "", "", "", "", "", true
		u.title, u.storageTier, u.ent = "", "", scimEnterprise{}
	}
	for _, k := range keys {
		if err := u.set(k, m[k], false); err != nil {
			return err
		}
	}
	return nil
}

// finish completes an entry after its attributes were set: a provider that
// sends only a formatted name has it shown.
func (u *scimUser) finish() {
	if u.display == "" && u.givenName == "" && u.familyName == "" {
		u.display = u.formatted
	}
	u.formatted = ""
}

// checkTier refuses a storage tier Drive does not have.
func (c *scimCtx) checkTier(tx *sql.Tx, u scimUser) error {
	if u.storageTier == "" {
		return nil
	}
	_, ok, err := loadTier(tx, c.orgID, tierKey(u.storageTier))
	if err != nil || ok {
		return err
	}
	return errUnknownTier(tx, c.orgID, u.storageTier)
}

func (c *scimCtx) save(tx *sql.Tx, u *scimUser, tier bool) error {
	u.modified = store.Now()
	ent, err := entJSON(u.ent)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE scim_users SET external_id=?, given_name=?, family_name=?, display_name=?, title=?, storage_tier=?, enterprise=?,
		active=?, modified=? WHERE org_id=? AND id=?`,
		u.externalID, u.givenName, u.familyName, u.display, u.title, u.storageTier, ent, boolInt(u.active), u.modified, c.orgID, u.id); err != nil {
		return err
	}
	return c.apply(tx, *u, tier)
}

func entJSON(e scimEnterprise) (string, error) {
	if e == (scimEnterprise{}) {
		return "", nil
	}
	b, err := json.Marshal(e)
	return string(b), err
}

// change runs an update of one entry and records what it did to access.
func (c *scimCtx) change(id string, fn func(u *scimUser) error) (int, any, error) {
	var u scimUser
	var was bool
	var tierWas string
	err := c.s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if err := store.Lock(tx, "org:"+c.orgID); err != nil {
			return err
		}
		var err error
		if u, err = c.load(tx, id); err != nil {
			return err
		}
		was, tierWas = u.active, u.storageTier
		if err := fn(&u); err != nil {
			return err
		}
		u.finish()
		if !u.active {
			// An inactive entry keeps its tier: a tier change is taken with
			// the activation, so that one waiting change can never block
			// the organization's other storage changes, nor an
			// offboarding with a stale tier name.
			u.storageTier = tierWas
		}
		if err := c.checkTier(tx, u); err != nil {
			return err
		}
		if !was && u.active {
			if err := c.seatForEntry(tx, u.userName); err != nil {
				return err
			}
		}
		// The tier is applied when it changed, or the entry came back.
		return c.save(tx, &u, u.active && (!was || tierKey(tierWas) != tierKey(u.storageTier)))
	})
	if err != nil {
		return 0, nil, err
	}
	switch {
	case was && !u.active:
		c.audit("scim.user_deactivate", "user="+u.userName)
	case !was && u.active:
		c.audit("scim.user_reactivate", "user="+u.userName)
	}
	if tierKey(tierWas) != tierKey(u.storageTier) {
		c.audit("scim.user_storage_tier", "user="+u.userName+",tier="+tierKey(u.storageTier))
	}
	return http.StatusOK, c.userJSON(u), nil
}

func (s *Server) scimCreateUser(c *scimCtx) (int, any, error) {
	var raw json.RawMessage
	if err := c.readBody(&raw); err != nil {
		return 0, nil, err
	}
	var b struct {
		UserName *string `json:"userName"`
	}
	if err := json.Unmarshal(raw, &b); err != nil || b.UserName == nil {
		return 0, nil, scimErr(http.StatusBadRequest, "invalidValue", "userName is required")
	}
	email := strings.ToLower(strings.TrimSpace(*b.UserName))
	local, domain, ok := cutLastAt(email)
	if !ok || local == "" || len(email) > 254 || strings.ContainsAny(email, " \t\r\n<>\"") {
		return 0, nil, scimErr(http.StatusBadRequest, "invalidValue", "userName must be the user's email address")
	}
	if c.byRealm {
		owned, err := c.ownsAddress(c.s.st.DB, email)
		if err != nil {
			return 0, nil, err
		}
		if !owned {
			return 0, nil, scimErr(http.StatusBadRequest, "invalidValue", "userName must be an address on one of the organization's sign-in domains, and not on one that another organization signs in")
		}
	} else if !strings.EqualFold(domain, c.domain) {
		return 0, nil, scimErr(http.StatusBadRequest, "invalidValue", "userName must be an address on "+c.domain+", the organization's single sign-on domain")
	}
	now := store.Now()
	u := scimUser{id: store.NewID(), userName: email, active: true, created: now, modified: now}
	if err := u.setAll(raw, false); err != nil {
		return 0, nil, err
	}
	u.finish()
	ent, err := entJSON(u.ent)
	if err != nil {
		return 0, nil, err
	}
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if err := store.Lock(tx, "org:"+c.orgID); err != nil {
			return err
		}
		if err := c.sync(tx); err != nil {
			return err
		}
		taken := scimErr(http.StatusConflict, "uniqueness", "A user with this userName exists already")
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM scim_users WHERE user_name=?`, email).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return taken
		}
		// An account with this address that is not this organization's
		// member (sync would have listed it) is somebody else's.
		if err := tx.QueryRow(`SELECT COUNT(*) FROM users WHERE LOWER(name)=?1 OR id IN (SELECT user_id FROM addresses WHERE LOWER(email)=?1)`, email).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return taken
		}
		if err := c.checkTier(tx, u); err != nil {
			return err
		}
		if u.active {
			if err := c.seatForEntry(tx, u.userName); err != nil {
				return err
			}
		}
		_, err := tx.Exec(`INSERT INTO scim_users(id,org_id,user_name,external_id,given_name,family_name,display_name,title,storage_tier,enterprise,active,created,modified)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, u.id, c.orgID, u.userName, u.externalID, u.givenName, u.familyName, u.display,
			u.title, u.storageTier, ent, boolInt(u.active), now, now)
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	c.audit("scim.user_provision", "user="+u.userName)
	if u.storageTier != "" {
		c.audit("scim.user_storage_tier", "user="+u.userName+",tier="+tierKey(u.storageTier))
	}
	c.w.Header().Set("Location", c.base+"/Users/"+u.id)
	return http.StatusCreated, c.userJSON(u), nil
}

func (s *Server) scimGetUser(c *scimCtx) (int, any, error) {
	var u scimUser
	err := s.st.TxContext(c.Context(), func(tx *sql.Tx) (err error) {
		u, err = c.load(tx, c.r.PathValue("id"))
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, c.userJSON(u), nil
}

func (s *Server) scimReplaceUser(c *scimCtx) (int, any, error) {
	var raw json.RawMessage
	if err := c.readBody(&raw); err != nil {
		return 0, nil, err
	}
	return c.change(c.r.PathValue("id"), func(u *scimUser) error { return u.setAll(raw, true) })
}

// scimPatchUser applies a PatchOp. Providers send two shapes: a path with a
// value ({"op":"replace","path":"active","value":false}) and no path with
// an object of attributes ({"op":"replace","value":{"active":false}}),
// whose keys may be paths themselves ("name.givenName", or an extension
// attribute with its schema in front).
func (s *Server) scimPatchUser(c *scimCtx) (int, any, error) {
	var req struct {
		Operations []struct {
			Op    string          `json:"op"`
			Path  string          `json:"path"`
			Value json.RawMessage `json:"value"`
		} `json:"Operations"`
	}
	if err := c.readBody(&req); err != nil {
		return 0, nil, err
	}
	if len(req.Operations) == 0 {
		return 0, nil, scimErr(http.StatusBadRequest, "invalidSyntax", "Operations is required")
	}
	return c.change(c.r.PathValue("id"), func(u *scimUser) error {
		for _, op := range req.Operations {
			kind := strings.ToLower(op.Op)
			if kind != "replace" && kind != "add" && kind != "remove" {
				return scimErr(http.StatusBadRequest, "invalidSyntax", "Unknown operation "+op.Op)
			}
			if op.Path == "" {
				if kind == "remove" {
					return scimErr(http.StatusBadRequest, "noTarget", "remove needs a path")
				}
				if err := u.setAll(op.Value, false); err != nil {
					return err
				}
				continue
			}
			if kind != "remove" && len(op.Value) == 0 {
				return scimErr(http.StatusBadRequest, "invalidValue", "Invalid value")
			}
			if err := u.set(op.Path, op.Value, kind == "remove"); err != nil {
				return err
			}
		}
		return nil
	})
}

// scimDeleteUser removes an entry. The account behind it is suspended, not
// deleted: its files are encrypted to keys nobody else holds, so a delete
// the provider sent by mistake could not be undone. An administrator
// deletes the user in the web app when that is meant.
func (s *Server) scimDeleteUser(c *scimCtx) (int, any, error) {
	var u scimUser
	err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if err := store.Lock(tx, "org:"+c.orgID); err != nil {
			return err
		}
		var err error
		if u, err = c.load(tx, c.r.PathValue("id")); err != nil {
			return err
		}
		u.active = false
		if err := c.apply(tx, u, false); err != nil {
			return err
		}
		_, err = tx.Exec(`DELETE FROM scim_users WHERE org_id=? AND id=?`, c.orgID, u.id)
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	c.audit("scim.user_remove", "user="+u.userName)
	return http.StatusNoContent, nil, nil
}

// scimFilter reads the one kind of filter providers use to match users:
// `userName eq "x"` or `externalId eq "x"`.
func scimFilter(f string) (column, value string, err error) {
	f = strings.TrimSpace(f)
	if f == "" {
		return "", "", nil
	}
	bad := scimErr(http.StatusBadRequest, "invalidFilter", `Only userName eq "..." and externalId eq "..." filters are supported`)
	parts := strings.SplitN(f, " ", 3)
	if len(parts) != 3 || !strings.EqualFold(parts[1], "eq") {
		return "", "", bad
	}
	value = strings.TrimSpace(parts[2])
	if len(value) < 2 || value[0] != '"' || value[len(value)-1] != '"' {
		return "", "", bad
	}
	if err := json.Unmarshal([]byte(value), &value); err != nil {
		return "", "", bad
	}
	switch strings.ToLower(strings.TrimPrefix(parts[0], scimUserSchema+":")) {
	case "username":
		return "user_name", strings.ToLower(value), nil
	case "externalid":
		return "external_id", value, nil
	}
	return "", "", bad
}

func scimPage(r *http.Request) (start, count int) {
	start, count = 1, scimPageSize
	if n, err := strconv.Atoi(r.URL.Query().Get("startIndex")); err == nil && n > 1 {
		start = n
	}
	if n, err := strconv.Atoi(r.URL.Query().Get("count")); err == nil && n >= 0 {
		count = min(n, scimMaxPageSize)
	}
	return
}

func (s *Server) scimListUsers(c *scimCtx) (int, any, error) {
	column, value, err := scimFilter(c.r.URL.Query().Get("filter"))
	if err != nil {
		return 0, nil, err
	}
	start, count := scimPage(c.r)
	where, args := `org_id=?`, []any{c.orgID}
	if column != "" {
		where += ` AND ` + column + `=?`
		args = append(args, value)
	}
	list := []J{}
	var total int
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if err := store.Lock(tx, "org:"+c.orgID); err != nil {
			return err
		}
		if err := c.sync(tx); err != nil {
			return err
		}
		list = list[:0] // the transaction may run again
		if err := tx.QueryRow(`SELECT COUNT(*) FROM scim_users WHERE `+where, args...).Scan(&total); err != nil {
			return err
		}
		rows, err := tx.Query(`SELECT `+scimUserColumns+` FROM scim_users WHERE `+where+` ORDER BY created, id LIMIT ? OFFSET ?`,
			append(args, count, start-1)...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			u, err := scanScimUser(rows)
			if err != nil {
				return err
			}
			list = append(list, c.userJSON(u))
		}
		return rows.Err()
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, J{"schemas": []string{scimListSchema}, "totalResults": total, "startIndex": start,
		"itemsPerPage": len(list), "Resources": list}, nil
}

// scimListGroups answers providers that ask for groups before pushing
// users: there are none to manage here.
func (s *Server) scimListGroups(c *scimCtx) (int, any, error) {
	start, _ := scimPage(c.r)
	return http.StatusOK, J{"schemas": []string{scimListSchema}, "totalResults": 0, "startIndex": start,
		"itemsPerPage": 0, "Resources": []J{}}, nil
}

func (s *Server) scimServiceProviderConfig(c *scimCtx) (int, any, error) {
	off := J{"supported": false}
	return http.StatusOK, J{
		"schemas":        []string{"urn:ietf:params:scim:schemas:core:2.0:ServiceProviderConfig"},
		"patch":          J{"supported": true},
		"bulk":           J{"supported": false, "maxOperations": 0, "maxPayloadSize": 0},
		"filter":         J{"supported": true, "maxResults": scimMaxPageSize},
		"changePassword": off, "sort": off, "etag": off,
		"authenticationSchemes": []J{{"type": "oauthbearertoken", "name": "Bearer token",
			"description": "The token made on the organization's Single sign-on page", "primary": true}},
		"meta": J{"resourceType": "ServiceProviderConfig", "location": c.base + "/ServiceProviderConfig"},
	}, nil
}

func (s *Server) scimResourceTypes(c *scimCtx) (int, any, error) {
	user := J{
		"schemas": []string{"urn:ietf:params:scim:schemas:core:2.0:ResourceType"},
		"id":      "User", "name": "User", "endpoint": "/Users", "description": "A user of the organization",
		"schema":           scimUserSchema,
		"schemaExtensions": []J{{"schema": scimEnterpriseSchema, "required": false}, {"schema": scimDriveSchema, "required": false}},
		"meta":             J{"resourceType": "ResourceType", "location": c.base + "/ResourceTypes/User"},
	}
	return http.StatusOK, J{"schemas": []string{scimListSchema}, "totalResults": 1, "startIndex": 1, "itemsPerPage": 1, "Resources": []J{user}}, nil
}

func (s *Server) scimSchemas(c *scimCtx) (int, any, error) {
	attr := func(name, kind, mutability string, required bool) J {
		return J{"name": name, "type": kind, "multiValued": false, "required": required, "caseExact": false,
			"mutability": mutability, "returned": "default", "uniqueness": "none"}
	}
	userName := attr("userName", "string", "immutable", true)
	userName["uniqueness"] = "server"
	name := attr("name", "complex", "readWrite", false)
	name["subAttributes"] = []J{attr("givenName", "string", "readWrite", false), attr("familyName", "string", "readWrite", false)}
	schema := func(id, name, description string, attributes []J) J {
		return J{
			"schemas": []string{"urn:ietf:params:scim:schemas:core:2.0:Schema"},
			"id":      id, "name": name, "description": description, "attributes": attributes,
			"meta": J{"resourceType": "Schema", "location": c.base + "/Schemas/" + id},
		}
	}
	text := func(name string) J { return attr(name, "string", "readWrite", false) }
	manager := attr("manager", "complex", "readWrite", false)
	manager["subAttributes"] = []J{text("value")}
	tier := text("storageTier")
	tier["description"] = "The name of a storage tier made in Drive. The member's storage is that tier's size."
	list := []J{
		schema(scimUserSchema, "User", "A user of the organization",
			[]J{userName, name, text("displayName"), text("title"), attr("active", "boolean", "readWrite", false)}),
		schema(scimEnterpriseSchema, "EnterpriseUser", "Enterprise user",
			[]J{text("employeeNumber"), text("costCenter"), text("organization"), text("division"), text("department"), manager}),
		schema(scimDriveSchema, "DriveUser", "Drive settings of a user", []J{tier}),
	}
	return http.StatusOK, J{"schemas": []string{scimListSchema}, "totalResults": len(list), "startIndex": 1, "itemsPerPage": len(list), "Resources": list}, nil
}

// seatForEntry checks that the license (license.go) has a seat for an
// active entry: one that is no member yet holds a seat from the moment it
// is provisioned, so that its first single sign-on cannot fail for want of
// one. Entries whose account exists hold the seat they had.
func (c *scimCtx) seatForEntry(tx *sql.Tx, userName string) error {
	l, ok := c.s.licenseOfFrom(tx, c.orgID)
	if !ok {
		return nil
	}
	if userID, _, err := c.account(tx, userName); err != nil || userID != "" {
		return err
	}
	if l.State(c.s.now()) == license.ReadOnly {
		return scimErr(http.StatusForbidden, "", errLicenseReadOnly.Message)
	}
	var pending int64
	if err := tx.QueryRow(`SELECT COUNT(*) FROM scim_users s WHERE s.org_id=?1 AND s.active=1 AND s.user_name<>?2
		AND NOT EXISTS (SELECT 1 FROM org_members m JOIN addresses a ON a.user_id=m.user_id WHERE m.org_id=?1 AND LOWER(a.email)=s.user_name)`,
		c.orgID, userName).Scan(&pending); err != nil {
		return err
	}
	var used, limit int64
	var err error
	if l.Org == serverScope {
		used, err = serverSeatsUsed(tx)
		limit = l.Seats
	} else {
		var p planInfo
		if p, err = c.s.orgPlan(tx, c.orgID); err == nil {
			used, err = orgSeatsUsed(tx, c.orgID)
		}
		limit = p.MaxMembers
	}
	if err != nil {
		return err
	}
	if limit > 0 && used+pending >= limit {
		return scimErr(http.StatusForbidden, "", errNoSeats.Message)
	}
	return nil
}
