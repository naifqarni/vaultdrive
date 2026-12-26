package server_test

import (
	"net/http"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// from is a copy of c whose requests come from ip, through the trusted
// loopback proxy of the tests.
func from(c *client, ip string) *client {
	cp := *c
	cp.xff = ip
	return &cp
}

// An organization's administrator limits where its members may reach the
// server from: every signed-in request and every block transfer from
// another address is refused, other organizations are untouched, and the
// administrator cannot lock themselves out.
func TestOrganizationNetworkAllowList(t *testing.T) {
	alice, bob, carol, mallory, st, orgID := newOrgWithMembers(t)
	v, root := carol.bootstrap()
	linkID, revID, verCode := carol.createDraftFile(v, root, "plan.txt", "")
	carol.uploadRevisionBlocks(v, linkID, revID, verCode, [][]byte{randBytes(2000)})
	carol.commitRevision(v, linkID, revID)

	carol.refused("GET", "/core/v4/organizations/networks", nil, 403, 2011)
	carol.refused("PUT", "/core/v4/organizations/networks", J{"Enabled": 0, "Networks": []J{}}, 403, 2011)
	got := alice.ok("GET", "/core/v4/organizations/networks", nil)["Networks"].(J)
	if got["Enabled"].(float64) != 0 || len(got["Networks"].([]any)) != 0 || got["YourIP"] != "127.0.0.1" {
		t.Fatalf("before: %v", got)
	}

	// Checked input.
	for _, bad := range []J{
		{"Enabled": 1, "Networks": []J{}},
		{"Enabled": 1, "Networks": []J{{"CIDR": "not a network"}}},
		{"Enabled": 1, "Networks": []J{{"CIDR": "0.0.0.0/0"}}},
		{"Enabled": 2, "Networks": []J{{"CIDR": "127.0.0.1"}}},
	} {
		alice.refused("PUT", "/core/v4/organizations/networks", bad, 422, 2001)
	}
	// A list without the address it is saved from would lock its author out.
	alice.refused("PUT", "/core/v4/organizations/networks", J{"Enabled": 1, "Networks": []J{{"CIDR": "198.51.100.0/24"}}}, 422, 2011)

	office := from(alice, "198.51.100.20")
	saved := office.ok("PUT", "/core/v4/organizations/networks", J{"Enabled": 1, "Networks": []J{
		{"CIDR": "198.51.100.7/24", "Label": "Head office"}, {"CIDR": "2001:db8::1"}, {"CIDR": "198.51.100.0/24"},
	}})["Networks"].(J)
	list := saved["Networks"].([]any)
	if saved["Enabled"].(float64) != 1 || len(list) != 2 || list[0].(J)["CIDR"] != "198.51.100.0/24" || list[0].(J)["Label"] != "Head office" ||
		list[1].(J)["CIDR"] != "2001:db8::1/128" || saved["YourIP"] != "198.51.100.20" {
		t.Fatalf("saved: %v", saved)
	}

	// Members, administrators included, from outside the list.
	for _, c := range []*client{alice, bob, carol, from(carol, "203.0.113.5")} {
		c.refused("GET", "/core/v4/users", nil, 403, 2011)
	}
	carol.refused("GET", "/core/v4/users", nil, 403, 2011)
	for _, ip := range []string{"198.51.100.9", "2001:db8::1"} {
		from(carol, ip).ok("GET", "/core/v4/users", nil)
	}
	mallory.ok("GET", "/core/v4/users", nil)
	// Signing in with the password is refused there too, before any session.
	if status, res := from(carol.as("", ""), "203.0.113.5").login("carol", "correct horse"); status != 403 || res["Code"] != 2011.0 {
		t.Fatalf("password sign-in from outside: %d %v", status, res)
	}

	// Each refused account and address is audited once a minute.
	var refusals int
	st.DB.QueryRow(`SELECT COUNT(*) FROM audit_events WHERE tenant_id=? AND action='auth.network_refused'`, orgID).Scan(&refusals)
	if refusals != 4 { // alice, bob and carol from 127.0.0.1, carol from 203.0.113.5 (her sign-in too, within the minute)
		t.Fatalf("%d refusals audited", refusals)
	}
	if ev := office.ok("GET", "/account/organization/events/organization?EventTypes[]=organization.networks_change", nil)["Items"].([]any); len(ev) != 1 {
		t.Fatalf("change not audited: %v", ev)
	}

	// Blocks: a download URL handed out inside the office does not work
	// from outside it.
	inside := from(carol, "198.51.100.9")
	blocks := inside.ok("GET", "/drive/v2/volumes/"+v+"/files/"+linkID+"/revisions/"+revID, nil)["Revision"].(J)["Blocks"].([]any)
	block := blocks[0].(J)
	fetch := func(ip string) int {
		req, _ := http.NewRequest("GET", block["BareURL"].(string), nil)
		req.Header.Set("pm-storage-token", block["Token"].(string))
		req.Header.Set("X-Forwarded-For", ip)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if in, out := fetch("198.51.100.9"), fetch("203.0.113.5"); in != 200 || out != 403 {
		t.Fatalf("block download inside %d, outside %d", in, out)
	}

	// Guests are left out unless the list includes them.
	st.DB.Exec(`UPDATE users SET guest_of=? WHERE name='carol'`, orgID)
	from(carol, "203.0.113.6").ok("GET", "/core/v4/users", nil)
	office.ok("PUT", "/core/v4/organizations/networks", J{"Enabled": 1, "IncludeGuests": 1, "Networks": []J{{"CIDR": "198.51.100.0/24"}}})
	from(carol, "203.0.113.6").refused("GET", "/core/v4/users", nil, 403, 2011)
	st.DB.Exec(`UPDATE users SET guest_of='' WHERE name='carol'`)

	// Turned off, from inside, everyone is back.
	office.ok("PUT", "/core/v4/organizations/networks", J{"Enabled": 0, "Networks": []J{{"CIDR": "198.51.100.0/24"}}})
	carol.ok("GET", "/core/v4/users", nil)
	alice.ok("GET", "/core/v4/users", nil)
}

// The server operator turns off a list that locked an organization out.
func TestOperatorTurnsOffNetworkList(t *testing.T) {
	c, st, _, a := newAdminServer(t, server.Config{})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	if status, res := c.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	c.ok("GET", "/core/v4/organizations", nil)
	var orgID string
	st.DB.QueryRow(`SELECT tenant_id FROM users WHERE name='alice'`).Scan(&orgID)
	a.want(404, "DELETE", "/api/organizations/"+orgID+"/networks", a.confirm(st, nil))

	office := from(c, "198.51.100.20")
	office.ok("PUT", "/core/v4/organizations/networks", J{"Enabled": 1, "Networks": []J{{"CIDR": "198.51.100.20"}}})
	c.refused("GET", "/core/v4/users", nil, 403, 2011)
	if got := a.ok("GET", "/api/organizations/"+orgID+"/networks", nil); got["Enabled"].(float64) != 1 || len(got["Networks"].([]any)) != 1 {
		t.Fatalf("operator view: %v", got)
	}
	// It takes the operator's password and a fresh code.
	a.want(400, "DELETE", "/api/organizations/"+orgID+"/networks", nil)
	a.want(403, "DELETE", "/api/organizations/"+orgID+"/networks", J{"Password": "wrong password!", "Code": "000000"})
	c.refused("GET", "/core/v4/users", nil, 403, 2011)
	a.ok("DELETE", "/api/organizations/"+orgID+"/networks", a.confirm(st, nil))
	c.ok("GET", "/core/v4/users", nil)
	// The list is kept, off, for the administrator to fix.
	if got := a.ok("GET", "/api/organizations/"+orgID+"/networks", nil); got["Enabled"].(float64) != 0 || len(got["Networks"].([]any)) != 1 {
		t.Fatalf("operator view after: %v", got)
	}
	a.want(404, "DELETE", "/api/organizations/"+orgID+"/networks", a.confirm(st, nil))
	var n int
	st.DB.QueryRow(`SELECT COUNT(*) FROM audit_events WHERE tenant_id=? AND action='operator.org_networks_off'`, orgID).Scan(&n)
	if n != 1 {
		t.Fatalf("operator change audited %d times", n)
	}
}
