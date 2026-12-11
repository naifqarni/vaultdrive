package server

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// The plan every account on this server has.
//
// A self-hosted server has no payments. Instead of answering the clients as
// a free account (which fills the apps with upgrade prompts and hides
// multi-user support), it reports one subscription to a plan that the server
// operator chooses, with the entitlements that plan grants. The default is a
// business plan with everything this server can do switched on. Setting the
// plan to "free" goes back to a plain single-user account.

// DefaultPlan is the plan reported when Config.Plan is empty.
const DefaultPlan = "bundlepro2024"

// MemberAddressesDomain (Config.MemberAddresses) names new users by an
// address on the server's domain instead of by any email address.
const MemberAddressesDomain = "domain"

// PlanFree turns plans off: accounts look like free accounts without an
// organization.
const PlanFree = "free"

const (
	defaultPlanMaxMembers = 100
	defaultOrgMaxSpace    = 10 << 40 // 10 TiB to share out among the members
	planMaxAddresses      = 10000
	planMaxDomains        = 100
	planMaxCalendars      = 100
	planMaxVPN            = 10
)

// planTitles are the names the apps show for the plans an operator is likely
// to pick. Others are shown by their plan name. "{brand}" is replaced by the
// server's brand name (Config.BrandName).
var planTitles = map[string]string{
	"bundlepro2024": "{brand} Business Suite",
	"bundlebiz2025": "{brand} Business",
	"drivebiz2024":  "Drive Professional",
	"visionary2022": "{brand} Visionary",
	"family2022":    "{brand} Family",
	"duo2024":       "{brand} Duo",
	"bundle2022":    "{brand} Unlimited",
	"drive2022":     "Drive Plus 200 GB",
}

// Product bits, as in User.Subscribed and User.Services, and in
// Organization.PlanFlags.
const (
	productMail   = 1
	productDrive  = 2
	productVPN    = 4
	productPass   = 8
	productWallet = 16
	productLumo   = 64
	productAll    = productMail | productDrive | productVPN | productPass | productWallet | productLumo
)

// planInfo is the resolved plan of the server.
type planInfo struct {
	Name        string
	Title       string
	MaxMembers  int64
	OrgMaxSpace int64
}

func (s *Server) plan() planInfo {
	name := strings.TrimSpace(s.cfg.Plan)
	if name == "" {
		name = DefaultPlan
	}
	p := planInfo{Name: name, MaxMembers: s.cfg.PlanMaxMembers, OrgMaxSpace: s.cfg.OrgMaxSpace}
	if p.MaxMembers <= 0 {
		p.MaxMembers = defaultPlanMaxMembers
	}
	if p.OrgMaxSpace <= 0 {
		p.OrgMaxSpace = defaultOrgMaxSpace
	}
	if p.Title = strings.ReplaceAll(planTitles[name], "{brand}", s.brand()); p.Title == "" {
		p.Title = name
	}
	return p
}

// memberEmails reports whether new users are named by any email address
// (Config.MemberAddresses) rather than by an address on the server's domain.
func (s *Server) memberEmails() bool {
	return !strings.EqualFold(strings.TrimSpace(s.cfg.MemberAddresses), MemberAddressesDomain)
}

// planEnabled reports whether accounts have the paid plan.
func (s *Server) planEnabled() bool { return !strings.EqualFold(s.plan().Name, PlanFree) }

// Entitlement types, scopes and merge strategies of the entitlement catalog.
const (
	entValue  = 0
	entSwitch = 1

	scopeOrganization     = 0
	scopeMemberAssignable = 1
	scopeMember           = 2

	mergeSum = 0
	mergeMax = 1
)

type entitlement struct {
	Name     string
	Type     int
	Quantity int64
	Scope    int
}

// orgPlan is the plan as it applies to one organization: the server's plan
// with the organization's own storage pool and member limit, where the
// operator set them (admin.go). An unknown organization gets the defaults.
func (s *Server) orgPlan(q querier, orgID string) (planInfo, error) {
	p := s.plan()
	var maxSpace, maxMembers int64
	err := q.QueryRow(`SELECT max_space, max_members FROM organizations WHERE id=?`, orgID).Scan(&maxSpace, &maxMembers)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return p, err
	}
	if maxSpace > 0 {
		p.OrgMaxSpace = maxSpace
	}
	if maxMembers > 0 {
		p.MaxMembers = maxMembers
	}
	// The organization's own license caps both (license.go).
	if l, ok := s.licensesFrom(q)[orgID]; ok && orgID != serverScope {
		if l.Seats > 0 && l.Seats < p.MaxMembers {
			p.MaxMembers = l.Seats
		}
		if l.Storage > 0 && l.Storage < p.OrgMaxSpace {
			p.OrgMaxSpace = l.Storage
		}
	}
	return p, nil
}

// callerPlan is the plan of the caller's organization.
func (s *Server) callerPlan(c *ctx) (planInfo, error) {
	org, err := s.orgOf(s.st.DB, c.userID)
	if err != nil {
		return planInfo{}, err
	}
	return s.orgPlan(s.st.DB, org.id)
}

// planEntitlements are what the plan grants, by name. Only features this
// server serves are switched on: a page for an entitlement the server cannot
// back (single sign-on, groups, admin roles, ...) would only fail.
func (s *Server) planEntitlements(p planInfo) []entitlement {
	sw := func(name string) entitlement {
		return entitlement{Name: name, Type: entSwitch, Quantity: 1, Scope: scopeOrganization}
	}
	val := func(name string, q int64, scope int) entitlement {
		return entitlement{Name: name, Type: entValue, Quantity: q, Scope: scope}
	}
	// The Account app asks for a user's own email address, rather than a
	// new address on the organization's domain, when the plan has external
	// members and no mail domain.
	members := sw("external-managed-members")
	if !s.memberEmails() {
		members = sw("custom-domain-addresses")
	}
	return []entitlement{
		sw("business"),
		sw("multi-user"),
		sw("full-members"),
		sw("managed-members"),
		sw("private-members"),
		members,
		sw("custom-organization-name"),
		sw("public-collaboration"),
		sw("flags-drive"),
		sw("flags-inbox"),
		sw("flags-pass"),
		sw("flags-vpn"),
		sw("flags-wallet"),
		sw("flags-lumo"),
		sw("flags-meet"),
		val("max-members", p.MaxMembers, scopeOrganization),
		val("max-space", p.OrgMaxSpace, scopeMemberAssignable),
		val("max-drive-space", p.OrgMaxSpace, scopeMemberAssignable),
		val("max-addresses", planMaxAddresses, scopeOrganization),
		val("max-domains", planMaxDomains, scopeOrganization),
		val("max-calendars", planMaxCalendars, scopeOrganization),
		val("max-vpn", planMaxVPN, scopeMember),
		val("max-revision-days", 3650, scopeOrganization),
		val("max-sessions", 1000, scopeOrganization),
	}
}

func (s *Server) planRoutes() {
	// The plans and add-ons with what each grants: the server's plan only.
	s.handle("GET /payments/v6/plans/entitlements", true, func(c *ctx) (J, error) {
		plans := []J{}
		if s.planEnabled() {
			p, err := s.callerPlan(c)
			if err != nil {
				return nil, err
			}
			ents := []J{}
			for _, e := range s.planEntitlements(p) {
				merge := mergeMax
				if e.Type == entValue {
					merge = mergeSum
				}
				ents = append(ents, J{"Name": e.Name, "Type": e.Type, "Quantity": e.Quantity, "Scope": e.Scope, "MergeStrategy": merge})
			}
			plans = append(plans, J{"Name": s.plan().Name, "Entitlements": ents})
		}
		return J{"Plans": plans, "Addons": []J{}}, nil
	})
	// What this account is entitled to.
	s.handle("GET /core/v5/entitlements", true, s.accountEntitlements)
	// The subscription: one to the server's plan, which never expires.
	s.handle("GET /payments/v4/subscription", true, func(c *ctx) (J, error) {
		sub, err := s.subscriptionJSON(c)
		if err != nil {
			return nil, err
		}
		if sub == nil {
			return nil, errf(http.StatusUnprocessableEntity, codeNoSubscription, "You do not have an active subscription")
		}
		return J{"Subscription": sub, "UpcomingSubscription": nil}, nil
	})
	s.handle("GET /payments/v5/subscription", true, func(c *ctx) (J, error) {
		sub, err := s.subscriptionJSON(c)
		if err != nil {
			return nil, err
		}
		subs := []J{}
		if sub != nil {
			subs = append(subs, sub)
		}
		return J{"Subscriptions": subs, "UpcomingSubscriptions": []J{}}, nil
	})
}

// accountEntitlements answers core/v5/entitlements: the organization's
// entitlements, and the current member's share of the assignable ones.
func (s *Server) accountEntitlements(c *ctx) (J, error) {
	org, member := []J{}, []J{}
	if s.planEnabled() {
		var maxSpace int64
		if err := s.st.DB.QueryRow(`SELECT max_space FROM users WHERE id=?`, c.userID).Scan(&maxSpace); err != nil {
			return nil, err
		}
		p, err := s.callerPlan(c)
		if err != nil {
			return nil, err
		}
		for _, e := range s.planEntitlements(p) {
			org = append(org, J{"Name": e.Name, "Type": e.Type, "Quantity": e.Quantity, "Scope": e.Scope})
			if e.Scope == scopeMemberAssignable {
				member = append(member, J{"Name": e.Name, "Type": e.Type, "Quantity": maxSpace, "Scope": e.Scope})
			}
		}
	}
	return J{"UserEntitlements": []J{}, "OrganizationEntitlements": org, "MemberEntitlements": member}, nil
}

// subscriptionJSON is the account's subscription, or nil without one. Only
// organization admins can read it, as in Proton's API.
func (s *Server) subscriptionJSON(c *ctx) (J, error) {
	if !s.planEnabled() {
		return nil, nil
	}
	org, err := s.orgOf(s.st.DB, c.userID)
	if err != nil {
		return nil, err
	}
	if org.role != memberRoleAdmin {
		return nil, nil // members cannot see their organization's subscription
	}
	p, err := s.orgPlan(s.st.DB, org.id)
	if err != nil {
		return nil, err
	}
	const year = 365 * 24 * 3600
	// The subscription started with the organization and renews itself; its
	// period end is always a year ahead.
	start := org.created
	end := store.Now() + year
	return J{
		"ID": "sub-" + org.id, "InvoiceID": "", "Cycle": 12, "PeriodStart": start, "PeriodEnd": end,
		"CreateTime": start, "CouponCode": nil, "Currency": "USD", "Amount": 0, "RenewAmount": 0,
		"BaseRenewAmount": 0, "RenewDiscount": 0, "Renew": 1, "Discount": 0, "External": 0,
		"IsTrial": false, "TrialType": nil, "RenewCycle": 12, "IsPrepaid": false,
		"Plans": []J{{
			"ID": "plan-" + p.Name, "Type": 1, "Cycle": 12, "Name": p.Name, "Title": p.Title,
			"Currency": "USD", "Amount": 0, "Quantity": 1, "Offer": "default",
			"MaxDomains": planMaxDomains, "MaxAddresses": planMaxAddresses, "MaxCalendars": planMaxCalendars,
			"MaxSpace": p.OrgMaxSpace, "MaxMembers": p.MaxMembers, "MaxVPN": planMaxVPN, "MaxTier": 2,
			"Services": productAll, "Features": 1, "State": 1,
		}},
	}, nil
}
