package server_test

import (
	"testing"
	"time"

	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// The administrator of an organization on our single sign-on manages people
// in the web app's Users page, and the realm follows.
func TestRealmPeopleManagement(t *testing.T) {
	kc := newFakeKeycloak(t)
	kcClient := kc.client()
	kcClient.SMTP = map[string]string{"host": "mail.vault.test", "port": "587", "from": "drive@vault.test"}
	mails := make(fakeMailer, 16)
	c, st, _, admin := newAdminServer(t, server.Config{SignupQuota: 1 << 20, PublicURL: "https://drive.vault.test", Keycloak: kcClient, Mailer: mails})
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
	if rm == nil {
		t.Fatalf("realms: %v", kc.realms)
	}
	userByEmail := func(email string) *fakeKCUser {
		kc.mu.Lock()
		defer kc.mu.Unlock()
		for _, u := range rm.users {
			if u.Email == email {
				return u
			}
		}
		return nil
	}
	invite := func(email string, private bool) J {
		inv := J{"Email": email, "Data": `{"Address":"` + email + `","Revision":1}`, "Signature": "sig", "PrivateIntent": private}
		if private {
			inv["Data"], inv["Signature"] = "", ""
		}
		return J{"Name": "New Person", "MaxSpace": 1 << 20, "MaxVPN": 0, "MaxAI": 0, "TemporaryPassword": false, "Invitation": inv}
	}
	var sso bool
	var name string

	// A person on the sign-in domain: made in the realm with no password,
	// and sent the realm's "choose your password" link, which ends in Drive.
	bob := alice.ok("POST", "/core/v4/members", invite("Bob@acme.test", false))["Member"].(J)
	bobID := bob["ID"].(string)
	u := userByEmail("bob@acme.test")
	if u == nil || u.password != "" || !u.Enabled {
		t.Fatalf("bob in the realm: %+v", u)
	}
	if len(rm.emails) != 1 || rm.emails[0].user != u.ID || rm.emails[0].query.Get("client_id") != "vaultdrive" ||
		rm.emails[0].query.Get("redirect_uri") != "https://drive.vault.test/" || rm.emails[0].query.Get("lifespan") != "604800" {
		t.Fatalf("emails: %+v", rm.emails)
	}
	if rm.smtp["host"] != "mail.vault.test" {
		t.Fatalf("realm mail server: %v", rm.smtp)
	}
	// Their account is ready for their first sign-in, as the provider would
	// have made it.
	if err := st.DB.QueryRow(`SELECT u.sso, u.name FROM users u JOIN org_members m ON m.user_id=u.id WHERE m.id=?`, bobID).Scan(&sso, &name); err != nil || !sso || name != "bob@acme.test" {
		t.Fatalf("bob's account: %v %v %v", sso, name, err)
	}
	if l := alice.ok("GET", "/core/v4/members/"+bobID+"/addresses", nil)["Addresses"].([]any); len(l) != 1 || l[0].(J)["Email"] != "bob@acme.test" {
		t.Fatalf("bob's addresses: %v", l)
	}
	alice.refused("POST", "/core/v4/members", invite("bob@acme.test", false), 409, 12107)

	// Someone elsewhere is invited by email as before.
	alice.ok("POST", "/core/v4/members", invite("carol@other.test", false))
	// The outbox sends in order, so the first mail out is carol's: bob got none.
	select {
	case m := <-mails:
		if m.to != "carol@other.test" {
			t.Fatalf("first mail to %s", m.to)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no invitation for carol")
	}
	if userByEmail("carol@other.test") != nil {
		t.Fatal("carol is in the realm")
	}

	// A private invitation: the app adds the address next, which is there.
	dave := alice.ok("POST", "/core/v4/members", invite("dave@acme.test", true))["Member"].(J)
	daveID := dave["ID"].(string)
	if a := alice.ok("POST", "/core/v4/members/"+daveID+"/addresses", J{"Local": "dave", "Domain": "acme.test"})["Address"].(J); a["Email"] != "dave@acme.test" {
		t.Fatalf("dave's address: %v", a)
	}
	if userByEmail("dave@acme.test") == nil {
		t.Fatal("dave is not in the realm")
	}

	// When the email cannot be sent, nothing is left behind.
	kc.fail = "/execute-actions-email"
	alice.refused("POST", "/core/v4/members", invite("erin@acme.test", false), 502, 2000)
	if userByEmail("erin@acme.test") != nil {
		t.Fatal("erin was left in the realm")
	}
	var n int
	if st.DB.QueryRow(`SELECT COUNT(*) FROM addresses WHERE email='erin@acme.test'`).Scan(&n); n != 0 {
		t.Fatal("erin got an account")
	}
	kcClient.SMTP = nil
	alice.refused("POST", "/core/v4/members", invite("erin@acme.test", false), 422, 2011)
	kcClient.SMTP = map[string]string{"host": "mail.vault.test"}
	if userByEmail("erin@acme.test") != nil {
		t.Fatal("erin was left in the realm without mail")
	}

	// Disabling and enabling follow in the realm. A suspension the realm
	// sync copied here ends with it.
	alice.ok("PUT", "/core/v4/members/"+bobID+"/disable", nil)
	if userByEmail("bob@acme.test").Enabled {
		t.Fatal("bob is still enabled in the realm")
	}
	if _, err := st.DB.Exec(`UPDATE users SET suspended=1, scim_suspended=1 WHERE name='bob@acme.test'`); err != nil {
		t.Fatal(err)
	}
	alice.ok("PUT", "/core/v4/members/"+bobID+"/enable", nil)
	var suspended, byIdP int
	st.DB.QueryRow(`SELECT suspended, scim_suspended FROM users WHERE name='bob@acme.test'`).Scan(&suspended, &byIdP)
	if !userByEmail("bob@acme.test").Enabled || suspended != 0 || byIdP != 0 {
		t.Fatalf("bob after enabling: realm %v, suspended %d %d", userByEmail("bob@acme.test").Enabled, suspended, byIdP)
	}

	// Deleting takes them out of the realm first; if the realm cannot be
	// reached, nothing is deleted.
	kc.fail = "/users/" + userByEmail("dave@acme.test").ID
	alice.refused("DELETE", "/core/v4/members/"+daveID, nil, 502, 2000)
	alice.ok("GET", "/core/v4/members/"+daveID, nil)
	alice.ok("DELETE", "/core/v4/members/"+bobID, nil)
	alice.ok("DELETE", "/core/v4/members/"+daveID, nil)
	if userByEmail("bob@acme.test") != nil || userByEmail("dave@acme.test") != nil {
		t.Fatal("deleted members are still in the realm")
	}

	// A member made with a password who is given an address on the domain
	// is added to the realm, since single sign-on is required there.
	m := alice.ok("POST", "/core/v4/members", J{"Name": "Gina", "Private": 0, "MaxSpace": 1 << 20, "Auth": verifierFor(t, alice, "gina password")})["Member"].(J)
	alice.ok("POST", "/core/v4/members/"+m["ID"].(string)+"/addresses", J{"Local": "gina", "Domain": "acme.test"})
	if g := userByEmail("gina@acme.test"); g == nil || len(rm.emails) < 3 || rm.emails[len(rm.emails)-1].user != g.ID {
		t.Fatalf("gina in the realm: %+v %+v", g, rm.emails)
	}
	// Her other addresses stay out of it.
	alice.ok("POST", "/core/v4/members/"+m["ID"].(string)+"/addresses", J{"Local": "gina", "Domain": "elsewhere.test"})
	if userByEmail("gina@elsewhere.test") != nil {
		t.Fatal("an address elsewhere went to the realm")
	}
}
