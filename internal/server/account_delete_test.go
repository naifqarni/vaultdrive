package server_test

import (
	"strings"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
)

// Settings → Delete account: an account with an organization of its own
// deletes itself once the password (and second factor) is given; the web
// app unlocks the session with it first.
func TestDeleteOwnAccount(t *testing.T) {
	c, st := newAlice(t)
	c.ok("GET", "/core/v4/organizations", nil) // the account's own organization
	c.ok("GET", "/core/v4/users/delete", nil)

	c.refused("PUT", "/core/v4/users/delete", J{"Reason": "OTHER", "Feedback": "testing deletion"}, 403, 9101)
	c.refused("PUT", "/core/v4/users/delete", merge(J{"Reason": "OTHER"}, c.proof("wrong horse")), 422, 8002)
	var n int
	st.DB.QueryRow(`SELECT COUNT(*) FROM users WHERE name='alice'`).Scan(&n)
	if n != 1 {
		t.Fatal("deleted without the password")
	}

	// The web app's order: unlock with the password, then delete.
	c.ok("PUT", "/core/v4/users/password", c.proof("correct horse"))
	c.ok("PUT", "/core/v4/users/delete", J{"Reason": "OTHER", "Feedback": "testing deletion"})
	st.DB.QueryRow(`SELECT COUNT(*) FROM users WHERE name='alice'`).Scan(&n)
	if n != 0 {
		t.Fatal("account still there")
	}
	st.DB.QueryRow(`SELECT COUNT(*) FROM organizations`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d organizations left", n)
	}
	c.refused("GET", "/core/v4/users", nil, 401, 401)
	if status, _ := c.as("", "").login("alice", "correct horse"); status == 200 {
		t.Fatal("signed in to a deleted account")
	}
}

// With the password given inline instead.
func TestDeleteOwnAccountInlineProof(t *testing.T) {
	c, st := newAlice(t)
	c.ok("PUT", "/core/v4/users/delete", c.proof("correct horse"))
	var n int
	st.DB.QueryRow(`SELECT COUNT(*) FROM users WHERE name='alice'`).Scan(&n)
	if n != 0 {
		t.Fatal("account still there")
	}
}

// In an organization with other members, only an administrator can remove
// the account, and the refusal says who to ask.
func TestDeleteAccountInOrganization(t *testing.T) {
	alice, bob, carol, mallory, st, orgID := newOrgWithMembers(t)
	if _, err := st.DB.Exec(`UPDATE organizations SET name='Acme' WHERE id=?`, orgID); err != nil {
		t.Fatal(err)
	}
	message := func(c *client, method string, body any) string {
		t.Helper()
		status, res := c.call(method, "/core/v4/users/delete", body)
		if status != 422 || res["Code"] != float64(2011) {
			t.Fatalf("%s: %d %v", method, status, res)
		}
		return res["Error"].(string)
	}

	// carol, a member: both administrators are named, the owner first.
	got := message(carol, "GET", nil)
	if !strings.Contains(got, "the organization Acme") || !strings.Contains(got, "Ask alice@example.test, bob@example.test.") {
		t.Fatalf("member: %q", got)
	}
	carol.ok("PUT", "/core/v4/users/password", carol.proof("correct horse"))
	if got2 := message(carol, "PUT", J{"Reason": "OTHER"}); got2 != got {
		t.Fatalf("delete: %q", got2)
	}

	// bob, another administrator: alice can remove him.
	if got := message(bob, "GET", nil); !strings.Contains(got, "Another administrator (alice@example.test) can remove you") {
		t.Fatalf("admin: %q", got)
	}

	// alice once bob is a plain member: she is the only administrator.
	if _, err := st.DB.Exec(`UPDATE org_members SET role=1 WHERE id='m-bob'`); err != nil {
		t.Fatal(err)
	}
	if got := message(alice, "GET", nil); !strings.Contains(got, "You're the only administrator of the organization Acme") {
		t.Fatalf("only admin: %q", got)
	}

	// An unnamed organization, and no administrator left to ask.
	if _, err := st.DB.Exec(`UPDATE organizations SET name='' WHERE id=?`, orgID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`UPDATE org_members SET state=0 WHERE org_id=? AND role=2`, orgID); err != nil {
		t.Fatal(err)
	}
	if got := message(carol, "GET", nil); !strings.Contains(got, "part of your organization") || !strings.Contains(got, "Ask the server administrator.") {
		t.Fatalf("no admin: %q", got)
	}

	// Everyone named in a refusal stays; mallory, alone in her own
	// organization, may delete herself.
	mallory.ok("GET", "/core/v4/organizations", nil)
	mallory.ok("GET", "/core/v4/users/delete", nil)
	mallory.ok("PUT", "/core/v4/users/delete", mallory.proof("correct horse"))
	var n int
	st.DB.QueryRow(`SELECT COUNT(*) FROM users WHERE name IN ('alice','bob','carol')`).Scan(&n)
	if n != 3 {
		t.Fatalf("%d of the organization's accounts left", n)
	}
}

// Many administrators: the first three are named and the rest counted.
func TestDeleteAccountManyAdmins(t *testing.T) {
	_, _, carol, _, st, orgID := newOrgWithMembers(t)
	for _, name := range []string{"dave", "erin", "frank"} {
		id, err := account.Create(st, account.Params{Name: name, Email: name + "@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 20})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.DB.Exec(`INSERT INTO org_members(id,org_id,user_id,role,private,created) VALUES(?,?,?,2,1,2)`, "m-"+name, orgID, id); err != nil {
			t.Fatal(err)
		}
	}
	_, res := carol.call("GET", "/core/v4/users/delete", nil)
	if got := res["Error"].(string); !strings.Contains(got, "Ask alice@example.test, bob@example.test, dave@example.test, 2 more.") {
		t.Fatalf("%q", got)
	}
}
