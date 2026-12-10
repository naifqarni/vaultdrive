package server_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/ProtonMail/go-srp"
)

// Tests driven by docs/inventory/apple/writes.md (including Appendix A) and
// docs/inventory/apple.md. Responses are decoded into raw map[string]any so
// missing required fields, wrong JSON types, and invalid enum values fail
// the way Swift Codable does in the iOS app.

var iowUUIDRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// iowCall sends a request with the iOS PDClient default headers
// (docs/inventory/apple/writes.md, section 0) and decodes any JSON body.
func iowCall(t testing.TB, c *client, method, path string, body any) (int, J, http.Header) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal %s %s: %v", method, path, err)
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, c.base+path, rd)
	if err != nil {
		t.Fatalf("build %s %s: %v", method, path, err)
	}
	req.Header.Set("x-pm-appversion", "ios-drive@3.1.0+1")
	req.Header.Set("Accept", "application/vnd.protonmail.v1+json")
	req.Header.Set("Content-Type", "application/json;charset=utf-8")
	req.Header.Set("x-pm-locale", "en_US")
	req.Header.Set("User-Agent", "ProtonDrive/3 (iOS 18.0; iPhone)")
	if c.uid != "" {
		req.Header.Set("x-pm-uid", c.uid)
		req.Header.Set("Authorization", "Bearer "+c.tok)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("%s %s: read body: %v", method, path, err)
	}
	out := J{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("%s %s: status %d non-JSON body %q: %v", method, path, resp.StatusCode, string(raw), err)
		}
	}
	return resp.StatusCode, out, resp.Header
}

// iowCheckEnvelope verifies the iOS success envelope rules
// (docs/inventory/apple.md #7; docs/inventory/apple/writes.md, section 0).
func iowCheckEnvelope(t testing.TB, method, path string, status int, hdr http.Header, out J, wantCode int64) {
	t.Helper()
	if status != http.StatusOK {
		t.Fatalf("%s %s: want HTTP 200, got %d (body %v)", method, path, status, out)
	}
	if ct := hdr.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("%s %s: want application/json Content-Type, got %q", method, path, ct)
	}
	if v := hdr.Get("x-pm-drive-requirements"); v != "" {
		t.Fatalf("%s %s: unexpected x-pm-drive-requirements header %q", method, path, v)
	}
	if v := hdr.Get("x-pm-drive-platform-requirements"); v != "" {
		t.Fatalf("%s %s: unexpected x-pm-drive-platform-requirements header %q", method, path, v)
	}
	if _, hasErr := out["Error"]; hasErr {
		if _, hasDesc := out["ErrorDescription"]; hasDesc {
			t.Fatalf("%s %s: success body carries both Error and ErrorDescription: %v", method, path, out)
		}
	}
	if got := iowInt(t, out, "Code"); got != wantCode {
		t.Fatalf("%s %s: want Code %d, got %d (body %v)", method, path, wantCode, got, out)
	}
}

func iowOK(t testing.TB, c *client, method, path string, body any) J {
	t.Helper()
	status, out, hdr := iowCall(t, c, method, path, body)
	iowCheckEnvelope(t, method, path, status, hdr, out, 1000)
	return out
}

func iowMulti(t testing.TB, c *client, method, path string, body any) J {
	t.Helper()
	status, out, hdr := iowCall(t, c, method, path, body)
	iowCheckEnvelope(t, method, path, status, hdr, out, 1001)
	return out
}

func iowStr(t testing.TB, m J, key string) string {
	t.Helper()
	v, ok := m[key]
	if !ok || v == nil {
		t.Fatalf("missing required string field %q in %v", key, m)
	}
	s, ok := v.(string)
	if !ok {
		t.Fatalf("field %q: want JSON string, got %T (%v)", key, v, v)
	}
	return s
}

func iowNonEmptyStr(t testing.TB, m J, key string) string {
	t.Helper()
	s := iowStr(t, m, key)
	if s == "" {
		t.Fatalf("field %q: want non-empty string in %v", key, m)
	}
	return s
}

func iowNum(t testing.TB, m J, key string) float64 {
	t.Helper()
	v, ok := m[key]
	if !ok || v == nil {
		t.Fatalf("missing required numeric field %q in %v", key, m)
	}
	n, ok := v.(float64)
	if !ok {
		t.Fatalf("field %q: want JSON number, got %T (%v)", key, v, v)
	}
	return n
}

func iowInt(t testing.TB, m J, key string) int64 {
	t.Helper()
	n := iowNum(t, m, key)
	if math.Trunc(n) != n {
		t.Fatalf("field %q: want integer JSON number, got %v", key, n)
	}
	return int64(n)
}

func iowObj(t testing.TB, m J, key string) J {
	t.Helper()
	v, ok := m[key]
	if !ok || v == nil {
		t.Fatalf("missing required object field %q in %v", key, m)
	}
	o, ok := v.(J)
	if !ok {
		t.Fatalf("field %q: want JSON object, got %T (%v)", key, v, v)
	}
	return o
}

func iowArr(t testing.TB, m J, key string) []any {
	t.Helper()
	v, ok := m[key]
	if !ok || v == nil {
		t.Fatalf("missing required array field %q in %v", key, m)
	}
	a, ok := v.([]any)
	if !ok {
		t.Fatalf("field %q: want JSON array, got %T (%v)", key, v, v)
	}
	return a
}

// iowNotUUID checks that a link ID does not parse as a UUID
// (PDClient rejects UUID-shaped link IDs with InvalidLinkIdError).
func iowNotUUID(t testing.TB, id string) {
	t.Helper()
	if id == "" || iowUUIDRe.MatchString(id) {
		t.Fatalf("link ID %q must be non-empty and not UUID-formatted", id)
	}
}

func iowAbsURL(t testing.TB, raw string) {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		t.Fatalf("want absolute http(s) URL, got %q (err=%v)", raw, err)
	}
}

func iowSHA256B64(data []byte) string {
	sum := sha256.Sum256(data)
	return base64.StdEncoding.EncodeToString(sum[:])
}

func iowPrimaryAddress(t testing.TB, c *client) (addrID, addrKeyID, email string) {
	t.Helper()
	res := iowOK(t, c, "GET", "/addresses", nil)
	addrs := iowArr(t, res, "Addresses")
	if len(addrs) == 0 {
		t.Fatalf("no addresses returned: %v", res)
	}
	a, ok := addrs[0].(J)
	if !ok {
		t.Fatalf("address[0]: want object, got %T", addrs[0])
	}
	keys := iowArr(t, a, "Keys")
	if len(keys) == 0 {
		t.Fatalf("address has no keys: %v", a)
	}
	k, ok := keys[0].(J)
	if !ok {
		t.Fatalf("address key[0]: want object, got %T", keys[0])
	}
	return iowNonEmptyStr(t, a, "ID"), iowNonEmptyStr(t, k, "ID"), iowNonEmptyStr(t, a, "Email")
}

func iowMainShareID(t testing.TB, c *client) string {
	t.Helper()
	res := iowOK(t, c, "GET", "/drive/volumes", nil)
	vols := iowArr(t, res, "Volumes")
	if len(vols) == 0 {
		t.Fatalf("no volumes returned: %v", res)
	}
	v, ok := vols[0].(J)
	if !ok {
		t.Fatalf("volume[0]: want object, got %T", vols[0])
	}
	return iowNonEmptyStr(t, iowObj(t, v, "Share"), "ShareID")
}

// iowUploadBlock sends a block or thumbnail the way the Drive SDK Swift bridge
// does (docs/inventory/apple/writes.md, Appendix A.5): multipart/form-data with
// boundary -----------------------------<32 hex chars>, one part name="Block"
// filename="blob" Content-Type application/octet-stream, pm-storage-token, and
// the session headers attached by MetadataUpdaterAwareHttpCallExecutor.
func iowUploadBlock(t testing.TB, c *client, bareURL, token string, data []byte) (int, J) {
	t.Helper()
	buf := &bytes.Buffer{}
	mw := multipart.NewWriter(buf)
	if err := mw.SetBoundary("-----------------------------" + hex.EncodeToString(randBytes(16))); err != nil {
		t.Fatalf("set multipart boundary: %v", err)
	}
	fw, err := mw.CreateFormFile("Block", "blob")
	if err != nil {
		t.Fatalf("create multipart part: %v", err)
	}
	if _, err := fw.Write(data); err != nil {
		t.Fatalf("write block bytes: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}
	req, err := http.NewRequest("POST", bareURL, buf)
	if err != nil {
		t.Fatalf("build upload request %s: %v", bareURL, err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if token != "" {
		req.Header.Set("pm-storage-token", token)
	}
	req.Header.Set("x-pm-appversion", "ios-drive@3.1.0+1")
	req.Header.Set("x-pm-locale", "en_US")
	req.Header.Set("User-Agent", "ProtonDrive/3 (iOS 18.0; iPhone)")
	if c.uid != "" {
		req.Header.Set("x-pm-uid", c.uid)
		req.Header.Set("Authorization", "Bearer "+c.tok)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", bareURL, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("POST %s: read body: %v", bareURL, err)
	}
	out := J{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil && resp.StatusCode == http.StatusOK {
			t.Fatalf("POST %s: status 200 non-JSON body %q: %v", bareURL, string(raw), err)
		}
	}
	return resp.StatusCode, out
}

// iowDownloadBlockLegacy fetches Revision.Blocks[].URL the way iOS
// DownloadBlockEndpoint does (docs/inventory/apple.md #11;
// docs/inventory/apple/reads.md, GET {Block.URL}): bearer session headers
// only, and NO pm-storage-token header.
func iowDownloadBlockLegacy(t testing.TB, c *client, blockURL string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest("GET", blockURL, nil)
	if err != nil {
		t.Fatalf("build GET %s: %v", blockURL, err)
	}
	req.Header.Set("x-pm-appversion", "ios-drive@3.1.0+1")
	req.Header.Set("Accept", "application/vnd.protonmail.v1+json")
	req.Header.Set("Content-Type", "application/json;charset=utf-8")
	req.Header.Set("x-pm-uid", c.uid)
	req.Header.Set("Authorization", "Bearer "+c.tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", blockURL, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("GET %s: read body: %v", blockURL, err)
	}
	return resp.StatusCode, data
}

// iowCheckLink asserts every field that iOS Model/Link.swift marks required
// (docs/inventory/apple/writes.md, POST .../links/fetch_metadata;
// docs/inventory/apple/reads.md, Shared models: Link & RevisionShort).
func iowCheckLink(t testing.TB, link J) {
	t.Helper()
	iowNonEmptyStr(t, link, "VolumeID")
	iowNotUUID(t, iowNonEmptyStr(t, link, "LinkID"))
	typ := iowInt(t, link, "Type")
	if typ != 1 && typ != 2 && typ != 3 {
		t.Fatalf("Link.Type %d outside LinkType enum (1..3): %v", typ, link)
	}
	iowStr(t, link, "Name")
	iowStr(t, link, "Hash")
	state := iowInt(t, link, "State")
	if state < 0 || state > 3 {
		t.Fatalf("Link.State %d outside NodeState enum (0..3): %v", state, link)
	}
	iowInt(t, link, "Size")
	iowStr(t, link, "MIMEType")
	iowInt(t, link, "Attributes")
	iowInt(t, link, "Permissions")
	iowStr(t, link, "NodeKey")
	iowStr(t, link, "NodePassphrase")
	iowStr(t, link, "NodePassphraseSignature")
	iowStr(t, link, "SignatureEmail")
	iowNum(t, link, "CreateTime")
	iowNum(t, link, "ModifyTime")
	iowInt(t, link, "NbUrls")
	iowInt(t, link, "ActiveUrls")
	iowInt(t, link, "UrlsExpired")

	if link["FolderProperties"] != nil {
		fp := iowObj(t, link, "FolderProperties")
		iowStr(t, fp, "NodeHashKey")
	}
	if link["FileProperties"] != nil {
		fp := iowObj(t, link, "FileProperties")
		iowStr(t, fp, "ContentKeyPacket")
		if fp["ActiveRevision"] != nil {
			rev := iowObj(t, fp, "ActiveRevision")
			iowNonEmptyStr(t, rev, "ID")
			iowNum(t, rev, "CreateTime")
			iowInt(t, rev, "Size")
			rs := iowInt(t, rev, "State")
			if rs < 0 || rs > 3 {
				t.Fatalf("ActiveRevision.State %d outside NodeState enum (0..3): %v", rs, rev)
			}
			th := iowInt(t, rev, "Thumbnail")
			if th != 0 && th != 1 {
				t.Fatalf("ActiveRevision.Thumbnail must be integer 0 or 1, got %d: %v", th, rev)
			}
			if rev["Thumbnails"] != nil {
				for i, raw := range iowArr(t, rev, "Thumbnails") {
					tm, ok := raw.(J)
					if !ok {
						t.Fatalf("ActiveRevision.Thumbnails[%d]: want object, got %T", i, raw)
					}
					iowNonEmptyStr(t, tm, "ThumbnailID")
					iowInt(t, tm, "Type")
					iowNonEmptyStr(t, tm, "Hash")
					iowInt(t, tm, "Size")
				}
			}
		}
	}
}

func iowCreateStandardShare(t testing.TB, c *client, volumeID, addrID, rootLinkID string) string {
	t.Helper()
	res := iowOK(t, c, "POST", "/drive/volumes/"+volumeID+"/shares", J{
		"AddressID":                addrID,
		"Name":                     "New share",
		"RootLinkID":               rootLinkID,
		"ShareKey":                 "std-share-key",
		"SharePassphrase":          "std-share-pass",
		"SharePassphraseSignature": "std-share-sig",
		"PassphraseKeyPacket":      "std-pass-kp",
		"NameKeyPacket":            "std-name-kp",
	})
	return iowNonEmptyStr(t, iowObj(t, res, "Share"), "ID")
}

// iowCheckMultiResp validates the iOS MultipleLinkResponse / ResponseElement
// batch layout (docs/inventory/apple/writes.md, trash_multiple / delete_multiple).
func iowCheckMultiResp(t testing.TB, res J, wantIDs []string, wantOK map[string]bool) map[string]J {
	t.Helper()
	items := iowArr(t, res, "Responses")
	if len(items) != len(wantIDs) {
		t.Fatalf("Responses length: want %d, got %d (%v)", len(wantIDs), len(items), res)
	}
	byID := make(map[string]J, len(items))
	for i, raw := range items {
		elem, ok := raw.(J)
		if !ok {
			t.Fatalf("Responses[%d]: want JSON object, got %T (%v)", i, raw, raw)
		}
		id := iowNonEmptyStr(t, elem, "LinkID")
		if id != wantIDs[i] {
			t.Fatalf("Responses[%d].LinkID: want %q, got %q", i, wantIDs[i], id)
		}
		resp := iowObj(t, elem, "Response")
		apiCode := iowInt(t, resp, "Code")
		if wantOK[id] {
			if apiCode != 1000 {
				t.Fatalf("Responses[%d] (%s): want Code 1000, got %d (%v)", i, id, apiCode, resp)
			}
			if errVal, exists := resp["Error"]; exists && errVal != nil {
				t.Fatalf("Responses[%d] (%s): success item must not carry Error: %v", i, id, resp)
			}
		} else {
			if apiCode == 1000 {
				t.Fatalf("Responses[%d] (%s): want failure code, got 1000 (%v)", i, id, resp)
			}
			iowNonEmptyStr(t, resp, "Error")
		}
		byID[id] = resp
	}
	return byID
}

// TestIOSWrites_CreateVolume covers docs/inventory/apple/writes.md,
// "POST /drive/volumes" (NewVolumeEndpoint).
func TestIOSWrites_CreateVolume(t *testing.T) {
	c, _ := newAlice(t)
	addrID, addrKeyID, _ := iowPrimaryAddress(t, c)

	body := J{
		"AddressID":                 addrID,
		"AddressKeyID":              addrKeyID,
		"ShareKey":                  "ios-share-key",
		"SharePassphrase":           "ios-share-pass",
		"SharePassphraseSignature":  "ios-share-sig",
		"FolderName":                "enc:root",
		"FolderKey":                 "ios-root-key",
		"FolderPassphrase":          "ios-root-pass",
		"FolderPassphraseSignature": "ios-root-sig",
		"FolderHashKey":             "ios-root-hashkey",
	}
	res := iowOK(t, c, "POST", "/drive/volumes", body)
	vol := iowObj(t, res, "Volume")
	volID := iowNonEmptyStr(t, vol, "ID")
	share := iowObj(t, vol, "Share")
	shareID := iowNonEmptyStr(t, share, "ID")
	rootID := iowNonEmptyStr(t, share, "LinkID")
	iowNotUUID(t, rootID)

	// VolumeCreator relies on the server returning the uploaded root keys on next fetch.
	meta := iowOK(t, c, "POST", "/drive/shares/"+shareID+"/links/fetch_metadata", J{"LinkIDs": []string{rootID}})
	links := iowArr(t, meta, "Links")
	if len(links) != 1 {
		t.Fatalf("root link fetch_metadata: want 1 link, got %v", meta)
	}
	rootLink, ok := links[0].(J)
	if !ok {
		t.Fatalf("root link: want object, got %T", links[0])
	}
	iowCheckLink(t, rootLink)
	if iowStr(t, rootLink, "VolumeID") != volID ||
		iowStr(t, rootLink, "Name") != "enc:root" ||
		iowStr(t, rootLink, "NodeKey") != "ios-root-key" ||
		iowStr(t, rootLink, "NodePassphrase") != "ios-root-pass" ||
		iowStr(t, rootLink, "NodePassphraseSignature") != "ios-root-sig" ||
		iowStr(t, iowObj(t, rootLink, "FolderProperties"), "NodeHashKey") != "ios-root-hashkey" {
		t.Fatalf("root link did not preserve uploaded keys: %v", rootLink)
	}

	// Creating a second main volume is rejected with 2500.
	if status, dup, _ := iowCall(t, c, "POST", "/drive/volumes", body); status != http.StatusUnprocessableEntity || iowInt(t, dup, "Code") != 2500 {
		t.Fatalf("duplicate volume: want 422/2500, got %d %v", status, dup)
	}
}

// TestIOSWrites_CreateFolder covers docs/inventory/apple/writes.md,
// "POST /drive/shares/{shareID}/folders" (NewFolderEndpoint), and
// docs/inventory/apple.md #9 ("POST /drive/v2/volumes/{volumeID}/folders").
func TestIOSWrites_CreateFolder(t *testing.T) {
	c, v, root := setup(t)
	shareID := iowMainShareID(t, c)

	body := J{
		"ParentLinkID":            root,
		"Name":                    "enc:Documents",
		"Hash":                    "hash:documents",
		"NodeKey":                 "folder-node-key",
		"NodeHashKey":             "folder-hash-key",
		"NodePassphrase":          "folder-node-pass",
		"NodePassphraseSignature": "folder-pass-sig",
		"SignatureAddress":        "alice@example.test",
	}
	res := iowOK(t, c, "POST", "/drive/shares/"+shareID+"/folders", body)
	folderID := iowNonEmptyStr(t, iowObj(t, res, "Folder"), "ID")
	iowNotUUID(t, folderID)

	// SignatureAddress must populate SignatureEmail on the stored link.
	meta := iowOK(t, c, "POST", "/drive/shares/"+shareID+"/links/fetch_metadata", J{"LinkIDs": []string{folderID}})
	link, ok := iowArr(t, meta, "Links")[0].(J)
	if !ok {
		t.Fatalf("folder link: want object, got %T", meta)
	}
	iowCheckLink(t, link)
	if iowInt(t, link, "Type") != 1 || iowInt(t, link, "State") != 1 ||
		iowStr(t, link, "SignatureEmail") != "alice@example.test" ||
		iowStr(t, iowObj(t, link, "FolderProperties"), "NodeHashKey") != "folder-hash-key" {
		t.Fatalf("created folder metadata mismatch: %v", link)
	}

	// Name collision reports 2500 with Details.ConflictLinkID.
	status, conflict, _ := iowCall(t, c, "POST", "/drive/shares/"+shareID+"/folders", body)
	if status != http.StatusUnprocessableEntity || iowInt(t, conflict, "Code") != 2500 ||
		iowStr(t, iowObj(t, conflict, "Details"), "ConflictLinkID") != folderID {
		t.Fatalf("folder collision: want 422/2500 naming %s, got %d %v", folderID, status, conflict)
	}

	// SDK volume-scoped folder creation (when DriveiOSSDK* flags are enabled).
	sdkRes := iowOK(t, c, "POST", "/drive/v2/volumes/"+v+"/folders", J{
		"ParentLinkID":            root,
		"Name":                    "enc:SDKFolder",
		"Hash":                    "hash:sdk-folder",
		"NodeKey":                 "sdk-folder-key",
		"NodeHashKey":             "sdk-folder-hashkey",
		"NodePassphrase":          "sdk-folder-pass",
		"NodePassphraseSignature": "sdk-folder-sig",
		"SignatureEmail":          "alice@example.test",
	})
	iowNotUUID(t, iowNonEmptyStr(t, iowObj(t, sdkRes, "Folder"), "ID"))
}

// TestIOSWrites_CreateFileDraft covers docs/inventory/apple/writes.md,
// Appendix A.1 ("POST /drive/v2/volumes/{volumeID}/files").
func TestIOSWrites_CreateFileDraft(t *testing.T) {
	c, v, root := setup(t)
	ckp := base64.StdEncoding.EncodeToString(randBytes(96))
	const clientUID = "ios-sdk-client-1"

	draft := J{
		"ParentLinkID":              root,
		"Name":                      "enc:photo.heic",
		"Hash":                      "hash:photo.heic",
		"NodePassphrase":            "file-node-pass",
		"NodePassphraseSignature":   "file-pass-sig",
		"NodeKey":                   "file-node-key",
		"MIMEType":                  "image/heic",
		"ContentKeyPacket":          ckp,
		"ContentKeyPacketSignature": "file-ckp-sig",
		"ClientUID":                 clientUID,
		"IntendedUploadSize":        65536,
		"SignatureAddress":          "alice@example.test",
	}
	res := iowOK(t, c, "POST", "/drive/v2/volumes/"+v+"/files", draft)
	fileObj := iowObj(t, res, "File")
	linkID := iowNonEmptyStr(t, fileObj, "ID")
	revID := iowNonEmptyStr(t, fileObj, "RevisionID")
	iowNotUUID(t, linkID)

	// Uncommitted drafts must not appear in folder children.
	if got := c.children(v, root); len(got) != 0 {
		t.Fatalf("draft appeared in active folder children: %v", got)
	}

	// Duplicate draft returns 2500 with RevisionConflict Details for SDK recovery.
	status, conflict, _ := iowCall(t, c, "POST", "/drive/v2/volumes/"+v+"/files", draft)
	if status != http.StatusUnprocessableEntity || iowInt(t, conflict, "Code") != 2500 {
		t.Fatalf("draft conflict: want 422/2500, got %d %v", status, conflict)
	}
	details := iowObj(t, conflict, "Details")
	if iowStr(t, details, "ConflictLinkID") != linkID ||
		iowStr(t, details, "ConflictDraftRevisionID") != revID ||
		iowStr(t, details, "ConflictDraftClientUID") != clientUID ||
		details["ConflictRevisionID"] != nil {
		t.Fatalf("draft conflict Details mismatch: %v", details)
	}
}

// TestIOSWrites_CheckAvailableHashes covers docs/inventory/apple/writes.md,
// "POST /drive/shares/{shareID}/links/{folderID}/checkAvailableHashes" and
// docs/inventory/apple.md ("POST /drive/v2/volumes/{volumeID}/links/{linkID}/checkAvailableHashes").
func TestIOSWrites_CheckAvailableHashes(t *testing.T) {
	c, v, root := setup(t)
	shareID := iowMainShareID(t, c)

	c.folder(v, root, "taken-folder")
	c.draftFile(v, root, "taken-draft")

	req := J{"Hashes": []string{"hash:taken-folder", "hash:taken-draft", "hash:free-1", "hash:free-2"}}
	for _, path := range []string{
		"/drive/v2/volumes/" + v + "/links/" + root + "/checkAvailableHashes",
		"/drive/shares/" + shareID + "/links/" + root + "/checkAvailableHashes",
	} {
		res := iowOK(t, c, "POST", path, req)
		arr := iowArr(t, res, "AvailableHashes")
		if len(arr) != 2 {
			t.Fatalf("%s: want 2 available hashes, got %v", path, arr)
		}
		got := map[string]bool{}
		for i, raw := range arr {
			s, ok := raw.(string)
			if !ok {
				t.Fatalf("%s: AvailableHashes[%d]: want string, got %T", path, i, raw)
			}
			got[s] = true
		}
		if !got["hash:free-1"] || !got["hash:free-2"] {
			t.Fatalf("%s: unexpected AvailableHashes %v", path, arr)
		}
	}
}

// TestIOSWrites_Verification covers docs/inventory/apple/writes.md,
// Appendix A.3 ("GET /drive/v2/volumes/{volumeID}/links/{linkID}/revisions/{revisionID}/verification").
func TestIOSWrites_Verification(t *testing.T) {
	c, v, root := setup(t)
	ckpRaw := randBytes(96)
	ckpB64 := base64.StdEncoding.EncodeToString(ckpRaw)

	file := iowObj(t, iowOK(t, c, "POST", "/drive/v2/volumes/"+v+"/files", J{
		"ParentLinkID":              root,
		"Name":                      "enc:verify.bin",
		"Hash":                      "hash:verify.bin",
		"MIMEType":                  "application/octet-stream",
		"NodeKey":                   "k",
		"NodePassphrase":            "p",
		"NodePassphraseSignature":   "s",
		"ContentKeyPacket":          ckpB64,
		"ContentKeyPacketSignature": "cks",
		"SignatureAddress":          "alice@example.test",
	}), "File")
	linkID, revID := iowNonEmptyStr(t, file, "ID"), iowNonEmptyStr(t, file, "RevisionID")

	res := iowOK(t, c, "GET", "/drive/v2/volumes/"+v+"/links/"+linkID+"/revisions/"+revID+"/verification", nil)
	vcodeB64 := iowNonEmptyStr(t, res, "VerificationCode")
	gotCKP := iowNonEmptyStr(t, res, "ContentKeyPacket")
	if gotCKP != ckpB64 {
		t.Fatalf("ContentKeyPacket: want %q, got %q", ckpB64, gotCKP)
	}
	vcode, err := base64.StdEncoding.DecodeString(vcodeB64)
	if err != nil {
		t.Fatalf("VerificationCode base64 decode: %v", err)
	}
	if !bytes.Equal(vcode, ckpRaw[len(ckpRaw)-32:]) {
		t.Fatalf("VerificationCode does not match trailing 32 bytes of ContentKeyPacket")
	}
}

// TestIOSWrites_RequestBlockUpload covers docs/inventory/apple/writes.md,
// "POST /drive/blocks" (NewBlocksEndpoint) and Appendix A.4.
func TestIOSWrites_RequestBlockUpload(t *testing.T) {
	c, v, root := setup(t)
	shareID := iowMainShareID(t, c)
	addrID, _, _ := iowPrimaryAddress(t, c)
	linkID, revID, vcode := c.draftFile(v, root, "blocks.bin")

	block1 := randBytes(2048)
	thumb1 := randBytes(256)

	// SDK sends one request per block with ThumbnailList: [].
	resBlock := iowOK(t, c, "POST", "/drive/blocks", J{
		"AddressID":  addrID,
		"VolumeID":   v,
		"LinkID":     linkID,
		"RevisionID": revID,
		"BlockList": []J{{
			"Index":        1,
			"Size":         len(block1),
			"EncSignature": "enc:block1-sig",
			"Hash":         iowSHA256B64(block1),
			"Verifier":     J{"Token": xor32(vcode, block1)},
		}},
		"ThumbnailList": []J{},
	})
	upLinks := iowArr(t, resBlock, "UploadLinks")
	if len(upLinks) != 1 {
		t.Fatalf("block UploadLinks: want 1, got %v", resBlock)
	}
	if len(iowArr(t, resBlock, "ThumbnailLinks")) != 0 {
		t.Fatalf("block-only request returned unexpected ThumbnailLinks: %v", resBlock)
	}
	u0, ok := upLinks[0].(J)
	if !ok {
		t.Fatalf("UploadLinks[0]: want object, got %T", upLinks[0])
	}
	iowAbsURL(t, iowNonEmptyStr(t, u0, "BareURL"))
	iowAbsURL(t, iowNonEmptyStr(t, u0, "URL"))
	iowNonEmptyStr(t, u0, "Token")

	// SDK sends a separate request per thumbnail with BlockList: [].
	resThumb := iowOK(t, c, "POST", "/drive/blocks", J{
		"AddressID":  addrID,
		"VolumeID":   v,
		"LinkID":     linkID,
		"RevisionID": revID,
		"BlockList":  []J{},
		"ThumbnailList": []J{{
			"Size": len(thumb1),
			"Type": 1,
			"Hash": iowSHA256B64(thumb1),
		}},
	})
	if len(iowArr(t, resThumb, "UploadLinks")) != 0 {
		t.Fatalf("thumbnail-only request returned unexpected UploadLinks: %v", resThumb)
	}
	thLinks := iowArr(t, resThumb, "ThumbnailLinks")
	if len(thLinks) != 1 {
		t.Fatalf("ThumbnailLinks: want 1, got %v", resThumb)
	}
	t0, ok := thLinks[0].(J)
	if !ok {
		t.Fatalf("ThumbnailLinks[0]: want object, got %T", thLinks[0])
	}
	iowAbsURL(t, iowNonEmptyStr(t, t0, "BareURL"))
	iowAbsURL(t, iowNonEmptyStr(t, t0, "URL"))
	iowNonEmptyStr(t, t0, "Token")
	if iowInt(t, t0, "ThumbnailType") != 1 {
		t.Fatalf("ThumbnailLinks[0].ThumbnailType: want 1, got %v", t0)
	}

	// Legacy NewPhotoBlocksParameters uses ShareID instead of VolumeID.
	block2 := randBytes(512)
	resLegacy := iowOK(t, c, "POST", "/drive/blocks", J{
		"AddressID":  addrID,
		"ShareID":    shareID,
		"LinkID":     linkID,
		"RevisionID": revID,
		"BlockList": []J{{
			"Index":        2,
			"Size":         len(block2),
			"EncSignature": "enc:block2-sig",
			"Hash":         iowSHA256B64(block2),
			"Verifier":     J{"Token": xor32(vcode, block2)},
		}},
		"ThumbnailList": []J{{
			"Size": 128,
			"Type": 2,
			"Hash": iowSHA256B64(randBytes(128)),
		}},
	})
	if len(iowArr(t, resLegacy, "UploadLinks")) != 1 || len(iowArr(t, resLegacy, "ThumbnailLinks")) != 1 {
		t.Fatalf("legacy ShareID /drive/blocks: %v", resLegacy)
	}
}

// TestIOSWrites_UploadProtocolAndLegacyDownload runs the full Drive SDK upload
// protocol (docs/inventory/apple/writes.md, Appendix A.1-A.6) and then
// downloads each content block back through the legacy iOS path
// (docs/inventory/apple.md #11; docs/inventory/apple/reads.md,
// RevisionEndpoint & GET {Block.URL}): unique Revision.Blocks[].URL fetched
// with only Authorization and x-pm-uid and NO pm-storage-token header.
func TestIOSWrites_UploadProtocolAndLegacyDownload(t *testing.T) {
	c, v, root := setup(t)
	shareID := iowMainShareID(t, c)
	addrID, _, _ := iowPrimaryAddress(t, c)

	// Step 1: Create file draft.
	ckp := base64.StdEncoding.EncodeToString(randBytes(96))
	fileObj := iowObj(t, iowOK(t, c, "POST", "/drive/v2/volumes/"+v+"/files", J{
		"ParentLinkID":              root,
		"Name":                      "enc:movie.mov",
		"Hash":                      "hash:movie.mov",
		"NodePassphrase":            "node-pass",
		"NodePassphraseSignature":   "node-pass-sig",
		"NodeKey":                   "node-key",
		"MIMEType":                  "video/quicktime",
		"ContentKeyPacket":          ckp,
		"ContentKeyPacketSignature": "ckp-sig",
		"ClientUID":                 "ios-sdk-upload-1",
		"IntendedUploadSize":        4116,
		"SignatureAddress":          "alice@example.test",
	}), "File")
	linkID := iowNonEmptyStr(t, fileObj, "ID")
	revID := iowNonEmptyStr(t, fileObj, "RevisionID")

	// Step 3: Fetch verification input.
	ver := iowOK(t, c, "GET", "/drive/v2/volumes/"+v+"/links/"+linkID+"/revisions/"+revID+"/verification", nil)
	vcode, err := base64.StdEncoding.DecodeString(iowNonEmptyStr(t, ver, "VerificationCode"))
	if err != nil {
		t.Fatalf("decode VerificationCode: %v", err)
	}

	// Steps 4 & 5: Thumbnail first, then two content blocks (the second shorter
	// than 32 bytes to exercise zero-padded verifier tokens), one POST /drive/blocks each.
	thumb := randBytes(512)
	blocks := [][]byte{randBytes(4096), randBytes(20)}

	thRes := iowOK(t, c, "POST", "/drive/blocks", J{
		"AddressID":  addrID,
		"VolumeID":   v,
		"LinkID":     linkID,
		"RevisionID": revID,
		"BlockList":  []J{},
		"ThumbnailList": []J{{
			"Size": len(thumb),
			"Type": 1,
			"Hash": iowSHA256B64(thumb),
		}},
	})
	thLink := iowArr(t, thRes, "ThumbnailLinks")[0].(J)
	if status, upBody := iowUploadBlock(t, c, iowNonEmptyStr(t, thLink, "BareURL"), iowNonEmptyStr(t, thLink, "Token"), thumb); status != http.StatusOK || iowInt(t, upBody, "Code") != 1000 {
		t.Fatalf("thumbnail upload: want 200/1000, got %d %v", status, upBody)
	}

	for i, blk := range blocks {
		blkRes := iowOK(t, c, "POST", "/drive/blocks", J{
			"AddressID":  addrID,
			"VolumeID":   v,
			"LinkID":     linkID,
			"RevisionID": revID,
			"BlockList": []J{{
				"Index":        i + 1,
				"Size":         len(blk),
				"EncSignature": "enc:blk-sig",
				"Hash":         iowSHA256B64(blk),
				"Verifier":     J{"Token": xor32(vcode, blk)},
			}},
			"ThumbnailList": []J{},
		})
		upLink := iowArr(t, blkRes, "UploadLinks")[0].(J)
		status, upBody := iowUploadBlock(t, c, iowNonEmptyStr(t, upLink, "BareURL"), iowNonEmptyStr(t, upLink, "Token"), blk)
		if status != http.StatusOK || iowInt(t, upBody, "Code") != 1000 {
			t.Fatalf("block %d upload: want 200/1000, got %d %v", i+1, status, upBody)
		}
	}

	// Step 6: Commit revision.
	iowOK(t, c, "PUT", "/drive/v2/volumes/"+v+"/files/"+linkID+"/revisions/"+revID, J{
		"ManifestSignature": "manifest-sig",
		"SignatureAddress":  "alice@example.test",
		"ChecksumVerified":  true,
		"XAttr":             "enc:xattr",
	})

	// Download path: GET /drive/shares/{shareID}/files/{fileID}/revisions/{revisionID}?random=42
	revRes := iowOK(t, c, "GET", "/drive/shares/"+shareID+"/files/"+linkID+"/revisions/"+revID+"?random=42", nil)
	rev := iowObj(t, revRes, "Revision")
	if iowNonEmptyStr(t, rev, "ID") != revID {
		t.Fatalf("Revision.ID: want %s, got %v", revID, rev)
	}
	iowNum(t, rev, "CreateTime")
	wantSize := int64(len(blocks[0]) + len(blocks[1]) + len(thumb))
	if gotSize := iowInt(t, rev, "Size"); gotSize != wantSize {
		t.Fatalf("Revision.Size: want %d, got %d", wantSize, gotSize)
	}
	if iowInt(t, rev, "State") != 1 {
		t.Fatalf("Revision.State: want 1, got %v", rev["State"])
	}
	if iowInt(t, rev, "Thumbnail") != 1 {
		t.Fatalf("Revision.Thumbnail: want integer 1, got %v", rev["Thumbnail"])
	}
	if iowStr(t, rev, "ThumbnailHash") != iowSHA256B64(thumb) {
		t.Fatalf("Revision.ThumbnailHash mismatch: %v", rev["ThumbnailHash"])
	}

	gotBlocks := iowArr(t, rev, "Blocks")
	if len(gotBlocks) != len(blocks) {
		t.Fatalf("Revision.Blocks length: want %d, got %d", len(blocks), len(gotBlocks))
	}
	seenURLs := map[string]bool{}
	for i, raw := range gotBlocks {
		b, ok := raw.(J)
		if !ok {
			t.Fatalf("Blocks[%d]: want object, got %T", i, raw)
		}
		if idx := iowInt(t, b, "Index"); idx != int64(i+1) {
			t.Fatalf("Blocks[%d].Index: want %d, got %d", i, i+1, idx)
		}
		if h := iowNonEmptyStr(t, b, "Hash"); h != iowSHA256B64(blocks[i]) {
			t.Fatalf("Blocks[%d].Hash mismatch: want %s, got %s", i, iowSHA256B64(blocks[i]), h)
		}
		blockURL := iowNonEmptyStr(t, b, "URL")
		iowAbsURL(t, blockURL)
		if seenURLs[blockURL] {
			t.Fatalf("Revision.Blocks[].URL must be unique per block, duplicate %q", blockURL)
		}
		seenURLs[blockURL] = true

		// Legacy iOS DownloadBlockEndpoint sends only Authorization and x-pm-uid, no pm-storage-token.
		status, downloaded := iowDownloadBlockLegacy(t, c, blockURL)
		if status != http.StatusOK {
			t.Fatalf("GET Revision.Blocks[%d].URL (%s) without pm-storage-token: want HTTP 200, got %d", i, blockURL, status)
		}
		if !bytes.Equal(downloaded, blocks[i]) {
			t.Fatalf("downloaded block %d bytes differ (got %d bytes, want %d)", i+1, len(downloaded), len(blocks[i]))
		}
	}
}

// TestIOSWrites_BlockUploadExpiredAndUnknownToken covers
// docs/inventory/apple/writes.md, Appendix A.5, and docs/server-behavior.md 8.7:
// expired or unknown storage tokens answer HTTP 404, and re-requesting step 4
// yields a fresh token that succeeds.
func TestIOSWrites_BlockUploadExpiredAndUnknownToken(t *testing.T) {
	c, v, root := setup(t)
	addrID, _, _ := iowPrimaryAddress(t, c)
	linkID, revID, vcode := c.draftFile(v, root, "token-expiry.bin")
	block := randBytes(1024)

	// Open a second session for Alice so signing it out expires its storage tokens.
	sess2 := &client{t: t, base: c.base}
	if status, res := sess2.login("alice", "correct horse"); status != http.StatusOK {
		t.Fatalf("second session login: %d %v", status, res)
	}
	blockReq := J{
		"AddressID":  addrID,
		"VolumeID":   v,
		"LinkID":     linkID,
		"RevisionID": revID,
		"BlockList": []J{{
			"Index":        1,
			"Size":         len(block),
			"EncSignature": "enc:sig",
			"Hash":         iowSHA256B64(block),
			"Verifier":     J{"Token": xor32(vcode, block)},
		}},
		"ThumbnailList": []J{},
	}
	up := iowOK(t, sess2, "POST", "/drive/blocks", blockReq)
	u0 := iowArr(t, up, "UploadLinks")[0].(J)
	bareURL := iowNonEmptyStr(t, u0, "BareURL")
	tok := iowNonEmptyStr(t, u0, "Token")

	// Unknown token -> 404.
	if status, _ := iowUploadBlock(t, c, bareURL, "unknown-storage-token", block); status != http.StatusNotFound {
		t.Fatalf("upload with unknown token: want HTTP 404, got %d", status)
	}
	// Missing token -> 404.
	if status, _ := iowUploadBlock(t, c, bareURL, "", block); status != http.StatusNotFound {
		t.Fatalf("upload with empty token: want HTTP 404, got %d", status)
	}
	// Unknown block URL with a valid token for another block -> 404.
	if status, _ := iowUploadBlock(t, c, c.base+"/storage/blocks/no-such-block", tok, block); status != http.StatusNotFound {
		t.Fatalf("upload to unknown block URL: want HTTP 404, got %d", status)
	}

	// Ending the session that requested the token invalidates (expires) it -> 404.
	iowOK(t, sess2, "DELETE", "/auth/v4", nil)
	if status, _ := iowUploadBlock(t, c, bareURL, tok, block); status != http.StatusNotFound {
		t.Fatalf("upload with expired/revoked token: want HTTP 404, got %d", status)
	}

	// SDK recovers from 404 by re-requesting POST /drive/blocks for the same index.
	freshUp := iowOK(t, c, "POST", "/drive/blocks", blockReq)
	freshLink := iowArr(t, freshUp, "UploadLinks")[0].(J)
	freshURL := iowNonEmptyStr(t, freshLink, "BareURL")
	freshTok := iowNonEmptyStr(t, freshLink, "Token")

	// Wrong ciphertext fails block verification with 422 / 200501.
	bad := append([]byte(nil), block...)
	bad[0] ^= 0xff
	if status, body := iowUploadBlock(t, c, freshURL, freshTok, bad); status != http.StatusUnprocessableEntity || iowInt(t, body, "Code") != 200501 {
		t.Fatalf("bad verifier block upload: want 422/200501, got %d %v", status, body)
	}

	// Real bytes succeed and the revision commits.
	if status, body := iowUploadBlock(t, c, freshURL, freshTok, block); status != http.StatusOK || iowInt(t, body, "Code") != 1000 {
		t.Fatalf("recovery upload: want 200/1000, got %d %v", status, body)
	}
	iowOK(t, c, "PUT", "/drive/v2/volumes/"+v+"/files/"+linkID+"/revisions/"+revID, J{
		"ManifestSignature": "manifest-sig",
		"SignatureAddress":  "alice@example.test",
		"ChecksumVerified":  true,
		"XAttr":             "enc:xattr",
	})
}

// TestIOSWrites_CreateRevisionAndCommit covers docs/inventory/apple/writes.md,
// Appendix A.2 ("POST /drive/v2/volumes/{volumeID}/files/{linkID}/revisions")
// and Appendix A.6 ("PUT /drive/v2/volumes/{volumeID}/files/{linkID}/revisions/{revisionID}").
func TestIOSWrites_CreateRevisionAndCommit(t *testing.T) {
	c, v, root := setup(t)
	addrID, _, _ := iowPrimaryAddress(t, c)
	linkID, rev1, _ := c.smallFile(v, root, "report.pdf")

	const clientUID = "ios-sdk-rev-client"
	revPath := "/drive/v2/volumes/" + v + "/files/" + linkID + "/revisions"
	res := iowOK(t, c, "POST", revPath, J{
		"CurrentRevisionID":  rev1,
		"ClientUID":          clientUID,
		"IntendedUploadSize": 512,
	})
	rev2 := iowNonEmptyStr(t, iowObj(t, res, "Revision"), "ID")
	if rev2 == rev1 {
		t.Fatalf("new revision ID %q equals current revision ID", rev2)
	}

	// Second concurrent draft revision conflicts with 2500 + RevisionConflict Details.
	status, conflict, _ := iowCall(t, c, "POST", revPath, J{
		"CurrentRevisionID": rev1,
		"ClientUID":         clientUID,
	})
	if status != http.StatusUnprocessableEntity || iowInt(t, conflict, "Code") != 2500 {
		t.Fatalf("duplicate revision draft: want 422/2500, got %d %v", status, conflict)
	}
	details := iowObj(t, conflict, "Details")
	if iowStr(t, details, "ConflictDraftRevisionID") != rev2 || iowStr(t, details, "ConflictDraftClientUID") != clientUID {
		t.Fatalf("revision conflict Details: %v", details)
	}

	ver := iowOK(t, c, "GET", "/drive/v2/volumes/"+v+"/links/"+linkID+"/revisions/"+rev2+"/verification", nil)
	vcode, err := base64.StdEncoding.DecodeString(iowNonEmptyStr(t, ver, "VerificationCode"))
	if err != nil {
		t.Fatalf("decode VerificationCode: %v", err)
	}
	block := randBytes(512)
	up := iowOK(t, c, "POST", "/drive/blocks", J{
		"AddressID":  addrID,
		"VolumeID":   v,
		"LinkID":     linkID,
		"RevisionID": rev2,
		"BlockList": []J{{
			"Index":        1,
			"Size":         len(block),
			"EncSignature": "enc:rev2-sig",
			"Hash":         iowSHA256B64(block),
			"Verifier":     J{"Token": xor32(vcode, block)},
		}},
		"ThumbnailList": []J{},
	})
	commitBody := J{
		"ManifestSignature": "rev2-manifest",
		"SignatureAddress":  "alice@example.test",
		"ChecksumVerified":  true,
		"XAttr":             "enc:rev2-xattr",
	}

	// Commit before uploading the declared block is refused.
	if st, _, _ := iowCall(t, c, "PUT", revPath+"/"+rev2, commitBody); st != http.StatusUnprocessableEntity {
		t.Fatalf("commit with missing block: want 422, got %d", st)
	}

	u0 := iowArr(t, up, "UploadLinks")[0].(J)
	if st, body := iowUploadBlock(t, c, iowNonEmptyStr(t, u0, "BareURL"), iowNonEmptyStr(t, u0, "Token"), block); st != http.StatusOK || iowInt(t, body, "Code") != 1000 {
		t.Fatalf("rev2 block upload: %d %v", st, body)
	}
	iowOK(t, c, "PUT", revPath+"/"+rev2, commitBody)

	// Repeating commit on an already-active revision returns 422 with Code 2511.
	if st, again, _ := iowCall(t, c, "PUT", revPath+"/"+rev2, commitBody); st != http.StatusUnprocessableEntity || iowInt(t, again, "Code") != 2511 {
		t.Fatalf("repeated commit: want 422/2511, got %d %v", st, again)
	}
}

// TestIOSWrites_Thumbnails covers docs/inventory/apple/writes.md,
// "POST /drive/volumes/{volumeID}/thumbnails" (GetThumbnailsByIDEndpoint / SDK).
func TestIOSWrites_Thumbnails(t *testing.T) {
	c, v, root := setup(t)
	addrID, _, _ := iowPrimaryAddress(t, c)
	linkID, revID, vcode := c.draftFile(v, root, "thumb.jpg")

	thumb := randBytes(300)
	block := randBytes(512)

	thUp := iowOK(t, c, "POST", "/drive/blocks", J{
		"AddressID":  addrID,
		"VolumeID":   v,
		"LinkID":     linkID,
		"RevisionID": revID,
		"BlockList":  []J{},
		"ThumbnailList": []J{{
			"Size": len(thumb),
			"Type": 1,
			"Hash": iowSHA256B64(thumb),
		}},
	})
	tl := iowArr(t, thUp, "ThumbnailLinks")[0].(J)
	if st, body := iowUploadBlock(t, c, iowNonEmptyStr(t, tl, "BareURL"), iowNonEmptyStr(t, tl, "Token"), thumb); st != http.StatusOK || iowInt(t, body, "Code") != 1000 {
		t.Fatalf("thumbnail upload: %d %v", st, body)
	}

	blkUp := iowOK(t, c, "POST", "/drive/blocks", J{
		"AddressID":  addrID,
		"VolumeID":   v,
		"LinkID":     linkID,
		"RevisionID": revID,
		"BlockList": []J{{
			"Index":        1,
			"Size":         len(block),
			"EncSignature": "enc:sig",
			"Hash":         iowSHA256B64(block),
			"Verifier":     J{"Token": xor32(vcode, block)},
		}},
		"ThumbnailList": []J{},
	})
	bl := iowArr(t, blkUp, "UploadLinks")[0].(J)
	if st, body := iowUploadBlock(t, c, iowNonEmptyStr(t, bl, "BareURL"), iowNonEmptyStr(t, bl, "Token"), block); st != http.StatusOK || iowInt(t, body, "Code") != 1000 {
		t.Fatalf("block upload: %d %v", st, body)
	}
	iowOK(t, c, "PUT", "/drive/v2/volumes/"+v+"/files/"+linkID+"/revisions/"+revID, J{
		"ManifestSignature": "manifest-sig",
		"SignatureAddress":  "alice@example.test",
		"ChecksumVerified":  true,
	})

	meta := iowOK(t, c, "POST", "/drive/volumes/"+v+"/links/fetch_metadata", J{"LinkIDs": []string{linkID}})
	link := iowArr(t, meta, "Links")[0].(J)
	active := iowObj(t, iowObj(t, link, "FileProperties"), "ActiveRevision")
	thumbs := iowArr(t, active, "Thumbnails")
	if len(thumbs) != 1 {
		t.Fatalf("ActiveRevision.Thumbnails: want 1, got %v", active)
	}
	tm := thumbs[0].(J)
	thumbID := iowNonEmptyStr(t, tm, "ThumbnailID")
	if iowInt(t, tm, "Type") != 1 || iowStr(t, tm, "Hash") != iowSHA256B64(thumb) || iowInt(t, tm, "Size") != int64(len(thumb)) {
		t.Fatalf("thumbnail metadata mismatch: %v", tm)
	}

	res := iowOK(t, c, "POST", "/drive/volumes/"+v+"/thumbnails", J{"ThumbnailIDs": []string{thumbID}})
	infoList := iowArr(t, res, "Thumbnails")
	if len(infoList) != 1 {
		t.Fatalf("POST /drive/volumes/{v}/thumbnails: want 1 item, got %v", res)
	}
	info, ok := infoList[0].(J)
	if !ok {
		t.Fatalf("Thumbnails[0]: want object, got %T", infoList[0])
	}
	if iowNonEmptyStr(t, info, "ThumbnailID") != thumbID {
		t.Fatalf("ThumbnailID mismatch: %v", info)
	}
	bareURL := iowNonEmptyStr(t, info, "BareURL")
	iowAbsURL(t, bareURL)
	tok := iowNonEmptyStr(t, info, "Token")

	st, gotBytes := c.storage("GET", bareURL, tok, nil)
	if st != http.StatusOK || !bytes.Equal(gotBytes, thumb) {
		t.Fatalf("thumbnail download: status %d len %d (want %d)", st, len(gotBytes), len(thumb))
	}
}

// TestIOSWrites_CreateShare covers docs/inventory/apple/writes.md,
// "POST /drive/volumes/{volumeID}/shares" (NewShareEndpoint).
func TestIOSWrites_CreateShare(t *testing.T) {
	c, v, root := setup(t)
	addrID, _, _ := iowPrimaryAddress(t, c)
	folderID := c.folder(v, root, "shared-folder")

	body := J{
		"AddressID":                addrID,
		"Name":                     "New share",
		"RootLinkID":               folderID,
		"ShareKey":                 "share-key-armored",
		"SharePassphrase":          "share-pass-armored",
		"SharePassphraseSignature": "share-pass-sig",
		"PassphraseKeyPacket":      "cGFzc3BocmFzZS1rcA==",
		"NameKeyPacket":            "bmFtZS1rcA==",
	}
	res := iowOK(t, c, "POST", "/drive/volumes/"+v+"/shares", body)
	iowNonEmptyStr(t, iowObj(t, res, "Share"), "ID")

	// Creating a second standard share for the same node returns 422 / 2500.
	if st, dup, _ := iowCall(t, c, "POST", "/drive/volumes/"+v+"/shares", body); st != http.StatusUnprocessableEntity || iowInt(t, dup, "Code") != 2500 {
		t.Fatalf("duplicate share: want 422/2500, got %d %v", st, dup)
	}
}

// TestIOSWrites_CreateShareURL covers docs/inventory/apple/writes.md,
// "POST /drive/shares/{shareID}/urls" (NewShareURLEndpoint), and
// docs/inventory/apple/reads.md ("GET /auth/modulus" & ShareURLMeta).
func TestIOSWrites_CreateShareURL(t *testing.T) {
	c, v, root := setup(t)
	addrID, _, email := iowPrimaryAddress(t, c)
	folderID := c.folder(v, root, "public-folder")
	shareID := iowCreateStandardShare(t, c, v, addrID, folderID)

	// iOS ShareSRPEndpoint fetches the SRP modulus from unversioned /auth/modulus.
	mod := iowOK(t, c, "GET", "/auth/modulus", nil)
	modStr := iowNonEmptyStr(t, mod, "Modulus")
	modID := iowNonEmptyStr(t, mod, "ModulusID")

	salt := randBytes(10)
	vauth, err := srp.NewAuthForVerifier([]byte("AbCd1234EfGh"), modStr, salt)
	if err != nil {
		t.Fatalf("NewAuthForVerifier: %v", err)
	}
	verifier, err := vauth.GenerateVerifier(2048)
	if err != nil {
		t.Fatalf("GenerateVerifier: %v", err)
	}
	urlSaltB64 := base64.StdEncoding.EncodeToString(salt)
	verifierB64 := base64.StdEncoding.EncodeToString(verifier)

	// iOS omits ExpirationTime, ExpirationDuration, and Name when nil.
	res := iowOK(t, c, "POST", "/drive/shares/"+shareID+"/urls", J{
		"MaxAccesses":              0,
		"CreatorEmail":             email,
		"Permissions":              4,
		"UrlPasswordSalt":          urlSaltB64,
		"SharePasswordSalt":        "c2hhcmUtc2FsdA==",
		"SRPVerifier":              verifierB64,
		"SRPModulusID":             modID,
		"Flags":                    2,
		"SharePassphraseKeyPacket": "kp:share-passphrase",
		"Password":                 "enc:AbCd1234EfGh",
	})
	su := iowObj(t, res, "ShareURL")

	// Assert all 16 required fields of ShareURLMeta with exact JSON types.
	iowNonEmptyStr(t, su, "Token")
	iowNonEmptyStr(t, su, "ShareURLID")
	if iowStr(t, su, "ShareID") != shareID {
		t.Fatalf("ShareURL.ShareID: want %s, got %v", shareID, su["ShareID"])
	}
	if iowInt(t, su, "MaxAccesses") != 0 || iowInt(t, su, "NumAccesses") != 0 {
		t.Fatalf("ShareURL access counts: %v", su)
	}
	if iowStr(t, su, "CreatorEmail") != email {
		t.Fatalf("ShareURL.CreatorEmail: want %s, got %v", email, su["CreatorEmail"])
	}
	if iowInt(t, su, "Permissions") != 4 {
		t.Fatalf("ShareURL.Permissions: want 4, got %v", su["Permissions"])
	}
	iowNum(t, su, "CreateTime")
	flags := iowInt(t, su, "Flags")
	if flags < 0 || flags > 3 || flags != 2 {
		t.Fatalf("ShareURL.Flags: want 2 in 0..3, got %d", flags)
	}
	if iowStr(t, su, "UrlPasswordSalt") != urlSaltB64 ||
		iowStr(t, su, "SharePasswordSalt") != "c2hhcmUtc2FsdA==" ||
		iowStr(t, su, "SRPVerifier") != verifierB64 ||
		iowStr(t, su, "SRPModulusID") != modID ||
		iowStr(t, su, "Password") != "enc:AbCd1234EfGh" ||
		iowStr(t, su, "SharePassphraseKeyPacket") != "kp:share-passphrase" {
		t.Fatalf("ShareURL echoed fields mismatch: %v", su)
	}
	iowAbsURL(t, iowNonEmptyStr(t, su, "PublicUrl"))
}

// TestIOSWrites_TrashMultiple covers docs/inventory/apple/writes.md,
// "POST /drive/shares/{shareID}/folders/{parentLinkID}/trash_multiple"
// (TrashLinkEndpoint) and "POST /drive/v2/volumes/{volumeID}/trash_multiple"
// (TrashVolumeLinkEndpoint).
func TestIOSWrites_TrashMultiple(t *testing.T) {
	c, v, root := setup(t)
	shareID := iowMainShareID(t, c)
	f1 := c.folder(v, root, "trash-share")
	f2 := c.folder(v, root, "trash-volume")

	// Share-based trash: success carries no Error; missing item returns per-item 2501 + Error.
	resShare := iowMulti(t, c, "POST", "/drive/shares/"+shareID+"/folders/"+root+"/trash_multiple", J{
		"LinkIDs": []string{f1, "missing-link-1"},
	})
	byShare := iowCheckMultiResp(t, resShare, []string{f1, "missing-link-1"}, map[string]bool{f1: true})
	if iowInt(t, byShare["missing-link-1"], "Code") != 2501 {
		t.Fatalf("missing trash item: want Code 2501, got %v", byShare["missing-link-1"])
	}

	// Volume-based trash uses the same MultipleLinkResponse shape.
	resVol := iowMulti(t, c, "POST", "/drive/v2/volumes/"+v+"/trash_multiple", J{
		"LinkIDs": []string{f2, "missing-link-2"},
	})
	byVol := iowCheckMultiResp(t, resVol, []string{f2, "missing-link-2"}, map[string]bool{f2: true})
	if iowInt(t, byVol["missing-link-2"], "Code") != 2501 {
		t.Fatalf("missing volume trash item: want Code 2501, got %v", byVol["missing-link-2"])
	}
}

// TestIOSWrites_DeleteMultipleTrashed covers docs/inventory/apple/writes.md,
// "POST /drive/shares/{shareID}/trash/delete_multiple" (DeleteLinkEndpoint) and
// "POST /drive/v2/volumes/{volumeID}/trash/delete_multiple" (DeleteMultipleEndpoint).
func TestIOSWrites_DeleteMultipleTrashed(t *testing.T) {
	c, v, root := setup(t)
	shareID := iowMainShareID(t, c)
	f1 := c.folder(v, root, "del-share")
	f2 := c.folder(v, root, "del-vol")
	active := c.folder(v, root, "still-active")

	iowMulti(t, c, "POST", "/drive/v2/volumes/"+v+"/trash_multiple", J{"LinkIDs": []string{f1, f2}})

	// Share-based permanent delete: trashed f1 succeeds, non-trashed active fails per-item.
	resShare := iowMulti(t, c, "POST", "/drive/shares/"+shareID+"/trash/delete_multiple", J{
		"LinkIDs": []string{f1, active},
	})
	iowCheckMultiResp(t, resShare, []string{f1, active}, map[string]bool{f1: true})

	// Volume-based permanent delete.
	resVol := iowMulti(t, c, "POST", "/drive/v2/volumes/"+v+"/trash/delete_multiple", J{
		"LinkIDs": []string{f2},
	})
	iowCheckMultiResp(t, resVol, []string{f2}, map[string]bool{f2: true})

	// Deleted links disappear from fetch_metadata while the active link stays.
	meta := iowOK(t, c, "POST", "/drive/volumes/"+v+"/links/fetch_metadata", J{"LinkIDs": []string{f1, f2, active}})
	links := iowArr(t, meta, "Links")
	if len(links) != 1 || iowStr(t, links[0].(J), "LinkID") != active {
		t.Fatalf("remaining links after delete_multiple: %v", links)
	}
}

// TestIOSWrites_DeleteMultipleDrafts covers docs/inventory/apple/writes.md,
// "POST /drive/shares/{shareID}/folders/{folderID}/delete_multiple"
// (DeleteLinkInFolderEndpoint) and Appendix A.1 ("POST /drive/v2/volumes/{volumeID}/delete_multiple").
func TestIOSWrites_DeleteMultipleDrafts(t *testing.T) {
	c, v, root := setup(t)
	shareID := iowMainShareID(t, c)
	d1, _, _ := c.draftFile(v, root, "draft-share")
	d2, _, _ := c.draftFile(v, root, "draft-vol")

	resShare := iowMulti(t, c, "POST", "/drive/shares/"+shareID+"/folders/"+root+"/delete_multiple", J{
		"LinkIDs": []string{d1},
	})
	iowCheckMultiResp(t, resShare, []string{d1}, map[string]bool{d1: true})

	resVol := iowMulti(t, c, "POST", "/drive/v2/volumes/"+v+"/delete_multiple", J{
		"LinkIDs": []string{d2},
	})
	iowCheckMultiResp(t, resVol, []string{d2}, map[string]bool{d2: true})

	// Deleting drafts immediately frees their name hashes.
	av := iowArr(t, iowOK(t, c, "POST", "/drive/v2/volumes/"+v+"/links/"+root+"/checkAvailableHashes", J{
		"Hashes": []string{"hash:draft-share", "hash:draft-vol"},
	}), "AvailableHashes")
	if len(av) != 2 {
		t.Fatalf("draft hashes not freed after delete_multiple: %v", av)
	}
}

// TestIOSWrites_FetchMetadata covers docs/inventory/apple/writes.md,
// "POST /drive/shares/{shareID}/links/fetch_metadata" (LinksMetadataEndpoint)
// and "POST /drive/volumes/{volumeID}/links/fetch_metadata"
// (LinksMetadataByVolumeEndpoint).
func TestIOSWrites_FetchMetadata(t *testing.T) {
	c, v, root := setup(t)
	shareID := iowMainShareID(t, c)
	folderID := c.folder(v, root, "meta-folder")
	fileID, _, _ := c.smallFile(v, root, "meta-file.txt")

	req := J{"LinkIDs": []string{folderID, fileID, "nonexistent-link"}}

	// Share-scoped route requires both Links and Parents arrays and omits unknown IDs.
	resShare := iowOK(t, c, "POST", "/drive/shares/"+shareID+"/links/fetch_metadata", req)
	iowArr(t, resShare, "Parents")
	shareLinks := iowArr(t, resShare, "Links")
	if len(shareLinks) != 2 {
		t.Fatalf("share fetch_metadata: want 2 links, got %v", resShare)
	}
	foundFolder, foundFile := false, false
	for i, raw := range shareLinks {
		link, ok := raw.(J)
		if !ok {
			t.Fatalf("Links[%d]: want object, got %T", i, raw)
		}
		iowCheckLink(t, link)
		switch iowStr(t, link, "LinkID") {
		case folderID:
			foundFolder = true
			if iowInt(t, link, "Type") != 1 || link["FolderProperties"] == nil {
				t.Fatalf("folder link missing FolderProperties: %v", link)
			}
		case fileID:
			foundFile = true
			fp := iowObj(t, link, "FileProperties")
			ar := iowObj(t, fp, "ActiveRevision")
			if iowInt(t, link, "Type") != 2 || iowInt(t, ar, "Thumbnail") != 1 {
				t.Fatalf("file link missing ActiveRevision/Thumbnail int: %v", link)
			}
		}
	}
	if !foundFolder || !foundFile {
		t.Fatalf("share fetch_metadata missed expected links: folder=%v file=%v", foundFolder, foundFile)
	}

	// Volume-scoped route returns Links with full iOS Link fields (including VolumeID).
	resVol := iowOK(t, c, "POST", "/drive/volumes/"+v+"/links/fetch_metadata", req)
	volLinks := iowArr(t, resVol, "Links")
	if len(volLinks) != 2 {
		t.Fatalf("volume fetch_metadata: want 2 links, got %v", resVol)
	}
	for i, raw := range volLinks {
		link, ok := raw.(J)
		if !ok {
			t.Fatalf("volume Links[%d]: want object, got %T", i, raw)
		}
		iowCheckLink(t, link)
	}
}

// TestIOSWrites_CopyLink covers docs/inventory/apple/writes.md,
// "POST /drive/volumes/{volumeID}/links/{linkID}/copy" (CopyLinkToVolumeEndpoint).
func TestIOSWrites_CopyLink(t *testing.T) {
	c, _, regular, pv, photoRoot := photosSetup(t)
	my := iowOK(t, c, "GET", "/drive/v2/shares/my-files", nil)
	regRoot := iowNonEmptyStr(t, iowObj(t, iowObj(t, my, "Link"), "Link"), "LinkID")
	srcID, _, _ := c.smallFile(regular, regRoot, "img.jpg")

	// CopyPhotosInteractor sends Photos and omits NodePassphraseSignature and SignatureEmail.
	res := iowOK(t, c, "POST", "/drive/volumes/"+regular+"/links/"+srcID+"/copy", J{
		"Name":               "enc:copied-img.jpg",
		"NodePassphrase":     "reencrypted-pass",
		"Hash":               "hash:copied-img.jpg",
		"TargetVolumeID":     pv,
		"TargetParentLinkID": photoRoot,
		"NameSignatureEmail": "alice@example.test",
		"Photos": J{
			"ContentHash":   "ch:copied-img",
			"RelatedPhotos": []J{},
		},
	})
	copiedID := iowNonEmptyStr(t, res, "LinkID")
	iowNotUUID(t, copiedID)
	if copiedID == srcID {
		t.Fatalf("copied LinkID %q equals source LinkID", copiedID)
	}

	meta := iowOK(t, c, "POST", "/drive/volumes/"+pv+"/links/fetch_metadata", J{"LinkIDs": []string{copiedID}})
	links := iowArr(t, meta, "Links")
	if len(links) != 1 {
		t.Fatalf("copied link not found in target volume: %v", meta)
	}
	link := links[0].(J)
	iowCheckLink(t, link)
	if iowStr(t, link, "VolumeID") != pv ||
		iowStr(t, link, "ParentLinkID") != photoRoot ||
		iowStr(t, link, "Name") != "enc:copied-img.jpg" ||
		iowStr(t, link, "Hash") != "hash:copied-img.jpg" {
		t.Fatalf("copied link metadata mismatch: %v", link)
	}
}

// TestIOSWrites_InvitationsAndResend covers docs/inventory/apple/writes.md,
// "POST /drive/v2/shares/{shareID}/invitations" (InviteProtonUserEndpoint) and
// "POST /drive/v2/shares/{shareID}/invitations/{invitationID}/sendemail"
// (ResendInvitationEmailEndpoint).
func TestIOSWrites_InvitationsAndResend(t *testing.T) {
	alice, _ := twoUsers(t)
	v, root := alice.bootstrap()
	addrID, _, email := iowPrimaryAddress(t, alice)
	folderID := alice.folder(v, root, "invite-folder")
	shareID := iowCreateStandardShare(t, alice, v, addrID, folderID)

	body := J{
		"EmailDetails": J{
			"ItemName": "invite-folder",
			"Message":  "Here is the folder",
		},
		"Invitation": J{
			"InviteeEmail":       "bob@example.test",
			"InviterEmail":       email,
			"KeyPacket":          "a2V5LXBhY2tldA==",
			"KeyPacketSignature": "a2V5LXBhY2tldC1zaWc=",
			"Permissions":        6,
		},
	}
	res := iowOK(t, alice, "POST", "/drive/v2/shares/"+shareID+"/invitations", body)
	inv := iowObj(t, res, "Invitation")
	invID := iowNonEmptyStr(t, inv, "InvitationID")
	if iowStr(t, inv, "InviterEmail") != email ||
		iowStr(t, inv, "InviteeEmail") != "bob@example.test" ||
		iowInt(t, inv, "Permissions") != 6 ||
		iowStr(t, inv, "KeyPacket") != "a2V5LXBhY2tldA==" ||
		iowStr(t, inv, "KeyPacketSignature") != "a2V5LXBhY2tldC1zaWc=" {
		t.Fatalf("Invitation fields mismatch: %v", inv)
	}
	iowNum(t, inv, "CreateTime")

	// Duplicate invite returns 422 / 2500 (InvitationErrors.alreadyInvited).
	if st, dup, _ := iowCall(t, alice, "POST", "/drive/v2/shares/"+shareID+"/invitations", body); st != http.StatusUnprocessableEntity || iowInt(t, dup, "Code") != 2500 {
		t.Fatalf("duplicate invitation: want 422/2500, got %d %v", st, dup)
	}

	// Resend invitation sends no body.
	iowOK(t, alice, "POST", "/drive/v2/shares/"+shareID+"/invitations/"+invID+"/sendemail", nil)
}

// TestIOSWrites_ExternalInvitationsAndResend covers docs/inventory/apple/writes.md,
// "POST /drive/v2/shares/{shareID}/external-invitations" (InviteExternalUserEndpoint)
// and "POST /drive/v2/shares/{shareID}/external-invitations/{invitationID}/sendemail"
// (ResendExternalInvitationEmailEndpoint).
func TestIOSWrites_ExternalInvitationsAndResend(t *testing.T) {
	c, v, root := setup(t)
	addrID, _, email := iowPrimaryAddress(t, c)
	folderID := c.folder(v, root, "ext-invite-folder")
	shareID := iowCreateStandardShare(t, c, v, addrID, folderID)

	body := J{
		"ExternalInvitation": J{
			"InviterAddressID":            addrID,
			"InviteeEmail":                "guest@outside.test",
			"Permissions":                 4,
			"ExternalInvitationSignature": "ZXh0LWludml0ZS1zaWc=",
		},
		"EmailDetails": J{
			"ItemName": "ext-invite-folder",
			"Message":  "Shared externally",
		},
	}
	res := iowOK(t, c, "POST", "/drive/v2/shares/"+shareID+"/external-invitations", body)
	ext := iowObj(t, res, "ExternalInvitation")
	extID := iowNonEmptyStr(t, ext, "ExternalInvitationID")
	iowNum(t, ext, "CreateTime")
	if iowStr(t, ext, "ExternalInvitationSignature") != "ZXh0LWludml0ZS1zaWc=" ||
		iowStr(t, ext, "InviteeEmail") != "guest@outside.test" ||
		iowStr(t, ext, "InviterEmail") != email ||
		iowInt(t, ext, "Permissions") != 4 {
		t.Fatalf("ExternalInvitation fields mismatch: %v", ext)
	}
	state := iowInt(t, ext, "State")
	if state != 1 && state != 2 {
		t.Fatalf("ExternalInvitation.State %d outside ExternalInviteState (1..2): %v", state, ext)
	}
	if state != 1 {
		t.Fatalf("ExternalInvitation.State for non-registered email: want 1 (pending), got %d", state)
	}

	// Duplicate external invite returns 422 / 2500.
	if st, dup, _ := iowCall(t, c, "POST", "/drive/v2/shares/"+shareID+"/external-invitations", body); st != http.StatusUnprocessableEntity || iowInt(t, dup, "Code") != 2500 {
		t.Fatalf("duplicate external invitation: want 422/2500, got %d %v", st, dup)
	}

	// Resend external invitation sends no body.
	iowOK(t, c, "POST", "/drive/v2/shares/"+shareID+"/external-invitations/"+extID+"/sendemail", nil)
}

// TestIOSWrites_CreateDocument covers docs/inventory/apple/writes.md,
// "POST /drive/shares/{shareID}/documents" (NewProtonFileEndpoint), and
// docs/inventory/apple/reads.md (Shared models: DocumentProperties).
func TestIOSWrites_CreateDocument(t *testing.T) {
	c, v, root := setup(t)
	shareID := iowMainShareID(t, c)

	res := iowOK(t, c, "POST", "/drive/shares/"+shareID+"/documents", J{
		"Name":                      "enc:Untitled.protondoc",
		"Hash":                      "hash:untitled.protondoc",
		"ParentLinkID":              root,
		"NodeKey":                   "doc-node-key",
		"NodePassphrase":            "doc-node-pass",
		"NodePassphraseSignature":   "doc-pass-sig",
		"SignatureAddress":          "alice@example.test",
		"ContentKeyPacket":          base64.StdEncoding.EncodeToString(randBytes(96)),
		"ContentKeyPacketSignature": "doc-ckp-sig",
		"ManifestSignature":         "doc-manifest-sig",
		"DocumentType":              1,
	})
	doc := iowObj(t, res, "Document")
	if iowNonEmptyStr(t, doc, "VolumeID") != v {
		t.Fatalf("Document.VolumeID: want %s, got %v", v, doc)
	}
	docLinkID := iowNonEmptyStr(t, doc, "LinkID")
	iowNotUUID(t, docLinkID)
	iowNonEmptyStr(t, doc, "RevisionID")

	// NewProtonFileInteractor immediately calls fetch_metadata and expects a file link
	// with DocumentProperties populated.
	meta := iowOK(t, c, "POST", "/drive/shares/"+shareID+"/links/fetch_metadata", J{"LinkIDs": []string{docLinkID}})
	links := iowArr(t, meta, "Links")
	if len(links) != 1 {
		t.Fatalf("fetch_metadata after document creation: want 1 link, got %v", meta)
	}
	link := links[0].(J)
	iowCheckLink(t, link)
	if iowInt(t, link, "Type") != 2 || iowInt(t, link, "State") != 1 || iowStr(t, link, "MIMEType") != "application/vnd.proton.doc" {
		t.Fatalf("document link fields mismatch: %v", link)
	}
	docProps := iowObj(t, link, "DocumentProperties")
	iowInt(t, docProps, "Size")
}

// TestIOSWrites_Telemetry covers docs/inventory/apple/writes.md,
// "POST /data/v1/stats/multiple" (TelemetryEndpoint), and
// docs/inventory/apple.md #1 (/api prefix in Environment.custom).
func TestIOSWrites_Telemetry(t *testing.T) {
	c, _, _ := setup(t)
	body := J{
		"EventInfo": []J{{
			"MeasurementGroup": "drive.any.photos",
			"Event":            "upload.done",
			"Values":           J{"size": 1024.5, "duration": 2.0},
			"Dimensions":       J{"status": "success", "network": "wifi"},
		}},
	}
	for _, path := range []string{"/data/v1/stats/multiple", "/api/data/v1/stats/multiple"} {
		iowOK(t, c, "POST", path, body)
	}
}

// TestIOSWrites_BugReport covers docs/inventory/apple/writes.md,
// "POST /core/v4/reports/bug" (ReportsBugsEndpoint): ProtonCore performUpload
// sends multipart/form-data with 9 text parts and file attachments, not JSON.
func TestIOSWrites_BugReport(t *testing.T) {
	c, _, _ := setup(t)

	send := func(path string) {
		t.Helper()
		buf := &bytes.Buffer{}
		mw := multipart.NewWriter(buf)
		fields := map[string]string{
			"OS":            "iOS",
			"OSVersion":     "18.0",
			"Client":        "iOS Drive",
			"ClientVersion": "ios-drive@3.1.0+1",
			"ClientType":    "2",
			"Title":         "Upload issue",
			"Description":   "Upload stopped while switching networks.",
			"Username":      "alice",
			"Email":         "alice@example.test",
		}
		for k, val := range fields {
			if err := mw.WriteField(k, val); err != nil {
				t.Fatalf("write field %s: %v", k, err)
			}
		}
		fw, err := mw.CreateFormFile("drive.log", "drive.log")
		if err != nil {
			t.Fatalf("create attachment part: %v", err)
		}
		if _, err := fw.Write([]byte("2026-01-01T00:00:00Z info upload started\n")); err != nil {
			t.Fatalf("write attachment: %v", err)
		}
		if err := mw.Close(); err != nil {
			t.Fatalf("close multipart: %v", err)
		}

		req, err := http.NewRequest("POST", c.base+path, buf)
		if err != nil {
			t.Fatalf("build request %s: %v", path, err)
		}
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.Header.Set("x-pm-uid", c.uid)
		req.Header.Set("Authorization", "Bearer "+c.tok)

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("POST %s: read body: %v", path, err)
		}
		out := J{}
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("POST %s: status %d non-JSON body %q: %v", path, resp.StatusCode, string(raw), err)
		}
		iowCheckEnvelope(t, "POST", path, resp.StatusCode, resp.Header, out, 1000)
		if errVal, exists := out["Error"]; exists && errVal != nil {
			t.Fatalf("POST %s: bug report success body carried Error: %v", path, out)
		}
	}

	send("/core/v4/reports/bug")
	send("/api/core/v4/reports/bug")
}
