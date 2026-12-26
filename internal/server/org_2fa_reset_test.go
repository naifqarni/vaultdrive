package server_test

import (
	"strings"
	"testing"
)

// An organization's administrator resets the second factor of a member who
// lost it.
func TestAdminResetsMemberTwoFactor(t *testing.T) {
	mails := make(fakeMailer, 64)
	alice, bob, st, _, acme, _ := acmeLockedOut(t, mails)
	member := func(name string) string {
		var id string
		st.DB.QueryRow(`SELECT m.id FROM org_members m JOIN users u ON u.id=m.user_id WHERE u.name=?`, name).Scan(&id)
		return id
	}
	bobMember, aliceMember := member("bob"), member("alice")
	path := "/core/v4/members/" + bobMember + "/2fa-reset"

	// Not oneself, and not by a plain member.
	alice.refused("PUT", "/core/v4/members/"+aliceMember+"/2fa-reset", nil, 422, 2011)
	if status, _ := bob.call("PUT", "/core/v4/members/"+aliceMember+"/2fa-reset", nil); status == 200 {
		t.Fatal("a member reset an administrator's factor")
	}
	// The member list says bob has a factor.
	if m := alice.ok("GET", "/core/v4/members/"+bobMember, nil)["Member"].(J); m["2faStatus"] == 0.0 {
		t.Fatalf("member: %v", m)
	}

	res := alice.ok("PUT", path, nil)
	if res["MustSetUp"] != 1.0 || res["Emailed"] != 1.0 || res["Member"].(J)["2faStatus"] != 0.0 {
		t.Fatalf("reset: %v", res)
	}
	if status, _ := bob.call("GET", "/core/v4/users", nil); status != 401 {
		t.Fatalf("bob's session after the reset: %d", status)
	}
	bob2 := bob.as("", "")
	if status, res := bob2.login("bob", "correct horse"); status != 200 || res["TwoFactor"] != 0.0 {
		t.Fatalf("bob signs in after the reset: %d %v", status, res)
	}
	enrollOnly(t, "bob after the reset", bob2)
	m := mails.mailTo(t, "bob@acme.test", "Two-factor sign-in was removed")
	if !strings.Contains(m.body, `An administrator of "Acme"`) {
		t.Fatalf("email: %s", m.body)
	}
	var n int
	st.DB.QueryRow(`SELECT COUNT(*) FROM audit_events WHERE tenant_id=? AND action='member.two_factor_reset'`, acme).Scan(&n)
	if n != 1 {
		t.Fatalf("audited %d times", n)
	}
	alice.refused("PUT", path, nil, 422, 2011) // nothing left to reset

	// Not an owner: only the server's operator can.
	enableTOTP(t, bob2, totpStep())
	st.DB.Exec(`UPDATE org_members SET owner=1 WHERE id=?`, bobMember)
	alice.refused("PUT", path, nil, 422, 2011)
	st.DB.Exec(`UPDATE org_members SET owner=0 WHERE id=?`, bobMember)

	// Not by an administrator without a second factor of their own (here
	// the organization's requirement stops her anyway, so lift it).
	alice.ok("PUT", "/core/v4/organizations/settings", J{"TwoFactorLockout": false})
	alice.ok("DELETE", "/core/v4/organizations/require2fa", nil)
	st.DB.Exec(`DELETE FROM totp WHERE user_id=(SELECT id FROM users WHERE name='alice')`)
	alice.refused("PUT", path, nil, 422, 2011)
}

// Without a recent password proof, the client is asked for one.
func TestAdminMemberTwoFactorResetNeedsPassword(t *testing.T) {
	mails := make(fakeMailer, 64)
	alice, _, st, _, _, _ := acmeLockedOut(t, mails)
	var bobMember string
	st.DB.QueryRow(`SELECT m.id FROM org_members m JOIN users u ON u.id=m.user_id WHERE u.name='bob'`).Scan(&bobMember)
	st.DB.Exec(`DELETE FROM session_info WHERE uid=?`, alice.uid)
	st.DB.Exec(`DELETE FROM session_scope_2fa WHERE uid=?`, alice.uid)
	alice.refused("PUT", "/core/v4/members/"+bobMember+"/2fa-reset", nil, 403, 9101)
	var n int
	st.DB.QueryRow(`SELECT COUNT(*) FROM totp WHERE user_id=(SELECT id FROM users WHERE name='bob')`).Scan(&n)
	if n != 1 {
		t.Fatal("reset without a password proof")
	}
}
