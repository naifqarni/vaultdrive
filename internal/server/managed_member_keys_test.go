package server_test

import (
	"encoding/base64"
	"testing"

	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/account"
)

// A member whose keys the organization manages must never hold a user key
// the organization has no copy of: an administrator changes their password
// by relocking every user key with the organization's copies, the only way
// back for a managed member, who has no recovery phrase. Turning on
// post-quantum keys on their own settings page used to add one.
func TestManagedMemberKeysStayCopied(t *testing.T) {
	alice, st := newAlice(t)
	aliceKey, err := alice.unlockUserKey("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	aliceKR, _ := crypto.NewKeyRing(aliceKey)
	alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
	alice.ok("PUT", "/core/v4/organizations/name", J{"Name": "Team"})
	orgToken := randomToken()
	orgKey, orgArm := lockedKey(t, "org", orgToken)
	orgKR, _ := crypto.NewKeyRing(orgKey)
	tokenArm, tokenSig := encryptSigned(t, aliceKR, aliceKR, orgToken)
	alice.ok("POST", "/core/v4/organizations/keys", J{"PrivateKey": orgArm, "Token": tokenArm, "Signature": tokenSig,
		"AdminActivations": []J{}, "AdminInvitations": []J{}, "Tokens": []J{}})

	// Carol joins as a private member.
	const password = "carol password"
	if _, err := account.Create(st, account.Params{Name: "carol", Email: "carol@example.test", Password: []byte(password), MaxSpace: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	carol := alice.as("", "")
	if status, res := carol.login("carol", password); status != 200 {
		t.Fatalf("carol login: %v", res)
	}
	carolKey, err := carol.unlockUserKey(password)
	if err != nil {
		t.Fatal(err)
	}
	carolKR, _ := crypto.NewKeyRing(carolKey)
	carolID := alice.ok("POST", "/core/v4/members/invitations", J{"Email": "carol@example.test", "MaxSpace": 1 << 30})["Member"].(J)["ID"].(string)
	carol.ok("POST", "/core/v4/users/invitations/"+carolID+"/accept", nil)

	// She accepts to let the organization manage her keys with a copy of
	// her one key, then adds a post-quantum key before the admin's browser
	// takes the copies.
	alice.ok("POST", "/core/v4/members/"+carolID+"/unprivatize", J{"InvitationData": "data", "InvitationSignature": "sig"})
	activation := randomToken()
	actLocked, _ := carolKey.Lock(activation)
	actArm, _ := actLocked.Armor()
	actToken, _ := encryptSigned(t, orgKR, carolKR, activation)
	carol.ok("POST", "/core/v4/members/me/unprivatize", J{"OrgUserKeys": []string{actArm}, "OrgActivationToken": actToken})

	salts := carol.ok("GET", "/core/v4/keys/salts", nil)["KeySalts"].([]any)
	keySalt, _ := base64.StdEncoding.DecodeString(salts[0].(J)["KeySalt"].(string))
	keyPass, err := account.KeyPassphrase([]byte(password), keySalt)
	if err != nil {
		t.Fatal(err)
	}
	carol.ok("PUT", "/core/v4/settings/flags", J{"SupportPgpV6Keys": 1})
	pq := pqKey(t, "carol@example.test")
	carol.ok("POST", "/core/v4/keys/user", J{"Primary": 1, "PrivateKey": lockPQ(t, pq, keyPass)})

	// Her answer held a copy of the old key only, so the request waits for
	// a new one, and the admin's browser cannot finish it.
	memberToken := randomToken()
	orgLocked, _ := carolKey.Lock(memberToken)
	orgLockedArm, _ := orgLocked.Armor()
	orgTokenForCarol, _ := encryptSigned(t, orgKR, orgKR, memberToken)
	oldOnly := J{"UserKeys": []J{{"OrgPrivateKey": orgLockedArm, "OrgToken": orgTokenForCarol}}, "AddressKeys": []J{}}
	alice.refused("POST", "/core/v4/members/"+carolID+"/keys/unprivatize", oldOnly, 422, 2011)
	if un := carol.ok("GET", "/core/v4/members/me/unprivatize", nil); un["State"].(float64) != 1 {
		t.Fatalf("request after a new key: %v", un)
	}
	// Answering again needs a copy of each key.
	carol.refused("POST", "/core/v4/members/me/unprivatize", J{"OrgUserKeys": []string{actArm}, "OrgActivationToken": actToken}, 422, 2000)
	pqAct := lockPQ(t, pq, activation)
	carol.ok("POST", "/core/v4/members/me/unprivatize", J{"OrgUserKeys": []string{actArm, pqAct}, "OrgActivationToken": actToken})

	// The admin's browser must give the organization both.
	alice.refused("POST", "/core/v4/members/"+carolID+"/keys/unprivatize", oldOnly, 422, 2000)
	if m := alice.ok("GET", "/core/v4/members/"+carolID, nil)["Member"].(J); m["Private"].(float64) != 1 {
		t.Fatalf("member became managed without copies of all her keys: %v", m)
	}
	both := J{"UserKeys": []J{{"OrgPrivateKey": orgLockedArm, "OrgToken": orgTokenForCarol},
		{"OrgPrivateKey": lockPQ(t, pq, memberToken), "OrgToken": orgTokenForCarol}}, "AddressKeys": []J{}}
	if m := alice.ok("POST", "/core/v4/members/"+carolID+"/keys/unprivatize", both)["Member"].(J); m["Private"].(float64) != 0 {
		t.Fatalf("member with copies of all her keys: %v", m)
	}

	// Once managed, she cannot add a key at all.
	if status, res := carol.login("carol", password); status != 200 {
		t.Fatalf("carol login: %v", res)
	}
	carol.refused("POST", "/core/v4/keys/user", J{"Primary": 1, "PrivateKey": lockPQ(t, pqKey(t, "carol@example.test"), keyPass)}, 422, 2011)
	var n int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM user_keys k JOIN org_members m ON m.user_id=k.user_id WHERE m.id=?`, carolID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("user keys: %d", n)
	}

	// An account an admin made for a managed member gets its keys from the
	// admin's browser, which gives the organization its copy: the member
	// cannot set up keys of their own first.
	gina := alice.ok("POST", "/core/v4/members", J{"Name": "Gina", "Private": 0, "MaxSpace": 1 << 20, "Auth": verifierFor(t, alice, "gina password")})["Member"].(J)
	var ginaName string
	if err := st.DB.QueryRow(`SELECT u.name FROM users u JOIN org_members m ON m.user_id=u.id WHERE m.id=?`, gina["ID"]).Scan(&ginaName); err != nil {
		t.Fatal(err)
	}
	g := alice.as("", "")
	if status, res := g.login(ginaName, "gina password"); status != 200 {
		t.Fatalf("gina login: %v", res)
	}
	salt := make([]byte, 16)
	gpass, _ := account.KeyPassphrase([]byte("gina password"), salt)
	_, gArm := lockedKey(t, "gina", gpass)
	g.refused("POST", "/core/v4/keys/setup", J{"KeySalt": base64.StdEncoding.EncodeToString(salt), "PrimaryKey": gArm, "AddressKeys": []J{}}, 422, 2011)
}
