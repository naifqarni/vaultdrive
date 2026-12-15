package server_test

import (
	"crypto/rand"
	"encoding/base64"
	"testing"
	"time"

	"github.com/ProtonMail/go-srp"

	"github.com/naifqarni/vaultdrive/internal/srpmod"
)

// linkPasswordFields gives the password fields a client sends for a public
// link password: a fresh SRP salt and verifier each time, as the Drive SDK
// makes them on every save, even when the password is the same.
func linkPasswordFields(t *testing.T, password string, flags int) J {
	t.Helper()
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
	return J{"Flags": flags, "UrlPasswordSalt": base64.StdEncoding.EncodeToString(salt), "SharePasswordSalt": "c2FsdA==",
		"SRPVerifier": base64.StdEncoding.EncodeToString(verifier), "SRPModulusID": srpmod.ID,
		"SharePassphraseKeyPacket": "kp", "Password": "encrypted-password"}
}

// sdkLinkSave is the body the Drive SDK (and so the web app) sends for every
// save of a public link's settings: everything, password fields included.
func sdkLinkSave(t *testing.T, password string, flags, permissions int, expires any) J {
	b := linkPasswordFields(t, password, flags)
	b["Permissions"], b["ExpirationTime"], b["MaxAccesses"] = permissions, expires, 0
	return b
}

// A visitor who is looking at a public link keeps it open while the owner
// changes the link's expiry or permissions. The web app saves those through
// the SDK, which sends the password fields again with a new salt each time;
// that is not a new password. A real password change still signs visitors
// out: a custom password added or removed, or a password-only edit from the
// Android and iOS apps, which send the password fields only when it changes.
func TestPublicLinkEditKeepsVisitors(t *testing.T) {
	alice, v, root := setup(t)
	shared := alice.folder(v, root, "public")
	addr := alice.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"]
	shareID := alice.ok("POST", "/drive/volumes/"+v+"/shares", J{"AddressID": addr, "RootLinkID": shared, "ShareKey": "sk",
		"SharePassphrase": "sp", "SharePassphraseSignature": "sps", "PassphraseKeyPacket": "pkp", "NameKeyPacket": "nkp",
		"Name": "New Share"})["Share"].(J)["ID"].(string)

	const generated = "abcdefghijkl"
	create := sdkLinkSave(t, generated, 2, 4, nil)
	create["CreatorEmail"] = "alice@example.test"
	sp := "/drive/shares/" + shareID + "/urls"
	url := alice.ok("POST", sp, create)["ShareURL"].(J)
	token, urlID := url["Token"].(string), url["ShareURLID"].(string)
	up := "/drive/unauth/v2/volumes/" + v

	visit := func(password string) *client {
		anon := &client{t: t, base: alice.base}
		if status, res := publicLogin(anon, token, password); status != 200 {
			t.Fatalf("public auth: %d %v", status, res)
		}
		return anon
	}
	canBrowse := func(anon *client) bool {
		status, _ := anon.call("GET", up+"/folders/"+shared+"/children", nil)
		return status == 200
	}
	anon := visit(generated)

	// The owner moves the expiry, then makes the link editable: same password.
	in := time.Now().Add(48 * time.Hour).Unix()
	alice.ok("PUT", sp+"/"+urlID, sdkLinkSave(t, generated, 2, 4, in))
	if !canBrowse(anon) {
		t.Fatal("the visitor lost the link when the owner changed its expiry")
	}
	alice.ok("PUT", sp+"/"+urlID, sdkLinkSave(t, generated, 2, 6, in))
	if !canBrowse(anon) {
		t.Fatal("the visitor lost the link when the owner changed its permissions")
	}
	// The new permissions apply to the open visit at once.
	newFolder := J{"ParentLinkID": shared, "NodeKey": "k", "NodeHashKey": "hk", "NodePassphrase": "p", "NodePassphraseSignature": "s",
		"Name": "enc:anon", "Hash": "hash:anon", "SignatureEmail": ""}
	if status, res := anon.call("POST", up+"/folders", newFolder); status != 200 {
		t.Fatalf("an editable link did not let the visitor add a folder: %d %v", status, res)
	}
	// The Android and iOS apps send an expiry or permissions change alone.
	alice.ok("PUT", sp+"/"+urlID, J{"ExpirationDuration": 3600})
	alice.ok("PUT", sp+"/"+urlID, J{"Permissions": 4})
	if !canBrowse(anon) {
		t.Fatal("the visitor lost the link on an expiry or permissions change from a phone app")
	}

	// Adding a custom password signs the visitor out, with the link's
	// "no longer available" answer rather than 401.
	alice.ok("PUT", sp+"/"+urlID, sdkLinkSave(t, generated+"custom-pass", 3, 4, in))
	if status, res := anon.call("GET", up+"/folders/"+shared+"/children", nil); status != 422 || code(res) != 2501 {
		t.Fatalf("a visitor with the old password kept the link: %d %v", status, res)
	}
	anon = visit(generated + "custom-pass")
	// Removing it does too.
	alice.ok("PUT", sp+"/"+urlID, sdkLinkSave(t, generated, 2, 4, in))
	if canBrowse(anon) {
		t.Fatal("a visitor kept the link after the custom password was removed")
	}
	anon = visit(generated)
	// A password-only edit from a phone app (no permissions or expiry in it)
	// is a new password.
	alice.ok("PUT", sp+"/"+urlID, linkPasswordFields(t, generated+"other-pass", 3))
	if canBrowse(anon) {
		t.Fatal("a visitor kept the link after a password-only edit")
	}
	if got := alice.ok("GET", sp, nil)["ShareURLs"].([]any)[0].(J); got["Flags"].(float64) != 3 {
		t.Fatalf("link after edits: %v", got)
	}
}
