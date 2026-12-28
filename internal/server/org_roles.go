package server

import (
	"database/sql"
	"net/http"
	"sort"
	"strconv"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Organization roles (permissions/v1), the role model the Account app's
// "Edit user" dialog uses: a member holds roles, and the predefined Owner
// role ("Organization Admin" in the app) is the same thing as the member's
// admin role (Member.Role 2). The app adds or removes Owner here and then
// promotes or demotes with PUT core/v4/members/{id}/role, which carries the
// organization key token; the two stay in step:
//
//   - an admin without a stored role that needs the organization key holds
//     Owner implicitly (accounts from before roles existed, and admins made
//     by clients that only use core/v4/members/{id}/role);
//   - removing the last role that needs the organization key demotes the
//     member, and PUT .../role with Role 1 removes those roles;
//   - PUT .../role with Role 2 adds Owner when no such role is held.
//
// Only the three predefined roles exist: custom roles are not offered.

const (
	roleOwner         = "predefined-owner"
	roleUserAdmin     = "predefined-user-admin"
	roleSecurityAdmin = "predefined-security-admin"

	permRequiresOrgKey = 1 << 0
)

type orgRole struct {
	id, name    string
	description string
	orgKey      bool // holders need the organization key
	permissions []string
}

// permissionCatalog is every permission the app knows on the server side
// (packages/shared/lib/interfaces/UserPermission.ts), with its flags.
var permissionCatalog = []struct {
	name  string
	flags int
}{
	{"account.user.create", permRequiresOrgKey}, {"account.user.read", 0}, {"account.user.update", permRequiresOrgKey},
	{"account.user.delete", permRequiresOrgKey}, {"account.user.approve_password_reset", permRequiresOrgKey},
	{"account.group.create", 0}, {"account.group.read", 0}, {"account.group.update", 0}, {"account.group.delete", 0},
	{"account.security_policy.create", 0}, {"account.security_policy.read", 0}, {"account.security_policy.update", 0}, {"account.security_policy.delete", 0},
	{"account.data_retention.create", 0}, {"account.data_retention.read", 0}, {"account.data_retention.update", 0}, {"account.data_retention.delete", 0},
	{"account.sso_config.create", 0}, {"account.sso_config.read", 0}, {"account.sso_config.update", 0}, {"account.sso_config.delete", 0},
	{"account.activity_log.read", 0}, {"account.activity_log.export", 0},
	{"account.domain.create", 0}, {"account.domain.read", 0}, {"account.domain.update", 0}, {"account.domain.delete", 0},
	{"account.gateway.create", 0}, {"account.gateway.read", 0}, {"account.gateway.update", 0}, {"account.gateway.delete", 0},
	{"account.shared_server.read", 0}, {"account.shared_server.update", 0},
	{"account.service_account.create", 0}, {"account.service_account.read", 0}, {"account.service_account.update", 0}, {"account.service_account.delete", 0},
	{"account.role.read", 0}, {"account.role.assign", 0},
}

func permissionsWithPrefix(prefixes ...string) []string {
	var out []string
	for _, p := range permissionCatalog {
		for _, pre := range prefixes {
			if len(p.name) >= len(pre) && p.name[:len(pre)] == pre {
				out = append(out, p.name)
				break
			}
		}
	}
	return out
}

var predefinedRoles = func() []orgRole {
	all := permissionsWithPrefix("account.")
	return []orgRole{
		{id: roleOwner, name: "Owner", description: "Full control of the organization", orgKey: true, permissions: all},
		{id: roleUserAdmin, name: "User Admin", description: "Manages users and groups", orgKey: true,
			permissions: permissionsWithPrefix("account.user.", "account.group.", "account.domain.read")},
		{id: roleSecurityAdmin, name: "Security Admin", description: "Manages security policies and sign-in",
			permissions: permissionsWithPrefix("account.security_policy.", "account.sso_config.", "account.activity_log.", "account.data_retention.")},
	}
}()

func findRole(id string) (orgRole, bool) {
	for _, r := range predefinedRoles {
		if r.id == id {
			return r, true
		}
	}
	return orgRole{}, false
}

func (r orgRole) json(created int64) J {
	return J{
		"OrganizationRoleID": r.id, "OrganizationID": nil, "Type": "predefined", "Name": r.name,
		"Description": r.description, "Flags": 0, "CreateTime": created, "UpdateTime": created,
	}
}

func (s *Server) orgRoleRoutes() {
	s.handle("GET /permissions/v1/roles", true, s.listOrgRoles)
	s.handle("GET /permissions/v1/roles/details", true, s.orgRoleDetails)
	s.handle("GET /permissions/v1/catalog", true, s.permissionCatalogRoute)
	s.handle("GET /permissions/v1/me", true, s.ownPermissions)
	s.handle("GET /permissions/v1/members/{id}/roles", true, s.getMemberRoles)
	s.handle("PUT /permissions/v1/members/{id}/roles", true, s.updateMemberRoles)
	s.handle("POST /permissions/v1/members/roles", true, s.getMembersRoles)
}

// storedRoles are the roles stored for a member.
func storedRoles(q querier, memberID string) (map[string]int64, error) {
	rows, err := q.Query(`SELECT role_id, created FROM org_role_assignments WHERE member_id=?`, memberID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var id string
		var created int64
		if err := rows.Scan(&id, &created); err != nil {
			return nil, err
		}
		out[id] = created
	}
	return out, rows.Err()
}

func holdsOrgKeyRole(roles map[string]int64) bool {
	for id := range roles {
		if r, ok := findRole(id); ok && r.orgKey {
			return true
		}
	}
	return false
}

// memberRoles are a member's roles, with Owner implied for admins that hold
// no stored role at all (as before roles existed). An admin who holds only
// narrower roles holds those alone, never Owner.
func memberRoles(q querier, memberID string) (map[string]int64, error) {
	roles, err := storedRoles(q, memberID)
	if err != nil {
		return nil, err
	}
	var role int
	var created int64
	if err := q.QueryRow(`SELECT role, created FROM org_members WHERE id=?`, memberID).Scan(&role, &created); err != nil {
		return nil, err
	}
	if role == memberRoleAdmin && len(roles) == 0 {
		roles[roleOwner] = created
	}
	return roles, nil
}

func (s *Server) roleAssignmentsJSON(q querier, orgID, memberID string) ([]J, bool, error) {
	roles, err := memberRoles(q, memberID)
	if err != nil {
		return nil, false, err
	}
	var orgCreated int64
	q.QueryRow(`SELECT created FROM organizations WHERE id=?`, orgID).Scan(&orgCreated)
	out := []J{}
	for _, r := range predefinedRoles {
		at, ok := roles[r.id]
		if !ok {
			continue
		}
		out = append(out, J{
			"OrganizationID": orgID, "AssignmentTime": at, "Role": r.json(orgCreated),
			"Source": "user", "SourceID": memberID, "SourceGroupName": nil,
		})
	}
	// A member holding a role that needs the organization key, without
	// being an admin with access to it, still has to be promoted.
	var role, keyState int
	q.QueryRow(`SELECT role, org_key_state FROM org_members WHERE id=?`, memberID).Scan(&role, &keyState)
	needsPromotion := holdsOrgKeyRole(roles) && (role != memberRoleAdmin || keyState == orgKeyMissing)
	return out, needsPromotion, nil
}

func (s *Server) listOrgRoles(c *ctx) (J, error) {
	org, err := c.requireOrgAdminFor("account.user.read")
	if err != nil {
		return nil, err
	}
	out := []J{}
	for _, r := range predefinedRoles {
		out = append(out, r.json(org.created))
	}
	return J{"Roles": out}, nil
}

func (s *Server) orgRoleDetails(c *ctx) (J, error) {
	org, err := c.requireOrgAdminFor("account.user.read")
	if err != nil {
		return nil, err
	}
	counts := map[string]int{}
	rows, err := c.db().Query(`SELECT id FROM org_members WHERE org_id=? AND user_id IS NOT NULL`, org.id)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, id := range ids {
		roles, err := memberRoles(c.db(), id)
		if err != nil {
			return nil, err
		}
		for r := range roles {
			counts[r]++
		}
	}
	all := []J{}
	for _, r := range predefinedRoles {
		all = append(all, J{"Role": r.json(org.created), "AssignmentUserCount": counts[r.id], "AssignmentGroupCount": 0, "Permissions": r.permissions})
	}
	page, _ := strconv.Atoi(c.r.URL.Query().Get("Page"))
	size, err := strconv.Atoi(c.r.URL.Query().Get("PageSize"))
	if err != nil || size <= 0 || size > 150 {
		size = 150
	}
	start := min(max(page, 0)*size, len(all))
	return J{"RoleDetails": all[start:min(start+size, len(all))], "Total": len(all)}, nil
}

func (s *Server) permissionCatalogRoute(c *ctx) (J, error) {
	if _, err := c.requireOrgAdminFor("account.user.read"); err != nil {
		return nil, err
	}
	out := []J{}
	for _, p := range permissionCatalog {
		out = append(out, J{"Permission": p.name, "PermissionFlags": p.flags})
	}
	return J{"Catalog": out}, nil
}

// ownPermissions are the caller's roles and the permissions they grant.
func (s *Server) ownPermissions(c *ctx) (J, error) {
	if !s.planEnabled() {
		return J{"Roles": []J{}, "Permissions": []string{}, "ShowAdminRolesUI": false}, nil
	}
	m, err := s.orgOf(c.db(), c.userID)
	if err != nil {
		return nil, err
	}
	held, err := memberRoles(c.db(), m.memberID)
	if err != nil {
		return nil, err
	}
	roles := []J{}
	perms := map[string]bool{}
	for _, r := range predefinedRoles {
		if _, ok := held[r.id]; ok {
			roles = append(roles, r.json(m.created))
			for _, p := range r.permissions {
				perms[p] = true
			}
		}
	}
	list := make([]string, 0, len(perms))
	for p := range perms {
		list = append(list, p)
	}
	sort.Strings(list)
	return J{"Roles": roles, "Permissions": list, "ShowAdminRolesUI": m.role == memberRoleAdmin}, nil
}

func (s *Server) getMemberRoles(c *ctx) (J, error) {
	org, r, err := c.memberOf(c.r.PathValue("id"), false)
	if err != nil {
		return nil, err
	}
	list, promote, err := s.roleAssignmentsJSON(c.db(), org.id, r.id)
	if err != nil {
		return nil, err
	}
	return J{"RoleAssignments": list, "RequiresOrgKeyPromotion": promote}, nil
}

func (s *Server) getMembersRoles(c *ctx) (J, error) {
	var req struct{ MemberIDs []string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	org, err := c.requireOrgAdminFor("account.user.read")
	if err != nil {
		return nil, err
	}
	if len(req.MemberIDs) > 1000 {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Too many members")
	}
	out := []J{}
	for _, id := range req.MemberIDs {
		var n int
		c.db().QueryRow(`SELECT COUNT(*) FROM org_members WHERE id=? AND org_id=?`, id, org.id).Scan(&n)
		if n == 0 {
			continue
		}
		list, promote, err := s.roleAssignmentsJSON(c.db(), org.id, id)
		if err != nil {
			return nil, err
		}
		out = append(out, J{"MemberID": id, "RoleAssignments": list, "RequiresOrgKeyPromotion": promote,
			"RequiresOrgKeyDemotion": false, "HasScheduledOrgKeyDemotion": false})
	}
	return J{"Members": out}, nil
}

// updateMemberRoles adds and removes a member's roles. Removing the last
// role that needs the organization key demotes the member.
func (s *Server) updateMemberRoles(c *ctx) (J, error) {
	var req struct {
		Add, Remove []string
		srpProof
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	// Granting roles could grant the Owner role, so only an Owner assigns.
	if _, err := c.requireOrgAdminFor("account.role.assign"); err != nil {
		return nil, err
	}
	org, r, err := c.memberOf(c.r.PathValue("id"), true)
	if err != nil {
		return nil, err
	}
	for _, id := range append(append([]string{}, req.Add...), req.Remove...) {
		if _, ok := findRole(id); !ok {
			return nil, errf(http.StatusUnprocessableEntity, codeNotExists, "Role not found")
		}
	}
	// After a 9101 the app sends the same request again with the password
	// proof in the body, which grants the password scope (and is checked
	// before the transaction, as it writes the session).
	proved := false
	if req.ClientProof != "" {
		if err := c.requirePasswordScope(req.srpProof); err != nil {
			return nil, err
		}
		proved = true
	}
	if !r.userID.Valid {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "The user has not joined yet")
	}
	if byIdP, err := adminByRealm(c.db(), r.id); err != nil {
		return nil, err
	} else if byIdP {
		return nil, errRealmManaged
	}
	// Read before the transaction: a read through c.db() inside it would
	// need a second connection.
	passwordScope := s.hasPasswordScope(c)
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		held, err := memberRoles(tx, r.id)
		if err != nil {
			return err
		}
		// Make an implied Owner explicit before changing anything.
		if _, ok := held[roleOwner]; ok {
			if _, err := tx.Exec(`INSERT INTO org_role_assignments(member_id, role_id, created) VALUES(?,?,?) ON CONFLICT DO NOTHING`, r.id, roleOwner, held[roleOwner]); err != nil {
				return err
			}
		}
		for _, id := range req.Remove {
			if id == roleOwner && (r.owner || r.id == org.memberID) {
				return errf(http.StatusUnprocessableEntity, codeNotAllowed, "You cannot remove the Owner role from yourself or the organization's owner")
			}
			if _, err := tx.Exec(`DELETE FROM org_role_assignments WHERE member_id=? AND role_id=?`, r.id, id); err != nil {
				return err
			}
		}
		for _, id := range req.Add {
			if _, err := tx.Exec(`INSERT INTO org_role_assignments(member_id, role_id, created) VALUES(?,?,?) ON CONFLICT DO NOTHING`, r.id, id, store.Now()); err != nil {
				return err
			}
		}
		stored, err := storedRoles(tx, r.id)
		if err != nil {
			return err
		}
		// Without the Owner role they may no longer sign in as members.
		if owner, err := memberGrants(tx, r.id, permOwner); err != nil {
			return err
		} else if !owner {
			if err := endSessionsOpenedAsMembers(tx, r.userID.String); err != nil {
				return err
			}
		}
		if r.role == memberRoleAdmin && !holdsOrgKeyRole(stored) {
			if !proved && !passwordScope {
				return errNeedPassword()
			}
			if err := handOverHeldVolumes(c.Context(), tx, org.id, r.userID.String); err != nil {
				return err
			}
			if err := demoteMember(tx, r.id); err != nil {
				return err
			}
			if err := addUserEvent(tx, r.userID.String, userEventUser); err != nil {
				return err
			}
		}
		return s.notifyOrg(tx, org.id)
	})
	if err != nil {
		return nil, err
	}
	list, promote, err := s.roleAssignmentsJSON(c.db(), org.id, r.id)
	if err != nil {
		return nil, err
	}
	return J{"RoleAssignments": list, "RequiresOrgKeyPromotion": promote}, nil
}

// adminByRealm reports whether the realm's role groups made the member an
// administrator (idp_realm_groups.go): their roles then change in the realm.
func adminByRealm(q querier, memberID string) (bool, error) {
	var by bool
	err := q.QueryRow(`SELECT admin_by_idp FROM org_members WHERE id=?`, memberID).Scan(&by)
	return by, err
}

// demoteMember makes an admin a plain member without the organization key.
func demoteMember(tx *sql.Tx, memberID string) error {
	var uid sql.NullString
	if err := tx.QueryRow(`SELECT user_id FROM org_members WHERE id=?`, memberID).Scan(&uid); err != nil {
		return err
	}
	if uid.Valid {
		if err := endSessionsOpenedAsMembers(tx, uid.String); err != nil {
			return err
		}
	}
	_, err := tx.Exec(`UPDATE org_members SET role=1, org_key_state=0, org_key_token=NULL, org_key_signature=NULL,
		org_key_signature_address_id=NULL, org_key_encryption_address_id=NULL WHERE id=?`, memberID)
	return err
}

// syncRolesWithAdmin keeps roles in step with PUT core/v4/members/{id}/role.
func syncRolesWithAdmin(tx *sql.Tx, memberID string, admin bool) error {
	if !admin {
		for _, r := range predefinedRoles {
			if r.orgKey {
				if _, err := tx.Exec(`DELETE FROM org_role_assignments WHERE member_id=? AND role_id=?`, memberID, r.id); err != nil {
					return err
				}
			}
		}
		return nil
	}
	stored, err := storedRoles(tx, memberID)
	if err != nil {
		return err
	}
	if holdsOrgKeyRole(stored) {
		return nil
	}
	_, err = tx.Exec(`INSERT INTO org_role_assignments(member_id, role_id, created) VALUES(?,?,?) ON CONFLICT DO NOTHING`, memberID, roleOwner, store.Now())
	return err
}
