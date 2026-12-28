package server_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// A legal hold keeps what it covers from being destroyed, and releasing it
// gives the usual deletes back.
func TestOrganizationLegalHold(t *testing.T) {
	alice, bob, carol, mallory, st, orgID := newOrgWithMembers(t)
	v, root := carol.bootstrap()
	vp := "/drive/v2/volumes/" + v
	bv, broot := bob.bootstrap()

	// Only administrators place holds, with a name, on their own members.
	carol.refused("POST", "/core/v4/organizations/legal-holds", J{"Name": "Matter 7"}, 403, 2011)
	alice.refused("POST", "/core/v4/organizations/legal-holds", J{"Name": "  "}, 422, 2001)
	mallory.refused("POST", "/core/v4/organizations/legal-holds", J{"Name": "x", "MemberID": "m-carol"}, 422, 2501)
	hold := alice.ok("POST", "/core/v4/organizations/legal-holds", J{"Name": "Matter 7", "MemberID": "m-carol"})["LegalHold"].(J)
	if hold["MemberID"] != "m-carol" || hold["Scope"] != "member" || hold["Active"] != true {
		t.Fatalf("hold: %v", hold)
	}
	if got := alice.ok("GET", "/core/v4/organizations/legal-holds", nil)["LegalHolds"].([]any); len(got) != 1 || got[0].(J)["Name"] != "Matter 7" {
		t.Fatalf("holds: %v", got)
	}
	mallory.ok("GET", "/core/v4/organizations/legal-holds", nil) // her own, empty
	// Nor can she leave the organization while the hold lasts.
	carol.refused("DELETE", "/core/v4/organizations/membership", nil, 422, 2011)

	// Carol can trash and restore, but nothing goes for good.
	a := carol.folder(v, root, "a")
	carol.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{a}})
	res := carol.ok("POST", vp+"/trash/delete_multiple", J{"LinkIDs": []string{a}})
	if r := res["Responses"].([]any)[0].(J)["Response"].(J); r["Code"] != 2011.0 {
		t.Fatalf("delete from trash under hold: %v", res)
	}
	carol.refused("DELETE", "/drive/volumes/"+v+"/trash", nil, 422, 2011)
	linkID, rev1, verCode := carol.createDraftFile(v, root, "kept.txt", "c")
	carol.uploadRevisionBlocks(v, linkID, rev1, verCode, [][]byte{randBytes(64)})
	carol.commitRevision(v, linkID, rev1)
	rev2 := carol.ok("POST", vp+"/files/"+linkID+"/revisions", J{"CurrentRevisionID": rev1, "ClientUID": "c"})["Revision"].(J)["ID"].(string)
	carol.uploadRevisionBlocks(v, linkID, rev2, verCode, [][]byte{randBytes(64)})
	carol.commitRevision(v, linkID, rev2)
	carol.refused("DELETE", vp+"/files/"+linkID+"/revisions/"+rev1, nil, 422, 2011)
	// Unfinished uploads are not held.
	draft, _, _ := carol.createDraftFile(v, root, "unfinished.txt", "c")
	if r := carol.ok("POST", vp+"/delete_multiple", J{"LinkIDs": []string{draft}})["Responses"].([]any)[0].(J)["Response"].(J); r["Code"] != 1000.0 {
		t.Fatalf("deleting an unfinished upload: %v", r)
	}
	// Her account cannot be removed.
	pw := func() J {
		t.Helper()
		proof, _ := inlineProof(t, alice, "correct horse")
		return proof
	}
	alice.refused("DELETE", "/core/v4/members/m-carol", pw(), 422, 2011)

	// Bob is not held.
	b := bob.folder(bv, broot, "b")
	bob.ok("POST", "/drive/v2/volumes/"+bv+"/trash_multiple", J{"LinkIDs": []string{b}})
	bob.ok("DELETE", "/drive/volumes/"+bv+"/trash", nil)

	// A hold on the whole organization covers him too.
	all := alice.ok("POST", "/core/v4/organizations/legal-holds", J{"Name": "Everything, \"all\""})["LegalHold"].(J)
	if all["MemberID"] != nil || all["Scope"] != "organization" {
		t.Fatalf("hold: %v", all)
	}
	b2 := bob.folder(bv, broot, "b2")
	bob.ok("POST", "/drive/v2/volumes/"+bv+"/trash_multiple", J{"LinkIDs": []string{b2}})
	bob.refused("DELETE", "/drive/volumes/"+bv+"/trash", nil, 422, 2011)

	// Releasing: only an administrator, and every covering hold must go.
	carol.refused("DELETE", "/core/v4/organizations/legal-holds/"+hold["ID"].(string), nil, 403, 2011)
	alice.ok("DELETE", "/core/v4/organizations/legal-holds/"+all["ID"].(string), pw())
	alice.refused("DELETE", "/core/v4/organizations/legal-holds/"+all["ID"].(string), pw(), 422, 2501)
	bob.ok("DELETE", "/drive/volumes/"+bv+"/trash", nil)
	carol.refused("DELETE", "/drive/volumes/"+v+"/trash", nil, 422, 2011)
	alice.refused("DELETE", "/core/v4/organizations/legal-holds/"+hold["ID"].(string), nil, 403, 9101)
	alice.ok("DELETE", "/core/v4/organizations/legal-holds/"+hold["ID"].(string), pw())
	carol.ok("DELETE", "/drive/volumes/"+v+"/trash", nil)
	carol.ok("DELETE", vp+"/files/"+linkID+"/revisions/"+rev1, nil)

	// Released holds stay listed, newest active first.
	holds := alice.ok("GET", "/core/v4/organizations/legal-holds", nil)["LegalHolds"].([]any)
	if len(holds) != 2 || holds[0].(J)["Active"] != false || holds[0].(J)["ReleaseTime"] == nil {
		t.Fatalf("holds after release: %v", holds)
	}

	// Placing and releasing are audited with the hold's name and member.
	rows, err := st.SystemQ("test").Query(`SELECT action, target FROM audit_events WHERE tenant_id=? AND action COLLATE "C" ILIKE 'organization.legal_hold_%' ORDER BY seq`, orgID)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for rows.Next() {
		var action, target string
		if err := rows.Scan(&action, &target); err != nil {
			t.Fatal(err)
		}
		got = append(got, action+" "+target)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	h, a := hold["ID"].(string), all["ID"].(string)
	want := []string{
		"organization.legal_hold_place holdID=" + h + ",scope=member,memberID=m-carol,name=\"Matter 7\"",
		"organization.legal_hold_place holdID=" + a + ",scope=organization,name=\"Everything, \\\"all\\\"\"",
		"organization.legal_hold_release holdID=" + a + ",scope=organization,name=\"Everything, \\\"all\\\"\"",
		"organization.legal_hold_release holdID=" + h + ",scope=member,memberID=m-carol,name=\"Matter 7\"",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("hold changes audited:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// A hold on a member who has since left the organization still lists as a
// member's hold, not the organization's, and its release names the account.
func TestLegalHoldOnDepartedMember(t *testing.T) {
	alice, _, _, _, st, orgID := newOrgWithMembers(t)
	hold := alice.ok("POST", "/core/v4/organizations/legal-holds", J{"Name": "Matter 8", "MemberID": "m-carol"})["LegalHold"].(J)
	var carolID string
	if err := st.SystemQ("test").QueryRow(`SELECT user_id FROM org_members WHERE id='m-carol'`).Scan(&carolID); err != nil {
		t.Fatal(err)
	}
	// Gone some other way than through the members routes, which refuse.
	if _, err := st.SystemQ("test").Exec(`DELETE FROM org_members WHERE id='m-carol'`); err != nil {
		t.Fatal(err)
	}
	alice.ok("POST", "/core/v4/organizations/legal-holds", J{"Name": "Everything"})
	holds := alice.ok("GET", "/core/v4/organizations/legal-holds", nil)["LegalHolds"].([]any)
	scopes := map[string]J{}
	for _, h := range holds {
		scopes[h.(J)["Name"].(string)] = h.(J)
	}
	if h := scopes["Matter 8"]; h["MemberID"] != nil || h["Scope"] != "member" {
		t.Fatalf("departed member's hold: %v", h)
	}
	if h := scopes["Everything"]; h["MemberID"] != nil || h["Scope"] != "organization" {
		t.Fatalf("organization's hold: %v", h)
	}
	proof, _ := inlineProof(t, alice, "correct horse")
	alice.ok("DELETE", "/core/v4/organizations/legal-holds/"+hold["ID"].(string), proof)
	var target string
	st.SystemQ("test").QueryRow(`SELECT target FROM audit_events WHERE tenant_id=? AND action='organization.legal_hold_release'`, orgID).Scan(&target)
	if want := "holdID=" + hold["ID"].(string) + ",scope=member,userID=" + carolID + ",name=\"Matter 8\""; target != want {
		t.Fatalf("release audited as %q, want %q", target, want)
	}
}

// A legal hold, on the whole organization or on one member, keeps all of
// the organization's audit log whatever retention it chose
// (auditRetentionOverrides); once released, retention applies again.
func TestLegalHoldKeepsAuditLog(t *testing.T) {
	alice, st, srv := newServerWith(t, server.Config{AuditRetention: 30 * 24 * time.Hour})
	join := func(name string) *client {
		t.Helper()
		if _, err := account.Create(st, account.Params{Name: name, Email: name + "@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 20}); err != nil {
			t.Fatal(err)
		}
		c := alice.as("", "")
		if status, res := c.login(name, "correct horse"); status != 200 {
			t.Fatalf("login %s: %v", name, res)
		}
		return c
	}
	alice = join("alice")
	alice.ok("GET", "/core/v4/organizations", nil)
	var orgID string
	if err := st.SystemQ("test").QueryRow(`SELECT org_id FROM org_members WHERE user_id=(SELECT id FROM users WHERE name='alice')`).Scan(&orgID); err != nil {
		t.Fatal(err)
	}
	join("carol")
	if _, err := st.SystemQ("test").Exec(`INSERT INTO org_members(id,org_id,user_id,role,private,created) VALUES('m-carol',?,(SELECT id FROM users WHERE name='carol'),1,1,1)`, orgID); err != nil {
		t.Fatal(err)
	}
	// The organization's own retention is the settings one; the holds list
	// no longer carries it.
	if got := alice.ok("PUT", "/core/v4/organizations/settings/audit-retention", J{"Days": 400}); got["AuditRetentionDays"] != 400.0 || got["ServerAuditRetentionDays"] != 30.0 {
		t.Fatalf("retention: %v", got)
	}
	if got := alice.ok("GET", "/core/v4/organizations/legal-holds", nil); got["AuditRetentionDays"] != nil || got["ServerAuditRetentionDays"] != nil {
		t.Fatalf("holds list: %v", got)
	}

	now := time.Now().Unix()
	put := func(tenant string, daysAgo int64) {
		t.Helper()
		if _, err := st.SystemQ("test").Exec(`INSERT INTO audit_events(tenant_id,time,actor_user,actor_session,action,target,client_ip,request_id) VALUES(?,?,'','','test','','','')`,
			tenant, now-daysAgo*86400); err != nil {
			t.Fatal(err)
		}
	}
	count := func(tenant string) int {
		var n int
		st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM audit_events WHERE tenant_id=? AND action='test'`, tenant).Scan(&n)
		return n
	}
	prune := func() {
		t.Helper()
		if _, _, err := srv.PruneLogs(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	other := "tenant-other"
	for _, d := range []int64{60, 500} {
		put(orgID, d)
		put(other, d)
	}
	prune()
	if count(orgID) != 1 || count(other) != 0 {
		t.Fatalf("after pruning: org %d (want 1), other %d (want 0)", count(orgID), count(other))
	}

	// A hold on one member keeps the organization's whole log, as does one
	// on the whole organization; the others' logs are pruned as usual.
	pw := func() J {
		t.Helper()
		proof, _ := inlineProof(t, alice, "correct horse")
		return proof
	}
	for _, req := range []J{{"Name": "Carol", "MemberID": "m-carol"}, {"Name": "Everything"}} {
		hold := alice.ok("POST", "/core/v4/organizations/legal-holds", req)["LegalHold"].(J)
		put(orgID, 500)
		put(orgID, 900)
		put(other, 500)
		prune()
		if count(orgID) != 3 || count(other) != 0 {
			t.Fatalf("under the hold %v: %d events (want 3), other %d", req["Name"], count(orgID), count(other))
		}
		alice.ok("DELETE", "/core/v4/organizations/legal-holds/"+hold["ID"].(string), pw())
		prune()
		if count(orgID) != 1 {
			t.Fatalf("after releasing %v: %d events, want 1", req["Name"], count(orgID))
		}
	}
}
