package server_test

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/rts"
)

// A document inside a trashed folder is in the trash with it: it leaves the
// Docs Recent list, opens read-only and takes no edits, even from an editor
// who had it open, and it comes back writable when the folder is restored.
func TestDocsInTrashedFolder(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v
	dir := c.folder(v, root, "dir")
	sub := c.folder(v, dir, "sub")
	inside := c.createDoc(v, sub, 1)
	outside := c.createDoc(v, root, 1)
	dp := "/docs/volumes/" + v + "/documents/" + inside
	for _, d := range []string{inside, outside} {
		c.ok("GET", "/docs/volumes/"+v+"/documents/"+d+"/meta", nil)
	}
	recent := func() map[string]bool {
		out := map[string]bool{}
		for _, r := range c.ok("GET", "/docs/recent", nil)["RecentDocuments"].([]any) {
			out[r.(J)["LinkID"].(string)] = true
		}
		return out
	}
	tokenPerms := func() int {
		vt := c.ok("POST", dp+"/tokens", J{"LastCommitID": nil})["ValetToken"].(J)["Token"].(string)
		payload, _ := base64.RawURLEncoding.DecodeString(strings.Split(vt, ".")[1])
		var claims struct{ Permissions int }
		json.Unmarshal(payload, &claims)
		return claims.Permissions
	}
	writable := tokenPerms()
	if r := recent(); !r[inside] || !r[outside] || writable&2 == 0 {
		t.Fatalf("before trash: recent %v, token permissions %d", r, writable)
	}
	open := connect(t, c.base, token(t, c, dp, nil))
	open.joined(0)

	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{dir}})
	if r := recent(); r[inside] || !r[outside] {
		t.Fatalf("Docs Recent lists a document of a trashed folder: %v", r)
	}
	c.ok("GET", dp+"/meta", nil) // still opens, to read
	if p := tokenPerms(); p&2 != 0 {
		t.Fatalf("a document in a trashed folder opens writable: permissions %d", p)
	}
	du, _ := newUpdate("alice@example.test")
	if status, _ := c.raw("POST", dp+"/seed-initial-commit", (&rts.Commit{Updates: [][]byte{du}, Version: 1}).Marshal(), nil); status != 422 {
		t.Fatal("a document in a trashed folder accepted a write")
	}
	open.send(rts.MarshalClientUpdates([][]byte{du}))
	if code := closeCode(t, open); code != rts.CloseInternalError {
		t.Fatalf("an open editor wrote to a document in a trashed folder (closed with %d)", code)
	}
	if ids := c.ok("GET", dp+"/meta", nil)["Document"].(J)["CommitIDs"].([]any); len(ids) != 0 {
		t.Fatalf("commits after writes in the trash: %v", ids)
	}

	c.ok("PUT", vp+"/trash/restore_multiple", J{"LinkIDs": []string{dir}})
	if r, p := recent(), tokenPerms(); !r[inside] || p != writable {
		t.Fatalf("after restore: recent %v, token permissions %d", r, p)
	}
}
