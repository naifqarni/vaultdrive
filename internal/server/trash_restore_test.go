package server_test

import "testing"

// A folder trashed after something inside it was trashed is listed in the
// trash beside it. Restoring both at once works in whatever order they were
// selected (the web app sorts the trash by name): the folder comes back
// first, then what was inside it. The results keep the order asked for.
func TestRestoreFolderAndItemTrashedInsideItAnyOrder(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v
	dir := c.folder(v, root, "zz-dir")
	sub := c.folder(v, dir, "mm-sub")
	f, _, _ := c.smallFile(v, sub, "aa.txt")
	other, _, _ := c.smallFile(v, root, "other.txt")
	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{f}})
	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{sub}})
	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{dir, other}})

	ids := []string{f, other, sub, dir}
	res := c.ok("PUT", vp+"/trash/restore_multiple", J{"LinkIDs": ids})
	got := res["Responses"].([]any)
	if len(got) != len(ids) {
		t.Fatalf("responses: %v", res)
	}
	for i, id := range ids {
		r := got[i].(J)
		if r["LinkID"] != id || code(r["Response"].(J)) != 1000 {
			t.Fatalf("response %d: want %s restored, got %v", i, id, res)
		}
	}
	for _, raw := range c.links(v, dir, sub, f, other) {
		if l := raw.(J)["Link"].(J); l["State"] != float64(1) {
			t.Fatalf("not restored: %v", l)
		}
	}
	if tr := c.ok("GET", "/drive/volumes/"+v+"/trash", nil)["Trash"].([]any); len(tr) != 0 {
		t.Fatalf("trash not empty: %v", tr)
	}

	// Alone, an item cannot come back while a folder above it is still in
	// the trash: it would leave the trash and show up nowhere.
	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{f}})
	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{dir}})
	res = c.ok("PUT", vp+"/trash/restore_multiple", J{"LinkIDs": []string{f}})
	if got := code(responses(res)[f]); got != 2000 {
		t.Fatalf("restore under a trashed folder: want 2000, got %v", res)
	}
	if l := c.links(v, f)[0].(J)["Link"].(J); l["State"] != float64(2) {
		t.Fatalf("item left the trash: %v", l)
	}
}
