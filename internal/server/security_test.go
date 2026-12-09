package server_test

import (
	"encoding/base64"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
)

// Regression tests for the findings in docs/security-review.md.

// draftFile creates a draft file in a folder and returns its link and revision IDs and its verification code.
func (c *client) draftFile(v, parent, name string) (linkID, revID string, code []byte) {
	c.t.Helper()
	ckp := randBytes(96)
	file := c.ok("POST", "/drive/v2/volumes/"+v+"/files", J{"ParentLinkID": parent, "Name": "enc:" + name, "Hash": "hash:" + name,
		"MIMEType": "text/plain", "NodeKey": "k", "NodePassphrase": "p", "NodePassphraseSignature": "s",
		"ContentKeyPacket": base64.StdEncoding.EncodeToString(ckp)})["File"].(J)
	return file["ID"].(string), file["RevisionID"].(string), ckp[len(ckp)-32:]
}

// twoUsers starts a server with alice and bob signed in.
func twoUsers(t *testing.T) (alice, bob *client) {
	alice, st := newServer(t)
	bob = &client{t: t, base: alice.base}
	for _, u := range []*struct {
		c    *client
		name string
	}{{alice, "alice"}, {bob, "bob"}} {
		if _, err := account.Create(st, account.Params{Name: u.name, Email: u.name + "@example.test", Password: []byte("password " + u.name), MaxSpace: 64 << 20}); err != nil {
			t.Fatal(err)
		}
		if status, res := u.c.login(u.name, "password "+u.name); status != 200 {
			t.Fatalf("login: %v", res)
		}
	}
	return alice, bob
}

// A volume owner must not be able to request upload URLs for a revision
// that lives in someone else's volume by naming their own volume.
func TestBlockUploadStaysInVolume(t *testing.T) {
	alice, bob := twoUsers(t)
	v, root := alice.bootstrap()
	linkID, revID, _ := alice.draftFile(v, root, "secret")
	bv, _ := bob.bootstrap()
	status, res := bob.call("POST", "/drive/blocks", J{"VolumeID": bv, "LinkID": linkID, "RevisionID": revID,
		"BlockList": []J{{"Index": 1}}})
	if status != 422 || code(res) != 2501 {
		t.Fatalf("bob got upload URLs for alice's draft: %d %v", status, res)
	}
	// Nor through his own volume with a link ID from another volume elsewhere.
	if status, res := bob.call("GET", "/drive/v2/volumes/"+bv+"/links/"+linkID+"/revisions/"+revID+"/verification", nil); status != 422 || code(res) != 2501 {
		t.Fatalf("verification of a foreign link: %d %v", status, res)
	}
}

// After a revision is committed, its blocks cannot be replaced with an
// upload token that has not expired yet.
func TestCommittedBlocksAreImmutable(t *testing.T) {
	c, v, root := setup(t)
	linkID, revID, vcode := c.draftFile(v, root, "file")
	block := randBytes(1000)
	up := c.ok("POST", "/drive/blocks", J{"VolumeID": v, "LinkID": linkID, "RevisionID": revID,
		"BlockList": []J{{"Index": 1, "Verifier": J{"Token": xor32(vcode, block)}}}})
	l := up["UploadLinks"].([]any)[0].(J)
	if status, body := c.storage("POST", l["BareURL"].(string), l["Token"].(string), block); status != 200 {
		t.Fatalf("upload: %d %s", status, body)
	}
	c.ok("PUT", "/drive/v2/volumes/"+v+"/files/"+linkID+"/revisions/"+revID, J{"ManifestSignature": "m"})

	other := randBytes(1000)
	copy(other, block[:32]) // passes the verifier check
	if status, body := c.storage("POST", l["BareURL"].(string), l["Token"].(string), other); status != 422 {
		t.Fatalf("overwrite of a committed block: %d %s", status, body)
	}
	rev := c.ok("GET", "/drive/v2/volumes/"+v+"/files/"+linkID+"/revisions/"+revID, nil)["Revision"].(J)
	b := rev["Blocks"].([]any)[0].(J)
	if status, data := c.storage("GET", b["BareURL"].(string), b["Token"].(string), nil); status != 200 || string(data) != string(block) {
		t.Fatal("committed block content changed")
	}
}
