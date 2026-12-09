package server_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"sync"
	"testing"
)

func sha256Base64(b []byte) string {
	sum := sha256.Sum256(b)
	return base64.StdEncoding.EncodeToString(sum[:])
}

func draftFileBody(parent, name string, ckp []byte, clientUID string) J {
	req := J{"ParentLinkID": parent, "Name": "enc:" + name, "Hash": "hash:" + name, "MIMEType": "application/octet-stream",
		"NodeKey": "k", "NodePassphrase": "p", "NodePassphraseSignature": "s",
		"ContentKeyPacket": base64.StdEncoding.EncodeToString(ckp), "ContentKeyPacketSignature": "cks",
		"SignatureAddress": "alice@example.test"}
	if clientUID != "" {
		req["ClientUID"] = clientUID
	}
	return req
}

func (c *client) createDraftFile(v, parent, name, clientUID string) (string, string, []byte) {
	c.t.Helper()
	ckp := randBytes(96)
	file := c.ok("POST", "/drive/v2/volumes/"+v+"/files", draftFileBody(parent, name, ckp, clientUID))["File"].(J)
	return file["ID"].(string), file["RevisionID"].(string), ckp[len(ckp)-32:]
}

func (c *client) primaryAddressID() string {
	c.t.Helper()
	return c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"].(string)
}

func (c *client) uploadRevisionBlocks(v, linkID, revID string, verCode []byte, blocks [][]byte) {
	c.t.Helper()
	list := make([]J, 0, len(blocks))
	for i, b := range blocks {
		list = append(list, J{"Index": i + 1, "EncSignature": "sig", "Verifier": J{"Token": xor32(verCode, b)}})
	}
	up := c.ok("POST", "/drive/blocks", J{"AddressID": c.primaryAddressID(), "VolumeID": v, "LinkID": linkID, "RevisionID": revID,
		"BlockList": list, "ThumbnailList": []J{}})
	links := up["UploadLinks"].([]any)
	for i, l := range links {
		item := l.(J)
		if status, body := c.storage("POST", item["BareURL"].(string), item["Token"].(string), blocks[i]); status != http.StatusOK {
			c.t.Fatalf("upload block %d: %d %s", i+1, status, body)
		}
	}
}

func (c *client) commitRevision(v, linkID, revID string) {
	c.t.Helper()
	c.ok("PUT", "/drive/v2/volumes/"+v+"/files/"+linkID+"/revisions/"+revID,
		J{"ManifestSignature": "manifest", "SignatureAddress": "alice@example.test", "XAttr": "xattr", "ChecksumVerified": true})
}

func expectAPIError(t *testing.T, label string, status int, res J, wantStatus int, wantCode float64) {
	t.Helper()
	errMsg, _ := res["Error"].(string)
	if status != wantStatus || code(res) != wantCode || errMsg == "" {
		t.Fatalf("%s: want status %d code %v with non-empty Error, got %d %v", label, wantStatus, wantCode, status, res)
	}
}

func storageUploadRaw(t *testing.T, url, token, fieldName, fileName string, data []byte) (int, http.Header, []byte) {
	t.Helper()
	buf := &bytes.Buffer{}
	mw := multipart.NewWriter(buf)
	fw, err := mw.CreateFormFile(fieldName, fileName)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest("POST", url, buf)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if token != "" {
		req.Header.Set("pm-storage-token", token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, resp.Header, out
}

func storageDownloadRaw(t *testing.T, url, token string) (int, http.Header, []byte) {
	t.Helper()
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("pm-storage-token", token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, resp.Header, out
}

func uploadBlockConcurrent(url, token string, data []byte) error {
	buf := &bytes.Buffer{}
	mw := multipart.NewWriter(buf)
	fw, err := mw.CreateFormFile("Block", "blob")
	if err != nil {
		return err
	}
	if _, err := fw.Write(data); err != nil {
		return err
	}
	if err := mw.Close(); err != nil {
		return err
	}
	req, err := http.NewRequest("POST", url, buf)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("pm-storage-token", token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	out := J{}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return fmt.Errorf("status %d decode error: %w", resp.StatusCode, err)
	}
	if resp.StatusCode != http.StatusOK || code(out) != 1000 {
		return fmt.Errorf("status %d body %v", resp.StatusCode, out)
	}
	return nil
}

func uploadSmallFileConcurrent(base, uid, tok, v, parent, name string) (string, error) {
	ckp := randBytes(64)
	block := randBytes(2048)
	meta := J{"ParentLinkID": parent, "Name": "enc:" + name, "NameHash": "hash:" + name, "NodePassphrase": "p",
		"NodePassphraseSignature": "s", "SignatureEmail": "alice@example.test", "NodeKey": "k",
		"MIMEType": "application/octet-stream", "ContentKeyPacket": base64.StdEncoding.EncodeToString(ckp),
		"ContentKeyPacketSignature": "cks", "ManifestSignature": "manifest", "ContentBlockEncSignature": "es",
		"ContentBlockVerificationToken": xor32(ckp[32:], block), "XAttr": "xattr", "ChecksumVerified": true}
	buf := &bytes.Buffer{}
	mw := multipart.NewWriter(buf)
	fw, err := mw.CreateFormFile("Metadata", "Metadata")
	if err != nil {
		return "", err
	}
	if err := json.NewEncoder(fw).Encode(meta); err != nil {
		return "", err
	}
	bfw, err := mw.CreateFormFile("ContentBlock", "ContentBlock")
	if err != nil {
		return "", err
	}
	if _, err := bfw.Write(block); err != nil {
		return "", err
	}
	if err := mw.Close(); err != nil {
		return "", err
	}
	req, err := http.NewRequest("POST", base+"/drive/v2/volumes/"+v+"/files/small", buf)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("x-pm-uid", uid)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	out := J{}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", fmt.Errorf("small upload %s status %d: %w", name, resp.StatusCode, err)
	}
	if resp.StatusCode != http.StatusOK || code(out) != 1000 {
		return "", fmt.Errorf("small upload %s: status %d body %v", name, resp.StatusCode, out)
	}
	id, _ := out["LinkID"].(string)
	if id == "" {
		return "", fmt.Errorf("small upload %s: missing LinkID in %v", name, out)
	}
	return id, nil
}

// Rule 7.2: Revision states are 0 draft, 1 active, 2 obsolete; the revision list shown to users contains only states 1 and 2.
func TestRevisionStatesAndListing(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v

	linkID, rev1, verCode := c.createDraftFile(v, root, "states.txt", "client-1")
	if st := c.ok("GET", vp+"/files/"+linkID+"/revisions/"+rev1, nil)["Revision"].(J)["State"].(float64); st != 0 {
		t.Fatalf("draft revision state: got %v, want 0", st)
	}

	c.uploadRevisionBlocks(v, linkID, rev1, verCode, [][]byte{randBytes(512)})
	c.commitRevision(v, linkID, rev1)

	rev2 := c.ok("POST", vp+"/files/"+linkID+"/revisions", J{"CurrentRevisionID": rev1, "ClientUID": "client-1"})["Revision"].(J)["ID"].(string)
	c.uploadRevisionBlocks(v, linkID, rev2, verCode, [][]byte{randBytes(256)})
	c.commitRevision(v, linkID, rev2)

	// Open a third revision in draft state without committing it.
	rev3 := c.ok("POST", vp+"/files/"+linkID+"/revisions", J{"CurrentRevisionID": rev2, "ClientUID": "client-1"})["Revision"].(J)["ID"].(string)
	if st := c.ok("GET", vp+"/files/"+linkID+"/revisions/"+rev3, nil)["Revision"].(J)["State"].(float64); st != 0 {
		t.Fatalf("open draft revision state: got %v, want 0", st)
	}

	revs := c.ok("GET", vp+"/files/"+linkID+"/revisions", nil)["Revisions"].([]any)
	states := map[string]float64{}
	for _, r := range revs {
		rm := r.(J)
		st := rm["State"].(float64)
		if st != 1 && st != 2 {
			t.Fatalf("revision list included non-committed revision %v (state %v): %v", rm["ID"], st, revs)
		}
		states[rm["ID"].(string)] = st
	}
	if len(revs) != 2 || states[rev2] != 1 || states[rev1] != 2 {
		t.Fatalf("revision list: want only rev2(1) and rev1(2), got %v", revs)
	}
}

// Rule 7.3: Exactly one active revision per file, switched atomically on commit.
func TestSingleActiveRevisionOnCommit(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v

	linkID, rev1, verCode := c.createDraftFile(v, root, "atomic.bin", "client-1")
	c.uploadRevisionBlocks(v, linkID, rev1, verCode, [][]byte{randBytes(500)})
	c.commitRevision(v, linkID, rev1)

	if active := c.links(v, linkID)[0].(J)["File"].(J)["ActiveRevision"].(J)["RevisionID"]; active != rev1 {
		t.Fatalf("active revision after rev1 commit: got %v, want %s", active, rev1)
	}

	rev2 := c.ok("POST", vp+"/files/"+linkID+"/revisions", J{"CurrentRevisionID": rev1, "ClientUID": "client-1"})["Revision"].(J)["ID"].(string)
	c.uploadRevisionBlocks(v, linkID, rev2, verCode, [][]byte{randBytes(700)})
	c.commitRevision(v, linkID, rev2)

	if active := c.links(v, linkID)[0].(J)["File"].(J)["ActiveRevision"].(J)["RevisionID"]; active != rev2 {
		t.Fatalf("active revision after rev2 commit: got %v, want %s", active, rev2)
	}
	// Stale CurrentRevisionID must be rejected.
	status, res := c.call("POST", vp+"/files/"+linkID+"/revisions", J{"CurrentRevisionID": rev1, "ClientUID": "client-1"})
	expectAPIError(t, "stale CurrentRevisionID", status, res, 422, 2000)

	rev3 := c.ok("POST", vp+"/files/"+linkID+"/revisions", J{"CurrentRevisionID": rev2, "ClientUID": "client-1"})["Revision"].(J)["ID"].(string)
	c.uploadRevisionBlocks(v, linkID, rev3, verCode, [][]byte{randBytes(300)})
	c.commitRevision(v, linkID, rev3)

	revs := c.ok("GET", vp+"/files/"+linkID+"/revisions", nil)["Revisions"].([]any)
	activeCount := 0
	states := map[string]float64{}
	for _, r := range revs {
		rm := r.(J)
		st := rm["State"].(float64)
		states[rm["ID"].(string)] = st
		if st == 1 {
			activeCount++
		}
	}
	if activeCount != 1 || states[rev3] != 1 || states[rev2] != 2 || states[rev1] != 2 {
		t.Fatalf("expected exactly one active revision (rev3) and obsolete rev1/rev2, got %v", revs)
	}
	if active := c.links(v, linkID)[0].(J)["File"].(J)["ActiveRevision"].(J)["RevisionID"]; active != rev3 {
		t.Fatalf("active revision after rev3 commit: got %v, want %s", active, rev3)
	}
}

// Rule 7.5: Draft links (state 0) stay out of v2 metadata and listings.
func TestDraftLinksHiddenFromV2MetadataAndListings(t *testing.T) {
	c, v, root := setup(t)

	subID := c.folder(v, root, "sub")
	activeID, _, _ := c.smallFile(v, root, "active.txt")
	draftID, _, _ := c.createDraftFile(v, root, "unfinished.txt", "client-1")

	kids := c.children(v, root)
	if len(kids) != 2 {
		t.Fatalf("children should exclude draft link, got %v", kids)
	}
	for _, id := range kids {
		if id == draftID {
			t.Fatalf("draft link %s leaked into v2 children listing: %v", draftID, kids)
		}
	}

	got := c.links(v, activeID, draftID, subID)
	for _, item := range got {
		l := item.(J)["Link"].(J)
		if l["LinkID"] == draftID || l["State"].(float64) == 0 {
			t.Fatalf("v2 links metadata returned draft link: %v", l)
		}
	}
	if len(got) != 2 {
		t.Fatalf("v2 links metadata for active+draft+folder: got %d links, want 2", len(got))
	}
	if onlyDraft := c.links(v, draftID); len(onlyDraft) != 0 {
		t.Fatalf("v2 links metadata for draft ID alone: got %v, want empty", onlyDraft)
	}
}

// Rule 7.6: Name collision on file create returns 2500 with ConflictLinkID, ConflictRevisionID (committed), or ConflictDraftRevisionID and ConflictDraftClientUID (draft).
func TestFileCreateNameCollisionDetails(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v

	// Collision with a committed file sets ConflictLinkID and ConflictRevisionID only.
	fileID, revID, _ := c.smallFile(v, root, "committed.txt")
	status, res := c.call("POST", vp+"/files", draftFileBody(root, "committed.txt", randBytes(96), "client-b"))
	expectAPIError(t, "collision with committed file", status, res, 422, 2500)
	det, ok := res["Details"].(J)
	if !ok {
		t.Fatalf("missing Details on committed collision: %v", res)
	}
	if det["ConflictLinkID"] != fileID || det["ConflictRevisionID"] != revID ||
		det["ConflictDraftRevisionID"] != nil || det["ConflictDraftClientUID"] != nil {
		t.Fatalf("committed collision Details: got %v, want ConflictLinkID=%s ConflictRevisionID=%s and nil draft fields", det, fileID, revID)
	}

	// Collision with an unfinished draft sets ConflictLinkID, ConflictDraftRevisionID and ConflictDraftClientUID, with ConflictRevisionID nil.
	draftID, draftRevID, _ := c.createDraftFile(v, root, "uploading.txt", "client-a")
	status, res = c.call("POST", vp+"/files", draftFileBody(root, "uploading.txt", randBytes(96), "client-b"))
	expectAPIError(t, "collision with draft file", status, res, 422, 2500)
	det, ok = res["Details"].(J)
	if !ok {
		t.Fatalf("missing Details on draft collision: %v", res)
	}
	if det["ConflictLinkID"] != draftID || det["ConflictRevisionID"] != nil ||
		det["ConflictDraftRevisionID"] != draftRevID || det["ConflictDraftClientUID"] != "client-a" {
		t.Fatalf("draft collision Details: got %v, want ConflictLinkID=%s ConflictRevisionID=nil ConflictDraftRevisionID=%s ConflictDraftClientUID=client-a", det, draftID, draftRevID)
	}

	// Collision with a folder sets ConflictLinkID and leaves revision fields nil.
	dirID := c.folder(v, root, "folder")
	status, res = c.call("POST", vp+"/files", draftFileBody(root, "folder", randBytes(96), "client-b"))
	expectAPIError(t, "collision with folder", status, res, 422, 2500)
	det, ok = res["Details"].(J)
	if !ok {
		t.Fatalf("missing Details on folder collision: %v", res)
	}
	if det["ConflictLinkID"] != dirID || det["ConflictRevisionID"] != nil ||
		det["ConflictDraftRevisionID"] != nil || det["ConflictDraftClientUID"] != nil {
		t.Fatalf("folder collision Details: got %v, want ConflictLinkID=%s and nil revision fields", det, dirID)
	}

	// Trashing the committed file frees the name hash for a new file.
	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{fileID}})
	c.ok("POST", vp+"/files", draftFileBody(root, "committed.txt", randBytes(96), "client-b"))
}

// Rule 7.7: ClientUID is stored on file and revision drafts (may be null) and echoed back on conflicts.
func TestDraftClientUIDStoredAndEchoed(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v

	// Non-null ClientUID on file draft: echoed on create, revision details and 2500 conflict.
	req := draftFileBody(root, "with-uid.bin", randBytes(96), "client-alpha")
	created := c.ok("POST", vp+"/files", req)["File"].(J)
	draftID, draftRev := created["ID"].(string), created["RevisionID"].(string)
	if created["ClientUID"] != "client-alpha" {
		t.Fatalf("create draft ClientUID: got %v, want client-alpha", created["ClientUID"])
	}
	if got := c.ok("GET", vp+"/files/"+draftID+"/revisions/"+draftRev, nil)["Revision"].(J)["ClientUID"]; got != "client-alpha" {
		t.Fatalf("draft revision ClientUID: got %v, want client-alpha", got)
	}
	status, res := c.call("POST", vp+"/files", req)
	expectAPIError(t, "same-client file draft conflict", status, res, 422, 2500)
	if det := res["Details"].(J); det["ConflictDraftClientUID"] != "client-alpha" {
		t.Fatalf("conflict ClientUID: got %v, want client-alpha", det)
	}
	// Same client deletes its stale draft and retries.
	c.ok("POST", vp+"/delete_multiple", J{"LinkIDs": []string{draftID}})
	c.ok("POST", vp+"/files", req)

	// Null ClientUID on file draft is accepted and echoed as nil.
	nullReq := draftFileBody(root, "null-uid.bin", randBytes(96), "")
	nullReq["ClientUID"] = nil
	createdNull := c.ok("POST", vp+"/files", nullReq)["File"].(J)
	nullID, nullRev := createdNull["ID"].(string), createdNull["RevisionID"].(string)
	if createdNull["ClientUID"] != nil {
		t.Fatalf("null ClientUID create: got %v, want nil", createdNull["ClientUID"])
	}
	if got := c.ok("GET", vp+"/files/"+nullID+"/revisions/"+nullRev, nil)["Revision"].(J)["ClientUID"]; got != nil {
		t.Fatalf("null ClientUID revision: got %v, want nil", got)
	}
	status, res = c.call("POST", vp+"/files", nullReq)
	expectAPIError(t, "null-ClientUID draft conflict", status, res, 422, 2500)
	if det := res["Details"].(J); det["ConflictLinkID"] != nullID || det["ConflictDraftRevisionID"] != nullRev || det["ConflictDraftClientUID"] != nil {
		t.Fatalf("null-ClientUID conflict Details: %v", det)
	}

	// ClientUID (non-null and omitted) on new revision drafts.
	fileID, activeRev, _ := c.smallFile(v, root, "rev-uid.bin")
	r1 := c.ok("POST", vp+"/files/"+fileID+"/revisions", J{"CurrentRevisionID": activeRev, "ClientUID": "client-beta"})["Revision"].(J)["ID"].(string)
	if got := c.ok("GET", vp+"/files/"+fileID+"/revisions/"+r1, nil)["Revision"].(J)["ClientUID"]; got != "client-beta" {
		t.Fatalf("revision draft ClientUID: got %v, want client-beta", got)
	}
	status, res = c.call("POST", vp+"/files/"+fileID+"/revisions", J{"CurrentRevisionID": activeRev, "ClientUID": "client-gamma"})
	expectAPIError(t, "revision draft conflict with ClientUID", status, res, 422, 2500)
	if det := res["Details"].(J); det["ConflictDraftClientUID"] != "client-beta" {
		t.Fatalf("revision conflict ClientUID: %v", det)
	}
	c.ok("DELETE", vp+"/files/"+fileID+"/revisions/"+r1, nil)

	r2 := c.ok("POST", vp+"/files/"+fileID+"/revisions", J{"CurrentRevisionID": activeRev, "ClientUID": nil})["Revision"].(J)["ID"].(string)
	if got := c.ok("GET", vp+"/files/"+fileID+"/revisions/"+r2, nil)["Revision"].(J)["ClientUID"]; got != nil {
		t.Fatalf("nil revision draft ClientUID: got %v, want nil", got)
	}
	status, res = c.call("POST", vp+"/files/"+fileID+"/revisions", J{"CurrentRevisionID": activeRev})
	expectAPIError(t, "revision draft conflict with nil ClientUID", status, res, 422, 2500)
	if det := res["Details"].(J); det["ConflictDraftRevisionID"] != r2 || det["ConflictDraftClientUID"] != nil {
		t.Fatalf("nil revision conflict Details: %v", det)
	}
}

// Rule 7.8: Draft links are deleted permanently via delete_multiple, skipping trash and freeing the name hash.
func TestDeleteDraftLinkSkipsTrash(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v

	draftID, draftRev, verCode := c.createDraftFile(v, root, "aborted.bin", "client-1")
	c.uploadRevisionBlocks(v, draftID, draftRev, verCode, [][]byte{randBytes(4096)})
	if used := c.ok("GET", "/core/v4/users", nil)["User"].(J)["UsedSpace"].(float64); used != 4096 {
		t.Fatalf("used space before draft delete: got %v, want 4096", used)
	}

	res := c.ok("POST", vp+"/delete_multiple", J{"LinkIDs": []string{draftID}})
	if code(res) != 1001 {
		t.Fatalf("delete_multiple top-level code: got %v, want 1001", code(res))
	}
	rs := res["Responses"].([]any)
	if len(rs) != 1 || rs[0].(J)["LinkID"] != draftID {
		t.Fatalf("delete_multiple responses: %v", rs)
	}
	itemResp := rs[0].(J)["Response"].(J)
	if code(itemResp) != 1000 {
		t.Fatalf("delete_multiple per-link code: got %v, want 1000", itemResp)
	}
	if _, hasErr := itemResp["Error"]; hasErr {
		t.Fatalf("delete_multiple success response must omit Error: %v", itemResp)
	}

	// Skipped trash, freed space and removed the draft revision.
	if trash := c.ok("GET", "/drive/volumes/"+v+"/trash", nil)["Trash"].([]any); len(trash) != 0 {
		t.Fatalf("deleted draft appeared in trash: %v", trash)
	}
	if used := c.ok("GET", "/core/v4/users", nil)["User"].(J)["UsedSpace"].(float64); used != 0 {
		t.Fatalf("used space after draft delete: got %v, want 0", used)
	}
	status, revRes := c.call("GET", vp+"/files/"+draftID+"/revisions/"+draftRev, nil)
	expectAPIError(t, "deleted draft revision lookup", status, revRes, 422, 2501)

	// Name hash is immediately free for reuse.
	reusedID, _, _ := c.createDraftFile(v, root, "aborted.bin", "client-1")
	c.ok("POST", vp+"/delete_multiple", J{"LinkIDs": []string{reusedID}})

	// Deleting an already-gone draft returns per-link 2501; active files are refused and kept intact.
	activeID, _, _ := c.smallFile(v, root, "keep.txt")
	batch := c.ok("POST", vp+"/delete_multiple", J{"LinkIDs": []string{activeID, draftID}})
	if code(batch) != 1001 {
		t.Fatalf("delete_multiple batch code: got %v, want 1001", code(batch))
	}
	br := batch["Responses"].([]any)
	if len(br) != 2 || br[0].(J)["LinkID"] != activeID || br[1].(J)["LinkID"] != draftID {
		t.Fatalf("delete_multiple batch order: %v", br)
	}
	if code(br[0].(J)["Response"].(J)) == 1000 {
		t.Fatalf("delete_multiple deleted an active link: %v", br[0])
	}
	if code(br[1].(J)["Response"].(J)) != 2501 {
		t.Fatalf("delete_multiple already-gone draft: want per-link 2501, got %v", br[1])
	}
	if kids := c.children(v, root); len(kids) != 1 || kids[0] != activeID {
		t.Fatalf("active link did not survive delete_multiple: %v", kids)
	}
}

// Rule 7.9: At most one draft revision per file; a second fails with 2500 and ConflictDraftRevisionID/ConflictDraftClientUID until the first is deleted.
func TestOneDraftRevisionPerFile(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v

	fileID, activeRev, _ := c.smallFile(v, root, "single-draft.txt")
	draft1 := c.ok("POST", vp+"/files/"+fileID+"/revisions", J{"CurrentRevisionID": activeRev, "ClientUID": "client-1"})["Revision"].(J)["ID"].(string)

	status, res := c.call("POST", vp+"/files/"+fileID+"/revisions", J{"CurrentRevisionID": activeRev, "ClientUID": "client-2"})
	expectAPIError(t, "second draft revision", status, res, 422, 2500)
	det, ok := res["Details"].(J)
	if !ok || det["ConflictDraftRevisionID"] != draft1 || det["ConflictDraftClientUID"] != "client-1" {
		t.Fatalf("second draft revision Details: got %v, want ConflictDraftRevisionID=%s ConflictDraftClientUID=client-1", res, draft1)
	}

	// Active revision cannot be deleted.
	status, res = c.call("DELETE", vp+"/files/"+fileID+"/revisions/"+activeRev, nil)
	expectAPIError(t, "delete active revision", status, res, 422, 2000)

	// Deleting the draft unblocks creating a replacement draft.
	c.ok("DELETE", vp+"/files/"+fileID+"/revisions/"+draft1, nil)
	status, res = c.call("GET", vp+"/files/"+fileID+"/revisions/"+draft1, nil)
	expectAPIError(t, "deleted draft revision lookup", status, res, 422, 2501)

	draft2 := c.ok("POST", vp+"/files/"+fileID+"/revisions", J{"CurrentRevisionID": activeRev, "ClientUID": "client-2"})["Revision"].(J)["ID"].(string)
	if draft2 == "" || draft2 == draft1 {
		t.Fatalf("replacement draft revision ID: got %q, previous %q", draft2, draft1)
	}
}

// Rule 7.11: checkAvailableHashes returns submitted hashes unused in the folder (drafts count as used) plus the caller's pending drafts.
func TestCheckAvailableHashes(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v

	c.folder(v, root, "dir")
	c.smallFile(v, root, "active")
	trashedID, _, _ := c.smallFile(v, root, "trashed")
	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{trashedID}})
	ownDraftID, ownDraftRev, _ := c.createDraftFile(v, root, "own-draft", "client-1")
	c.createDraftFile(v, root, "other-draft", "client-2")

	submitted := []string{
		"hash:dir", "hash:active", "hash:trashed", "hash:own-draft", "hash:other-draft",
		"hash:free-1", "hash:free-2", "hash:free-3", "hash:free-4", "hash:free-5",
	}
	submittedSet := map[string]bool{}
	for _, h := range submitted {
		submittedSet[h] = true
	}

	res := c.ok("POST", vp+"/links/"+root+"/checkAvailableHashes", J{"Hashes": submitted, "ClientUID": []string{"client-1"}})
	availRaw, ok := res["AvailableHashes"].([]any)
	if !ok {
		t.Fatalf("missing AvailableHashes array: %v", res)
	}
	avail := map[string]bool{}
	for _, x := range availRaw {
		h := x.(string)
		if !submittedSet[h] {
			t.Fatalf("checkAvailableHashes returned unsubmitted hash %q", h)
		}
		avail[h] = true
	}
	wantAvail := map[string]bool{
		"hash:trashed": true, "hash:free-1": true, "hash:free-2": true,
		"hash:free-3": true, "hash:free-4": true, "hash:free-5": true,
	}
	if len(avail) != len(wantAvail) {
		t.Errorf("AvailableHashes: got %v, want exactly %v (drafts count as used)", availRaw, wantAvail)
	}
	for h := range wantAvail {
		if !avail[h] {
			t.Errorf("AvailableHashes missing expected free hash %q: got %v", h, availRaw)
		}
	}
	for _, usedHash := range []string{"hash:dir", "hash:active", "hash:own-draft", "hash:other-draft"} {
		if avail[usedHash] {
			t.Errorf("AvailableHashes must not include used/draft hash %q: got %v", usedHash, availRaw)
		}
	}

	pendingRaw, ok := res["PendingHashes"].([]any)
	if !ok {
		t.Fatalf("missing PendingHashes array: %v", res)
	}
	if len(pendingRaw) != 1 {
		t.Fatalf("PendingHashes should contain only the caller's pending draft, got %v", pendingRaw)
	}
	p := pendingRaw[0].(J)
	if p["Hash"] != "hash:own-draft" || p["LinkID"] != ownDraftID || p["RevisionID"] != ownDraftRev || p["ClientUID"] != "client-1" {
		t.Fatalf("PendingHashes entry: got %v, want own draft %s/%s for client-1", p, ownDraftID, ownDraftRev)
	}
}

// Rule 8.1: Per-block limit must exceed 4 MiB to fit encryption overhead, indexes start at 1, and zero-block empty files commit cleanly.
func TestBlockSizeAbove4MiBAndEmptyFile(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v

	linkID, revID, verCode := c.createDraftFile(v, root, "four-mib-plus.bin", "client-1")

	// Indexes below 1 must be rejected.
	for _, idx := range []int{0, -1} {
		status, res := c.call("POST", "/drive/blocks", J{"VolumeID": v, "LinkID": linkID, "RevisionID": revID,
			"BlockList": []J{{"Index": idx}}, "ThumbnailList": []J{}})
		expectAPIError(t, fmt.Sprintf("block index %d", idx), status, res, 422, 2001)
	}

	// 4 MiB + 56 bytes overhead (Windows encryption budget) must upload, commit and download intact.
	const fourMiB = 4 * 1024 * 1024
	size := fourMiB + 56
	bigBlock := make([]byte, size)
	copy(bigBlock[:64], randBytes(64))
	copy(bigBlock[size-64:], randBytes(64))

	c.uploadRevisionBlocks(v, linkID, revID, verCode, [][]byte{bigBlock})
	c.commitRevision(v, linkID, revID)

	rev := c.ok("GET", vp+"/files/"+linkID+"/revisions/"+revID, nil)["Revision"].(J)
	if rev["Size"].(float64) != float64(size) {
		t.Fatalf("revision size: got %v, want %d", rev["Size"], size)
	}
	b0 := rev["Blocks"].([]any)[0].(J)
	if b0["Index"].(float64) != 1 || b0["Hash"] != sha256Base64(bigBlock) {
		t.Fatalf("4 MiB+56 block metadata: %v", b0)
	}
	status, got := c.storage("GET", b0["BareURL"].(string), b0["Token"].(string), nil)
	if status != http.StatusOK || !bytes.Equal(got, bigBlock) {
		t.Fatalf("4 MiB+56 download: status %d len %d", status, len(got))
	}

	// Empty file (zero blocks) must commit cleanly.
	emptyID, emptyRev, _ := c.createDraftFile(v, root, "empty.txt", "client-1")
	c.commitRevision(v, emptyID, emptyRev)
	emptyDetails := c.ok("GET", vp+"/files/"+emptyID+"/revisions/"+emptyRev, nil)["Revision"].(J)
	emptyBlocks, ok := emptyDetails["Blocks"].([]any)
	if !ok || len(emptyBlocks) != 0 || emptyDetails["State"].(float64) != 1 || emptyDetails["Size"].(float64) != 0 {
		t.Fatalf("empty file revision: %v", emptyDetails)
	}
	if link := c.links(v, emptyID)[0].(J); link["Link"].(J)["State"].(float64) != 1 ||
		link["File"].(J)["ActiveRevision"].(J)["EncryptedSize"].(float64) != 0 {
		t.Fatalf("empty file link: %v", link)
	}
}

// Rule 8.2: GET .../verification returns a 32-byte base64 VerificationCode and ContentKeyPacket; blocks shorter than 32 bytes are verified with zero-padding.
func TestVerificationDataAndShortBlockPadding(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v

	ckp := randBytes(96)
	ckpB64 := base64.StdEncoding.EncodeToString(ckp)
	file := c.ok("POST", vp+"/files", draftFileBody(root, "short.bin", ckp, "client-1"))["File"].(J)
	linkID, revID := file["ID"].(string), file["RevisionID"].(string)

	ver := c.ok("GET", vp+"/links/"+linkID+"/revisions/"+revID+"/verification", nil)
	if ver["ContentKeyPacket"] != ckpB64 {
		t.Fatalf("ContentKeyPacket mismatch: got %v, want %s", ver["ContentKeyPacket"], ckpB64)
	}
	verCode, err := base64.StdEncoding.DecodeString(ver["VerificationCode"].(string))
	if err != nil || len(verCode) != 32 {
		t.Fatalf("VerificationCode: err=%v len=%d, want 32 bytes", err, len(verCode))
	}

	// Block shorter than 32 bytes must be verified by XORing with zero-padded bytes.
	shortBlock := randBytes(13)
	c.uploadRevisionBlocks(v, linkID, revID, verCode, [][]byte{shortBlock})
	c.commitRevision(v, linkID, revID)

	b0 := c.ok("GET", vp+"/files/"+linkID+"/revisions/"+revID, nil)["Revision"].(J)["Blocks"].([]any)[0].(J)
	if status, got := c.storage("GET", b0["BareURL"].(string), b0["Token"].(string), nil); status != http.StatusOK || !bytes.Equal(got, shortBlock) {
		t.Fatalf("short block download: status %d bytes match=%v", status, bytes.Equal(got, shortBlock))
	}

	// Missing revision and non-file link return 2501 / 2001.
	status, res := c.call("GET", vp+"/links/"+linkID+"/revisions/missing/verification", nil)
	expectAPIError(t, "verification missing revision", status, res, 422, 2501)
	dirID := c.folder(v, root, "folder")
	status, res = c.call("GET", vp+"/links/"+dirID+"/revisions/"+revID+"/verification", nil)
	expectAPIError(t, "verification on folder", status, res, 422, 2001)
}

// Rule 8.3: Server recomputes the block verification token and rejects mismatches with code 200501.
func TestBlockVerificationMismatchRejected(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v

	linkID, revID, verCode := c.createDraftFile(v, root, "badver.bin", "client-1")
	block := randBytes(256)
	badTokRaw, err := base64.StdEncoding.DecodeString(xor32(verCode, block))
	if err != nil {
		t.Fatal(err)
	}
	badTokRaw[0] ^= 0x01
	badTok := base64.StdEncoding.EncodeToString(badTokRaw)

	up := c.ok("POST", "/drive/blocks", J{"VolumeID": v, "LinkID": linkID, "RevisionID": revID,
		"BlockList": []J{{"Index": 1, "Verifier": J{"Token": badTok}}}, "ThumbnailList": []J{}})
	ul := up["UploadLinks"].([]any)[0].(J)
	status, hdr, body := storageUploadRaw(t, ul["BareURL"].(string), ul["Token"].(string), "Block", "blob", block)
	res := J{}
	_ = json.Unmarshal(body, &res)
	if hdr.Get("Content-Type") != "application/json" {
		t.Fatalf("verification failure Content-Type: got %q, want application/json", hdr.Get("Content-Type"))
	}
	expectAPIError(t, "mismatched block verifier", status, res, 422, 200501)

	// Rejected block must not count as uploaded or consume quota.
	if status, _ := c.call("PUT", vp+"/files/"+linkID+"/revisions/"+revID,
		J{"ManifestSignature": "m", "SignatureAddress": "alice@example.test"}); status != 422 {
		t.Fatalf("commit succeeded after rejected block: status %d", status)
	}
	if used := c.ok("GET", "/core/v4/users", nil)["User"].(J)["UsedSpace"].(float64); used != 0 {
		t.Fatalf("rejected block consumed quota: %v", used)
	}

	// Wrong-length verification token must also fail with 200501.
	up2 := c.ok("POST", "/drive/blocks", J{"VolumeID": v, "LinkID": linkID, "RevisionID": revID,
		"BlockList":     []J{{"Index": 1, "Verifier": J{"Token": base64.StdEncoding.EncodeToString([]byte("short"))}}},
		"ThumbnailList": []J{}})
	ul2 := up2["UploadLinks"].([]any)[0].(J)
	status, _, body = storageUploadRaw(t, ul2["BareURL"].(string), ul2["Token"].(string), "Block", "blob", block)
	res = J{}
	_ = json.Unmarshal(body, &res)
	expectAPIError(t, "short verifier token", status, res, 422, 200501)

	// Small file upload must also reject a bad verification token with 200501 and roll back cleanly.
	smallCKP := randBytes(64)
	smallBlock := randBytes(200)
	wrongSmallRaw, _ := base64.StdEncoding.DecodeString(xor32(smallCKP[32:], smallBlock))
	wrongSmallRaw[0] ^= 0x01
	meta := J{"ParentLinkID": root, "Name": "enc:smallbad", "NameHash": "hash:smallbad", "NodePassphrase": "p",
		"NodePassphraseSignature": "s", "SignatureEmail": "alice@example.test", "NodeKey": "k", "MIMEType": "text/plain",
		"ContentKeyPacket": base64.StdEncoding.EncodeToString(smallCKP), "ManifestSignature": "m",
		"ContentBlockVerificationToken": base64.StdEncoding.EncodeToString(wrongSmallRaw)}
	status, res = c.small(vp+"/files/small", meta, map[string][]byte{"ContentBlock": smallBlock})
	expectAPIError(t, "small upload bad verifier", status, res, 422, 200501)
	if len(c.children(v, root)) != 0 {
		t.Fatalf("failed small upload created a child: %v", c.children(v, root))
	}
	meta["ContentBlockVerificationToken"] = xor32(smallCKP[32:], smallBlock)
	if status, res = c.small(vp+"/files/small", meta, map[string][]byte{"ContentBlock": smallBlock}); status != http.StatusOK {
		t.Fatalf("small upload retry after verification rollback failed: %d %v", status, res)
	}
}

// Rule 8.4: POST /drive/blocks returns one upload link per declared block in request order, with both UploadLinks and ThumbnailLinks always present as arrays.
func TestRequestBlockUploadOrderAndArrays(t *testing.T) {
	c, v, root := setup(t)
	addrID := c.primaryAddressID()

	linkID, revID, verCode := c.createDraftFile(v, root, "ordered.bin", "client-1")
	blocks := [][]byte{randBytes(100), randBytes(100), randBytes(100)}

	// Request blocks in non-ascending order (3, 1, 2) and thumbnails (2, 1).
	up := c.ok("POST", "/drive/blocks", J{
		"AddressID": addrID, "VolumeID": v, "LinkID": linkID, "RevisionID": revID,
		"BlockList": []J{
			{"Index": 3, "EncSignature": "s3", "Verifier": J{"Token": xor32(verCode, blocks[2])}},
			{"Index": 1, "EncSignature": "s1", "Verifier": J{"Token": xor32(verCode, blocks[0])}},
			{"Index": 2, "EncSignature": "s2", "Verifier": J{"Token": xor32(verCode, blocks[1])}},
		},
		"ThumbnailList": []J{{"Type": 2}, {"Type": 1}},
	})
	ul, ok := up["UploadLinks"].([]any)
	if !ok || len(ul) != 3 {
		t.Fatalf("UploadLinks: %v", up)
	}
	wantIdx := []float64{3, 1, 2}
	for i, want := range wantIdx {
		item := ul[i].(J)
		bare, _ := item["BareURL"].(string)
		tok, _ := item["Token"].(string)
		if item["Index"] != want || (!strings.HasPrefix(bare, "http://") && !strings.HasPrefix(bare, "https://")) || tok == "" {
			t.Fatalf("UploadLinks[%d]: got %v, want Index=%v with absolute BareURL and Token", i, item, want)
		}
	}
	tl, ok := up["ThumbnailLinks"].([]any)
	if !ok || len(tl) != 2 {
		t.Fatalf("ThumbnailLinks: %v", up)
	}
	wantType := []float64{2, 1}
	for i, want := range wantType {
		item := tl[i].(J)
		bare, _ := item["BareURL"].(string)
		tok, _ := item["Token"].(string)
		if item["ThumbnailType"] != want || (!strings.HasPrefix(bare, "http://") && !strings.HasPrefix(bare, "https://")) || tok == "" {
			t.Fatalf("ThumbnailLinks[%d]: got %v, want ThumbnailType=%v with absolute BareURL and Token", i, item, want)
		}
	}

	// Both arrays must still be present as empty arrays when only one list is sent.
	onlyBlocks := c.ok("POST", "/drive/blocks", J{"AddressID": addrID, "VolumeID": v, "LinkID": linkID, "RevisionID": revID,
		"BlockList": []J{{"Index": 1}}})
	if got, ok := onlyBlocks["ThumbnailLinks"].([]any); !ok || len(got) != 0 {
		t.Fatalf("ThumbnailLinks missing or non-empty when omitted: %v", onlyBlocks)
	}
	onlyThumbs := c.ok("POST", "/drive/blocks", J{"AddressID": addrID, "VolumeID": v, "LinkID": linkID, "RevisionID": revID,
		"ThumbnailList": []J{{"Type": 1}}})
	if got, ok := onlyThumbs["UploadLinks"].([]any); !ok || len(got) != 0 {
		t.Fatalf("UploadLinks missing or non-empty when omitted: %v", onlyThumbs)
	}

	// Non-draft revision must be rejected.
	doneID, doneRev, _ := c.createDraftFile(v, root, "committed.bin", "client-1")
	c.commitRevision(v, doneID, doneRev)
	status, res := c.call("POST", "/drive/blocks", J{"VolumeID": v, "LinkID": doneID, "RevisionID": doneRev, "BlockList": []J{{"Index": 1}}})
	expectAPIError(t, "request blocks on committed revision", status, res, 422, 2000)
}

// Rule 8.6: Block upload is a multipart POST (field "Block", filename "blob") to absolute BareURL authorized by pm-storage-token alone, with JSON error envelopes and CORS.
func TestBlockUploadMultipartTokenOnly(t *testing.T) {
	c, v, root := setup(t)
	linkID, revID, verCode := c.createDraftFile(v, root, "token-only.bin", "client-1")
	block := randBytes(512)

	up := c.ok("POST", "/drive/blocks", J{"VolumeID": v, "LinkID": linkID, "RevisionID": revID,
		"BlockList": []J{{"Index": 1, "Verifier": J{"Token": xor32(verCode, block)}}}, "ThumbnailList": []J{}})
	ul := up["UploadLinks"].([]any)[0].(J)
	bareURL, tok := ul["BareURL"].(string), ul["Token"].(string)
	if !strings.HasPrefix(bareURL, "http://") && !strings.HasPrefix(bareURL, "https://") {
		t.Fatalf("BareURL is not absolute: %q", bareURL)
	}

	// Token alone (no x-pm-uid, no Authorization, no cookies) authorizes upload.
	status, hdr, body := storageUploadRaw(t, bareURL, tok, "Block", "blob", block)
	res := J{}
	_ = json.Unmarshal(body, &res)
	if status != http.StatusOK || hdr.Get("Content-Type") != "application/json" || code(res) != 1000 {
		t.Fatalf("token-only block upload: status %d ct %q body %s", status, hdr.Get("Content-Type"), body)
	}

	// Failures (>= 400) must return application/json with a JSON error envelope {Code, Error}.
	status, hdr, body = storageUploadRaw(t, bareURL, "", "Block", "blob", block)
	res = J{}
	_ = json.Unmarshal(body, &res)
	if hdr.Get("Content-Type") != "application/json" {
		t.Fatalf("missing-token error Content-Type: got %q, want application/json", hdr.Get("Content-Type"))
	}
	expectAPIError(t, "missing storage token", status, res, http.StatusNotFound, 2501)

	status, hdr, body = storageUploadRaw(t, bareURL, tok, "NotBlock", "blob", block)
	res = J{}
	_ = json.Unmarshal(body, &res)
	if hdr.Get("Content-Type") != "application/json" {
		t.Fatalf("wrong-field error Content-Type: got %q, want application/json", hdr.Get("Content-Type"))
	}
	expectAPIError(t, "wrong multipart field name", status, res, 422, 2001)
}

// Rule 8.7: Expired or unknown upload tokens return 404; re-declaring an index replaces the earlier URL and re-uploading an arrived block succeeds.
func TestExpiredUploadTokenAndBlockRedeclaration(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v

	linkID, revID, verCode := c.createDraftFile(v, root, "redeclare.bin", "client-1")
	blockA := randBytes(1000)

	declare := func(b []byte) (string, string) {
		up := c.ok("POST", "/drive/blocks", J{"VolumeID": v, "LinkID": linkID, "RevisionID": revID,
			"BlockList": []J{{"Index": 1, "Verifier": J{"Token": xor32(verCode, b)}}}, "ThumbnailList": []J{}})
		ul := up["UploadLinks"].([]any)[0].(J)
		return ul["BareURL"].(string), ul["Token"].(string)
	}

	url1, tok1 := declare(blockA)
	// Expired or unknown token must answer HTTP 404.
	if status, _ := c.storage("POST", url1, "expired-or-unknown-token", blockA); status != http.StatusNotFound {
		t.Fatalf("bad upload token: got status %d, want 404", status)
	}

	// Re-declaring index 1 before upload replaces url1 and invalidates it with 404.
	url2, tok2 := declare(blockA)
	if url2 == url1 {
		t.Fatalf("re-declaring block 1 reused old URL %s", url1)
	}
	if status, _ := c.storage("POST", url1, tok1, blockA); status != http.StatusNotFound {
		t.Fatalf("replaced upload URL still accepted: status %d, want 404", status)
	}
	if status, body := c.storage("POST", url2, tok2, blockA); status != http.StatusOK {
		t.Fatalf("upload to replacement URL: %d %s", status, body)
	}

	// Re-uploading a block that already arrived (retry after lost response) must succeed without double-counting quota.
	if status, body := c.storage("POST", url2, tok2, blockA); status != http.StatusOK {
		t.Fatalf("re-upload of arrived block: %d %s", status, body)
	}
	if used := c.ok("GET", "/core/v4/users", nil)["User"].(J)["UsedSpace"].(float64); used != float64(len(blockA)) {
		t.Fatalf("used space after re-upload: got %v, want %d", used, len(blockA))
	}

	// Re-declaring an already-uploaded index replaces it and cleans up the earlier block.
	blockB := randBytes(1500)
	url3, tok3 := declare(blockB)
	if status, _ := c.storage("POST", url2, tok2, blockB); status != http.StatusNotFound {
		t.Fatalf("stale URL after second re-declaration: status %d, want 404", status)
	}
	if status, body := c.storage("POST", url3, tok3, blockB); status != http.StatusOK {
		t.Fatalf("upload after second re-declaration: %d %s", status, body)
	}
	c.commitRevision(v, linkID, revID)

	if used := c.ok("GET", "/core/v4/users", nil)["User"].(J)["UsedSpace"].(float64); used != float64(len(blockB)) {
		t.Fatalf("used space after replacing block: got %v, want %d", used, len(blockB))
	}
	b0 := c.ok("GET", vp+"/files/"+linkID+"/revisions/"+revID, nil)["Revision"].(J)["Blocks"].([]any)[0].(J)
	if status, got := c.storage("GET", b0["BareURL"].(string), b0["Token"].(string), nil); status != http.StatusOK || !bytes.Equal(got, blockB) {
		t.Fatalf("downloaded replaced block differs: status %d", status)
	}
}

// Rule 8.8: Server handles 8 blocks declared in one drive/blocks call uploaded across 5 concurrent workers and 5 concurrent file uploads.
func TestConcurrentBlockAndFileUploads(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v

	// 8 blocks in one POST /drive/blocks call, uploaded 5 at a time.
	linkID, revID, verCode := c.createDraftFile(v, root, "eight-blocks.bin", "client-1")
	const numBlocks = 8
	blocks := make([][]byte, numBlocks)
	reqList := make([]J, numBlocks)
	for i := range blocks {
		blocks[i] = randBytes(4096)
		reqList[i] = J{"Index": i + 1, "EncSignature": "sig", "Verifier": J{"Token": xor32(verCode, blocks[i])}}
	}
	up := c.ok("POST", "/drive/blocks", J{"VolumeID": v, "LinkID": linkID, "RevisionID": revID,
		"BlockList": reqList, "ThumbnailList": []J{}})
	ul := up["UploadLinks"].([]any)
	if len(ul) != numBlocks {
		t.Fatalf("8-block request returned %d links", len(ul))
	}

	sem := make(chan struct{}, 5)
	blockErrs := make([]error, numBlocks)
	var wg sync.WaitGroup
	for i := range numBlocks {
		item := ul[i].(J)
		u, tok, data := item["BareURL"].(string), item["Token"].(string), blocks[i]
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			blockErrs[idx] = uploadBlockConcurrent(u, tok, data)
		}(i)
	}
	wg.Wait()
	for i, err := range blockErrs {
		if err != nil {
			t.Fatalf("concurrent block %d upload failed: %v", i+1, err)
		}
	}
	c.commitRevision(v, linkID, revID)

	gotBlocks := c.ok("GET", vp+"/files/"+linkID+"/revisions/"+revID, nil)["Revision"].(J)["Blocks"].([]any)
	if len(gotBlocks) != numBlocks {
		t.Fatalf("committed blocks: got %d, want %d", len(gotBlocks), numBlocks)
	}
	for i, b := range gotBlocks {
		bm := b.(J)
		if bm["Index"].(float64) != float64(i+1) || bm["Hash"] != sha256Base64(blocks[i]) {
			t.Fatalf("block %d metadata mismatch: %v", i+1, bm)
		}
	}

	// 5 files uploaded concurrently.
	const numFiles = 5
	fileIDs := make([]string, numFiles)
	fileErrs := make([]error, numFiles)
	base, uid, tok := c.base, c.uid, c.tok
	for i := range numFiles {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			fileIDs[idx], fileErrs[idx] = uploadSmallFileConcurrent(base, uid, tok, v, root, fmt.Sprintf("conc-%d.bin", idx))
		}(i)
	}
	wg.Wait()
	for i, err := range fileErrs {
		if err != nil {
			t.Fatalf("concurrent file %d upload failed: %v", i, err)
		}
	}
	if kids := c.children(v, root); len(kids) != numFiles+1 {
		t.Fatalf("children after concurrent uploads: got %d, want %d", len(kids), numFiles+1)
	}
}

// Rule 8.9: Thumbnails are blocks without an index, declared by Type (1 thumbnail, 2 HD preview), at most one per type, and excluded from content Blocks.
func TestThumbnailsWithoutIndex(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v

	linkID, revID, verCode := c.createDraftFile(v, root, "photo.jpg", "client-1")

	// Invalid thumbnail types must be rejected.
	for _, badType := range []int{0, 4} {
		status, res := c.call("POST", "/drive/blocks", J{"VolumeID": v, "LinkID": linkID, "RevisionID": revID,
			"BlockList": []J{}, "ThumbnailList": []J{{"Type": badType}}})
		expectAPIError(t, fmt.Sprintf("invalid thumbnail type %d", badType), status, res, 422, 2001)
	}

	content := randBytes(2000)
	thumb1Old := randBytes(400)
	thumb1New := randBytes(600)
	thumb2 := randBytes(900)

	up := c.ok("POST", "/drive/blocks", J{"VolumeID": v, "LinkID": linkID, "RevisionID": revID,
		"BlockList":     []J{{"Index": 1, "Verifier": J{"Token": xor32(verCode, content)}}},
		"ThumbnailList": []J{{"Type": 1}, {"Type": 2}}})
	ul := up["UploadLinks"].([]any)[0].(J)
	tl := up["ThumbnailLinks"].([]any)
	for i, item := range tl {
		tm := item.(J)
		if _, hasIdx := tm["Index"]; hasIdx {
			t.Fatalf("ThumbnailLinks[%d] must not carry Index: %v", i, tm)
		}
	}
	if status, body := c.storage("POST", ul["BareURL"].(string), ul["Token"].(string), content); status != http.StatusOK {
		t.Fatalf("content upload: %d %s", status, body)
	}
	if status, body := c.storage("POST", tl[0].(J)["BareURL"].(string), tl[0].(J)["Token"].(string), thumb1Old); status != http.StatusOK {
		t.Fatalf("thumb1 upload: %d %s", status, body)
	}

	// Commit must fail while declared thumbnail Type 2 has not been uploaded.
	status, res := c.call("PUT", vp+"/files/"+linkID+"/revisions/"+revID,
		J{"ManifestSignature": "manifest", "SignatureAddress": "alice@example.test"})
	expectAPIError(t, "commit with un-uploaded thumbnail", status, res, 422, 2000)

	// Re-declaring Type 1 replaces the earlier thumbnail (at most one per type).
	reup := c.ok("POST", "/drive/blocks", J{"VolumeID": v, "LinkID": linkID, "RevisionID": revID,
		"BlockList": []J{}, "ThumbnailList": []J{{"Type": 1}}})
	tl1New := reup["ThumbnailLinks"].([]any)[0].(J)
	if status, body := c.storage("POST", tl1New["BareURL"].(string), tl1New["Token"].(string), thumb1New); status != http.StatusOK {
		t.Fatalf("replacement thumb1 upload: %d %s", status, body)
	}
	if status, body := c.storage("POST", tl[1].(J)["BareURL"].(string), tl[1].(J)["Token"].(string), thumb2); status != http.StatusOK {
		t.Fatalf("thumb2 upload: %d %s", status, body)
	}
	c.commitRevision(v, linkID, revID)

	rev := c.ok("GET", vp+"/files/"+linkID+"/revisions/"+revID, nil)["Revision"].(J)
	if blocks := rev["Blocks"].([]any); len(blocks) != 1 {
		t.Fatalf("thumbnails leaked into Revision.Blocks: got %d blocks, want 1", len(blocks))
	}
	thumbs := rev["Thumbnails"].([]any)
	if len(thumbs) != 2 {
		t.Fatalf("expected 2 thumbnails (at most one per type), got %v", thumbs)
	}
	if t0 := thumbs[0].(J); t0["Type"].(float64) != 1 || t0["Size"].(float64) != float64(len(thumb1New)) || t0["Hash"] != sha256Base64(thumb1New) {
		t.Fatalf("thumbnail type 1: %v", t0)
	}
	if t1 := thumbs[1].(J); t1["Type"].(float64) != 2 || t1["Size"].(float64) != float64(len(thumb2)) || t1["Hash"] != sha256Base64(thumb2) {
		t.Fatalf("thumbnail type 2: %v", t1)
	}
	if rev["Thumbnail"].(float64) != 1 || rev["ThumbnailHash"] != sha256Base64(thumb1New) || rev["ThumbnailSize"].(float64) != float64(len(thumb1New)) {
		t.Fatalf("revision thumbnail summary fields: %v", rev)
	}
}

// Rule 8.10: Commit carries no block list, assembles blocks in index order, and rejects missing or gapped blocks; repeating a commit returns 2511 (Rule 2.9).
func TestCommitWithoutBlockList(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v

	// Non-consecutive block indexes (1 and 3 without 2) must be rejected on commit.
	gapID, gapRev, gapCode := c.createDraftFile(v, root, "gapped.bin", "client-1")
	gb1, gb3 := randBytes(200), randBytes(200)
	gapUp := c.ok("POST", "/drive/blocks", J{"VolumeID": v, "LinkID": gapID, "RevisionID": gapRev,
		"BlockList": []J{
			{"Index": 1, "Verifier": J{"Token": xor32(gapCode, gb1)}},
			{"Index": 3, "Verifier": J{"Token": xor32(gapCode, gb3)}},
		}, "ThumbnailList": []J{}})
	gapLinks := gapUp["UploadLinks"].([]any)
	c.storage("POST", gapLinks[0].(J)["BareURL"].(string), gapLinks[0].(J)["Token"].(string), gb1)
	c.storage("POST", gapLinks[1].(J)["BareURL"].(string), gapLinks[1].(J)["Token"].(string), gb3)
	status, res := c.call("PUT", vp+"/files/"+gapID+"/revisions/"+gapRev,
		J{"ManifestSignature": "manifest", "SignatureAddress": "alice@example.test"})
	expectAPIError(t, "commit with gapped block indexes", status, res, 422, 2000)

	// Upload blocks out of order (3, 1, then 2) and commit without sending any BlockList.
	linkID, revID, verCode := c.createDraftFile(v, root, "assembled.bin", "client-1")
	b1, b2, b3 := randBytes(300), randBytes(400), randBytes(500)
	up := c.ok("POST", "/drive/blocks", J{"VolumeID": v, "LinkID": linkID, "RevisionID": revID,
		"BlockList": []J{
			{"Index": 1, "Verifier": J{"Token": xor32(verCode, b1)}},
			{"Index": 2, "Verifier": J{"Token": xor32(verCode, b2)}},
			{"Index": 3, "Verifier": J{"Token": xor32(verCode, b3)}},
		}, "ThumbnailList": []J{}})
	ul := up["UploadLinks"].([]any)
	c.storage("POST", ul[2].(J)["BareURL"].(string), ul[2].(J)["Token"].(string), b3)
	c.storage("POST", ul[0].(J)["BareURL"].(string), ul[0].(J)["Token"].(string), b1)

	// Commit while block 2 has not arrived must fail.
	commitBody := J{"ManifestSignature": "manifest", "SignatureAddress": "alice@example.test", "XAttr": "xattr", "ChecksumVerified": true}
	status, res = c.call("PUT", vp+"/files/"+linkID+"/revisions/"+revID, commitBody)
	expectAPIError(t, "commit with missing block 2", status, res, 422, 2000)

	c.storage("POST", ul[1].(J)["BareURL"].(string), ul[1].(J)["Token"].(string), b2)

	// Empty ManifestSignature must fail.
	status, res = c.call("PUT", vp+"/files/"+linkID+"/revisions/"+revID, J{"ManifestSignature": "", "SignatureAddress": "alice@example.test"})
	expectAPIError(t, "commit without ManifestSignature", status, res, 422, 2001)

	c.ok("PUT", vp+"/files/"+linkID+"/revisions/"+revID, commitBody)

	blocks := c.ok("GET", vp+"/files/"+linkID+"/revisions/"+revID, nil)["Revision"].(J)["Blocks"].([]any)
	want := [][]byte{b1, b2, b3}
	if len(blocks) != 3 {
		t.Fatalf("assembled blocks: got %d, want 3", len(blocks))
	}
	for i, b := range blocks {
		bm := b.(J)
		if bm["Index"].(float64) != float64(i+1) || bm["Hash"] != sha256Base64(want[i]) {
			t.Fatalf("block %d out of order or hash mismatch: %v", i+1, bm)
		}
	}

	// Rule 2.9: repeating commit on an already-committed (non-draft) revision returns 2511.
	status, res = c.call("PUT", vp+"/files/"+linkID+"/revisions/"+revID, commitBody)
	expectAPIError(t, "repeated commit on active revision", status, res, 422, 2511)
}

// Rule 8.11: Stored Hash, EncSignature, ManifestSignature, XAttr and SignatureEmail are returned verbatim without modification.
func TestStoredBlockMetadataReturnedUnchanged(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v

	linkID, revID, verCode := c.createDraftFile(v, root, "verbatim.bin", "client-1")
	b1, b2 := randBytes(600), randBytes(700)
	th1, th2 := randBytes(150), randBytes(250)
	encSig1 := "-----BEGIN PGP MESSAGE-----\n\nYWJj+123/456==\n-----END PGP MESSAGE-----\n"
	encSig2 := "-----BEGIN PGP MESSAGE-----\n\nZGVm+789/012==\n-----END PGP MESSAGE-----\n"
	manifestSig := "-----BEGIN PGP SIGNATURE-----\n\nTUFOSUZFU1Q+/\n-----END PGP SIGNATURE-----\n"
	xattr := "-----BEGIN PGP MESSAGE-----\n\nWEFUVFI+/\n-----END PGP MESSAGE-----\n"
	sigEmail := "alice@example.test"

	up := c.ok("POST", "/drive/blocks", J{
		"AddressID": c.primaryAddressID(), "VolumeID": v, "LinkID": linkID, "RevisionID": revID,
		"BlockList": []J{
			{"Index": 1, "EncSignature": encSig1, "Verifier": J{"Token": xor32(verCode, b1)}},
			{"Index": 2, "EncSignature": encSig2, "Verifier": J{"Token": xor32(verCode, b2)}},
		},
		"ThumbnailList": []J{{"Type": 2}, {"Type": 1}},
	})
	ul := up["UploadLinks"].([]any)
	tl := up["ThumbnailLinks"].([]any)
	c.storage("POST", ul[0].(J)["BareURL"].(string), ul[0].(J)["Token"].(string), b1)
	c.storage("POST", ul[1].(J)["BareURL"].(string), ul[1].(J)["Token"].(string), b2)
	c.storage("POST", tl[0].(J)["BareURL"].(string), tl[0].(J)["Token"].(string), th2)
	c.storage("POST", tl[1].(J)["BareURL"].(string), tl[1].(J)["Token"].(string), th1)

	c.ok("PUT", vp+"/files/"+linkID+"/revisions/"+revID, J{
		"ManifestSignature": manifestSig, "SignatureAddress": sigEmail, "XAttr": xattr, "ChecksumVerified": true,
	})

	rev := c.ok("GET", vp+"/files/"+linkID+"/revisions/"+revID, nil)["Revision"].(J)
	if rev["ManifestSignature"] != manifestSig || rev["XAttr"] != xattr ||
		rev["SignatureEmail"] != sigEmail || rev["SignatureAddress"] != sigEmail || rev["ChecksumVerified"] != true {
		t.Fatalf("revision metadata altered: %v", rev)
	}
	// Thumbnails ordered by Type (1, then 2) with exact SHA-256 hashes.
	thumbs := rev["Thumbnails"].([]any)
	if len(thumbs) != 2 || thumbs[0].(J)["Type"].(float64) != 1 || thumbs[0].(J)["Hash"] != sha256Base64(th1) ||
		thumbs[1].(J)["Type"].(float64) != 2 || thumbs[1].(J)["Hash"] != sha256Base64(th2) {
		t.Fatalf("thumbnail metadata altered or misordered: %v", thumbs)
	}
	// Blocks ordered by Index (1, then 2) with exact SHA-256 hashes and EncSignature.
	blocks := rev["Blocks"].([]any)
	if len(blocks) != 2 ||
		blocks[0].(J)["Hash"] != sha256Base64(b1) || blocks[0].(J)["EncSignature"] != encSig1 || blocks[0].(J)["SignatureEmail"] != sigEmail ||
		blocks[1].(J)["Hash"] != sha256Base64(b2) || blocks[1].(J)["EncSignature"] != encSig2 || blocks[1].(J)["SignatureEmail"] != sigEmail {
		t.Fatalf("block metadata altered: %v", blocks)
	}

	// Same verbatim metadata via revision list and v2 link metadata.
	listed := c.ok("GET", vp+"/files/"+linkID+"/revisions", nil)["Revisions"].([]any)[0].(J)
	if listed["ManifestSignature"] != manifestSig || listed["XAttr"] != xattr || listed["SignatureEmail"] != sigEmail {
		t.Fatalf("listed revision metadata altered: %v", listed)
	}
	active := c.links(v, linkID)[0].(J)["File"].(J)["ActiveRevision"].(J)
	if active["ManifestSignature"] != manifestSig || active["XAttr"] != xattr || active["SignatureEmail"] != sigEmail {
		t.Fatalf("link ActiveRevision metadata altered: %v", active)
	}
}

// Rule 8.13: Block download uses GET BareURL with pm-storage-token only, returns raw bytes, answers 404 on invalid/expired tokens, and supports single-block refetch via PageSize=1&FromBlockIndex=<index>.
func TestBlockDownloadAndSingleBlockRefetch(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v

	linkID, revID, verCode := c.createDraftFile(v, root, "download.bin", "client-1")
	b1, b2, b3 := randBytes(1000), randBytes(1200), randBytes(800)
	up := c.ok("POST", "/drive/blocks", J{"VolumeID": v, "LinkID": linkID, "RevisionID": revID,
		"BlockList": []J{
			{"Index": 1, "Verifier": J{"Token": xor32(verCode, b1)}},
			{"Index": 2, "Verifier": J{"Token": xor32(verCode, b2)}},
			{"Index": 3, "Verifier": J{"Token": xor32(verCode, b3)}},
		}, "ThumbnailList": []J{}})
	ul := up["UploadLinks"].([]any)
	uploadTok := ul[1].(J)["Token"].(string)
	for i, b := range [][]byte{b1, b2, b3} {
		c.storage("POST", ul[i].(J)["BareURL"].(string), ul[i].(J)["Token"].(string), b)
	}
	c.commitRevision(v, linkID, revID)

	// No paging parameters returns all 3 blocks in index order.
	allBlocks := c.ok("GET", vp+"/files/"+linkID+"/revisions/"+revID, nil)["Revision"].(J)["Blocks"].([]any)
	if len(allBlocks) != 3 {
		t.Fatalf("all blocks: got %d, want 3", len(allBlocks))
	}
	block1Tok := allBlocks[0].(J)["Token"].(string)
	block2URL := allBlocks[1].(J)["BareURL"].(string)
	block2Tok := allBlocks[1].(J)["Token"].(string)

	// Raw encrypted bytes returned with pm-storage-token only (no session headers).
	status, _, data := storageDownloadRaw(t, block2URL, block2Tok)
	if status != http.StatusOK || !bytes.Equal(data, b2) {
		t.Fatalf("block 2 download: status %d match=%v", status, bytes.Equal(data, b2))
	}

	// Expired/invalid, missing, upload-op and wrong-block tokens must all return HTTP 404.
	for name, tok := range map[string]string{
		"expired-or-invalid": "expired-token",
		"missing":            "",
		"upload-token":       uploadTok,
		"other-block-token":  block1Tok,
	} {
		if st, _, _ := storageDownloadRaw(t, block2URL, tok); st != http.StatusNotFound {
			t.Fatalf("download with %s token: got status %d, want 404", name, st)
		}
	}

	// On 404, client refetches just block 2 via PageSize=1&FromBlockIndex=2.
	refetch := c.ok("GET", vp+"/files/"+linkID+"/revisions/"+revID+"?PageSize=1&FromBlockIndex=2", nil)["Revision"].(J)["Blocks"].([]any)
	if len(refetch) != 1 || refetch[0].(J)["Index"].(float64) != 2 {
		t.Fatalf("single-block refetch: %v", refetch)
	}
	status, _, data = storageDownloadRaw(t, refetch[0].(J)["BareURL"].(string), refetch[0].(J)["Token"].(string))
	if status != http.StatusOK || !bytes.Equal(data, b2) {
		t.Fatalf("refetched block 2 download: status %d match=%v", status, bytes.Equal(data, b2))
	}

	// Rule 6.7 paging edge cases: full page, short page, empty page past end, and NoBlockUrls=true.
	p1 := c.ok("GET", vp+"/files/"+linkID+"/revisions/"+revID+"?PageSize=2&FromBlockIndex=1", nil)["Revision"].(J)["Blocks"].([]any)
	p2 := c.ok("GET", vp+"/files/"+linkID+"/revisions/"+revID+"?PageSize=2&FromBlockIndex=3", nil)["Revision"].(J)["Blocks"].([]any)
	p3 := c.ok("GET", vp+"/files/"+linkID+"/revisions/"+revID+"?PageSize=2&FromBlockIndex=4", nil)["Revision"].(J)["Blocks"].([]any)
	if len(p1) != 2 || len(p2) != 1 || len(p3) != 0 {
		t.Fatalf("block paging lengths: got %d, %d, %d; want 2, 1, 0", len(p1), len(p2), len(p3))
	}
	noURLs := c.ok("GET", vp+"/files/"+linkID+"/revisions/"+revID+"?NoBlockUrls=true", nil)["Revision"].(J)["Blocks"].([]any)
	if len(noURLs) != 3 {
		t.Fatalf("NoBlockUrls length: got %d, want 3", len(noURLs))
	}
	for i, b := range noURLs {
		bm := b.(J)
		if bm["BareURL"] != nil || bm["Token"] != nil || bm["URL"] != nil || bm["Hash"] == "" {
			t.Fatalf("NoBlockUrls[%d] still has URL/token or missing Hash: %v", i, bm)
		}
	}
}

// Rule 8.14: POST /drive/volumes/{v}/thumbnails accepts up to 30 ThumbnailIDs and always returns both Thumbnails and Errors arrays.
func TestThumbnailBatchURLs(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v

	// Upload 15 small files with 2 thumbnails each (30 thumbnails total).
	type thumbPair struct{ t1, t2 []byte }
	byLink := map[string]thumbPair{}
	linkIDs := make([]string, 0, 15)
	var firstLinkID, firstRevID string
	for i := range 15 {
		ckp := randBytes(64)
		block := randBytes(128)
		th1, th2 := randBytes(64), randBytes(96)
		name := fmt.Sprintf("pic-%d.jpg", i)
		meta := J{"ParentLinkID": root, "Name": "enc:" + name, "NameHash": "hash:" + name, "NodePassphrase": "p",
			"NodePassphraseSignature": "s", "SignatureEmail": "alice@example.test", "NodeKey": "k", "MIMEType": "image/jpeg",
			"ContentKeyPacket": base64.StdEncoding.EncodeToString(ckp), "ManifestSignature": "m",
			"ContentBlockVerificationToken": xor32(ckp[32:], block)}
		status, res := c.small(vp+"/files/small", meta, map[string][]byte{
			"ContentBlock": block, "ThumbnailBlockType_1": th1, "ThumbnailBlockType_2": th2,
		})
		if status != http.StatusOK {
			t.Fatalf("small upload %d: %d %v", i, status, res)
		}
		lid := res["LinkID"].(string)
		if i == 0 {
			firstLinkID, firstRevID = lid, res["RevisionID"].(string)
		}
		linkIDs = append(linkIDs, lid)
		byLink[lid] = thumbPair{t1: th1, t2: th2}
	}

	thumbIDs := make([]string, 0, 30)
	wantBytes := map[string][]byte{}
	for _, item := range c.links(v, linkIDs...) {
		lm := item.(J)
		lid := lm["Link"].(J)["LinkID"].(string)
		pair := byLink[lid]
		for _, th := range lm["File"].(J)["ActiveRevision"].(J)["Thumbnails"].([]any) {
			tm := th.(J)
			tid := tm["ThumbnailID"].(string)
			thumbIDs = append(thumbIDs, tid)
			if tm["Type"].(float64) == 1 {
				wantBytes[tid] = pair.t1
			} else {
				wantBytes[tid] = pair.t2
			}
		}
	}
	if len(thumbIDs) != 30 {
		t.Fatalf("collected %d thumbnails, want 30", len(thumbIDs))
	}

	// Full 30-ID batch: all returned in Thumbnails, Errors present as empty array.
	full := c.ok("POST", "/drive/volumes/"+v+"/thumbnails", J{"ThumbnailIDs": thumbIDs})
	gotThumbs, ok := full["Thumbnails"].([]any)
	if !ok || len(gotThumbs) != 30 {
		t.Fatalf("30-thumbnail batch Thumbnails: got %d, want 30", len(gotThumbs))
	}
	if gotErrs, ok := full["Errors"].([]any); !ok || len(gotErrs) != 0 {
		t.Fatalf("30-thumbnail batch Errors must be empty array: %v", full["Errors"])
	}
	for _, idx := range []int{0, 29} {
		tm := gotThumbs[idx].(J)
		tid := tm["ThumbnailID"].(string)
		status, data := c.storage("GET", tm["BareURL"].(string), tm["Token"].(string), nil)
		if status != http.StatusOK || !bytes.Equal(data, wantBytes[tid]) {
			t.Fatalf("thumbnail %s download failed: status %d", tid, status)
		}
	}

	// All-missing batch: Thumbnails present as empty array, Errors lists every missing ID with non-empty Error.
	missingOnly := c.ok("POST", "/drive/volumes/"+v+"/thumbnails", J{"ThumbnailIDs": []string{"missing-1", "missing-2"}})
	if got, ok := missingOnly["Thumbnails"].([]any); !ok || len(got) != 0 {
		t.Fatalf("all-missing Thumbnails must be empty array: %v", missingOnly["Thumbnails"])
	}
	missErrs, ok := missingOnly["Errors"].([]any)
	if !ok || len(missErrs) != 2 {
		t.Fatalf("all-missing Errors: %v", missingOnly["Errors"])
	}
	for _, e := range missErrs {
		em := e.(J)
		if msg, _ := em["Error"].(string); em["ThumbnailID"] == "" || msg == "" {
			t.Fatalf("thumbnail error entry missing ThumbnailID or Error: %v", em)
		}
	}

	// Mixed batch including a content block ID: content block must not be served as a thumbnail.
	b0URL := c.ok("GET", vp+"/files/"+firstLinkID+"/revisions/"+firstRevID, nil)["Revision"].(J)["Blocks"].([]any)[0].(J)["BareURL"].(string)
	contentBlockID := b0URL[strings.LastIndex(b0URL, "/")+1:]
	mixed := c.ok("POST", "/drive/volumes/"+v+"/thumbnails", J{"ThumbnailIDs": []string{thumbIDs[0], "missing-id", contentBlockID}})
	if got := mixed["Thumbnails"].([]any); len(got) != 1 || got[0].(J)["ThumbnailID"] != thumbIDs[0] {
		t.Fatalf("mixed batch Thumbnails: %v", got)
	}
	if got := mixed["Errors"].([]any); len(got) != 2 {
		t.Fatalf("mixed batch Errors (missing + content block): %v", got)
	}
}
