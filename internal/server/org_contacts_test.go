package server_test

import (
	"strings"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
)

// TestOrganizationContacts: the members of the caller's organization are
// read-only contacts and a contact group, in every contacts listing the
// clients read for people autocomplete; nobody outside the organization, nor
// a disabled or suspended member, is listed, and a personal contact for the
// same address wins.
func TestOrganizationContacts(t *testing.T) {
	alice, st := newServer(t)
	ids := map[string]string{}
	for _, n := range []string{"alice", "bob", "carol", "dave", "erin", "frank"} {
		id, err := account.Create(st, account.Params{Name: n, Email: n + "@example.test", Password: []byte("password " + n), MaxSpace: 1 << 20})
		if err != nil {
			t.Fatal(err)
		}
		ids[n] = id
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := st.SystemQ("test").Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	// Acme: Alice (owner), Bob and Frank (members), Carol (disabled), Erin
	// (suspended). Dave is on his own.
	exec(`INSERT INTO organizations(id,name,created) VALUES('org-acme','Acme',1)`)
	for i, m := range []struct {
		name  string
		state int
	}{{"alice", 1}, {"bob", 1}, {"carol", 0}, {"erin", 1}, {"frank", 1}} {
		exec(`INSERT INTO org_members(id,org_id,user_id,role,private,state,owner,created) VALUES(?,?,?,?,1,?,?,?)`,
			"m-"+m.name, "org-acme", ids[m.name], 1, m.state, map[bool]int{true: 1}[i == 0], 100+i)
	}
	exec(`UPDATE users SET suspended=1 WHERE id=?`, ids["erin"])
	exec(`INSERT INTO address_settings(address_id,display_name,signature) SELECT id,'Bob, the Builder','' FROM addresses WHERE user_id=?`, ids["bob"])

	if status, res := alice.login("alice", "password alice"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	emails := func(c *client, query string) (float64, []string) {
		t.Helper()
		res := c.ok("GET", "/contacts/v4/contacts/emails"+query, nil)
		var out []string
		for _, e := range res["ContactEmails"].([]any) {
			out = append(out, e.(J)["Name"].(string)+" <"+e.(J)["Email"].(string)+">")
		}
		return res["Total"].(float64), out
	}
	total, got := emails(alice, "?Page=0&PageSize=100")
	if want := "Bob, the Builder <bob@example.test>|frank <frank@example.test>"; total != 2 || strings.Join(got, "|") != want {
		t.Fatalf("alice's contact emails: %v %v, want %s", total, got, want)
	}
	all := alice.ok("GET", "/contacts/v4/emails", nil)["ContactEmails"].([]any)
	bobEmail := all[0].(J)
	if bobEmail["IsProton"].(float64) != 1 || bobEmail["ContactID"] != "org-c-m-bob" || bobEmail["LabelIDs"].([]any)[0] != "org-g-org-acme" {
		t.Fatalf("org contact email: %v", bobEmail)
	}
	if total, got := emails(alice, "?Email=FRANK@example.test"); total != 1 || len(got) != 1 {
		t.Fatalf("filter by email: %v %v", total, got)
	}

	// Contacts and the contact group.
	list := alice.ok("GET", "/contacts/v4/contacts", nil)
	if list["Total"].(float64) != 2 || len(list["Contacts"].([]any)) != 2 {
		t.Fatalf("contacts: %v", list)
	}
	ct := alice.ok("GET", "/contacts/v4/contacts/org-c-m-bob", nil)["Contact"].(J)
	card := ct["Cards"].([]any)[0].(J)
	if ct["Name"] != "Bob, the Builder" || card["Type"].(float64) != 0 || !strings.Contains(card["Data"].(string), `FN;PREF=1:Bob\, the Builder`) {
		t.Fatalf("org contact: %v", ct)
	}
	groups := alice.ok("GET", "/core/v4/labels?Type=2", nil)["Labels"].([]any)
	if len(groups) != 1 || groups[0].(J)["Name"] != "Acme" || groups[0].(J)["ID"] != "org-g-org-acme" {
		t.Fatalf("contact groups: %v", groups)
	}
	if got := alice.ok("GET", "/core/v4/labels?Type=1", nil)["Labels"].([]any); len(got) != 0 {
		t.Fatalf("folder labels: %v", got)
	}

	// Read-only.
	if status, _ := alice.call("PUT", "/contacts/v4/contacts/org-c-m-bob", J{"Cards": []J{{"Type": 0, "Data": "BEGIN:VCARD\r\nFN:x\r\nEND:VCARD"}}}); status != 422 {
		t.Fatalf("%s: %d", "/contacts/v4/contacts/org-c-m-bob", status)
	}
	del := alice.ok("PUT", "/contacts/v4/contacts/delete", J{"IDs": []string{"org-c-m-bob"}})["Responses"].([]any)
	if del[0].(J)["Response"].(J)["Code"].(float64) == 1000 {
		t.Fatalf("deleted an organization contact: %v", del)
	}
	// Nobody else's: a disabled, suspended, or foreign member, or oneself.
	for _, id := range []string{"org-c-m-carol", "org-c-m-erin", "org-c-m-alice", "org-c-nope"} {
		if status, _ := alice.call("GET", "/contacts/v4/contacts/"+id, nil); status != 422 {
			t.Fatalf("%s: %d", "/contacts/v4/contacts/"+id, status)
		}
		if status, _ := alice.call("PUT", "/contacts/v4/contacts/"+id, J{"Cards": []J{{"Type": 0, "Data": "BEGIN:VCARD\r\nFN:x\r\nEND:VCARD"}}}); status != 422 {
			t.Fatalf("%s: %d", "/contacts/v4/contacts/"+id, status)
		}
	}

	// A personal contact for Frank replaces his organization entry.
	personal := J{"Type": 0, "Data": "BEGIN:VCARD\r\nVERSION:4.0\r\nFN:Frankie\r\nEMAIL:frank@example.test\r\nEND:VCARD"}
	alice.ok("POST", "/contacts/v4/contacts", J{"Contacts": []J{{"Cards": []J{personal}}}, "Overwrite": 0, "Labels": 0})
	if total, got := emails(alice, ""); total != 2 || strings.Join(got, "|") != "Frankie <frank@example.test>|Bob, the Builder <bob@example.test>" {
		t.Fatalf("with a personal contact: %v %v", total, got)
	}
	// Paging runs through personal entries, then the organization's.
	for page, want := range []string{"Frankie <frank@example.test>", "Bob, the Builder <bob@example.test>", ""} {
		total, got := emails(alice, "?PageSize=1&Page="+string(rune('0'+page)))
		if total != 2 || strings.Join(got, "") != want {
			t.Fatalf("page %d: %v %v, want %q", page, total, got, want)
		}
	}
	for page, want := range []int{1, 1, 0} {
		res := alice.ok("GET", "/contacts/v4/contacts?PageSize=1&Page="+string(rune('0'+page)), nil)
		if res["Total"].(float64) != 2 || len(res["Contacts"].([]any)) != want {
			t.Fatalf("contacts page %d: %v", page, res)
		}
	}

	// Bob sees Alice and Frank; Dave, outside, sees nobody and can't read
	// Acme's contacts or group.
	bob := alice.as("", "")
	if status, res := bob.login("bob", "password bob"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	if total, got := emails(bob, ""); total != 2 || strings.Join(got, "|") != "alice <alice@example.test>|frank <frank@example.test>" {
		t.Fatalf("bob's contact emails: %v %v", total, got)
	}
	dave := alice.as("", "")
	if status, res := dave.login("dave", "password dave"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	if total, got := emails(dave, ""); total != 0 || len(got) != 0 {
		t.Fatalf("dave's contact emails: %v %v", total, got)
	}
	if got := dave.ok("GET", "/core/v4/labels", nil)["Labels"].([]any); len(got) != 0 {
		t.Fatalf("dave's labels: %v", got)
	}
	if status, _ := dave.call("GET", "/contacts/v4/contacts/org-c-m-bob", nil); status != 422 {
		t.Fatalf("%s: %d", "/contacts/v4/contacts/org-c-m-bob", status)
	}
}

// TestContactGroupsAndTeams: contact groups are personal until their owner
// makes them a team; a team is then seen, with its organization members, by
// the members in the owner's organization, managed only by its owner and
// the organization's admins in it, announced on the core event stream, and
// never seen outside the organization.
func TestContactGroupsAndTeams(t *testing.T) {
	alice, st := newServer(t)
	ids := map[string]string{}
	for _, n := range []string{"alice", "bob", "frank", "dave"} {
		id, err := account.Create(st, account.Params{Name: n, Email: n + "@example.test", Password: []byte("password " + n), MaxSpace: 1 << 20})
		if err != nil {
			t.Fatal(err)
		}
		ids[n] = id
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := st.SystemQ("test").Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`INSERT INTO organizations(id,name,created) VALUES('org-acme','Acme',1)`)
	for i, m := range []struct {
		name string
		role int
	}{{"alice", 1}, {"bob", 1}, {"frank", 2}} {
		exec(`INSERT INTO org_members(id,org_id,user_id,role,private,state,owner,created) VALUES(?,?,?,?,1,1,0,?)`,
			"m-"+m.name, "org-acme", ids[m.name], m.role, 100+i)
	}
	users := map[string]*client{"alice": alice}
	for _, n := range []string{"alice", "bob", "frank", "dave"} {
		if users[n] == nil {
			users[n] = alice.as("", "")
		}
		if status, res := users[n].login(n, "password "+n); status != 200 {
			t.Fatalf("login %s: %v", n, res)
		}
	}
	bob, frank, dave := users["bob"], users["frank"], users["dave"]
	groupNames := func(c *client) string {
		t.Helper()
		var out []string
		for _, l := range c.ok("GET", "/core/v4/labels?Type=2", nil)["Labels"].([]any) {
			out = append(out, l.(J)["Name"].(string))
		}
		return strings.Join(out, "|")
	}
	inGroup := func(c *client, id string) string {
		t.Helper()
		var out []string
		res := c.ok("GET", "/contacts/v4/contacts/emails?LabelID="+id, nil)
		for _, e := range res["ContactEmails"].([]any) {
			out = append(out, e.(J)["Email"].(string))
		}
		if int(res["Total"].(float64)) != len(out) {
			t.Fatalf("total %v for %v", res["Total"], out)
		}
		return strings.Join(out, "|")
	}
	latest := func(c *client) string {
		return c.ok("GET", "/core/v4/events/latest", nil)["EventID"].(string)
	}
	groupEvent := func(c *client, since, id string) (float64, J) {
		t.Helper()
		res := c.ok("GET", "/core/v4/events/"+since, nil)
		labels, _ := res["Labels"].([]any)
		for _, l := range labels {
			if l.(J)["ID"] == id {
				return res["Refresh"].(float64), l.(J)
			}
		}
		return res["Refresh"].(float64), nil
	}

	// A personal group with a colleague and an outsider.
	zed := alice.ok("POST", "/contacts/v4/contacts", J{"Contacts": []J{{"Cards": []J{{"Type": 0, "Data": "BEGIN:VCARD\r\nFN:Zed\r\nEMAIL:zed@outside.test\r\nEND:VCARD"}}}}})["Responses"].([]any)[0].(J)["Response"].(J)["Contact"].(J)
	zedEmail := zed["ContactEmails"].([]any)[0].(J)["ID"].(string)
	design := alice.ok("POST", "/core/v4/labels", J{"Name": "Design", "Color": "#ff0000", "Type": 2})["Label"].(J)
	gid := design["ID"].(string)
	if design["Team"].(float64) != 0 {
		t.Fatalf("new group: %v", design)
	}
	bobSince := latest(bob)
	res := alice.ok("PUT", "/contacts/v4/contacts/emails/label", J{"LabelID": gid, "ContactEmailIDs": []string{"org-e-m-bob", zedEmail, "nope"}})["Responses"].([]any)
	if len(res) != 3 || res[2].(J)["Response"].(J)["Code"].(float64) == 1000 {
		t.Fatalf("label: %v", res)
	}
	if got := inGroup(alice, gid); got != "zed@outside.test|bob@example.test" {
		t.Fatalf("alice's group: %s", got)
	}
	if got := alice.ok("GET", "/contacts/v4/contacts?LabelID="+gid, nil)["Total"].(float64); got != 2 {
		t.Fatalf("contacts in group: %v", got)
	}
	if got := groupNames(bob); got != "Acme" {
		t.Fatalf("bob sees a personal group: %s", got)
	}
	if _, ev := groupEvent(bob, bobSince, gid); ev != nil && ev["Action"].(float64) != 0 {
		t.Fatalf("bob was told about a personal group: %v", ev)
	}
	if status, _ := bob.call("PUT", "/core/v4/labels/"+gid, J{"Name": "Mine", "Color": "#000000"}); status != 422 {
		t.Fatalf("bob renamed alice's group: %d", status)
	}

	// Made a team: Bob sees it with Alice in it, not the outsider.
	bobSince = latest(bob)
	if l := alice.ok("PUT", "/core/v4/labels/"+gid, J{"Name": "Design", "Color": "#ff0000", "Team": 1})["Label"].(J); l["Team"].(float64) != 1 {
		t.Fatalf("team: %v", l)
	}
	if refresh, ev := groupEvent(bob, bobSince, gid); refresh != 2 || ev == nil || ev["Action"].(float64) != 2 || ev["Label"].(J)["Name"] != "Design" {
		t.Fatalf("bob's event: %v %v", refresh, ev)
	}
	if got := groupNames(bob); got != "Acme|Design" && got != "Design|Acme" {
		t.Fatalf("bob's groups: %s", got)
	}
	if got := inGroup(bob, gid); got != "alice@example.test" {
		t.Fatalf("bob's view of the team: %s", got)
	}
	ct := bob.ok("GET", "/contacts/v4/contacts/org-c-m-alice", nil)["Contact"].(J)
	if !strings.Contains(strings.Join(anyStrings(ct["LabelIDs"]), ","), gid) {
		t.Fatalf("alice's contact for bob: %v", ct)
	}
	// Read-only for Bob.
	if status, _ := bob.call("PUT", "/core/v4/labels/"+gid, J{"Name": "Mine", "Color": "#000000"}); status != 422 {
		t.Fatalf("bob renamed the team: %d", status)
	}
	if status, _ := bob.call("PUT", "/contacts/v4/contacts/emails/label", J{"LabelID": gid, "ContactEmailIDs": []string{"org-e-m-frank"}}); status != 422 {
		t.Fatalf("bob added to the team: %d", status)
	}
	if status, _ := bob.call("DELETE", "/core/v4/labels/"+gid, nil); status != 422 {
		t.Fatalf("bob deleted the team: %d", status)
	}
	// Frank, an admin outside the team, doesn't see it; once in, manages it.
	if got := groupNames(frank); got != "Acme" {
		t.Fatalf("frank's groups: %s", got)
	}
	alice.ok("PUT", "/contacts/v4/contacts/label", J{"LabelID": gid, "ContactIDs": []string{"org-c-m-frank"}})
	// Only if his roles may change groups: a Security Admin may not.
	frankRole := func(q string) {
		t.Helper()
		if _, err := st.SystemQ("test").Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	frankRole(`INSERT INTO org_role_assignments(member_id, role_id, created)
		SELECT id, 'predefined-security-admin', 1 FROM org_members WHERE user_id=(SELECT id FROM users WHERE name='frank')`)
	if status, _ := frank.call("PUT", "/core/v4/labels/"+gid, J{"Name": "Frank's", "Color": "#00ff00", "Team": 1}); status != 422 {
		t.Fatalf("a Security Admin changed another member's team: %d", status)
	}
	frankRole(`DELETE FROM org_role_assignments WHERE role_id='predefined-security-admin'`)
	frank.ok("PUT", "/core/v4/labels/"+gid, J{"Name": "Design team", "Color": "#00ff00", "Team": 1})
	if got := inGroup(bob, gid); got != "alice@example.test|frank@example.test" {
		t.Fatalf("bob's view after frank joined: %s", got)
	}
	if got := groupNames(alice); !strings.Contains(got, "Design team") {
		t.Fatalf("alice's groups: %s", got)
	}
	// Removing Bob takes it away from him.
	bobSince = latest(bob)
	alice.ok("PUT", "/contacts/v4/contacts/emails/unlabel", J{"LabelID": gid, "ContactEmailIDs": []string{"org-e-m-bob"}})
	if _, ev := groupEvent(bob, bobSince, gid); ev == nil || ev["Action"].(float64) != 0 {
		t.Fatalf("bob's removal event: %v", ev)
	}
	if got := groupNames(bob); got != "Acme" {
		t.Fatalf("bob's groups after removal: %s", got)
	}

	// Dave, outside, sees none of it and can't touch it.
	if got := groupNames(dave); got != "" {
		t.Fatalf("dave's groups: %s", got)
	}
	for _, r := range []struct {
		method, path string
		body         J
	}{
		{"PUT", "/core/v4/labels/" + gid, J{"Name": "x", "Color": "#000000"}},
		{"DELETE", "/core/v4/labels/" + gid, nil},
		{"PUT", "/contacts/v4/contacts/emails/label", J{"LabelID": gid, "ContactEmailIDs": []string{"x"}}},
		{"PUT", "/contacts/v4/contacts/unlabel", J{"LabelID": gid, "ContactIDs": []string{"x"}}},
		{"PUT", "/core/v4/labels/org-g-org-acme", J{"Name": "x", "Color": "#000000"}},
	} {
		if status, _ := dave.call(r.method, r.path, r.body); status != 422 {
			t.Fatalf("dave %s %s: %d", r.method, r.path, status)
		}
	}
	if got := inGroup(dave, gid); got != "" {
		t.Fatalf("dave's view of the team: %s", got)
	}

	// Export: the contacts in the group, with their cards.
	exp := alice.ok("GET", "/contacts/v4/contacts/export?LabelID="+gid+"&Page=0&PageSize=50", nil)
	if exp["Total"].(float64) != 2 || len(exp["Contacts"].([]any)[0].(J)["Cards"].([]any)) == 0 {
		t.Fatalf("export: %v", exp)
	}
	alice.ok("PUT", "/contacts/v4/contacts/unlabel", J{"LabelID": gid, "ContactIDs": []string{zed["ID"].(string)}})
	if got := inGroup(alice, gid); got != "frank@example.test" {
		t.Fatalf("after unlabel: %s", got)
	}
	// Names are checked before a group is made.
	if status, _ := alice.call("GET", "/core/v4/labels/available?Name=Design+team&Type=2", nil); status != 422 {
		t.Fatalf("taken name: %d", status)
	}
	alice.ok("GET", "/core/v4/labels/available?Name=Other&Type=2", nil)

	// The owner deletes it (as the Contacts panel does, in bulk); members are told.
	frankSince := latest(frank)
	del := alice.ok("DELETE", "/core/v4/labels", J{"LabelIDs": []string{gid, "org-g-org-acme"}})["Responses"].([]any)
	if del[0].(J)["Response"].(J)["Code"].(float64) != 1000 || del[1].(J)["Response"].(J)["Code"].(float64) == 1000 {
		t.Fatalf("bulk delete: %v", del)
	}
	if _, ev := groupEvent(frank, frankSince, gid); ev == nil || ev["Action"].(float64) != 0 {
		t.Fatalf("frank's deletion event: %v", ev)
	}
	var n int
	if err := st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM contact_group_members WHERE label_id=?`, gid).Scan(&n); err != nil || n != 0 {
		t.Fatalf("members outlived their group: %d %v", n, err)
	}

	// Clearing contacts removes the caller's own, not the organization's.
	alice.ok("DELETE", "/contacts/v4/contacts", nil)
	if got := alice.ok("GET", "/contacts/v4/contacts", nil)["Total"].(float64); got != 2 {
		t.Fatalf("contacts after clearing: %v", got)
	}
}

func anyStrings(v any) []string {
	var out []string
	for _, x := range v.([]any) {
		out = append(out, x.(string))
	}
	return out
}
