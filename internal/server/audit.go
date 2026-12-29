package server

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Tenant-scoped audit log (docs/architecture.md, section 3a, point 6).
//
// Security-relevant actions are recorded in one place, after the handler
// succeeded, from this table of routes, so a handler cannot forget to: a
// route is audited by being listed here, and TestAuditActionsAreRoutes keeps
// the list in step with the router. Each event holds the tenant, the actor's
// user and session, the action, the route's path parameters (IDs, never
// names: those are encrypted), the client address and the request ID.
var auditActions = map[string]string{
	"POST /core/v4/auth":   "auth.login",
	"POST /auth/v4":        "auth.login",
	"DELETE /core/v4/auth": "auth.logout",
	"DELETE /auth/v4":      "auth.logout",
	"POST /auth/v4/2fa":    "auth.second_factor",

	"DELETE /auth/v4/sessions":                    "session.revoke_others",
	"DELETE /auth/v4/sessions/{uid}":              "session.revoke",
	"DELETE /members/{id}/sessions":               "member.revoke_sessions",
	"DELETE /members/{id}/sessions/{uid}":         "member.revoke_session",
	"DELETE /core/v4/members/{id}/sessions/{uid}": "member.revoke_session",
	"PUT /core/v4/organizations/session-policy":   "organization.session_policy",

	"DELETE /auth/v4/sessions/external/{token}":                 "session.limit_sign_out_others",
	"DELETE /auth/v4/sessions/external/{token}/{id}":            "session.limit_sign_out_one",
	"PUT /core/v4/organizations/session-policy/members/{id}":    "organization.session_member_rule",
	"DELETE /core/v4/organizations/session-policy/members/{id}": "organization.session_member_rule",

	"PUT /core/v4/settings/password":          "account.password_change",
	"PUT /settings/password":                  "account.password_change",
	"PUT /core/v4/settings/password/upgrade":  "account.password_upgrade",
	"PUT /core/v4/keys/private":               "account.keys_change",
	"PUT /keys/private":                       "account.keys_change",
	"POST /core/v4/settings/mnemonic/reset":   "account.recovery_reset",
	"PUT /core/v4/settings/mnemonic":          "account.recovery_phrase_set",
	"PUT /core/v4/settings/email/reset":       "account.recovery_reset_option",
	"PUT /core/v4/settings/phone/reset":       "account.recovery_reset_option",
	"POST /core/v4/settings/mnemonic/disable": "account.recovery_phrase_disable",

	"POST /core/v4/settings/2fa/totp":                  "account.2fa_totp_enable",
	"PUT /core/v4/settings/2fa/totp":                   "account.2fa_totp_disable",
	"PUT /core/v4/settings/2fa":                        "account.2fa_disable",
	"POST /core/v4/settings/2fa/register":              "account.2fa_key_add",
	"POST /core/v4/settings/2fa/{credentialID}/remove": "account.2fa_key_remove",

	"POST /core/v4/members":                  "member.create",
	"DELETE /core/v4/members/{id}":           "member.delete",
	"POST /core/v4/members/invitations":      "member.invite",
	"PUT /core/v4/members/{id}/role":         "member.role_change",
	"PUT /core/v4/members/{id}/quota":        "member.quota_change",
	"PUT /core/v4/members/{id}/disable":      "member.disable",
	"PUT /core/v4/members/{id}/enable":       "member.enable",
	"PUT /core/v4/members/{id}/name":         "member.rename",
	"PUT /core/v4/members/{id}/2fa-grace":    "member.two_factor_grace",
	"PUT /core/v4/members/{id}/2fa-reset":    "member.two_factor_reset",
	"PUT /permissions/v1/members/{id}/roles": "member.roles_change",
	"POST /core/v4/members/{id}/auth":        "member.admin_sign_in",
	// Which addresses a member's security emails reach (auth_devices.go,
	// memberNoticeRecipients), and the organization's copy of their keys.
	// An administrator letting a member's new device in is recorded in the
	// reset's own transaction instead (member.device_admin_reset).
	"POST /core/v4/members/{id}/addresses":        "member.address_add",
	"PUT /core/v4/members/{id}/addresses/order":   "member.address_order",
	"POST /core/v4/members/{id}/keys/unprivatize": "member.unprivatize_keys",
	"POST /core/v4/members/{id}/unprivatize":      "member.unprivatize_request",
	"POST /core/v4/members/me/unprivatize":        "member.unprivatize_accept",
	"POST /core/v4/users/invitations/{id}/accept": "organization.join",
	"DELETE /core/v4/organizations/membership":    "organization.leave",
	"PUT /core/v4/organizations/require2fa":       "organization.require_2fa",
	"DELETE /core/v4/organizations/require2fa":    "organization.require_2fa_off",
	"PUT /core/v4/organizations/keys/activate":    "organization.key_activate",
	"PUT /core/v4/organizations/sso":              "organization.sso_change",
	"POST /core/v4/organizations/scim":            "organization.scim_change",
	"PUT /core/v4/organizations/scim":             "organization.scim_change",

	"PUT /core/v4/organizations/name":                                        "organization.rename",
	"POST /core/v4/organizations/settings/logo":                              "organization.logo_change",
	"DELETE /core/v4/organizations/settings/logo":                            "organization.logo_remove",
	"PUT /core/v4/organizations/settings":                                    "organization.settings_change",
	"PUT /core/v4/organizations/settings/logauth":                            "organization.settings_change",
	"PUT /core/v4/organizations/settings/admin-optional-for-password-change": "organization.settings_change",

	// Legal holds are audited by their handlers, with the hold's name and
	// member (org_holds.go).
	"POST /core/v4/organizations/links":              "organization.link_request",
	"POST /core/v4/organizations/links/accept":       "organization.link_accept",
	"DELETE /core/v4/organizations/links/{linkID}":   "organization.link_remove",
	"PUT /core/v4/organizations/sharing-policy":      "organization.sharing_policy",
	"PUT /core/v4/organizations/networks":            "organization.networks_change",
	"DELETE /core/v4/organizations/guests/{guestID}": "organization.guest_remove",

	"POST /drive/organization/volumes":                                   "drive.org_volume_create",
	"POST /drive/volumes/{volumeID}/shares":                              "drive.share_create",
	"DELETE /drive/shares/{shareID}":                                     "drive.share_delete",
	"POST /drive/v2/shares/{shareID}/invitations":                        "drive.share_invite",
	"PUT /drive/v2/shares/{shareID}/members/{memberID}":                  "drive.share_member_change",
	"PUT /drive/organization/volumes/{volumeID}":                         "drive.org_volume_rename",
	"DELETE /drive/organization/volumes/{volumeID}":                      "drive.org_volume_delete",
	"DELETE /drive/v2/shares/{shareID}/members/{memberID}":               "drive.share_member_remove",
	"POST /drive/shares/{shareID}/urls":                                  "drive.public_link_create",
	"PUT /drive/shares/{shareID}/urls/{urlID}":                           "drive.public_link_change",
	"DELETE /drive/shares/{shareID}/urls/{urlID}":                        "drive.public_link_delete",
	"POST /drive/shares/{shareID}/urls/delete_multiple":                  "drive.public_link_delete",
	"POST /drive/v2/volumes/{volumeID}/trash/delete_multiple":            "drive.delete_permanently",
	"DELETE /drive/volumes/{volumeID}/trash":                             "drive.empty_trash",
	"PUT /drive/v2/shares/{shareID}/watermark":                           "drive.watermark_change",
	"PUT /drive/v2/organization/watermark":                               "organization.watermark_change",
	"PUT /drive/v2/volumes/{volumeID}/links/{linkID}/watermark/settings": "drive.watermark_change",
}

// audit records the action of a successful request on an audited route.
// It never fails the request: the action already happened, and a lost
// audit row is logged instead.
func (s *Server) audit(c *ctx, pattern string, res J) {
	action, ok := auditActions[pattern]
	if !ok {
		return
	}
	user, session := c.userID, c.uid
	if user == "" { // a sign-in: the session is in the answer
		user, _ = res["UserID"].(string)
		session, _ = res["UID"].(string)
	}
	if user == "" {
		return
	}
	ctx := context.WithoutCancel(c.Context())
	// An action on a volume or share belongs in the log of the tenant that
	// owns the data, which may not be the actor's: a member of a linked
	// organization managing a share they were given. Leaving belongs in the
	// log of the organization left. Anything else goes by the tenant as it
	// is after the request: the request itself may have put the user in an
	// organization (their own, made on first use, or one they joined), and
	// the action belongs in that organization's log.
	tenant := c.dataTenant
	if tenant == "" && action == "organization.leave" {
		tenant = c.tenantID
	}
	if tenant == "" {
		var err error
		if tenant, err = store.TenantOf(ctx, c.db(), user); err != nil {
			tenant = c.tenantID // the account is gone, as after leaving
			if tenant == "" {
				s.log.Error("audit: tenant", "err", err, "action", action)
				return
			}
		}
	}
	s.appendAudit(ctx, auditRecord{tenant: tenant, user: user, session: session, action: action,
		target: pathParams(c, pattern), ip: s.clientIP(c.r)})
}

// pathParams renders a route's path parameters as "name=value,...".
func pathParams(c *ctx, pattern string) string {
	var b strings.Builder
	for rest := pattern; ; {
		i := strings.IndexByte(rest, '{')
		if i < 0 {
			break
		}
		j := strings.IndexByte(rest[i:], '}')
		if j < 0 {
			break
		}
		name := rest[i+1 : i+j]
		rest = rest[i+j+1:]
		if name == "token" && strings.Contains(pattern, "/auth/v4/sessions/external/") {
			continue // the session limit's sign-out secret, never worth keeping
		}
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(name + "=" + c.r.PathValue(name))
	}
	return b.String()
}

// auditDataTenant is the tenant owning the volume or share an audited
// route names, read before the handler runs (it may delete the share). It
// is "" for routes that name neither, and for IDs that name nothing: the
// handler then refuses, and nothing is audited.
func (s *Server) auditDataTenant(c *ctx, pattern string) string {
	if _, ok := auditActions[pattern]; !ok {
		return ""
	}
	var tenant string
	var err error
	switch {
	case strings.Contains(pattern, "{volumeID}"):
		tenant, err = store.VolumeTenant(c.Context(), c.db(), c.r.PathValue("volumeID"))
	case strings.Contains(pattern, "{shareID}"):
		tenant, err = store.ShareVolumeTenant(c.Context(), c.db(), c.r.PathValue("shareID"))
	}
	if err != nil && !errors.Is(err, store.ErrNotFound) && !errors.Is(err, sql.ErrNoRows) {
		// The action then goes in the actor's log (auditEvent), not lost.
		s.log.Warn("audit: tenant of the data", "err", err, "route", pattern)
	}
	if err != nil {
		return ""
	}
	return tenant
}
