package server_test

import (
	"encoding/base64"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// TestFolderLimits checks rule 10.3: 200300 when a folder is full and 200301
// when a link would end up nested too deep, on create, draft, move and copy.
func TestFolderLimits(t *testing.T) {
	c, st := newServerCfg(t, server.Config{MaxFolderChildren: 3, MaxFolderDepth: 3})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	if status, res := c.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	v, root := c.bootstrap()
	vp := "/drive/v2/volumes/" + v
	expect := func(what string, want float64, status int, res J) {
		t.Helper()
		if status != 422 || code(res) != want {
			t.Fatalf("%s: %d %v, want 422 / %v", what, status, res, want)
		}
	}
	folderReq := func(parent, name string) J {
		return J{"ParentLinkID": parent, "NodeKey": "k", "NodeHashKey": "hk", "NodePassphrase": "p", "NodePassphraseSignature": "s",
			"SignatureEmail": "alice@example.test", "Name": "enc:" + name, "Hash": "hash:" + name}
	}
	draftReq := func(parent, name string) J {
		return J{"ParentLinkID": parent, "Name": "enc:" + name, "Hash": "hash:" + name, "MIMEType": "text/plain",
			"NodeKey": "k", "NodePassphrase": "p", "NodePassphraseSignature": "s",
			"ContentKeyPacket": base64.StdEncoding.EncodeToString(randBytes(64)), "SignatureAddress": "alice@example.test"}
	}
	moveReq := func(parent, name, original string) J {
		return J{"ParentLinkID": parent, "NodePassphrase": "p", "Name": "enc:" + name, "Hash": "hash:" + name, "OriginalHash": "hash:" + original}
	}
	copyReq := func(parent, name string) J {
		return J{"TargetVolumeID": v, "TargetParentLinkID": parent, "Name": "enc:" + name, "Hash": "hash:" + name, "NodePassphrase": "p"}
	}

	// Depth: root is 0, so a, b, c sit at depths 1 to 3 and nothing fits below c.
	a := c.folder(v, root, "a")
	b := c.folder(v, a, "b")
	cc := c.folder(v, b, "c")
	status, res := c.call("POST", vp+"/folders", folderReq(cc, "d"))
	expect("folder too deep", 200301, status, res)
	status, res = c.call("POST", vp+"/files", draftReq(cc, "f"))
	expect("draft too deep", 200301, status, res)
	// Moving b (one level below it) under root is fine; moving a under b's
	// sibling x would put c at depth 4.
	x := c.folder(v, root, "x")
	status, res = c.call("PUT", vp+"/links/"+a+"/move", moveReq(x, "a", "a"))
	expect("move too deep", 200301, status, res)
	status, res = c.call("POST", "/drive/volumes/"+v+"/links/"+a+"/copy", copyReq(x, "a copy"))
	expect("copy too deep", 200301, status, res)
	c.ok("PUT", vp+"/links/"+b+"/move", moveReq(root, "b", "b"))

	// Children: root now holds a, x and b, the limit.
	status, res = c.call("POST", vp+"/folders", folderReq(root, "y"))
	expect("folder in full folder", 200300, status, res)
	status, res = c.call("POST", vp+"/files", draftReq(root, "f"))
	expect("draft in full folder", 200300, status, res)
	status, res = c.call("POST", "/drive/volumes/"+v+"/links/"+cc+"/copy", copyReq(root, "c copy"))
	expect("copy into full folder", 200300, status, res)
	status, res = c.call("PUT", vp+"/links/"+cc+"/move", moveReq(root, "c", "c"))
	expect("move into full folder", 200300, status, res)
	// A node already in the folder does not count against it when it moves there again.
	c.ok("PUT", vp+"/links/"+b+"/move", moveReq(root, "b2", "b"))
	// Trashing a child frees a slot.
	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{x}})
	c.folder(v, root, "y")
}
