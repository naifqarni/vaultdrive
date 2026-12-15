package server

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
)

// Administrators approving new devices (docs/admin.md, "Who can let a new
// browser in").
//
// A single sign-on member's new browser is let in by one of their own
// signed-in browsers, by their backup password, or by an administrator, who
// resets the member's keys through the organization key (auth_devices.go).
// That last way means that whoever controls the sign-in service could reset
// a member's password there, sign in as them, and have an administrator, or
// themselves once the realm makes them one, let their browser into the
// member's files. An organization can turn it off: then only the member's
// own browsers and backup password let a new browser in, and losing both
// means losing the files.
//
// Only an Owner chosen in Drive (or the organization's owner) changes it,
// never one the realm made, and turning it back on also needs the
// organization key, so that the realm alone can neither reopen it nor quietly
// close it on members who count on an administrator.

var errAdminDeviceApprovalOff = errf(http.StatusUnprocessableEntity, codeNotAllowed,
	"Your organization does not let administrators approve new devices. Use your backup password or one of your signed-in devices.")

// adminDeviceApproval reports whether administrators of orgID may let
// members' new devices in.
func adminDeviceApproval(q querier, orgID string) (bool, error) {
	var on bool
	err := q.QueryRow(`SELECT admin_device_approval FROM organizations WHERE id=?`, orgID).Scan(&on)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	return on, err
}

func (s *Server) orgDeviceApprovalRoutes() {
	s.handle("GET /core/v4/organizations/device-approval", true, s.getDeviceApproval)
	s.handle("PUT /core/v4/organizations/device-approval", true, s.putDeviceApproval)
}

func (s *Server) getDeviceApproval(c *ctx) (J, error) {
	m, err := c.requireOrgAdminFor("account.security_policy.read")
	if err != nil {
		return nil, err
	}
	on, err := adminDeviceApproval(c.db(), m.id)
	if err != nil {
		return nil, err
	}
	return J{"AdminApproval": boolInt(on)}, nil
}

func (s *Server) putDeviceApproval(c *ctx) (J, error) {
	var req struct{ AdminApproval *int }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.AdminApproval == nil || (*req.AdminApproval != 0 && *req.AdminApproval != 1) {
		return nil, errBadInput
	}
	on := *req.AdminApproval == 1
	m, err := c.requireOrgAdminFor(permOwner)
	if err != nil {
		return nil, err
	}
	// The realm can make Owners: someone it made cannot change this either
	// way, unless they are the organization's owner.
	var byIdP bool
	var keyState int
	if err := c.db().QueryRow(`SELECT admin_by_idp, org_key_state FROM org_members WHERE id=?`, m.memberID).Scan(&byIdP, &keyState); err != nil {
		return nil, err
	}
	if byIdP && !m.owner {
		return nil, errf(http.StatusForbidden, codeNotAllowed, "Only an Owner chosen in Drive can change who approves devices")
	}
	if on && keyState != orgKeyActive {
		return nil, errf(http.StatusForbidden, codeNotAllowed, "Only an administrator who holds the organization key can let administrators approve devices again")
	}
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE organizations SET admin_device_approval=? WHERE id=?`, boolInt(on), m.id); err != nil {
			return err
		}
		if !on {
			// Requests waiting for an administrator go back to the member.
			if _, err := tx.Exec(`UPDATE auth_devices SET state=? WHERE state=? AND user_id IN (SELECT user_id FROM org_members WHERE org_id=? AND user_id IS NOT NULL)`,
				authDevicePending, authDevicePendingAdmin, m.id); err != nil {
				return err
			}
		}
		return s.notifyOrg(tx, m.id)
	})
	if err != nil {
		return nil, err
	}
	s.auditEvent(c, m.id, "organization.admin_device_approval", "on="+strconv.FormatBool(on))
	return J{"AdminApproval": boolInt(on)}, nil
}
