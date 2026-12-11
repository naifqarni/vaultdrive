package server_test

import (
	"testing"

	"github.com/naifqarni/vaultdrive/internal/server"
)

// entitlementNames maps an entitlement list by name.
func entitlementNames(t *testing.T, list any) map[string]J {
	t.Helper()
	out := map[string]J{}
	for _, e := range list.([]any) {
		out[e.(J)["Name"].(string)] = e.(J)
	}
	return out
}

// TestPlanDefault checks that an account on a default server is subscribed
// to a plan with multi-user support, so the web client shows no upgrade
// prompts and offers to set up an organization.
func TestPlanDefault(t *testing.T) {
	c, _ := newAlice(t)

	u := c.ok("GET", "/core/v4/users", nil)["User"].(J)
	if u["Subscribed"].(float64) == 0 || u["Role"].(float64) != 2 || u["Private"].(float64) != 1 {
		t.Fatalf("user: Subscribed %v Role %v Private %v", u["Subscribed"], u["Role"], u["Private"])
	}

	// The catalog has the plan, with multi-user and business switched on.
	cat := c.ok("GET", "/payments/v6/plans/entitlements", nil)
	plans := cat["Plans"].([]any)
	if len(plans) != 1 || plans[0].(J)["Name"] != server.DefaultPlan {
		t.Fatalf("catalog plans: %v", plans)
	}
	ents := entitlementNames(t, plans[0].(J)["Entitlements"])
	for _, name := range []string{"multi-user", "business", "flags-drive", "max-members", "max-space"} {
		e, ok := ents[name]
		if !ok || e["Quantity"].(float64) <= 0 {
			t.Fatalf("catalog entitlement %s: %v", name, e)
		}
		if _, ok := e["MergeStrategy"]; !ok {
			t.Fatalf("catalog entitlement %s has no MergeStrategy", name)
		}
	}

	// The account's own entitlements: the organization's, and the member's
	// share of storage.
	acc := c.ok("GET", "/core/v5/entitlements", nil)
	org := entitlementNames(t, acc["OrganizationEntitlements"])
	if org["multi-user"]["Quantity"].(float64) != 1 || org["max-members"]["Quantity"].(float64) != 100 {
		t.Fatalf("organization entitlements: %v", org)
	}
	member := entitlementNames(t, acc["MemberEntitlements"])
	if member["max-space"]["Quantity"].(float64) != 1<<30 {
		t.Fatalf("member entitlements: %v", member)
	}
	if l := acc["UserEntitlements"].([]any); len(l) != 0 {
		t.Fatalf("user entitlements: %v", l)
	}

	// The subscription, in the v4 and v5 shapes.
	sub := c.ok("GET", "/payments/v4/subscription", nil)
	if sub["UpcomingSubscription"] != nil {
		t.Fatalf("upcoming subscription: %v", sub["UpcomingSubscription"])
	}
	s4 := sub["Subscription"].(J)
	p := s4["Plans"].([]any)[0].(J)
	if p["Name"] != server.DefaultPlan || p["Type"].(float64) != 1 || p["Title"] != "vaultdrive Business Suite" || s4["Amount"].(float64) != 0 {
		t.Fatalf("v4 subscription: %v", s4)
	}
	if s4["PeriodEnd"].(float64) <= s4["PeriodStart"].(float64) {
		t.Fatalf("subscription period: %v", s4)
	}
	v5 := c.ok("GET", "/payments/v5/subscription", nil)
	if subs := v5["Subscriptions"].([]any); len(subs) != 1 || subs[0].(J)["ID"] != s4["ID"] {
		t.Fatalf("v5 subscriptions: %v", v5)
	}
	if up := v5["UpcomingSubscriptions"].([]any); len(up) != 0 {
		t.Fatalf("v5 upcoming: %v", up)
	}

	// The organization: active, room for members, no key yet.
	o := c.ok("GET", "/core/v4/organizations", nil)["Organization"].(J)
	if o["State"].(float64) != 1 || o["MaxMembers"].(float64) != 100 || o["UsedMembers"].(float64) != 1 ||
		o["RequiresKey"].(float64) != 1 || o["HasKeys"].(float64) != 0 || o["PlanName"] != server.DefaultPlan || o["Name"] != "" {
		t.Fatalf("organization: %v", o)
	}
	if o["AssignedSpace"].(float64) != 1<<30 || o["MaxSpace"].(float64) <= o["AssignedSpace"].(float64) {
		t.Fatalf("organization space: max %v assigned %v", o["MaxSpace"], o["AssignedSpace"])
	}
	if id := c.ok("GET", "/core/v4/organizations", nil)["Organization"].(J)["ID"]; id != o["ID"] {
		t.Fatalf("organization ID changed: %v then %v", o["ID"], id)
	}
}

func TestOrganizationNameAndSettings(t *testing.T) {
	c, _ := newAlice(t)
	ev := c.ok("GET", "/core/v4/events/latest", nil)["EventID"].(string)

	c.refused("PUT", "/core/v4/organizations/name", J{"Name": "  "}, 422, 2001)
	c.refused("PUT", "/core/v4/organizations/name", J{"Name": "this name is far too long for an organization"}, 422, 2001)
	if o := c.ok("PUT", "/core/v4/organizations/name", J{"Name": "Acme"})["Organization"].(J); o["Name"] != "Acme" {
		t.Fatalf("renamed organization: %v", o)
	}
	// Members' clients learn about it from the core events.
	if o, _ := c.ok("GET", "/core/v4/events/"+ev, nil)["Organization"].(J); o == nil || o["Name"] != "Acme" {
		t.Fatal("no organization event after the rename")
	}

	st := c.ok("GET", "/core/v4/organizations/settings", nil)
	if st["ShowName"] != false || st["LogoID"] != nil || st["AllowedProducts"].([]any)[0] != "All" {
		t.Fatalf("settings: %v", st)
	}
	if st := c.ok("PUT", "/core/v4/organizations/settings", J{"ShowName": true, "Unknown": 1}); st["ShowName"] != true {
		t.Fatalf("updated settings: %v", st)
	}
	c.refused("PUT", "/core/v4/organizations/settings", J{"ShowName": "yes"}, 422, 2001)
	if st := c.ok("GET", "/core/v4/organizations/settings", nil); st["ShowName"] != true {
		t.Fatalf("settings after update: %v", st)
	}

	// No organization key yet.
	c.refused("GET", "/core/v4/organizations/keys", nil, 422, 2501)
	c.refused("GET", "/core/v4/organizations/keys/signature", nil, 422, 2501)

	anon := c.as("", "")
	for _, r := range [][2]string{{"PUT", "/core/v4/organizations/name"}, {"GET", "/core/v4/organizations/settings"}, {"PUT", "/core/v4/organizations/settings"}} {
		anon.refused(r[0], r[1], J{}, 401, 401)
	}
}

// TestPlanFree checks that "free" restores the single-user behaviour.
func TestPlanFree(t *testing.T) {
	c, _ := newAliceWith(t, server.Config{Plan: server.PlanFree})
	u := c.ok("GET", "/core/v4/users", nil)["User"].(J)
	if u["Subscribed"].(float64) != 0 || u["Role"].(float64) != 0 {
		t.Fatalf("user: %v", u)
	}
	for path, keys := range map[string][]string{
		"/payments/v6/plans/entitlements": {"Plans", "Addons"},
		"/core/v5/entitlements":           {"UserEntitlements", "OrganizationEntitlements", "MemberEntitlements"},
		"/payments/v5/subscription":       {"Subscriptions", "UpcomingSubscriptions"},
	} {
		out := c.ok("GET", path, nil)
		for _, k := range keys {
			if l, ok := out[k].([]any); !ok || len(l) != 0 {
				t.Fatalf("%s: %s = %v, want an empty list", path, k, out[k])
			}
		}
	}
	c.refused("GET", "/payments/v4/subscription", nil, 422, 22110)
	if o := c.ok("GET", "/core/v4/organizations", nil)["Organization"].(J); o["MaxMembers"].(float64) != 1 {
		t.Fatalf("organization: %v", o)
	}
	c.refused("PUT", "/core/v4/organizations/name", J{"Name": "Acme"}, 422, 2011)
}

// TestPlanConfigured checks the operator's plan and limits.
func TestPlanConfigured(t *testing.T) {
	c, _ := newAliceWith(t, server.Config{Plan: "visionary2022", PlanMaxMembers: 6, OrgMaxSpace: 3 << 40})
	o := c.ok("GET", "/core/v4/organizations", nil)["Organization"].(J)
	if o["PlanName"] != "visionary2022" || o["MaxMembers"].(float64) != 6 || o["MaxSpace"].(float64) != 3<<40 {
		t.Fatalf("organization: %v", o)
	}
	p := c.ok("GET", "/payments/v4/subscription", nil)["Subscription"].(J)["Plans"].([]any)[0].(J)
	if p["Name"] != "visionary2022" || p["Title"] != "vaultdrive Visionary" {
		t.Fatalf("plan: %v", p)
	}
}

// An organization's own limits, set by the operator, replace the server's
// defaults everywhere the apps read them.
func TestOrganizationOwnLimits(t *testing.T) {
	c, st := newAlice(t)
	o := c.ok("GET", "/core/v4/organizations", nil)["Organization"].(J)
	if _, err := st.SystemQ("test").Exec(`UPDATE organizations SET max_space=?, max_members=? WHERE id=?`, int64(7<<30), 12, o["ID"]); err != nil {
		t.Fatal(err)
	}
	o = c.ok("GET", "/core/v4/organizations", nil)["Organization"].(J)
	if o["MaxSpace"].(float64) != 7<<30 || o["MaxMembers"].(float64) != 12 {
		t.Fatalf("organization: max space %v, max members %v", o["MaxSpace"], o["MaxMembers"])
	}
	p := c.ok("GET", "/payments/v4/subscription", nil)["Subscription"].(J)["Plans"].([]any)[0].(J)
	if p["MaxSpace"].(float64) != 7<<30 || p["MaxMembers"].(float64) != 12 {
		t.Fatalf("subscription plan: %v", p)
	}
	found := 0
	for _, e := range c.ok("GET", "/core/v5/entitlements", nil)["OrganizationEntitlements"].([]any) {
		switch e := e.(J); e["Name"] {
		case "max-members":
			found++
			if e["Quantity"].(float64) != 12 {
				t.Fatalf("max-members: %v", e)
			}
		case "max-space":
			found++
			if e["Quantity"].(float64) != 7<<30 {
				t.Fatalf("max-space: %v", e)
			}
		}
	}
	if found != 2 {
		t.Fatalf("entitlements found: %d", found)
	}
}
