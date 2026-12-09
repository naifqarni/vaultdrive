package server_test

import (
	"crypto/rand"
	"encoding/base64"
	"testing"

	"github.com/ProtonMail/go-srp"

	"github.com/naifqarni/endtoenddrive/internal/srpmod"
)

// publicLogin runs the public link SRP handshake and returns the HTTP status
// and body of the auth call. On success the client holds the link session.
func publicLogin(c *client, token, password string) (int, J) {
	c.t.Helper()
	info := c.ok("GET", "/drive/urls/"+token+"/info", nil)
	auth, err := srp.NewAuth(int(info["Version"].(float64)), "", []byte(password), info["UrlPasswordSalt"].(string),
		info["Modulus"].(string), info["ServerEphemeral"].(string))
	if err != nil {
		c.t.Fatal(err)
	}
	proofs, err := auth.GenerateProofs(2048)
	if err != nil {
		c.t.Fatal(err)
	}
	status, res := c.call("POST", "/drive/urls/"+token+"/auth", J{"SRPSession": info["SRPSession"],
		"ClientEphemeral": base64.StdEncoding.EncodeToString(proofs.ClientEphemeral),
		"ClientProof":     base64.StdEncoding.EncodeToString(proofs.ClientProof)})
	if status == 200 {
		if res["ServerProof"] != base64.StdEncoding.EncodeToString(proofs.ExpectedServerProof) {
			c.t.Fatal("public link server proof mismatch")
		}
		c.uid, c.tok = res["UID"].(string), res["AccessToken"].(string)
	}
	return status, res
}

// TestPublicLinks creates a password-protected public link on a folder, opens
// it without an account, browses and writes through it, and revokes it.
func TestPublicLinks(t *testing.T) {
	alice, v, root := setup(t)
	shared := alice.folder(v, root, "public")
	inner := alice.folder(v, shared, "inner")
	private := alice.folder(v, root, "private")
	addr := alice.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"]
	shareID := alice.ok("POST", "/drive/volumes/"+v+"/shares", J{"AddressID": addr, "RootLinkID": shared, "ShareKey": "sk",
		"SharePassphrase": "sp", "SharePassphraseSignature": "sps", "PassphraseKeyPacket": "pkp", "NameKeyPacket": "nkp",
		"Name": "New Share"})["Share"].(J)["ID"].(string)

	// The client derives the verifier from the link password and salt.
	const password = "abcdefghijkl"
	salt := make([]byte, 10)
	rand.Read(salt)
	vauth, err := srp.NewAuthForVerifier([]byte(password), srpmod.Signed, salt)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := vauth.GenerateVerifier(2048)
	if err != nil {
		t.Fatal(err)
	}
	newURL := J{"CreatorEmail": "alice@example.test", "Permissions": 4, "Flags": 2, "MaxAccesses": 0,
		"UrlPasswordSalt": base64.StdEncoding.EncodeToString(salt), "SharePasswordSalt": "c2FsdA==",
		"SRPVerifier": base64.StdEncoding.EncodeToString(verifier), "SRPModulusID": srpmod.ID,
		"SharePassphraseKeyPacket": "kp", "Password": "encrypted-password", "ExpirationDuration": 0}
	sp := "/drive/shares/" + shareID + "/urls"
	url := alice.ok("POST", sp, newURL)["ShareURL"].(J)
	token, urlID := url["Token"].(string), url["ShareURLID"].(string)
	if status, _ := alice.call("POST", sp, newURL); status != 422 {
		t.Fatal("a second public link was created for the same share")
	}
	if got := alice.ok("GET", sp, nil)["ShareURLs"].([]any); len(got) != 1 || got[0].(J)["Token"] != token {
		t.Fatalf("share URLs: %v", got)
	}
	alice.ok("GET", "/drive/volumes/"+v+"/urls", nil)
	if l := alice.links(v, shared)[0].(J); l["Sharing"].(J)["ShareURLID"] != urlID {
		t.Fatalf("link sharing info: %v", l["Sharing"])
	}

	// A visitor with no account opens the link.
	anon := &client{t: t, base: alice.base}
	if status, res := publicLogin(anon, token, "wrong password"); status != 422 || res["Code"].(float64) != 2026 {
		t.Fatalf("wrong link password: %d %v", status, res)
	}
	if status, res := publicLogin(anon, token, password); status != 200 || res["Share"].(J)["LinkID"] != shared {
		t.Fatalf("public auth: %d %v", status, res)
	}
	up := "/drive/unauth/v2/volumes/" + v
	if got := anon.ok("GET", up+"/folders/"+shared+"/children", nil)["LinkIDs"].([]any); len(got) != 1 || got[0] != inner {
		t.Fatalf("public children: %v", got)
	}
	if got := anon.ok("POST", up+"/links", J{"LinkIDs": []string{inner}})["Links"].([]any); len(got) != 1 {
		t.Fatalf("public links: %v", got)
	}
	if status, _ := anon.call("GET", up+"/folders/"+private+"/children", nil); status != 422 {
		t.Fatal("public session read a folder outside the link")
	}
	if got := anon.ok("GET", "/drive/urls/"+token+"/links/"+inner+"/path", nil)["ParentLinkIDs"].([]any); len(got) != 1 || got[0] != shared {
		t.Fatalf("public path: %v", got)
	}
	newFolder := J{"ParentLinkID": shared, "NodeKey": "k", "NodeHashKey": "hk", "NodePassphrase": "p", "NodePassphraseSignature": "s",
		"Name": "enc:anon", "Hash": "hash:anon"}
	if status, _ := anon.call("POST", up+"/folders", newFolder); status != 422 {
		t.Fatal("a viewer link created a folder")
	}

	// Raising the link to editor lets the visitor write.
	alice.ok("PUT", sp+"/"+urlID, J{"Permissions": 6})
	if id := anon.ok("POST", up+"/folders", newFolder)["Folder"].(J)["ID"]; id == nil {
		t.Fatal("editor link could not create a folder")
	}

	// Revoking the link ends the visitor's session and the token.
	alice.ok("DELETE", sp+"/"+urlID, nil)
	if status, res := anon.call("GET", up+"/folders/"+shared+"/children", nil); status != 422 || res["Code"].(float64) != 2501 {
		t.Fatalf("revoked link session: %d %v", status, res)
	}
	if status, res := anon.call("GET", "/drive/urls/"+token+"/info", nil); status != 422 || res["Code"].(float64) != 2501 {
		t.Fatalf("revoked link info: %d %v", status, res)
	}
}
