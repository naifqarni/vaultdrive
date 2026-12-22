package server_test

import (
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// Making the sharing policy stricter removes the outside access it no
// longer allows, once the administrator has confirmed how much goes
// (org_sharing_policy_cut.go, docs/isolation.md).
func TestTighteningSharingPolicyRemovesOutsideAccess(t *testing.T) {
	base, st, _ := newServerWith(t, server.Config{})
	alice := newPerson(t, st, base, "alice", "alice@acme.test")
	mallory := newPerson(t, st, base, "mallory", "mallory@rival.test")
	giveOrgKey(t, alice, "password alice", "Acme")
	giveOrgKey(t, mallory, "password mallory", "Rival")
	var acme string
	st.SystemQ("test").QueryRow(`SELECT tenant_id FROM users WHERE name='alice'`).Scan(&acme)
	code := alice.ok("POST", "/core/v4/organizations/links", nil)["LinkCode"].(string)
	mallory.ok("POST", "/core/v4/organizations/links/accept", J{"LinkCode": code})

	accept := func(c *client, share, from, to string) {
		inv := c.ok("POST", "/drive/v2/shares/"+share+"/invitations", inviteBody(from, to, 4))["Invitation"].(J)["InvitationID"].(string)
		var who *client
		if to == "mallory@rival.test" {
			who = mallory
		} else {
			who = alice
		}
		who.ok("POST", "/drive/v2/shares/invitations/"+inv+"/accept", J{"SessionKeySignature": "sks"})
	}
	// Acme's shares: Rival's mallory is a member of one and invited to
	// another; a guest of Acme is a member; someone is invited by email.
	plans := sharedFolder(alice, "plans")
	accept(alice, plans, "alice@acme.test", "mallory@rival.test")
	pending := sharedFolder(alice, "pending")
	alice.ok("POST", "/drive/v2/shares/"+pending+"/invitations", inviteBody("alice@acme.test", "mallory@rival.test", 4))
	addr := alice.primaryAddressID()
	alice.ok("POST", "/drive/v2/shares/"+plans+"/external-invitations", J{"ExternalInvitation": J{"InviterAddressID": addr,
		"InviteeEmail": "someone@elsewhere.test", "Permissions": 4, "ExternalInvitationSignature": "sig"}, "EmailDetails": J{}})
	guest, err := account.Create(st, account.Params{Name: "guest:" + acme + ":gus@outside.test", Email: "guest:" + acme + ":gus@outside.test",
		Password: []byte("correct horse"), MaxSpace: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SystemQ("test").Exec(`UPDATE users SET guest_of=?, tenant_id=? WHERE id=?`, acme, acme, guest); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SystemQ("test").Exec(`INSERT INTO members(id,share_id,user_id,address_id,email,inviter_email,permissions,key_packet,key_packet_sig,session_key_sig,created)
		VALUES('m-gus',?,?,'','gus@outside.test','alice@acme.test',4,'kp','kps','sks',1)`, plans, guest); err != nil {
		t.Fatal(err)
	}
	// Rival's share, with Acme's alice in it.
	rival := sharedFolder(mallory, "rival")
	accept(mallory, rival, "mallory@rival.test", "alice@acme.test")
	// A share inside Acme is not touched.
	carolID, err := account.Create(st, account.Params{Name: "carol", Email: "carol@acme.test", Password: []byte("correct horse"), MaxSpace: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	st.SystemQ("test").Exec(`UPDATE users SET tenant_id=? WHERE id=?`, acme, carolID)
	st.SystemQ("test").Exec(`INSERT INTO members(id,share_id,user_id,address_id,email,inviter_email,permissions,key_packet,key_packet_sig,session_key_sig,created)
		VALUES('m-carol-plans',?,?,'','carol@acme.test','alice@acme.test',4,'kp','kps','sks',1)`, plans, carolID)

	count := func(q string, args ...any) int {
		var n int
		if err := st.SystemQ("test").QueryRow(q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	policy := "/core/v4/organizations/sharing-policy"
	confirmAsked := func(p int, confirm any, want J) {
		t.Helper()
		body := J{"ExternalSharing": p}
		if confirm != nil {
			body["RemoveOutsideAccess"] = confirm
		}
		status, res := alice.call("PUT", policy, body)
		d, _ := res["Details"].(J)
		if status != 409 || d == nil {
			t.Fatalf("policy %d: %d %v", p, status, res)
		}
		for k, v := range want {
			if d[k] != v {
				t.Fatalf("policy %d: %s is %v, want %v (%v)", p, k, d[k], v, d)
			}
		}
		if got := alice.ok("GET", policy, nil)["ExternalSharing"]; got == float64(p) {
			t.Fatalf("policy %d changed without confirmation", p)
		}
	}

	// Linked organizations only: the guest and the email invitation go.
	want := J{"Members": float64(1), "Invitations": float64(0), "ExternalInvitations": float64(1), "Total": float64(2)}
	confirmAsked(1, nil, want)
	confirmAsked(1, 1, want) // not the total shown
	if got := alice.ok("PUT", policy, J{"ExternalSharing": 1, "RemoveOutsideAccess": 2})["Removed"].(J); got["Total"] != float64(2) {
		t.Fatalf("removed: %v", got)
	}
	if count(`SELECT COUNT(*) FROM members WHERE id='m-gus'`) != 0 || count(`SELECT COUNT(*) FROM external_invitations`) != 0 {
		t.Fatal("the guest or the email invitation is still there")
	}
	mallory.ok("GET", "/drive/shares/"+plans, nil)
	alice.ok("GET", "/drive/shares/"+rival, nil)

	// Nobody outside: Rival's member and invitation on Acme's shares go,
	// and so does Acme's alice on Rival's share.
	want = J{"Members": float64(2), "Invitations": float64(1), "ExternalInvitations": float64(0), "Total": float64(3)}
	confirmAsked(2, nil, want)
	alice.ok("PUT", policy, J{"ExternalSharing": 2, "RemoveOutsideAccess": 3})
	if status, _ := mallory.call("GET", "/drive/shares/"+plans, nil); status == 200 {
		t.Fatal("Rival still opens Acme's share")
	}
	if status, _ := alice.call("GET", "/drive/shares/"+rival, nil); status == 200 {
		t.Fatal("Acme still opens Rival's share")
	}
	if count(`SELECT COUNT(*) FROM invitations`) != 0 {
		t.Fatal("the invitation to Rival is still there")
	}
	if count(`SELECT COUNT(*) FROM members WHERE id='m-carol-plans'`) != 1 {
		t.Fatal("a share inside Acme was cut")
	}
	if ev := orgEventTypes(alice); ev["organization.outside_access_removed"] != 2 {
		t.Fatalf("removals in Acme's audit log: %v", ev)
	}

	// Loosening asks nothing and removes nothing.
	if got := alice.ok("PUT", policy, J{"ExternalSharing": 0})["Removed"].(J); got["Total"] != float64(0) {
		t.Fatalf("loosening removed: %v", got)
	}
	// Tightening with nothing to remove asks nothing either.
	alice.ok("PUT", policy, J{"ExternalSharing": 2})
}
