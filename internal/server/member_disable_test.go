package server_test

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
)

// A member an administrator disables cannot get back in by any route until
// they are enabled again: not with their password, a recovery phrase, an
// invitation link, an approved fork or a token they already hold. Other
// members, and other organizations, carry on as before.
func TestDisabledMemberCannotSignIn(t *testing.T) {
	alice, bob, carol, mallory, st, orgID := newOrgWithMembers(t)
	const carolID = "m-carol"
	const disabled = 10003

	// A second organization, mallory's, with a member of its own.
	mallory.ok("GET", "/core/v4/organizations", nil)
	var malloryOrg string
	if err := st.DB.QueryRow(`SELECT org_id FROM org_members WHERE user_id=(SELECT id FROM users WHERE name='mallory')`).Scan(&malloryOrg); err != nil {
		t.Fatal(err)
	}
	if malloryOrg == orgID {
		t.Fatal("mallory shares alice's organization")
	}
	daveUser, err := account.Create(st, account.Params{Name: "dave", Email: "dave@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO org_members(id,org_id,user_id,role,private,created) VALUES('m-dave',?,?,1,1,1)`, malloryOrg, daveUser); err != nil {
		t.Fatal(err)
	}
	dave := alice.as("", "")
	if status, res := dave.login("dave", "correct horse"); status != 200 {
		t.Fatalf("dave login: %v", res)
	}

	// What carol holds before she is disabled: a session with its refresh
	// token, a recovery phrase, an approved fork and an invitation link.
	anon := alice.as("", "")
	status, sess := anon.login("carol", "correct horse")
	if status != 200 {
		t.Fatalf("carol login: %v", sess)
	}
	refresh := sess["RefreshToken"].(string)
	phrase := setPhrase(t, carol, "/core/v4/settings/mnemonic", carol.proof("correct horse"))
	fork := carol.ok("POST", "/auth/v4/sessions/forks", J{"Payload": "blob", "ChildClientID": "web-drive", "Independent": 1})["Selector"].(string)
	joinToken := "join-link-for-carol"
	h := sha256.Sum256([]byte(joinToken))
	if _, err := st.DB.Exec(`INSERT INTO org_join_tokens(member_id,user_id,token_hash,expires) VALUES(?,(SELECT id FROM users WHERE name='carol'),?,?)`,
		carolID, hex.EncodeToString(h[:]), time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}

	// Another organization's admin cannot disable her.
	if status, _ := mallory.call("PUT", "/core/v4/members/"+carolID+"/disable", nil); status == 200 {
		t.Fatal("an admin of another organization disabled carol")
	}
	carol.ok("GET", "/core/v4/users", nil)

	alice.ok("PUT", "/core/v4/members/"+carolID+"/disable", nil)

	// Every session she had ended, with the rows that go with it.
	var left int
	st.DB.QueryRow(`SELECT (SELECT COUNT(*) FROM sessions WHERE user_id=(SELECT id FROM users WHERE name='carol'))
		+ (SELECT COUNT(*) FROM session_info WHERE uid=?)`, sess["UID"]).Scan(&left)
	if left != 0 {
		t.Fatalf("carol's sessions after disabling: %d rows", left)
	}
	if status, _ := carol.call("GET", "/core/v4/users", nil); status == 200 {
		t.Fatal("an existing session still works")
	}
	if status, _ := anon.call("POST", "/auth/v4/refresh", J{"UID": sess["UID"], "RefreshToken": refresh, "GrantType": "refresh_token"}); status == 200 {
		t.Fatal("an existing refresh token still works")
	}

	// No new session, by any route, and the answer says why.
	fresh := alice.as("", "")
	if status, res := fresh.login("carol", "correct horse"); status != 422 || res["Code"] != float64(disabled) || res["Error"] != "Your organization's administrator has disabled your account" {
		t.Fatalf("password sign-in: %d %v", status, res)
	}
	info := fresh.ok("POST", "/auth/v4/mnemonic/info", J{"Username": "carol"})
	fresh.refused("POST", "/auth/v4/mnemonic", merge(srpAnswer(t, info, "carol", phrase), J{"Username": "carol"}), 422, disabled)
	fresh.refused("GET", "/auth/v4/sessions/forks/"+fork, nil, 422, 2501) // dropped with her sessions
	fresh.refused("POST", "/core/v4/auth/jwt", J{"Token": joinToken}, 422, disabled)
	var none int
	st.DB.QueryRow(`SELECT COUNT(*) FROM sessions WHERE user_id=(SELECT id FROM users WHERE name='carol')`).Scan(&none)
	if none != 0 {
		t.Fatalf("refused sign-ins left %d sessions", none)
	}

	// The rest of her organization, and the other organization, carry on.
	bob.ok("GET", "/core/v4/users", nil)
	dave.ok("GET", "/core/v4/users", nil)
	if status, res := alice.as("", "").login("dave", "correct horse"); status != 200 {
		t.Fatalf("dave login while carol is disabled: %v", res)
	}
	if status, res := alice.as("", "").login("bob", "correct horse"); status != 200 {
		t.Fatalf("bob login while carol is disabled: %v", res)
	}
	if m := mallory.ok("GET", "/core/v4/members/m-dave", nil)["Member"].(J); m["State"] != float64(1) {
		t.Fatalf("dave's state: %v", m)
	}

	// A pending invitation has no account to disable or enable.
	if _, err := account.Create(st, account.Params{Name: "erin", Email: "erin@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	inv := alice.ok("POST", "/core/v4/members/invitations", J{"Email": "erin@example.test", "MaxSpace": 1 << 10})["Member"].(J)["ID"].(string)
	alice.refused("PUT", "/core/v4/members/"+inv+"/disable", nil, 422, 2011)
	alice.refused("PUT", "/core/v4/members/"+inv+"/enable", nil, 422, 2011)

	// Enabled again, she signs in as before.
	alice.ok("PUT", "/core/v4/members/"+carolID+"/enable", nil)
	back := alice.as("", "")
	status, sess = back.login("carol", "correct horse")
	if status != 200 {
		t.Fatalf("login after enabling: %v", sess)
	}
	back.ok("GET", "/core/v4/users", nil)
	fork = back.ok("POST", "/auth/v4/sessions/forks", J{"Payload": "blob", "ChildClientID": "web-drive", "Independent": 1})["Selector"].(string)

	// A session or a fork that exists while the member is disabled (made in
	// the moment of disabling) works no longer: the session cannot be used
	// or refreshed, the fork cannot be pulled.
	if _, err := st.DB.Exec(`UPDATE org_members SET state=0 WHERE id=?`, carolID); err != nil {
		t.Fatal(err)
	}
	back.refused("GET", "/core/v4/users", nil, 422, disabled)
	fresh.refused("GET", "/auth/v4/sessions/forks/"+fork, nil, 422, disabled)
	anon.refused("POST", "/auth/v4/refresh", J{"UID": sess["UID"], "RefreshToken": sess["RefreshToken"], "GrantType": "refresh_token"}, 422, disabled)
	st.DB.QueryRow(`SELECT COUNT(*) FROM sessions WHERE uid=?`, sess["UID"]).Scan(&none)
	if none != 0 {
		t.Fatal("the refused refresh kept the session")
	}
	bob.ok("GET", "/core/v4/users", nil)
	dave.ok("GET", "/core/v4/users", nil)
}
