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
	carol.ok("POST", "/core/v4/keys/user", J{"Primary": 1, "PrivateKey": lockPQ(t, pqKey(t, "carol@example.test"), keyPass)})

	// The admin's browser has copies of the key she gave, not of the new
	// one: she does not become managed.
	memberToken := randomToken()
	orgLocked, _ := carolKey.Lock(memberToken)
	orgLockedArm, _ := orgLocked.Armor()
	orgTokenForCarol, _ := encryptSigned(t, orgKR, orgKR, memberToken)
	unpriv := J{"UserKeys": []J{{"OrgPrivateKey": orgLockedArm, "OrgToken": orgTokenForCarol}}, "AddressKeys": []J{}}
	alice.refused("POST", "/core/v4/members/"+carolID+"/keys/unprivatize", unpriv, 422, 2000)
	if m := alice.ok("GET", "/core/v4/members/"+carolID, nil)["Member"].(J); m["Private"].(float64) != 1 {
		t.Fatalf("member became managed without copies of all her keys: %v", m)
	}

	// Dan, already managed, cannot add a key at all.
	if _, err := st.DB.Exec(`DELETE FROM org_unprivatizations`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`UPDATE org_members SET private=0 WHERE id=?`, carolID); err != nil {
		t.Fatal(err)
	}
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
}
