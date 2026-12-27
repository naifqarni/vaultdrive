package server

import (
	"context"

	"github.com/naifqarni/vaultdrive/internal/store"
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
	ov, err := s.orgOverview(c.Context(), org.id)
	if err != nil {
		return nil, err
	}
	return J{"Overview": ov}, nil
}

func (s *Server) orgOverview(ctx context.Context, orgID string) (J, error) {
	db := s.st.With(ctx)
	p, err := s.orgPlan(db, orgID)
	if err != nil {
		return nil, err
	}

	o, err := store.ReadOrgOverview(ctx, db, orgID, memberRoleAdmin)
	if err != nil {
		return nil, err
	}
	used, err := s.orgUsedSpace(db, orgID)
	if err != nil {
		return nil, err
	}
	// 0: not required, 1: required of administrators, 2: of everyone.
	twoFA := s.twoFactorRequired(orgID).req

	var domain J
	if d := o.Domain; d != nil {
		domain = J{"Domain": d.Domain, "Verified": d.Verified, "CheckTime": d.Checked, "CheckError": d.CheckError}
	}

	sso, err := s.ssoStatus(ctx, orgID)
	if err != nil {
		return nil, err
	}
	ssoOut := J{"Available": false, "Enabled": false, "Required": false, "Users": o.SSOUsers}
	if prov, ok := sso["SSO"].(J); ok {
		ssoOut["Available"] = true
		ssoOut["Domain"] = prov["Domain"]
		ssoOut["Configured"] = prov["Issuer"] != "" && prov["ClientID"] != ""
		ssoOut["Enabled"] = prov["Enabled"]
		ssoOut["Required"] = prov["Required"]
	}

	// The policies the administrators enforce that the other counts do not
	// already show: the organization's watermark.
	_, wm, wmSet, err := readWatermark(db, wmScopeOrg, orgID)
	if err != nil {
		return nil, err
	}

	return J{
		"Name": o.Name, "CreateTime": o.Created,
		"Subscription": J{"Plan": p.Name, "Title": p.Title},
		"Policies":     J{"Watermark": J{"Enabled": wmSet && wm.Enabled, "Locked": wmSet && wm.Locked}},
		"KeyReady":     o.HasKey && o.HasIdentity,
		"Seats":        J{"Used": o.Seats, "Max": p.MaxMembers},
		"Storage":      J{"Used": used, "Assigned": o.AssignedSpace, "Max": p.OrgMaxSpace},
		"Members":      J{"Active": o.Active, "Admins": o.Admins, "Invited": o.Invited, "Suspended": o.Suspended},
		"Security":     J{"TwoFactorRequired": twoFA, "WithoutTwoFactor": o.WithoutTwoFactor, "WithoutRecovery": o.WithoutRecovery},
		"Domain":       domain,
		"SSO":          ssoOut,
		"SCIM":         J{"Enabled": o.SCIMEnabled, "Users": o.SCIMUsers},
		"Sharing":      J{"Policy": o.SharingPolicy, "Guests": o.Guests, "LinkedOrganizations": o.LinkedOrgs, "PendingLinks": o.PendingLinks},
		"SharedDrives": o.Drives,
	}, nil
}
