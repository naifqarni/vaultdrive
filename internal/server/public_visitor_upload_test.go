package server_test

import (
	"encoding/base64"
	"net/http"
	"testing"
)

// TestPublicLinkVisitorWrites is the contract test of the routes a visitor
// of an editable public link uses to add to the shared folder: drafts,
// block uploads, commits, small uploads, new revisions, documents, renames,
// name checks, thumbnails and deleting an unfinished upload. They are the
// signed-in routes' handlers behind a public-link session (public.go), so
// this checks the session reaches each one and that a read-only link
// reaches none.
func TestPublicLinkVisitorWrites(t *testing.T) {
	alice, v, root := setup(t)
	shared := alice.folder(v, root, "public")
	shareID := alice.newShare(v, shared)

	const password = "abcdefghijkl"
	sp := "/drive/shares/" + shareID + "/urls"
	create := sdkLinkSave(t, password, 2, 6, nil) // read and write
	create["CreatorEmail"] = "alice@example.test"
	token := alice.ok("POST", sp, create)["ShareURL"].(J)["Token"].(string)

	anon := &client{t: t, base: alice.base}
	if status, res := publicLogin(anon, token, password); status != 200 {
		t.Fatalf("public auth: %d %v", status, res)
	}
	up := "/drive/unauth/v2/volumes/" + v

	// Name check before an upload.
	if av := anon.ok("POST", up+"/links/"+shared+"/checkAvailableHashes", J{"Hashes": []string{"hash:visitor"}})["AvailableHashes"].([]any); len(av) != 1 {
		t.Fatalf("checkAvailableHashes: %v", av)
	}

	// A block upload: draft, verification code, blocks, commit.
	body := draftFileBody(shared, "visitor", randBytes(96), "visitor-1")
	body["SignatureAddress"] = ""
	file := anon.ok("POST", up+"/files", body)["File"].(J)
	linkID, revID := file["ID"].(string), file["RevisionID"].(string)
	ver := anon.ok("GET", up+"/links/"+linkID+"/revisions/"+revID+"/verification", nil)
	verCode, err := base64.StdEncoding.DecodeString(ver["VerificationCode"].(string))
	if err != nil || len(verCode) != 32 {
		t.Fatalf("verification code: %v %v", ver, err)
	}
	block := randBytes(4000)
	ul := anon.ok("POST", "/drive/unauth/blocks", J{"AddressID": "", "VolumeID": v, "LinkID": linkID, "RevisionID": revID,
		"BlockList": []J{{"Index": 1, "EncSignature": "sig", "Verifier": J{"Token": xor32(verCode, block)}}}, "ThumbnailList": []J{}})
	item := ul["UploadLinks"].([]any)[0].(J)
	if status, b := anon.storage("POST", item["BareURL"].(string), item["Token"].(string), block); status != http.StatusOK {
		t.Fatalf("visitor block upload: %d %s", status, b)
	}
	anon.ok("PUT", up+"/files/"+linkID+"/revisions/"+revID,
		J{"ManifestSignature": "manifest", "SignatureAddress": "", "XAttr": "xattr", "ChecksumVerified": true})

	// The owner sees the visitor's file.
	if active := alice.links(v, linkID)[0].(J)["File"].(J)["ActiveRevision"].(J)["RevisionID"]; active != revID {
		t.Fatalf("the owner does not see the visitor's upload: active revision %v, want %s", active, revID)
	}

	// Rename.
	anon.ok("PUT", up+"/links/"+linkID+"/rename", J{"Name": "enc:renamed", "Hash": "hash:renamed", "OriginalHash": "hash:visitor", "NameSignatureEmail": ""})

	// A new revision, then dropping it.
	rev2 := anon.ok("POST", up+"/files/"+linkID+"/revisions", J{"CurrentRevisionID": revID, "ClientUID": "visitor-1"})["Revision"].(J)["ID"].(string)
	anon.ok("DELETE", up+"/files/"+linkID+"/revisions/"+rev2, nil)

	// Small uploads: a new file, then a revision of it.
	ckp := randBytes(64)
	small := randBytes(1500)
	meta := J{"ParentLinkID": shared, "Name": "enc:small", "NameHash": "hash:small", "NodePassphrase": "p", "NodePassphraseSignature": "s",
		"SignatureEmail": "", "NodeKey": "k", "MIMEType": "image/png", "ContentKeyPacket": base64.StdEncoding.EncodeToString(ckp),
		"ContentKeyPacketSignature": "cks", "ManifestSignature": "m", "ContentBlockEncSignature": "es",
		"ContentBlockVerificationToken": xor32(ckp[32:], small), "XAttr": "x", "ChecksumVerified": true}
	status, res := anon.small(up+"/files/small", meta, map[string][]byte{"ContentBlock": small, "ThumbnailBlockType_1": randBytes(300)})
	if status != 200 {
		t.Fatalf("visitor small upload: %d %v", status, res)
	}
	smallID, smallRev := res["LinkID"].(string), res["RevisionID"].(string)
	ids := thumbnailIDs(anon.ok("POST", up+"/links", J{"LinkIDs": []string{smallID}})["Links"].([]any)[0].(J))
	if len(ids) != 1 {
		t.Fatalf("no thumbnail ID on the visitor's file")
	}
	small2 := randBytes(1700)
	status, res = anon.small(up+"/files/"+smallID+"/revisions/small", J{"CurrentRevisionID": smallRev, "SignatureEmail": "",
		"ManifestSignature": "m", "ContentBlockEncSignature": "es", "ContentBlockVerificationToken": xor32(ckp[32:], small2),
		"XAttr": "x", "ChecksumVerified": true}, map[string][]byte{"ContentBlock": small2})
	if status != 200 {
		t.Fatalf("visitor small revision: %d %v", status, res)
	}

	// Thumbnails, by revision and by thumbnail ID.
	th := anon.ok("POST", "/drive/unauth/volumes/"+v+"/revisions/thumbnails", J{"RevisionIDs": []string{smallRev}, "Type": 1})
	if got, _ := th["Thumbnails"].([]any); len(got) != 1 {
		t.Fatalf("revision thumbnails: %v", th)
	}
	if got := anon.ok("POST", "/drive/unauth/volumes/"+v+"/thumbnails", J{"ThumbnailIDs": ids})["Thumbnails"].([]any); len(got) != 1 {
		t.Fatalf("thumbnails: %v", got)
	}

	// A document.
	anon.ok("POST", up+"/documents", J{"ParentLinkID": shared, "Name": "enc:doc", "Hash": "hash:doc",
		"NodeKey": "k", "NodePassphrase": "p", "NodePassphraseSignature": "s", "SignatureAddress": "",
		"ContentKeyPacket": base64.StdEncoding.EncodeToString(randBytes(64)), "ContentKeyPacketSignature": "cks",
		"ManifestSignature": "m", "DocumentType": 1})

	// An upload the visitor gives up on.
	body = draftFileBody(shared, "abandoned", randBytes(96), "visitor-2")
	body["SignatureAddress"] = ""
	draft := anon.ok("POST", up+"/files", body)["File"].(J)["ID"].(string)
	anon.ok("POST", up+"/delete_multiple", J{"LinkIDs": []string{draft}})
	// A finished file cannot be deleted that way.
	if r := anon.ok("POST", up+"/delete_multiple", J{"LinkIDs": []string{linkID}}); failedResponses(r) != 1 {
		t.Fatalf("delete_multiple removed a finished file: %v", r)
	}

	// A read-only link reaches none of the write routes.
	alice.ok("PUT", sp+"/"+alice.ok("GET", sp, nil)["ShareURLs"].([]any)[0].(J)["ShareURLID"].(string), J{"Permissions": 4})
	body = draftFileBody(shared, "denied", randBytes(96), "visitor-3")
	body["SignatureAddress"] = ""
	if status, res := anon.call("POST", up+"/files", body); status == 200 {
		t.Fatalf("a read-only link let the visitor upload: %v", res)
	}
	if status, res := anon.call("PUT", up+"/links/"+linkID+"/rename", J{"Name": "enc:x", "Hash": "hash:x"}); status == 200 {
		t.Fatalf("a read-only link let the visitor rename: %v", res)
	}
}

// thumbnailIDs collects the thumbnail IDs of a link's active revision.
func thumbnailIDs(link J) []string {
	var out []string
	file, _ := link["File"].(J)
	rev, _ := file["ActiveRevision"].(J)
	list, _ := rev["Thumbnails"].([]any)
	for _, t := range list {
		if id, ok := t.(J)["ThumbnailID"].(string); ok {
			out = append(out, id)
		}
	}
	return out
}

// failedResponses counts the entries of a batch answer that did not succeed.
func failedResponses(res J) int {
	n := 0
	list, _ := res["Responses"].([]any)
	for _, r := range list {
		if c, _ := r.(J)["Response"].(J)["Code"].(float64); c != 1000 {
			n++
		}
	}
	return n
}
