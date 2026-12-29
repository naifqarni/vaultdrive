package server_test

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"testing"

	"github.com/ProtonMail/go-srp"
	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/account"
)

// inlineProof is a password proof sent next to a change, with the server
// proof the answer must carry.
func inlineProof(t *testing.T, c *client, password string) (J, string) {
	t.Helper()
	info := c.ok("POST", "/auth/v4/info", J{"Intent": "Proton"})
	auth, err := srp.NewAuth(4, "", []byte(password), info["Salt"].(string), info["Modulus"].(string), info["ServerEphemeral"].(string))
	if err != nil {
		t.Fatal(err)
	}
	p, err := auth.GenerateProofs(2048)
	if err != nil {
		t.Fatal(err)
	}
	return J{
		"SRPSession":      info["SRPSession"],
		"ClientEphemeral": base64.StdEncoding.EncodeToString(p.ClientEphemeral),
		"ClientProof":     base64.StdEncoding.EncodeToString(p.ClientProof),
	}, base64.StdEncoding.EncodeToString(p.ExpectedServerProof)
}

// randomToken is a key token as clients make them: 32 random bytes, hex.
func randomToken() []byte {
	raw := make([]byte, 32)
	rand.Read(raw)
	return []byte(hex.EncodeToString(raw))
}

// encryptSigned encrypts data to a key ring and signs it detached, armored.
func encryptSigned(t *testing.T, to, signer *crypto.KeyRing, data []byte) (string, string) {
	t.Helper()
	enc, err := to.Encrypt(crypto.NewPlainMessage(data), nil)
	if err != nil {
		t.Fatal(err)
	}
	encArm, _ := enc.GetArmored()
	sig, err := signer.SignDetached(crypto.NewPlainMessage(data))
	if err != nil {
		t.Fatal(err)
	}
	sigArm, _ := sig.GetArmored()
	return encArm, sigArm
}

// keyPacketFor re-encrypts the session key of an armored message, readable
// with from, to another key: an admin's copy of the organization key token.
func keyPacketFor(t *testing.T, armored string, from, to *crypto.KeyRing) string {
	t.Helper()
	msg, err := crypto.NewPGPMessageFromArmored(armored)
	if err != nil {
		t.Fatal(err)
	}
	split, err := msg.SplitMessage()
	if err != nil {
		t.Fatal(err)
	}
	sk, err := from.DecryptSessionKey(split.GetBinaryKeyPacket())
	if err != nil {
		t.Fatal(err)
	}
	kp, err := to.EncryptSessionKey(sk)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(kp)
}

func decryptToken(t *testing.T, armored string, kr *crypto.KeyRing) string {
	t.Helper()
	msg, err := crypto.NewPGPMessageFromArmored(armored)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := kr.Decrypt(msg, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	return plain.GetString()
}

// TestMultiUser walks through enabling multi-user support and managing a
// sub-user the way the web client's organization screens do.
func TestMultiUser(t *testing.T) {
	alice, _ := newAlice(t)
	aliceKey, err := alice.unlockUserKey("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	aliceKR, _ := crypto.NewKeyRing(aliceKey)

	// The organization key: locked with a token that is encrypted to the
	// admin's user key. Setting it up needs the password.
	orgToken := randomToken()
	orgKey, orgArm := lockedKey(t, "org", orgToken)
	orgKR, _ := crypto.NewKeyRing(orgKey)
	tokenArm, tokenSig := encryptSigned(t, aliceKR, aliceKR, orgToken)
	keys := J{"PrivateKey": orgArm, "Signature": tokenSig, "Token": tokenArm, "Members": []J{}, "AdminInvitations": []J{},
		"AdminActivations": []J{}, "GroupAddressKeyTokens": []J{}, "IsKeyReset": false}
	alice.refused("POST", "/core/v4/organizations/keys", keys, 403, 9101)
	// The web client only prompts for the password (and retries) when the
	// error names the missing scope.
	if _, res := alice.call("POST", "/core/v4/organizations/keys", keys); fmt.Sprint(res["Details"]) != "map[MissingScopes:[password]]" {
		t.Fatalf("missing scope details: %v", res)
	}
	alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
	alice.refused("PUT", "/core/v4/organizations/keys", keys, 422, 2501)
	alice.refused("POST", "/core/v4/organizations/keys", merge(keys, J{"Token": "", "Signature": ""}), 422, 2000)
	alice.ok("PUT", "/core/v4/organizations/name", J{"Name": "Family"})
	ev := alice.ok("GET", "/core/v4/events/latest", nil)["EventID"].(string)
	k := alice.ok("POST", "/core/v4/organizations/keys", keys)
	if k["PrivateKey"] != orgArm || k["Token"] != tokenArm || k["Signature"] != tokenSig || k["Passwordless"] != true || k["AccessToOrgKey"].(float64) != 1 {
		t.Fatalf("organization key: %v", k)
	}
	alice.refused("POST", "/core/v4/organizations/keys", keys, 422, 2500)
	if o, _ := alice.ok("GET", "/core/v4/events/"+ev, nil)["Organization"].(J); o == nil || o["HasKeys"].(float64) != 1 {
		t.Fatal("no organization event after the key setup")
	}
	if got := alice.ok("GET", "/core/v4/organizations/keys", nil); got["Token"] != tokenArm || got["PublicKey"] == nil {
		t.Fatalf("GET organization key: %v", got)
	}

	// The organization identity: the admin signs the key's fingerprint.
	aliceAddr := alice.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)
	alice.refused("PUT", "/core/v4/organizations/keys/signature", J{"AddressID": "nope", "Signature": "s"}, 422, 2501)
	alice.ok("PUT", "/core/v4/organizations/keys/signature", J{"AddressID": aliceAddr["ID"], "Signature": "fp-signature"})
	if id := alice.ok("GET", "/core/v4/organizations/keys/signature", nil); id["FingerprintSignature"] != "fp-signature" || id["FingerprintSignatureAddress"] != aliceAddr["Email"] || id["PublicKey"] == nil {
		t.Fatalf("identity: %v", id)
	}

	// Backup key (legacy organizations).
	alice.refused("GET", "/core/v4/organizations/keys/backup", nil, 422, 2501)
	_, backupArm := lockedKey(t, "backup", []byte("backup pass"))
	alice.ok("POST", "/core/v4/organizations/keys/backup", J{"PrivateKey": backupArm, "KeySalt": "c2FsdA=="})
	if b := alice.ok("GET", "/core/v4/organizations/keys/backup", nil); b["PrivateKey"] != backupArm {
		t.Fatalf("backup key: %v", b)
	}

	// The domain new addresses go on.
	domains := alice.ok("GET", "/domains", nil)["Domains"].([]any)
	domain := domains[0].(J)
	if len(domains) != 1 || domain["State"].(float64) != 1 || domain["Flags"].(J)["mail-intent"] != true {
		t.Fatalf("domains: %v", domains)
	}
	dom := domain["DomainName"].(string)
	// The Account app's domain store loads these two before Users and
	// addresses renders anything.
	if got := alice.ok("GET", "/domains/available", nil)["Domains"].([]any); len(got) != 1 || got[0] != dom {
		t.Fatalf("available domains: %v", got)
	}
	if got := alice.ok("GET", "/domains/premium", nil)["Domains"].([]any); len(got) != 0 {
		t.Fatalf("premium domains: %v", got)
	}
	// So does the single sign-on store, which is empty here.
	if got := alice.ok("GET", "/core/v4/saml/configs", nil)["Configs"].([]any); len(got) != 0 {
		t.Fatalf("saml configs: %v", got)
	}
	if got := alice.ok("GET", "/core/v4/saml/sp/info", nil); got["EntityID"] != "" || got["CallbackURL"] != "" {
		t.Fatalf("saml sp info: %v", got)
	}

	// Create the sub-user, with a password.
	bobAuth := verifierFor(t, alice, "bob password")
	alice.refused("POST", "/core/v4/members", J{"Name": "Bob", "Private": 0, "MaxSpace": 1 << 30}, 422, 2011)
	alice.refused("POST", "/core/v4/members", J{"Name": "Bob", "Private": 0, "MaxSpace": 1 << 50, "Auth": bobAuth}, 422, 2011)
	alice.refused("POST", "/core/v4/members", J{"Name": " ", "Private": 0, "MaxSpace": 1 << 30, "Auth": bobAuth}, 422, 2001)
	alice.ok("POST", "/core/v4/members/addresses/available", J{"Local": "bob", "Domain": dom})
	alice.refused("POST", "/core/v4/members/addresses/available", J{"Local": "bob@", "Domain": "elsewhere.test"}, 422, 2001)
	bob := alice.ok("POST", "/core/v4/members", J{"Name": "Bob", "Private": 0, "MaxSpace": 1 << 30, "MaxVPN": 0, "MaxAI": 0, "TemporaryPassword": false, "Auth": bobAuth})["Member"].(J)
	bobID := bob["ID"].(string)
	if bob["Role"].(float64) != 1 || bob["State"].(float64) != 1 || bob["Self"].(float64) != 0 || len(bob["Keys"].([]any)) != 0 || bob["MaxSpace"].(float64) != 1<<30 {
		t.Fatalf("new member: %v", bob)
	}
	addr := alice.ok("POST", "/core/v4/members/"+bobID+"/addresses", J{"Local": "Bob", "Domain": dom})["Address"].(J)
	bobEmail := "bob@" + dom
	if addr["Email"] != bobEmail {
		t.Fatalf("member address: %v", addr)
	}
	alice.refused("POST", "/core/v4/members/addresses/available", J{"Local": "bob", "Domain": dom}, 409, 12107)
	alice.refused("POST", "/core/v4/members/"+bobID+"/addresses", J{"Local": "bob", "Domain": dom}, 409, 12107)

	// The admin's client makes the member's keys: the member's copy locked
	// with their password, the organization's copy with a token for the
	// organization key, and an address key whose token both can read.
	salt := make([]byte, 16)
	rand.Read(salt)
	pass, _ := account.KeyPassphrase([]byte("bob password"), salt)
	bobKey, err := crypto.GenerateKey("bob", bobEmail, "x25519", 0)
	if err != nil {
		t.Fatal(err)
	}
	bobLocked, _ := bobKey.Lock(pass)
	bobArm, _ := bobLocked.Armor()
	memberToken := randomToken()
	bobOrgLocked, _ := bobKey.Lock(memberToken)
	bobOrgArm, _ := bobOrgLocked.Armor()
	bobKR, _ := crypto.NewKeyRing(bobKey)
	orgTokenForBob, _ := encryptSigned(t, orgKR, orgKR, memberToken)
	addrKey := addressKey(t, bobKR, addr["ID"].(string), bobEmail, 1)
	setup := J{
		"KeySalt":     base64.StdEncoding.EncodeToString(salt),
		"UserKey":     J{"PrivateKey": bobArm, "OrgPrivateKey": bobOrgArm, "OrgToken": orgTokenForBob},
		"AddressKeys": []J{merge(addrKey, J{"OrgSignature": "org-signature"})},
	}
	bob = alice.ok("POST", "/members/"+bobID+"/keys/setup", setup)["Member"].(J)
	bk := bob["Keys"].([]any)
	if len(bk) != 1 || bk[0].(J)["PrivateKey"] != bobOrgArm || bk[0].(J)["Token"] != orgTokenForBob || bob["PublicKey"] == "" {
		t.Fatalf("member keys: %v", bob)
	}
	alice.refused("POST", "/members/"+bobID+"/keys/setup", setup, 422, 2500)
	// The admin can unlock the organization's copy.
	if _, err := bobOrgLocked.Unlock([]byte(decryptToken(t, bk[0].(J)["Token"].(string), orgKR))); err != nil {
		t.Fatal(err)
	}

	// The member list, with addresses, and the member's address keys.
	list := alice.ok("GET", "/core/v4/members?Page=0&PageSize=100&IncludeAddresses=1", nil)
	members := list["Members"].([]any)
	if list["Total"].(float64) != 2 || len(members) != 2 || members[0].(J)["Self"].(float64) != 1 || members[0].(J)["Subscriber"].(float64) != 1 {
		t.Fatalf("members: %v", list)
	}
	if a := members[1].(J)["Addresses"].([]any); len(a) != 1 || a[0].(J)["Email"] != bobEmail {
		t.Fatalf("member addresses in list: %v", a)
	}
	if p := alice.ok("GET", "/core/v4/members?Page=1&PageSize=1", nil); len(p["Members"].([]any)) != 1 || p["Members"].([]any)[0].(J)["ID"] != bobID {
		t.Fatalf("second page: %v", p)
	}
	ma := alice.ok("GET", "/core/v4/members/"+bobID+"/addresses", nil)["Addresses"].([]any)
	if len(ma) != 1 || ma[0].(J)["Keys"].([]any)[0].(J)["OrgSignature"] != "org-signature" {
		t.Fatalf("member address keys: %v", ma)
	}
	// Member addresses are on the organization's domain (not "orphan").
	if ma[0].(J)["DomainID"] != domain["ID"] {
		t.Fatalf("member address domain: %v, want %v", ma[0].(J)["DomainID"], domain["ID"])
	}
	if m := alice.ok("GET", "/core/v4/members/me", nil)["Member"].(J); m["Self"].(float64) != 1 || m["Role"].(float64) != 2 {
		t.Fatalf("self member: %v", m)
	}
	if o := alice.ok("GET", "/core/v4/organizations", nil)["Organization"].(J); o["UsedMembers"].(float64) != 2 || o["AssignedSpace"].(float64) != 2<<30 || o["UsedAddresses"].(float64) != 2 {
		t.Fatalf("organization after adding a member: %v", o)
	}
	if orgs := alice.ok("GET", "/core/v4/members/organizations", nil)["Organizations"].([]any); len(orgs) != 1 || orgs[0].(J)["OrganizationName"] != "Family" {
		t.Fatalf("user organizations: %v", orgs)
	}
	alice.ok("GET", "/core/v4/organizations/members/without-recovery/count", nil)

	// A second address and key for the member, and their order.
	addr2 := alice.ok("POST", "/core/v4/members/"+bobID+"/addresses", J{"Local": "robert", "Domain": dom})["Address"].(J)
	mk := alice.ok("POST", "/members/"+bobID+"/keys", merge(addressKey(t, bobKR, addr2["ID"].(string), "robert@"+dom, 1), J{"OrgSignature": "o2"}))["MemberKey"].(J)
	if mk["ID"] == "" {
		t.Fatalf("member key: %v", mk)
	}
	alice.ok("PUT", "/core/v4/members/"+bobID+"/addresses/order", J{"AddressIDs": []string{addr2["ID"].(string), addr["ID"].(string)}})
	alice.refused("PUT", "/core/v4/members/"+bobID+"/addresses/order", J{"AddressIDs": []string{"nope"}}, 422, 2501)

	// The sub-user signs in with their address and password.
	bobc := alice.as("", "")
	if status, res := bobc.login(bobEmail, "bob password"); status != 200 {
		t.Fatalf("member login: %v", res)
	}
	bu := bobc.ok("GET", "/core/v4/users", nil)["User"].(J)
	if bu["Role"].(float64) != 1 || bu["Subscribed"].(float64) == 0 || bu["Private"].(float64) != 0 {
		t.Fatalf("member user: %v", bu)
	}
	if _, err := bobc.unlockUserKey("bob password"); err != nil {
		t.Fatalf("member cannot unlock their key: %v", err)
	}
	if m := bobc.ok("GET", "/core/v4/members/me", nil)["Member"].(J); m["ID"] != bobID || m["Self"].(float64) != 1 {
		t.Fatalf("member's own member: %v", m)
	}
	if l := bobc.ok("GET", "/core/v4/members", nil)["Members"].([]any); len(l) != 1 {
		t.Fatalf("a member sees others: %v", l)
	}
	if o := bobc.ok("GET", "/core/v4/organizations", nil)["Organization"].(J); o["Name"] != "Family" {
		t.Fatalf("member's organization: %v", o)
	}
	bobc.refused("PUT", "/core/v4/organizations/name", J{"Name": "Mine"}, 403, 2011)
	bobc.refused("GET", "/core/v4/members/"+members[0].(J)["ID"].(string), nil, 422, 2501)
	bobc.refused("GET", "/payments/v4/subscription", nil, 422, 22110)
	if k := bobc.ok("GET", "/core/v4/organizations/keys", nil); k["PublicKey"] == nil || k["PrivateKey"] != nil {
		t.Fatalf("member sees the org private key: %v", k)
	}

	// Edits by the admin.
	if m := alice.ok("PUT", "/core/v4/members/"+bobID+"/name", J{"Name": "Robert"})["Member"].(J); m["Name"] != "Robert" {
		t.Fatalf("renamed member: %v", m)
	}
	if m := alice.ok("PUT", "/core/v4/members/"+bobID+"/quota", J{"MaxSpace": 2 << 30})["Member"].(J); m["MaxSpace"].(float64) != 2<<30 {
		t.Fatalf("member quota: %v", m)
	}
	alice.refused("PUT", "/core/v4/members/"+bobID+"/quota", J{"MaxSpace": 1 << 50}, 422, 2011)
	for path, field := range map[string]string{"/vpn/v1/business/members/" + bobID + "/vpn": "MaxVPN", "/core/v4/members/" + bobID + "/ai": "MaxAI", "/core/v4/members/" + bobID + "/lumo": "MaxLumo"} {
		if m := alice.ok("PUT", path, J{field: 1})["Member"].(J); m[field].(float64) != 1 {
			t.Fatalf("member %s: %v", path, m)
		}
	}

	// Organization roles: the predefined ones, Owner held by admins.
	aliceID := members[0].(J)["ID"].(string)
	if r := alice.ok("GET", "/permissions/v1/roles", nil)["Roles"].([]any); len(r) != 3 || r[0].(J)["Name"] != "Owner" || r[0].(J)["Type"] != "predefined" {
		t.Fatalf("roles: %v", r)
	}
	ownerRole := "predefined-owner"
	if d := alice.ok("GET", "/permissions/v1/roles/details?Page=0&PageSize=2", nil); d["Total"].(float64) != 3 || len(d["RoleDetails"].([]any)) != 2 ||
		d["RoleDetails"].([]any)[0].(J)["AssignmentUserCount"].(float64) != 1 {
		t.Fatalf("role details: %v", d)
	}
	if cat := alice.ok("GET", "/permissions/v1/catalog", nil)["Catalog"].([]any); len(cat) < 10 {
		t.Fatalf("catalog: %v", cat)
	}
	if me := alice.ok("GET", "/permissions/v1/me", nil); len(me["Roles"].([]any)) != 1 || len(me["Permissions"].([]any)) < 10 {
		t.Fatalf("own permissions: %v", me)
	}
	if me := bobc.ok("GET", "/permissions/v1/me", nil); len(me["Roles"].([]any)) != 0 {
		t.Fatalf("member permissions: %v", me)
	}
	bobc.refused("GET", "/permissions/v1/roles", nil, 403, 2011)
	if r := alice.ok("GET", "/permissions/v1/members/"+aliceID+"/roles", nil)["RoleAssignments"].([]any); len(r) != 1 || r[0].(J)["Role"].(J)["OrganizationRoleID"] != ownerRole {
		t.Fatalf("admin's roles: %v", r)
	}
	if b := alice.ok("POST", "/permissions/v1/members/roles", J{"MemberIDs": []string{aliceID, bobID}})["Members"].([]any); len(b) != 2 ||
		len(b[1].(J)["RoleAssignments"].([]any)) != 0 {
		t.Fatalf("members' roles: %v", b)
	}
	alice.refused("PUT", "/permissions/v1/members/"+bobID+"/roles", J{"Add": []string{"nope"}}, 422, 2501)
	alice.refused("PUT", "/permissions/v1/members/"+aliceID+"/roles", J{"Remove": []string{ownerRole}}, 422, 2011)
	// Adding Owner to a member: they still need the organization key.
	if r := alice.ok("PUT", "/permissions/v1/members/"+bobID+"/roles", J{"Add": []string{ownerRole}}); r["RequiresOrgKeyPromotion"] != true {
		t.Fatalf("owner role before promotion: %v", r)
	}

	// Promote to admin with a copy of the organization key token.
	act := J{"TokenKeyPacket": keyPacketFor(t, tokenArm, aliceKR, bobKR), "Signature": "activation-signature"}
	if m := alice.ok("PUT", "/core/v4/members/"+bobID+"/role", J{"Role": 2, "OrganizationKeyActivation": act})["Member"].(J); m["Role"].(float64) != 2 || m["AccessToOrgKey"].(float64) != 1 {
		t.Fatalf("promoted member: %v", m)
	}
	bk2 := bobc.ok("GET", "/core/v4/organizations/keys", nil)
	if bk2["Signature"] != "activation-signature" || decryptToken(t, bk2["Token"].(string), bobKR) != string(orgToken) {
		t.Fatalf("new admin's organization key: %v", bk2)
	}
	if r := alice.ok("GET", "/permissions/v1/members/"+bobID+"/roles", nil); r["RequiresOrgKeyPromotion"] != false || len(r["RoleAssignments"].([]any)) != 1 {
		t.Fatalf("owner role after promotion: %v", r)
	}
	// Removing Owner, the only role that needs the organization key, demotes.
	alice.ok("PUT", "/permissions/v1/members/"+bobID+"/roles", J{"Add": []string{"predefined-security-admin"}, "Remove": []string{ownerRole}})
	if m := alice.ok("GET", "/core/v4/members/"+bobID, nil)["Member"].(J); m["Role"].(float64) != 1 || m["AccessToOrgKey"].(float64) != 0 {
		t.Fatalf("demoted by role removal: %v", m)
	}
	// The legacy role route keeps roles in step: promote adds Owner, demote removes it.
	alice.ok("PUT", "/core/v4/members/"+bobID+"/role", J{"Role": 2, "OrganizationKeyActivation": act})
	if r := alice.ok("GET", "/permissions/v1/members/"+bobID+"/roles", nil)["RoleAssignments"].([]any); len(r) != 2 {
		t.Fatalf("roles after legacy promotion: %v", r)
	}
	// Without the password scope, the demotion asks for it, and the app
	// sends the same request again with the password proof in the body.
	rolesFresh := alice.as("", "")
	if status, res := rolesFresh.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	removeOwner := J{"Add": []string{}, "Remove": []string{ownerRole}}
	rolesFresh.refused("PUT", "/permissions/v1/members/"+bobID+"/roles", removeOwner, 403, 9101)
	rolesProof, wantRolesProof := inlineProof(t, rolesFresh, "correct horse")
	if res := rolesFresh.ok("PUT", "/permissions/v1/members/"+bobID+"/roles", merge(removeOwner, rolesProof)); res["ServerProof"] != wantRolesProof {
		t.Fatalf("server proof: %v", res)
	}
	if m := alice.ok("GET", "/core/v4/members/"+bobID, nil)["Member"].(J); m["Role"].(float64) != 1 {
		t.Fatalf("demoted with an inline password proof: %v", m)
	}
	alice.ok("PUT", "/core/v4/members/"+bobID+"/role", J{"Role": 2, "OrganizationKeyActivation": act})
	alice.ok("PUT", "/core/v4/members/"+bobID+"/role", J{"Role": 1})
	if r := alice.ok("GET", "/permissions/v1/members/"+bobID+"/roles", nil)["RoleAssignments"].([]any); len(r) != 1 || r[0].(J)["Role"].(J)["Name"] != "Security Admin" {
		t.Fatalf("roles after legacy demotion: %v", r)
	}
	alice.refused("PUT", "/core/v4/members/"+members[0].(J)["ID"].(string)+"/role", J{"Role": 1}, 422, 2011)

	// The admin re-activates their own copy (after accepting an invitation).
	alice.ok("PUT", "/core/v4/organizations/keys/activate", J{"TokenKeyPacket": keyPacketFor(t, tokenArm, aliceKR, aliceKR), "Signature": "own"})
	if k := alice.ok("GET", "/core/v4/organizations/keys", nil); k["Signature"] != "own" || decryptToken(t, k["Token"].(string), aliceKR) != string(orgToken) {
		t.Fatalf("activated key: %v", k)
	}

	// Disabling signs the member out; they come back when enabled.
	if m := alice.ok("PUT", "/core/v4/members/"+bobID+"/disable", nil)["Member"].(J); m["State"].(float64) != 0 {
		t.Fatalf("disabled member: %v", m)
	}
	bobc.refused("GET", "/core/v4/users", nil, 401, 401)
	// Signing in again with the password does not bring them back.
	if status, res := bobc.login(bobEmail, "bob password"); status == 200 && res["Code"] == float64(1000) {
		t.Fatalf("a disabled member signed in again: %v", res)
	}
	alice.refused("PUT", "/core/v4/members/"+members[0].(J)["ID"].(string)+"/disable", nil, 422, 2011)
	alice.ok("PUT", "/core/v4/members/"+bobID+"/enable", nil)
	if status, res := bobc.login(bobEmail, "bob password"); status != 200 {
		t.Fatalf("login after enabling: %v", res)
	}
	alice.ok("DELETE", "/members/"+bobID+"/sessions", nil)
	bobc.refused("GET", "/core/v4/users", nil, 401, 401)

	// Rotating the organization key re-encrypts the member's tokens.
	newToken := randomToken()
	newOrgKey, newOrgArm := lockedKey(t, "org2", newToken)
	newOrgKR, _ := crypto.NewKeyRing(newOrgKey)
	newTokenArm, newTokenSig := encryptSigned(t, aliceKR, aliceKR, newToken)
	reToken, _ := encryptSigned(t, newOrgKR, newOrgKR, memberToken)
	alice.ok("PUT", "/core/v4/organizations/keys", merge(keys, J{"PrivateKey": newOrgArm, "Token": newTokenArm, "Signature": newTokenSig,
		"Members": []J{{"ID": bobID, "UserKeyTokens": []J{{"ID": bk[0].(J)["ID"], "Token": reToken}}, "AddressKeyTokens": []J{}}}}))
	if b := alice.ok("GET", "/core/v4/members/"+bobID, nil)["Member"].(J); b["Keys"].([]any)[0].(J)["Token"] != reToken {
		t.Fatalf("member token after rotation: %v", b)
	}

	// Removing the member closes their account.
	alice.refused("DELETE", "/core/v4/members/"+members[0].(J)["ID"].(string), nil, 422, 2011)
	// A session without the password scope proves the password inline, as
	// the web client does after its password prompt, and checks the server
	// proof in the answer.
	fresh := alice.as("", "")
	if status, res := fresh.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	fresh.refused("DELETE", "/core/v4/members/"+bobID, nil, 403, 9101)
	proof, wantServerProof := inlineProof(t, fresh, "correct horse")
	if res := fresh.ok("DELETE", "/core/v4/members/"+bobID, proof); res["ServerProof"] != wantServerProof {
		t.Fatalf("server proof: %v", res)
	}
	alice.refused("GET", "/core/v4/members/"+bobID, nil, 422, 2501)
	if status, _ := bobc.login(bobEmail, "bob password"); status == 200 {
		t.Fatal("a removed member signed in")
	}
	if l := alice.ok("GET", "/core/v4/members", nil); l["Total"].(float64) != 1 {
		t.Fatalf("members after removal: %v", l)
	}
	// Their address is free again.
	alice.ok("POST", "/core/v4/members/addresses/available", J{"Local": "bob", "Domain": dom})

	// The owner cannot leave their own organization.
	alice.refused("DELETE", "/core/v4/organizations/membership", nil, 422, 2011)

	anon := alice.as("", "")
	for _, r := range [][2]string{
		{"GET", "/core/v4/members"}, {"POST", "/core/v4/members"}, {"GET", "/core/v4/members/x"}, {"DELETE", "/core/v4/members/x"},
		{"POST", "/members/x/keys/setup"}, {"POST", "/members/x/keys"}, {"GET", "/domains"}, {"POST", "/core/v4/organizations/keys"},
	} {
		anon.refused(r[0], r[1], J{}, 401, 401)
	}
}
