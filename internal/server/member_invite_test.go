package server_test

import (
	"crypto/rand"
	"encoding/base64"
	"regexp"
	"testing"

	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// newOrgAdmin is alice with an organization key, signed in with the
// password scope, on a server that emails through mails.
func newOrgAdmin(t *testing.T, cfg server.Config) *client {
	t.Helper()
	alice, _ := newAliceWith(t, cfg)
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
	return alice
}

var joinLinkRE = regexp.MustCompile(`/join#token=([A-Za-z0-9_-]+)`)

func joinToken(t *testing.T, m sentMail) string {
	t.Helper()
	l := joinLinkRE.FindStringSubmatch(m.body)
	if l == nil {
		t.Fatalf("no join link in: %s", m.body)
	}
	return l[1]
}

// joinWith does what the Account app's /join page does with a link: sign in
// with its token, read the invitation, then choose a password and make the
// keys. It returns the setup request's answer status.
func joinWith(t *testing.T, anon *client, token, password string, extra J) (int, J) {
	t.Helper()
	sess := anon.ok("POST", "/core/v4/auth/jwt", J{"Token": token})
	u := anon.as(sess["UID"].(string), sess["AccessToken"].(string))
	addrs := u.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)
	if len(addrs) != 1 {
		t.Fatalf("invited user's addresses: %v", addrs)
	}
	addr := addrs[0].(J)
	salt := make([]byte, 16)
	rand.Read(salt)
	pass, _ := account.KeyPassphrase([]byte(password), salt)
	userKey, userArm := lockedKey(t, addr["Email"].(string), pass)
	userKR, _ := crypto.NewKeyRing(userKey)
	body := merge(J{
		"KeySalt": base64.StdEncoding.EncodeToString(salt), "PrimaryKey": userArm,
		"AddressKeys": []J{addressKey(t, userKR, addr["ID"].(string), addr["Email"].(string), 1)},
		"Auth":        verifierFor(t, anon, password),
	}, extra)
	return u.call("POST", "/core/v4/keys/setup", body)
}

// An admin invites a user by their own email; the user joins from the
// link in the email with a password of their own, and stays private.
func TestMemberInvitation(t *testing.T) {
	mails := make(fakeMailer, 8)
	alice := newOrgAdmin(t, server.Config{Mailer: mails, Domain: "drive.test", BrandName: "Vault"})
	alice.ok("PUT", "/core/v4/organizations/name", J{"Name": "Acme"})
	invite := J{"Name": "Ali", "MaxSpace": 1 << 20, "MaxVPN": 0, "MaxAI": 0, "TemporaryPassword": false,
		"Invitation": J{"Email": "Ali@Company.Example", "Data": `{"Address":"ali@company.example","Revision":1}`, "Signature": "sig", "PrivateIntent": false}}

	alice.refused("POST", "/core/v4/members", merge(invite, J{"Invitation": J{"Email": "ali@drive.test", "Data": `{"Address":"ali@drive.test"}`, "Signature": "s"}}), 422, 2001)
	alice.refused("POST", "/core/v4/members", merge(invite, J{"Invitation": J{"Email": "not an email", "Data": "{}", "Signature": "s"}}), 422, 2001)
	alice.refused("POST", "/core/v4/members", merge(invite, J{"Invitation": J{"Email": "ali@company.example"}}), 422, 2000)
	alice.refused("POST", "/core/v4/members", J{"Name": "Ali", "MaxSpace": 1 << 20, "TemporaryPassword": true}, 422, 2011)

	m := alice.ok("POST", "/core/v4/members", invite)["Member"].(J)
	id := m["ID"].(string)
	un, _ := m["Unprivatization"].(J)
	if m["Private"].(float64) != 1 || un == nil || un["State"].(float64) != 1 || un["PrivateIntent"] != true || un["InvitationEmail"] != "ali@company.example" || m["PublicKey"] != "" {
		t.Fatalf("invited member: %v", m)
	}
	alice.refused("POST", "/core/v4/members", invite, 409, 12107)
	first := mails.next(t)
	if first.to != "ali@company.example" || first.subject != `You are invited to join "Acme" on Vault` {
		t.Fatalf("invitation email: %+v", first)
	}
	oldToken := joinToken(t, first)

	// Send again: a new link, and the old one stops working.
	alice.ok("POST", "/core/v4/members/"+id+"/unprivatize/resend", nil)
	token := joinToken(t, mails.next(t))
	anon := alice.as("", "")
	anon.refused("POST", "/core/v4/auth/jwt", J{"Token": oldToken}, 422, 2001)
	anon.refused("POST", "/core/v4/auth/jwt", J{"Token": "nope"}, 422, 2001)

	// The link's session sees a private invitation: nothing to check.
	sess := anon.ok("POST", "/core/v4/auth/jwt", J{"Token": token})
	u := anon.as(sess["UID"].(string), sess["AccessToken"].(string))
	if inv := u.ok("GET", "/core/v4/members/me/unprivatize", nil); inv["PrivateIntent"] != true || inv["OrgPublicKey"] != nil || inv["InvitationEmail"] != "ali@company.example" {
		t.Fatalf("invitation as the user sees it: %v", inv)
	}
	// Joining needs a password.
	u.refused("POST", "/core/v4/keys/setup", J{"KeySalt": base64.StdEncoding.EncodeToString(make([]byte, 16)), "PrimaryKey": "x"}, 422, 2001)
	if status, res := joinWith(t, anon, token, "ali's own password", nil); status != 200 {
		t.Fatalf("join: %d %v", status, res)
	}
	anon.refused("POST", "/core/v4/auth/jwt", J{"Token": token}, 422, 2001)
	alice.refused("POST", "/core/v4/members/"+id+"/unprivatize/resend", nil, 422, 2011)

	// They sign in with their email and own password.
	ali := alice.as("", "")
	if status, res := ali.login("ali@company.example", "ali's own password"); status != 200 {
		t.Fatalf("sign in after joining: %v", res)
	}
	// Private: the admin sees their key but holds no copy of it.
	m = alice.ok("GET", "/core/v4/members/"+id, nil)["Member"].(J)
	if m["Private"].(float64) != 1 || m["Unprivatization"] != nil || m["PublicKey"] == "" {
		t.Fatalf("member after joining: %v", m)
	}
	for _, k := range m["Keys"].([]any) {
		if tok, ok := k.(J)["Token"]; ok && tok != "" {
			t.Fatalf("the organization holds a copy of a private user's key: %v", k)
		}
	}
}

// With -invited-users managed, a user the admin did not make private gives
// the organization a copy of their key as they join.
func TestMemberInvitationManaged(t *testing.T) {
	mails := make(fakeMailer, 8)
	alice := newOrgAdmin(t, server.Config{Mailer: mails, Domain: "drive.test", InvitedUsers: server.InvitedUsersManaged})
	m := alice.ok("POST", "/core/v4/members", J{"Name": "Bo", "MaxSpace": 1 << 20,
		"Invitation": J{"Email": "bo@company.example", "Data": `{"Address":"bo@company.example","Revision":1}`, "Signature": "sig", "PrivateIntent": false}})["Member"].(J)
	id := m["ID"].(string)
	if m["Private"].(float64) != 0 || m["Unprivatization"].(J)["PrivateIntent"] != false {
		t.Fatalf("managed invitation: %v", m)
	}
	token := joinToken(t, mails.next(t))
	anon := alice.as("", "")
	sess := anon.ok("POST", "/core/v4/auth/jwt", J{"Token": token})
	u := anon.as(sess["UID"].(string), sess["AccessToken"].(string))
	if inv := u.ok("GET", "/core/v4/members/me/unprivatize", nil); inv["PrivateIntent"] != false || inv["OrgPublicKey"] == nil || inv["InvitationData"] == nil {
		t.Fatalf("managed invitation as the user sees it: %v", inv)
	}
	if status, _ := joinWith(t, anon, token, "bo password", nil); status != 422 {
		t.Fatal("joined without the organization's copy of the key")
	}
	orgCopy, orgArm := lockedKey(t, "bo", randomToken())
	_ = orgCopy
	if status, res := joinWith(t, anon, token, "bo password", J{"OrgActivationToken": "activation", "OrgPrimaryUserKey": orgArm}); status != 200 {
		t.Fatalf("join: %d %v", status, res)
	}
	un := alice.ok("GET", "/core/v4/members/"+id, nil)["Member"].(J)["Unprivatization"].(J)
	if un["State"].(float64) != 2 || un["ActivationToken"] != "activation" || un["PrivateKeys"].([]any)[0] != orgArm {
		t.Fatalf("ready for the admin: %v", un)
	}
}

// Without a mailer, invitations are refused with a reason.
func TestMemberInvitationWithoutMailer(t *testing.T) {
	alice := newOrgAdmin(t, server.Config{})
	alice.refused("POST", "/core/v4/members", J{"Name": "Ali", "MaxSpace": 1 << 20,
		"Invitation": J{"Email": "ali@company.example", "Data": `{"Address":"ali@company.example"}`, "Signature": "s"}}, 422, 2011)
}

// An admin who removes a user invited by email before they joined takes
// back the invitation: the link in the email no longer signs anyone in.
func TestRemovedInviteeJoinLinkStopsWorking(t *testing.T) {
	mails := make(fakeMailer, 8)
	alice := newOrgAdmin(t, server.Config{Mailer: mails, Domain: "drive.test", BrandName: "Vault"})
	invite := J{"Name": "Ali", "MaxSpace": 1 << 20, "Invitation": J{"Email": "ali@company.example",
		"Data": `{"Address":"ali@company.example","Revision":1}`, "Signature": "sig", "PrivateIntent": false}}
	id := alice.ok("POST", "/core/v4/members", invite)["Member"].(J)["ID"].(string)
	token := joinToken(t, mails.next(t))

	alice.ok("DELETE", "/core/v4/members/"+id, nil)
	anon := alice.as("", "")
	anon.refused("POST", "/core/v4/auth/jwt", J{"Token": token}, 422, 2001)

	// The address is free again: inviting it anew sends a new link that works.
	alice.ok("POST", "/core/v4/members", invite)
	anon.ok("POST", "/core/v4/auth/jwt", J{"Token": joinToken(t, mails.next(t))})
	anon.refused("POST", "/core/v4/auth/jwt", J{"Token": token}, 422, 2001)
}
