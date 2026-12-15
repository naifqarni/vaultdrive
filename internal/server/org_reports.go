package server

import (
	"encoding/csv"
	"strconv"
	"time"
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
	rows, err := s.st.DB.QueryContext(c.Context(), `SELECT m.id, COALESCE(u.display_name,''), COALESCE(u.name, m.invite_email),
		COALESCE((SELECT email FROM addresses a WHERE a.user_id=m.user_id ORDER BY a.ord, a.email LIMIT 1), m.invite_email),
		m.role, m.state, m.private,
		COALESCE((SELECT SUM(vu.bytes) FROM volume_usage vu JOIN volumes v ON v.id=vu.volume_id WHERE v.user_id=m.user_id AND v.org_id=''),0),
		COALESCE(u.max_space, m.invite_max_space), m.created,
		(SELECT COALESCE(MAX(s.created),0) FROM sessions s WHERE s.user_id=m.user_id),
		(SELECT COALESCE(MAX(s.rotated_at),0) FROM sessions s WHERE s.user_id=m.user_id),
		(SELECT COUNT(*) FROM sessions s WHERE s.user_id=m.user_id),
		(SELECT COUNT(*) FROM totp t WHERE t.user_id=m.user_id AND t.secret IS NOT NULL),
		(SELECT COUNT(*) FROM fido2_keys f WHERE f.user_id=m.user_id),
		COALESCE(u.sso,0)
		FROM org_members m LEFT JOIN users u ON u.id=m.user_id WHERE m.org_id=? ORDER BY m.created, m.id LIMIT ?`, orgID, reportMaxRows)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []memberReportRow
	for rows.Next() {
		var r memberReportRow
		var display string
		var role, totp, keys int
		var rotated int64
		if err := rows.Scan(&r.memberID, &display, &r.name, &r.email, &role, &r.state, &r.private, &r.usedSpace, &r.maxSpace,
			&r.created, &r.lastActive, &rotated, &r.sessions, &totp, &keys, &r.sso); err != nil {
			return nil, err
		}
		r.lastActive = max(r.lastActive, rotated)
		if display != "" {
			r.name = display
		}
		r.role = roleName(role)
		if totp > 0 {
			r.twoFactor |= twoFactorTOTP
		}
		if keys > 0 {
			r.twoFactor |= twoFactorFIDO2
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

type sharingReportRow struct {
	kind, shareID, linkID, volumeID, owner, recipient string
	permissions                                       int
	created, expires, lastAccess                      int64
	accesses                                          int64
	customPassword                                    bool
}

// orgVolumes selects the volumes of an organization: its members' own and
// its shared drives. ?1 is the organization.
const orgVolumes = `(SELECT id FROM volumes WHERE org_id=?1 OR (org_id='' AND user_id IN (SELECT user_id FROM org_members WHERE org_id=?1 AND user_id IS NOT NULL)))`

// orgEmails selects the addresses of an organization's members.
const orgEmails = `(SELECT lower(a.email) FROM addresses a JOIN org_members m ON m.user_id=a.user_id WHERE m.org_id=?1)`

func (s *Server) sharingReport(c *ctx, orgID string) ([]sharingReportRow, error) {
	ctx := c.Context()
	var out []sharingReportRow
	add := func(q string, scan func(scanner) (sharingReportRow, error)) error {
		rows, err := s.st.DB.QueryContext(ctx, q, orgID, reportMaxRows)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scan(rows)
			if err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	}
	err := add(`SELECT u.share_id, sh.link_id, sh.volume_id, u.creator_email, u.permissions, u.flags, u.created, COALESCE(u.expires,0),
		u.num_accesses, COALESCE(u.last_access,0)
		FROM share_urls u JOIN shares sh ON sh.id=u.share_id WHERE sh.volume_id IN `+orgVolumes+` ORDER BY u.created LIMIT ?2`,
		func(sc scanner) (sharingReportRow, error) {
			r := sharingReportRow{kind: "public_link", recipient: "anyone with the link"}
			var flags int
			err := sc.Scan(&r.shareID, &r.linkID, &r.volumeID, &r.owner, &r.permissions, &flags, &r.created, &r.expires, &r.accesses, &r.lastAccess)
			r.customPassword = flags&1 != 0
			return r, err
		})
	if err != nil {
		return nil, err
	}
	err = add(`SELECT i.share_id, sh.link_id, sh.volume_id, i.inviter_email, i.invitee_email, i.permissions, i.created
		FROM external_invitations i JOIN shares sh ON sh.id=i.share_id WHERE sh.volume_id IN `+orgVolumes+` ORDER BY i.created LIMIT ?2`,
		func(sc scanner) (sharingReportRow, error) {
			r := sharingReportRow{kind: "external_invitation"}
			err := sc.Scan(&r.shareID, &r.linkID, &r.volumeID, &r.owner, &r.recipient, &r.permissions, &r.created)
			return r, err
		})
	if err != nil {
		return nil, err
	}
	err = add(`SELECT i.share_id, sh.link_id, sh.volume_id, i.inviter_email, i.invitee_email, i.permissions, i.created
		FROM invitations i JOIN shares sh ON sh.id=i.share_id WHERE sh.volume_id IN `+orgVolumes+`
		AND lower(i.invitee_email) NOT IN `+orgEmails+` ORDER BY i.created LIMIT ?2`,
		func(sc scanner) (sharingReportRow, error) {
			r := sharingReportRow{kind: "invitation_outside"}
			err := sc.Scan(&r.shareID, &r.linkID, &r.volumeID, &r.owner, &r.recipient, &r.permissions, &r.created)
			return r, err
		})
	if err != nil {
		return nil, err
	}
	err = add(`SELECT m.share_id, sh.link_id, sh.volume_id, m.inviter_email, m.email, m.permissions, m.created
		FROM members m JOIN shares sh ON sh.id=m.share_id WHERE sh.volume_id IN `+orgVolumes+`
		AND lower(m.email) NOT IN `+orgEmails+` ORDER BY m.created LIMIT ?2`,
		func(sc scanner) (sharingReportRow, error) {
			r := sharingReportRow{kind: "member_outside"}
			err := sc.Scan(&r.shareID, &r.linkID, &r.volumeID, &r.owner, &r.recipient, &r.permissions, &r.created)
			return r, err
		})
	if err != nil {
		return nil, err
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
