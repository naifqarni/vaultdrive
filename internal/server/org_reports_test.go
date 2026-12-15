package server_test

import (
	"encoding/csv"
	"io"
	"net/http"
	"strings"
	"testing"
)

// getCSV downloads a CSV report.
func getCSV(t *testing.T, c *client, path string) (int, [][]string) {
	t.Helper()
	req, _ := http.NewRequest("GET", c.base+path, nil)
	req.Header.Set("x-pm-uid", c.uid)
	req.Header.Set("Authorization", "Bearer "+c.tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return resp.StatusCode, nil
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
		t.Fatalf("content type %q", ct)
	}
	rows, err := csv.NewReader(strings.NewReader(string(body))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	return 200, rows
}

// The members report gives each member's storage, state and second factor.
func TestOrganizationMembersReport(t *testing.T) {
	alice, _, carol, mallory, st, orgID := newOrgWithMembers(t)
	if _, err := st.DB.Exec(`INSERT INTO totp(user_id, secret) SELECT id, 'JBSWY3DPEHPK3PXP' FROM users WHERE name='carol'`); err != nil {
		t.Fatal(err)
	}
	carol.refused("GET", "/core/v4/organizations/reports/members", nil, 403, 2011)
	if status, _ := getCSV(t, carol, "/core/v4/organizations/reports/members/export"); status != 403 {
		t.Fatalf("a member downloaded the report: %d", status)
	}

	res := alice.ok("GET", "/core/v4/organizations/reports/members", nil)
	members := res["Members"].([]any)
	if len(members) != 3 { // alice, bob, carol
		t.Fatalf("members: %v", members)
	}
	var carolRow J
	for _, m := range members {
		if m.(J)["MemberID"] == "m-carol" {
			carolRow = m.(J)
		}
		if m.(J)["Email"] == "mallory@example.test" {
			t.Fatal("another organization's account in the report")
		}
	}
	if carolRow == nil || carolRow["TwoFactor"] != 1.0 || carolRow["Role"] != "member" || carolRow["Sessions"] != 1.0 ||
		carolRow["Email"] != "carol@example.test" || carolRow["LastActiveTime"] == nil {
		t.Fatalf("carol's row: %v", carolRow)
	}
	if sum := res["Summary"].(J); sum["Members"] != 3.0 || sum["WithSecondFactor"] != 1.0 {
		t.Fatalf("summary: %v", sum)
	}

	status, rows := getCSV(t, alice, "/core/v4/organizations/reports/members/export")
	if status != 200 || len(rows) != 4 || rows[0][0] != "Member ID" {
		t.Fatalf("CSV: %d %v", status, rows)
	}
	// Mallory's own organization has only her.
	if got := mallory.ok("GET", "/core/v4/organizations/reports/members", nil)["Members"].([]any); len(got) != 1 {
		t.Fatalf("mallory's report: %v", got)
	}
	var n int
	st.DB.QueryRow(`SELECT COUNT(*) FROM audit_events WHERE tenant_id=? AND action='organization.report_export'`, orgID).Scan(&n)
	if n != 1 {
		t.Fatalf("downloads audited: %d, want 1", n)
	}
}

// The sharing report lists what reaches outside the organization, and
// leaves out shares among its own members.
func TestOrganizationSharingReport(t *testing.T) {
	alice, bob, _, mallory, _, _ := newOrgWithMembers(t)
	v, root := alice.bootstrap()
	mallory.bootstrap()
	bob.bootstrap()

	public := alice.folder(v, root, "public")
	alice.publicURL(alice.newShare(v, public), "pw", 0)
	alice.shareWith(v, alice.folder(v, root, "with bob"), bob, "bob@example.test", 4)
	alice.shareWith(v, alice.folder(v, root, "with mallory"), mallory, "mallory@example.test", 4)
	extShare := alice.newShare(v, alice.folder(v, root, "with dave"))
	addr := alice.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"]
	alice.ok("POST", "/drive/v2/shares/"+extShare+"/external-invitations", J{
		"ExternalInvitation": J{"InviterAddressID": addr, "InviteeEmail": "dave@example.test", "Permissions": 4, "ExternalInvitationSignature": "sig"},
		"EmailDetails":       J{"Message": "hi"}})

	res := alice.ok("GET", "/core/v4/organizations/reports/sharing", nil)
	sum := res["Summary"].(J)
	if sum["public_link"] != 1.0 || sum["external_invitation"] != 1.0 || sum["member_outside"] != 1.0 || sum["invitation_outside"] != 0.0 {
		t.Fatalf("summary: %v (items %v)", sum, res["Items"])
	}
	for _, it := range res["Items"].([]any) {
		it := it.(J)
		if it["Recipient"] == "bob@example.test" {
			t.Fatal("a share between members is in the report")
		}
		if it["Kind"] == "member_outside" && (it["Recipient"] != "mallory@example.test" || it["Owner"] != "alice@example.test") {
			t.Fatalf("outside member: %v", it)
		}
	}
	status, rows := getCSV(t, alice, "/core/v4/organizations/reports/sharing/export")
	if status != 200 || len(rows) != 4 || rows[0][0] != "Kind" {
		t.Fatalf("CSV: %d %v", status, rows)
	}
	// Mallory's organization shares nothing outside.
	if got := mallory.ok("GET", "/core/v4/organizations/reports/sharing", nil)["Items"].([]any); len(got) != 0 {
		t.Fatalf("mallory's report: %v", got)
	}
}
