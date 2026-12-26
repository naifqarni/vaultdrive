package server_test

import (
	"strings"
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
	a.want(409, "POST", "/api/organizations", body)                                            // the address is taken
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

// With email set up, the first administrator gets a link to choose their
// own password, and the operator never holds a password of theirs.
func TestAdminCreateOrganizationInvite(t *testing.T) {
	mails := make(fakeMailer, 8)
	c, st, _, a := newAdminServer(t, server.Config{SignupQuota: 1 << 30, Mailer: mails, PublicURL: "https://drive.example.test",
		Domain: "example.test", BrandName: "Vault"})
	body := J{"Name": "Acme", "AdminEmail": "dana@acme.test", "AdminName": "Dana"}

	// An address on the server's own domain receives no mail: asking for
	// the invitation is refused, and without asking it falls back to the
	// one-time password, saying why.
	a.want(400, "POST", "/api/organizations", merge(body, J{"AdminEmail": "dana@example.test", "Invite": true}))
	local := a.ok("POST", "/api/organizations", merge(body, J{"Name": "Local", "AdminEmail": "dana@example.test"}))
	if local["Invited"] != false || local["TemporaryPassword"] == nil || local["InviteUnavailable"] == "" {
		t.Fatalf("an address mail cannot reach: %v", local)
	}
	// The operator can still choose the one-time password.
	if asked := a.ok("POST", "/api/organizations", merge(body, J{"Name": "Asked", "AdminEmail": "erin@acme.test", "Invite": false})); asked["Invited"] != false || asked["TemporaryPassword"] == nil {
		t.Fatalf("password asked for: %v", asked)
	}

	res := a.ok("POST", "/api/organizations", body)
	if res["Invited"] != true || res["TemporaryPassword"] != nil || res["AdminEmail"] != "dana@acme.test" || res["InviteSent"] != false {
		t.Fatalf("created: %v", res)
	}
	orgID := res["ID"].(string)
	// Nothing is emailed until the operator sends the invitation, once
	// the organization's setup looks right; its 7 days start then.
	mails.none(t)
	listed := func() J {
		for _, o := range a.ok("GET", "/api/organizations", nil)["Organizations"].([]any) {
			if o.(J)["ID"] == orgID {
				return o.(J)
			}
		}
		t.Fatal("the organization is not listed")
		return nil
	}
	if o := listed(); o["OwnerPending"] != true || o["InviteSentTime"].(float64) != 0 {
		t.Fatalf("before sending: %v", o)
	}
	sent := a.ok("POST", "/api/organizations/"+orgID+"/invite", nil)
	if sent["AdminEmail"] != "dana@acme.test" || sent["ExpireTime"].(float64)-sent["SentTime"].(float64) != 7*24*3600 {
		t.Fatalf("sent: %v", sent)
	}
	if o := listed(); o["InviteSentTime"] != sent["SentTime"] || o["InviteExpireTime"] != sent["ExpireTime"] {
		t.Fatalf("after sending: %v", o)
	}
	first := mails.next(t)
	if first.to != "dana@acme.test" || first.subject != `Set up "Acme" on Vault` || !strings.Contains(first.body, "https://account.example.test/join#token=") {
		t.Fatalf("invitation email: %+v", first)
	}
	a.want(409, "POST", "/api/organizations", merge(body, J{"Name": "Again"})) // the address is taken
	pending := func() any {
		for _, o := range a.ok("GET", "/api/organizations", nil)["Organizations"].([]any) {
			if o.(J)["ID"] == orgID {
				if o.(J)["Owner"] != "dana@acme.test" || o.(J)["Members"].(float64) != 1 {
					t.Fatalf("listed: %v", o)
				}
				return o.(J)["OwnerPending"]
			}
		}
		t.Fatal("the organization is not listed")
		return nil
	}
	if pending() != true {
		t.Fatal("the invited administrator is not shown as pending")
	}

	// Nobody can sign in to the account before the link is used.
	anon := c.as("", "")
	if status, _ := anon.login("dana@acme.test", "anything at all"); status == 200 {
		t.Fatal("signed in to an account that has no password yet")
	}

	// Send again: a new link, and the old one stops working.
	a.want(409, "POST", "/api/organizations/"+local["ID"].(string)+"/invite", nil)
	a.want(409, "POST", "/api/organizations/nope/invite", nil)
	if again := a.ok("POST", "/api/organizations/"+orgID+"/invite", nil); again["AdminEmail"] != "dana@acme.test" {
		t.Fatalf("sent again: %v", again)
	}
	token := joinToken(t, mails.next(t))
	anon.refused("POST", "/core/v4/auth/jwt", J{"Token": joinToken(t, first)}, 422, 2001)

	// The administrator chooses a password; their browser makes the keys.
	if status, r := joinWith(t, anon, token, "dana's own password", nil); status != 200 {
		t.Fatalf("join: %d %v", status, r)
	}
	anon.refused("POST", "/core/v4/auth/jwt", J{"Token": token}, 422, 2001)
	a.want(409, "POST", "/api/organizations/"+orgID+"/invite", nil)
	if pending() != false {
		t.Fatal("still pending after joining")
	}
	dana := c.as("", "")
	if status, r := dana.login("dana@acme.test", "dana's own password"); status != 200 {
		t.Fatalf("sign in after joining: %v", r)
	}
	if org := dana.ok("GET", "/core/v4/organizations", nil)["Organization"].(J); org["Name"] != "Acme" {
		t.Fatalf("organization: %v", org)
	}
	if u := dana.ok("GET", "/core/v4/users", nil)["User"].(J); u["Role"].(float64) != 2 || u["Private"].(float64) != 1 {
		t.Fatalf("user: %v", u)
	}
	var tenant string
	st.SystemQ("test").QueryRow(`SELECT tenant_id FROM users WHERE name='dana@acme.test'`).Scan(&tenant)
	if tenant != orgID {
		t.Fatalf("tenant %q, want %q", tenant, orgID)
	}
}
