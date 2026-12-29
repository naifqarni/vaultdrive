package server

import (
	"encoding/csv"
	"strconv"
	"time"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Usage and sharing reports of an organization (docs/org-reports.md).
//
// Two reports for an organization's administrators, as JSON for the
// console and as CSV files to download:
//
//   - members: each member's storage, state, role, second factor, sign-in
//     method and last activity;
//   - sharing: everything in the organization's drives that reaches
//     outside it: public links, invitations to people outside the
//     organization, and members of shares whose address is not one of the
//     organization's.
//
// File and folder names are encrypted, so the sharing report names items
// by their IDs and owners. Downloads are audited.

const reportMaxRows = 50000

type memberReportRow struct {
	memberID, name, email, role string
	state, private              int
	usedSpace, maxSpace         int64
	created, lastActive         int64
	sessions, twoFactor         int
	sso                         bool
}

func roleName(r int) string {
	switch r {
	case memberRoleAdmin:
		return "admin"
	case 1:
		return "member"
	}
	return strconv.Itoa(r)
}

func (s *Server) memberReport(c *ctx, orgID string) ([]memberReportRow, error) {
	rows, err := store.MemberReport(c.Context(), s.st.DB, orgID, reportMaxRows)
	if err != nil {
		return nil, err
	}
	var out []memberReportRow
	for _, m := range rows {
		r := memberReportRow{memberID: m.MemberID, name: m.Name, email: m.Email, role: roleName(m.Role), state: m.State, private: m.Private,
			usedSpace: m.UsedSpace, maxSpace: m.MaxSpace, created: m.Created, lastActive: max(m.LastActive, m.Rotated), sessions: m.Sessions, sso: m.SSO}
		if m.Display != "" {
			r.name = m.Display
		}
		if m.TOTP > 0 {
			r.twoFactor |= twoFactorTOTP
		}
		if m.SecurityKeys > 0 {
			r.twoFactor |= twoFactorFIDO2
		}
		out = append(out, r)
	}
	return out, nil
}

type sharingReportRow struct {
	kind, shareID, linkID, volumeID, owner, recipient string
	permissions                                       int
	created, expires, lastAccess                      int64
	accesses                                          int64
	customPassword                                    bool
}

func (s *Server) sharingReport(c *ctx, orgID string) ([]sharingReportRow, error) {
	rows, err := store.SharingReport(c.Context(), s.st.DB, orgID, reportMaxRows)
	if err != nil {
		return nil, err
	}
	var out []sharingReportRow
	for _, r := range rows {
		out = append(out, sharingReportRow{kind: r.Kind, shareID: r.ShareID, linkID: r.LinkID, volumeID: r.VolumeID, owner: r.Owner,
			recipient: r.Recipient, permissions: r.Permissions, created: r.Created, expires: r.Expires, lastAccess: r.LastAccess,
			accesses: r.Accesses, customPassword: r.CustomPassword})
	}
	if len(out) > reportMaxRows {
		out = out[:reportMaxRows]
	}
	return out, nil
}

func (s *Server) orgReportRoutes() {
	s.handle("GET /core/v4/organizations/reports/members", true, s.membersReportJSON)
	s.handle("GET /core/v4/organizations/reports/sharing", true, s.sharingReportJSON)
	s.rawRoute("GET /core/v4/organizations/reports/members/export", s.reportCSV("members"))
	s.rawRoute("GET /core/v4/organizations/reports/sharing/export", s.reportCSV("sharing"))
}

func nilIfZero(v int64) any {
	if v == 0 {
		return nil
	}
	return v
}

func (s *Server) membersReportJSON(c *ctx) (J, error) {
	m, err := c.requireOrgAdminFor("account.user.read")
	if err != nil {
		return nil, err
	}
	rows, err := s.memberReport(c, m.id)
	if err != nil {
		return nil, err
	}
	out := make([]J, 0, len(rows))
	var used, assigned int64
	var with2FA, disabled int
	for _, r := range rows {
		used += r.usedSpace
		assigned += r.maxSpace
		if r.twoFactor != 0 || r.sso {
			with2FA++
		}
		if r.state != memberStateEnabled {
			disabled++
		}
		out = append(out, J{
			"MemberID": r.memberID, "Name": r.name, "Email": r.email, "Role": r.role, "State": r.state, "Private": r.private,
			"UsedSpace": r.usedSpace, "MaxSpace": r.maxSpace, "CreateTime": r.created, "LastActiveTime": nilIfZero(r.lastActive),
			"Sessions": r.sessions, "TwoFactor": r.twoFactor, "SSO": r.sso,
		})
	}
	return J{"Members": out, "Summary": J{
		"Members": len(rows), "Disabled": disabled, "WithSecondFactor": with2FA, "UsedSpace": used, "AssignedSpace": assigned,
	}}, nil
}

func (s *Server) sharingReportJSON(c *ctx) (J, error) {
	m, err := c.requireOrgAdminFor("account.activity_log.read")
	if err != nil {
		return nil, err
	}
	rows, err := s.sharingReport(c, m.id)
	if err != nil {
		return nil, err
	}
	out := make([]J, 0, len(rows))
	counts := J{"public_link": 0, "external_invitation": 0, "invitation_outside": 0, "member_outside": 0}
	for _, r := range rows {
		counts[r.kind] = counts[r.kind].(int) + 1
		out = append(out, J{
			"Kind": r.kind, "ShareID": r.shareID, "LinkID": r.linkID, "VolumeID": r.volumeID, "Owner": r.owner,
			"Recipient": r.recipient, "Permissions": r.permissions, "CreateTime": r.created,
			"ExpirationTime": nilIfZero(r.expires), "Accesses": r.accesses, "LastAccessTime": nilIfZero(r.lastAccess),
			"CustomPassword": r.customPassword,
		})
	}
	return J{"Items": out, "Summary": counts}, nil
}

func fmtTime(t int64) string {
	if t == 0 {
		return ""
	}
	return time.Unix(t, 0).UTC().Format(time.RFC3339)
}

// reportCSV answers a report's download.
func (s *Server) reportCSV(report string) func(c *ctx) {
	return func(c *ctx) {
		if err := s.authenticate(c); err != nil {
			s.writeErr(c.w, c.r, err)
			return
		}
		if err := s.scopeRequest(c); err != nil {
			s.writeErr(c.w, c.r, err)
			return
		}
		org, err := c.requireOrgAdminFor(map[string]string{"members": "account.user.read", "sharing": "account.activity_log.read"}[report])
		if err != nil {
			s.writeErr(c.w, c.r, err)
			return
		}
		var lines [][]string
		switch report {
		case "members":
			rows, err := s.memberReport(c, org.id)
			if err != nil {
				s.writeErr(c.w, c.r, err)
				return
			}
			lines = append(lines, []string{"Member ID", "Name", "Email", "Role", "Enabled", "Used bytes", "Allowed bytes",
				"Created", "Last active", "Sessions", "Authenticator app", "Security key", "Single sign-on"})
			for _, r := range rows {
				lines = append(lines, []string{r.memberID, csvSafe(r.name), csvSafe(r.email), r.role, yesNo(r.state == memberStateEnabled),
					strconv.FormatInt(r.usedSpace, 10), strconv.FormatInt(r.maxSpace, 10), fmtTime(r.created), fmtTime(r.lastActive),
					strconv.Itoa(r.sessions), yesNo(r.twoFactor&twoFactorTOTP != 0), yesNo(r.twoFactor&twoFactorFIDO2 != 0), yesNo(r.sso)})
			}
		case "sharing":
			rows, err := s.sharingReport(c, org.id)
			if err != nil {
				s.writeErr(c.w, c.r, err)
				return
			}
			lines = append(lines, []string{"Kind", "Share ID", "Item ID", "Volume ID", "Shared by", "Shared with", "Permissions",
				"Created", "Expires", "Accesses", "Last access", "Custom password"})
			for _, r := range rows {
				lines = append(lines, []string{r.kind, r.shareID, r.linkID, r.volumeID, csvSafe(r.owner), csvSafe(r.recipient),
					strconv.Itoa(r.permissions), fmtTime(r.created), fmtTime(r.expires), strconv.FormatInt(r.accesses, 10),
					fmtTime(r.lastAccess), yesNo(r.customPassword)})
			}
		}
		s.auditEvent(c, org.id, "organization.report_export", "report="+report)
		c.w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		c.w.Header().Set("Content-Disposition", "attachment; filename=organization-"+report+".csv")
		c.w.Header().Set("X-Pm-Code", "1000")
		w := csv.NewWriter(c.w)
		w.WriteAll(lines)
	}
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}
