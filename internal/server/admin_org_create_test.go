package server_test

import (
	"testing"

	"github.com/naifqarni/vaultdrive/internal/server"
)

// The operator creates an organization with its limits and its first
// administrator, who signs in with the one-time password, owns it, and can
// go on to set it up.
func TestAdminCreateOrganization(t *testing.T) {
	c, st, _, a := newAdminServer(t, server.Config{SignupQuota: 1 << 30})
	body := J{"Name": "Acme", "AdminEmail": " Dana@Acme.test ", "AdminName": "Dana", "MaxMembers": 100, "MaxSpace": int64(500) << 30}

	for name, bad := range map[string]J{
		"no name": {"Name": " "}, "a long name": {"Name": "An organization name that is far too long to keep"},
		"no address": {"AdminEmail": ""}, "not an address": {"AdminEmail": "dana"}, "a negative limit": {"MaxMembers": -1},
		"more storage for the administrator than there is": {"MaxSpace": 1 << 20, "AdminMaxSpace": 1 << 21},
	} {
		if status, res := a.call("POST", "/api/organizations", merge(body, bad)); status != 400 {
			t.Fatalf("%s: %d %v", name, status, res)
		}
	}
	if n := countUsers(t, st); n != 0 {
		t.Fatalf("%d accounts after refused requests", n)
	}

	res := a.ok("POST", "/api/organizations", body)
	password, _ := res["TemporaryPassword"].(string)
	if res["Name"] != "Acme" || res["AdminEmail"] != "dana@acme.test" || len(password) < 12 || res["ID"] == "" {
		t.Fatalf("created: %v", res)
	}
	a.want(409, "POST", "/api/organizations", body)                                               // the address is taken
	a.want(409, "POST", "/api/organizations", merge(body, J{"AdminEmail": "other@acme.test"})) // so is the name
	if n := countUsers(t, st); n != 1 {
		t.Fatalf("%d accounts", n)
	}

	// The panel lists it with its limits and owner.
	orgs := a.ok("GET", "/api/organizations", nil)["Organizations"].([]any)
	if len(orgs) != 1 {
		t.Fatalf("organizations: %v", orgs)
	}
	o := orgs[0].(J)
	if o["ID"] != res["ID"] || o["Name"] != "Acme" || o["MaxMembers"].(float64) != 100 || o["MaxSpace"].(float64) != float64(int64(500)<<30) ||
		o["Members"].(float64) != 1 || o["Owner"] != "dana@acme.test" {
		t.Fatalf("listed: %v", o)
	}
	found := false
	for _, e := range a.ok("GET", "/api/audit", nil)["Events"].([]any) {
		found = found || e.(J)["Action"] == "operator.org_create" && e.(J)["TenantID"] == res["ID"]
	}
	if !found {
		t.Fatal("creating the organization is not in the audit log")
	}

	// The administrator signs in with the one-time password and owns it.
	dana := c
	if status, r := dana.login("dana@acme.test", password); status != 200 {
		t.Fatalf("sign-in with the one-time password: %d %v", status, r)
	}
	org := dana.ok("GET", "/core/v4/organizations", nil)["Organization"].(J)
	if org["Name"] != "Acme" || org["MaxMembers"].(float64) != 100 || org["HasKeys"].(float64) != 0 {
		t.Fatalf("the organization as its administrator sees it: %v", org)
	}
	me := dana.ok("GET", "/core/v4/members/me", nil)["Member"].(J)
	if me["Role"].(float64) != 2 || me["Name"] != "Dana" {
		t.Fatalf("the administrator's membership: %v", me)
	}
	u := dana.ok("GET", "/core/v4/users", nil)["User"].(J)
	if u["MaxSpace"].(float64) != 1<<30 || u["Keys"] == nil || len(u["Keys"].([]any)) != 1 {
		t.Fatalf("the administrator's account: %v", u)
	}
	// They can set up the organization's key, which makes it ready for users.
	giveOrgKey(t, dana, password, "Acme")
	if org := dana.ok("GET", "/core/v4/organizations", nil)["Organization"].(J); org["HasKeys"].(float64) != 1 {
		t.Fatalf("after the key: %v", org)
	}
	// And they read their own audit log, where the operator's step shows.
	items := dana.ok("GET", "/account/organization/events/organization?EventTypes[]=operator.org_create", nil)["Items"].([]any)
	if len(items) != 1 || items[0].(J)["UserName"] != "Server operator" {
		t.Fatalf("the operator's step in the organization's log: %v", items)
	}

	// With plans off there are no organizations to create.
	_, _, _, off := newAdminServer(t, server.Config{Plan: server.PlanFree})
	off.want(409, "POST", "/api/organizations", body)
}
