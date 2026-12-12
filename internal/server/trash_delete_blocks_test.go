package server_test

import (
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
)

// Permanently deleting trashed items detaches their blocks (revision_id=”)
// before the block files are removed. blocks has UNIQUE(revision_id, kind,
// idx), so detaching two blocks with the same kind and index (two files in a
// folder, two revisions of one file, or a block left detached by an earlier
// request) used to fail with "UNIQUE constraint failed: blocks.revision_id,
// blocks.kind, blocks.idx" and an internal error.
func TestPermanentDeleteDetachesBlocksWithSameIndex(t *testing.T) {
	c, st := newServer(t)
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	if status, res := c.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	v, root := c.bootstrap()
	vp := "/drive/v2/volumes/" + v

	// A folder holding two uploaded files: both have content block 1 and thumbnail 1.
	dir := c.folder(v, root, "dir")
	c.smallFile(v, dir, "a.txt")
	c.smallFile(v, dir, "b.txt")

	// A file whose draft re-requested block 1, leaving the first block detached
	// until the next cleanup, then committed.
	f, rev, ver := c.createDraftFile(v, root, "c.txt", "uid-c")
	blk := randBytes(1200)
	c.ok("POST", "/drive/blocks", J{"AddressID": c.primaryAddressID(), "VolumeID": v, "LinkID": f, "RevisionID": rev,
		"BlockList": []J{{"Index": 1, "EncSignature": "sig", "Verifier": J{"Token": xor32(ver, blk)}}}, "ThumbnailList": []J{}})
	c.uploadRevisionBlocks(v, f, rev, ver, [][]byte{blk})
	c.commitRevision(v, f, rev)

	// A second file in the trash, deleted on its own.
	g, _, _ := c.smallFile(v, root, "d.txt")

	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{dir, f, g}})

	// Single delete of a trashed file.
	res := c.ok("POST", vp+"/trash/delete_multiple", J{"LinkIDs": []string{g}})
	assertAllOK(t, "delete one", res)
	// The folder with two files and the re-uploaded file, together.
	res = c.ok("POST", vp+"/trash/delete_multiple", J{"LinkIDs": []string{dir, f}})
	assertAllOK(t, "delete folder and file", res)

	if got := c.links(v, dir, f, g); len(got) != 0 {
		t.Fatalf("deleted links still readable: %v", got)
	}
	var orphans, all int
	if err := st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM blocks WHERE revision_id=''`).Scan(&orphans); err != nil {
		t.Fatal(err)
	}
	if err := st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM blocks`).Scan(&all); err != nil {
		t.Fatal(err)
	}
	if orphans != 0 || all != 0 {
		t.Fatalf("blocks left after deleting everything: %d detached, %d total", orphans, all)
	}

	// Emptying the trash goes through the same path: two more folders of files.
	for _, name := range []string{"e", "f"} {
		d := c.folder(v, root, name)
		c.smallFile(v, d, name+"1.txt")
		c.smallFile(v, d, name+"2.txt")
		c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{d}})
	}
	if status, _, res, _ := c.callJSON("DELETE", "/drive/volumes/"+v+"/trash", nil, nil); status != 200 {
		t.Fatalf("empty trash: %d %v", status, res)
	}
	if used := c.ok("GET", "/core/v4/users", nil)["User"].(J)["UsedSpace"].(float64); used != 0 {
		t.Fatalf("used space after deleting everything: %v", used)
	}
}

func assertAllOK(t *testing.T, label string, res J) {
	t.Helper()
	rs, _ := res["Responses"].([]any)
	if len(rs) == 0 {
		t.Fatalf("%s: no responses: %v", label, res)
	}
	for _, r := range rs {
		if code(r.(J)["Response"].(J)) != 1000 {
			t.Fatalf("%s: %v", label, res)
		}
	}
}

// A file trashed before its folder is listed in the trash beside the folder,
// and the web app's trash lists folders first: selecting both and deleting
// them permanently sends the folder, then the file. Deleting the folder
// deletes the file with it, so the file is reported deleted (1000), not as
// missing (2501, which the app shows as "1 item failed to be deleted").
func TestPermanentDeleteFolderAndItemTrashedInsideIt(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v
	dir := c.folder(v, root, "dir")
	sub := c.folder(v, dir, "sub")
	f, _, _ := c.smallFile(v, sub, "inside.txt")
	other, _, _ := c.smallFile(v, root, "other.txt")
	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{f}})
	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{dir, other}})

	res := c.ok("POST", vp+"/trash/delete_multiple", J{"LinkIDs": []string{dir, f, other}})
	for _, id := range []string{dir, f, other} {
		if got := code(responses(res)[id]); got != 1000 {
			t.Fatalf("delete %s: want 1000, got %v", id, res)
		}
	}
	if got := c.links(v, dir, sub, f, other); len(got) != 0 {
		t.Fatalf("deleted links still there: %v", got)
	}
	if tr := c.ok("GET", "/drive/volumes/"+v+"/trash", nil)["Trash"].([]any); len(tr) != 0 {
		t.Fatalf("trash not empty: %v", tr)
	}
	// An item that was already gone before the request is still missing.
	res = c.ok("POST", vp+"/trash/delete_multiple", J{"LinkIDs": []string{f}})
	if got := code(responses(res)[f]); got != 2501 {
		t.Fatalf("delete an item deleted by an earlier request: want 2501, got %v", res)
	}
}
