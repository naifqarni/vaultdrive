package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/obs"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// Organizations (multi-user support).
//
// Every account that is not a member of someone else's organization owns an
// organization, created the first time it is needed, with itself as its only
// member and administrator. The admin names it, then sets up the
// organization key: a key generated, locked and encrypted by the admin's
// client. Members the admin creates get keys whose copies are encrypted to
// that organization key, again by the admin's client. The server checks who
// may do what and stores the results; it never sees a key in the clear.

const (
	memberRoleMember = 1
	memberRoleAdmin  = 2

	// Member states as the clients read them.
	memberStateDisabled = 0 // signed out, and refused any new session (signInRefusal)
	memberStateEnabled  = 1
	memberStateInvited  = 2 // an invitation to an existing account, not yet accepted

	orgKeyNone    = 0
	orgKeyActive  = 1
	orgKeyMissing = 2
	orgKeyPending = 3

	maxOrgNameLength = 40
)

// orgMembership is a user's place in their organization.
type orgMembership struct {
	id       string // organization ID
	memberID string
	role     int
	private  int
	owner    bool
	created  int64 // organization creation time
	state    int   // the member's state (memberState*)
}

// orgOf returns the organization of a user, creating the user's own one if
// they have none.
func (s *Server) orgOf(q querier, userID string) (orgMembership, error) {
	m, err := s.findOrg(q, userID)
	if err == nil || !errors.Is(err, sql.ErrNoRows) {
		return m, err
	}
	orgID, memberID, now := store.NewID(), store.NewID(), store.Now()
	if _, err := q.Exec(`INSERT INTO organizations(id,created) VALUES(?,?)`, orgID, now); err != nil {
		return m, err
	}
	// ON CONFLICT rather than catching the error: inside a transaction a
	// failed statement would abort everything after it.
	res, err := q.Exec(`INSERT INTO org_members(id,org_id,user_id,role,private,state,owner,max_vpn,created) VALUES(?,?,?,?,1,1,1,?,?)
		ON CONFLICT (user_id) DO NOTHING`, memberID, orgID, userID, memberRoleAdmin, planMaxVPN, now)
	if err != nil {
		return m, err
	}
	if n, err := res.RowsAffected(); err != nil {
		return m, err
	} else if n == 0 {
		// Another request created it first: drop the unused organization.
		if _, err := q.Exec(`DELETE FROM organizations WHERE id=?`, orgID); err != nil {
			return m, err
		}
		return s.findOrg(q, userID)
	}
	// A guest stays in the organization that hosts it (org_guests.go): the
	// organization of one the apps need does not become its tenant.
	if _, err := q.Exec(`UPDATE users SET tenant_id=guest_of WHERE id=? AND guest_of<>''`, userID); err != nil {
		return m, err
	}
	tenantMoved(q)
	return orgMembership{id: orgID, memberID: memberID, role: memberRoleAdmin, private: 1, owner: true, created: now, state: memberStateEnabled}, nil
}

func (s *Server) findOrg(q querier, userID string) (orgMembership, error) {
	var m orgMembership
	err := q.QueryRow(`SELECT o.id, m.id, m.role, m.private, m.owner, o.created, m.state FROM org_members m
		JOIN organizations o ON o.id=m.org_id WHERE m.user_id=?`, userID).
		Scan(&m.id, &m.memberID, &m.role, &m.private, &m.owner, &m.created, &m.state)
	return m, err
}

// requireOrgAdmin returns the caller's organization when they administer it.
// requireOrgAdmin admits an administrator who holds the Owner role (held
// implicitly by an admin with no stored role at all): everything an
// administrator does that no narrower role grants (docs/org-roles.md).
func (c *ctx) requireOrgAdmin() (orgMembership, error) {
	return c.requireOrgAdminFor(permOwner)
}

// permOwner, as the permission of requireOrgAdminFor, means the Owner role.
const permOwner = ""

// requireOrgAdminFor admits an enabled administrator whose roles grant perm
// (a name from permissionCatalog), or who holds the Owner role. Roles narrow
// what an administrator may do; they never make a plain member an
// administrator.
func (c *ctx) requireOrgAdminFor(perm string) (orgMembership, error) {
	m, err := c.requireAnyOrgAdmin()
	if err != nil {
		return m, err
	}
	return m, c.s.adminGrant(c.s.st.DB, m, perm)
}

// errRoleRefuses is adminGrant's answer to an administrator whose roles do
// not grant the permission asked for.
var errRoleRefuses = errf(http.StatusForbidden, codeNotAllowed, "Your administrator role does not allow this")

// adminGrant checks that the roles of m, an administrator, grant perm. It is
// the one place where roles are checked: requireOrgAdminFor refuses with its
// answer, and orgAdminMay turns it into a yes or no.
func (s *Server) adminGrant(q querier, m orgMembership, perm string) error {
	ok, err := memberGrants(q, m.memberID, perm)
	if err != nil {
		return err
	}
	if !ok {
		return errRoleRefuses
	}
	// A permission that works through the organization key is refused to
	// an administrator who has not been given it yet (such as one the
	// realm just made): they could otherwise replace or delete members'
	// keys without being able to read them.
	if permNeedsOrgKey(perm) {
		var state int
		if err := q.QueryRow(`SELECT org_key_state FROM org_members WHERE id=?`, m.memberID).Scan(&state); err != nil {
			return err
		}
		if state == orgKeyMissing || state == orgKeyPending {
			return errf(http.StatusForbidden, codeNotAllowed, "You need the organization key for this. An administrator who has it can grant it to you.")
		}
	}
	return nil
}

// isAdmin reports whether m is an enabled administrator of its
// organization, whatever their roles.
func (m orgMembership) isAdmin() bool {
	return m.role == memberRoleAdmin && m.state != memberStateDisabled
}

// orgAdminMay reports whether the caller, whose membership is m, is an
// enabled administrator (not a guest) whose roles grant perm: what
// requireOrgAdminFor admits. It is for routes that answer differently,
// rather than refuse, when the caller may not see everything, such as a
// member list that shows a plain member only themselves.
func (c *ctx) orgAdminMay(q querier, m orgMembership, perm string) (bool, error) {
	if !m.isAdmin() {
		return false, nil
	}
	// notGuest, but on q: inside a transaction c.db() would wait for a
	// second connection.
	if g, err := guestHost(q, c.userID); err != nil || g != "" {
		return false, err
	}
	err := c.s.adminGrant(q, m, perm)
	var e *apiError
	if errors.As(err, &e) && e.Status == http.StatusForbidden {
		return false, nil
	}
	return err == nil, err
}

func permNeedsOrgKey(perm string) bool {
	for _, p := range permissionCatalog {
		if p.name == perm {
			return p.flags&permRequiresOrgKey != 0
		}
	}
	return false
}

// memberGrants reports whether a member's roles grant perm; the Owner role
// grants everything, and permOwner is granted by the Owner role alone.
func memberGrants(q querier, memberID, perm string) (bool, error) {
	roles, err := memberRoles(q, memberID)
	if err != nil {
		return false, err
	}
	if _, ok := roles[roleOwner]; ok {
		return true, nil
	}
	if perm == permOwner {
		return false, nil
	}
	for id := range roles {
		r, _ := findRole(id)
		for _, p := range r.permissions {
			if p == perm {
				return true, nil
			}
		}
	}
	return false, nil
}

// requireAnyOrgAdmin admits an enabled administrator, whatever their roles.
func (c *ctx) requireAnyOrgAdmin() (orgMembership, error) {
	if !c.s.planEnabled() {
		return orgMembership{}, errf(http.StatusUnprocessableEntity, codeNotAllowed, "Multi-user support is not enabled on this server")
	}
	m, err := c.s.orgOf(c.db(), c.userID)
	if err != nil {
		return m, err
	}
	if !m.isAdmin() {
		return m, errf(http.StatusForbidden, codeNotAllowed, "Only organization administrators can do this")
	}
	if err := c.notGuest(); err != nil {
		return m, err
	}
	return m, nil
}

func (s *Server) organizationRoutes() {
	s.handle("GET /core/v4/organizations", true, s.getOrganization)
	s.handle("PUT /core/v4/organizations/name", true, s.setOrganizationName)
	s.handle("GET /core/v4/organizations/settings", true, s.getOrganizationSettings)
	s.handle("PUT /core/v4/organizations/settings", true, s.putOrganizationSettings)
	s.handle("GET /core/v4/organizations/keys", true, s.getOrganizationKeys)
	s.handle("GET /core/v4/organizations/keys/signature", true, s.getOrganizationIdentity)
	// Single sign-on is not offered: no identity providers, and no service
	// provider details. The Account app loads both for every paid account
	// before Users and addresses renders.
	s.handle("GET /core/v4/saml/configs", true, func(c *ctx) (J, error) {
		return J{"Configs": []J{}}, nil
	})
	s.handle("GET /core/v4/saml/sp/info", true, func(c *ctx) (J, error) {
		return J{"EntityID": "", "CallbackURL": ""}, nil
	})
	s.orgAdminRoutes()
	s.orgOverviewRoutes()
	s.orgLinkRoutes()
	s.guestRoutes()
	s.orgRoleRoutes()
	s.orgDeviceApprovalRoutes()
	s.memberRoutes()
}

// getOrganizationKeys returns the organization key as stored, with the
// caller's own copy of its token when they hold one.
func (s *Server) getOrganizationKeys(c *ctx) (J, error) {
	if !s.planEnabled() {
		return nil, errNotFound
	}
	m, err := s.orgOf(c.db(), c.userID)
	if err != nil {
		return nil, err
	}
	var pk, token, sig, fpSig, fpAddr sql.NullString
	var passwordless int
	if err := c.db().QueryRow(`SELECT private_key, token, signature, passwordless, fingerprint_signature, fingerprint_signature_address
		FROM organizations WHERE id=?`, m.id).Scan(&pk, &token, &sig, &passwordless, &fpSig, &fpAddr); err != nil {
		return nil, err
	}
	if !pk.Valid {
		return nil, errNotFound
	}
	out := J{
		"PublicKey": nil, "Passwordless": passwordless == 1,
		"FingerprintSignature": nullStr(fpSig), "FingerprintSignatureAddress": nullStr(fpAddr),
	}
	if pub, err := armoredPublicKey(pk.String); err == nil {
		out["PublicKey"] = pub
	}
	if !m.isAdmin() {
		return out, nil
	}
	out["PrivateKey"] = pk.String
	if passwordless == 0 {
		out["AccessToOrgKey"] = orgKeyActive
		return out, nil
	}
	// The creating admin's token is stored on the organization; every other
	// admin has their own copy, encrypted to one of their addresses.
	var mToken, mSig, mSigAddr, mEncAddr sql.NullString
	var state int
	if err := c.db().QueryRow(`SELECT org_key_token, org_key_signature, org_key_signature_address_id, org_key_encryption_address_id, org_key_state
		FROM org_members WHERE id=?`, m.memberID).Scan(&mToken, &mSig, &mSigAddr, &mEncAddr, &state); err != nil {
		return nil, err
	}
	out["AccessToOrgKey"] = state
	switch {
	case mToken.Valid:
		out["Token"], out["Signature"] = mToken.String, mSig.String
		out["SignatureAddress"] = nullStr(mSigAddr)
		out["EncryptionAddressID"] = nullStr(mEncAddr)
	case state == orgKeyActive:
		out["Token"], out["Signature"] = token.String, sig.String
	}
	return out, nil
}

// getOrganizationIdentity returns the organization's public key and the
// fingerprint signature an admin made for it.
func (s *Server) getOrganizationIdentity(c *ctx) (J, error) {
	if !s.planEnabled() {
		return nil, errNotFound
	}
	m, err := s.orgOf(c.db(), c.userID)
	if err != nil {
		return nil, err
	}
	var pk, fpSig, fpAddr sql.NullString
	if err := c.db().QueryRow(`SELECT private_key, fingerprint_signature, fingerprint_signature_address FROM organizations WHERE id=?`, m.id).
		Scan(&pk, &fpSig, &fpAddr); err != nil {
		return nil, err
	}
	if !pk.Valid {
		return nil, errNotFound
	}
	pub, err := armoredPublicKey(pk.String)
	if err != nil {
		return nil, err
	}
	return J{"PublicKey": pub, "FingerprintSignature": nullStr(fpSig), "FingerprintSignatureAddress": nullStr(fpAddr)}, nil
}

// armoredPublicKey returns the public part of a locked private key.
func armoredPublicKey(armored string) (string, error) {
	k, err := crypto.NewKeyFromArmored(armored)
	if err != nil {
		return "", errBadInput
	}
	return k.GetArmoredPublicKey()
}

// organizationJSON is the Organization object of core/v4/organizations and
// of core events.
func (s *Server) organizationJSON(q querier, userID string) (J, error) {
	m, err := s.orgOf(q, userID)
	if err != nil {
		return nil, err
	}
	p, err := s.orgPlan(q, m.id)
	if err != nil {
		return nil, err
	}
	var name string
	var hasKey int
	if err := q.QueryRow(`SELECT name, private_key IS NOT NULL FROM organizations WHERE id=?`, m.id).Scan(&name, &hasKey); err != nil {
		return nil, err
	}
	// The Account app offers a user the storage the pool has left
	// (MaxSpace - AssignedSpace), so this is what checkOrgCapacity counts.
	members, assigned, err := orgAssignedSpace(q, m.id, noMember)
	if err != nil {
		return nil, err
	}
	var addresses int64
	if err := q.QueryRow(`SELECT COUNT(*) FROM addresses a JOIN org_members m ON m.user_id=a.user_id WHERE m.org_id=?`, m.id).Scan(&addresses); err != nil {
		return nil, err
	}
	used, err := s.orgUsedSpace(q, m.id)
	if err != nil {
		return nil, err
	}
	twoFA, twoFAGrace := s.orgTwoFactorJSON(m.id)
	return J{
		"ID": m.id, "Name": name, "DisplayName": name, "PlanName": p.Name, "VPNPlanName": nil,
		"TwoFactorRequired": twoFA, "TwoFactorGracePeriod": twoFAGrace, "Theme": nil, "ToMigrate": 0, "BrokenSKL": 0, "Email": nil,
		"MaxDomains": planMaxDomains, "MaxAddresses": planMaxAddresses, "MaxCalendars": planMaxCalendars,
		"MaxSpace": p.OrgMaxSpace, "MaxMembers": p.MaxMembers, "MaxAI": 0,
		// No VPN here: 0 keeps the Users page from listing VPN connections.
		"MaxVPN":  0,
		"MaxLumo": 0, "MaxMeet": 0, "MaxWallets": 0, "MaxSubWallets": 0, "MaxDedicatedIPs": 0,
		"UsedDomains": 1, "UsedAddresses": addresses, "UsedCalendars": 0, "UsedSpace": used, "UsedMembers": members,
		"UsedAI": 0, "UsedLumo": 0, "UsedMeet": 0, "UsedVPN": 0, "AssignedSpace": assigned,
		"IsScimEnabled": false, "Features": 0, "Flags": 0,
		// RequiresKey: members' keys are kept readable to admins through the
		// organization key, which the admin sets up when enabling multi-user.
		"RequiresKey": 1, "RequiresDomain": 0, "HasKeys": hasKey, "InvitationsRemaining": 0,
		"CreateTime": m.created, "LoyaltyCounter": 0, "LoyaltyIncrementTime": 0,
		"BonusDomains": 0, "BonusAddresses": 0, "BonusSpace": 0, "BonusMembers": 0, "BonusVPN": 0,
		"Permissions": 0, "State": 1, "IsBusiness": true, "PlanFlags": productAll, "IsSubsidiary": false,
	}, nil
}

// orgUsedSpace is the storage used by all members of an organization.
func (s *Server) orgUsedSpace(q querier, orgID string) (int64, error) {
	var n int64
	err := q.QueryRow(`SELECT COALESCE(SUM(b.size),0) FROM blocks b JOIN volumes v ON v.id=b.volume_id
		JOIN org_members m ON m.user_id=v.user_id WHERE m.org_id=? AND b.uploaded=1`, orgID).Scan(&n)
	return n, err
}

func (s *Server) getOrganization(c *ctx) (J, error) {
	if !s.planEnabled() {
		return s.singleUserOrganization(c)
	}
	o, err := s.organizationJSON(c.db(), c.userID)
	if err != nil {
		return nil, err
	}
	return J{"Organization": o}, nil
}

// singleUserOrganization describes the "organization" of a plain account
// when plans are off: no members, domains or organization keys.
func (s *Server) singleUserOrganization(c *ctx) (J, error) {
	var maxSpace int64
	if err := c.db().QueryRow(`SELECT max_space FROM users WHERE id=?`, c.userID).Scan(&maxSpace); err != nil {
		return nil, err
	}
	used, err := s.usedSpace(c.db(), c.userID)
	if err != nil {
		return nil, err
	}
	return J{"Organization": J{
		"Name": "", "DisplayName": "", "PlanName": nil, "TwoFactorGracePeriod": nil, "Theme": nil, "Email": nil,
		"MaxDomains": 0, "MaxAddresses": 1, "MaxSpace": maxSpace, "MaxMembers": 1, "MaxVPN": 0, "MaxCalendars": 0,
		"Features": 0, "Flags": 0, "UsedDomains": 0, "UsedAddresses": 1, "UsedSpace": used, "AssignedSpace": maxSpace,
		"UsedMembers": 1, "UsedVPN": 0, "UsedCalendars": 0, "HasKeys": 0, "ToMigrate": 0,
	}}, nil
}

func (s *Server) setOrganizationName(c *ctx) (J, error) {
	var req struct{ Name string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || utf8.RuneCountInString(name) > maxOrgNameLength {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid organization name")
	}
	m, err := c.requireOrgAdmin()
	if err != nil {
		return nil, err
	}
	if _, err := c.db().Exec(`UPDATE organizations SET name=? WHERE id=?`, name, m.id); err != nil {
		return nil, err
	}
	if err := s.notifyOrg(c.db(), m.id); err != nil {
		return nil, err
	}
	return s.getOrganization(c)
}

// orgSettingKeys are the organization settings a client may change, with
// their defaults.
var orgSettingDefaults = J{
	"ShowName": false, "ShowScribeWritingAssistant": true, "VideoConferencingEnabled": false,
	"MailCategoryViewEnabled": true, "SSOBackupPasswordDisabled": false, "PersonalAccessTokenCreationDisabled": false,
	"PasswordReminderEnforced": false, "LumoApiEnabled": false, "ImpersonationDisabledForPasswordChange": false,
	"AdminOptionalForPasswordChange": false,
	// An administrator may not add an outside address (one on no domain the
	// server or the organization vouches for) to their own account, so no
	// one claims someone else's mail address and the shares sent to it.
	// Admins still add such addresses for other members.
	"SelfOutsideAddressesDisabled": true,
	// Ours: lock members out, rather than let them set up a second factor,
	// once the two-factor requirement's grace period is over
	// (org_2fa_enforce.go).
	"TwoFactorLockout": false,
	// Ours: members may not reset a forgotten password with a code sent by
	// email or text message (account_reset_email.go); the recovery phrase
	// still works. Unset, it is on for a real organization (one with a key
	// or more than one member) and off for an account's own one
	// (resetByCodeDisabled).
	"PasswordResetByCodeDisabled": false,
}

func (s *Server) orgSettings(orgID string) (J, error) {
	var raw string
	var logoID sql.NullString
	var auditDays int64
	if err := s.st.DB.QueryRow(`SELECT settings, logo_id, audit_retention_days FROM organizations WHERE id=?`, orgID).Scan(&raw, &logoID, &auditDays); err != nil {
		return nil, err
	}
	stored := J{}
	json.Unmarshal([]byte(raw), &stored)
	out := J{
		"LogoID": nil, "AllowedProducts": []string{"All"}, "InvoiceEmail": nil, "InvoiceEmailState": 0,
		"PasswordPolicies": []passwordPolicySetting{}, "HighSecurity": 0,
		// The audit log is always kept (org_events.go): the Activity monitor
		// shows it without asking to be switched on.
		"LogAuth": 1, "OrganizationPolicy": J{"Enforced": 1},
		// How long it is kept (retention.go): the organization's choice in
		// days (0 the server's, -1 forever) and the server's, in days.
		"AuditRetentionDays": auditDays, "ServerAuditRetentionDays": s.serverAuditRetentionDays(),
	}
	if logoID.Valid {
		out["LogoID"] = logoID.String
	}
	for k, v := range orgSettingDefaults {
		out[k] = v
		if sv, ok := stored[k]; ok {
			out[k] = sv
		}
	}
	withOthers, err := orgWithOthers(s.st.DB, orgID)
	if err != nil {
		return nil, err
	}
	out["PasswordResetByCodeDisabled"] = resetByCodeDisabled(stored, withOthers)
	// Read by the Security page (web/org-policies): whether this server
	// offers reset by email or text message at all, and the grace period
	// for two-factor set up, the organization's own in days (-1 for the
	// server's) and the server's.
	out["VDResetByCodeAvailable"] = s.emailResetEnabled() || s.smsResetEnabled()
	out["TwoFactorGraceDays"] = int64(-1)
	if d, ok := stored["_TwoFactorGraceDays"].(float64); ok && d >= 0 {
		out["TwoFactorGraceDays"] = int64(d)
	}
	out["ServerTwoFactorGraceDays"] = int64(s.twoFactorGrace() / (24 * time.Hour))
	if p := storedPasswordPolicies(stored); p != nil {
		out["PasswordPolicies"] = p
	}
	return out, nil
}

// orgWithOthers says whether an organization is more than an account's own one:
// it has a key, or more than one member (every account owns a solo one).
func orgWithOthers(q querier, orgID string) (bool, error) {
	var n int
	err := q.QueryRow(`SELECT COUNT(*) FROM organizations o WHERE o.id=?
		AND (COALESCE(o.private_key,'')<>'' OR (SELECT COUNT(*) FROM org_members x WHERE x.org_id=o.id)>1)`, orgID).Scan(&n)
	return n > 0, err
}

// resetByCodeDisabled is an organization's PasswordResetByCodeDisabled: its
// own choice, or else on for a real organization, so that businesses opt in
// to a mailbox or phone being a way into their members' accounts.
func resetByCodeDisabled(stored map[string]any, withOthers bool) bool {
	if v, ok := stored["PasswordResetByCodeDisabled"].(bool); ok {
		return v
	}
	return withOthers
}

// orgSettingOn reads one of an organization's switches (orgSettingDefaults).
func (s *Server) orgSettingOn(orgID, key string) (bool, error) {
	all, err := s.orgSettings(orgID)
	if err != nil {
		return false, err
	}
	on, _ := all[key].(bool)
	return on, nil
}

func (s *Server) getOrganizationSettings(c *ctx) (J, error) {
	if !s.planEnabled() {
		return J{"LogoID": nil, "AllowedProducts": []string{}}, nil
	}
	m, err := s.orgOf(c.db(), c.userID)
	if err != nil {
		return nil, err
	}
	return s.orgSettings(m.id)
}

func (s *Server) putOrganizationSettings(c *ctx) (J, error) {
	var req map[string]any
	if err := c.body(&req); err != nil {
		return nil, err
	}
	// The password rules and check-ins are security policy, which a Security
	// Admin may change too; every other setting is the Owner's.
	perm := "account.security_policy.update"
	for k := range req {
		if k != orgPasswordPoliciesKey && k != "PasswordReminderEnforced" {
			perm = permOwner
		}
	}
	m, err := c.requireOrgAdminFor(perm)
	if err != nil {
		return nil, err
	}
	var policies []passwordPolicySetting
	if v, ok := req[orgPasswordPoliciesKey]; ok {
		if policies, err = parsePasswordPolicies(v); err != nil {
			return nil, err
		}
	}
	// Read before the transaction, as it reads through s.st.DB.
	passwordScope := s.hasPasswordScope(c)
	if on, _ := req["TwoFactorLockout"].(bool); on {
		if err := s.checkTwoFactorLockout(c, on); err != nil {
			return nil, err
		}
	}
	// The organization's lock, as every other writer of its settings takes,
	// so a reminder's stamp written meanwhile is not lost.
	err = s.st.TxContext(store.WithLocks(c.Context(), "org:"+m.id), func(tx *sql.Tx) error {
		var raw string
		if err := tx.QueryRow(`SELECT settings FROM organizations WHERE id=?`, m.id).Scan(&raw); err != nil {
			return err
		}
		stored := J{}
		if err := json.Unmarshal([]byte(raw), &stored); err != nil {
			return fmt.Errorf("organization %s settings: %w", m.id, err)
		}
		if policies != nil {
			if weakerPasswordPolicies(storedPasswordPolicies(stored), policies) && !passwordScope {
				return errNeedPassword()
			}
			stored[orgPasswordPoliciesKey] = policies
		}
		for k, v := range req {
			if _, known := orgSettingDefaults[k]; !known {
				continue
			}
			b, ok := v.(bool)
			if !ok {
				return errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid value for "+k)
			}
			// Turning a protection off asks for the password again.
			if (k == "SelfOutsideAddressesDisabled" || k == "PasswordResetByCodeDisabled") && !b && !passwordScope {
				return errNeedPassword()
			}
			// So does no longer enforcing password check-ins.
			if was, _ := stored[k].(bool); k == "PasswordReminderEnforced" && was && !b && !passwordScope {
				return errNeedPassword()
			}
			stored[k] = b
		}
		out, _ := json.Marshal(stored)
		if _, err := tx.Exec(`UPDATE organizations SET settings=? WHERE id=?`, string(out), m.id); err != nil {
			return err
		}
		// Reset by code: in the audit log by name, and turning it off voids
		// the codes already sent, so turning it on again doesn't revive them.
		if off, ok := req["PasswordResetByCodeDisabled"].(bool); ok {
			if off {
				if _, err := tx.Exec(`DELETE FROM password_reset_codes WHERE user_id IN (SELECT user_id FROM org_members WHERE org_id=?)`, m.id); err != nil {
					return err
				}
			}
			action := "organization.password_reset_by_code_on"
			if off {
				action = "organization.password_reset_by_code_off"
			}
			if err := appendAuditTx(tx, auditRecord{tenant: m.id, user: c.userID, session: c.uid, action: action,
				ip: s.clientIP(c.r), requestID: obs.RequestID(c.Context())}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.orgSettings(m.id)
}

// notifyOrg records an organization event for every member of an
// organization, so that their clients reload it.
func (s *Server) notifyOrg(q querier, orgID string) error {
	rows, err := q.Query(`SELECT user_id FROM org_members WHERE org_id=? AND user_id IS NOT NULL`, orgID)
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
		if err := addUserEvent(q, u, userEventOrg); err != nil {
			return err
		}
	}
	return nil
}
