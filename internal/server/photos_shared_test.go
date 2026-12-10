package server_test

import "testing"

// An album shared with another user: the member finds it in
// albums/shared-with-me, lists its photos and loads them through the photos
// links endpoint of the owner's volume. A photo that was added to the album
// (its parent is the owner's photos root) comes without a parent and with the
// name and passphrase encrypted to the album's key, so the client unlocks it
// through Photo.Albums, as Proton serves it. Photos outside the album stay
// hidden, and the member may only read the owner's photos.
func TestSharedAlbumMember(t *testing.T) {
	alice, bob := twoUsers(t)
	alice.bootstrap()
	bob.bootstrap()
	pv, root := alice.photoVolume()
	pp := "/drive/photos/volumes/" + pv

	p1 := alice.photo(pv, root, "p1", 100, "", nil)
	p2 := alice.photo(pv, root, "p2", 200, "", nil)
	album := alice.ok("POST", pp+"/albums", J{"Locked": false, "Link": J{"Name": "enc:trip", "Hash": "hash:trip", "NodePassphrase": "p",
		"NodePassphraseSignature": "s", "SignatureEmail": "alice@example.test", "NodeKey": "k", "NodeHashKey": "hk", "XAttr": nil}})["Album"].(J)["Link"].(J)["LinkID"].(string)
	alice.ok("POST", pp+"/albums/"+album+"/add-multiple", J{"AlbumData": []J{{"LinkID": p1, "Hash": "album:p1", "Name": "album-enc:p1",
		"NameSignatureEmail": "alice@example.test", "NodePassphrase": "album-p", "ContentHash": "ch:p1"}}})
	// Uploaded straight into the album: a child of it.
	p3 := alice.photo(pv, album, "p3", 300, "", nil)

	// Before the invitation is accepted bob sees nothing.
	if got := bob.ok("GET", "/drive/photos/albums/shared-with-me", nil)["Albums"].([]any); len(got) != 0 {
		t.Fatalf("shared albums before sharing: %v", got)
	}
	if status, res := bob.call("GET", pp+"/albums/"+album+"/children", nil); status != 422 || code(res) != 2501 {
		t.Fatalf("album children for a stranger: %d %v", status, res)
	}
	if status, res := bob.call("POST", pp+"/links", J{"LinkIDs": []string{album, p1}}); status != 422 || code(res) != 2501 {
		t.Fatalf("photo links for a stranger: %d %v", status, res)
	}

	shareID := alice.newShare(pv, album)
	inv := alice.invite(shareID, "bob@example.test", 4)
	bob.ok("POST", "/drive/v2/shares/invitations/"+inv+"/accept", J{"SessionKeySignature": "sks"})

	shared := bob.ok("GET", "/drive/photos/albums/shared-with-me", nil)["Albums"].([]any)
	if len(shared) != 1 || shared[0].(J)["LinkID"] != album || shared[0].(J)["VolumeID"] != pv || shared[0].(J)["PhotoCount"].(float64) != 2 {
		t.Fatalf("albums shared with bob: %v", shared)
	}
	// Not one of alice's own albums for her.
	if got := alice.ok("GET", "/drive/photos/albums/shared-with-me", nil)["Albums"].([]any); len(got) != 0 {
		t.Fatalf("alice's own album listed as shared with her: %v", got)
	}

	children := bob.ok("GET", pp+"/albums/"+album+"/children", nil)["Photos"].([]any)
	if !same(ids(children, "LinkID"), p3, p1) {
		t.Fatalf("album children for the member: %v", children)
	}

	links := bob.photoLinks(pv, album, p1, p2, p3)
	if _, ok := links[p2]; ok {
		t.Fatalf("a photo outside the album was shown to the member: %v", links[p2])
	}
	if links[album]["Link"].(J)["Type"].(float64) != 3 {
		t.Fatalf("album for the member: %v", links[album])
	}
	l1 := links[p1]["Link"].(J)
	if l1["ParentLinkID"] != nil || l1["Name"] != "album-enc:p1" || l1["NameHash"] != "album:p1" || l1["NodePassphrase"] != "album-p" ||
		l1["NodePassphraseSignature"] != "s" || l1["SignatureEmail"] != "alice@example.test" {
		t.Fatalf("added photo for the member: %v", l1)
	}
	albums := links[p1]["Photo"].(J)["Albums"].([]any)
	if len(albums) != 1 || albums[0].(J)["AlbumLinkID"] != album {
		t.Fatalf("albums of the added photo: %v", albums)
	}
	// A photo uploaded into the album keeps its parent, the album.
	if l3 := links[p3]["Link"].(J); l3["ParentLinkID"] != album || l3["Name"] != "enc:p3" {
		t.Fatalf("uploaded photo for the member: %v", l3)
	}
	// The owner still sees her own names and parents.
	if l := alice.photoLinks(pv, p1)[p1]["Link"].(J); l["ParentLinkID"] != root || l["Name"] != "enc:p1" {
		t.Fatalf("added photo for the owner: %v", l)
	}

	// Reading through the album gives no right to change the owner's photo.
	res := bob.ok("POST", "/drive/v2/volumes/"+pv+"/trash_multiple", J{"LinkIDs": []string{p1}})
	if r := responses(res)[p1]; r["Code"].(float64) == 1000 {
		t.Fatalf("the member trashed the owner's photo: %v", res)
	}

	// Once the photo leaves the album, the member loses it.
	alice.ok("POST", pp+"/albums/"+album+"/remove-multiple", J{"LinkIDs": []string{p1}})
	if _, ok := bob.photoLinks(pv, p1)[p1]; ok {
		t.Fatal("a photo removed from the album is still shown to the member")
	}
}
