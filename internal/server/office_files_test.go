package server_test

import (
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
)

// The Docs page's list (office_files.go): a person's own office files and
// the shared ones they opened, newest first; not other files, not Proton
// Docs documents, not what is trashed, and not what they can no longer read.
func TestOfficeFiles(t *testing.T) {
	alice, st := newServer(t)
	bob := &client{t: t, base: alice.base}
	for _, u := range []struct {
		c    *client
		name string
	}{{alice, "alice"}, {bob, "bob"}} {
		if _, err := account.Create(st, account.Params{Name: u.name, Email: u.name + "@example.test", Password: []byte("password1"), MaxSpace: 64 << 20}); err != nil {
			t.Fatal(err)
		}
		u.c.login(u.name, "password1")
	}
	v, root := alice.bootstrap()
	bv, broot := bob.bootstrap()
	shared := alice.folder(v, root, "shared")
	dir := alice.folder(v, root, "dir")
	doc, _, _ := alice.smallFile(v, root, "a.docx")
	sheet, _, _ := alice.smallFile(v, dir, "b.xlsx")
	slides, _, _ := alice.smallFile(v, shared, "c.pptx")
	text, _, _ := alice.smallFile(v, root, "d.txt")
	proton, _, _ := alice.smallFile(v, root, "e")
	gone, _, _ := alice.smallFile(v, root, "f.docx")
	bobs, _, _ := bob.smallFile(bv, broot, "g.odt")
	set := func(link, mime string, modified int64) {
		st.SystemQ("test").Exec(`UPDATE links SET mime=?, modified=? WHERE id=?`, mime, modified, link)
	}
	set(doc, "application/vnd.openxmlformats-officedocument.wordprocessingml.document", 1000)
	set(sheet, "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", 3000)
	set(slides, "application/vnd.openxmlformats-officedocument.presentationml.presentation", 2000)
	set(text, "text/plain", 9000)
	set(proton, "application/vnd.proton.doc", 9000)
	set(gone, "application/vnd.openxmlformats-officedocument.wordprocessingml.document", 9000)
	set(bobs, "application/vnd.oasis.opendocument.text", 500)
	alice.ok("POST", "/drive/v2/volumes/"+v+"/trash_multiple", J{"LinkIDs": []string{gone}})

	files := func(c *client) []string { return linkIDsOf(c.ok("GET", "/drive/v2/office/files", nil), "Items") }
	got := alice.ok("GET", "/drive/v2/office/files", nil)
	if l := linkIDsOf(got, "Items"); !sameList(l, []string{sheet, slides, doc}) {
		t.Fatalf("office files: %v", got)
	}
	if e := got["Items"].([]any)[0].(J); e["VolumeID"] != v || e["Time"] != float64(3000) {
		t.Fatalf("office file entry: %v", e)
	}
	// Opening one moves it up.
	alice.ok("POST", "/drive/recently-accessed-items", J{"RecentlyAccessedItems": []J{{"VolumeID": v, "LinkID": doc, "AccessTime": 5000}}})
	if l := files(alice); !sameList(l, []string{doc, sheet, slides}) {
		t.Fatalf("office files after opening: %v", l)
	}
	// A trashed folder takes its files out of the list.
	alice.ok("POST", "/drive/v2/volumes/"+v+"/trash_multiple", J{"LinkIDs": []string{dir}})
	if l := files(alice); !sameList(l, []string{doc, slides}) {
		t.Fatalf("office files with a trashed folder: %v", l)
	}

	// Bob sees his own, and a shared one only once he opened it and while it
	// is still shared with him; never alice's others.
	if l := files(bob); !sameList(l, []string{bobs}) {
		t.Fatalf("bob's office files: %v", l)
	}
	alice.shareWith(v, shared, bob, "bob@example.test", 4)
	bob.ok("POST", "/drive/recently-accessed-items", J{"RecentlyAccessedItems": []J{{"VolumeID": v, "LinkID": slides, "AccessTime": 7000}}})
	if l := files(bob); !sameList(l, []string{slides, bobs}) {
		t.Fatalf("bob's office files with a shared one: %v", l)
	}
	st.SystemQ("test").Exec(`DELETE FROM members WHERE share_id IN (SELECT id FROM shares WHERE link_id=?)`, shared)
	if l := files(bob); !sameList(l, []string{bobs}) {
		t.Fatalf("bob's office files after unsharing: %v", l)
	}
	// Signed out, nothing.
	if status, _ := (&client{t: t, base: alice.base}).call("GET", "/drive/v2/office/files", nil); status != 401 {
		t.Fatalf("anonymous list: %d", status)
	}
}
