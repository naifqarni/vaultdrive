package server_test

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
)

type iopEnv struct {
	c            *client
	addrID       string
	addrKeyID    string
	mainVol      string
	pv           string
	rootID       string
	photoShareID string
	rootHashKey  string
}

type iopUploaded struct {
	linkID      string
	revID       string
	nameHash    string
	contentHash string
	block       []byte
	thumb1      []byte
	thumb2      []byte
}

// iopNameHash computes lowercase hex HMAC-SHA256(key=hashKey, msg=name),
// matching Encryptor.hmac in docs/inventory/apple/photos.md ("Crypto semantics").
func iopNameHash(hashKey, name string) string {
	mac := hmac.New(sha256.New, []byte(hashKey))
	mac.Write([]byte(name))
	return hex.EncodeToString(mac.Sum(nil))
}

// iopContentHash computes lowercase hex HMAC-SHA256(key=hashKey, msg=hex(SHA1(content))),
// matching ContentHash in docs/inventory/apple/photos.md ("Crypto semantics").
func iopContentHash(hashKey string, content []byte) string {
	digest := sha1.Sum(content)
	mac := hmac.New(sha256.New, []byte(hashKey))
	mac.Write([]byte(hex.EncodeToString(digest[:])))
	return hex.EncodeToString(mac.Sum(nil))
}

// iopCall sends an iOS-shaped JSON request and checks the transport invariants
// iOS relies on: RFC 1123 Date header, Content-Type application/json, and no
// upgrade-requirement headers (docs/inventory/apple.md, server-behavior.md 1.6-1.7).
func iopCall(t *testing.T, c *client, method, path string, body any) (int, J) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal %s %s: %v", method, path, err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.base+path, rd)
	if err != nil {
		t.Fatalf("new request %s %s: %v", method, path, err)
	}
	req.Header.Set("Accept", "application/vnd.protonmail.v1+json")
	req.Header.Set("x-pm-appversion", "ios-drive@3.1.0+1")
	if body != nil {
		req.Header.Set("Content-Type", "application/json;charset=utf-8")
	}
	if c.uid != "" {
		req.Header.Set("x-pm-uid", c.uid)
		req.Header.Set("Authorization", "Bearer "+c.tok)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()

	if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
		t.Errorf("%s %s: Content-Type = %q, want application/json", method, path, ct)
	}
	if d := resp.Header.Get("Date"); d == "" {
		t.Errorf("%s %s: missing Date header", method, path)
	} else if _, err := http.ParseTime(d); err != nil {
		t.Errorf("%s %s: invalid Date header %q: %v", method, path, d, err)
	}
	if h := resp.Header.Get("x-pm-drive-requirements"); h != "" {
		t.Errorf("%s %s: unexpected x-pm-drive-requirements header %q", method, path, h)
	}
	if h := resp.Header.Get("x-pm-drive-platform-requirements"); h != "" {
		t.Errorf("%s %s: unexpected x-pm-drive-platform-requirements header %q", method, path, h)
	}

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("%s %s: read body: %v", method, path, err)
	}
	out := J{}
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("%s %s: decode JSON (status %d): %v; body=%s", method, path, resp.StatusCode, err, string(raw))
		}
	}
	return resp.StatusCode, out
}

func iopOK(t *testing.T, c *client, method, path string, body any, wantCodes ...int64) J {
	t.Helper()
	if len(wantCodes) == 0 {
		wantCodes = []int64{1000}
	}
	status, out := iopCall(t, c, method, path, body)
	if status != http.StatusOK {
		t.Fatalf("%s %s: HTTP status = %d, want 200; body=%v", method, path, status, out)
	}
	iopCodeOK(t, method+" "+path, out, wantCodes...)
	return out
}

func iopErr(t *testing.T, c *client, method, path string, body any, wantStatus int, wantCode int64) J {
	t.Helper()
	status, out := iopCall(t, c, method, path, body)
	if status != wantStatus {
		t.Fatalf("%s %s: HTTP status = %d, want %d; body=%v", method, path, status, wantStatus, out)
	}
	got := iopReqInt(t, method+" "+path, out, "Code")
	if got != wantCode {
		t.Fatalf("%s %s: Code = %d, want %d; body=%v", method, path, got, wantCode, out)
	}
	if msg := iopReqString(t, method+" "+path, out, "Error"); msg == "" {
		t.Errorf("%s %s: Error message is empty", method, path)
	}
	return out
}

func iopNoPDClientError(t *testing.T, ctx string, m J) {
	t.Helper()
	if e, okE := m["Error"]; okE && e != nil {
		if d, okD := m["ErrorDescription"]; okD && d != nil {
			t.Errorf("%s: success response has both Error and ErrorDescription: %v", ctx, m)
		}
	}
}

func iopCodeOK(t *testing.T, ctx string, m J, want ...int64) {
	t.Helper()
	got := iopReqInt(t, ctx, m, "Code")
	if !slices.Contains(want, got) {
		t.Fatalf("%s: Code = %d, want one of %v; body=%v", ctx, got, want, m)
	}
	iopNoPDClientError(t, ctx, m)
}

func iopReqString(t *testing.T, ctx string, m J, key string) string {
	t.Helper()
	v, ok := m[key]
	if !ok || v == nil {
		t.Errorf("%s: required string %q is missing or null", ctx, key)
		return ""
	}
	s, ok := v.(string)
	if !ok {
		t.Errorf("%s: %q has JSON type %T (%v), want string", ctx, key, v, v)
		return ""
	}
	return s
}

func iopOptString(t *testing.T, ctx string, m J, key string) (string, bool) {
	t.Helper()
	v, ok := m[key]
	if !ok || v == nil {
		return "", false
	}
	s, ok := v.(string)
	if !ok {
		t.Errorf("%s: optional %q has JSON type %T (%v), want string or null", ctx, key, v, v)
		return "", false
	}
	return s, true
}

func iopReqNumber(t *testing.T, ctx string, m J, key string) float64 {
	t.Helper()
	v, ok := m[key]
	if !ok || v == nil {
		t.Errorf("%s: required number %q is missing or null", ctx, key)
		return 0
	}
	n, ok := v.(float64)
	if !ok {
		t.Errorf("%s: %q has JSON type %T (%v), want JSON number", ctx, key, v, v)
		return 0
	}
	return n
}

func iopReqInt(t *testing.T, ctx string, m J, key string) int64 {
	t.Helper()
	n := iopReqNumber(t, ctx, m, key)
	if math.Trunc(n) != n {
		t.Errorf("%s: %q = %v, want integer JSON number", ctx, key, n)
	}
	return int64(n)
}

func iopOptNumber(t *testing.T, ctx string, m J, key string) (float64, bool) {
	t.Helper()
	v, ok := m[key]
	if !ok || v == nil {
		return 0, false
	}
	n, ok := v.(float64)
	if !ok {
		t.Errorf("%s: optional %q has JSON type %T (%v), want JSON number or null", ctx, key, v, v)
		return 0, false
	}
	return n, true
}

func iopOptInt(t *testing.T, ctx string, m J, key string) (int64, bool) {
	t.Helper()
	n, ok := iopOptNumber(t, ctx, m, key)
	if !ok {
		return 0, false
	}
	if math.Trunc(n) != n {
		t.Errorf("%s: optional %q = %v, want integer JSON number", ctx, key, n)
	}
	return int64(n), true
}

func iopReqBool(t *testing.T, ctx string, m J, key string) bool {
	t.Helper()
	v, ok := m[key]
	if !ok || v == nil {
		t.Errorf("%s: required bool %q is missing or null", ctx, key)
		return false
	}
	b, ok := v.(bool)
	if !ok {
		t.Errorf("%s: %q has JSON type %T (%v), want JSON bool", ctx, key, v, v)
		return false
	}
	return b
}

func iopOptBool(t *testing.T, ctx string, m J, key string) (bool, bool) {
	t.Helper()
	v, ok := m[key]
	if !ok || v == nil {
		return false, false
	}
	b, ok := v.(bool)
	if !ok {
		t.Errorf("%s: optional %q has JSON type %T (%v), want JSON bool or null", ctx, key, v, v)
		return false, false
	}
	return b, true
}

func iopReqObj(t *testing.T, ctx string, m J, key string) J {
	t.Helper()
	v, ok := m[key]
	if !ok || v == nil {
		t.Errorf("%s: required object %q is missing or null", ctx, key)
		return nil
	}
	o, ok := v.(J)
	if !ok {
		t.Errorf("%s: %q has JSON type %T (%v), want JSON object", ctx, key, v, v)
		return nil
	}
	return o
}

func iopReqArray(t *testing.T, ctx string, m J, key string) []any {
	t.Helper()
	v, ok := m[key]
	if !ok || v == nil {
		t.Errorf("%s: required array %q is missing or null", ctx, key)
		return nil
	}
	a, ok := v.([]any)
	if !ok {
		t.Errorf("%s: %q has JSON type %T (%v), want JSON array", ctx, key, v, v)
		return nil
	}
	return a
}

func iopCheckEnum(t *testing.T, ctx string, got int64, allowed ...int64) {
	t.Helper()
	if !slices.Contains(allowed, got) {
		t.Errorf("%s: enum value %d not in allowed set %v", ctx, got, allowed)
	}
}

func iopCheckIntArray(t *testing.T, ctx string, raw any, minVal, maxVal int64) []int64 {
	t.Helper()
	arr, ok := raw.([]any)
	if !ok {
		t.Errorf("%s: has JSON type %T (%v), want JSON integer array", ctx, raw, raw)
		return nil
	}
	out := make([]int64, 0, len(arr))
	for i, elem := range arr {
		n, ok := elem.(float64)
		if !ok || math.Trunc(n) != n {
			t.Errorf("%s[%d]: has value %v (%T), want integer JSON number", ctx, i, elem, elem)
			continue
		}
		iv := int64(n)
		if iv < minVal || iv > maxVal {
			t.Errorf("%s[%d]: value %d outside [%d, %d]", ctx, i, iv, minVal, maxVal)
		}
		out = append(out, iv)
	}
	return out
}

// iopCheckVolume verifies PDClient's Volume Codable model
// (docs/inventory/apple/photos.md POST /drive/photos/volumes, reads.md Volume).
func iopCheckVolume(t *testing.T, ctx string, vol J) {
	t.Helper()
	if id := iopReqString(t, ctx, vol, "VolumeID"); id == "" {
		t.Errorf("%s: VolumeID is empty", ctx)
	}
	iopReqInt(t, ctx, vol, "UploadedBytes")
	volType := iopReqInt(t, ctx, vol, "Type")
	iopCheckEnum(t, ctx+".Type", volType, 1, 2)
	if sh := iopReqObj(t, ctx, vol, "Share"); sh != nil {
		if sid := iopReqString(t, ctx+".Share", sh, "ShareID"); sid == "" {
			t.Errorf("%s.Share: ShareID is empty", ctx)
		}
		if lid := iopReqString(t, ctx+".Share", sh, "LinkID"); lid == "" {
			t.Errorf("%s.Share: LinkID is empty", ctx)
		}
	}
	iopOptNumber(t, ctx, vol, "CreateTime")
	iopOptNumber(t, ctx, vol, "ModifyTime")
	iopOptInt(t, ctx, vol, "MaxSpace")
	iopOptInt(t, ctx, vol, "UsedSpace")
	if st, ok := iopOptInt(t, ctx, vol, "State"); ok {
		iopCheckEnum(t, ctx+".State", st, 1, 2, 3, 4)
	}
	if rs, ok := iopOptInt(t, ctx, vol, "RestoreStatus"); ok {
		iopCheckEnum(t, ctx+".RestoreStatus", rs, -1, 0, 1)
	}
}

// iopCheckPhotoItem verifies PDClient's Photo listing model used by both
// GET /drive/volumes/{volumeID}/photos and GET /drive/photos/volumes/{volumeID}/albums/{linkID}/children.
func iopCheckPhotoItem(t *testing.T, ctx string, p J, requireAddedTime bool) {
	t.Helper()
	if id := iopReqString(t, ctx, p, "LinkID"); id == "" {
		t.Errorf("%s: LinkID is empty", ctx)
	}
	iopReqInt(t, ctx, p, "CaptureTime")
	iopReqString(t, ctx, p, "Hash")
	if ch := iopReqString(t, ctx, p, "ContentHash"); ch == "" {
		t.Errorf("%s: ContentHash is empty", ctx)
	}
	if requireAddedTime {
		iopReqNumber(t, ctx, p, "AddedTime")
	} else {
		iopOptNumber(t, ctx, p, "AddedTime")
	}
	if rawTags, ok := p["Tags"]; ok && rawTags != nil {
		iopCheckIntArray(t, ctx+".Tags", rawTags, 0, 9)
	}
	if rawRel, ok := p["RelatedPhotos"]; ok && rawRel != nil {
		relArr, ok := rawRel.([]any)
		if !ok {
			t.Errorf("%s.RelatedPhotos: has JSON type %T, want array", ctx, rawRel)
		} else {
			for i, r := range relArr {
				rm, ok := r.(J)
				if !ok {
					t.Errorf("%s.RelatedPhotos[%d]: has JSON type %T, want object", ctx, i, r)
					continue
				}
				iopCheckPhotoItem(t, fmt.Sprintf("%s.RelatedPhotos[%d]", ctx, i), rm, false)
			}
		}
	}
}

// iopCheckAlbumListing verifies RemoteAlbumListing in docs/inventory/apple/photos.md.
func iopCheckAlbumListing(t *testing.T, ctx string, a J) {
	t.Helper()
	iopReqBool(t, ctx, a, "Locked")
	iopReqNumber(t, ctx, a, "LastActivityTime")
	iopReqInt(t, ctx, a, "PhotoCount")
	if id := iopReqString(t, ctx, a, "LinkID"); id == "" {
		t.Errorf("%s: LinkID is empty", ctx)
	}
	if vid := iopReqString(t, ctx, a, "VolumeID"); vid == "" {
		t.Errorf("%s: VolumeID is empty", ctx)
	}
	iopOptString(t, ctx, a, "CoverLinkID")
	iopOptString(t, ctx, a, "ShareID")
}

// iopCheckDuplicateItem verifies one element of FindDuplicatesResponse.DuplicateHashes.
func iopCheckDuplicateItem(t *testing.T, ctx string, d J) {
	t.Helper()
	if h := iopReqString(t, ctx, d, "Hash"); h == "" {
		t.Errorf("%s: Hash is empty", ctx)
	}
	iopOptString(t, ctx, d, "ContentHash")
	if st, ok := iopOptInt(t, ctx, d, "LinkState"); ok {
		iopCheckEnum(t, ctx+".LinkState", st, 0, 1, 2)
	}
	iopOptString(t, ctx, d, "ClientUID")
	iopOptString(t, ctx, d, "LinkID")
}

// iopCheckMultiResponses checks a 1001 multi-link response per server-behavior.md 9.1-9.3.
func iopCheckMultiResponses(t *testing.T, ctx string, res J, wantOrder []string) map[string]J {
	t.Helper()
	iopCodeOK(t, ctx, res, 1001)
	items := iopReqArray(t, ctx, res, "Responses")
	if len(items) != len(wantOrder) {
		t.Fatalf("%s: Responses len = %d, want %d; body=%v", ctx, len(items), len(wantOrder), res)
	}
	out := make(map[string]J, len(items))
	for i, raw := range items {
		elem, ok := raw.(J)
		if !ok {
			t.Fatalf("%s: Responses[%d] has type %T, want object", ctx, i, raw)
		}
		id := iopReqString(t, fmt.Sprintf("%s.Responses[%d]", ctx, i), elem, "LinkID")
		if id != wantOrder[i] {
			t.Errorf("%s.Responses[%d].LinkID = %q, want %q (request order)", ctx, i, id, wantOrder[i])
		}
		resp := iopReqObj(t, fmt.Sprintf("%s.Responses[%d]", ctx, i), elem, "Response")
		if resp == nil {
			continue
		}
		c := iopReqInt(t, fmt.Sprintf("%s.Responses[%d].Response", ctx, i), resp, "Code")
		if c == 1000 {
			if e, has := resp["Error"]; has && e != nil {
				t.Errorf("%s.Responses[%d]: success item carries Error=%v", ctx, i, e)
			}
		}
		out[id] = resp
	}
	return out
}

// iopCheckLegacyLink verifies every required field of PDClient's iOS Link model
// (docs/inventory/apple/reads.md, Shared models: Link).
func iopCheckLegacyLink(t *testing.T, ctx string, l J) {
	t.Helper()
	if vid := iopReqString(t, ctx, l, "VolumeID"); vid == "" {
		t.Errorf("%s: VolumeID is empty", ctx)
	}
	if lid := iopReqString(t, ctx, l, "LinkID"); lid == "" {
		t.Errorf("%s: LinkID is empty", ctx)
	}
	typ := iopReqInt(t, ctx, l, "Type")
	iopCheckEnum(t, ctx+".Type", typ, 1, 2, 3)
	iopReqString(t, ctx, l, "Name")
	iopReqString(t, ctx, l, "Hash")
	st := iopReqInt(t, ctx, l, "State")
	iopCheckEnum(t, ctx+".State", st, 0, 1, 2, 3)
	iopReqInt(t, ctx, l, "Size")
	iopReqString(t, ctx, l, "MIMEType")
	iopReqInt(t, ctx, l, "Attributes")
	iopReqInt(t, ctx, l, "Permissions")
	iopReqString(t, ctx, l, "NodeKey")
	iopReqString(t, ctx, l, "NodePassphrase")
	iopReqString(t, ctx, l, "NodePassphraseSignature")
	iopReqString(t, ctx, l, "SignatureEmail")
	iopReqNumber(t, ctx, l, "CreateTime")
	iopReqNumber(t, ctx, l, "ModifyTime")
	iopReqInt(t, ctx, l, "NbUrls")
	iopReqInt(t, ctx, l, "ActiveUrls")
	iopReqInt(t, ctx, l, "UrlsExpired")
	iopOptString(t, ctx, l, "ParentLinkID")
	iopOptString(t, ctx, l, "NameSignatureEmail")
}

func iopSetupNoPhotoVolume(t *testing.T) *iopEnv {
	t.Helper()
	c, st := newServer(t)
	if _, err := account.Create(st, account.Params{
		Name:     "alice",
		Email:    "alice@example.test",
		Password: []byte("correct horse"),
		MaxSpace: 64 << 20,
	}); err != nil {
		t.Fatal(err)
	}
	if status, res := c.login("alice", "correct horse"); status != http.StatusOK {
		t.Fatalf("login: %d %v", status, res)
	}
	mainVol, _ := c.bootstrap()
	addrs := iopReqArray(t, "GET /core/v4/addresses", iopOK(t, c, "GET", "/core/v4/addresses", nil), "Addresses")
	if len(addrs) == 0 {
		t.Fatal("no addresses returned")
	}
	addr := addrs[0].(J)
	keys := iopReqArray(t, "Address.Keys", addr, "Keys")
	if len(keys) == 0 {
		t.Fatal("no address keys returned")
	}
	return &iopEnv{
		c:           c,
		addrID:      iopReqString(t, "Address", addr, "ID"),
		addrKeyID:   iopReqString(t, "Address.Keys[0]", keys[0].(J), "ID"),
		mainVol:     mainVol,
		rootHashKey: base64.StdEncoding.EncodeToString(randBytes(32)),
	}
}

// iopSetup mirrors CreatePhotoVolumeInteractor: creates the photos volume and
// marks tags-migration finished with the photos root link ID.
func iopSetup(t *testing.T) *iopEnv {
	t.Helper()
	e := iopSetupNoPhotoVolume(t)
	res := iopOK(t, e.c, "POST", "/drive/photos/volumes", J{
		"Share": J{
			"AddressID":           e.addrID,
			"AddressKeyID":        e.addrKeyID,
			"Key":                 "photo-share-key",
			"Passphrase":          "photo-share-pass",
			"PassphraseSignature": "photo-share-sig",
		},
		"Link": J{
			"Name":                    "enc:PhotosRoot",
			"NodeKey":                 "photo-root-key",
			"NodePassphrase":          "photo-root-pass",
			"NodePassphraseSignature": "photo-root-pass-sig",
			"NodeHashKey":             e.rootHashKey,
		},
	})
	vol := iopReqObj(t, "POST /drive/photos/volumes", res, "Volume")
	if vol == nil {
		t.Fatalf("missing Volume: %v", res)
	}
	iopCheckVolume(t, "CreatePhotoVolume.Volume", vol)
	sh := iopReqObj(t, "Volume", vol, "Share")
	e.pv = iopReqString(t, "Volume", vol, "VolumeID")
	e.photoShareID = iopReqString(t, "Volume.Share", sh, "ShareID")
	e.rootID = iopReqString(t, "Volume.Share", sh, "LinkID")

	now := time.Now().Unix()
	iopOK(t, e.c, "POST", "/drive/photos/volumes/"+e.pv+"/tags-migration", J{
		"Finished": true,
		"Anchor": J{
			"LastProcessedLinkID":      e.rootID,
			"LastProcessedCaptureTime": now,
			"CurrentTimestamp":         now,
			"ClientUID":                "ios-backup-client",
		},
	})
	return e
}

// iopUploadPhoto runs the 5-step Drive SDK upload flow used by iOS ProtonPhotosClient:
// draft creation, verification fetch, separate /drive/blocks calls for the content
// block and type-1/type-2 thumbnails, storage uploads, and revision commit with Photo.
func iopUploadPhoto(t *testing.T, e *iopEnv, parentID, parentHashKey, name string, capture int64, content []byte, mainPhotoLinkID string, tags []int) iopUploaded {
	t.Helper()
	vp := "/drive/v2/volumes/" + e.pv
	nameHash := iopNameHash(parentHashKey, name)
	contentHash := iopContentHash(parentHashKey, content)
	ckp := randBytes(96)
	verCode := ckp[len(ckp)-32:]
	thumb1 := randBytes(256)
	thumb2 := randBytes(512)

	draft := iopOK(t, e.c, "POST", vp+"/files", J{
		"ParentLinkID":              parentID,
		"Name":                      "enc:" + name,
		"Hash":                      nameHash,
		"MIMEType":                  "image/jpeg",
		"ClientUID":                 "ios-backup-client",
		"IntendedUploadSize":        len(content),
		"NodeKey":                   "photo-node-key",
		"NodePassphrase":            "photo-node-pass",
		"NodePassphraseSignature":   "photo-node-pass-sig",
		"ContentKeyPacket":          base64.StdEncoding.EncodeToString(ckp),
		"ContentKeyPacketSignature": "photo-ckp-sig",
		"SignatureAddress":          "alice@example.test",
	})
	fileObj := iopReqObj(t, "POST /files", draft, "File")
	if fileObj == nil {
		t.Fatalf("missing File in draft response: %v", draft)
	}
	linkID := iopReqString(t, "File", fileObj, "ID")
	revID := iopReqString(t, "File", fileObj, "RevisionID")

	ver := iopOK(t, e.c, "GET", vp+"/links/"+linkID+"/revisions/"+revID+"/verification", nil)
	if got := iopReqString(t, "verification", ver, "VerificationCode"); got != base64.StdEncoding.EncodeToString(verCode) {
		t.Fatalf("VerificationCode = %q, want %q", got, base64.StdEncoding.EncodeToString(verCode))
	}
	if got := iopReqString(t, "verification", ver, "ContentKeyPacket"); got != base64.StdEncoding.EncodeToString(ckp) {
		t.Fatalf("ContentKeyPacket mismatch")
	}

	bSum := sha256.Sum256(content)
	upBlock := iopOK(t, e.c, "POST", "/drive/blocks", J{
		"AddressID":  e.addrID,
		"VolumeID":   e.pv,
		"LinkID":     linkID,
		"RevisionID": revID,
		"BlockList": []J{{
			"Index":        1,
			"Size":         len(content),
			"EncSignature": "enc-block-sig",
			"Hash":         base64.StdEncoding.EncodeToString(bSum[:]),
			"Verifier":     J{"Token": xor32(verCode, content)},
		}},
		"ThumbnailList": []J{},
	})
	upLinks := iopReqArray(t, "POST /drive/blocks (block)", upBlock, "UploadLinks")
	iopReqArray(t, "POST /drive/blocks (block)", upBlock, "ThumbnailLinks")
	if len(upLinks) != 1 {
		t.Fatalf("UploadLinks len = %d, want 1", len(upLinks))
	}
	bl0 := upLinks[0].(J)
	bareURL := iopReqString(t, "UploadLinks[0]", bl0, "BareURL")
	iopReqString(t, "UploadLinks[0]", bl0, "URL")
	tok := iopReqString(t, "UploadLinks[0]", bl0, "Token")
	if status, body := e.c.storage("POST", bareURL, tok, content); status != http.StatusOK {
		t.Fatalf("upload content block: %d %s", status, body)
	}

	for _, th := range []struct {
		typ  int64
		data []byte
	}{{1, thumb1}, {2, thumb2}} {
		tSum := sha256.Sum256(th.data)
		upThumb := iopOK(t, e.c, "POST", "/drive/blocks", J{
			"AddressID":  e.addrID,
			"VolumeID":   e.pv,
			"LinkID":     linkID,
			"RevisionID": revID,
			"BlockList":  []J{},
			"ThumbnailList": []J{{
				"Size": len(th.data),
				"Type": th.typ,
				"Hash": base64.StdEncoding.EncodeToString(tSum[:]),
			}},
		})
		iopReqArray(t, "POST /drive/blocks (thumb)", upThumb, "UploadLinks")
		thLinks := iopReqArray(t, "POST /drive/blocks (thumb)", upThumb, "ThumbnailLinks")
		if len(thLinks) != 1 {
			t.Fatalf("ThumbnailLinks len = %d, want 1", len(thLinks))
		}
		tl0 := thLinks[0].(J)
		if gotType := iopReqInt(t, "ThumbnailLinks[0]", tl0, "ThumbnailType"); gotType != th.typ {
			t.Errorf("ThumbnailType = %d, want %d", gotType, th.typ)
		}
		tURL := iopReqString(t, "ThumbnailLinks[0]", tl0, "BareURL")
		iopReqString(t, "ThumbnailLinks[0]", tl0, "URL")
		tTok := iopReqString(t, "ThumbnailLinks[0]", tl0, "Token")
		if status, body := e.c.storage("POST", tURL, tTok, th.data); status != http.StatusOK {
			t.Fatalf("upload thumbnail type %d: %d %s", th.typ, status, body)
		}
	}

	if tags == nil {
		tags = []int{}
	}
	photoMeta := J{
		"CaptureTime": capture,
		"ContentHash": contentHash,
		"Tags":        tags,
	}
	if mainPhotoLinkID != "" {
		photoMeta["MainPhotoLinkID"] = mainPhotoLinkID
	}
	iopOK(t, e.c, "PUT", vp+"/files/"+linkID+"/revisions/"+revID, J{
		"ManifestSignature": "manifest-sig",
		"SignatureAddress":  "alice@example.test",
		"XAttr":             "enc:xattr",
		"ChecksumVerified":  true,
		"Photo":             photoMeta,
	})

	return iopUploaded{
		linkID:      linkID,
		revID:       revID,
		nameHash:    nameHash,
		contentHash: contentHash,
		block:       content,
		thumb1:      thumb1,
		thumb2:      thumb2,
	}
}

func iopCreateAlbum(t *testing.T, e *iopEnv, name, albumHashKey string) (string, string) {
	t.Helper()
	nameHash := iopNameHash(e.rootHashKey, name)
	res := iopOK(t, e.c, "POST", "/drive/photos/volumes/"+e.pv+"/albums", J{
		"Locked": false,
		"Link": J{
			"Name":                    "enc:" + name,
			"Hash":                    nameHash,
			"NodePassphrase":          "album-pass",
			"NodePassphraseSignature": "album-pass-sig",
			"SignatureEmail":          "alice@example.test",
			"NodeKey":                 "album-node-key",
			"NodeHashKey":             albumHashKey,
		},
	})
	album := iopReqObj(t, "POST /albums", res, "Album")
	if album == nil {
		t.Fatalf("missing Album in create response: %v", res)
	}
	link := iopReqObj(t, "POST /albums.Album", album, "Link")
	if link == nil {
		t.Fatalf("missing Album.Link in create response: %v", res)
	}
	id := iopReqString(t, "POST /albums.Album.Link", link, "LinkID")
	if id == "" {
		t.Fatalf("empty Album.Link.LinkID: %v", res)
	}
	return id, nameHash
}

// TestIOSPhotos_CreateVolume checks POST /drive/photos/volumes and GET /drive/volumes
// against PDClient's Volume Codable model and singleton 2500 rule
// (docs/inventory/apple/photos.md POST /drive/photos/volumes, reads.md Volume, server-behavior.md 2.3).
func TestIOSPhotos_CreateVolume(t *testing.T) {
	e := iopSetupNoPhotoVolume(t)
	body := J{
		"Share": J{
			"AddressID":           e.addrID,
			"AddressKeyID":        e.addrKeyID,
			"Key":                 "photo-share-key",
			"Passphrase":          "photo-share-pass",
			"PassphraseSignature": "photo-share-sig",
		},
		"Link": J{
			"Name":                    "enc:PhotosRoot",
			"NodeKey":                 "photo-root-key",
			"NodePassphrase":          "photo-root-pass",
			"NodePassphraseSignature": "photo-root-pass-sig",
			"NodeHashKey":             e.rootHashKey,
		},
	}
	res := iopOK(t, e.c, "POST", "/drive/photos/volumes", body)
	vol := iopReqObj(t, "POST /drive/photos/volumes", res, "Volume")
	if vol == nil {
		t.Fatalf("missing Volume: %v", res)
	}
	iopCheckVolume(t, "CreatePhotoVolume.Volume", vol)
	if got := iopReqInt(t, "Volume", vol, "Type"); got != 2 {
		t.Errorf("Volume.Type = %d, want 2 (photo)", got)
	}
	if st, ok := iopOptInt(t, "Volume", vol, "State"); !ok || st != 1 {
		t.Errorf("Volume.State = %d (present=%v), want 1 (active)", st, ok)
	}
	pvID := iopReqString(t, "Volume", vol, "VolumeID")

	// Creating a second photos volume must answer HTTP 422 with Code 2500.
	iopErr(t, e.c, "POST", "/drive/photos/volumes", body, http.StatusUnprocessableEntity, 2500)

	// GET /drive/volumes must list both the main volume and the photo volume with all required fields.
	listed := iopOK(t, e.c, "GET", "/drive/volumes", nil)
	vols := iopReqArray(t, "GET /drive/volumes", listed, "Volumes")
	var sawMain, sawPhoto bool
	for i, raw := range vols {
		vm, ok := raw.(J)
		if !ok {
			t.Errorf("Volumes[%d] has type %T, want object", i, raw)
			continue
		}
		iopCheckVolume(t, fmt.Sprintf("Volumes[%d]", i), vm)
		id := iopReqString(t, fmt.Sprintf("Volumes[%d]", i), vm, "VolumeID")
		typ := iopReqInt(t, fmt.Sprintf("Volumes[%d]", i), vm, "Type")
		if id == e.mainVol && typ == 1 {
			sawMain = true
		}
		if id == pvID && typ == 2 {
			sawPhoto = true
		}
	}
	if !sawMain || !sawPhoto {
		t.Fatalf("GET /drive/volumes missing volumes: sawMain=%v sawPhoto=%v vols=%v", sawMain, sawPhoto, vols)
	}
}

// TestIOSPhotos_ShareLookup checks GET /drive/shares?ShareType=4&ShowAll=0 and the
// follow-up GET /drive/shares/{shareID} used during iOS photos bootstrap
// (docs/inventory/apple/photos.md GET /drive/shares (photo share lookup)).
func TestIOSPhotos_ShareLookup(t *testing.T) {
	e := iopSetupNoPhotoVolume(t)

	// Before a photos volume exists, ShareType=4 returns an empty Shares array.
	before := iopOK(t, e.c, "GET", "/drive/shares?ShareType=4&ShowAll=0", nil)
	if shares := iopReqArray(t, "GET /drive/shares (before)", before, "Shares"); len(shares) != 0 {
		t.Fatalf("expected 0 photo shares before creation, got %d: %v", len(shares), shares)
	}

	e = iopSetup(t)
	after := iopOK(t, e.c, "GET", "/drive/shares?ShareType=4&ShowAll=0", nil)
	shares := iopReqArray(t, "GET /drive/shares (after)", after, "Shares")
	if len(shares) != 1 {
		t.Fatalf("expected 1 photo share, got %d: %v", len(shares), shares)
	}
	sh := shares[0].(J)
	if sid := iopReqString(t, "Shares[0]", sh, "ShareID"); sid != e.photoShareID {
		t.Errorf("ShareID = %q, want %q", sid, e.photoShareID)
	}
	if vid := iopReqString(t, "Shares[0]", sh, "VolumeID"); vid != e.pv {
		t.Errorf("VolumeID = %q, want %q", vid, e.pv)
	}
	typ := iopReqInt(t, "Shares[0]", sh, "Type")
	iopCheckEnum(t, "Shares[0].Type", typ, 1, 2, 3, 4)
	if typ != 4 {
		t.Errorf("Type = %d, want 4 (photos)", typ)
	}
	st := iopReqInt(t, "Shares[0]", sh, "State")
	iopCheckEnum(t, "Shares[0].State", st, 1, 2, 3, 6)
	if st != 1 {
		t.Errorf("State = %d, want 1 (active)", st)
	}
	if creator := iopReqString(t, "Shares[0]", sh, "Creator"); creator != "alice@example.test" {
		t.Errorf("Creator = %q, want alice@example.test", creator)
	}
	if lid := iopReqString(t, "Shares[0]", sh, "LinkID"); lid != e.rootID {
		t.Errorf("LinkID = %q, want %q", lid, e.rootID)
	}
	vt := iopReqInt(t, "Shares[0]", sh, "VolumeType")
	iopCheckEnum(t, "Shares[0].VolumeType", vt, 1, 2)
	if vt != 2 {
		t.Errorf("VolumeType = %d, want 2 (photo)", vt)
	}
	if locked, ok := iopOptBool(t, "Shares[0]", sh, "Locked"); ok && locked {
		t.Errorf("Locked = true, want false for active photo share")
	}
	iopOptNumber(t, "Shares[0]", sh, "CreateTime")
	iopOptNumber(t, "Shares[0]", sh, "ModifyTime")

	// Client.getPhotosRoot then fetches the share itself via GET /drive/shares/{shareID}.
	full := iopOK(t, e.c, "GET", "/drive/shares/"+e.photoShareID, nil)
	iopReqInt(t, "GET /drive/shares/{id}", full, "Flags")
	iopReqString(t, "GET /drive/shares/{id}", full, "ShareID")
	iopReqString(t, "GET /drive/shares/{id}", full, "VolumeID")
	iopReqString(t, "GET /drive/shares/{id}", full, "LinkID")
	iopReqString(t, "GET /drive/shares/{id}", full, "Creator")
	iopReqString(t, "GET /drive/shares/{id}", full, "Key")
	iopReqString(t, "GET /drive/shares/{id}", full, "Passphrase")
	iopReqString(t, "GET /drive/shares/{id}", full, "PassphraseSignature")
	fullType := iopReqInt(t, "GET /drive/shares/{id}", full, "Type")
	iopCheckEnum(t, "GET /drive/shares/{id}.Type", fullType, 0, 1, 2, 3, 4)
	if fullType != 4 {
		t.Errorf("Share.Type = %d, want 4", fullType)
	}
}

// TestIOSPhotos_SDKPhotosShareBootstrap checks the SDK route GET /drive/v2/shares/photos
// before and after creating the photos volume
// (docs/inventory/apple/photos.md "Calls made through the SDK").
func TestIOSPhotos_SDKPhotosShareBootstrap(t *testing.T) {
	e := iopSetupNoPhotoVolume(t)
	iopErr(t, e.c, "GET", "/drive/v2/shares/photos", nil, http.StatusUnprocessableEntity, 2501)

	e = iopSetup(t)
	res := iopOK(t, e.c, "GET", "/drive/v2/shares/photos", nil)
	if vol := iopReqObj(t, "v2/shares/photos", res, "Volume"); vol != nil {
		if vid := iopReqString(t, "Volume", vol, "VolumeID"); vid != e.pv {
			t.Errorf("VolumeID = %q, want %q", vid, e.pv)
		}
		iopReqInt(t, "Volume", vol, "UsedSpace")
	}
	if sh := iopReqObj(t, "v2/shares/photos", res, "Share"); sh != nil {
		if sid := iopReqString(t, "Share", sh, "ShareID"); sid != e.photoShareID {
			t.Errorf("ShareID = %q, want %q", sid, e.photoShareID)
		}
		iopReqString(t, "Share", sh, "CreatorEmail")
		iopReqString(t, "Share", sh, "Key")
		iopReqString(t, "Share", sh, "Passphrase")
		iopReqString(t, "Share", sh, "PassphraseSignature")
		iopReqString(t, "Share", sh, "AddressID")
	}
	if ln := iopReqObj(t, "v2/shares/photos", res, "Link"); ln != nil {
		if base := iopReqObj(t, "Link", ln, "Link"); base != nil {
			if lid := iopReqString(t, "Link.Link", base, "LinkID"); lid != e.rootID {
				t.Errorf("Link.LinkID = %q, want %q", lid, e.rootID)
			}
			if typ := iopReqInt(t, "Link.Link", base, "Type"); typ != 1 {
				t.Errorf("Link.Type = %d, want 1", typ)
			}
		}
		if folder := iopReqObj(t, "Link", ln, "Folder"); folder != nil {
			if hk := iopReqString(t, "Link.Folder", folder, "NodeHashKey"); hk != e.rootHashKey {
				t.Errorf("NodeHashKey = %q, want %q", hk, e.rootHashKey)
			}
		}
	}
}

// TestIOSPhotos_SDKUploadDownloadAndThumbnails exercises the full SDK photo upload
// (content block + type-1 thumbnail + type-2 preview), revision download, and
// POST /drive/volumes/{volumeID}/thumbnails
// (docs/inventory/apple/photos.md "Calls made through the SDK", writes.md Appendix A).
func TestIOSPhotos_SDKUploadDownloadAndThumbnails(t *testing.T) {
	e := iopSetup(t)
	content := randBytes(4096)
	up := iopUploadPhoto(t, e, e.rootID, e.rootHashKey, "IMG_0001.HEIC", 1700000100, content, "", []int{3})

	// Download revision metadata and verify block + both thumbnails.
	revRes := iopOK(t, e.c, "GET", "/drive/v2/volumes/"+e.pv+"/files/"+up.linkID+"/revisions/"+up.revID, nil)
	rev := iopReqObj(t, "GET revision", revRes, "Revision")
	if rev == nil {
		t.Fatalf("missing Revision: %v", revRes)
	}
	if id := iopReqString(t, "Revision", rev, "ID"); id != up.revID {
		t.Errorf("Revision.ID = %q, want %q", id, up.revID)
	}
	wantSize := int64(len(up.block) + len(up.thumb1) + len(up.thumb2))
	if sz := iopReqInt(t, "Revision", rev, "Size"); sz != wantSize {
		t.Errorf("Revision.Size = %d, want %d", sz, wantSize)
	}
	if thFlag := iopReqInt(t, "Revision", rev, "Thumbnail"); thFlag != 1 {
		t.Errorf("Revision.Thumbnail = %d, want integer 1", thFlag)
	}

	blocks := iopReqArray(t, "Revision", rev, "Blocks")
	if len(blocks) != 1 {
		t.Fatalf("Revision.Blocks len = %d, want 1", len(blocks))
	}
	b0 := blocks[0].(J)
	if idx := iopReqInt(t, "Blocks[0]", b0, "Index"); idx != 1 {
		t.Errorf("Blocks[0].Index = %d, want 1", idx)
	}
	wantSum := sha256.Sum256(up.block)
	if h := iopReqString(t, "Blocks[0]", b0, "Hash"); h != base64.StdEncoding.EncodeToString(wantSum[:]) {
		t.Errorf("Blocks[0].Hash mismatch")
	}
	bURL := iopReqString(t, "Blocks[0]", b0, "BareURL")
	bTok := iopReqString(t, "Blocks[0]", b0, "Token")
	if status, gotBytes := e.c.storage("GET", bURL, bTok, nil); status != http.StatusOK || !bytes.Equal(gotBytes, up.block) {
		t.Fatalf("download photo block: status=%d equal=%v", status, bytes.Equal(gotBytes, up.block))
	}

	thumbs := iopReqArray(t, "Revision", rev, "Thumbnails")
	if len(thumbs) != 2 {
		t.Fatalf("Revision.Thumbnails len = %d, want 2 (type 1 and type 2)", len(thumbs))
	}
	byType := map[int64]string{}
	for i, raw := range thumbs {
		tm := raw.(J)
		tid := iopReqString(t, fmt.Sprintf("Thumbnails[%d]", i), tm, "ThumbnailID")
		tt := iopReqInt(t, fmt.Sprintf("Thumbnails[%d]", i), tm, "Type")
		iopReqString(t, fmt.Sprintf("Thumbnails[%d]", i), tm, "Hash")
		iopReqInt(t, fmt.Sprintf("Thumbnails[%d]", i), tm, "Size")
		byType[tt] = tid
	}
	if byType[1] == "" || byType[2] == "" {
		t.Fatalf("missing type 1 or type 2 thumbnail ID: %v", byType)
	}

	// SDK downloadThumbnails calls POST /drive/volumes/{volumeID}/thumbnails.
	thRes := iopOK(t, e.c, "POST", "/drive/volumes/"+e.pv+"/thumbnails", J{
		"ThumbnailIDs": []string{byType[1], byType[2], "missing-thumb"},
	})
	dlThumbs := iopReqArray(t, "POST /thumbnails", thRes, "Thumbnails")
	dlErrs := iopReqArray(t, "POST /thumbnails", thRes, "Errors")
	if len(dlThumbs) != 2 || len(dlErrs) != 1 {
		t.Fatalf("POST /thumbnails: got %d thumbs, %d errs; body=%v", len(dlThumbs), len(dlErrs), thRes)
	}
	wantByID := map[string][]byte{byType[1]: up.thumb1, byType[2]: up.thumb2}
	for i, raw := range dlThumbs {
		item := raw.(J)
		tid := iopReqString(t, fmt.Sprintf("Thumbnails[%d]", i), item, "ThumbnailID")
		u := iopReqString(t, fmt.Sprintf("Thumbnails[%d]", i), item, "BareURL")
		tok := iopReqString(t, fmt.Sprintf("Thumbnails[%d]", i), item, "Token")
		status, got := e.c.storage("GET", u, tok, nil)
		if status != http.StatusOK || !bytes.Equal(got, wantByID[tid]) {
			t.Fatalf("download thumbnail %s: status=%d equal=%v", tid, status, bytes.Equal(got, wantByID[tid]))
		}
	}
}

// TestIOSPhotos_SDKPhotoLinkDetails checks POST /drive/photos/volumes/{volumeID}/links
// for a main photo, related photo, album, root folder, and unknown ID
// (docs/inventory/apple/photos.md "Calls made through the SDK", server-behavior.md 6.5).
func TestIOSPhotos_SDKPhotoLinkDetails(t *testing.T) {
	e := iopSetup(t)
	mainPhoto := iopUploadPhoto(t, e, e.rootID, e.rootHashKey, "IMG_0010.HEIC", 1700000100, []byte("main-photo-bytes"), "", []int{1, 6})
	relPhoto := iopUploadPhoto(t, e, e.rootID, e.rootHashKey, "IMG_0010.MOV", 1700000100, []byte("live-video-bytes"), mainPhoto.linkID, nil)

	albumHashKey := base64.StdEncoding.EncodeToString(randBytes(32))
	albumID, _ := iopCreateAlbum(t, e, "Portraits", albumHashKey)
	albumNameHash := iopNameHash(albumHashKey, "IMG_0010.HEIC")
	albumContentHash := iopContentHash(albumHashKey, mainPhoto.block)
	iopOK(t, e.c, "POST", "/drive/photos/volumes/"+e.pv+"/albums/"+albumID+"/add-multiple", J{
		"AlbumData": []J{
			{
				"LinkID":             mainPhoto.linkID,
				"Hash":               albumNameHash,
				"Name":               "album-enc:IMG_0010.HEIC",
				"NameSignatureEmail": "alice@example.test",
				"NodePassphrase":     "album-pass-main",
				"ContentHash":        albumContentHash,
			},
			{
				"LinkID":             relPhoto.linkID,
				"Hash":               iopNameHash(albumHashKey, "IMG_0010.MOV"),
				"Name":               "album-enc:IMG_0010.MOV",
				"NameSignatureEmail": "alice@example.test",
				"NodePassphrase":     "album-pass-rel",
				"ContentHash":        iopContentHash(albumHashKey, relPhoto.block),
			},
		},
	}, 1001)

	res := iopOK(t, e.c, "POST", "/drive/photos/volumes/"+e.pv+"/links", J{
		"LinkIDs": []string{mainPhoto.linkID, relPhoto.linkID, albumID, e.rootID, "unknown-link"},
	})
	items := iopReqArray(t, "POST /photos/volumes/{v}/links", res, "Links")
	if len(items) != 4 {
		t.Fatalf("Links len = %d, want 4 (unknown link omitted); body=%v", len(items), res)
	}
	byID := map[string]J{}
	for i, raw := range items {
		m := raw.(J)
		base := iopReqObj(t, fmt.Sprintf("Links[%d]", i), m, "Link")
		if base == nil {
			continue
		}
		id := iopReqString(t, fmt.Sprintf("Links[%d].Link", i), base, "LinkID")
		iopReqInt(t, fmt.Sprintf("Links[%d].Link", i), base, "Type")
		iopReqInt(t, fmt.Sprintf("Links[%d].Link", i), base, "State")
		iopReqNumber(t, fmt.Sprintf("Links[%d].Link", i), base, "CreateTime")
		iopReqNumber(t, fmt.Sprintf("Links[%d].Link", i), base, "ModifyTime")
		byID[id] = m
	}

	// Main photo checks.
	mp := iopReqObj(t, "mainPhoto", byID[mainPhoto.linkID], "Photo")
	if mp != nil {
		if ct := iopReqInt(t, "mainPhoto.Photo", mp, "CaptureTime"); ct != 1700000100 {
			t.Errorf("CaptureTime = %d, want 1700000100", ct)
		}
		if ch := iopReqString(t, "mainPhoto.Photo", mp, "ContentHash"); ch != mainPhoto.contentHash {
			t.Errorf("ContentHash = %q, want %q", ch, mainPhoto.contentHash)
		}
		if mp["MainPhotoLinkID"] != nil {
			t.Errorf("MainPhotoLinkID = %v, want nil", mp["MainPhotoLinkID"])
		}
		tags := iopCheckIntArray(t, "mainPhoto.Photo.Tags", mp["Tags"], 0, 9)
		if !slices.Equal(tags, []int64{1, 6}) {
			t.Errorf("Tags = %v, want [1 6]", tags)
		}
		rels := iopReqArray(t, "mainPhoto.Photo", mp, "RelatedPhotosLinkIDs")
		if len(rels) != 1 || rels[0] != relPhoto.linkID {
			t.Errorf("RelatedPhotosLinkIDs = %v, want [%s]", rels, relPhoto.linkID)
		}
		albs := iopReqArray(t, "mainPhoto.Photo", mp, "Albums")
		if len(albs) != 1 {
			t.Fatalf("Photo.Albums len = %d, want 1", len(albs))
		}
		al0 := albs[0].(J)
		if aid := iopReqString(t, "Photo.Albums[0]", al0, "AlbumLinkID"); aid != albumID {
			t.Errorf("AlbumLinkID = %q, want %q", aid, albumID)
		}
		if ah := iopReqString(t, "Photo.Albums[0]", al0, "Hash"); ah != albumNameHash {
			t.Errorf("Photo.Albums[0].Hash = %q, want %q", ah, albumNameHash)
		}
		if ach := iopReqString(t, "Photo.Albums[0]", al0, "ContentHash"); ach != albumContentHash {
			t.Errorf("Photo.Albums[0].ContentHash = %q, want %q", ach, albumContentHash)
		}
		iopReqNumber(t, "Photo.Albums[0]", al0, "AddedTime")
		if ar := iopReqObj(t, "mainPhoto.Photo", mp, "ActiveRevision"); ar != nil {
			iopReqString(t, "ActiveRevision", ar, "RevisionID")
			iopReqNumber(t, "ActiveRevision", ar, "CreateTime")
			iopReqInt(t, "ActiveRevision", ar, "EncryptedSize")
		}
	}

	// Related photo checks.
	if rp := iopReqObj(t, "relPhoto", byID[relPhoto.linkID], "Photo"); rp != nil {
		if mid := iopReqString(t, "relPhoto.Photo", rp, "MainPhotoLinkID"); mid != mainPhoto.linkID {
			t.Errorf("MainPhotoLinkID = %q, want %q", mid, mainPhoto.linkID)
		}
	}

	// Album link checks.
	if al := byID[albumID]; al != nil {
		if typ := iopReqInt(t, "album.Link", al["Link"].(J), "Type"); typ != 3 {
			t.Errorf("album Link.Type = %d, want 3", typ)
		}
		if ao := iopReqObj(t, "album", al, "Album"); ao != nil {
			iopReqBool(t, "album.Album", ao, "Locked")
			iopReqNumber(t, "album.Album", ao, "LastActivityTime")
			if pc := iopReqInt(t, "album.Album", ao, "PhotoCount"); pc != 1 {
				t.Errorf("PhotoCount = %d, want 1", pc)
			}
			if hk := iopReqString(t, "album.Album", ao, "NodeHashKey"); hk != albumHashKey {
				t.Errorf("NodeHashKey = %q, want %q", hk, albumHashKey)
			}
		}
	}

	// Root folder check.
	if rt := byID[e.rootID]; rt != nil {
		if fo := iopReqObj(t, "root", rt, "Folder"); fo != nil {
			if hk := iopReqString(t, "root.Folder", fo, "NodeHashKey"); hk != e.rootHashKey {
				t.Errorf("root NodeHashKey = %q, want %q", hk, e.rootHashKey)
			}
		}
	}
}

// TestIOSPhotos_TimelineListingAndPaging checks GET /drive/volumes/{volumeID}/photos:
// Codable Photo fields, newest-first ordering, empty-page termination, and Tag filter
// (docs/inventory/apple/photos.md GET /drive/volumes/{volumeID}/photos).
func TestIOSPhotos_TimelineListingAndPaging(t *testing.T) {
	e := iopSetup(t)

	// Empty-volume probe (TagsMigrationFinishChecker sends PageSize=1).
	empty := iopOK(t, e.c, "GET", "/drive/volumes/"+e.pv+"/photos?PageSize=1", nil)
	if ps := iopReqArray(t, "empty timeline", empty, "Photos"); len(ps) != 0 {
		t.Fatalf("empty timeline len = %d, want 0", len(ps))
	}

	p1 := iopUploadPhoto(t, e, e.rootID, e.rootHashKey, "p1.jpg", 1700000100, []byte("photo-1"), "", nil)
	p2 := iopUploadPhoto(t, e, e.rootID, e.rootHashKey, "p2.heic", 1700000200, []byte("photo-2"), "", []int{3})
	p2r := iopUploadPhoto(t, e, e.rootID, e.rootHashKey, "p2.mov", 1700000200, []byte("photo-2-mov"), p2.linkID, nil)
	p3 := iopUploadPhoto(t, e, e.rootID, e.rootHashKey, "p3.png", 1700000300, []byte("photo-3"), "", []int{1, 5})

	// Full page: newest capture time first; related photo nested, not top-level.
	all := iopOK(t, e.c, "GET", "/drive/volumes/"+e.pv+"/photos?PageSize=500", nil)
	photos := iopReqArray(t, "timeline", all, "Photos")
	if len(photos) != 3 {
		t.Fatalf("timeline len = %d, want 3; body=%v", len(photos), all)
	}
	wantOrder := []string{p3.linkID, p2.linkID, p1.linkID}
	for i, raw := range photos {
		pm := raw.(J)
		iopCheckPhotoItem(t, fmt.Sprintf("Photos[%d]", i), pm, false)
		if got := pm["LinkID"]; got != wantOrder[i] {
			t.Errorf("Photos[%d].LinkID = %v, want %s", i, got, wantOrder[i])
		}
	}
	relArr := iopReqArray(t, "Photos[1]", photos[1].(J), "RelatedPhotos")
	if len(relArr) != 1 || relArr[0].(J)["LinkID"] != p2r.linkID || relArr[0].(J)["ContentHash"] != p2r.contentHash {
		t.Fatalf("p2 RelatedPhotos = %v, want %s", relArr, p2r.linkID)
	}
	p3Tags := iopCheckIntArray(t, "Photos[0].Tags", photos[0].(J)["Tags"], 0, 9)
	if !slices.Equal(p3Tags, []int64{1, 5}) {
		t.Errorf("p3 Tags = %v, want [1 5]", p3Tags)
	}

	// Cursor paging must terminate with an empty Photos array (iOS: hasMore = !photos.isEmpty).
	page1 := iopReqArray(t, "page 1", iopOK(t, e.c, "GET", "/drive/volumes/"+e.pv+"/photos?PageSize=2", nil), "Photos")
	if len(page1) != 2 || page1[0].(J)["LinkID"] != p3.linkID || page1[1].(J)["LinkID"] != p2.linkID {
		t.Fatalf("page 1 = %v", page1)
	}
	page2 := iopReqArray(t, "page 2", iopOK(t, e.c, "GET", "/drive/volumes/"+e.pv+"/photos?PageSize=2&PreviousPageLastLinkID="+p2.linkID, nil), "Photos")
	if len(page2) != 1 || page2[0].(J)["LinkID"] != p1.linkID {
		t.Fatalf("page 2 = %v", page2)
	}
	page3 := iopReqArray(t, "page 3", iopOK(t, e.c, "GET", "/drive/volumes/"+e.pv+"/photos?PageSize=2&PreviousPageLastLinkID="+p1.linkID, nil), "Photos")
	if len(page3) != 0 {
		t.Fatalf("terminating page = %v, want empty array", page3)
	}

	// Tag query filter (Tag=1 screenshots).
	filtered := iopReqArray(t, "Tag=1", iopOK(t, e.c, "GET", "/drive/volumes/"+e.pv+"/photos?PageSize=500&Tag=1", nil), "Photos")
	if len(filtered) != 1 || filtered[0].(J)["LinkID"] != p3.linkID {
		t.Fatalf("Tag=1 filter = %v, want [%s]", filtered, p3.linkID)
	}
}

// TestIOSPhotos_DuplicatesByContentHash checks POST /drive/volumes/{volumeID}/photos/duplicates
// across active, trashed, and draft links, ContentHash comparison, and a 150-hash batch
// (docs/inventory/apple/photos.md POST /drive/volumes/{volumeID}/photos/duplicates).
func TestIOSPhotos_DuplicatesByContentHash(t *testing.T) {
	e := iopSetup(t)
	contentA := []byte("unique-image-payload-A")
	contentB := []byte("unique-image-payload-B")
	pActive := iopUploadPhoto(t, e, e.rootID, e.rootHashKey, "IMG_1001.JPG", 1700000100, contentA, "", nil)
	pTrashed := iopUploadPhoto(t, e, e.rootID, e.rootHashKey, "IMG_1002.JPG", 1700000200, contentB, "", nil)
	iopOK(t, e.c, "POST", "/drive/v2/volumes/"+e.pv+"/trash_multiple", J{"LinkIDs": []string{pTrashed.linkID}}, 1001)

	// Uncommitted draft link with ClientUID (LinkState=0).
	draftHash := iopNameHash(e.rootHashKey, "IMG_1003.JPG")
	draftRes := iopOK(t, e.c, "POST", "/drive/v2/volumes/"+e.pv+"/files", J{
		"ParentLinkID":              e.rootID,
		"Name":                      "enc:IMG_1003.JPG",
		"Hash":                      draftHash,
		"MIMEType":                  "image/jpeg",
		"ClientUID":                 "ios-device-42",
		"NodeKey":                   "k",
		"NodePassphrase":            "p",
		"NodePassphraseSignature":   "s",
		"ContentKeyPacket":          base64.StdEncoding.EncodeToString(randBytes(64)),
		"ContentKeyPacketSignature": "cks",
		"SignatureAddress":          "alice@example.test",
	})
	draftID := iopReqString(t, "draft File", iopReqObj(t, "draft", draftRes, "File"), "ID")

	// Send a full 150-hash batch as iOS PhotoNameConflictsInteractor does.
	batch := make([]string, 0, 150)
	batch = append(batch, pActive.nameHash, pTrashed.nameHash, draftHash)
	for i := len(batch); i < 150; i++ {
		batch = append(batch, iopNameHash(e.rootHashKey, fmt.Sprintf("missing-%d.jpg", i)))
	}
	res := iopOK(t, e.c, "POST", "/drive/volumes/"+e.pv+"/photos/duplicates", J{"NameHashes": batch})
	dups := iopReqArray(t, "POST /photos/duplicates", res, "DuplicateHashes")
	if len(dups) != 3 {
		t.Fatalf("DuplicateHashes len = %d, want 3; body=%v", len(dups), res)
	}

	byHash := map[string]J{}
	for i, raw := range dups {
		dm := raw.(J)
		iopCheckDuplicateItem(t, fmt.Sprintf("DuplicateHashes[%d]", i), dm)
		byHash[dm["Hash"].(string)] = dm
	}

	// Active duplicate: both Hash and ContentHash match local values; different content does not.
	activeDup := byHash[pActive.nameHash]
	if activeDup == nil {
		t.Fatalf("missing active duplicate %s", pActive.nameHash)
	}
	if st, ok := iopOptInt(t, "activeDup", activeDup, "LinkState"); !ok || st != 1 {
		t.Errorf("activeDup LinkState = %d (ok=%v), want 1", st, ok)
	}
	if lid, _ := iopOptString(t, "activeDup", activeDup, "LinkID"); lid != pActive.linkID {
		t.Errorf("activeDup LinkID = %q, want %q", lid, pActive.linkID)
	}
	gotCH, ok := iopOptString(t, "activeDup", activeDup, "ContentHash")
	if !ok || gotCH != iopContentHash(e.rootHashKey, contentA) {
		t.Errorf("activeDup ContentHash = %q, want %q", gotCH, iopContentHash(e.rootHashKey, contentA))
	}
	if gotCH == iopContentHash(e.rootHashKey, contentB) {
		t.Errorf("ContentHash failed to distinguish different file contents")
	}

	// Trashed duplicate: LinkState=2 with ContentHash preserved.
	trashedDup := byHash[pTrashed.nameHash]
	if trashedDup == nil {
		t.Fatalf("missing trashed duplicate %s", pTrashed.nameHash)
	}
	if st, ok := iopOptInt(t, "trashedDup", trashedDup, "LinkState"); !ok || st != 2 {
		t.Errorf("trashedDup LinkState = %d (ok=%v), want 2", st, ok)
	}
	if ch, _ := iopOptString(t, "trashedDup", trashedDup, "ContentHash"); ch != pTrashed.contentHash {
		t.Errorf("trashedDup ContentHash = %q, want %q", ch, pTrashed.contentHash)
	}

	// Draft duplicate: LinkState=0 with ClientUID echoed.
	draftDup := byHash[draftHash]
	if draftDup == nil {
		t.Fatalf("missing draft duplicate %s", draftHash)
	}
	if st, ok := iopOptInt(t, "draftDup", draftDup, "LinkState"); !ok || st != 0 {
		t.Errorf("draftDup LinkState = %d (ok=%v), want 0", st, ok)
	}
	if lid, _ := iopOptString(t, "draftDup", draftDup, "LinkID"); lid != draftID {
		t.Errorf("draftDup LinkID = %q, want %q", lid, draftID)
	}
	if uid, _ := iopOptString(t, "draftDup", draftDup, "ClientUID"); uid != "ios-device-42" {
		t.Errorf("draftDup ClientUID = %q, want ios-device-42", uid)
	}
}

// TestIOSPhotos_TagsAndMigration checks POST/DELETE .../tags (including JSON body on DELETE
// and idempotent removal of an absent tag) and GET/POST .../tags-migration
// (docs/inventory/apple/photos.md tags and tags-migration sections).
func TestIOSPhotos_TagsAndMigration(t *testing.T) {
	e := iopSetup(t)
	pp := "/drive/photos/volumes/" + e.pv
	p := iopUploadPhoto(t, e, e.rootID, e.rootHashKey, "selfie.jpg", 1700000100, []byte("selfie"), "", nil)

	// Assign non-favorite tags (1=screenshots, 5=selfies, 6=portraits).
	iopOK(t, e.c, "POST", pp+"/links/"+p.linkID+"/tags", J{"Tags": []int{1, 5, 6}})
	ps := iopReqArray(t, "timeline after POST tags", iopOK(t, e.c, "GET", "/drive/volumes/"+e.pv+"/photos?PageSize=500&Tag=5", nil), "Photos")
	if len(ps) != 1 {
		t.Fatalf("Tag=5 timeline len = %d, want 1", len(ps))
	}
	iopCheckPhotoItem(t, "tagged photo", ps[0].(J), false)
	if got := iopCheckIntArray(t, "Tags", ps[0].(J)["Tags"], 0, 9); !slices.Equal(got, []int64{1, 5, 6}) {
		t.Errorf("Tags = %v, want [1 5 6]", got)
	}

	// DELETE .../tags carries a JSON body; removing a tag not present must still succeed.
	iopOK(t, e.c, "DELETE", pp+"/links/"+p.linkID+"/tags", J{"Tags": []int{5}})
	iopOK(t, e.c, "DELETE", pp+"/links/"+p.linkID+"/tags", J{"Tags": []int{8}})
	ps = iopReqArray(t, "timeline after DELETE tags", iopOK(t, e.c, "GET", "/drive/volumes/"+e.pv+"/photos?PageSize=500", nil), "Photos")
	if got := iopCheckIntArray(t, "Tags", ps[0].(J)["Tags"], 0, 9); !slices.Equal(got, []int64{1, 6}) {
		t.Errorf("Tags after DELETE = %v, want [1 6]", got)
	}

	// Tag migration: request keys CurrentTimestamp/ClientUID map to LastMigrationTimestamp/LastClientUID,
	// and Finished must be a JSON bool.
	now := time.Now().Unix()
	iopOK(t, e.c, "POST", pp+"/tags-migration", J{
		"Finished": false,
		"Anchor": J{
			"LastProcessedLinkID":      p.linkID,
			"LastProcessedCaptureTime": 1700000100,
			"CurrentTimestamp":         now,
			"ClientUID":                "ios-migrator-1",
		},
	})
	mig := iopOK(t, e.c, "GET", pp+"/tags-migration", nil)
	if fin := iopReqBool(t, "GET /tags-migration", mig, "Finished"); fin {
		t.Errorf("Finished = true, want false")
	}
	if anc := iopReqObj(t, "GET /tags-migration", mig, "Anchor"); anc != nil {
		if id := iopReqString(t, "Anchor", anc, "LastProcessedLinkID"); id != p.linkID {
			t.Errorf("LastProcessedLinkID = %q, want %q", id, p.linkID)
		}
		if ct := iopReqInt(t, "Anchor", anc, "LastProcessedCaptureTime"); ct != 1700000100 {
			t.Errorf("LastProcessedCaptureTime = %d, want 1700000100", ct)
		}
		if ts := iopReqInt(t, "Anchor", anc, "LastMigrationTimestamp"); ts != now {
			t.Errorf("LastMigrationTimestamp = %d, want %d", ts, now)
		}
		if uid, ok := iopOptString(t, "Anchor", anc, "LastClientUID"); !ok || uid != "ios-migrator-1" {
			t.Errorf("LastClientUID = %q (ok=%v), want ios-migrator-1", uid, ok)
		}
	}

	// Mark migration finished.
	iopOK(t, e.c, "POST", pp+"/tags-migration", J{
		"Finished": true,
		"Anchor": J{
			"LastProcessedLinkID":      e.rootID,
			"LastProcessedCaptureTime": now,
			"CurrentTimestamp":         now,
			"ClientUID":                "ios-migrator-1",
		},
	})
	migDone := iopOK(t, e.c, "GET", pp+"/tags-migration", nil)
	if fin := iopReqBool(t, "GET /tags-migration (done)", migDone, "Finished"); !fin {
		t.Errorf("Finished = false, want true")
	}
}

// TestIOSPhotos_FavoriteTimelineAndUnfavorite checks POST .../favorite with no HTTP body
// for a timeline photo and un-favoriting via DELETE .../tags with [0]
// (docs/inventory/apple/photos.md POST .../favorite, DELETE .../tags).
func TestIOSPhotos_FavoriteTimelineAndUnfavorite(t *testing.T) {
	e := iopSetup(t)
	pp := "/drive/photos/volumes/" + e.pv
	p := iopUploadPhoto(t, e, e.rootID, e.rootHashKey, "fav.jpg", 1700000100, []byte("favorite-photo"), "", nil)

	// Timeline photo favorite sends no HTTP body.
	iopOK(t, e.c, "POST", pp+"/links/"+p.linkID+"/favorite", nil)
	favs := iopReqArray(t, "timeline Tag=0", iopOK(t, e.c, "GET", "/drive/volumes/"+e.pv+"/photos?PageSize=500&Tag=0", nil), "Photos")
	if len(favs) != 1 || favs[0].(J)["LinkID"] != p.linkID {
		t.Fatalf("favorites = %v, want [%s]", favs, p.linkID)
	}
	iopCheckPhotoItem(t, "favorited photo", favs[0].(J), false)
	if tags := iopCheckIntArray(t, "fav.Tags", favs[0].(J)["Tags"], 0, 9); !slices.Contains(tags, int64(0)) {
		t.Errorf("Tags = %v, want tag 0", tags)
	}

	// Un-favorite removes tag 0 via DELETE with JSON body {"Tags":[0]}.
	iopOK(t, e.c, "DELETE", pp+"/links/"+p.linkID+"/tags", J{"Tags": []int{0}})
	after := iopReqArray(t, "timeline Tag=0 after unfavorite", iopOK(t, e.c, "GET", "/drive/volumes/"+e.pv+"/photos?PageSize=500&Tag=0", nil), "Photos")
	if len(after) != 0 {
		t.Fatalf("favorites after unfavorite = %v, want empty", after)
	}
}

// TestIOSPhotos_FavoriteAlbumOnlyPhotoWithRelated checks favoriting a photo that lives
// only inside an album (along with its related photo) by sending re-keyed PhotoData
// (docs/inventory/apple/photos.md POST /drive/photos/volumes/{volumeID}/links/{linkID}/favorite).
func TestIOSPhotos_FavoriteAlbumOnlyPhotoWithRelated(t *testing.T) {
	e := iopSetup(t)
	pp := "/drive/photos/volumes/" + e.pv
	albumHashKey := base64.StdEncoding.EncodeToString(randBytes(32))
	albumID, _ := iopCreateAlbum(t, e, "Inbox", albumHashKey)

	mainBytes := []byte("album-only-main")
	relBytes := []byte("album-only-live-video")
	pMain := iopUploadPhoto(t, e, albumID, albumHashKey, "IMG_2001.HEIC", 1700000500, mainBytes, "", nil)
	pRel := iopUploadPhoto(t, e, albumID, albumHashKey, "IMG_2001.MOV", 1700000500, relBytes, pMain.linkID, nil)

	// Without PhotoData, an album-only photo cannot be favorited.
	iopErr(t, e.c, "POST", pp+"/links/"+pMain.linkID+"/favorite", nil, http.StatusUnprocessableEntity, 2000)

	rootMainHash := iopNameHash(e.rootHashKey, "IMG_2001.HEIC")
	rootMainCH := iopContentHash(e.rootHashKey, mainBytes)
	rootRelHash := iopNameHash(e.rootHashKey, "IMG_2001.MOV")
	rootRelCH := iopContentHash(e.rootHashKey, relBytes)
	iopOK(t, e.c, "POST", pp+"/links/"+pMain.linkID+"/favorite", J{
		"PhotoData": J{
			"Hash":               rootMainHash,
			"Name":               "enc:root:IMG_2001.HEIC",
			"NameSignatureEmail": "alice@example.test",
			"NodePassphrase":     "root-pass-main",
			"ContentHash":        rootMainCH,
			"RelatedPhotos": []J{{
				"LinkID":             pRel.linkID,
				"Hash":               rootRelHash,
				"Name":               "enc:root:IMG_2001.MOV",
				"NameSignatureEmail": "alice@example.test",
				"NodePassphrase":     "root-pass-rel",
				"ContentHash":        rootRelCH,
			}},
		},
	})

	favs := iopReqArray(t, "timeline Tag=0", iopOK(t, e.c, "GET", "/drive/volumes/"+e.pv+"/photos?PageSize=500&Tag=0", nil), "Photos")
	if len(favs) != 1 {
		t.Fatalf("favorites len = %d, want 1; got=%v", len(favs), favs)
	}
	pm := favs[0].(J)
	iopCheckPhotoItem(t, "favorited album photo", pm, false)
	if pm["Hash"] != rootMainHash || pm["ContentHash"] != rootMainCH {
		t.Errorf("timeline photo hashes = (%v, %v), want (%s, %s)", pm["Hash"], pm["ContentHash"], rootMainHash, rootMainCH)
	}
	rels := iopReqArray(t, "favorited photo", pm, "RelatedPhotos")
	if len(rels) != 1 || rels[0].(J)["Hash"] != rootRelHash || rels[0].(J)["ContentHash"] != rootRelCH {
		t.Errorf("related photo after favorite = %v, want hash=%s contentHash=%s", rels, rootRelHash, rootRelCH)
	}
}

// TestIOSPhotos_CreateAndListAlbums checks POST /drive/photos/volumes/{volumeID}/albums,
// GET /drive/photos/volumes/{volumeID}/albums, and GET /drive/photos/albums/shared-with-me
// (docs/inventory/apple/photos.md album creation and listing sections).
func TestIOSPhotos_CreateAndListAlbums(t *testing.T) {
	e := iopSetup(t)
	pp := "/drive/photos/volumes/" + e.pv
	albumHashKey := base64.StdEncoding.EncodeToString(randBytes(32))
	albumID, _ := iopCreateAlbum(t, e, "Roadtrip", albumHashKey)

	owned := iopOK(t, e.c, "GET", pp+"/albums", nil)
	if more := iopReqBool(t, "GET /albums", owned, "More"); more {
		t.Errorf("More = true, want false")
	}
	if anc, ok := iopOptString(t, "GET /albums", owned, "AnchorID"); ok {
		t.Errorf("AnchorID = %q when More=false, want nil/omitted", anc)
	}
	albums := iopReqArray(t, "GET /albums", owned, "Albums")
	if len(albums) != 1 {
		t.Fatalf("Albums len = %d, want 1; body=%v", len(albums), owned)
	}
	al := albums[0].(J)
	iopCheckAlbumListing(t, "Albums[0]", al)
	if al["LinkID"] != albumID || al["VolumeID"] != e.pv || al["Locked"] != false || al["PhotoCount"].(float64) != 0 {
		t.Errorf("unexpected album summary: %v", al)
	}

	shared := iopOK(t, e.c, "GET", "/drive/photos/albums/shared-with-me", nil)
	if more := iopReqBool(t, "GET /albums/shared-with-me", shared, "More"); more {
		t.Errorf("shared-with-me More = true, want false")
	}
	if anc, ok := iopOptString(t, "GET /albums/shared-with-me", shared, "AnchorID"); ok {
		t.Errorf("shared-with-me AnchorID = %q when More=false, want nil/omitted", anc)
	}
	if list := iopReqArray(t, "GET /albums/shared-with-me", shared, "Albums"); len(list) != 0 {
		t.Errorf("shared-with-me Albums len = %d, want 0", len(list))
	}
}

// TestIOSPhotos_AddAndRemoveAlbumPhotos checks POST .../albums/{linkID}/add-multiple
// (success, duplicate 2500, related photos) and POST .../albums/{linkID}/remove-multiple
// (docs/inventory/apple/photos.md add-multiple and remove-multiple sections).
func TestIOSPhotos_AddAndRemoveAlbumPhotos(t *testing.T) {
	e := iopSetup(t)
	pp := "/drive/photos/volumes/" + e.pv
	p1 := iopUploadPhoto(t, e, e.rootID, e.rootHashKey, "a1.heic", 1700000100, []byte("img-a1"), "", nil)
	p1r := iopUploadPhoto(t, e, e.rootID, e.rootHashKey, "a1.mov", 1700000100, []byte("vid-a1"), p1.linkID, nil)
	p2 := iopUploadPhoto(t, e, e.rootID, e.rootHashKey, "a2.jpg", 1700000200, []byte("img-a2"), "", nil)

	albumHashKey := base64.StdEncoding.EncodeToString(randBytes(32))
	albumID, _ := iopCreateAlbum(t, e, "Vacation", albumHashKey)

	mkEntry := func(up iopUploaded, name string) J {
		return J{
			"LinkID":             up.linkID,
			"Hash":               iopNameHash(albumHashKey, name),
			"Name":               "album-enc:" + name,
			"NameSignatureEmail": "alice@example.test",
			"NodePassphrase":     "album-pass:" + name,
			"ContentHash":        iopContentHash(albumHashKey, up.block),
		}
	}

	addRes := iopOK(t, e.c, "POST", pp+"/albums/"+albumID+"/add-multiple", J{
		"AlbumData": []J{mkEntry(p1, "a1.heic"), mkEntry(p1r, "a1.mov"), mkEntry(p2, "a2.jpg")},
	}, 1001)
	resMap := iopCheckMultiResponses(t, "add-multiple", addRes, []string{p1.linkID, p1r.linkID, p2.linkID})
	for _, id := range []string{p1.linkID, p1r.linkID, p2.linkID} {
		if code := iopReqInt(t, "add-multiple."+id, resMap[id], "Code"); code != 1000 {
			t.Errorf("add-multiple %s: Code = %d, want 1000", id, code)
		}
	}

	// PhotoCount counts main photos only (p1 and p2, not related p1r).
	albums := iopReqArray(t, "GET /albums", iopOK(t, e.c, "GET", pp+"/albums", nil), "Albums")
	iopCheckAlbumListing(t, "Albums[0]", albums[0].(J))
	if pc := iopReqInt(t, "Albums[0]", albums[0].(J), "PhotoCount"); pc != 2 {
		t.Errorf("PhotoCount = %d, want 2", pc)
	}

	// Re-adding an already-present photo answers per-item Code 2500.
	dupAdd := iopOK(t, e.c, "POST", pp+"/albums/"+albumID+"/add-multiple", J{
		"AlbumData": []J{mkEntry(p2, "a2.jpg")},
	}, 1001)
	dupMap := iopCheckMultiResponses(t, "add-multiple (dup)", dupAdd, []string{p2.linkID})
	if code := iopReqInt(t, "add-multiple dup", dupMap[p2.linkID], "Code"); code != 2500 {
		t.Errorf("re-add Code = %d, want 2500", code)
	}

	// Remove p2 from album: succeeds, decrements PhotoCount, and leaves p2 in the timeline.
	remRes := iopOK(t, e.c, "POST", pp+"/albums/"+albumID+"/remove-multiple", J{"LinkIDs": []string{p2.linkID}}, 1001)
	remMap := iopCheckMultiResponses(t, "remove-multiple", remRes, []string{p2.linkID})
	if code := iopReqInt(t, "remove-multiple", remMap[p2.linkID], "Code"); code != 1000 {
		t.Errorf("remove-multiple Code = %d, want 1000", code)
	}
	albums = iopReqArray(t, "GET /albums after remove", iopOK(t, e.c, "GET", pp+"/albums", nil), "Albums")
	if pc := iopReqInt(t, "Albums[0]", albums[0].(J), "PhotoCount"); pc != 1 {
		t.Errorf("PhotoCount after remove = %d, want 1", pc)
	}
	tl := iopReqArray(t, "timeline after remove", iopOK(t, e.c, "GET", "/drive/volumes/"+e.pv+"/photos?PageSize=500", nil), "Photos")
	if len(tl) != 2 {
		t.Errorf("timeline len after remove = %d, want 2 (removed photo must remain in timeline)", len(tl))
	}
}

// TestIOSPhotos_AlbumChildrenListing checks GET /drive/photos/volumes/{volumeID}/albums/{linkID}/children:
// Codable Photo fields (numeric CaptureTime & AddedTime, integer Tags, bool More),
// Sort=Captured/Added, OnlyChildren=1, and album-keyed Hash and ContentHash
// (docs/inventory/apple/photos.md ListPhotosInAlbumRequest, Crypto semantics: ContentHash).
func TestIOSPhotos_AlbumChildrenListing(t *testing.T) {
	e := iopSetup(t)
	pp := "/drive/photos/volumes/" + e.pv
	p1 := iopUploadPhoto(t, e, e.rootID, e.rootHashKey, "from-timeline.heic", 1700000100, []byte("timeline-photo"), "", []int{6})
	p1r := iopUploadPhoto(t, e, e.rootID, e.rootHashKey, "from-timeline.mov", 1700000100, []byte("timeline-video"), p1.linkID, nil)

	albumHashKey := base64.StdEncoding.EncodeToString(randBytes(32))
	albumID, _ := iopCreateAlbum(t, e, "AlbumOne", albumHashKey)
	albumP1Hash := iopNameHash(albumHashKey, "from-timeline.heic")
	albumP1CH := iopContentHash(albumHashKey, p1.block)
	albumP1rHash := iopNameHash(albumHashKey, "from-timeline.mov")
	albumP1rCH := iopContentHash(albumHashKey, p1r.block)
	iopOK(t, e.c, "POST", pp+"/albums/"+albumID+"/add-multiple", J{
		"AlbumData": []J{
			{
				"LinkID":             p1.linkID,
				"Hash":               albumP1Hash,
				"Name":               "album-enc:from-timeline.heic",
				"NameSignatureEmail": "alice@example.test",
				"NodePassphrase":     "album-p1",
				"ContentHash":        albumP1CH,
			},
			{
				"LinkID":             p1r.linkID,
				"Hash":               albumP1rHash,
				"Name":               "album-enc:from-timeline.mov",
				"NameSignatureEmail": "alice@example.test",
				"NodePassphrase":     "album-p1r",
				"ContentHash":        albumP1rCH,
			},
		},
	}, 1001)

	p2 := iopUploadPhoto(t, e, albumID, albumHashKey, "direct-child.jpg", 1700000200, []byte("direct-child-photo"), "", nil)

	res := iopOK(t, e.c, "GET", pp+"/albums/"+albumID+"/children?Sort=Captured&Desc=1&OnlyChildren=0", nil)
	if more := iopReqBool(t, "album children", res, "More"); more {
		t.Errorf("More = true, want false")
	}
	if anc, ok := iopOptString(t, "album children", res, "AnchorID"); ok {
		t.Errorf("AnchorID = %q when More=false, want nil/omitted", anc)
	}
	photos := iopReqArray(t, "album children", res, "Photos")
	if len(photos) != 2 {
		t.Fatalf("album children len = %d, want 2; body=%v", len(photos), res)
	}
	for i, raw := range photos {
		iopCheckPhotoItem(t, fmt.Sprintf("album.Photos[%d]", i), raw.(J), true)
	}
	if photos[0].(J)["LinkID"] != p2.linkID || photos[1].(J)["LinkID"] != p1.linkID {
		t.Fatalf("Sort=Captured&Desc=1 order = [%v %v], want [%s %s]", photos[0].(J)["LinkID"], photos[1].(J)["LinkID"], p2.linkID, p1.linkID)
	}
	// Added photo must carry its album-keyed Hash and ContentHash (same for RelatedPhotos).
	added := photos[1].(J)
	if added["Hash"] != albumP1Hash {
		t.Errorf("added photo Hash = %v, want album hash %s", added["Hash"], albumP1Hash)
	}
	if added["ContentHash"] != albumP1CH {
		t.Errorf("added photo ContentHash = %v, want album ContentHash %s (root ContentHash was %s)", added["ContentHash"], albumP1CH, p1.contentHash)
	}
	rels := iopReqArray(t, "added photo", added, "RelatedPhotos")
	if len(rels) != 1 {
		t.Fatalf("added photo RelatedPhotos len = %d, want 1", len(rels))
	}
	if rels[0].(J)["Hash"] != albumP1rHash {
		t.Errorf("related photo Hash = %v, want %s", rels[0].(J)["Hash"], albumP1rHash)
	}
	if rels[0].(J)["ContentHash"] != albumP1rCH {
		t.Errorf("related photo ContentHash = %v, want album ContentHash %s", rels[0].(J)["ContentHash"], albumP1rCH)
	}

	// Sort=Added ascending puts the earlier-added photo first.
	byAdded := iopReqArray(t, "Sort=Added", iopOK(t, e.c, "GET", pp+"/albums/"+albumID+"/children?Sort=Added&Desc=0&OnlyChildren=0", nil), "Photos")
	if len(byAdded) != 2 || byAdded[0].(J)["LinkID"] != p1.linkID || byAdded[1].(J)["LinkID"] != p2.linkID {
		t.Errorf("Sort=Added&Desc=0 = %v, want [%s %s]", byAdded, p1.linkID, p2.linkID)
	}

	// OnlyChildren=1 returns only photos whose direct parent is the album.
	only := iopReqArray(t, "OnlyChildren=1", iopOK(t, e.c, "GET", pp+"/albums/"+albumID+"/children?Sort=Captured&Desc=1&OnlyChildren=1", nil), "Photos")
	if len(only) != 1 || only[0].(J)["LinkID"] != p2.linkID {
		t.Fatalf("OnlyChildren=1 = %v, want [%s]", only, p2.linkID)
	}
}

// TestIOSPhotos_AlbumDuplicates checks POST /drive/photos/volumes/{volumeID}/albums/{albumID}/duplicates
// using album-keyed NameHashes and ContentHashes for both added and direct-child photos
// (docs/inventory/apple/photos.md POST .../albums/{albumID}/duplicates).
func TestIOSPhotos_AlbumDuplicates(t *testing.T) {
	e := iopSetup(t)
	pp := "/drive/photos/volumes/" + e.pv
	pTimeline := iopUploadPhoto(t, e, e.rootID, e.rootHashKey, "beach.jpg", 1700000100, []byte("beach-bytes"), "", nil)

	albumHashKey := base64.StdEncoding.EncodeToString(randBytes(32))
	albumID, _ := iopCreateAlbum(t, e, "Summer", albumHashKey)
	albumNameHash := iopNameHash(albumHashKey, "beach.jpg")
	albumContentHash := iopContentHash(albumHashKey, pTimeline.block)
	iopOK(t, e.c, "POST", pp+"/albums/"+albumID+"/add-multiple", J{
		"AlbumData": []J{{
			"LinkID":             pTimeline.linkID,
			"Hash":               albumNameHash,
			"Name":               "album-enc:beach.jpg",
			"NameSignatureEmail": "alice@example.test",
			"NodePassphrase":     "album-pass",
			"ContentHash":        albumContentHash,
		}},
	}, 1001)
	pDirect := iopUploadPhoto(t, e, albumID, albumHashKey, "sunset.jpg", 1700000200, []byte("sunset-bytes"), "", nil)

	res := iopOK(t, e.c, "POST", pp+"/albums/"+albumID+"/duplicates", J{
		"NameHashes": []string{
			albumNameHash,
			pDirect.nameHash,
			pTimeline.nameHash, // root-keyed hash must not match album entries
			iopNameHash(albumHashKey, "not-present.jpg"),
		},
	})
	dups := iopReqArray(t, "album duplicates", res, "DuplicateHashes")
	if len(dups) != 2 {
		t.Fatalf("DuplicateHashes len = %d, want 2; body=%v", len(dups), res)
	}
	byHash := map[string]J{}
	for i, raw := range dups {
		dm := raw.(J)
		iopCheckDuplicateItem(t, fmt.Sprintf("DuplicateHashes[%d]", i), dm)
		byHash[dm["Hash"].(string)] = dm
	}
	if d := byHash[albumNameHash]; d == nil || d["LinkID"] != pTimeline.linkID || d["ContentHash"] != albumContentHash {
		t.Errorf("added photo album duplicate = %v, want linkID=%s contentHash=%s", d, pTimeline.linkID, albumContentHash)
	}
	if d := byHash[pDirect.nameHash]; d == nil || d["LinkID"] != pDirect.linkID || d["ContentHash"] != pDirect.contentHash {
		t.Errorf("direct photo album duplicate = %v, want linkID=%s contentHash=%s", d, pDirect.linkID, pDirect.contentHash)
	}
}

// TestIOSPhotos_UpdateAlbumCoverAndRename checks PUT /drive/photos/volumes/{volumeID}/albums/{linkID}
// for cover-only update, rename-only update, stale OriginalHash, and invalid cover
// (docs/inventory/apple/photos.md PUT /drive/photos/volumes/{volumeID}/albums/{linkID}).
func TestIOSPhotos_UpdateAlbumCoverAndRename(t *testing.T) {
	e := iopSetup(t)
	pp := "/drive/photos/volumes/" + e.pv
	pIn := iopUploadPhoto(t, e, e.rootID, e.rootHashKey, "cover.jpg", 1700000100, []byte("cover-photo"), "", nil)
	pOut := iopUploadPhoto(t, e, e.rootID, e.rootHashKey, "outside.jpg", 1700000200, []byte("outside-photo"), "", nil)

	albumHashKey := base64.StdEncoding.EncodeToString(randBytes(32))
	albumID, origHash := iopCreateAlbum(t, e, "Holiday", albumHashKey)
	iopOK(t, e.c, "POST", pp+"/albums/"+albumID+"/add-multiple", J{
		"AlbumData": []J{{
			"LinkID":             pIn.linkID,
			"Hash":               iopNameHash(albumHashKey, "cover.jpg"),
			"Name":               "album-enc:cover.jpg",
			"NameSignatureEmail": "alice@example.test",
			"NodePassphrase":     "album-pass",
			"ContentHash":        iopContentHash(albumHashKey, pIn.block),
		}},
	}, 1001)

	// Cover-only update omits Link.
	iopOK(t, e.c, "PUT", pp+"/albums/"+albumID, J{"CoverLinkID": pIn.linkID})
	// Cover photo not in album must fail with 422/2000.
	iopErr(t, e.c, "PUT", pp+"/albums/"+albumID, J{"CoverLinkID": pOut.linkID}, http.StatusUnprocessableEntity, 2000)

	// Rename-only update omits CoverLinkID and XAttr, sends all four rename fields.
	newHash := iopNameHash(e.rootHashKey, "Summer 2026")
	iopOK(t, e.c, "PUT", pp+"/albums/"+albumID, J{
		"Link": J{
			"Name":               "enc:Summer 2026",
			"Hash":               newHash,
			"NameSignatureEmail": "alice@example.test",
			"OriginalHash":       origHash,
		},
	})
	// Stale OriginalHash must fail with 422/2000.
	iopErr(t, e.c, "PUT", pp+"/albums/"+albumID, J{
		"Link": J{
			"Name":               "enc:Stale",
			"Hash":               iopNameHash(e.rootHashKey, "Stale"),
			"NameSignatureEmail": "alice@example.test",
			"OriginalHash":       origHash,
		},
	}, http.StatusUnprocessableEntity, 2000)

	// Verify cover survived rename and new name/hash took effect.
	albums := iopReqArray(t, "GET /albums", iopOK(t, e.c, "GET", pp+"/albums", nil), "Albums")
	iopCheckAlbumListing(t, "Albums[0]", albums[0].(J))
	if cover, _ := iopOptString(t, "Albums[0]", albums[0].(J), "CoverLinkID"); cover != pIn.linkID {
		t.Errorf("CoverLinkID = %q, want %q", cover, pIn.linkID)
	}
	links := iopReqArray(t, "POST /links", iopOK(t, e.c, "POST", pp+"/links", J{"LinkIDs": []string{albumID}}), "Links")
	alLink := links[0].(J)["Link"].(J)
	if alLink["Name"] != "enc:Summer 2026" || alLink["NameHash"] != newHash {
		t.Errorf("renamed album link = (%v, %v), want (enc:Summer 2026, %s)", alLink["Name"], alLink["NameHash"], newHash)
	}
}

// TestIOSPhotos_UpdateAlbumDuplicateName checks the documented rule that duplicate
// album names are allowed when renaming an album
// (docs/inventory/apple/photos.md PUT /drive/photos/volumes/{volumeID}/albums/{linkID} Notes).
func TestIOSPhotos_UpdateAlbumDuplicateName(t *testing.T) {
	e := iopSetup(t)
	pp := "/drive/photos/volumes/" + e.pv
	_, hashA := iopCreateAlbum(t, e, "Trips", base64.StdEncoding.EncodeToString(randBytes(32)))
	albumB, hashB := iopCreateAlbum(t, e, "Family", base64.StdEncoding.EncodeToString(randBytes(32)))

	iopOK(t, e.c, "PUT", pp+"/albums/"+albumB, J{
		"Link": J{
			"Name":               "enc:Trips",
			"Hash":               hashA,
			"NameSignatureEmail": "alice@example.test",
			"OriginalHash":       hashB,
		},
	})
}

// TestIOSPhotos_DeleteAlbumAndTransferMultiple checks DELETE .../albums/{linkID}
// (DeleteAlbumPhotos=0 with added-only vs direct-child 200302 + Details.ChildLinkIDs,
// PUT .../links/transfer-multiple moving direct children to root, and DeleteAlbumPhotos=1)
// (docs/inventory/apple/photos.md DELETE album and transfer-multiple sections).
func TestIOSPhotos_DeleteAlbumAndTransferMultiple(t *testing.T) {
	e := iopSetup(t)
	pp := "/drive/photos/volumes/" + e.pv

	// Case 1: album with only added timeline photo deletes cleanly with DeleteAlbumPhotos=0.
	pTL := iopUploadPhoto(t, e, e.rootID, e.rootHashKey, "keep.jpg", 1700000100, []byte("keep-timeline"), "", nil)
	a1Key := base64.StdEncoding.EncodeToString(randBytes(32))
	a1, _ := iopCreateAlbum(t, e, "AddedOnly", a1Key)
	iopOK(t, e.c, "POST", pp+"/albums/"+a1+"/add-multiple", J{
		"AlbumData": []J{{
			"LinkID":             pTL.linkID,
			"Hash":               iopNameHash(a1Key, "keep.jpg"),
			"Name":               "album-enc:keep.jpg",
			"NameSignatureEmail": "alice@example.test",
			"NodePassphrase":     "album-pass",
			"ContentHash":        iopContentHash(a1Key, pTL.block),
		}},
	}, 1001)
	iopOK(t, e.c, "DELETE", pp+"/albums/"+a1+"?DeleteAlbumPhotos=0", nil)
	if tl := iopReqArray(t, "timeline", iopOK(t, e.c, "GET", "/drive/volumes/"+e.pv+"/photos?PageSize=500", nil), "Photos"); len(tl) != 1 || tl[0].(J)["LinkID"] != pTL.linkID {
		t.Fatalf("timeline photo lost on album delete: %v", tl)
	}

	// Case 2: album with direct child fails with 422/200302 + Details.ChildLinkIDs, then
	// succeeds after transfer-multiple moves the child to the photos root.
	a2Key := base64.StdEncoding.EncodeToString(randBytes(32))
	a2, _ := iopCreateAlbum(t, e, "HasDirect", a2Key)
	directBytes := []byte("direct-album-photo")
	pDirect := iopUploadPhoto(t, e, a2, a2Key, "direct.jpg", 1700000200, directBytes, "", nil)

	errBody := iopErr(t, e.c, "DELETE", pp+"/albums/"+a2+"?DeleteAlbumPhotos=0", nil, http.StatusUnprocessableEntity, 200302)
	details := iopReqObj(t, "200302 error", errBody, "Details")
	if details == nil {
		t.Fatalf("missing Details in 200302 error: %v", errBody)
	}
	childIDs := iopReqArray(t, "200302.Details", details, "ChildLinkIDs")
	if len(childIDs) != 1 || childIDs[0] != pDirect.linkID {
		t.Fatalf("Details.ChildLinkIDs = %v, want [%s]", childIDs, pDirect.linkID)
	}

	newRootHash := iopNameHash(e.rootHashKey, "direct.jpg")
	newRootCH := iopContentHash(e.rootHashKey, directBytes)
	trRes := iopOK(t, e.c, "PUT", pp+"/links/transfer-multiple", J{
		"ParentLinkID":       e.rootID,
		"NameSignatureEmail": "alice@example.test",
		"Links": []J{{
			"LinkID":         pDirect.linkID,
			"Name":           "enc:root:direct.jpg",
			"NodePassphrase": "root-reencrypted-pass",
			"Hash":           newRootHash,
			"OriginalHash":   pDirect.nameHash,
			"ContentHash":    newRootCH,
		}},
	}, 1000, 1001)
	if _, has := trRes["Responses"]; has {
		rm := iopCheckMultiResponses(t, "transfer-multiple", trRes, []string{pDirect.linkID})
		if code := iopReqInt(t, "transfer-multiple", rm[pDirect.linkID], "Code"); code != 1000 {
			t.Errorf("transfer-multiple Code = %d, want 1000", code)
		}
	}
	tl := iopReqArray(t, "timeline after transfer", iopOK(t, e.c, "GET", "/drive/volumes/"+e.pv+"/photos?PageSize=500", nil), "Photos")
	if len(tl) != 2 || tl[0].(J)["LinkID"] != pDirect.linkID || tl[0].(J)["Hash"] != newRootHash || tl[0].(J)["ContentHash"] != newRootCH {
		t.Fatalf("timeline after transfer-multiple = %v, want %s with root hashes", tl, pDirect.linkID)
	}
	iopOK(t, e.c, "DELETE", pp+"/albums/"+a2+"?DeleteAlbumPhotos=0", nil)

	// Case 3: force-delete with DeleteAlbumPhotos=1 deletes album and its direct child.
	a3Key := base64.StdEncoding.EncodeToString(randBytes(32))
	a3, _ := iopCreateAlbum(t, e, "ForceDrop", a3Key)
	pDrop := iopUploadPhoto(t, e, a3, a3Key, "drop.jpg", 1700000300, []byte("drop-me"), "", nil)
	iopOK(t, e.c, "DELETE", pp+"/albums/"+a3+"?DeleteAlbumPhotos=1", nil)
	if remaining := iopReqArray(t, "links after force delete", iopOK(t, e.c, "POST", pp+"/links", J{"LinkIDs": []string{a3, pDrop.linkID}}), "Links"); len(remaining) != 0 {
		t.Fatalf("album or direct child survived DeleteAlbumPhotos=1: %v", remaining)
	}
}

// TestIOSPhotos_UpdateXAttr checks PUT /drive/photos/volumes/{volumeID}/links/{linkID}/revisions/{revisionID}/xattr
// (docs/inventory/apple/photos.md PUT .../revisions/{revisionID}/xattr).
func TestIOSPhotos_UpdateXAttr(t *testing.T) {
	e := iopSetup(t)
	pp := "/drive/photos/volumes/" + e.pv
	p := iopUploadPhoto(t, e, e.rootID, e.rootHashKey, "exif.jpg", 1700000100, []byte("exif-photo"), "", nil)

	iopOK(t, e.c, "PUT", pp+"/links/"+p.linkID+"/revisions/"+p.revID+"/xattr", J{
		"SignatureEmail": "alice@example.test",
		"XAttr":          "enc:backfilled-xattr-v2",
	})

	rev := iopReqObj(t, "GET revision", iopOK(t, e.c, "GET", "/drive/v2/volumes/"+e.pv+"/files/"+p.linkID+"/revisions/"+p.revID, nil), "Revision")
	if got := iopReqString(t, "Revision", rev, "XAttr"); got != "enc:backfilled-xattr-v2" {
		t.Errorf("Revision.XAttr = %q, want enc:backfilled-xattr-v2", got)
	}
	links := iopReqArray(t, "POST /links", iopOK(t, e.c, "POST", pp+"/links", J{"LinkIDs": []string{p.linkID}}), "Links")
	if got := links[0].(J)["Photo"].(J)["ActiveRevision"].(J)["XAttr"]; got != "enc:backfilled-xattr-v2" {
		t.Errorf("Photo.ActiveRevision.XAttr = %v, want enc:backfilled-xattr-v2", got)
	}
}

// TestIOSPhotos_CopyPhotoToAlbumAndTimeline checks POST /drive/volumes/{volumeID}/links/{linkID}/copy
// with the Photos{ContentHash, RelatedPhotos} body sent by iOS CopyPhotosInteractor
// (docs/inventory/apple/photos.md POST /drive/volumes/{volumeID}/links/{linkID}/copy).
func TestIOSPhotos_CopyPhotoToAlbumAndTimeline(t *testing.T) {
	e := iopSetup(t)
	pp := "/drive/photos/volumes/" + e.pv
	mainBytes := []byte("copy-src-main")
	relBytes := []byte("copy-src-live-video")
	pMain := iopUploadPhoto(t, e, e.rootID, e.rootHashKey, "src.heic", 1700000500, mainBytes, "", nil)
	pRel := iopUploadPhoto(t, e, e.rootID, e.rootHashKey, "src.mov", 1700000500, relBytes, pMain.linkID, nil)

	albumHashKey := base64.StdEncoding.EncodeToString(randBytes(32))
	albumID, _ := iopCreateAlbum(t, e, "CopiedAlbum", albumHashKey)
	copyHash := iopNameHash(albumHashKey, "src.heic")
	copyCH := iopContentHash(albumHashKey, mainBytes)
	relCopyHash := iopNameHash(albumHashKey, "src.mov")
	relCopyCH := iopContentHash(albumHashKey, relBytes)

	cp := iopOK(t, e.c, "POST", "/drive/volumes/"+e.pv+"/links/"+pMain.linkID+"/copy", J{
		"Name":               "enc:copied:src.heic",
		"NodePassphrase":     "album-reencrypted-pass",
		"Hash":               copyHash,
		"TargetVolumeID":     e.pv,
		"TargetParentLinkID": albumID,
		"NameSignatureEmail": "alice@example.test",
		"Photos": J{
			"ContentHash": copyCH,
			"RelatedPhotos": []J{{
				"LinkID":         pRel.linkID,
				"Name":           "enc:copied:src.mov",
				"NodePassphrase": "album-reencrypted-rel-pass",
				"Hash":           relCopyHash,
				"ContentHash":    relCopyCH,
			}},
		},
	})
	copiedID := iopReqString(t, "copy response", cp, "LinkID")
	if copiedID == "" || copiedID == pMain.linkID {
		t.Fatalf("copied LinkID = %q, want a new link ID", copiedID)
	}

	children := iopReqArray(t, "album children after copy", iopOK(t, e.c, "GET", pp+"/albums/"+albumID+"/children?Sort=Captured&Desc=1&OnlyChildren=1", nil), "Photos")
	if len(children) != 1 {
		t.Fatalf("copied photo not listed in destination album children: got %d (%v)", len(children), children)
	}
	cm := children[0].(J)
	iopCheckPhotoItem(t, "copied photo", cm, true)
	if cm["LinkID"] != copiedID || cm["ContentHash"] != copyCH || iopReqInt(t, "copied photo", cm, "CaptureTime") != 1700000500 {
		t.Errorf("copied photo = %v, want linkID=%s contentHash=%s captureTime=1700000500", cm, copiedID, copyCH)
	}
	rels := iopReqArray(t, "copied photo", cm, "RelatedPhotos")
	if len(rels) != 1 || rels[0].(J)["Hash"] != relCopyHash || rels[0].(J)["ContentHash"] != relCopyCH {
		t.Errorf("copied RelatedPhotos = %v, want hash=%s contentHash=%s", rels, relCopyHash, relCopyCH)
	}
}

// TestIOSPhotos_EmptyTrash checks SDK ProtonPhotosClient.emptyTrash
// (DELETE /drive/volumes/{photoVolumeID}/trash) including idempotency on empty trash
// (docs/inventory/apple/photos.md "Calls made through the SDK", edits-sharing.md, server-behavior.md 9.6).
func TestIOSPhotos_EmptyTrash(t *testing.T) {
	e := iopSetup(t)
	p := iopUploadPhoto(t, e, e.rootID, e.rootHashKey, "trashme.jpg", 1700000100, []byte("trash-bytes"), "", nil)

	trRes := iopOK(t, e.c, "POST", "/drive/v2/volumes/"+e.pv+"/trash_multiple", J{"LinkIDs": []string{p.linkID}}, 1001)
	rm := iopCheckMultiResponses(t, "trash_multiple", trRes, []string{p.linkID})
	if code := iopReqInt(t, "trash_multiple", rm[p.linkID], "Code"); code != 1000 {
		t.Fatalf("trash_multiple Code = %d, want 1000", code)
	}
	if tl := iopReqArray(t, "timeline after trash", iopOK(t, e.c, "GET", "/drive/volumes/"+e.pv+"/photos?PageSize=500", nil), "Photos"); len(tl) != 0 {
		t.Fatalf("trashed photo still on timeline: %v", tl)
	}
	trashList := iopReqArray(t, "GET /trash", iopOK(t, e.c, "GET", "/drive/volumes/"+e.pv+"/trash?Page=0&PageSize=150", nil), "Trash")
	if len(trashList) != 1 {
		t.Fatalf("GET /trash len = %d, want 1", len(trashList))
	}

	// Empty trash accepts HTTP 200 with Code 1000 or HTTP 202.
	for attempt := 1; attempt <= 2; attempt++ {
		status, out := iopCall(t, e.c, "DELETE", "/drive/volumes/"+e.pv+"/trash", nil)
		switch status {
		case http.StatusOK:
			iopCodeOK(t, fmt.Sprintf("DELETE /trash attempt %d", attempt), out, 1000)
		case http.StatusAccepted:
		default:
			t.Fatalf("DELETE /trash attempt %d: HTTP status = %d, want 200 or 202; body=%v", attempt, status, out)
		}
	}

	if after := iopReqArray(t, "GET /trash after empty", iopOK(t, e.c, "GET", "/drive/volumes/"+e.pv+"/trash?Page=0&PageSize=150", nil), "Trash"); len(after) != 0 {
		t.Fatalf("trash not empty: %v", after)
	}
	if remaining := iopReqArray(t, "POST /links after empty trash", iopOK(t, e.c, "POST", "/drive/photos/volumes/"+e.pv+"/links", J{"LinkIDs": []string{p.linkID}}), "Links"); len(remaining) != 0 {
		t.Fatalf("emptied photo still exists: %v", remaining)
	}
}

// TestIOSPhotos_FetchMetadataAlbumAndPhoto checks POST /drive/volumes/{volumeID}/links/fetch_metadata
// for photos-volume root, photo, and album links against PDClient's strict iOS Link model
// (docs/inventory/apple/reads.md Shared models: Link, writes.md fetch_metadata).
func TestIOSPhotos_FetchMetadataAlbumAndPhoto(t *testing.T) {
	e := iopSetup(t)
	pp := "/drive/photos/volumes/" + e.pv
	p := iopUploadPhoto(t, e, e.rootID, e.rootHashKey, "meta.jpg", 1700000100, []byte("meta-bytes"), "", []int{1})
	albumHashKey := base64.StdEncoding.EncodeToString(randBytes(32))
	albumID, _ := iopCreateAlbum(t, e, "MetaAlbum", albumHashKey)
	iopOK(t, e.c, "POST", pp+"/albums/"+albumID+"/add-multiple", J{
		"AlbumData": []J{{
			"LinkID":             p.linkID,
			"Hash":               iopNameHash(albumHashKey, "meta.jpg"),
			"Name":               "album-enc:meta.jpg",
			"NameSignatureEmail": "alice@example.test",
			"NodePassphrase":     "album-pass",
			"ContentHash":        iopContentHash(albumHashKey, p.block),
		}},
	}, 1001)

	res := iopOK(t, e.c, "POST", "/drive/volumes/"+e.pv+"/links/fetch_metadata", J{
		"LinkIDs": []string{e.rootID, p.linkID, albumID},
	})
	links := iopReqArray(t, "fetch_metadata", res, "Links")
	if len(links) != 3 {
		t.Fatalf("fetch_metadata Links len = %d, want 3; body=%v", len(links), res)
	}
	byID := map[string]J{}
	for i, raw := range links {
		lm := raw.(J)
		iopCheckLegacyLink(t, fmt.Sprintf("Links[%d]", i), lm)
		byID[lm["LinkID"].(string)] = lm
	}

	if rootL := byID[e.rootID]; rootL != nil {
		if fp := iopReqObj(t, "root", rootL, "FolderProperties"); fp != nil {
			if hk := iopReqString(t, "root.FolderProperties", fp, "NodeHashKey"); hk != e.rootHashKey {
				t.Errorf("root NodeHashKey = %q, want %q", hk, e.rootHashKey)
			}
		}
	}

	if photoL := byID[p.linkID]; photoL != nil {
		if fp := iopReqObj(t, "photo", photoL, "FileProperties"); fp != nil {
			iopReqString(t, "photo.FileProperties", fp, "ContentKeyPacket")
			if ar := iopReqObj(t, "photo.FileProperties", fp, "ActiveRevision"); ar != nil {
				iopReqString(t, "ActiveRevision", ar, "ID")
				iopReqNumber(t, "ActiveRevision", ar, "CreateTime")
				iopReqInt(t, "ActiveRevision", ar, "Size")
				iopCheckEnum(t, "ActiveRevision.State", iopReqInt(t, "ActiveRevision", ar, "State"), 0, 1, 2, 3)
				if th := iopReqInt(t, "ActiveRevision", ar, "Thumbnail"); th != 1 {
					t.Errorf("ActiveRevision.Thumbnail = %d, want integer 1", th)
				}
			}
		}
		if ppObj := iopReqObj(t, "photo", photoL, "PhotoProperties"); ppObj != nil {
			albs := iopReqArray(t, "photo.PhotoProperties", ppObj, "Albums")
			if len(albs) != 1 || iopReqString(t, "PhotoProperties.Albums[0]", albs[0].(J), "AlbumLinkID") != albumID {
				t.Errorf("PhotoProperties.Albums = %v, want [%s]", albs, albumID)
			}
			if tags := iopCheckIntArray(t, "PhotoProperties.Tags", ppObj["Tags"], 0, 9); !slices.Equal(tags, []int64{1}) {
				t.Errorf("PhotoProperties.Tags = %v, want [1]", tags)
			}
		}
	}

	if albumL := byID[albumID]; albumL != nil {
		if ap := iopReqObj(t, "album", albumL, "AlbumProperties"); ap != nil {
			iopReqBool(t, "album.AlbumProperties", ap, "Locked")
			iopReqNumber(t, "album.AlbumProperties", ap, "LastActivityTime")
			if hk := iopReqString(t, "album.AlbumProperties", ap, "NodeHashKey"); hk != albumHashKey {
				t.Errorf("AlbumProperties.NodeHashKey = %q, want %q", hk, albumHashKey)
			}
			if pc := iopReqInt(t, "album.AlbumProperties", ap, "PhotoCount"); pc != 1 {
				t.Errorf("AlbumProperties.PhotoCount = %d, want 1", pc)
			}
		}
	}
}

// TestIOSPhotos_BackupFlow drives the end-to-end iOS photos backup sequence:
// create photos volume -> mark tags-migration finished -> lookup photo share ->
// upload photo with ContentHash and CaptureTime -> list timeline -> detect duplicate
// by ContentHash -> favorite -> create album -> add to album -> verify album children
// (docs/inventory/apple/photos.md).
func TestIOSPhotos_BackupFlow(t *testing.T) {
	e := iopSetupNoPhotoVolume(t)

	// 1. Create photos volume and immediately mark tags-migration finished.
	volRes := iopOK(t, e.c, "POST", "/drive/photos/volumes", J{
		"Share": J{
			"AddressID":           e.addrID,
			"AddressKeyID":        e.addrKeyID,
			"Key":                 "backup-share-key",
			"Passphrase":          "backup-share-pass",
			"PassphraseSignature": "backup-share-sig",
		},
		"Link": J{
			"Name":                    "enc:PhotosRoot",
			"NodeKey":                 "backup-root-key",
			"NodePassphrase":          "backup-root-pass",
			"NodePassphraseSignature": "backup-root-pass-sig",
			"NodeHashKey":             e.rootHashKey,
		},
	})
	vol := iopReqObj(t, "create photo volume", volRes, "Volume")
	iopCheckVolume(t, "Volume", vol)
	sh := iopReqObj(t, "Volume", vol, "Share")
	e.pv = iopReqString(t, "Volume", vol, "VolumeID")
	e.photoShareID = iopReqString(t, "Volume.Share", sh, "ShareID")
	e.rootID = iopReqString(t, "Volume.Share", sh, "LinkID")

	now := time.Now().Unix()
	iopOK(t, e.c, "POST", "/drive/photos/volumes/"+e.pv+"/tags-migration", J{
		"Finished": true,
		"Anchor": J{
			"LastProcessedLinkID":      e.rootID,
			"LastProcessedCaptureTime": now,
			"CurrentTimestamp":         now,
			"ClientUID":                "ios-backup-client",
		},
	})

	// 2. Lookup active photo share.
	shares := iopReqArray(t, "photo shares", iopOK(t, e.c, "GET", "/drive/shares?ShareType=4&ShowAll=0", nil), "Shares")
	if len(shares) != 1 || shares[0].(J)["ShareID"] != e.photoShareID {
		t.Fatalf("photo share lookup = %v, want %s", shares, e.photoShareID)
	}

	// 3. Upload a photo with ContentHash and CaptureTime via SDK flow.
	photoBytes := []byte("ios-camera-roll-photo-payload")
	const captureTime int64 = 1700001234
	up := iopUploadPhoto(t, e, e.rootID, e.rootHashKey, "IMG_9001.HEIC", captureTime, photoBytes, "", []int{6})

	// 4. List timeline and assert required iOS Photo fields.
	tl := iopReqArray(t, "timeline", iopOK(t, e.c, "GET", "/drive/volumes/"+e.pv+"/photos?PageSize=500", nil), "Photos")
	if len(tl) != 1 {
		t.Fatalf("timeline len = %d, want 1", len(tl))
	}
	p0 := tl[0].(J)
	iopCheckPhotoItem(t, "timeline[0]", p0, false)
	if p0["LinkID"] != up.linkID || iopReqInt(t, "timeline[0]", p0, "CaptureTime") != captureTime || p0["ContentHash"] != up.contentHash {
		t.Fatalf("unexpected timeline photo: %v", p0)
	}

	// 5. Detect duplicate of the same ContentHash before re-uploading.
	dups := iopReqArray(t, "duplicates", iopOK(t, e.c, "POST", "/drive/volumes/"+e.pv+"/photos/duplicates", J{
		"NameHashes": []string{up.nameHash},
	}), "DuplicateHashes")
	if len(dups) != 1 {
		t.Fatalf("DuplicateHashes len = %d, want 1", len(dups))
	}
	iopCheckDuplicateItem(t, "DuplicateHashes[0]", dups[0].(J))
	if dups[0].(J)["Hash"] != up.nameHash || dups[0].(J)["ContentHash"] != iopContentHash(e.rootHashKey, photoBytes) {
		t.Fatalf("duplicate mismatch: %v", dups[0])
	}

	// 6. Favorite the photo (empty body) and verify tag 0 in integer Tags array.
	pp := "/drive/photos/volumes/" + e.pv
	iopOK(t, e.c, "POST", pp+"/links/"+up.linkID+"/favorite", nil)
	favs := iopReqArray(t, "favorites", iopOK(t, e.c, "GET", "/drive/volumes/"+e.pv+"/photos?PageSize=500&Tag=0", nil), "Photos")
	if len(favs) != 1 || favs[0].(J)["LinkID"] != up.linkID {
		t.Fatalf("favorites = %v, want [%s]", favs, up.linkID)
	}
	if tags := iopCheckIntArray(t, "favs[0].Tags", favs[0].(J)["Tags"], 0, 9); !slices.Equal(tags, []int64{0, 6}) {
		t.Errorf("Tags after favorite = %v, want [0 6]", tags)
	}

	// 7. Create an album, add the photo to it, and verify album listing & children.
	albumHashKey := base64.StdEncoding.EncodeToString(randBytes(32))
	albumID, _ := iopCreateAlbum(t, e, "Favorites Backup", albumHashKey)
	albumNameHash := iopNameHash(albumHashKey, "IMG_9001.HEIC")
	addRes := iopOK(t, e.c, "POST", pp+"/albums/"+albumID+"/add-multiple", J{
		"AlbumData": []J{{
			"LinkID":             up.linkID,
			"Hash":               albumNameHash,
			"Name":               "album-enc:IMG_9001.HEIC",
			"NameSignatureEmail": "alice@example.test",
			"NodePassphrase":     "album-reencrypted-pass",
			"ContentHash":        iopContentHash(albumHashKey, photoBytes),
		}},
	}, 1001)
	rm := iopCheckMultiResponses(t, "add-multiple", addRes, []string{up.linkID})
	if code := iopReqInt(t, "add-multiple", rm[up.linkID], "Code"); code != 1000 {
		t.Fatalf("add-multiple Code = %d, want 1000", code)
	}
	albums := iopReqArray(t, "GET /albums", iopOK(t, e.c, "GET", pp+"/albums", nil), "Albums")
	if len(albums) != 1 {
		t.Fatalf("Albums len = %d, want 1", len(albums))
	}
	iopCheckAlbumListing(t, "Albums[0]", albums[0].(J))
	if pc := iopReqInt(t, "Albums[0]", albums[0].(J), "PhotoCount"); pc != 1 {
		t.Errorf("PhotoCount = %d, want 1", pc)
	}
	kids := iopReqArray(t, "album children", iopOK(t, e.c, "GET", pp+"/albums/"+albumID+"/children?Sort=Captured&Desc=1&OnlyChildren=0", nil), "Photos")
	if len(kids) != 1 {
		t.Fatalf("album children len = %d, want 1", len(kids))
	}
	iopCheckPhotoItem(t, "album.Photos[0]", kids[0].(J), true)
	if kids[0].(J)["LinkID"] != up.linkID || kids[0].(J)["Hash"] != albumNameHash {
		t.Errorf("album child = %v, want linkID=%s hash=%s", kids[0], up.linkID, albumNameHash)
	}
}
