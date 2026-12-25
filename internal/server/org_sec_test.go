package server_test

import (
	"context"
	"strings"
	"testing"

	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// A member who joined with their own account and leaves, or is removed,
// keeps that account, but not the addresses the organization gave them on
// its own domains: those are the organization's, to give to whoever takes
// over the job. Their own address stays, and so does their sign-in.
func TestLeaverLosesOrganizationAddresses(t *testing.T) {
	for _, how := range []string{"leave", "removed"} {
		t.Run(how, func(t *testing.T) {
			alice, carol, _, st, acme := newAcme(t, server.Config{})
			if _, err := st.SystemQ("test").Exec(`INSERT INTO org_domains(org_id,domain,verified,created) VALUES(?,'acme.test',1,1)`, acme); err != nil {
				t.Fatal(err)
			}
			carol.bootstrap()
			alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
			alice.ok("POST", "/core/v4/members/m-carol/addresses", J{"Local": "carol", "Domain": "acme.test"})
			alice.ok("POST", "/core/v4/members/m-carol/addresses", J{"Local": "carol", "Domain": "outside.example"})

			if how == "leave" {
				carol.ok("DELETE", "/core/v4/organizations/membership", nil)
			} else {
				alice.ok("DELETE", "/core/v4/members/m-carol", nil)
			}
			var n int
			st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM addresses WHERE email IN ('carol@acme.test','carol@outside.example')`).Scan(&n)
			if n != 0 {
				t.Errorf("after %s, carol keeps %d of the addresses Acme gave her", how, n)
			}
			// Her own address and sign-in stay.
			carol = alice.as("", "")
			if status, res := carol.login("carol", "correct horse"); status != 200 {
				t.Fatalf("login: %v", res)
			}
			if status, _ := carol.login("carol@acme.test", "correct horse"); status == 200 {
				t.Error("carol still signs in with Acme's address")
			}
			// The detached ones keep their keys, after her own address.
			list := carol.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)
			if len(list) != 3 || list[0].(J)["Email"] != "carol@example.test" {
				t.Fatalf("carol's addresses after %s: %d", how, len(list))
			}
			for _, a := range list[1:] {
				if e := a.(J)["Email"].(string); !strings.HasPrefix(e, "left:") {
					t.Errorf("carol's address after %s: %s", how, e)
				}
			}
			// Acme can give the address to someone else.
			m := alice.ok("POST", "/core/v4/members", J{"Name": "Successor", "Private": 0, "MaxSpace": 1 << 10, "Auth": verifierFor(t, alice, "pw pw pw pw")})["Member"].(J)
			alice.ok("POST", "/core/v4/members/"+m["ID"].(string)+"/addresses", J{"Local": "carol", "Domain": "acme.test"})
		})
	}
}

// A legal hold keeps the keys the organization holds, so whoever can
// decrypt the data today still can (docs/org-holds.md): an administrator
// cannot make a held member private, which drops the organization's copies
// of their keys.
func TestPrivatizeRefusedUnderHold(t *testing.T) {
	for _, scope := range []string{"member", "organization"} {
		t.Run(scope, func(t *testing.T) {
			alice, _ := newAlice(t)
			alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
			id := alice.ok("POST", "/core/v4/members", J{"Name": "Ali", "Private": 0, "MaxSpace": 1 << 10, "Auth": verifierFor(t, alice, "ali password")})["Member"].(J)["ID"].(string)
			hold := J{"Name": "Matter 7"}
			if scope == "member" {
				hold["MemberID"] = id
			}
			holdID := alice.ok("POST", "/core/v4/organizations/legal-holds", hold)["LegalHold"].(J)["ID"].(string)
			alice.refused("PUT", "/core/v4/members/"+id+"/privatize", nil, 422, 2011)
			if m := alice.ok("GET", "/core/v4/members/"+id, nil)["Member"].(J); m["Private"] != 0.0 {
				t.Fatalf("member after a refused privatize: %v", m["Private"])
			}
			alice.ok("DELETE", "/core/v4/organizations/legal-holds/"+holdID, nil)
			alice.ok("PUT", "/core/v4/members/"+id+"/privatize", nil)
		})
	}
}

// An administrator cannot give themselves a new two-factor grace period:
// they could put off their organization's requirement for ever.
func TestOwnTwoFactorGraceRefused(t *testing.T) {
	alice, _ := newAlice(t)
	alice.ok("GET", "/core/v4/organizations", nil)
	alice.refused("PUT", "/core/v4/members/me/2fa-grace", nil, 422, 2011)
	me := alice.ok("GET", "/core/v4/members/me", nil)["Member"].(J)["ID"].(string)
	alice.refused("PUT", "/core/v4/members/"+me+"/2fa-grace", nil, 422, 2011)
}

// A session an administrator opened as a member ends when that
// administrator stops being one: demoted, disabled or removed. Otherwise a
// former administrator keeps the member's account open for as long as the
// session can be refreshed.
func TestAdminSessionAsMemberEndsWithAdminRights(t *testing.T) {
	for _, how := range []string{"demoted", "disabled", "removed", "roles", "privatized"} {
		t.Run(how, func(t *testing.T) {
			alice, bob, _, _, _, _ := newOrgWithMembers(t)
			alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
			ali := alice.ok("POST", "/core/v4/members", J{"Name": "Ali", "Private": 0, "MaxSpace": 1 << 10, "Auth": verifierFor(t, alice, "ali password")})["Member"].(J)["ID"].(string)
			sess := bob.ok("POST", "/core/v4/members/"+ali+"/auth", J{})
			asAli := bob.as(sess["UID"].(string), sess["AccessToken"].(string))
			asAli.ok("GET", "/core/v4/users", nil)

			switch how {
			case "demoted":
				alice.ok("PUT", "/core/v4/members/m-bob/role", J{"Role": 1})
			case "disabled":
				alice.ok("PUT", "/core/v4/members/m-bob/disable", nil)
			case "removed":
				alice.ok("DELETE", "/core/v4/members/m-bob", nil)
			case "roles":
				alice.ok("PUT", "/permissions/v1/members/m-bob/roles", J{"Remove": []string{"predefined-owner"}})
			case "privatized":
				// Ali's keys become hers alone: nobody stays signed in as her,
				// though Bob is still an administrator.
				alice.ok("PUT", "/core/v4/members/"+ali+"/privatize", nil)
			}
			if status, _ := asAli.call("GET", "/core/v4/users", nil); status != 401 {
				t.Errorf("bob's session as Ali still works after he was %s: %d", how, status)
			}
			// His own session stays while he is still allowed one.
			if how == "demoted" || how == "roles" || how == "privatized" {
				bob.ok("GET", "/core/v4/users", nil)
			}
		})
	}
}

// Removing a member who is under a legal hold is refused before anything
// changes: their sign-in in the organization's realm is not deleted either.
func TestRemovingHeldMemberLeavesTheRealmAlone(t *testing.T) {
	kc := newFakeKeycloak(t)
	kcClient := kc.client()
	kcClient.SMTP = map[string]string{"host": "mail.vault.test"}
	c, st, _, admin := newAdminServer(t, server.Config{SignupQuota: 1 << 20, PublicURL: "https://drive.vault.test", Keycloak: kcClient, Mailer: make(fakeMailer, 16)})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@acme.test", Password: []byte("correct horse"), MaxSpace: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	alice := c
	if status, _ := alice.login("alice", "correct horse"); status != 200 {
		t.Fatal("alice login")
	}
	alice.ok("PUT", "/core/v4/organizations/name", J{"Name": "Acme"})
	aliceKey, err := alice.unlockUserKey("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	aliceKR, _ := crypto.NewKeyRing(aliceKey)
	orgToken := randomToken()
	_, orgArm := lockedKey(t, "org", orgToken)
	tokenArm, tokenSig := encryptSigned(t, aliceKR, aliceKR, orgToken)
	alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
	alice.ok("POST", "/core/v4/organizations/keys", J{"PrivateKey": orgArm, "Signature": tokenSig, "Token": tokenArm, "Members": []J{},
		"AdminInvitations": []J{}, "AdminActivations": []J{}, "GroupAddressKeyTokens": []J{}, "IsKeyReset": false})
	alice.ok("PUT", "/core/v4/organizations/keys/signature", J{"AddressID": alice.primaryAddressID(), "Signature": "fp-signature"})
	orgID := admin.ok("GET", "/api/organizations", nil)["Organizations"].([]any)[0].(J)["ID"].(string)
	admin.ok("POST", "/api/organizations/"+orgID+"/realm", J{"EmailDomain": "acme.test"})
	rm := kc.realms["acme"]
	inRealm := func(email string) bool {
		kc.mu.Lock()
		defer kc.mu.Unlock()
		for _, u := range rm.users {
			if u.Email == email {
				return true
			}
		}
		return false
	}
	bob := alice.ok("POST", "/core/v4/members", J{"Name": "Bob", "MaxSpace": 1 << 20, "Invitation": J{"Email": "bob@acme.test",
		"Data": `{"Address":"bob@acme.test","Revision":1}`, "Signature": "sig"}})["Member"].(J)["ID"].(string)
	if !inRealm("bob@acme.test") {
		t.Fatal("bob is not in the realm")
	}
	hold := alice.ok("POST", "/core/v4/organizations/legal-holds", J{"Name": "Matter 7", "MemberID": bob})["LegalHold"].(J)["ID"].(string)
	alice.refused("DELETE", "/core/v4/members/"+bob, nil, 422, 2011)
	if !inRealm("bob@acme.test") {
		t.Fatal("a refused removal deleted bob from the realm")
	}
	alice.ok("DELETE", "/core/v4/organizations/legal-holds/"+hold, nil)
	alice.ok("DELETE", "/core/v4/members/"+bob, nil)
	if inRealm("bob@acme.test") {
		t.Fatal("bob is still in the realm")
	}
}

// The administrator's own session can end by itself (it expires, or idles
// out) before they are demoted. The session they opened as a member ends
// with it, and one that survived anyway (opened before admin_user_id was
// kept, or forked off independently) still ends when they are demoted.
func TestAdminSessionAsMemberOutlivesNoAdminSession(t *testing.T) {
	for _, how := range []string{"expired", "orphaned"} {
		t.Run(how, func(t *testing.T) {
			alice, bob, _, _, st, _, srv := newOrgWithMembersServer(t)
			alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
			ali := alice.ok("POST", "/core/v4/members", J{"Name": "Ali", "Private": 0, "MaxSpace": 1 << 10, "Auth": verifierFor(t, alice, "ali password")})["Member"].(J)["ID"].(string)
			sess := bob.ok("POST", "/core/v4/members/"+ali+"/auth", J{})
			asAli := bob.as(sess["UID"].(string), sess["AccessToken"].(string))
			asAli.ok("GET", "/core/v4/users", nil)

			switch how {
			case "expired":
				// Bob's own session runs out; retention ends it by itself.
				old := store.Now() - 91*24*3600
				execSQL(t, st, `UPDATE sessions SET created=?, rotated_at=?, access_expires=? WHERE uid=?`, old, old, old+3600, bob.uid)
				if _, err := srv.Retain(context.Background()); err != nil {
					t.Fatal(err)
				}
				if status, _ := asAli.call("GET", "/core/v4/users", nil); status != 401 {
					t.Errorf("bob's session as Ali outlived his own: %d", status)
				}
			case "orphaned":
				// As a session that ended by itself left its forks.
				execSQL(t, st, `DELETE FROM sessions WHERE uid=?`, bob.uid)
				execSQL(t, st, `UPDATE session_info SET parent_uid=NULL WHERE parent_uid=?`, bob.uid)
				asAli.ok("GET", "/core/v4/users", nil)
				alice.ok("PUT", "/core/v4/members/m-bob/role", J{"Role": 1})
				if status, _ := asAli.call("GET", "/core/v4/users", nil); status != 401 {
					t.Errorf("bob's session as Ali still works after he was demoted: %d", status)
				}
			}
		})
	}
}
