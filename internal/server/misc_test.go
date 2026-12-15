package server_test

import (
	"bytes"
	"encoding/base64"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
)

// smallFile uploads a one-block file and returns its link ID, revision ID and content.
func (c *client) smallFile(v, parent, name string) (string, string, []byte) {
	c.t.Helper()
	ckp := randBytes(64)
	block := randBytes(1500)
	meta := J{"ParentLinkID": parent, "Name": "enc:" + name, "NameHash": "hash:" + name, "NodePassphrase": "p", "NodePassphraseSignature": "s",
		"SignatureEmail": "alice@example.test", "NodeKey": "k", "MIMEType": "text/plain", "ContentKeyPacket": base64.StdEncoding.EncodeToString(ckp),
		"ContentKeyPacketSignature": "cks", "ManifestSignature": "m", "ContentBlockEncSignature": "es",
		"ContentBlockVerificationToken": xor32(ckp[32:], block), "XAttr": "x", "ChecksumVerified": true}
	status, res := c.small("/drive/v2/volumes/"+v+"/files/small", meta, map[string][]byte{"ContentBlock": block, "ThumbnailBlockType_1": randBytes(100)})
	if status != 200 {
		c.t.Fatalf("small upload: %d %v", status, res)
	}
	return res["LinkID"].(string), res["RevisionID"].(string), block
}

func code(res J) float64 { f, _ := res["Code"].(float64); return f }

func TestDriveSettings(t *testing.T) {
	c, _, _ := setup(t)
	if c.ok("GET", "/drive/me/active", nil)["Active"] != true {
		t.Fatal("me/active")
	}
	got := c.ok("GET", "/drive/me/settings", nil)
	us, def := got["UserSettings"].(J), got["Defaults"].(J)
	if us["Layout"] != nil || us["Sort"] != nil || def["ContentSearchEnabled"] != true || len(def["PhotoTags"].([]any)) != 10 {
		t.Fatalf("default settings: %v", got)
	}
	put := c.ok("PUT", "/drive/me/settings", J{"Layout": 1, "Sort": -2, "ContentSearchEnabled": false, "PhotoTags": []int{3, 1}})["UserSettings"].(J)
	if put["Layout"].(float64) != 1 || put["Sort"].(float64) != -2 || put["ContentSearchEnabled"] != false {
		t.Fatalf("put settings: %v", put)
	}
	// Settings not named in a request stay as they are; null resets one.
	c.ok("PUT", "/drive/me/settings", J{"Sort": nil, "RevisionRetentionDays": 30})
	us = c.ok("GET", "/drive/me/settings", nil)["UserSettings"].(J)
	if us["Layout"].(float64) != 1 || us["Sort"] != nil || us["RevisionRetentionDays"].(float64) != 30 || len(us["PhotoTags"].([]any)) != 2 {
		t.Fatalf("settings after partial update: %v", us)
	}
	for _, bad := range []J{{"Layout": 7}, {"Sort": 3}, {"PhotoTags": []int{1, 1}}, {"RevisionRetentionDays": 5}} {
		if status, res := c.call("PUT", "/drive/me/settings", bad); status != 422 || code(res) != 2001 {
			t.Fatalf("invalid setting %v accepted: %d %v", bad, status, res)
		}
	}
}

func TestCopy(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v
	dir := c.folder(v, root, "dir")
	sub := c.folder(v, dir, "sub")
	fileID, _, content := c.smallFile(v, sub, "a.txt")
	used := c.ok("GET", "/core/v4/users", nil)["User"].(J)["UsedSpace"].(float64)
	latest := c.ok("GET", "/drive/volumes/"+v+"/events/latest", nil)["EventID"].(string)

	copyReq := func(target, name string) J {
		return J{"TargetVolumeID": v, "TargetParentLinkID": target, "Name": "enc:" + name, "Hash": "hash:" + name,
			"NodePassphrase": "p2", "NameSignatureEmail": "alice@example.test"}
	}
	// Copying a folder into itself copies what was there before the copy.
	newDir := c.ok("POST", "/drive/volumes/"+v+"/links/"+dir+"/copy", copyReq(dir, "dir copy"))["LinkID"].(string)
	l := c.links(v, newDir)[0].(J)["Link"].(J)
	if l["ParentLinkID"] != dir || l["Name"] != "enc:dir copy" || l["NodePassphrase"] != "p2" || l["NodeKey"] != "k" {
		t.Fatalf("copied folder: %v", l)
	}
	kids := c.children(v, newDir)
	if len(kids) != 1 || kids[0] == sub {
		t.Fatalf("copied folder children: %v", kids)
	}
	newSub := kids[0].(string)
	files := c.children(v, newSub)
	if len(files) != 1 || files[0] == fileID {
		t.Fatalf("copied subfolder children: %v", files)
	}
	f := c.links(v, files[0].(string))[0].(J)
	if f["Link"].(J)["Name"] != "enc:a.txt" || f["File"].(J)["ActiveRevision"] == nil {
		t.Fatalf("copied file: %v", f)
	}
	rev := c.ok("GET", vp+"/files/"+files[0].(string)+"/revisions/"+f["File"].(J)["ActiveRevision"].(J)["RevisionID"].(string), nil)["Revision"].(J)
	b := rev["Blocks"].([]any)[0].(J)
	if _, data := c.storage("GET", b["BareURL"].(string), b["Token"].(string), nil); !bytes.Equal(data, content) {
		t.Fatal("copied file content differs")
	}
	if now := c.ok("GET", "/core/v4/users", nil)["User"].(J)["UsedSpace"].(float64); now != 2*used {
		t.Fatalf("used space after copy: %v, want %v", now, 2*used)
	}
	if ev := c.ok("GET", "/drive/v2/volumes/"+v+"/events/"+latest, nil)["Events"].([]any); len(ev) != 3 {
		t.Fatalf("copy events: %v", ev)
	}

	// Deleting the original leaves the copy readable.
	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{fileID}})
	c.ok("POST", vp+"/trash/delete_multiple", J{"LinkIDs": []string{fileID}})
	if _, data := c.storage("GET", b["BareURL"].(string), b["Token"].(string), nil); !bytes.Equal(data, content) {
		t.Fatal("copy lost its data when the original was deleted")
	}

	if status, res := c.call("POST", "/drive/volumes/"+v+"/links/"+dir+"/copy", copyReq(dir, "dir copy")); status != 422 || code(res) != 2500 {
		t.Fatalf("copy onto a taken name: %d %v", status, res)
	}
	if status, res := c.call("POST", "/drive/volumes/"+v+"/links/"+root+"/copy", copyReq(dir, "root")); status != 422 || code(res) != 2000 {
		t.Fatalf("copy of the root: %d %v", status, res)
	}
	if status, res := c.call("POST", "/drive/volumes/"+v+"/links/"+dir+"/copy", copyReq("nope", "x")); status != 422 || code(res) != 2501 {
		t.Fatalf("copy into a missing folder: %d %v", status, res)
	}
}

// shareWith shares a folder of the caller's volume with another user, who accepts.
func (c *client) shareWith(v, folder string, to *client, email string, perms int) {
	c.t.Helper()
	addr := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"]
	shareID := c.ok("POST", "/drive/volumes/"+v+"/shares", J{"AddressID": addr, "RootLinkID": folder, "ShareKey": "sk", "SharePassphrase": "sp",
		"SharePassphraseSignature": "sps", "PassphraseKeyPacket": "pkp", "NameKeyPacket": "nkp", "Name": "New Share"})["Share"].(J)["ID"].(string)
	inv := c.ok("POST", "/drive/v2/shares/"+shareID+"/invitations", J{"Invitation": J{"InviterEmail": "alice@example.test", "InviteeEmail": email,
		"Permissions": perms, "KeyPacket": base64.StdEncoding.EncodeToString([]byte("kp")), "KeyPacketSignature": "kps"}})["Invitation"].(J)
	to.ok("POST", "/drive/v2/shares/invitations/"+inv["InvitationID"].(string)+"/accept", J{"SessionKeySignature": "sks"})
}

func TestCopyQuotaAndOwnership(t *testing.T) {
	c, st := newServer(t)
	for _, n := range []string{"alice", "bob"} {
		if _, err := account.Create(st, account.Params{Name: n, Email: n + "@example.test", Password: []byte("password1"), MaxSpace: 3000}); err != nil {
			t.Fatal(err)
		}
	}
	c.login("alice", "password1")
	v, root := c.bootstrap()
	fileID, _, _ := c.smallFile(v, root, "big")
	req := J{"TargetVolumeID": v, "TargetParentLinkID": root, "Name": "enc:big2", "Hash": "hash:big2", "NodePassphrase": "p", "NameSignatureEmail": "alice@example.test"}
	if status, res := c.call("POST", "/drive/volumes/"+v+"/links/"+fileID+"/copy", req); status != 422 || code(res) != 200002 {
		t.Fatalf("copy over quota: %d %v", status, res)
	}
	bob := &client{t: t, base: c.base}
	bob.login("bob", "password1")
	bv, broot := bob.bootstrap()
	if status, _ := bob.call("POST", "/drive/volumes/"+v+"/links/"+fileID+"/copy", J{"TargetVolumeID": bv, "TargetParentLinkID": broot,
		"Name": "x", "Hash": "x", "NodePassphrase": "p"}); status != 422 {
		t.Fatal("copy from another user's volume succeeded")
	}
	if status, _ := c.call("POST", "/drive/volumes/"+v+"/links/"+fileID+"/copy", J{"TargetVolumeID": bv, "TargetParentLinkID": broot,
		"Name": "x", "Hash": "x", "NodePassphrase": "p"}); status != 422 {
		t.Fatal("copy into another user's volume succeeded")
	}
	c.ok("POST", "/drive/v2/volumes/"+v+"/trash_multiple", J{"LinkIDs": []string{fileID}})
	c.ok("POST", "/drive/v2/volumes/"+v+"/trash/delete_multiple", J{"LinkIDs": []string{fileID}})

	// A viewer of a shared folder may copy out of it into their own volume,
	// which charges their quota, but not into the shared folder.
	shared := c.folder(v, root, "shared")
	small, _, _ := c.smallFile(v, shared, "s")
	c.shareWith(v, shared, bob, "bob@example.test", 4)
	toBob := J{"TargetVolumeID": bv, "TargetParentLinkID": broot, "Name": "enc:s", "Hash": "hash:s", "NodePassphrase": "p"}
	copied := bob.ok("POST", "/drive/volumes/"+v+"/links/"+small+"/copy", toBob)["LinkID"].(string)
	if got := bob.children(bv, broot); len(got) != 1 || got[0] != copied {
		t.Fatalf("bob's root after copy: %v", got)
	}
	if bob.ok("GET", "/core/v4/users", nil)["User"].(J)["UsedSpace"].(float64) == 0 {
		t.Fatal("the copy did not count against the target owner's quota")
	}
	intoShared := J{"TargetVolumeID": v, "TargetParentLinkID": shared, "Name": "enc:s2", "Hash": "hash:s2", "NodePassphrase": "p"}
	if status, res := bob.call("POST", "/drive/volumes/"+v+"/links/"+small+"/copy", intoShared); status != 422 || code(res) != 2011 {
		t.Fatalf("viewer copied into the shared folder: %d %v", status, res)
	}
	// Recently accessed only records what the user can read.
	bob.ok("POST", "/drive/recently-accessed-items", J{"RecentlyAccessedItems": []J{{"VolumeID": v, "LinkID": small, "AccessTime": 10}, {"VolumeID": v, "LinkID": root, "AccessTime": 20}}})
	var n int
	st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM recently_accessed r JOIN users u ON u.id=r.user_id WHERE u.name='bob'`).Scan(&n)
	if n != 1 {
		t.Fatalf("bob has %d recently accessed items, want 1", n)
	}
}

func TestRecentlyAccessedAndSearch(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v
	dir := c.folder(v, root, "docs")
	f1, r1, _ := c.smallFile(v, root, "one")
	f2, _, _ := c.smallFile(v, root, "two")

	c.ok("POST", "/drive/recently-accessed-items", J{"RecentlyAccessedItems": []J{
		{"VolumeID": v, "LinkID": f1, "AccessTime": 1000}, {"VolumeID": v, "LinkID": f2, "AccessTime": 2000},
		{"VolumeID": v, "LinkID": dir, "AccessTime": 1500},
		{"VolumeID": v, "LinkID": "missing", "AccessTime": 3000}, {"VolumeID": "other", "LinkID": f1, "AccessTime": 3000},
	}})
	if status, _ := c.call("POST", "/drive/recently-accessed-items", J{"RecentlyAccessedItems": []J{{"VolumeID": v}}}); status != 422 {
		t.Fatal("malformed recently accessed item accepted")
	}

	// Search key.
	if k := c.ok("GET", "/drive/search/initialize", nil); k["EncryptedSearchKey"] != nil || k["Version"] != nil {
		t.Fatalf("search key before init: %v", k)
	}
	key := base64.StdEncoding.EncodeToString(randBytes(80))
	extract := J{"ClientUID": "c1", "ExtractedData": []J{{"VolumeID": v, "LinkID": dir, "Extractor": J{"Name": "drive-node-metadata", "Version": "1.0.0"},
		"ExtractedSearchDataPayload": J{"ExtractedData": base64.StdEncoding.EncodeToString(randBytes(40)), "SearchBlobKeyForUser": key,
			"SearchBlobKeyForNodeKey": J{"SearchBlobKeyForV1NodeKey": "armored", "SearchBlobKeyForV2NodeKey": nil}}}}}
	if status, res := c.call("POST", "/drive/search/extracted-data", extract); status != 422 || code(res) != 2000 {
		t.Fatalf("extract before init: %d %v", status, res)
	}
	c.ok("POST", "/drive/search/initialize", J{"EncryptedSearchKey": key})
	if status, res := c.call("POST", "/drive/search/initialize", J{"EncryptedSearchKey": key}); status != 422 || code(res) != 2500 {
		t.Fatalf("second init: %d %v", status, res)
	}
	if k := c.ok("GET", "/drive/search/initialize", nil); k["EncryptedSearchKey"] != key || k["Version"].(float64) != 1 {
		t.Fatalf("search key: %v", k)
	}
	c.ok("POST", "/drive/search/initialize", J{"EncryptedSearchKey": key, "PreviousVersion": 1})
	if c.ok("GET", "/drive/search/initialize", nil)["Version"].(float64) != 2 {
		t.Fatal("search key version after replace")
	}

	// The queue lists recently accessed nodes, newest first, and reserves them.
	queueReq := J{"ClientUID": "c1", "ActiveSearch": true, "Limit": 2, "AvailableExtractors": []J{{"Name": "drive-node-metadata", "Version": "1.0.0", "Type": "metadata"}}}
	q := c.ok("POST", "/drive/search/extraction-queue", queueReq)
	items := q["Queue"].([]any)
	if len(items) != 2 || items[0].(J)["LinkID"] != f2 || items[1].(J)["LinkID"] != dir || q["UpToDate"].([]any)[0].(J)["UpToDate"] != false {
		t.Fatalf("queue: %v", q)
	}
	other := J{"ClientUID": "c2", "Limit": 10, "AvailableExtractors": queueReq["AvailableExtractors"]}
	if items := c.ok("POST", "/drive/search/extraction-queue", other)["Queue"].([]any); len(items) != 1 || items[0].(J)["LinkID"] != f1 {
		t.Fatalf("queue for a second client: %v", items)
	}

	// Submit: the folder works, a file without its revision fails on its own.
	two := extract["ExtractedData"].([]J)[0]
	noRev := J{"VolumeID": v, "LinkID": f1, "Extractor": two["Extractor"], "ExtractedSearchDataPayload": two["ExtractedSearchDataPayload"]}
	withRev := J{"VolumeID": v, "LinkID": f1, "RevisionID": r1, "Extractor": two["Extractor"], "ExtractedSearchDataPayload": two["ExtractedSearchDataPayload"]}
	res := c.ok("POST", "/drive/search/extracted-data", J{"ClientUID": "c1", "ExtractedData": []J{two, noRev}})
	rs := res["Responses"].([]any)
	if code(res) != 1001 || code(rs[0].(J)["Response"].(J)) != 1000 || code(rs[1].(J)["Response"].(J)) != 2000 {
		t.Fatalf("submit responses: %v", res)
	}
	c.ok("POST", "/drive/search/extracted-data", J{"ClientUID": "c1", "ExtractedData": []J{withRev}})
	short := J{"VolumeID": v, "LinkID": dir, "Extractor": two["Extractor"], "ExtractedSearchDataPayload": J{"ExtractedData": "AAAA",
		"SearchBlobKeyForUser": key, "SearchBlobKeyForNodeKey": J{"SearchBlobKeyForV2NodeKey": "AAAA"}}}
	if status, res := c.call("POST", "/drive/search/extracted-data", J{"ClientUID": "c1", "ExtractedData": []J{short}}); status != 422 || code(res) != 2023 {
		t.Fatalf("too short extract: %d %v", status, res)
	}
	if status, _ := c.call("POST", "/drive/search/extracted-data", J{"ClientUID": "", "ExtractedData": []J{two}}); status != 400 {
		t.Fatal("blank ClientUID accepted")
	}

	// f2 cannot be extracted; once reported it leaves the queue.
	c.ok("POST", "/drive/search/extraction-issues", J{"ExtractionIssues": []J{{"ClientUID": "c1", "VolumeID": v, "LinkID": f2,
		"RevisionID": c.links(v, f2)[0].(J)["File"].(J)["ActiveRevision"].(J)["RevisionID"], "Extractor": two["Extractor"], "Reason": "EXTRACTING"}}})
	if status, _ := c.call("POST", "/drive/search/extraction-issues", J{"ExtractionIssues": []J{{"ClientUID": "c1", "VolumeID": v, "LinkID": f2,
		"Extractor": two["Extractor"], "Reason": "BAD"}}}); status != 400 {
		t.Fatal("unknown issue reason accepted")
	}
	q = c.ok("POST", "/drive/search/extraction-queue", queueReq)
	if len(q["Queue"].([]any)) != 0 || q["UpToDate"].([]any)[0].(J)["UpToDate"] != true {
		t.Fatalf("queue after submit: %v", q)
	}
	// A newer extractor makes everything due again.
	newer := J{"ClientUID": "c1", "Limit": 10, "AvailableExtractors": []J{{"Name": "drive-node-metadata", "Version": "1.1.0"}}}
	if n := len(c.ok("POST", "/drive/search/extraction-queue", newer)["Queue"].([]any)); n != 3 {
		t.Fatalf("queue for a newer extractor: %d items", n)
	}

	// Listing pages through the recently accessed nodes with signed anchors.
	list := c.ok("GET", "/drive/search/extracted-data?Context=RecentlyAccessed&Extractor[]=drive-node-metadata", nil)
	data := list["ExtractedData"].([]any)
	if len(data) != 2 || data[0].(J)["LinkID"] != dir || data[1].(J)["LinkID"] != f1 || list["ExtractsFullyUpToDate"] != false || list["Anchor"] == nil {
		t.Fatalf("extracted data: %v", list)
	}
	p := data[0].(J)["ExtractedSearchDataPayload"].(J)
	if p["SearchBlobKeyForUser"] != key || p["SearchBlobKeyForNodeKey"].(J)["SearchBlobKeyForV1NodeKey"] != "armored" || data[0].(J)["LastAccessedAt"].(float64) != 1500 {
		t.Fatalf("extract item: %v", data[0])
	}
	next := c.ok("GET", "/drive/search/extracted-data?Anchor="+list["Anchor"].(string), nil)
	if len(next["ExtractedData"].([]any)) != 0 || next["ExtractsFullyUpToDate"] != true || next["Anchor"] != list["Anchor"] {
		t.Fatalf("page after the last: %v", next)
	}
	if status, res := c.call("GET", "/drive/search/extracted-data?Anchor=forged", nil); status != 422 || code(res) != 2001 {
		t.Fatalf("forged anchor: %d %v", status, res)
	}
	if status, _ := c.call("GET", "/drive/search/extracted-data?Context=MyFiles", nil); status != 422 {
		t.Fatal("unsupported context accepted")
	}

	// Renaming a node makes its extract stale.
	c.ok("PUT", vp+"/links/"+dir+"/rename", J{"Name": "enc:docs2", "Hash": "hash:docs2", "OriginalHash": "hash:docs"})
	q = c.ok("POST", "/drive/search/extraction-queue", queueReq)
	if items := q["Queue"].([]any); len(items) != 1 || items[0].(J)["LinkID"] != dir {
		t.Fatalf("queue after rename: %v", q)
	}
}
