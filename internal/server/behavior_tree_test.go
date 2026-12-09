package server_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
)

// callRaw sends a request with an optional raw body and extra headers and
// returns the HTTP status, response headers and raw body bytes.
func (c *client) callRaw(method, path string, body []byte, headers map[string]string) (int, http.Header, []byte) {
	c.t.Helper()
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, c.base+path, rd)
	if err != nil {
		c.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if c.uid != "" {
		req.Header.Set("x-pm-uid", c.uid)
		req.Header.Set("Authorization", "Bearer "+c.tok)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		c.t.Fatal(err)
	}
	return resp.StatusCode, resp.Header, raw
}

// callJSON marshals body as JSON, calls callRaw and decodes the JSON response.
func (c *client) callJSON(method, path string, body any, headers map[string]string) (int, http.Header, J, []byte) {
	c.t.Helper()
	var rawReq []byte
	if body != nil {
		var err error
		rawReq, err = json.Marshal(body)
		if err != nil {
			c.t.Fatal(err)
		}
	}
	status, hdr, rawResp := c.callRaw(method, path, rawReq, headers)
	out := J{}
	if err := json.Unmarshal(rawResp, &out); err != nil {
		c.t.Fatalf("%s %s: status %d non-JSON body %q: %v", method, path, status, string(rawResp), err)
	}
	return status, hdr, out, rawResp
}

// draftFile creates an uncommitted file link and returns its link ID and draft revision ID.
func (c *client) treeDraftFile(v, parent, name, clientUID string) (string, string) {
	c.t.Helper()
	req := J{
		"ParentLinkID":            parent,
		"Name":                    "enc:" + name,
		"Hash":                    "hash:" + name,
		"MIMEType":                "text/plain",
		"NodeKey":                 "k",
		"NodePassphrase":          "p",
		"NodePassphraseSignature": "s",
		"ContentKeyPacket":        base64.StdEncoding.EncodeToString(randBytes(64)),
		"SignatureAddress":        "alice@example.test",
	}
	if clientUID != "" {
		req["ClientUID"] = clientUID
	}
	f := c.ok("POST", "/drive/v2/volumes/"+v+"/files", req)["File"].(J)
	return f["ID"].(string), f["RevisionID"].(string)
}

func assertAPIError(t *testing.T, label string, status int, res J, wantStatus int, wantCode float64) {
	t.Helper()
	gotCode, hasCode := res["Code"].(float64)
	errMsg, hasErr := res["Error"].(string)
	if status != wantStatus || !hasCode || gotCode != wantCode || !hasErr || strings.TrimSpace(errMsg) == "" {
		t.Fatalf("%s: want status %d code %.0f with non-empty Error, got status %d body %v", label, wantStatus, wantCode, status, res)
	}
}

// Rule 1.1: Every JSON response carries a numeric Code; single results use 1000 and Responses[] replies use 1001.
func TestRule1_1_ResponseEnvelopeCodes(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v
	a := c.folder(v, root, "a")
	b := c.folder(v, root, "b")
	d, _ := c.treeDraftFile(v, root, "draft", "client-1")

	singleCalls := []struct {
		method, path string
		body         any
	}{
		{"GET", "/tests/ping", nil},
		{"GET", "/drive/v2/shares/my-files", nil},
		{"GET", "/drive/volumes", nil},
		{"GET", "/drive/volumes/" + v, nil},
		{"GET", vp + "/folders/" + root + "/children", nil},
		{"POST", vp + "/links", J{"LinkIDs": []string{a}}},
		{"PUT", vp + "/links/" + a + "/rename", J{"Name": "enc:a2", "Hash": "hash:a2", "OriginalHash": "hash:a"}},
		{"PUT", vp + "/links/" + b + "/move", J{"ParentLinkID": a, "NodePassphrase": "p2", "Name": "enc:b", "Hash": "hash:b", "OriginalHash": "hash:b"}},
		{"GET", "/drive/volumes/" + v + "/trash", nil},
		{"DELETE", "/drive/volumes/" + v + "/trash", nil},
	}
	for _, tc := range singleCalls {
		status, _, res, _ := c.callJSON(tc.method, tc.path, tc.body, nil)
		gotCode, ok := res["Code"].(float64)
		if status != 200 || !ok || gotCode != 1000 {
			t.Fatalf("%s %s: want 200 with numeric Code 1000, got %d %v", tc.method, tc.path, status, res)
		}
	}

	multiCalls := []struct {
		method, path string
		body         any
	}{
		{"POST", vp + "/trash_multiple", J{"LinkIDs": []string{a}}},
		{"PUT", vp + "/trash/restore_multiple", J{"LinkIDs": []string{a}}},
		{"POST", vp + "/trash_multiple", J{"LinkIDs": []string{a}}},
		{"POST", vp + "/trash/delete_multiple", J{"LinkIDs": []string{a}}},
		{"POST", vp + "/delete_multiple", J{"LinkIDs": []string{d}}},
	}
	for _, tc := range multiCalls {
		status, _, res, _ := c.callJSON(tc.method, tc.path, tc.body, nil)
		gotCode, ok := res["Code"].(float64)
		if _, hasResp := res["Responses"].([]any); status != 200 || !ok || gotCode != 1001 || !hasResp {
			t.Fatalf("%s %s: want 200 with numeric Code 1001 and Responses[], got %d %v", tc.method, tc.path, status, res)
		}
	}
}

// Rule 1.2: Error body is {Code, Error, Details?} with a numeric Code and non-empty Error (never Message).
func TestRule1_2_ErrorBodyCodeAndNonEmptyError(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v
	a := c.folder(v, root, "a")

	dupFolder, _ := json.Marshal(J{"ParentLinkID": root, "NodeKey": "k", "NodeHashKey": "hk", "NodePassphrase": "p",
		"NodePassphraseSignature": "s", "Name": "enc:a", "Hash": "hash:a"})
	staleRename, _ := json.Marshal(J{"Name": "enc:a2", "Hash": "hash:a2", "OriginalHash": "stale"})
	missingFields, _ := json.Marshal(J{"ParentLinkID": root})

	cases := []struct {
		name         string
		cl           *client
		method, path string
		rawBody      []byte
		wantDetails  bool
	}{
		{"missing link", c, "GET", vp + "/folders/no-such-link/children", nil, false},
		{"duplicate folder", c, "POST", vp + "/folders", dupFolder, true},
		{"stale rename", c, "PUT", vp + "/links/" + a + "/rename", staleRename, false},
		{"missing fields", c, "POST", vp + "/folders", missingFields, false},
		{"malformed JSON", c, "POST", vp + "/folders", []byte("{bad-json"), false},
		{"unauthenticated", c.as("", ""), "GET", "/drive/volumes", nil, false},
		{"unknown endpoint", c, "GET", "/drive/no-such-endpoint", nil, false},
	}
	for _, tc := range cases {
		status, _, raw := tc.cl.callRaw(tc.method, tc.path, tc.rawBody, nil)
		res := J{}
		if err := json.Unmarshal(raw, &res); err != nil {
			t.Fatalf("%s: status %d non-JSON body %q: %v", tc.name, status, string(raw), err)
		}
		if status < 400 {
			t.Fatalf("%s: want non-2xx status, got %d %v", tc.name, status, res)
		}
		gotCode, okCode := res["Code"].(float64)
		if !okCode || gotCode == 0 || gotCode == 1000 || gotCode == 1001 || gotCode == 1002 {
			t.Fatalf("%s: want failing numeric Code, got %v", tc.name, res)
		}
		errMsg, okErr := res["Error"].(string)
		if !okErr || strings.TrimSpace(errMsg) == "" {
			t.Fatalf("%s: want non-empty string Error, got %v", tc.name, res)
		}
		if _, hasMsg := res["Message"]; hasMsg {
			t.Fatalf("%s: unexpected Message field in error body: %v", tc.name, res)
		}
		if tc.wantDetails {
			det, ok := res["Details"].(J)
			if !ok || det["ConflictLinkID"] != a {
				t.Fatalf("%s: want Details object with ConflictLinkID=%s, got %v", tc.name, a, res)
			}
		}
	}
}

// Rule 1.5: HTTP 404 is never a typed "not found"; missing resources must answer HTTP 422 with Code 2501.
func TestRule1_5_MissingResourceIs422Not404(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v
	fileID, _, _ := c.smallFile(v, root, "file.txt")

	cases := []struct {
		method, path string
		body         any
	}{
		{"GET", "/drive/volumes/no-such-volume", nil},
		{"GET", "/drive/volumes/no-such-volume/trash", nil},
		{"DELETE", "/drive/volumes/no-such-volume/trash", nil},
		{"GET", vp + "/folders/no-such-link/children", nil},
		{"PUT", vp + "/links/no-such-link/rename", J{"Name": "enc:x", "Hash": "hash:x", "OriginalHash": "hash:old"}},
		{"PUT", vp + "/links/no-such-link/move", J{"ParentLinkID": root, "NodePassphrase": "p", "Name": "enc:x", "Hash": "hash:x", "OriginalHash": "hash:old"}},
		{"POST", "/drive/volumes/" + v + "/links/no-such-link/copy", J{"TargetVolumeID": v, "TargetParentLinkID": root, "Name": "enc:x", "Hash": "hash:x", "NodePassphrase": "p"}},
		{"GET", vp + "/files/no-such-file/revisions", nil},
		{"GET", vp + "/files/" + fileID + "/revisions/no-such-rev", nil},
		{"PUT", "/drive/devices/no-such-device", J{"Device": J{"SyncState": 1}}},
	}
	for _, tc := range cases {
		status, _, res, _ := c.callJSON(tc.method, tc.path, tc.body, nil)
		if status == http.StatusNotFound {
			t.Fatalf("%s %s: returned HTTP 404 instead of 422 with Code 2501: %v", tc.method, tc.path, res)
		}
		assertAPIError(t, tc.method+" "+tc.path, status, res, http.StatusUnprocessableEntity, 2501)
	}
}

// Rule 1.6: Response Content-Type must be exactly application/json even when Proton vendor Accept headers are sent.
func TestRule1_6_ContentTypeExactApplicationJSON(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v

	accepts := []string{
		"application/vnd.protonmail.api+json",
		"application/vnd.protonmail.v1+json",
	}
	for i, accept := range accepts {
		f := c.folder(v, root, fmt.Sprintf("ct-%d", i))
		hdrs := map[string]string{"Accept": accept}
		cases := []struct {
			name         string
			cl           *client
			method, path string
			body         any
			wantStatus   int
		}{
			{"200 single", c, "GET", "/drive/v2/shares/my-files", nil, 200},
			{"200 multi", c, "POST", vp + "/trash_multiple", J{"LinkIDs": []string{f}}, 200},
			{"422 error", c, "GET", vp + "/folders/no-such-link/children", nil, 422},
			{"401 unauth", c.as("", ""), "GET", "/drive/volumes", nil, 401},
			{"404 unknown", c, "GET", "/drive/no-such-endpoint", nil, 404},
		}
		for _, tc := range cases {
			status, hdr, _, _ := tc.cl.callJSON(tc.method, tc.path, tc.body, hdrs)
			if status != tc.wantStatus {
				t.Fatalf("Accept=%s %s: want status %d, got %d", accept, tc.name, tc.wantStatus, status)
			}
			if ct := hdr.Get("Content-Type"); ct != "application/json" {
				t.Fatalf("Accept=%s %s: want Content-Type %q, got %q", accept, tc.name, "application/json", ct)
			}
		}
	}
}

// Rule 1.7: Every response needs a valid, accurate RFC 1123 Date header.
func TestRule1_7_DateHeaderRFC1123(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v
	a := c.folder(v, root, "dated")

	cases := []struct {
		name         string
		cl           *client
		method, path string
		body         any
		wantStatus   int
	}{
		{"200 single", c, "GET", "/drive/v2/shares/my-files", nil, 200},
		{"200 multi", c, "POST", vp + "/trash_multiple", J{"LinkIDs": []string{a}}, 200},
		{"422 error", c, "GET", vp + "/folders/no-such-link/children", nil, 422},
		{"401 unauth", c.as("", ""), "GET", "/drive/volumes", nil, 401},
		{"404 unknown", c, "GET", "/drive/no-such-endpoint", nil, 404},
	}
	for _, tc := range cases {
		before := time.Now().UTC().Truncate(time.Second)
		status, hdr, _, _ := tc.cl.callJSON(tc.method, tc.path, tc.body, nil)
		after := time.Now().UTC().Truncate(time.Second)
		if status != tc.wantStatus {
			t.Fatalf("%s: want status %d, got %d", tc.name, tc.wantStatus, status)
		}
		dateHdr := hdr.Get("Date")
		if dateHdr == "" {
			t.Fatalf("%s: missing Date header", tc.name)
		}
		parsed, err := time.Parse(http.TimeFormat, dateHdr)
		if err != nil {
			t.Fatalf("%s: Date header %q is not RFC 1123: %v", tc.name, dateHdr, err)
		}
		if parsed.Before(before.Add(-10*time.Second)) || parsed.After(after.Add(10*time.Second)) {
			t.Fatalf("%s: Date header %q out of range [%v, %v]", tc.name, dateHdr, before, after)
		}
	}
}

// Rule 1.8: Legacy endpoints encode booleans as 0/1 (SyncState), while anchor-paged v2 listings use JSON booleans (More).
func TestRule1_8_WireBooleanTypes(t *testing.T) {
	c, v, root := setup(t)

	// Legacy GET /drive/devices must encode Device.SyncState as JSON integers 0 and 1.
	dev0 := deviceBody(c, 1)
	c.ok("POST", "/drive/devices", dev0)
	dev1 := deviceBody(c, 1)
	dev1["Device"].(J)["SyncState"] = 1
	c.ok("POST", "/drive/devices", dev1)

	status, _, _, raw := c.callJSON("GET", "/drive/devices", nil, nil)
	if status != 200 {
		t.Fatalf("GET /drive/devices: status %d", status)
	}
	var devResp struct {
		Devices []struct {
			Device struct {
				SyncState json.RawMessage `json:"SyncState"`
			} `json:"Device"`
		} `json:"Devices"`
	}
	if err := json.Unmarshal(raw, &devResp); err != nil {
		t.Fatalf("decode devices: %v", err)
	}
	if len(devResp.Devices) != 2 {
		t.Fatalf("want 2 devices, got %d", len(devResp.Devices))
	}
	seenStates := map[string]bool{}
	for _, d := range devResp.Devices {
		tok := strings.TrimSpace(string(d.Device.SyncState))
		if tok != "0" && tok != "1" {
			t.Fatalf("legacy SyncState must be integer 0 or 1, got raw JSON %s", tok)
		}
		seenStates[tok] = true
	}
	if !seenStates["0"] || !seenStates["1"] {
		t.Fatalf("expected both SyncState 0 and 1, got %v", seenStates)
	}

	// Anchor-paged v2 listing must encode More as a real JSON boolean.
	status, _, _, raw = c.callJSON("GET", "/drive/v2/volumes/"+v+"/folders/"+root+"/children", nil, nil)
	if status != 200 {
		t.Fatalf("GET children: status %d", status)
	}
	var kidsResp struct {
		More json.RawMessage `json:"More"`
	}
	if err := json.Unmarshal(raw, &kidsResp); err != nil {
		t.Fatalf("decode children: %v", err)
	}
	if tok := strings.TrimSpace(string(kidsResp.More)); tok != "false" {
		t.Fatalf("v2 children More must be JSON boolean false, got raw JSON %s", tok)
	}
}

// Rule 2.2: Create folder, create file, rename, move and copy fail with 422 / 2500 and Details.ConflictLinkID on name hash collision.
func TestRule2_2_NameCollision2500WithConflictLinkID(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v

	f1 := c.folder(v, root, "taken-folder")
	f2 := c.folder(v, root, "other-folder")
	dest := c.folder(v, root, "dest")
	destTaken := c.folder(v, dest, "taken-in-dest")
	fileID, fileRev, _ := c.smallFile(v, root, "taken-file")
	draftID, draftRev := c.treeDraftFile(v, root, "taken-draft", "client-alpha")

	expectConflict := func(label string, status int, res J, wantLinkID string) J {
		t.Helper()
		assertAPIError(t, label, status, res, 422, 2500)
		det, ok := res["Details"].(J)
		if !ok || det["ConflictLinkID"] != wantLinkID {
			t.Fatalf("%s: want Details.ConflictLinkID=%s, got %v", label, wantLinkID, res)
		}
		return det
	}

	// 1. Create folder colliding with an existing folder.
	status, res := c.call("POST", vp+"/folders", J{"ParentLinkID": root, "NodeKey": "k", "NodeHashKey": "hk",
		"NodePassphrase": "p", "NodePassphraseSignature": "s", "Name": "enc:taken-folder", "Hash": "hash:taken-folder"})
	expectConflict("create folder collision", status, res, f1)

	// 2. Create file colliding with a committed file.
	ckp := base64.StdEncoding.EncodeToString(randBytes(64))
	status, res = c.call("POST", vp+"/files", J{"ParentLinkID": root, "Name": "enc:taken-file", "Hash": "hash:taken-file",
		"MIMEType": "text/plain", "NodeKey": "k", "NodePassphrase": "p", "NodePassphraseSignature": "s", "ContentKeyPacket": ckp})
	det := expectConflict("create file vs committed file", status, res, fileID)
	if det["ConflictRevisionID"] != fileRev {
		t.Fatalf("create file vs committed file: want ConflictRevisionID=%s, got %v", fileRev, det)
	}

	// 3. Create file colliding with an unfinished draft.
	status, res = c.call("POST", vp+"/files", J{"ParentLinkID": root, "Name": "enc:taken-draft", "Hash": "hash:taken-draft",
		"MIMEType": "text/plain", "NodeKey": "k", "NodePassphrase": "p", "NodePassphraseSignature": "s", "ContentKeyPacket": ckp})
	det = expectConflict("create file vs draft", status, res, draftID)
	if det["ConflictDraftRevisionID"] != draftRev || det["ConflictDraftClientUID"] != "client-alpha" || det["ConflictRevisionID"] != nil {
		t.Fatalf("create file vs draft: unexpected Details %v", det)
	}

	// 4. Small file upload colliding with an existing folder.
	smallCKP := randBytes(64)
	blk := randBytes(100)
	smallMeta := J{"ParentLinkID": root, "Name": "enc:taken-folder", "NameHash": "hash:taken-folder", "NodePassphrase": "p",
		"NodePassphraseSignature": "s", "SignatureEmail": "alice@example.test", "NodeKey": "k", "MIMEType": "text/plain",
		"ContentKeyPacket": base64.StdEncoding.EncodeToString(smallCKP), "ContentKeyPacketSignature": "cks", "ManifestSignature": "m",
		"ContentBlockEncSignature": "es", "ContentBlockVerificationToken": xor32(smallCKP[32:], blk), "XAttr": "x", "ChecksumVerified": true}
	status, res = c.small(vp+"/files/small", smallMeta, map[string][]byte{"ContentBlock": blk})
	expectConflict("small file collision", status, res, f1)

	// 5. Rename colliding with a sibling.
	status, res = c.call("PUT", vp+"/links/"+f2+"/rename", J{"Name": "enc:taken-folder", "Hash": "hash:taken-folder", "OriginalHash": "hash:other-folder"})
	expectConflict("rename collision", status, res, f1)

	// 6. Move colliding with an item in the target folder.
	status, res = c.call("PUT", vp+"/links/"+f2+"/move", J{"ParentLinkID": dest, "NodePassphrase": "p2",
		"Name": "enc:taken-in-dest", "Hash": "hash:taken-in-dest", "OriginalHash": "hash:other-folder"})
	expectConflict("move collision", status, res, destTaken)

	// 7. Copy colliding with an item in the target folder.
	status, res = c.call("POST", "/drive/volumes/"+v+"/links/"+f2+"/copy", J{"TargetVolumeID": v, "TargetParentLinkID": dest,
		"Name": "enc:taken-in-dest", "Hash": "hash:taken-in-dest", "NodePassphrase": "p2"})
	expectConflict("copy collision", status, res, destTaken)

	// Edge case: trashing an item frees its name hash in the folder.
	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{f1}})
	c.folder(v, root, "taken-folder")
}

// Rule 2.6: Rename and move answer 422 / 2000 ("node out of sync") when OriginalHash is stale; refetching and retrying succeeds.
func TestRule2_6_StaleHashReturns2000OnRenameAndMove(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v
	a := c.folder(v, root, "a")
	dest := c.folder(v, root, "dest")

	status, res := c.call("PUT", vp+"/links/"+a+"/rename", J{"Name": "enc:a2", "Hash": "hash:a2", "OriginalHash": "hash:wrong"})
	assertAPIError(t, "rename wrong OriginalHash", status, res, 422, 2000)

	status, res = c.call("PUT", vp+"/links/"+a+"/rename", J{"Name": "enc:a2", "Hash": "hash:a2"})
	assertAPIError(t, "rename missing OriginalHash", status, res, 422, 2000)

	// Rename succeeds and changes the node's NameHash.
	c.ok("PUT", vp+"/links/"+a+"/rename", J{"Name": "enc:a2", "Hash": "hash:a2", "OriginalHash": "hash:a"})

	// Move using the pre-rename hash or an empty OriginalHash must fail with 2000.
	status, res = c.call("PUT", vp+"/links/"+a+"/move", J{"ParentLinkID": dest, "NodePassphrase": "p2",
		"Name": "enc:a2", "Hash": "hash:a2", "OriginalHash": "hash:a"})
	assertAPIError(t, "move stale OriginalHash", status, res, 422, 2000)

	// Refetch the current NameHash and retry the move, mirroring the C# SDK recovery flow.
	freshHash := c.links(v, a)[0].(J)["Link"].(J)["NameHash"].(string)
	c.ok("PUT", vp+"/links/"+a+"/move", J{"ParentLinkID": dest, "NodePassphrase": "p2",
		"Name": "enc:a2", "Hash": "hash:a2", "OriginalHash": freshHash})
	if parent := c.links(v, a)[0].(J)["Link"].(J)["ParentLinkID"]; parent != dest {
		t.Fatalf("after retried move: want ParentLinkID=%s, got %v", dest, parent)
	}
}

// Rule 2.8: Listing children of a non-folder returns HTTP 422 with Code 2001.
func TestRule2_8_ListChildrenOfNonFolderReturns2001(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v
	fileID, _, _ := c.smallFile(v, root, "doc.txt")
	draftID, _ := c.treeDraftFile(v, root, "draft.txt", "client-1")

	status, res := c.call("GET", vp+"/folders/"+fileID+"/children", nil)
	assertAPIError(t, "children of committed file", status, res, 422, 2001)

	status, res = c.call("GET", vp+"/folders/"+draftID+"/children", nil)
	assertAPIError(t, "children of draft file", status, res, 422, 2001)
}

// Rule 2.9: Committing a revision that is no longer a draft (active state 1 or obsolete state 2) must return HTTP 422 with Code 2511.
func TestRule2_9_RepeatedCommitReturns2511(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v
	linkID, rev1 := c.treeDraftFile(v, root, "retry.txt", "client-1")

	commit := J{"ManifestSignature": "sig-1", "SignatureAddress": "alice@example.test", "XAttr": "x1", "ChecksumVerified": true}
	c.ok("PUT", vp+"/files/"+linkID+"/revisions/"+rev1, commit)

	// Replaying the commit against the already-active revision (state 1) must answer 2511.
	status, res := c.call("PUT", vp+"/files/"+linkID+"/revisions/"+rev1, commit)
	if gotCode, _ := res["Code"].(float64); status != 422 || gotCode != 2511 {
		t.Errorf("repeated commit of active revision: want 422 code 2511, got %d %v", status, res)
	}

	// Commit a second revision so rev1 becomes obsolete (state 2), then retry committing rev1.
	rev2 := c.ok("POST", vp+"/files/"+linkID+"/revisions", J{"CurrentRevisionID": rev1})["Revision"].(J)["ID"].(string)
	c.ok("PUT", vp+"/files/"+linkID+"/revisions/"+rev2, commit)

	status, res = c.call("PUT", vp+"/files/"+linkID+"/revisions/"+rev1, commit)
	if gotCode, _ := res["Code"].(float64); status != 422 || gotCode != 2511 {
		t.Errorf("repeated commit of obsolete revision: want 422 code 2511, got %d %v", status, res)
	}
}

// Rule 2.11: Accept any x-pm-appversion and never send forbidden codes 5002, 5003, 9001, 10002, 10003 (or 10013 outside refresh).
func TestRule2_11_ForbiddenCodesNeverSent(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v
	a := c.folder(v, root, "a")

	// Any x-pm-appversion value must be accepted.
	for _, appVer := range []string{"", "web-drive@0.0.1", "windows-drive@99.9.9", "android-drive@1.0.0", "custom/0"} {
		status, _, res, _ := c.callJSON("GET", "/drive/v2/shares/my-files", nil, map[string]string{"x-pm-appversion": appVer})
		if status != 200 || code(res) != 1000 {
			t.Fatalf("x-pm-appversion=%q rejected: %d %v", appVer, status, res)
		}
	}

	forbidden := map[float64]bool{5002: true, 5003: true, 9001: true, 10002: true, 10003: true, 10013: true}

	// Initialize search so invalid Extractor.Version reaches the version validation check.
	key := base64.StdEncoding.EncodeToString(randBytes(80))
	c.ok("POST", "/drive/search/initialize", J{"EncryptedSearchKey": key})
	badExtract := J{
		"ClientUID": "c1",
		"ExtractedData": []J{{
			"VolumeID": v,
			"LinkID":   a,
			"Extractor": J{
				"Name":    "drive-node-metadata",
				"Version": "not-a-semver",
			},
			"ExtractedSearchDataPayload": J{
				"ExtractedData":        base64.StdEncoding.EncodeToString(randBytes(40)),
				"SearchBlobKeyForUser": key,
				"SearchBlobKeyForNodeKey": J{
					"SearchBlobKeyForV1NodeKey": "armored",
					"SearchBlobKeyForV2NodeKey": nil,
				},
			},
		}},
	}

	errCalls := []struct {
		name         string
		method, path string
		body         any
	}{
		{"missing folder children", "GET", vp + "/folders/no-such-link/children", nil},
		{"incomplete folder create", "POST", vp + "/folders", J{"ParentLinkID": root}},
		{"stale rename", "PUT", vp + "/links/" + a + "/rename", J{"Name": "enc:x", "Hash": "hash:x", "OriginalHash": "stale"}},
		{"invalid drive setting", "PUT", "/drive/me/settings", J{"Layout": 99}},
		{"invalid search extractor version", "POST", "/drive/search/extracted-data", badExtract},
	}
	for _, tc := range errCalls {
		status, _, res, _ := c.callJSON(tc.method, tc.path, tc.body, nil)
		if status < 400 {
			t.Fatalf("%s: expected error status, got %d %v", tc.name, status, res)
		}
		if got := code(res); forbidden[got] {
			t.Errorf("%s: returned forbidden code %.0f (body %v)", tc.name, got, res)
		}
	}
}

// Rule 6.1: Anchor listings return boolean More and AnchorID: null on the last page, and More: true with a forward-moving AnchorID on earlier pages.
func TestRule6_1_AnchorPaginationChildren(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v
	dir := c.folder(v, root, "paged")

	// Drafts and trashed items under dir must not appear in active children listings.
	c.treeDraftFile(v, dir, "draft-child", "client-1")
	trashed := c.folder(v, dir, "trashed-child")
	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{trashed}})

	// Empty folder: LinkIDs [], More false, AnchorID null.
	empty := c.ok("GET", vp+"/folders/"+dir+"/children", nil)
	if linkIDs, ok := empty["LinkIDs"].([]any); !ok || len(linkIDs) != 0 {
		t.Fatalf("empty folder LinkIDs: %v", empty)
	}
	if more, ok := empty["More"].(bool); !ok || more || empty["AnchorID"] != nil {
		t.Fatalf("empty folder paging fields: %v", empty)
	}
	if _, hasLinks := empty["Links"]; hasLinks {
		t.Fatalf("v2 children must return LinkIDs only, not Links: %v", empty)
	}

	// Exact page boundary (150 children): single full page with More false and AnchorID null.
	want := map[string]bool{}
	for i := range 150 {
		id := c.folder(v, dir, fmt.Sprintf("child-%03d", i))
		want[id] = true
	}
	exact := c.ok("GET", vp+"/folders/"+dir+"/children", nil)
	if linkIDs := exact["LinkIDs"].([]any); len(linkIDs) != 150 {
		t.Fatalf("exact boundary page: got %d children, want 150", len(linkIDs))
	}
	if more, ok := exact["More"].(bool); !ok || more || exact["AnchorID"] != nil {
		t.Fatalf("exact boundary page must end with More=false and AnchorID=null: %v", exact)
	}

	// Multi-page (155 children): page 1 has 150 + More=true + AnchorID, page 2 has 5 + More=false + AnchorID=null.
	for i := 150; i < 155; i++ {
		id := c.folder(v, dir, fmt.Sprintf("child-%03d", i))
		want[id] = true
	}
	seen := map[string]bool{}
	var anchor string
	pages := 0
	for {
		path := vp + "/folders/" + dir + "/children"
		if anchor != "" {
			path += "?AnchorID=" + anchor
		}
		res := c.ok("GET", path, nil)
		pages++
		if pages > 10 {
			t.Fatalf("children anchor loop did not terminate after %d pages", pages)
		}
		for _, raw := range res["LinkIDs"].([]any) {
			id, ok := raw.(string)
			if !ok || id == "" {
				t.Fatalf("page %d: LinkIDs entry is not a string: %#v", pages, raw)
			}
			if seen[id] {
				t.Fatalf("page %d: duplicate LinkID %s", pages, id)
			}
			seen[id] = true
		}
		more, ok := res["More"].(bool)
		if !ok {
			t.Fatalf("page %d: More is not boolean: %#v", pages, res["More"])
		}
		if more {
			next, ok := res["AnchorID"].(string)
			if !ok || next == "" || next == anchor {
				t.Fatalf("page %d: More=true requires a forward-moving non-empty AnchorID, got %#v (prev %q)", pages, res["AnchorID"], anchor)
			}
			anchor = next
		} else {
			if res["AnchorID"] != nil {
				t.Fatalf("page %d: More=false requires AnchorID=null, got %#v", pages, res["AnchorID"])
			}
			break
		}
	}
	if pages != 2 || len(seen) != len(want) {
		t.Fatalf("multi-page children: got %d pages and %d unique IDs, want 2 pages and %d", pages, len(seen), len(want))
	}
	for id := range want {
		if !seen[id] {
			t.Fatalf("missing child %s from paged listing", id)
		}
	}
}

// Rule 6.4: Trash listing groups by share ({ShareID, LinkIDs, ParentIDs}), fills pages, ends with an empty page, and honours PageSize=500.
func TestRule6_4_TrashPaginationAndPageSize(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v
	mainShareID := c.ok("GET", "/drive/v2/shares/my-files", nil)["Share"].(J)["ShareID"].(string)

	sub := c.folder(v, root, "sub")
	parentOf := map[string]string{}
	allIDs := make([]string, 0, 160)
	for i := range 160 {
		parent := root
		if i < 2 {
			parent = sub
		}
		id := c.folder(v, parent, fmt.Sprintf("trash-%03d", i))
		parentOf[id] = parent
		allIDs = append(allIDs, id)
	}
	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": allIDs})

	readTrashPage := func(query string) []string {
		t.Helper()
		res := c.ok("GET", "/drive/volumes/"+v+"/trash"+query, nil)
		groups, ok := res["Trash"].([]any)
		if !ok {
			t.Fatalf("trash %s: Trash is not array: %v", query, res)
		}
		var pageIDs []string
		for _, raw := range groups {
			g := raw.(J)
			if g["ShareID"] != mainShareID {
				t.Fatalf("trash %s: want ShareID=%s, got %v", query, mainShareID, g["ShareID"])
			}
			linkIDs := g["LinkIDs"].([]any)
			parentIDs := g["ParentIDs"].([]any)
			if len(linkIDs) != len(parentIDs) {
				t.Fatalf("trash %s: LinkIDs (%d) and ParentIDs (%d) length mismatch", query, len(linkIDs), len(parentIDs))
			}
			for i := range linkIDs {
				id := linkIDs[i].(string)
				if wantParent := parentOf[id]; parentIDs[i] != wantParent {
					t.Fatalf("trash %s: item %s want ParentID=%s, got %v", query, id, wantParent, parentIDs[i])
				}
				pageIDs = append(pageIDs, id)
			}
		}
		return pageIDs
	}

	// Explicit PageSize=50 fills 3 full pages of 50, a final page of 10, then an empty page.
	wantCounts := []int{50, 50, 50, 10, 0}
	seen := map[string]bool{}
	for page, wantN := range wantCounts {
		got := readTrashPage(fmt.Sprintf("?Page=%d&PageSize=50", page))
		if len(got) != wantN {
			t.Fatalf("Page=%d&PageSize=50: got %d items, want %d", page, len(got), wantN)
		}
		for _, id := range got {
			if seen[id] {
				t.Fatalf("Page=%d&PageSize=50: duplicate LinkID %s", page, id)
			}
			seen[id] = true
		}
	}
	if len(seen) != 160 {
		t.Fatalf("PageSize=50 walk: got %d unique items, want 160", len(seen))
	}

	// JS SDK style: sends only Page=N and stops on a completely empty page.
	seenDefault := map[string]bool{}
	for page := 0; ; page++ {
		if page > 10 {
			t.Fatalf("default trash paging did not end with an empty page")
		}
		got := readTrashPage(fmt.Sprintf("?Page=%d", page))
		if len(got) == 0 {
			break
		}
		for _, id := range got {
			seenDefault[id] = true
		}
	}
	if len(seenDefault) != 160 {
		t.Fatalf("default Page-only walk: got %d unique items, want 160", len(seenDefault))
	}

	// C# SDK style: asks for PageSize=500 and stops as soon as a page returns fewer than 500 items.
	got500 := readTrashPage("?Page=0&PageSize=500")
	if len(got500) != 160 {
		t.Errorf("GET /drive/volumes/%s/trash?Page=0&PageSize=500: got %d items, want all 160 (a short page below 500 stops C# SDK paging)", v, len(got500))
	}
	if next := readTrashPage("?Page=1&PageSize=500"); len(next) != 0 {
		t.Errorf("GET /drive/volumes/%s/trash?Page=1&PageSize=500: got %d items past end, want empty page", v, len(next))
	}
}

// Rule 6.5: POST /drive/v2/volumes/{v}/links silently omits missing or unreadable links without failing the batch.
func TestRule6_5_LoadLinksOmitsMissingAndUnreadable(t *testing.T) {
	alice, st := newServer(t)
	for _, u := range []string{"alice", "bob"} {
		if _, err := account.Create(st, account.Params{Name: u, Email: u + "@example.test", Password: []byte("correct horse"), MaxSpace: 64 << 20}); err != nil {
			t.Fatal(err)
		}
	}
	if status, res := alice.login("alice", "correct horse"); status != 200 {
		t.Fatalf("alice login: %v", res)
	}
	av, aroot := alice.bootstrap()
	a1 := alice.folder(av, aroot, "a1")
	a2 := alice.folder(av, aroot, "a2")

	bob := alice.as("", "")
	if status, res := bob.login("bob", "correct horse"); status != 200 {
		t.Fatalf("bob login: %v", res)
	}
	bv, broot := bob.bootstrap()
	b1 := bob.folder(bv, broot, "b1")

	// Mixed batch: returns only Alice's existing links and omits missing IDs and Bob's link.
	status, _, res, _ := alice.callJSON("POST", "/drive/v2/volumes/"+av+"/links",
		J{"LinkIDs": []string{a1, "missing-1", b1, a2, "missing-2"}}, nil)
	if status != 200 || code(res) != 1000 {
		t.Fatalf("mixed loadLinks: %d %v", status, res)
	}
	gotLinks := res["Links"].([]any)
	if len(gotLinks) != 2 {
		t.Fatalf("mixed loadLinks: got %d links, want 2 (%v)", len(gotLinks), gotLinks)
	}
	gotSet := map[string]bool{}
	for _, l := range gotLinks {
		gotSet[l.(J)["Link"].(J)["LinkID"].(string)] = true
	}
	if !gotSet[a1] || !gotSet[a2] {
		t.Fatalf("mixed loadLinks: want {%s, %s}, got %v", a1, a2, gotSet)
	}

	// All-missing / unreadable batch: still succeeds with HTTP 200, Code 1000 and an empty Links array.
	status, _, res, _ = alice.callJSON("POST", "/drive/v2/volumes/"+av+"/links",
		J{"LinkIDs": []string{"missing-a", "missing-b", b1}}, nil)
	if status != 200 || code(res) != 1000 {
		t.Fatalf("all-missing loadLinks: %d %v", status, res)
	}
	if empty, ok := res["Links"].([]any); !ok || len(empty) != 0 {
		t.Fatalf("all-missing loadLinks: want empty Links array, got %v", res)
	}
}

// Rule 6.6: Server accepts documented client batch sizes (150 trash/restore/delete, 100 links, 30 thumbnails, 10 hashes, 150 photo duplicates, 100 album adds) and 15 parallel requests.
func TestRule6_6_MaxClientBatchesAndConcurrency(t *testing.T) {
	c, _, v, pv, proot := photosSetup(t)
	vp := "/drive/v2/volumes/" + v
	regRoot := c.ok("GET", "/drive/v2/shares/my-files", nil)["Link"].(J)["Link"].(J)["LinkID"].(string)

	// 150 folders for trash/restore/delete batches and 100 for v2 link metadata.
	folderIDs := make([]string, 150)
	for i := range 150 {
		folderIDs[i] = c.folder(v, regRoot, fmt.Sprintf("b-%03d", i))
	}

	if ls := c.ok("POST", vp+"/links", J{"LinkIDs": folderIDs[:100]})["Links"].([]any); len(ls) != 100 {
		t.Fatalf("100-link metadata batch: got %d", len(ls))
	}
	for _, step := range []struct {
		method, path string
	}{
		{"POST", vp + "/trash_multiple"},
		{"PUT", vp + "/trash/restore_multiple"},
		{"POST", vp + "/trash_multiple"},
		{"POST", vp + "/trash/delete_multiple"},
	} {
		rs := c.ok(step.method, step.path, J{"LinkIDs": folderIDs})["Responses"].([]any)
		if len(rs) != 150 {
			t.Fatalf("%s %s (150): got %d responses", step.method, step.path, len(rs))
		}
		for i, r := range rs {
			if code(r.(J)["Response"].(J)) != 1000 {
				t.Fatalf("%s %s item %d failed: %v", step.method, step.path, i, r)
			}
		}
	}

	// 150 IDs for delete_multiple (1 real draft + 149 missing).
	d0, _ := c.treeDraftFile(v, regRoot, "batch-draft", "client-1")
	draftBatch := make([]string, 150)
	draftBatch[0] = d0
	for i := 1; i < 150; i++ {
		draftBatch[i] = fmt.Sprintf("missing-draft-%d", i)
	}
	rs := c.ok("POST", vp+"/delete_multiple", J{"LinkIDs": draftBatch})["Responses"].([]any)
	if len(rs) != 150 || code(rs[0].(J)["Response"].(J)) != 1000 {
		t.Fatalf("150-ID delete_multiple: len=%d first=%v", len(rs), rs[0])
	}

	// 30 thumbnail IDs (1 real + 29 missing) and 10 name hashes for checkAvailableHashes.
	sf, _, _ := c.smallFile(v, regRoot, "thumb-file")
	thumbID := c.links(v, sf)[0].(J)["File"].(J)["ActiveRevision"].(J)["Thumbnails"].([]any)[0].(J)["ThumbnailID"].(string)
	thumbIDs := make([]string, 30)
	thumbIDs[0] = thumbID
	for i := 1; i < 30; i++ {
		thumbIDs[i] = fmt.Sprintf("missing-thumb-%d", i)
	}
	th := c.ok("POST", "/drive/volumes/"+v+"/thumbnails", J{"ThumbnailIDs": thumbIDs})
	if len(th["Thumbnails"].([]any)) != 1 || len(th["Errors"].([]any)) != 29 {
		t.Fatalf("30-thumbnail batch: %v", th)
	}

	hashes10 := make([]string, 10)
	hashes10[0] = "hash:thumb-file"
	for i := 1; i < 10; i++ {
		hashes10[i] = fmt.Sprintf("hash:free-%d", i)
	}
	if av := c.ok("POST", vp+"/links/"+regRoot+"/checkAvailableHashes", J{"Hashes": hashes10, "ClientUID": nil})["AvailableHashes"].([]any); len(av) != 9 {
		t.Fatalf("10-hash checkAvailableHashes: got %d available, want 9", len(av))
	}

	// 150 name hashes for photo duplicates and 100 entries for album add-multiple.
	p1 := c.photo(pv, proot, "p1", 100, "", nil)
	photoHashes := make([]string, 150)
	photoHashes[0] = "hash:p1"
	for i := 1; i < 150; i++ {
		photoHashes[i] = fmt.Sprintf("hash:free-photo-%d", i)
	}
	if dups := c.ok("POST", "/drive/volumes/"+pv+"/photos/duplicates", J{"NameHashes": photoHashes})["DuplicateHashes"].([]any); len(dups) != 1 {
		t.Fatalf("150-hash photo duplicates: got %d, want 1", len(dups))
	}

	albumID := c.ok("POST", "/drive/photos/volumes/"+pv+"/albums", J{
		"Locked": false,
		"Link": J{"Name": "enc:batch-album", "Hash": "hash:batch-album", "NodePassphrase": "p", "NodePassphraseSignature": "s",
			"SignatureEmail": "alice@example.test", "NodeKey": "k", "NodeHashKey": "hk:batch-album", "XAttr": nil},
	})["Album"].(J)["Link"].(J)["LinkID"].(string)
	albumBatch := make([]J, 100)
	albumBatch[0] = J{"LinkID": p1, "Hash": "album:p1", "Name": "album-enc:p1", "NameSignatureEmail": "alice@example.test",
		"NodePassphrase": "album-p", "ContentHash": "ch:p1"}
	for i := 1; i < 100; i++ {
		albumBatch[i] = J{"LinkID": fmt.Sprintf("missing-photo-%d", i), "Hash": fmt.Sprintf("album:m%d", i),
			"Name": fmt.Sprintf("album-enc:m%d", i), "NameSignatureEmail": "alice@example.test",
			"NodePassphrase": "album-p", "ContentHash": fmt.Sprintf("ch:m%d", i)}
	}
	addRes := c.ok("POST", "/drive/photos/volumes/"+pv+"/albums/"+albumID+"/add-multiple", J{"AlbumData": albumBatch})["Responses"].([]any)
	if len(addRes) != 100 || code(addRes[0].(J)["Response"].(J)) != 1000 {
		t.Fatalf("100-photo album add-multiple: len=%d first=%v", len(addRes), addRes[0])
	}

	// 15 parallel API calls (SDK concurrency).
	base, uid, tok := c.base, c.uid, c.tok
	errs := make([]error, 15)
	var wg sync.WaitGroup
	for i := range 15 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			payload, _ := json.Marshal(J{"ParentLinkID": regRoot, "NodeKey": "k", "NodeHashKey": "hk",
				"NodePassphrase": "p", "NodePassphraseSignature": "s",
				"Name": fmt.Sprintf("enc:par-%d", i), "Hash": fmt.Sprintf("hash:par-%d", i)})
			req, err := http.NewRequest("POST", base+vp+"/folders", bytes.NewReader(payload))
			if err != nil {
				errs[i] = err
				return
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("x-pm-uid", uid)
			req.Header.Set("Authorization", "Bearer "+tok)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				errs[i] = err
				return
			}
			raw, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			out := J{}
			if err := json.Unmarshal(raw, &out); err != nil || resp.StatusCode != 200 || code(out) != 1000 {
				errs[i] = fmt.Errorf("create folder: status %d body %s", resp.StatusCode, string(raw))
				return
			}
			getReq, _ := http.NewRequest("GET", base+vp+"/folders/"+regRoot+"/children", nil)
			getReq.Header.Set("x-pm-uid", uid)
			getReq.Header.Set("Authorization", "Bearer "+tok)
			getResp, err := http.DefaultClient.Do(getReq)
			if err != nil {
				errs[i] = err
				return
			}
			raw2, _ := io.ReadAll(getResp.Body)
			getResp.Body.Close()
			out2 := J{}
			if err := json.Unmarshal(raw2, &out2); err != nil || getResp.StatusCode != 200 || code(out2) != 1000 {
				errs[i] = fmt.Errorf("list children: status %d body %s", getResp.StatusCode, string(raw2))
			}
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("parallel call %d failed: %v", i, err)
		}
	}
}

// Rule 9.1: Multi-link trash, restore and delete endpoints answer HTTP 200 with top-level Code 1001 and per-link Responses[].
func TestRule9_1_MultiLinkHTTP200WithPerLinkResponses(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v

	active1 := c.folder(v, root, "active1")
	active2 := c.folder(v, root, "active2")
	trashed1 := c.folder(v, root, "trashed1")
	trashed2 := c.folder(v, root, "trashed2")
	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{trashed1, trashed2}})
	draft1, _ := c.treeDraftFile(v, root, "draft1", "client-1")

	// Mixed batches: HTTP 200, top-level 1001, valid items succeed while failing items report errors inside Responses[].
	status, _, res, _ := c.callJSON("POST", vp+"/trash_multiple", J{"LinkIDs": []string{active1, "missing", root}}, nil)
	if status != 200 || code(res) != 1001 {
		t.Fatalf("trash_multiple mixed: %d %v", status, res)
	}
	if r := responses(res); code(r[active1]) != 1000 || code(r["missing"]) != 2501 || code(r[root]) == 1000 {
		t.Fatalf("trash_multiple mixed responses: %v", res)
	}
	if st := c.links(v, active1)[0].(J)["Link"].(J)["State"].(float64); st != 2 {
		t.Fatalf("active1 not trashed in mixed batch: state %v", st)
	}

	status, _, res, _ = c.callJSON("PUT", vp+"/trash/restore_multiple", J{"LinkIDs": []string{trashed1, active2, "missing"}}, nil)
	if status != 200 || code(res) != 1001 {
		t.Fatalf("restore_multiple mixed: %d %v", status, res)
	}
	if r := responses(res); code(r[trashed1]) != 1000 || code(r[active2]) == 1000 || code(r["missing"]) != 2501 {
		t.Fatalf("restore_multiple mixed responses: %v", res)
	}
	if st := c.links(v, trashed1)[0].(J)["Link"].(J)["State"].(float64); st != 1 {
		t.Fatalf("trashed1 not restored in mixed batch: state %v", st)
	}

	status, _, res, _ = c.callJSON("POST", vp+"/trash/delete_multiple", J{"LinkIDs": []string{trashed2, active2, "missing"}}, nil)
	if status != 200 || code(res) != 1001 {
		t.Fatalf("trash/delete_multiple mixed: %d %v", status, res)
	}
	if r := responses(res); code(r[trashed2]) != 1000 || code(r[active2]) == 1000 || code(r["missing"]) != 2501 {
		t.Fatalf("trash/delete_multiple mixed responses: %v", res)
	}
	if len(c.links(v, trashed2)) != 0 || len(c.links(v, active2)) != 1 {
		t.Fatalf("trash/delete_multiple partial state mismatch")
	}

	status, _, res, _ = c.callJSON("POST", vp+"/delete_multiple", J{"LinkIDs": []string{draft1, active2, "missing"}}, nil)
	if status != 200 || code(res) != 1001 {
		t.Fatalf("delete_multiple mixed: %d %v", status, res)
	}
	if r := responses(res); code(r[draft1]) != 1000 || code(r[active2]) == 1000 || code(r["missing"]) != 2501 {
		t.Fatalf("delete_multiple mixed responses: %v", res)
	}
	if len(c.links(v, draft1)) != 0 || len(c.links(v, active2)) != 1 {
		t.Fatalf("delete_multiple partial state mismatch")
	}

	// All-failing batches must still return HTTP 200 with top-level 1001.
	allFail := []struct {
		method, path string
	}{
		{"POST", vp + "/trash_multiple"},
		{"PUT", vp + "/trash/restore_multiple"},
		{"POST", vp + "/trash/delete_multiple"},
		{"POST", vp + "/delete_multiple"},
	}
	for _, tc := range allFail {
		status, _, res, _ := c.callJSON(tc.method, tc.path, J{"LinkIDs": []string{"missing"}}, nil)
		if status != 200 || code(res) != 1001 {
			t.Fatalf("%s %s all-failing: want 200 code 1001, got %d %v", tc.method, tc.path, status, res)
		}
		if r := responses(res); code(r["missing"]) != 2501 {
			t.Fatalf("%s %s all-failing entry: %v", tc.method, tc.path, res)
		}
	}
}

// Rule 9.2: Per-link success is exactly Code 1000 with the Error key omitted; per-link failures carry a non-empty Error.
func TestRule9_2_PerLinkSuccessIs1000WithoutError(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v
	a := c.folder(v, root, "a")
	d, _ := c.treeDraftFile(v, root, "d", "client-1")

	checkEntries := func(label, method, path string, linkIDs []string, wantOK []bool) {
		t.Helper()
		status, _, res, _ := c.callJSON(method, path, J{"LinkIDs": linkIDs}, nil)
		if status != 200 || code(res) != 1001 {
			t.Fatalf("%s: want 200 code 1001, got %d %v", label, status, res)
		}
		rs := res["Responses"].([]any)
		if len(rs) != len(wantOK) {
			t.Fatalf("%s: want %d responses, got %d", label, len(wantOK), len(rs))
		}
		for i, okWanted := range wantOK {
			resp := rs[i].(J)["Response"].(J)
			gotCode, hasCode := resp["Code"].(float64)
			if !hasCode {
				t.Fatalf("%s[%d]: missing Code in %v", label, i, resp)
			}
			if okWanted {
				if gotCode != 1000 {
					t.Fatalf("%s[%d]: per-link success must be Code 1000, got %.0f", label, i, gotCode)
				}
				if _, hasErr := resp["Error"]; hasErr {
					t.Fatalf("%s[%d]: per-link success must omit Error key completely, got %v", label, i, resp)
				}
			} else {
				if gotCode == 1000 || gotCode == 1001 || gotCode == 1002 {
					t.Fatalf("%s[%d]: expected failing code, got %.0f", label, i, gotCode)
				}
				if msg, ok := resp["Error"].(string); !ok || strings.TrimSpace(msg) == "" {
					t.Fatalf("%s[%d]: per-link failure must carry non-empty Error, got %v", label, i, resp)
				}
			}
		}
	}

	checkEntries("trash_multiple", "POST", vp+"/trash_multiple", []string{a, "missing"}, []bool{true, false})
	checkEntries("restore_multiple", "PUT", vp+"/trash/restore_multiple", []string{a, "missing"}, []bool{true, false})
	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{a}})
	checkEntries("trash/delete_multiple", "POST", vp+"/trash/delete_multiple", []string{a, "missing"}, []bool{true, false})
	checkEntries("delete_multiple", "POST", vp+"/delete_multiple", []string{d, "missing"}, []bool{true, false})
}

// Rule 9.3: Multi-link replies contain one entry per requested link, in request order, always with LinkID.
func TestRule9_3_MultiLinkPreservesOrderAndLinkID(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v

	f1 := c.folder(v, root, "f1")
	f2 := c.folder(v, root, "f2")
	active := c.folder(v, root, "active")
	d1, _ := c.treeDraftFile(v, root, "d1", "client-1")
	d2, _ := c.treeDraftFile(v, root, "d2", "client-1")

	checkOrder := func(label, method, path string, wantIDs []string) {
		t.Helper()
		status, _, res, _ := c.callJSON(method, path, J{"LinkIDs": wantIDs}, nil)
		if status != 200 || code(res) != 1001 {
			t.Fatalf("%s: want 200 code 1001, got %d %v", label, status, res)
		}
		rs := res["Responses"].([]any)
		if len(rs) != len(wantIDs) {
			t.Fatalf("%s: want %d responses, got %d (%v)", label, len(wantIDs), len(rs), res)
		}
		for i, wantID := range wantIDs {
			gotID, ok := rs[i].(J)["LinkID"].(string)
			if !ok || gotID != wantID {
				t.Fatalf("%s[%d]: want LinkID %q, got %#v", label, i, wantID, rs[i].(J)["LinkID"])
			}
		}
	}

	// Use reversed creation order (f2 before f1, d2 before d1) interleaved with errors.
	checkOrder("trash_multiple", "POST", vp+"/trash_multiple", []string{"miss-1", f2, root, f1, "miss-2"})
	checkOrder("restore_multiple", "PUT", vp+"/trash/restore_multiple", []string{"miss-1", f1, active, f2, "miss-2"})
	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{f1, f2}})
	checkOrder("trash/delete_multiple", "POST", vp+"/trash/delete_multiple", []string{"miss-1", f2, active, f1, "miss-2"})
	checkOrder("delete_multiple", "POST", vp+"/delete_multiple", []string{"miss-1", d2, active, d1, "miss-2"})
}

// Rule 9.5: Trashed links stay readable by ID with State 2; only permanently deleted links answer 2501.
func TestRule9_5_TrashedLinksReadableUntilDeleted(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v

	dir := c.folder(v, root, "dir")
	child := c.folder(v, dir, "child")
	fileID, revID, _ := c.smallFile(v, root, "doc.txt")

	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{dir, fileID}})

	// While trashed, links remain readable by ID with State 2 and a non-nil TrashTime.
	ls := c.links(v, dir, fileID)
	if len(ls) != 2 {
		t.Fatalf("trashed links by ID: got %d, want 2", len(ls))
	}
	for _, raw := range ls {
		l := raw.(J)["Link"].(J)
		if st, _ := l["State"].(float64); st != 2 || l["TrashTime"] == nil {
			t.Fatalf("trashed link must have State=2 and TrashTime: %v", l)
		}
	}
	c.ok("GET", vp+"/folders/"+dir+"/children", nil)
	c.ok("GET", vp+"/files/"+fileID+"/revisions", nil)
	c.ok("GET", vp+"/files/"+fileID+"/revisions/"+revID, nil)

	// After permanent deletion, the links and their descendants are gone and answer 2501.
	c.ok("POST", vp+"/trash/delete_multiple", J{"LinkIDs": []string{dir, fileID}})
	if got := c.links(v, dir, child, fileID); len(got) != 0 {
		t.Fatalf("permanently deleted links still returned: %v", got)
	}
	for _, path := range []string{
		vp + "/folders/" + dir + "/children",
		vp + "/folders/" + child + "/children",
		vp + "/files/" + fileID + "/revisions",
	} {
		status, res := c.call("GET", path, nil)
		assertAPIError(t, "GET "+path, status, res, 422, 2501)
	}
	status, res := c.call("PUT", vp+"/links/"+dir+"/rename", J{"Name": "enc:x", "Hash": "hash:x", "OriginalHash": "hash:dir"})
	assertAPIError(t, "rename deleted dir", status, res, 422, 2501)
	trashRes := c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{fileID}})
	if got := code(responses(trashRes)[fileID]); got != 2501 {
		t.Fatalf("trash deleted file: want per-link 2501, got %v", trashRes)
	}
}

// Rule 9.6: DELETE /drive/volumes/{v}/trash returns a plain 1000/1002 envelope, removes all trashed trees, and succeeds when trash is already empty.
func TestRule9_6_EmptyTrashPlainEnvelopeAndIdempotent(t *testing.T) {
	c, _, v, pv, proot := photosSetup(t)
	vp := "/drive/v2/volumes/" + v
	regRoot := c.ok("GET", "/drive/v2/shares/my-files", nil)["Link"].(J)["Link"].(J)["LinkID"].(string)

	assertEmptyTrashOK := func(label, volID string) {
		t.Helper()
		status, _, res, _ := c.callJSON("DELETE", "/drive/volumes/"+volID+"/trash", nil, nil)
		got := code(res)
		if status != 200 || (got != 1000 && got != 1002) {
			t.Fatalf("%s: want 200 with Code 1000 or 1002, got %d %v", label, status, res)
		}
		if _, hasResponses := res["Responses"]; hasResponses {
			t.Fatalf("%s: empty trash must return a plain envelope without Responses[], got %v", label, res)
		}
	}

	// Emptying already-empty trash on both Drive and Photos volumes must succeed.
	assertEmptyTrashOK("fresh regular volume", v)
	assertEmptyTrashOK("fresh photos volume", pv)

	// Populate active and trashed items, including a trashed child inside a trashed parent.
	keep := c.folder(v, regRoot, "keep")
	parent := c.folder(v, regRoot, "parent")
	nested := c.folder(v, parent, "nested")
	f, _, _ := c.smallFile(v, regRoot, "file.txt")
	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{nested}})
	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{parent, f}})

	p := c.photo(pv, proot, "p1", 100, "", nil)
	c.ok("POST", "/drive/v2/volumes/"+pv+"/trash_multiple", J{"LinkIDs": []string{p}})

	assertEmptyTrashOK("populated regular volume", v)
	assertEmptyTrashOK("populated photos volume", pv)

	if tr := c.ok("GET", "/drive/volumes/"+v+"/trash", nil)["Trash"].([]any); len(tr) != 0 {
		t.Fatalf("regular trash not empty: %v", tr)
	}
	if tr := c.ok("GET", "/drive/volumes/"+pv+"/trash", nil)["Trash"].([]any); len(tr) != 0 {
		t.Fatalf("photos trash not empty: %v", tr)
	}
	if got := c.links(v, parent, nested, f); len(got) != 0 {
		t.Fatalf("trashed items survived empty trash: %v", got)
	}
	if got := c.links(v, keep); len(got) != 1 {
		t.Fatalf("active item affected by empty trash: %v", got)
	}
	if used := c.ok("GET", "/core/v4/users", nil)["User"].(J)["UsedSpace"].(float64); used != 0 {
		t.Fatalf("used space after emptying both trashes: got %v, want 0", used)
	}

	// Calling DELETE /trash again when empty must still succeed.
	assertEmptyTrashOK("repeat regular volume", v)
	assertEmptyTrashOK("repeat photos volume", pv)
}
