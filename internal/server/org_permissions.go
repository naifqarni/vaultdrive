package server

import "net/http"

// Delegated administration (docs/org-roles.md).
//
// The Account app assigns three predefined roles (org_roles.go): Owner
// (everything), User Admin (users and groups) and Security Admin (security
// policies, sign-in, the audit log and data retention). The server holds
// administrators to them: each organization route asks for the permission
// it needs, and a route that names none is the Owner's. An administrator
// without a stored role holds Owner implicitly, as before, so existing
// organizations are unchanged until roles are assigned.
//
// Security Admin needs no organization key, so a member who is not an
// administrator (Member.Role 1) can hold it and use the security routes.

// Permissions the routes ask for, from permissionCatalog.
const (
	permUserRead       = "account.user.read"
	permUserCreate     = "account.user.create"
	permUserUpdate     = "account.user.update"
	permUserDelete     = "account.user.delete"
	permSecurityRead   = "account.security_policy.read"
	permSecurityUpdate = "account.security_policy.update"
	permSSORead        = "account.sso_config.read"
	permSSOUpdate      = "account.sso_config.update"
	permLogRead        = "account.activity_log.read"
	permLogExport      = "account.activity_log.export"
	permRetention      = "account.data_retention.update"
	permRoleAssign     = "account.role.assign"
)

var errRoleRefused = errf(http.StatusForbidden, codeNotAllowed,
	"Your administrator role does not allow this. Ask an owner of the organization")

// orgPermissions are the permissions a member holds through their roles,
// and whether one of them is Owner.
func (s *Server) orgPermissions(m orgMembership) (map[string]bool, bool, error) {
	held, err := s.memberRoles(s.st.DB, m.memberID)
	if err != nil {
		return nil, false, err
	}
	perms := map[string]bool{}
	for _, r := range predefinedRoles {
		if _, ok := held[r.id]; ok {
			for _, p := range r.permissions {
				perms[p] = true
			}
		}
	}
	_, owner := held[roleOwner]
	return perms, owner, nil
}

// requireOrgPermission is requireOrgAdmin for a route that a role other
// than Owner may use: the caller holds perm through one of their roles.
func (c *ctx) requireOrgPermission(perm string) (orgMembership, error) {
	return c.requireOrgRole(func(perms map[string]bool, _ bool) bool { return perms[perm] })
}

// requireOrgPermissionFor asks for read on a GET and for write otherwise.
func (c *ctx) requireOrgPermissionFor(read, write string) (orgMembership, error) {
	if c.r.Method == http.MethodGet {
		return c.requireOrgPermission(read)
	}
	return c.requireOrgPermission(write)
}

func (c *ctx) requireOrgRole(allowed func(map[string]bool, bool) bool) (orgMembership, error) {
	if !c.s.planEnabled() {
		return orgMembership{}, errf(http.StatusUnprocessableEntity, codeNotAllowed, "Multi-user support is not enabled on this server")
	}
	m, err := c.s.orgOf(c.s.st.DB, c.userID)
	if err != nil {
		return m, err
	}
	if err := c.notGuest(); err != nil {
		return m, err
	}
	perms, owner, err := c.s.orgPermissions(m)
	if err != nil {
		return m, err
	}
	if !allowed(perms, owner) {
		if m.role != memberRoleAdmin && len(perms) == 0 {
			return m, errf(http.StatusForbidden, codeNotAllowed, "Only organization administrators can do this")
		}
		return m, errRoleRefused
	}
	return m, nil
}
