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
		if _, err := st.DB.Exec(q, args...); err != nil {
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
