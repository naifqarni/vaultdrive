package server

import (
	"context"
	"database/sql"
	"errors"
)

// The organization's overview: one read for the first page an administrator
// sees in the Account app's Organization settings (web/org-overview). It
// counts what the other pages manage one at a time, so the page can show at
// a glance its subscription, how full the organization is, how well its
// accounts are protected, which policies it enforces, and what is left to
// set up:
//
//	GET /core/v4/organizations/overview
//
// Only an administrator of the caller's own organization may read it, and
// every count is taken within that organization (tenant), never across
// organizations. It holds no names, addresses or keys: only counts, limits
// and the state of each setting.
func (s *Server) orgOverviewRoutes() {
	s.handle("GET /core/v4/organizations/overview", true, s.getOrgOverview)
}

func (s *Server) getOrgOverview(c *ctx) (J, error) {
	org, err := c.requireAnyOrgAdmin() // every administrator, whatever their roles (docs/org-roles.md)
	if err != nil {
		return nil, err
	}
	o, err := s.orgOverview(c.r.Context(), org.id)
	if err != nil {
		return nil, err
	}
	return J{"Overview": o}, nil
}

func (s *Server) orgOverview(ctx context.Context, orgID string) (J, error) {
	db := s.st.With(ctx)
	p, err := s.orgPlan(db, orgID)
	if err != nil {
		return nil, err
	}

	var name string
	var created int64
	var hasKey, hasIdentity, policy int
	if err := db.QueryRowContext(ctx, `SELECT name, created, private_key IS NOT NULL, fingerprint_signature IS NOT NULL, external_sharing
		FROM organizations WHERE id=?`, orgID).Scan(&name, &created, &hasKey, &hasIdentity, &policy); err != nil {
		return nil, err
	}

	// Members: every row of org_members takes a seat, invitations too.
	var seats, admins, invited, suspended, ssoUsers, assigned int64
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*),
		COALESCE(SUM(CASE WHEN m.role=? THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN m.user_id IS NULL OR m.state=2 OR EXISTS(SELECT 1 FROM org_join_tokens t WHERE t.member_id=m.id) THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN u.suspended>0 THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN u.sso=1 THEN 1 ELSE 0 END),0),
		COALESCE(SUM(u.max_space),0)
		FROM org_members m LEFT JOIN users u ON u.id=m.user_id WHERE m.org_id=?`, memberRoleAdmin, orgID).
		Scan(&seats, &admins, &invited, &suspended, &ssoUsers, &assigned); err != nil {
		return nil, err
	}
	// Accounts that have joined (not invitations) and are not suspended: the
	// ones the security counts are about.
	var active, without2FA, withoutRecovery int64
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*),
		COALESCE(SUM(CASE WHEN NOT EXISTS(SELECT 1 FROM totp t WHERE t.user_id=u.id AND t.secret IS NOT NULL)
			AND NOT EXISTS(SELECT 1 FROM fido2_keys f WHERE f.user_id=u.id) THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN NOT EXISTS(SELECT 1 FROM mnemonics n WHERE n.user_id=u.id AND n.status=3)
			AND NOT EXISTS(SELECT 1 FROM recovery_secrets r WHERE r.user_id=u.id) THEN 1 ELSE 0 END),0)
		FROM org_members m JOIN users u ON u.id=m.user_id
		WHERE m.org_id=? AND m.state=1 AND u.suspended=0
		AND NOT EXISTS(SELECT 1 FROM org_join_tokens t WHERE t.member_id=m.id)`, orgID).
		Scan(&active, &without2FA, &withoutRecovery); err != nil {
		return nil, err
	}
	used, err := s.orgUsedSpace(db, orgID)
	if err != nil {
		return nil, err
	}
	// 0: not required, 1: required of administrators, 2: of everyone.
	twoFA := s.twoFactorRequired(orgID).req

	var domain J
	var dName, dError string
	var dVerified int
	var dChecked int64
	switch err := db.QueryRowContext(ctx, `SELECT domain, verified, checked, check_error FROM org_domains WHERE org_id=?`, orgID).
		Scan(&dName, &dVerified, &dChecked, &dError); {
	case err == nil:
		domain = J{"Domain": dName, "Verified": dVerified == 1, "CheckTime": dChecked, "CheckError": dError}
	case !errors.Is(err, sql.ErrNoRows):
		return nil, err
	}

	sso, err := s.ssoStatus(ctx, orgID)
	if err != nil {
		return nil, err
	}
	ssoOut := J{"Available": false, "Enabled": false, "Required": false, "Users": ssoUsers}
	if prov, ok := sso["SSO"].(J); ok {
		ssoOut["Available"] = true
		ssoOut["Domain"] = prov["Domain"]
		ssoOut["Configured"] = prov["Issuer"] != "" && prov["ClientID"] != ""
		ssoOut["Enabled"] = prov["Enabled"]
		ssoOut["Required"] = prov["Required"]
	}

	var scimEnabled int
	var scimUsers int64
	switch err := db.QueryRowContext(ctx, `SELECT enabled FROM scim_tokens WHERE org_id=?`, orgID).Scan(&scimEnabled); {
	case err == nil, errors.Is(err, sql.ErrNoRows):
	default:
		return nil, err
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM scim_users WHERE org_id=? AND active=1`, orgID).Scan(&scimUsers); err != nil {
		return nil, err
	}

	var guests, linked, pendingLinks, drives int64
	if err := db.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM users WHERE guest_of=?1),
		(SELECT COUNT(*) FROM org_links WHERE state=2 AND (org_a=?1 OR org_b=?1)),
		(SELECT COUNT(*) FROM org_links WHERE state=1 AND org_a=?1),
		(SELECT COUNT(*) FROM volumes WHERE org_id=?1)`, orgID).Scan(&guests, &linked, &pendingLinks, &drives); err != nil {
		return nil, err
	}

	// The subscription: the plan, and the license that covers the
	// organization when the server is licensed.
	lic, err := s.orgLicenseView(db, orgID)
	if err != nil {
		return nil, err
	}
	// The policies the administrators enforce that the other counts do not
	// already show: the organization's watermark.
	_, wm, wmSet, err := readWatermark(db, wmScopeOrg, orgID)
	if err != nil {
		return nil, err
	}

	return J{
		"Name": name, "CreateTime": created,
		"Subscription": J{"Plan": p.Name, "Title": p.Title, "License": lic},
		"Policies":     J{"Watermark": J{"Enabled": wmSet && wm.Enabled, "Locked": wmSet && wm.Locked}},
		"KeyReady":     hasKey == 1 && hasIdentity == 1,
		"Seats":        J{"Used": seats, "Max": p.MaxMembers},
		"Storage":      J{"Used": used, "Assigned": assigned, "Max": p.OrgMaxSpace},
		"Members":      J{"Active": active, "Admins": admins, "Invited": invited, "Suspended": suspended},
		"Security":     J{"TwoFactorRequired": twoFA, "WithoutTwoFactor": without2FA, "WithoutRecovery": withoutRecovery},
		"Domain":       domain,
		"SSO":          ssoOut,
		"SCIM":         J{"Enabled": scimEnabled == 1, "Users": scimUsers},
		"Sharing":      J{"Policy": policy, "Guests": guests, "LinkedOrganizations": linked, "PendingLinks": pendingLinks},
		"SharedDrives": drives,
	}, nil
}
