package server_test

import "testing"

// Deleting a public link changes the item's Sharing.ShareURLID, which the
// SDK turns into isSharedByUrl: the web app's "Copy link" action and link
// icon. Creating the link already records a volume event so the item is
// refetched; deleting it must too, or the item keeps offering a link that no
// longer exists. The share stays, because the folder is still shared with a
// person.
func TestDeletingPublicLinkUpdatesItem(t *testing.T) {
	alice, bob := twoUsers(t)
	v, root := alice.bootstrap()
	bob.bootstrap()
	for _, multiple := range []bool{false, true} {
		folder := alice.folder(v, root, map[bool]string{false: "one", true: "many"}[multiple])
		shareID := alice.newShare(v, folder)
		inv := alice.invite(shareID, "bob@example.test", 4)
		bob.ok("POST", "/drive/v2/shares/invitations/"+inv+"/accept", J{"SessionKeySignature": "sks"})
		_, urlID := alice.publicURL(shareID, "abcdefghijkl", 2)

		cur := alice.ok("GET", "/drive/volumes/"+v+"/events/latest", nil)["EventID"].(string)
		if multiple {
			alice.ok("POST", "/drive/shares/"+shareID+"/urls/delete_multiple", J{"ShareURLIDs": []string{urlID}})
		} else {
			alice.ok("DELETE", "/drive/shares/"+shareID+"/urls/"+urlID, nil)
		}
		found := false
		for _, e := range alice.v2Events(v, cur)["Events"].([]any) {
			if e.(J)["Link"].(J)["LinkID"] == folder {
				found = true
			}
		}
		if !found {
			t.Fatalf("multiple=%v: no event for the item after deleting its public link", multiple)
		}
		l := alice.links(v, folder)[0].(J)
		if sh, _ := l["Sharing"].(J); sh == nil || sh["ShareURLID"] != nil {
			t.Fatalf("multiple=%v: sharing after deleting the link: %v", multiple, l["Sharing"])
		}
	}
}
