package server_test

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"
)

// An organization's administrators read its audit log in the Account
// app's Activity monitor; nobody else does, and it holds only their own
// organization.
func TestOrganizationAuditLog(t *testing.T) {
	alice, bob, carol, mallory, st, orgID := newOrgWithMembers(t)
	alice.bootstrap()
	drive := alice.ok("POST", "/drive/organization/volumes", orgVolumeBody(alice, "Projects", 2000))["Volume"].(J)
	joinDrive(alice, "alice@example.test", drive["Share"].(J)["ShareID"].(string), carol, "carol@example.test", 6)
	alice.ok("PUT", "/core/v4/members/m-carol/quota", J{"MaxSpace": 1 << 19})
	mallory.bootstrap()
	mallory.ok("POST", "/drive/organization/volumes", orgVolumeBody(mallory, "Rival plans", 2000))

	if s := alice.ok("GET", "/core/v4/organizations/settings", nil); s["LogAuth"].(float64) != 1 || s["OrganizationPolicy"].(J)["Enforced"].(float64) != 1 {
		t.Fatalf("settings: %v", s)
	}

	// Administrators only.
	for _, path := range []string{"/account/organization/events/organization", "/account/organization/events/organization/event-types",
		"/account/organization/events/export/organization", "/account/organization/events/auth?Emails[]=carol@example.test"} {
		alice.as("", "").refused("GET", path, nil, 401, 401)
		carol.refused("GET", path, nil, 403, 2011)
	}

	// The Organization tab.
	res := alice.ok("GET", "/account/organization/events/organization", nil)
	byType := map[string]J{}
	for _, it := range res["Items"].([]any) {
		byType[it.(J)["EventType"].(string)] = it.(J)
	}
	if int(res["Total"].(float64)) != len(res["Items"].([]any)) || len(byType) != 3 {
		t.Fatalf("organization events: %v", res)
	}
	made := byType["drive.org_volume_create"]
	if made["EventTypeName"] != "Shared drive created" || made["User"] != "alice@example.test" || made["UserName"] != "alice" {
		t.Fatalf("shared drive event: %v", made)
	}
	if at, err := time.Parse(time.RFC3339, made["Time"].(string)); err != nil || time.Since(at) > time.Minute {
		t.Fatalf("event time: %v", made["Time"])
	}
	if q := byType["member.quota_change"]; q["EventDetail"] != "carol@example.test" {
		t.Fatalf("the quota event names the member by %v", q["EventDetail"])
	}
	if byType["drive.share_invite"] == nil || byType["auth.login"] != nil {
		t.Fatalf("event types listed: %v", byType)
	}
	for _, it := range res["Items"].([]any) {
		if strings.Contains(it.(J)["User"].(string), "mallory") {
			t.Fatalf("another organization's event: %v", it)
		}
	}

	// Filters, order and pages.
	count := func(c *client, query string) int {
		t.Helper()
		return len(c.ok("GET", "/account/organization/events/organization?"+query, nil)["Items"].([]any))
	}
	past := url.QueryEscape(time.Now().Add(-time.Hour).Format(time.RFC3339))
	next := url.QueryEscape(time.Now().Add(time.Hour).Format(time.RFC3339))
	for query, want := range map[string]int{
		"EventTypes[]=member.quota_change": 1, "EventTypes[]=auth.login": 0, "Email=alice@example.test": 3, "Email=carol@example.test": 0,
		"Search=m-carol": 1, "StartTime=" + past + "&EndTime=" + next: 3, "StartTime=" + next: 0, "EndTime=" + past: 0, "Page=1": 0,
	} {
		if got := count(alice, query); got != want {
			t.Fatalf("%s: %d events, want %d", query, got, want)
		}
	}
	first := alice.ok("GET", "/account/organization/events/organization?Sort=asc", nil)["Items"].([]any)[0].(J)
	if first["EventType"] != "drive.org_volume_create" {
		t.Fatalf("oldest first: %v", first)
	}
	// Another administrator of the same organization sees the same log;
	// another organization's sees its own.
	if got := count(bob, ""); got != 3 {
		t.Fatalf("bob sees %d events", got)
	}
	if got := count(mallory, ""); got != 1 {
		t.Fatalf("mallory sees %d events", got)
	}
	var tenants int
	st.SystemQ("test").QueryRow(`SELECT COUNT(DISTINCT tenant_id) FROM audit_events`).Scan(&tenants)
	if tenants < 2 || orgID == "" {
		t.Fatalf("the log holds %d organizations", tenants)
	}

	types := alice.ok("GET", "/account/organization/events/organization/event-types", nil)["Items"].([]any)
	seen := map[string]bool{}
	for _, it := range types {
		if it.(J)["EventTypeName"] == "" {
			t.Fatalf("event type without a name: %v", it)
		}
		seen[it.(J)["EventType"].(string)] = true
	}
	if !seen["member.delete"] || seen["auth.login"] {
		t.Fatalf("event types: %v", seen)
	}

	// The download.
	status, header, file := alice.callRaw("GET", "/account/organization/events/export/organization?EventTypes[]=member.quota_change", nil, nil)
	lines := strings.Split(strings.TrimSpace(string(file)), "\n")
	if status != 200 || header.Get("X-Pm-Code") != "1000" || !strings.HasPrefix(header.Get("Content-Disposition"), "attachment; filename=") ||
		len(lines) != 2 || !strings.Contains(lines[1], "alice@example.test,alice,User storage changed,carol@example.test") {
		t.Fatalf("export: %d %v\n%s", status, header, file)
	}

	// The Accounts tab: sign-ins of the members asked for, in this organization.
	auth := func(c *client, query string) []any {
		t.Helper()
		return c.ok("GET", "/account/organization/events/auth?"+query, nil)["Items"].([]any)
	}
	if got := auth(alice, ""); len(got) != 0 {
		t.Fatalf("no address asked for: %v", got)
	}
	got := auth(alice, "Emails[]=carol@example.test&PageSize=50&Page=0")
	if len(got) != 1 {
		t.Fatalf("carol's sign-ins: %v", got)
	}
	d := got[0].(J)["Data"].(J)
	if d["Event"].(float64) != 1 || d["Description"] != "Sign in success" || d["User"].(J)["Email"] != "carol@example.test" || d["Time"].(float64) <= 0 || d["IP"] == "" {
		t.Fatalf("sign-in entry: %v", d)
	}
	if got := auth(alice, "Emails[]=carol@example.test&Emails[]=bob@example.test"); len(got) != 2 {
		t.Fatalf("two members: %v", got)
	}
	// Any number of addresses, in any case, is one statement.
	many := "Emails[]=Carol%40Example.test"
	for i := range 2000 {
		many += fmt.Sprintf("&Emails[]=nobody%d@example.test", i)
	}
	if got := auth(alice, many); len(got) != 1 {
		t.Fatalf("carol among 2001 addresses: %v", got)
	}
	if got := auth(alice, "Emails[]=mallory@example.test"); len(got) != 0 {
		t.Fatalf("a sign-in from another organization: %v", got)
	}
	if got := auth(mallory, "Emails[]=carol@example.test"); len(got) != 0 {
		t.Fatalf("another organization reads carol's sign-ins: %v", got)
	}
	if got := auth(alice, "Emails[]=carol@example.test&IP=203.0.113.9"); len(got) != 0 {
		t.Fatalf("another address: %v", got)
	}

	// Always on, and not wiped from here.
	alice.ok("PUT", "/core/v4/organizations/settings/logauth", J{"LogAuth": 1})
	alice.refused("PUT", "/core/v4/organizations/settings/logauth", J{"LogAuth": 0}, 422, 2011)
	alice.refused("DELETE", "/logs/organization/auth", nil, 422, 2011)
	carol.refused("PUT", "/core/v4/organizations/settings/logauth", J{"LogAuth": 1}, 403, 2011)
	carol.refused("DELETE", "/logs/organization/auth", nil, 403, 2011)
	// Setting it is a settings change, logged like the others, and so is
	// the download.
	if got := count(alice, ""); got != 5 {
		t.Fatalf("%d events after the refused wipe", got)
	}
}

// Renaming members, the organization and its shared drives, changing its
// logo and settings, and deleting a shared drive are in the log, named; so
// are the server operator's actions on the organization and its users.
func TestOrganizationAuditLogNamesEveryChange(t *testing.T) {
	alice, _, _, _, _, _ := newOrgWithMembers(t)
	alice.bootstrap()
	drive := alice.ok("POST", "/drive/organization/volumes", orgVolumeBody(alice, "Projects", 2000))["Volume"].(J)["VolumeID"].(string)
	alice.ok("PUT", "/core/v4/members/m-carol/name", J{"Name": "Carol C"})
	alice.ok("PUT", "/core/v4/organizations/name", J{"Name": "Acme"})
	alice.ok("PUT", "/core/v4/organizations/settings", J{"MailCategoryViewEnabled": false})
	alice.ok("PUT", "/drive/organization/volumes/"+drive, J{"VolumeName": "Projects 2027"})
	alice.ok("DELETE", "/drive/organization/volumes/"+drive, nil)

	names := map[string]string{}
	for _, it := range alice.ok("GET", "/account/organization/events/organization", nil)["Items"].([]any) {
		names[it.(J)["EventType"].(string)] = it.(J)["EventTypeName"].(string)
	}
	for action, name := range map[string]string{
		"member.rename":                "User renamed",
		"organization.rename":          "Organization renamed",
		"organization.settings_change": "Organization settings changed",
		"drive.org_volume_rename":      "Shared drive renamed",
		"drive.org_volume_delete":      "Shared drive deleted",
	} {
		if names[action] != name {
			t.Errorf("%s: logged as %q, want %q (log: %v)", action, names[action], name, names)
		}
	}

	types := map[string]bool{}
	for _, it := range alice.ok("GET", "/account/organization/events/organization/event-types", nil)["Items"].([]any) {
		types[it.(J)["EventType"].(string)] = true
	}
	for _, a := range []string{"operator.user_suspend", "operator.user_unsuspend", "operator.user_quota", "operator.org_suspend",
		"operator.org_unsuspend", "operator.org_domain", "drive.public_link_code_sent", "organization.logo_change"} {
		if !types[a] {
			t.Errorf("%s is not among the event types the Organization tab offers", a)
		}
	}
}

// The Activity monitor shows the detail of an event about a user as that
// user's address, so searching the log for that address, or part of it,
// finds the event, not only searching for the user's internal ID.
func TestOrganizationAuditLogSearchesShownDetail(t *testing.T) {
	alice, _, _, _, _, _ := newOrgWithMembers(t)
	alice.bootstrap()
	alice.ok("PUT", "/core/v4/members/m-carol/quota", J{"MaxSpace": 1 << 19})
	alice.ok("PUT", "/core/v4/members/m-bob/quota", J{"MaxSpace": 1 << 19})
	search := func(q string) []any {
		t.Helper()
		return alice.ok("GET", "/account/organization/events/organization?Search="+url.QueryEscape(q), nil)["Items"].([]any)
	}
	for q, want := range map[string]int{"carol": 1, "CAROL@": 1, "carol@example.test": 1, "example.test": 2, "m-carol": 1, "nobody": 0, "%": 0} {
		got := search(q)
		if len(got) != want {
			t.Fatalf("Search=%s: %d events, want %d: %v", q, len(got), want, got)
		}
		if want == 1 && got[0].(J)["EventDetail"] != "carol@example.test" {
			t.Fatalf("Search=%s found %v", q, got[0])
		}
	}
}
