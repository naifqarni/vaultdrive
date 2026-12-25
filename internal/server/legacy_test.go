package server_test

import (
	"bytes"
	"encoding/base64"
	"testing"
)

// TestLegacyShareRoutes drives the share-scoped routes the web app still
// uses for listing, metadata, moves, revisions and thumbnails.
func TestLegacyShareRoutes(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v
	shareID := c.ok("GET", "/drive/v2/shares/my-files", nil)["Share"].(J)["ShareID"].(string)
	sp := "/drive/shares/" + shareID
	a := c.folder(v, root, "a")
	b := c.folder(v, root, "b")
	c.folder(v, root, "c")

	// A small file with a thumbnail, so that file properties are filled.
	ckp := randBytes(64)
	block := randBytes(500)
	thumb := randBytes(200)
	meta := J{"ParentLinkID": root, "Name": "enc:f", "NameHash": "hash:f", "NodePassphrase": "p", "NodePassphraseSignature": "s",
		"SignatureEmail": "alice@example.test", "NodeKey": "k", "MIMEType": "image/png", "ContentKeyPacket": base64.StdEncoding.EncodeToString(ckp),
		"ContentKeyPacketSignature": "cks", "ManifestSignature": "m", "ContentBlockEncSignature": "es",
		"ContentBlockVerificationToken": xor32(ckp[32:], block), "XAttr": "x", "ChecksumVerified": true}
	status, res := c.small(vp+"/files/small", meta, map[string][]byte{"ContentBlock": block, "ThumbnailBlockType_1": thumb})
	if status != 200 {
		t.Fatalf("small upload: %d %v", status, res)
	}
	file, rev := res["LinkID"].(string), res["RevisionID"].(string)

	// One link, in the flat layout.
	l := c.ok("GET", sp+"/links/"+a, nil)["Link"].(J)
	if l["LinkID"] != a || l["MIMEType"] != "Folder" || l["FolderProperties"].(J)["NodeHashKey"] != "hk" || l["Hash"] != "hash:a" {
		t.Fatalf("legacy folder link: %v", l)
	}
	f := c.ok("GET", sp+"/links/"+file, nil)["Link"].(J)
	ar := f["FileProperties"].(J)["ActiveRevision"].(J)
	if ar["ID"] != rev || len(ar["Thumbnails"].([]any)) != 1 || f["Size"].(float64) != float64(len(block)+len(thumb)) || f["XAttr"] != "x" {
		t.Fatalf("legacy file link: %v", f)
	}

	// The iOS app decodes the root folder (fetched by ID while it boots) into
	// PDClient's Link, where Hash, SignatureEmail and the URL counts are
	// required: a null Hash on the root made it sign out.
	rl := c.ok("POST", sp+"/links/fetch_metadata", J{"LinkIDs": []string{root}})["Links"].([]any)[0].(J)
	for _, k := range []string{"LinkID", "Type", "Name", "Hash", "State", "Size", "MIMEType", "Attributes", "Permissions", "NodeKey",
		"NodePassphrase", "NodePassphraseSignature", "SignatureEmail", "CreateTime", "ModifyTime", "NbUrls", "ActiveUrls", "UrlsExpired"} {
		if rl[k] == nil {
			t.Errorf("root link %s is missing or null", k)
		}
	}
	if rl["Hash"] != "" || rl["ParentLinkID"] != nil {
		t.Errorf("root link Hash %v, ParentLinkID %v", rl["Hash"], rl["ParentLinkID"])
	}

	// Metadata by ID leaves unknown links out.
	for _, path := range []string{sp + "/links/fetch_metadata", "/drive/volumes/" + v + "/links/fetch_metadata"} {
		got := c.ok("POST", path, J{"LinkIDs": []string{a, "nope", file}, "Thumbnails": 0})
		if len(got["Links"].([]any)) != 2 || got["Parents"] == nil {
			t.Fatalf("%s: %v", path, got)
		}
	}

	// Page-numbered children: full pages, then a short one, then an empty one.
	for page, want := range []int{2, 2, 0} {
		got := c.ok("GET", sp+"/folders/"+root+"/children?Page="+string(rune('0'+page))+"&PageSize=2", nil)["Links"].([]any)
		if len(got) != want {
			t.Fatalf("children page %d: %d links", page, len(got))
		}
	}
	if got := c.ok("GET", sp+"/folders/"+root+"/children?FoldersOnly=1&Sort=CreateTime&Desc=1", nil)["Links"].([]any); len(got) != 3 || got[0].(J)["Hash"] != "hash:c" {
		t.Fatalf("folders only, newest first: %v", got)
	}

	if got := c.ok("POST", sp+"/links/"+root+"/checkAvailableHashes", J{"Hashes": []string{"hash:a", "hash:z"}})["AvailableHashes"].([]any); len(got) != 1 || got[0] != "hash:z" {
		t.Fatalf("available hashes: %v", got)
	}

	// The web app moves without OriginalHash.
	c.ok("PUT", sp+"/links/"+b+"/move", J{"ParentLinkID": a, "Name": "enc:b", "Hash": "hash:b2", "NodePassphrase": "p2", "NameSignatureEmail": "alice@example.test"})
	if got := c.children(v, a); len(got) != 1 || got[0] != b {
		t.Fatalf("children after move: %v", got)
	}
	if ctx := c.ok("GET", "/drive/volumes/"+v+"/links/"+b+"/context", nil); ctx["ContextShareID"] != shareID {
		t.Fatalf("context share: %v", ctx)
	}

	// Revision and thumbnail through the share.
	blocks := c.ok("GET", sp+"/files/"+file+"/revisions/"+rev, nil)["Revision"].(J)["Blocks"].([]any)
	if len(blocks) != 1 {
		t.Fatalf("revision blocks: %v", blocks)
	}
	th := c.ok("GET", sp+"/files/"+file+"/revisions/"+rev+"/thumbnail?Type=1", nil)
	if _, data := c.storage("GET", th["ThumbnailBareURL"].(string), th["ThumbnailToken"].(string), nil); !bytes.Equal(data, thumb) {
		t.Fatal("thumbnail differs")
	}

	// Legacy delete_multiple removes only items that are not active.
	del := c.ok("POST", sp+"/folders/"+a+"/delete_multiple", J{"LinkIDs": []string{b}})["Responses"].([]any)
	if del[0].(J)["Response"].(J)["Code"].(float64) == 1000 {
		t.Fatal("an active folder was deleted permanently")
	}
	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{b}})
	del = c.ok("POST", sp+"/folders/"+a+"/delete_multiple", J{"LinkIDs": []string{b}})["Responses"].([]any)
	if r := del[0].(J)["Response"].(J); r["Code"].(float64) != 1000 || r["Error"] != nil {
		t.Fatalf("delete of a trashed folder: %v", r)
	}
	if status, _ := c.call("GET", sp+"/links/"+b, nil); status != 422 {
		t.Fatal("deleted folder still readable")
	}
}

// TestDocumentsAndMaintenance covers document creation and the migration
// and volume recovery routes that have nothing to do on this server.
func TestDocumentsAndMaintenance(t *testing.T) {
	c, v, root := setup(t)
	shareID := c.ok("GET", "/drive/v2/shares/my-files", nil)["Share"].(J)["ShareID"].(string)
	doc := c.ok("POST", "/drive/shares/"+shareID+"/documents", J{"ParentLinkID": root, "Name": "enc:doc", "Hash": "hash:doc",
		"NodeKey": "k", "NodePassphrase": "p", "NodePassphraseSignature": "s", "SignatureAddress": "alice@example.test",
		"ContentKeyPacket": base64.StdEncoding.EncodeToString(randBytes(64)), "ContentKeyPacketSignature": "cks",
		"ManifestSignature": "m", "DocumentType": 1})["Document"].(J)
	l := c.links(v, doc["LinkID"].(string))[0].(J)
	if l["Link"].(J)["State"].(float64) != 1 || l["File"].(J)["MediaType"] != "application/vnd.proton.doc" ||
		l["File"].(J)["ActiveRevision"].(J)["RevisionID"] != doc["RevisionID"] {
		t.Fatalf("document link: %v", l)
	}
	if got := c.ok("GET", "/drive/migrations/shareaccesswithnode/unmigrated", nil)["ShareIDs"].([]any); len(got) != 0 {
		t.Fatalf("unmigrated shares: %v", got)
	}
	c.ok("POST", "/drive/migrations/shareaccesswithnode", J{"PassphraseNodeKeyPackets": []J{}, "UnreadableShareIDs": []string{}})
	// Deleting or restoring old files asks for the password again.
	c.ok("PUT", "/core/v4/users/unlock", c.proof("correct horse"))
	if status, _ := c.call("PUT", "/drive/volumes/"+v+"/delete_locked", nil); status != 422 {
		t.Fatal("deleting a volume that is not locked succeeded")
	}
	if status, _ := c.call("PUT", "/drive/volumes/"+v+"/restore", J{"SignatureAddress": "alice@example.test", "MainShares": []J{}}); status != 422 {
		t.Fatal("restoring a volume that is not locked succeeded")
	}
}
