package server_test

import (
	"testing"
)

// A saved public link ("Save for later") is listed in Shared with me by the
// name the SDK decrypts with the share key alone (decryptBookmarkName): the
// person who saved it has no access to the item's parent. The bookmark's
// Token must therefore carry the name, and the passphrase, with the share's
// key packets, as the public link's own root does; GET drive/urls/{token}
// gives the same Token to a visitor.
func TestBookmarkTokenOpensWithShareKey(t *testing.T) {
	alice, bob := twoUsers(t)
	v, root := alice.bootstrap()
	bob.bootstrap()
	parentKey, shareKey := keyRing(t, "parent"), keyRing(t, "share")
	pass, passKP := pgpPair(t, parentKey, shareKey, "node passphrase")
	name, nameKP := pgpPair(t, parentKey, shareKey, "holiday photos")

	shared := alice.ok("POST", "/drive/v2/volumes/"+v+"/folders", J{
		"ParentLinkID": root, "NodeKey": "k", "NodeHashKey": "hk", "NodePassphrase": pass, "NodePassphraseSignature": "s",
		"SignatureEmail": "alice@example.test", "Name": name, "Hash": "hash:shared",
	})["Folder"].(J)["ID"].(string)
	addr := alice.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"]
	shareID := alice.ok("POST", "/drive/volumes/"+v+"/shares", J{"AddressID": addr, "RootLinkID": shared, "ShareKey": "sk",
		"SharePassphrase": "sp", "SharePassphraseSignature": "sps", "PassphraseKeyPacket": passKP, "NameKeyPacket": nameKP,
		"Name": "New Share"})["Share"].(J)["ID"].(string)
	const password = "abcdefghijkl"
	token, _ := alice.publicURL(shareID, password, 2)

	// Bob opens the link and saves it for later.
	bobAddr := bob.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)
	bob.ok("POST", "/drive/v2/urls/"+token+"/bookmark", J{"BookmarkShareURL": J{"AddressID": bobAddr["ID"],
		"AddressKeyID": bobAddr["Keys"].([]any)[0].(J)["ID"], "EncryptedUrlPassword": "enc-pass"}})
	bms := bob.ok("GET", "/drive/v2/shared-bookmarks", nil)["Bookmarks"].([]any)
	if len(bms) != 1 {
		t.Fatalf("bookmarks: %v", bms)
	}
	tk := bms[0].(J)["Token"].(J)
	if got := openWith(t, shareKey, tk["Name"]); got != "holiday photos" {
		t.Fatalf("bookmark name does not open with the share key: %q", got)
	}
	if got := openWith(t, shareKey, tk["NodePassphrase"]); got != "node passphrase" {
		t.Fatalf("bookmark node passphrase does not open with the share key: %q", got)
	}

	anon := &client{t: t, base: alice.base}
	if status, res := publicLogin(anon, token, password); status != 200 {
		t.Fatalf("public auth: %d %v", status, res)
	}
	tk = anon.ok("GET", "/drive/urls/"+token, nil)["Token"].(J)
	if got := openWith(t, shareKey, tk["Name"]); got != "holiday photos" {
		t.Fatalf("token name does not open with the share key: %q", got)
	}
}
