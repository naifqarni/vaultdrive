package server_test

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ProtonMail/go-srp"
	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/srpmod"
)

var iorUUIDRE = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// iorDoHeaders sends an API request through the /api custom-environment prefix
// with the default headers that PDClient and ProtonCore attach on iOS
// (docs/inventory/apple.md #1, docs/inventory/apple/reads.md "Conventions").
func iorDoHeaders(t *testing.T, c *client, method, path string, body any, extra map[string]string) (int, http.Header, []byte) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.base+"/api"+path, rd)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("x-pm-appversion", "ios-drive@3.1.0+1")
	req.Header.Set("Accept", "application/vnd.protonmail.v1+json")
	req.Header.Set("Content-Type", "application/json;charset=utf-8")
	req.Header.Set("x-pm-locale", "en_US")
	req.Header.Set("User-Agent", "ProtonDrive/3 (iOS 18.0; iPhone)")
	req.Header.Set("x-pm-client-features", "Drive.DriveiOSPaymentsV2")
	if c.uid != "" {
		req.Header.Set("x-pm-uid", c.uid)
		req.Header.Set("Authorization", "Bearer "+c.tok)
	}
	for k, v := range extra {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, resp.Header, raw
}

// iorOKHeaders runs a PDClient API call and asserts every envelope and header
// invariant required by ProtonCore and PDClient (docs/inventory/apple.md #7,
// docs/inventory/apple/reads.md "Conventions", docs/server-behavior.md 1.6-1.7).
func iorOKHeaders(t *testing.T, c *client, method, path string, body any, extra map[string]string) J {
	t.Helper()
	status, hdr, raw := iorDoHeaders(t, c, method, path, body, extra)
	if status != http.StatusOK {
		t.Fatalf("%s %s: status %d, want 200; body=%s", method, path, status, raw)
	}
	if ct, _, err := mime.ParseMediaType(hdr.Get("Content-Type")); err != nil || ct != "application/json" {
		t.Errorf("%s %s: Content-Type=%q, want application/json", method, path, hdr.Get("Content-Type"))
	}
	if _, err := http.ParseTime(hdr.Get("Date")); err != nil {
		t.Errorf("%s %s: invalid Date header %q: %v", method, path, hdr.Get("Date"), err)
	}
	if v := hdr.Get("x-pm-drive-requirements"); v != "" {
		t.Errorf("%s %s: unexpected x-pm-drive-requirements header %q", method, path, v)
	}
	if v := hdr.Get("x-pm-drive-platform-requirements"); v != "" {
		t.Errorf("%s %s: unexpected x-pm-drive-platform-requirements header %q", method, path, v)
	}
	var out J
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("%s %s: decode JSON: %v; body=%s", method, path, err, raw)
	}
	ctx := method + " " + path
	if codeVal := iorReqInt(t, out, ctx, "Code"); codeVal != 1000 {
		t.Fatalf("%s: Code=%d, want 1000; body=%s", ctx, codeVal, raw)
	}
	_, hasErr := out["Error"].(string)
	_, hasDesc := out["ErrorDescription"].(string)
	if hasErr && hasDesc {
		t.Errorf("%s: success body carries both Error and ErrorDescription (triggers PDClient ErrorResponse)", ctx)
	}
	return out
}

func iorOK(t *testing.T, c *client, method, path string, body any) J {
	t.Helper()
	return iorOKHeaders(t, c, method, path, body, nil)
}

func iorReqStr(t *testing.T, m J, ctx, key string) string {
	t.Helper()
	v, ok := m[key]
	if !ok || v == nil {
		t.Errorf("%s.%s: missing or null (want string)", ctx, key)
		return ""
	}
	s, ok := v.(string)
	if !ok {
		t.Errorf("%s.%s: got %T (%v), want string", ctx, key, v, v)
		return ""
	}
	return s
}

func iorOptStr(t *testing.T, m J, ctx, key string) (string, bool) {
	t.Helper()
	v, ok := m[key]
	if !ok || v == nil {
		return "", false
	}
	s, ok := v.(string)
	if !ok {
		t.Errorf("%s.%s: got %T (%v), want optional string", ctx, key, v, v)
		return "", false
	}
	return s, true
}

func iorReqInt(t *testing.T, m J, ctx, key string) int64 {
	t.Helper()
	v, ok := m[key]
	if !ok || v == nil {
		t.Errorf("%s.%s: missing or null (want JSON integer)", ctx, key)
		return 0
	}
	f, ok := v.(float64)
	if !ok || math.Trunc(f) != f {
		t.Errorf("%s.%s: got %T (%v), want JSON integer", ctx, key, v, v)
		return 0
	}
	return int64(f)
}

func iorOptInt(t *testing.T, m J, ctx, key string) (int64, bool) {
	t.Helper()
	v, ok := m[key]
	if !ok || v == nil {
		return 0, false
	}
	f, ok := v.(float64)
	if !ok || math.Trunc(f) != f {
		t.Errorf("%s.%s: got %T (%v), want optional JSON integer", ctx, key, v, v)
		return 0, false
	}
	return int64(f), true
}

func iorReqNum(t *testing.T, m J, ctx, key string) float64 {
	t.Helper()
	v, ok := m[key]
	if !ok || v == nil {
		t.Errorf("%s.%s: missing or null (want JSON number)", ctx, key)
		return 0
	}
	f, ok := v.(float64)
	if !ok {
		t.Errorf("%s.%s: got %T (%v), want JSON number", ctx, key, v, v)
		return 0
	}
	return f
}

func iorOptNum(t *testing.T, m J, ctx, key string) (float64, bool) {
	t.Helper()
	v, ok := m[key]
	if !ok || v == nil {
		return 0, false
	}
	f, ok := v.(float64)
	if !ok {
		t.Errorf("%s.%s: got %T (%v), want optional JSON number", ctx, key, v, v)
		return 0, false
	}
	return f, true
}

func iorReqBool(t *testing.T, m J, ctx, key string) bool {
	t.Helper()
	v, ok := m[key]
	if !ok || v == nil {
		t.Errorf("%s.%s: missing or null (want JSON boolean)", ctx, key)
		return false
	}
	b, ok := v.(bool)
	if !ok {
		t.Errorf("%s.%s: got %T (%v), want JSON boolean", ctx, key, v, v)
		return false
	}
	return b
}

func iorOptBool(t *testing.T, m J, ctx, key string) (bool, bool) {
	t.Helper()
	v, ok := m[key]
	if !ok || v == nil {
		return false, false
	}
	b, ok := v.(bool)
	if !ok {
		t.Errorf("%s.%s: got %T (%v), want optional JSON boolean", ctx, key, v, v)
		return false, false
	}
	return b, true
}

func iorReqArr(t *testing.T, m J, ctx, key string) []any {
	t.Helper()
	v, ok := m[key]
	if !ok || v == nil {
		t.Errorf("%s.%s: missing or null (want JSON array)", ctx, key)
		return nil
	}
	a, ok := v.([]any)
	if !ok {
		t.Errorf("%s.%s: got %T (%v), want JSON array", ctx, key, v, v)
		return nil
	}
	return a
}

func iorOptArr(t *testing.T, m J, ctx, key string) ([]any, bool) {
	t.Helper()
	v, ok := m[key]
	if !ok || v == nil {
		return nil, false
	}
	a, ok := v.([]any)
	if !ok {
		t.Errorf("%s.%s: got %T (%v), want optional JSON array", ctx, key, v, v)
		return nil, false
	}
	return a, true
}

func iorReqObj(t *testing.T, m J, ctx, key string) (J, bool) {
	t.Helper()
	v, ok := m[key]
	if !ok || v == nil {
		t.Errorf("%s.%s: missing or null (want JSON object)", ctx, key)
		return nil, false
	}
	o, ok := v.(J)
	if !ok {
		t.Errorf("%s.%s: got %T (%v), want JSON object", ctx, key, v, v)
		return nil, false
	}
	return o, true
}

func iorOptObj(t *testing.T, m J, ctx, key string) (J, bool) {
	t.Helper()
	v, ok := m[key]
	if !ok || v == nil {
		return nil, false
	}
	o, ok := v.(J)
	if !ok {
		t.Errorf("%s.%s: got %T (%v), want optional JSON object", ctx, key, v, v)
		return nil, false
	}
	return o, true
}

func iorReqStrSlice(t *testing.T, m J, ctx, key string) []string {
	t.Helper()
	arr := iorReqArr(t, m, ctx, key)
	out := make([]string, 0, len(arr))
	for i, item := range arr {
		s, ok := item.(string)
		if !ok {
			t.Errorf("%s.%s[%d]: got %T (%v), want string", ctx, key, i, item, item)
			continue
		}
		out = append(out, s)
	}
	return out
}

func iorReqIntSlice(t *testing.T, m J, ctx, key string) []int64 {
	t.Helper()
	arr := iorReqArr(t, m, ctx, key)
	out := make([]int64, 0, len(arr))
	for i, item := range arr {
		f, ok := item.(float64)
		if !ok || math.Trunc(f) != f {
			t.Errorf("%s.%s[%d]: got %T (%v), want JSON integer", ctx, key, i, item, item)
			continue
		}
		out = append(out, int64(f))
	}
	return out
}

func iorCheckEnum(t *testing.T, ctx, key string, got int64, allowed ...int64) {
	t.Helper()
	if !slices.Contains(allowed, got) {
		t.Errorf("%s.%s: got %d, want one of %v", ctx, key, got, allowed)
	}
}

func iorCheckURL(t *testing.T, ctx, key, raw string, needAbs bool) {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil || raw == "" {
		t.Errorf("%s.%s: invalid URL %q: %v", ctx, key, raw, err)
		return
	}
	if needAbs && (u.Scheme == "" || u.Host == "") {
		t.Errorf("%s.%s: URL %q must be absolute (scheme + host)", ctx, key, raw)
	}
}

func iorNotUUID(t *testing.T, ctx, id string) {
	t.Helper()
	if iorUUIDRE.MatchString(id) {
		t.Errorf("%s: LinkID %q parses as a UUID (PDClient LinkEndpoint rejects UUIDs)", ctx, id)
	}
}

// iorCheckThumbnail validates PDClient's Thumbnail model (reads.md "Shared models").
func iorCheckThumbnail(t *testing.T, m J, ctx string) {
	t.Helper()
	if id := iorReqStr(t, m, ctx, "ThumbnailID"); id == "" {
		t.Errorf("%s.ThumbnailID: empty", ctx)
	}
	iorReqInt(t, m, ctx, "Type")
	if h := iorReqStr(t, m, ctx, "Hash"); h == "" {
		t.Errorf("%s.Hash: empty", ctx)
	}
	iorReqInt(t, m, ctx, "Size")
}

// iorCheckPhotoObj validates PDClient's Photo model inside RevisionShort (reads.md "Shared models").
func iorCheckPhotoObj(t *testing.T, m J, ctx string) {
	t.Helper()
	if id := iorReqStr(t, m, ctx, "LinkID"); id == "" {
		t.Errorf("%s.LinkID: empty", ctx)
	}
	iorReqNum(t, m, ctx, "CaptureTime")
	iorOptNum(t, m, ctx, "AddedTime")
	iorOptStr(t, m, ctx, "MainPhotoLinkID")
	if arr, ok := iorOptArr(t, m, ctx, "RelatedPhotosLinkIDs"); ok {
		for i, item := range arr {
			if _, ok := item.(string); !ok {
				t.Errorf("%s.RelatedPhotosLinkIDs[%d]: got %T, want string", ctx, i, item)
			}
		}
	}
	iorReqStr(t, m, ctx, "Hash")
	iorOptStr(t, m, ctx, "ContentHash")
	iorOptStr(t, m, ctx, "Exif")
}

// iorCheckRevisionShort validates PDClient's RevisionShort model (reads.md "Shared models").
func iorCheckRevisionShort(t *testing.T, m J, ctx string) {
	t.Helper()
	if id := iorReqStr(t, m, ctx, "ID"); id == "" {
		t.Errorf("%s.ID: empty", ctx)
	}
	iorReqNum(t, m, ctx, "CreateTime")
	iorReqInt(t, m, ctx, "Size")
	iorOptStr(t, m, ctx, "ManifestSignature")
	iorOptStr(t, m, ctx, "SignatureAddress")
	state := iorReqInt(t, m, ctx, "State")
	iorCheckEnum(t, ctx, "State", state, 0, 1, 2, 3)
	if u, ok := iorOptStr(t, m, ctx, "ThumbnailDownloadUrl"); ok {
		iorCheckURL(t, ctx, "ThumbnailDownloadUrl", u, true)
	}
	thumbFlag := iorReqInt(t, m, ctx, "Thumbnail")
	iorCheckEnum(t, ctx, "Thumbnail", thumbFlag, 0, 1)
	if thumbs, ok := iorOptArr(t, m, ctx, "Thumbnails"); ok {
		for i, item := range thumbs {
			tm, ok := item.(J)
			if !ok {
				t.Errorf("%s.Thumbnails[%d]: got %T, want object", ctx, i, item)
				continue
			}
			iorCheckThumbnail(t, tm, fmt.Sprintf("%s.Thumbnails[%d]", ctx, i))
		}
	}
	if p, ok := iorOptObj(t, m, ctx, "Photo"); ok {
		iorCheckPhotoObj(t, p, ctx+".Photo")
	}
}

// iorCheckBlock validates PDClient's Block model (reads.md "Shared models").
func iorCheckBlock(t *testing.T, m J, ctx string) {
	t.Helper()
	if idx := iorReqInt(t, m, ctx, "Index"); idx < 1 {
		t.Errorf("%s.Index: got %d, want >= 1", ctx, idx)
	}
	if h := iorReqStr(t, m, ctx, "Hash"); h == "" {
		t.Errorf("%s.Hash: empty", ctx)
	}
	u := iorReqStr(t, m, ctx, "URL")
	iorCheckURL(t, ctx, "URL", u, true)
	iorOptStr(t, m, ctx, "EncSignature")
	iorOptStr(t, m, ctx, "SignatureEmail")
}

// iorCheckRevision validates PDClient's full Revision model (reads.md "Shared models").
func iorCheckRevision(t *testing.T, m J, ctx string) {
	t.Helper()
	if id := iorReqStr(t, m, ctx, "ID"); id == "" {
		t.Errorf("%s.ID: empty", ctx)
	}
	iorReqNum(t, m, ctx, "CreateTime")
	iorReqInt(t, m, ctx, "Size")
	iorOptStr(t, m, ctx, "ManifestSignature")
	iorOptStr(t, m, ctx, "SignatureAddress")
	state := iorReqInt(t, m, ctx, "State")
	iorCheckEnum(t, ctx, "State", state, 0, 1, 2, 3)
	blocks := iorReqArr(t, m, ctx, "Blocks")
	for i, item := range blocks {
		bm, ok := item.(J)
		if !ok {
			t.Errorf("%s.Blocks[%d]: got %T, want object", ctx, i, item)
			continue
		}
		iorCheckBlock(t, bm, fmt.Sprintf("%s.Blocks[%d]", ctx, i))
	}
	thumbFlag := iorReqInt(t, m, ctx, "Thumbnail")
	iorCheckEnum(t, ctx, "Thumbnail", thumbFlag, 0, 1)
	iorOptStr(t, m, ctx, "ThumbnailHash")
	if u, ok := iorOptStr(t, m, ctx, "ThumbnailDownloadUrl"); ok {
		iorCheckURL(t, ctx, "ThumbnailDownloadUrl", u, true)
	}
	iorOptStr(t, m, ctx, "XAttr")
}

// iorCheckLink validates PDClient's iOS Link model field by field (reads.md "Shared models").
func iorCheckLink(t *testing.T, m J, ctx string) {
	t.Helper()
	if vid := iorReqStr(t, m, ctx, "VolumeID"); vid == "" {
		t.Errorf("%s.VolumeID: empty (required on iOS)", ctx)
	}
	lid := iorReqStr(t, m, ctx, "LinkID")
	if lid == "" {
		t.Errorf("%s.LinkID: empty", ctx)
	} else {
		iorNotUUID(t, ctx, lid)
	}
	iorOptStr(t, m, ctx, "ParentLinkID")
	typ := iorReqInt(t, m, ctx, "Type")
	iorCheckEnum(t, ctx, "Type", typ, 1, 2, 3)
	iorReqStr(t, m, ctx, "Name")
	iorOptStr(t, m, ctx, "NameSignatureEmail")
	iorReqStr(t, m, ctx, "Hash")
	state := iorReqInt(t, m, ctx, "State")
	iorCheckEnum(t, ctx, "State", state, 0, 1, 2, 3)
	iorOptNum(t, m, ctx, "ExpirationTime")
	iorReqInt(t, m, ctx, "Size")
	iorReqStr(t, m, ctx, "MIMEType")
	iorReqInt(t, m, ctx, "Attributes")
	iorReqInt(t, m, ctx, "Permissions")
	iorReqStr(t, m, ctx, "NodeKey")
	iorReqStr(t, m, ctx, "NodePassphrase")
	iorReqStr(t, m, ctx, "NodePassphraseSignature")
	iorReqStr(t, m, ctx, "SignatureEmail")
	iorReqNum(t, m, ctx, "CreateTime")
	iorReqNum(t, m, ctx, "ModifyTime")
	iorOptNum(t, m, ctx, "Trashed")
	if sd, ok := iorOptObj(t, m, ctx, "SharingDetails"); ok {
		iorReqStr(t, sd, ctx+".SharingDetails", "ShareID")
		if su, ok := iorOptObj(t, sd, ctx+".SharingDetails", "ShareUrl"); ok {
			sctx := ctx + ".SharingDetails.ShareUrl"
			iorReqStr(t, su, sctx, "ShareUrlID")
			iorOptStr(t, su, sctx, "Token")
			iorOptNum(t, su, sctx, "ExpireTime")
			iorReqNum(t, su, sctx, "CreateTime")
			iorReqInt(t, su, sctx, "NumAccesses")
			iorReqStr(t, su, sctx, "ShareID")
		}
	}
	iorReqInt(t, m, ctx, "NbUrls")
	iorReqInt(t, m, ctx, "ActiveUrls")
	iorReqInt(t, m, ctx, "UrlsExpired")
	iorOptStr(t, m, ctx, "XAttr")
	if fp, ok := iorOptObj(t, m, ctx, "FileProperties"); ok {
		fctx := ctx + ".FileProperties"
		iorReqStr(t, fp, fctx, "ContentKeyPacket")
		iorOptStr(t, fp, fctx, "ContentKeyPacketSignature")
		if ar, ok := iorOptObj(t, fp, fctx, "ActiveRevision"); ok {
			iorCheckRevisionShort(t, ar, fctx+".ActiveRevision")
		}
	}
	if fp, ok := iorOptObj(t, m, ctx, "FolderProperties"); ok {
		iorReqStr(t, fp, ctx+".FolderProperties", "NodeHashKey")
	}
	if dp, ok := iorOptObj(t, m, ctx, "DocumentProperties"); ok {
		iorReqInt(t, dp, ctx+".DocumentProperties", "Size")
	}
	if pp, ok := iorOptObj(t, m, ctx, "PhotoProperties"); ok {
		pctx := ctx + ".PhotoProperties"
		albums := iorReqArr(t, pp, pctx, "Albums")
		for i, item := range albums {
			am, ok := item.(J)
			if !ok {
				t.Errorf("%s.Albums[%d]: got %T, want object", pctx, i, item)
				continue
			}
			iorReqStr(t, am, fmt.Sprintf("%s.Albums[%d]", pctx, i), "AlbumLinkID")
		}
		if tags, ok := iorOptArr(t, pp, pctx, "Tags"); ok {
			for i, item := range tags {
				f, ok := item.(float64)
				if !ok || math.Trunc(f) != f {
					t.Errorf("%s.Tags[%d]: got %T (%v), want JSON integer", pctx, i, item, item)
				}
			}
		}
	}
	if ap, ok := iorOptObj(t, m, ctx, "AlbumProperties"); ok {
		actx := ctx + ".AlbumProperties"
		iorReqBool(t, ap, actx, "Locked")
		iorOptStr(t, ap, actx, "CoverLinkID")
		iorReqNum(t, ap, actx, "LastActivityTime")
		iorReqStr(t, ap, actx, "NodeHashKey")
		iorReqInt(t, ap, actx, "PhotoCount")
	}
	if ob, ok := iorOptObj(t, m, ctx, "OwnedBy"); ok {
		iorOptStr(t, ob, ctx+".OwnedBy", "Email")
		iorOptStr(t, ob, ctx+".OwnedBy", "Organization")
	}
}

// iorCheckShareURLMeta validates PDClient's ShareURLMeta model (reads.md "Shared models").
func iorCheckShareURLMeta(t *testing.T, m J, ctx string) {
	t.Helper()
	iorReqStr(t, m, ctx, "Token")
	iorReqStr(t, m, ctx, "ShareURLID")
	iorReqStr(t, m, ctx, "ShareID")
	iorOptNum(t, m, ctx, "ExpirationTime")
	iorOptNum(t, m, ctx, "LastAccessTime")
	iorReqInt(t, m, ctx, "MaxAccesses")
	iorReqInt(t, m, ctx, "NumAccesses")
	iorOptStr(t, m, ctx, "Name")
	iorReqStr(t, m, ctx, "CreatorEmail")
	iorReqInt(t, m, ctx, "Permissions")
	iorReqNum(t, m, ctx, "CreateTime")
	flags := iorReqInt(t, m, ctx, "Flags")
	iorCheckEnum(t, ctx, "Flags", flags, 0, 1, 2, 3)
	iorReqStr(t, m, ctx, "UrlPasswordSalt")
	iorReqStr(t, m, ctx, "SharePasswordSalt")
	iorReqStr(t, m, ctx, "SRPVerifier")
	iorReqStr(t, m, ctx, "SRPModulusID")
	iorReqStr(t, m, ctx, "Password")
	iorReqStr(t, m, ctx, "PublicUrl")
	iorReqStr(t, m, ctx, "SharePassphraseKeyPacket")
}

// iorCheckVolume validates PDClient's Volume model (reads.md "Shared models").
func iorCheckVolume(t *testing.T, m J, ctx string) {
	t.Helper()
	if id := iorReqStr(t, m, ctx, "VolumeID"); id == "" {
		t.Errorf("%s.VolumeID: empty", ctx)
	}
	iorOptNum(t, m, ctx, "CreateTime")
	iorOptNum(t, m, ctx, "ModifyTime")
	iorReqInt(t, m, ctx, "UploadedBytes")
	iorOptInt(t, m, ctx, "MaxSpace")
	iorOptInt(t, m, ctx, "UsedSpace")
	if st, ok := iorOptInt(t, m, ctx, "State"); ok {
		iorCheckEnum(t, ctx, "State", st, 1, 2, 3, 4)
	}
	if sh, ok := iorReqObj(t, m, ctx, "Share"); ok {
		iorReqStr(t, sh, ctx+".Share", "ShareID")
		iorReqStr(t, sh, ctx+".Share", "LinkID")
	}
	if rs, ok := iorOptInt(t, m, ctx, "RestoreStatus"); ok {
		iorCheckEnum(t, ctx, "RestoreStatus", rs, -1, 0, 1)
	}
	typ := iorReqInt(t, m, ctx, "Type")
	iorCheckEnum(t, ctx, "Type", typ, 1, 2)
}

// iorCheckShareListing validates the union of ListSharesEndpoint.ShareListing
// and SharesEndpoint.ShareShort on GET /drive/shares (reads.md "GET /drive/shares").
func iorCheckShareListing(t *testing.T, m J, ctx string) {
	t.Helper()
	iorReqStr(t, m, ctx, "ShareID")
	iorReqStr(t, m, ctx, "VolumeID")
	typ := iorReqInt(t, m, ctx, "Type")
	iorCheckEnum(t, ctx, "Type", typ, 1, 2, 3, 4)
	state := iorReqInt(t, m, ctx, "State")
	iorCheckEnum(t, ctx, "State", state, 1, 2, 3, 6)
	iorReqStr(t, m, ctx, "Creator")
	iorOptBool(t, m, ctx, "Locked")
	iorOptInt(t, m, ctx, "CreateTime")
	iorOptInt(t, m, ctx, "ModifyTime")
	iorReqStr(t, m, ctx, "LinkID")
	vtype := iorReqInt(t, m, ctx, "VolumeType")
	iorCheckEnum(t, ctx, "VolumeType", vtype, 1, 2)
	iorReqInt(t, m, ctx, "Flags")
}

// iorCheckShareBootstrap validates the union of GetShareBootstrapEndpoint and
// ShareEndpoint on GET /drive/shares/{shareID} (reads.md "GET /drive/shares/{shareID}").
func iorCheckShareBootstrap(t *testing.T, m J, ctx string) {
	t.Helper()
	iorReqStr(t, m, ctx, "ShareID")
	iorReqStr(t, m, ctx, "VolumeID")
	typ := iorReqInt(t, m, ctx, "Type")
	iorCheckEnum(t, ctx, "Type", typ, 0, 1, 2, 3, 4)
	iorReqInt(t, m, ctx, "State")
	iorReqStr(t, m, ctx, "Creator")
	iorOptBool(t, m, ctx, "Locked")
	iorOptInt(t, m, ctx, "CreateTime")
	iorOptInt(t, m, ctx, "ModifyTime")
	iorReqStr(t, m, ctx, "LinkID")
	lt := iorReqInt(t, m, ctx, "LinkType")
	iorCheckEnum(t, ctx, "LinkType", lt, 1, 2, 3)
	iorReqStr(t, m, ctx, "Key")
	iorReqStr(t, m, ctx, "Passphrase")
	iorReqStr(t, m, ctx, "PassphraseSignature")
	iorOptStr(t, m, ctx, "AddressID")
	iorOptStr(t, m, ctx, "AddressKeyID")
	iorReqInt(t, m, ctx, "Flags")
	iorOptStr(t, m, ctx, "RootLinkRecoveryPassphrase")
	iorOptBool(t, m, ctx, "EditorsCanShare")
	memberships := iorReqArr(t, m, ctx, "Memberships")
	for i, item := range memberships {
		mm, ok := item.(J)
		if !ok {
			t.Errorf("%s.Memberships[%d]: got %T, want object", ctx, i, item)
			continue
		}
		mctx := fmt.Sprintf("%s.Memberships[%d]", ctx, i)
		iorReqStr(t, mm, mctx, "MemberID")
		iorReqStr(t, mm, mctx, "ShareID")
		iorReqStr(t, mm, mctx, "AddressID")
		iorReqStr(t, mm, mctx, "AddressKeyID")
		iorReqStr(t, mm, mctx, "Inviter")
		iorReqInt(t, mm, mctx, "Permissions")
		iorReqStr(t, mm, mctx, "KeyPacket")
		iorOptStr(t, mm, mctx, "KeyPacketSignature")
		iorOptStr(t, mm, mctx, "SessionKeySignature")
		iorReqInt(t, mm, mctx, "State")
		iorOptBool(t, mm, mctx, "Unlockable")
		iorReqInt(t, mm, mctx, "CreateTime")
		iorReqInt(t, mm, mctx, "ModifyTime")
	}
}

// iorCheckShareMember validates PDClient's ShareMember model (reads.md "Shared models").
func iorCheckShareMember(t *testing.T, m J, ctx string) {
	t.Helper()
	iorReqNum(t, m, ctx, "CreateTime")
	iorReqStr(t, m, ctx, "Email")
	iorReqStr(t, m, ctx, "InviterEmail")
	iorReqStr(t, m, ctx, "KeyPacket")
	iorReqStr(t, m, ctx, "KeyPacketSignature")
	iorReqStr(t, m, ctx, "MemberID")
	iorReqInt(t, m, ctx, "Permissions")
	iorReqStr(t, m, ctx, "SessionKeySignature")
}

// iorCheckShareMemberInvitation validates PDClient's ShareMemberInvitation model (reads.md "Shared models").
func iorCheckShareMemberInvitation(t *testing.T, m J, ctx string) {
	t.Helper()
	iorReqStr(t, m, ctx, "InvitationID")
	iorReqStr(t, m, ctx, "InviterEmail")
	iorReqStr(t, m, ctx, "InviteeEmail")
	iorReqInt(t, m, ctx, "Permissions")
	iorReqStr(t, m, ctx, "KeyPacket")
	iorReqStr(t, m, ctx, "KeyPacketSignature")
	iorReqNum(t, m, ctx, "CreateTime")
}

// iorCheckExternalInvitation validates PDClient's ExternalInvitation model (reads.md "Shared models").
func iorCheckExternalInvitation(t *testing.T, m J, ctx string) {
	t.Helper()
	iorReqNum(t, m, ctx, "CreateTime")
	iorReqStr(t, m, ctx, "ExternalInvitationID")
	iorReqStr(t, m, ctx, "ExternalInvitationSignature")
	iorReqStr(t, m, ctx, "InviteeEmail")
	iorReqStr(t, m, ctx, "InviterEmail")
	iorReqInt(t, m, ctx, "Permissions")
	state := iorReqInt(t, m, ctx, "State")
	iorCheckEnum(t, ctx, "State", state, 1, 2)
}

func iorMainShareID(t *testing.T, c *client) string {
	t.Helper()
	return c.ok("GET", "/drive/v2/shares/my-files", nil)["Share"].(J)["ShareID"].(string)
}

func iorAddress(t *testing.T, c *client) (addrID, addrKeyID string) {
	t.Helper()
	addr := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)
	return addr["ID"].(string), addr["Keys"].([]any)[0].(J)["ID"].(string)
}

// iorArmoredPassphrase produces a real armored OpenPGP message so the server
// can split out its binary key packet for owner memberships, as real iOS
// clients send.
func iorArmoredPassphrase(t *testing.T) string {
	t.Helper()
	k, err := crypto.GenerateKey("alice", "alice@example.test", "x25519", 0)
	if err != nil {
		t.Fatal(err)
	}
	kr, err := crypto.NewKeyRing(k)
	if err != nil {
		t.Fatal(err)
	}
	msg, err := kr.Encrypt(crypto.NewPlainMessage([]byte("share-passphrase")), nil)
	if err != nil {
		t.Fatal(err)
	}
	arm, err := msg.GetArmored()
	if err != nil {
		t.Fatal(err)
	}
	return arm
}

func iorCreateShare(t *testing.T, c *client, v, linkID string) string {
	t.Helper()
	addrID, _ := iorAddress(t, c)
	return c.ok("POST", "/drive/volumes/"+v+"/shares", J{
		"AddressID": addrID, "RootLinkID": linkID, "ShareKey": "sk",
		"SharePassphrase": iorArmoredPassphrase(t), "SharePassphraseSignature": "sps",
		"PassphraseKeyPacket": "pkp", "NameKeyPacket": "nkp", "Name": "New Share",
	})["Share"].(J)["ID"].(string)
}

func iorCreatePublicURL(t *testing.T, c *client, shareID string) (token, urlID string) {
	t.Helper()
	salt := make([]byte, 10)
	if _, err := rand.Read(salt); err != nil {
		t.Fatal(err)
	}
	vauth, err := srp.NewAuthForVerifier([]byte("abcdefghijkl"), srpmod.Signed, salt)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := vauth.GenerateVerifier(2048)
	if err != nil {
		t.Fatal(err)
	}
	u := c.ok("POST", "/drive/shares/"+shareID+"/urls", J{
		"CreatorEmail": "alice@example.test", "Permissions": 4, "Flags": 2, "MaxAccesses": 10,
		"UrlPasswordSalt": base64.StdEncoding.EncodeToString(salt), "SharePasswordSalt": "c2FsdA==",
		"SRPVerifier": base64.StdEncoding.EncodeToString(verifier), "SRPModulusID": srpmod.ID,
		"SharePassphraseKeyPacket": "kp", "Password": "encrypted-password",
		"Name": "enc:public-name", "ExpirationDuration": 3600,
	})["ShareURL"].(J)
	return u["Token"].(string), u["ShareURLID"].(string)
}

// iorUploadFile uploads a committed file with the given blocks and optional
// type-1 thumbnail, setting SignatureAddress so Link.SignatureEmail is filled.
func iorUploadFile(t *testing.T, c *client, v, parent, name string, blocks [][]byte, thumb []byte) (linkID, revID string) {
	t.Helper()
	vp := "/drive/v2/volumes/" + v
	ckp := randBytes(96)
	vcode := ckp[len(ckp)-32:]
	file := c.ok("POST", vp+"/files", J{
		"ParentLinkID": parent, "Name": "enc:" + name, "Hash": "hash:" + name,
		"MIMEType": "application/octet-stream", "ClientUID": "ios-client-1",
		"NodeKey": "k", "NodePassphrase": "p", "NodePassphraseSignature": "s",
		"ContentKeyPacket": base64.StdEncoding.EncodeToString(ckp), "ContentKeyPacketSignature": "cks",
		"SignatureAddress": "alice@example.test",
	})["File"].(J)
	linkID, revID = file["ID"].(string), file["RevisionID"].(string)
	if len(blocks) > 0 || thumb != nil {
		addrID, _ := iorAddress(t, c)
		blockList := make([]J, 0, len(blocks))
		for i, b := range blocks {
			blockList = append(blockList, J{"Index": i + 1, "EncSignature": "enc-sig", "Verifier": J{"Token": xor32(vcode, b)}})
		}
		thumbList := []J{}
		if thumb != nil {
			thumbList = append(thumbList, J{"Type": 1})
		}
		up := c.ok("POST", "/drive/blocks", J{
			"AddressID": addrID, "VolumeID": v, "LinkID": linkID, "RevisionID": revID,
			"BlockList": blockList, "ThumbnailList": thumbList,
		})
		for i, ul := range up["UploadLinks"].([]any) {
			u := ul.(J)
			if status, body := c.storage("POST", u["BareURL"].(string), u["Token"].(string), blocks[i]); status != http.StatusOK {
				t.Fatalf("upload block %d: %d %s", i+1, status, body)
			}
		}
		if thumb != nil {
			tl := up["ThumbnailLinks"].([]any)[0].(J)
			if status, body := c.storage("POST", tl["BareURL"].(string), tl["Token"].(string), thumb); status != http.StatusOK {
				t.Fatalf("upload thumbnail: %d %s", status, body)
			}
		}
	}
	c.ok("PUT", vp+"/files/"+linkID+"/revisions/"+revID, J{
		"ManifestSignature": "manifest", "SignatureAddress": "alice@example.test",
		"XAttr": "enc:xattr", "ChecksumVerified": true,
	})
	return linkID, revID
}

// docs/inventory/apple/reads.md: GET /drive/volumes (VolumesEndpoint) and Shared models -> Volume.
func TestIOSReads_Volumes(t *testing.T) {
	c, _, regular, pv, _ := photosSetup(t)
	root := c.ok("GET", "/drive/v2/shares/my-files", nil)["Link"].(J)["Link"].(J)["LinkID"].(string)
	c.smallFile(regular, root, "sample.txt")

	res := iorOK(t, c, "GET", "/drive/volumes", nil)
	vols := iorReqArr(t, res, "VolumesResponse", "Volumes")
	if len(vols) != 2 {
		t.Fatalf("got %d volumes, want 2: %v", len(vols), vols)
	}
	var sawMain, sawPhoto bool
	for i, item := range vols {
		v, ok := item.(J)
		if !ok {
			t.Fatalf("Volumes[%d]: got %T, want object", i, item)
		}
		ctx := fmt.Sprintf("Volumes[%d]", i)
		iorCheckVolume(t, v, ctx)
		id := iorReqStr(t, v, ctx, "VolumeID")
		typ := iorReqInt(t, v, ctx, "Type")
		switch id {
		case regular:
			sawMain = true
			if typ != 1 {
				t.Errorf("%s.Type: got %d, want 1 (main)", ctx, typ)
			}
			if ub := iorReqInt(t, v, ctx, "UploadedBytes"); ub <= 0 {
				t.Errorf("%s.UploadedBytes: got %d, want > 0", ctx, ub)
			}
		case pv:
			sawPhoto = true
			if typ != 2 {
				t.Errorf("%s.Type: got %d, want 2 (photo)", ctx, typ)
			}
		}
	}
	if !sawMain || !sawPhoto {
		t.Errorf("missing expected volumes: sawMain=%v sawPhoto=%v", sawMain, sawPhoto)
	}
}

// docs/inventory/apple/reads.md: GET /drive/shares (ListSharesEndpoint and SharesEndpoint)
// and Shared models -> Share / ShareShort / ShareListing.
func TestIOSReads_ListShares(t *testing.T) {
	c, _, regular, pv, _ := photosSetup(t)
	root := c.ok("GET", "/drive/v2/shares/my-files", nil)["Link"].(J)["Link"].(J)["LinkID"].(string)
	shared := c.folder(regular, root, "shared")
	iorCreateShare(t, c, regular, shared)
	c.ok("POST", "/drive/devices", deviceBody(c, 2))

	// Unfiltered call used by SharesEndpoint (CloudSlot.scanVolumes): every item
	// must satisfy both ShareListing and ShareShort (including Flags).
	all := iorOK(t, c, "GET", "/drive/shares", nil)
	shares := iorReqArr(t, all, "SharesResponse", "Shares")
	if len(shares) < 4 {
		t.Fatalf("got %d shares, want at least 4 (main, standard, device, photos)", len(shares))
	}
	seenTypes := map[int64]bool{}
	for i, item := range shares {
		sh, ok := item.(J)
		if !ok {
			t.Fatalf("Shares[%d]: got %T, want object", i, item)
		}
		ctx := fmt.Sprintf("Shares[%d]", i)
		iorCheckShareListing(t, sh, ctx)
		typ := iorReqInt(t, sh, ctx, "Type")
		seenTypes[typ] = true
		if typ == 1 {
			if flags := iorReqInt(t, sh, ctx, "Flags"); flags != 1 {
				t.Errorf("%s.Flags for main share: got %d, want 1", ctx, flags)
			}
			if vid := iorReqStr(t, sh, ctx, "VolumeID"); vid != regular {
				t.Errorf("%s.VolumeID for main share: got %q, want %q", ctx, vid, regular)
			}
		}
	}
	for _, want := range []int64{1, 2, 3, 4} {
		if !seenTypes[want] {
			t.Errorf("unfiltered GET /drive/shares missing ShareType %d", want)
		}
	}

	// ShowAll=1 (iOS DC+Populate / VolumeLock) and ShareType=4&ShowAll=0 (getActivePhotoShares).
	showAll := iorOK(t, c, "GET", "/drive/shares?ShowAll=1", nil)
	for i, item := range iorReqArr(t, showAll, "ShowAll", "Shares") {
		iorCheckShareListing(t, item.(J), fmt.Sprintf("ShowAll.Shares[%d]", i))
	}
	photoRes := iorOK(t, c, "GET", "/drive/shares?ShareType=4&ShowAll=0", nil)
	photoShares := iorReqArr(t, photoRes, "PhotoShares", "Shares")
	if len(photoShares) != 1 {
		t.Fatalf("ShareType=4&ShowAll=0: got %d shares, want 1", len(photoShares))
	}
	ps := photoShares[0].(J)
	iorCheckShareListing(t, ps, "PhotoShares[0]")
	if typ := iorReqInt(t, ps, "PhotoShares[0]", "Type"); typ != 4 {
		t.Errorf("PhotoShares[0].Type: got %d, want 4", typ)
	}
	if vt := iorReqInt(t, ps, "PhotoShares[0]", "VolumeType"); vt != 2 {
		t.Errorf("PhotoShares[0].VolumeType: got %d, want 2", vt)
	}
	if vid := iorReqStr(t, ps, "PhotoShares[0]", "VolumeID"); vid != pv {
		t.Errorf("PhotoShares[0].VolumeID: got %q, want %q", vid, pv)
	}
}

// docs/inventory/apple/reads.md: GET /drive/shares/{shareID} (GetShareBootstrapEndpoint
// and ShareEndpoint) and Shared models -> Share.
func TestIOSReads_ShareBootstrap(t *testing.T) {
	alice, bob := twoUsers(t)
	addrID, addrKeyID := iorAddress(t, alice)
	vol := alice.ok("POST", "/drive/volumes", J{
		"AddressID": addrID, "AddressKeyID": addrKeyID,
		"ShareKey": "share-key", "SharePassphrase": iorArmoredPassphrase(t), "SharePassphraseSignature": "share-sig",
		"FolderName": "root-name", "FolderKey": "root-key", "FolderPassphrase": "root-pass",
		"FolderPassphraseSignature": "root-sig", "FolderHashKey": "root-hashkey",
	})["Volume"].(J)
	v := vol["ID"].(string)
	mainShare := vol["Share"].(J)["ShareID"].(string)
	root := vol["Share"].(J)["LinkID"].(string)

	// Main share: must satisfy both GetShareBootstrapEndpoint and ShareEndpoint.
	mainRes := iorOK(t, alice, "GET", "/drive/shares/"+mainShare, nil)
	iorCheckShareBootstrap(t, mainRes, "MainShare")
	if typ := iorReqInt(t, mainRes, "MainShare", "Type"); typ != 1 {
		t.Errorf("MainShare.Type: got %d, want 1", typ)
	}
	if flags := iorReqInt(t, mainRes, "MainShare", "Flags"); flags != 1 {
		t.Errorf("MainShare.Flags: got %d, want 1", flags)
	}
	if len(iorReqArr(t, mainRes, "MainShare", "Memberships")) == 0 {
		t.Errorf("MainShare.Memberships: empty, want owner membership")
	}

	// Standard share fetched by owner and by an accepted member.
	shared := alice.folder(v, root, "shared")
	shareID := iorCreateShare(t, alice, v, shared)
	inv := alice.ok("POST", "/drive/v2/shares/"+shareID+"/invitations", J{
		"Invitation": J{
			"InviterEmail": "alice@example.test", "InviteeEmail": "bob@example.test",
			"Permissions": 6, "KeyPacket": base64.StdEncoding.EncodeToString([]byte("kp-bob")),
			"KeyPacketSignature": "kps-bob",
		},
	})["Invitation"].(J)["InvitationID"].(string)
	bob.ok("POST", "/drive/v2/shares/invitations/"+inv+"/accept", J{"SessionKeySignature": "sks-bob"})

	ownerShare := iorOK(t, alice, "GET", "/drive/shares/"+shareID, nil)
	iorCheckShareBootstrap(t, ownerShare, "OwnerStandardShare")
	if typ := iorReqInt(t, ownerShare, "OwnerStandardShare", "Type"); typ != 2 {
		t.Errorf("OwnerStandardShare.Type: got %d, want 2", typ)
	}

	memberShare := iorOK(t, bob, "GET", "/drive/shares/"+shareID, nil)
	iorCheckShareBootstrap(t, memberShare, "MemberStandardShare")
	ms := iorReqArr(t, memberShare, "MemberStandardShare", "Memberships")
	if len(ms) != 1 {
		t.Fatalf("MemberStandardShare.Memberships: got %d, want 1", len(ms))
	}
	if perms := iorReqInt(t, ms[0].(J), "MemberStandardShare.Memberships[0]", "Permissions"); perms != 6 {
		t.Errorf("member Permissions: got %d, want 6", perms)
	}
}

// docs/inventory/apple/reads.md: GET /drive/shares/{shareID}/links/{linkID} (LinkEndpoint)
// and Shared models -> Link, RevisionShort, Thumbnail, SharingDetails, ShareURL.
func TestIOSReads_Link(t *testing.T) {
	c, v, root := setup(t)
	mainShare := iorMainShareID(t, c)
	sp := "/drive/shares/" + mainShare

	sub := c.folder(v, root, "shared-folder")
	subShare := iorCreateShare(t, c, v, sub)
	token, urlID := iorCreatePublicURL(t, c, subShare)
	fileID, revID := iorUploadFile(t, c, v, root, "report.bin", [][]byte{randBytes(512)}, randBytes(96))

	// Root link: Hash must be a non-null string even for root; ParentLinkID is nil.
	rootRes := iorOK(t, c, "GET", sp+"/links/"+root, nil)
	if rl, ok := iorReqObj(t, rootRes, "RootLinkResp", "Link"); ok {
		iorCheckLink(t, rl, "RootLink")
		if _, hasParent := iorOptStr(t, rl, "RootLink", "ParentLinkID"); hasParent {
			t.Errorf("RootLink.ParentLinkID: expected nil")
		}
		if fp, ok := iorReqObj(t, rl, "RootLink", "FolderProperties"); ok {
			iorReqStr(t, fp, "RootLink.FolderProperties", "NodeHashKey")
		}
	}

	// Shared folder with public URL: verify SharingDetails.ShareUrl fields and casing.
	subRes := iorOK(t, c, "GET", sp+"/links/"+sub, nil)
	if sl, ok := iorReqObj(t, subRes, "SubLinkResp", "Link"); ok {
		iorCheckLink(t, sl, "SubLink")
		if sd, ok := iorReqObj(t, sl, "SubLink", "SharingDetails"); ok {
			if sid := iorReqStr(t, sd, "SubLink.SharingDetails", "ShareID"); sid != subShare {
				t.Errorf("SubLink.SharingDetails.ShareID: got %q, want %q", sid, subShare)
			}
			if su, ok := iorReqObj(t, sd, "SubLink.SharingDetails", "ShareUrl"); ok {
				if gotID := iorReqStr(t, su, "ShareUrl", "ShareUrlID"); gotID != urlID {
					t.Errorf("ShareUrl.ShareUrlID: got %q, want %q", gotID, urlID)
				}
				if gotTok, _ := iorOptStr(t, su, "ShareUrl", "Token"); gotTok != token {
					t.Errorf("ShareUrl.Token: got %q, want %q", gotTok, token)
				}
				if _, ok := iorOptNum(t, su, "ShareUrl", "ExpireTime"); !ok {
					t.Errorf("ShareUrl.ExpireTime: expected number for expiring URL")
				}
			}
		}
	}

	// Committed file with thumbnail: verify FileProperties.ActiveRevision and Thumbnails.
	fileRes := iorOK(t, c, "GET", sp+"/links/"+fileID, nil)
	if fl, ok := iorReqObj(t, fileRes, "FileLinkResp", "Link"); ok {
		iorCheckLink(t, fl, "FileLink")
		if fp, ok := iorReqObj(t, fl, "FileLink", "FileProperties"); ok {
			if ar, ok := iorReqObj(t, fp, "FileLink.FileProperties", "ActiveRevision"); ok {
				if id := iorReqStr(t, ar, "ActiveRevision", "ID"); id != revID {
					t.Errorf("ActiveRevision.ID: got %q, want %q", id, revID)
				}
				if th := iorReqInt(t, ar, "ActiveRevision", "Thumbnail"); th != 1 {
					t.Errorf("ActiveRevision.Thumbnail: got %d, want 1", th)
				}
				if thumbs := iorReqArr(t, ar, "ActiveRevision", "Thumbnails"); len(thumbs) != 1 {
					t.Errorf("ActiveRevision.Thumbnails: got %d, want 1", len(thumbs))
				}
			}
		}
	}
}

// docs/inventory/apple/reads.md: POST /drive/shares/{shareID}/links/fetch_metadata
// (LinksMetadataEndpoint) and Shared models -> LinksResponse, Link.
func TestIOSReads_LinksFetchMetadata(t *testing.T) {
	c, v, root := setup(t)
	mainShare := iorMainShareID(t, c)
	dir := c.folder(v, root, "docs")
	fileID, _ := iorUploadFile(t, c, v, dir, "readme.txt", [][]byte{randBytes(300)}, randBytes(64))

	// Unknown IDs must be omitted rather than failing the batch (reads.md LinksMetadataEndpoint).
	res := iorOK(t, c, "POST", "/drive/shares/"+mainShare+"/links/fetch_metadata", J{
		"LinkIDs": []string{root, dir, fileID, "nonexistent-link-id"},
	})
	links := iorReqArr(t, res, "LinksResponse", "Links")
	parents := iorReqArr(t, res, "LinksResponse", "Parents")
	if len(links) != 3 {
		t.Fatalf("Links: got %d, want 3 (unknown omitted)", len(links))
	}
	gotIDs := make([]string, 0, len(links))
	for i, item := range links {
		lm, ok := item.(J)
		if !ok {
			t.Fatalf("Links[%d]: got %T, want object", i, item)
		}
		iorCheckLink(t, lm, fmt.Sprintf("Links[%d]", i))
		gotIDs = append(gotIDs, iorReqStr(t, lm, fmt.Sprintf("Links[%d]", i), "LinkID"))
	}
	for _, want := range []string{root, dir, fileID} {
		if !slices.Contains(gotIDs, want) {
			t.Errorf("Links missing %q: got %v", want, gotIDs)
		}
	}
	for i, item := range parents {
		pm, ok := item.(J)
		if !ok {
			t.Errorf("Parents[%d]: got %T, want object", i, item)
			continue
		}
		iorCheckLink(t, pm, fmt.Sprintf("Parents[%d]", i))
	}
}

// docs/inventory/apple/reads.md: POST /drive/shares/{shareID}/links/fetch_metadata
// (iOS PhotosMetadataLoadInteractor) and Shared models -> Link (PhotoProperties,
// AlbumProperties, RevisionShort.Photo).
func TestIOSReads_LinksFetchMetadataPhotoAndAlbum(t *testing.T) {
	c, _, _, pv, proot := photosSetup(t)
	photoShares := iorOK(t, c, "GET", "/drive/shares?ShareType=4&ShowAll=0", nil)["Shares"].([]any)
	photoShareID := photoShares[0].(J)["ShareID"].(string)

	p1 := c.photo(pv, proot, "beach.jpg", 1700000100, "", []int{0, 1})
	albumID := c.ok("POST", "/drive/photos/volumes/"+pv+"/albums", J{
		"Locked": false,
		"Link": J{
			"Name": "enc:trip", "Hash": "hash:trip", "NodePassphrase": "p", "NodePassphraseSignature": "s",
			"SignatureEmail": "alice@example.test", "NodeKey": "k", "NodeHashKey": "hk:trip", "XAttr": nil,
		},
	})["Album"].(J)["Link"].(J)["LinkID"].(string)
	c.ok("POST", "/drive/photos/volumes/"+pv+"/albums/"+albumID+"/add-multiple", J{
		"AlbumData": []J{{
			"LinkID": p1, "Hash": "album:beach", "Name": "album-enc:beach",
			"NameSignatureEmail": "alice@example.test", "NodePassphrase": "album-p", "ContentHash": "ch:beach.jpg",
		}},
	})

	res := iorOK(t, c, "POST", "/drive/shares/"+photoShareID+"/links/fetch_metadata", J{
		"LinkIDs": []string{proot, p1, albumID},
	})
	byID := map[string]J{}
	for i, item := range iorReqArr(t, res, "PhotoMeta", "Links") {
		lm := item.(J)
		iorCheckLink(t, lm, fmt.Sprintf("PhotoMeta.Links[%d]", i))
		byID[iorReqStr(t, lm, fmt.Sprintf("PhotoMeta.Links[%d]", i), "LinkID")] = lm
	}

	if pl, ok := byID[p1]; !ok {
		t.Fatalf("photo link %q missing from response", p1)
	} else {
		if pp, ok := iorReqObj(t, pl, "PhotoLink", "PhotoProperties"); ok {
			albums := iorReqArr(t, pp, "PhotoLink.PhotoProperties", "Albums")
			if len(albums) != 1 || iorReqStr(t, albums[0].(J), "PhotoProperties.Albums[0]", "AlbumLinkID") != albumID {
				t.Errorf("PhotoProperties.Albums: got %v, want AlbumLinkID %q", albums, albumID)
			}
		}
		if fp, ok := iorReqObj(t, pl, "PhotoLink", "FileProperties"); ok {
			if ar, ok := iorReqObj(t, fp, "PhotoLink.FileProperties", "ActiveRevision"); ok {
				if ph, ok := iorReqObj(t, ar, "PhotoLink.ActiveRevision", "Photo"); ok {
					iorCheckPhotoObj(t, ph, "PhotoLink.ActiveRevision.Photo")
				}
			}
		}
	}

	if al, ok := byID[albumID]; !ok {
		t.Fatalf("album link %q missing from response", albumID)
	} else {
		if typ := iorReqInt(t, al, "AlbumLink", "Type"); typ != 3 {
			t.Errorf("AlbumLink.Type: got %d, want 3", typ)
		}
		if ap, ok := iorReqObj(t, al, "AlbumLink", "AlbumProperties"); ok {
			if cnt := iorReqInt(t, ap, "AlbumLink.AlbumProperties", "PhotoCount"); cnt != 1 {
				t.Errorf("AlbumProperties.PhotoCount: got %d, want 1", cnt)
			}
		}
	}
}

// docs/inventory/apple/reads.md: GET /drive/shares/{shareID}/folders/{folderID}/children
// (FolderChildrenEndpoint) and Shared models -> Link.
func TestIOSReads_FolderChildrenLegacy(t *testing.T) {
	c, v, root := setup(t)
	mainShare := iorMainShareID(t, c)
	basePath := "/drive/shares/" + mainShare + "/folders/" + root + "/children"

	f1 := c.folder(v, root, "alpha")
	f2 := c.folder(v, root, "beta")
	fileID, _ := iorUploadFile(t, c, v, root, "gamma.bin", [][]byte{randBytes(400)}, randBytes(80))
	trashed := c.folder(v, root, "trashed")
	c.ok("POST", "/drive/v2/volumes/"+v+"/trash_multiple", J{"LinkIDs": []string{trashed}})
	draftID := c.ok("POST", "/drive/v2/volumes/"+v+"/files", J{
		"ParentLinkID": root, "Name": "enc:draft.txt", "Hash": "hash:draft.txt", "MIMEType": "text/plain",
		"NodeKey": "k", "NodePassphrase": "p", "NodePassphraseSignature": "s",
		"ContentKeyPacket": base64.StdEncoding.EncodeToString(randBytes(96)), "ContentKeyPacketSignature": "cks",
		"SignatureAddress": "alice@example.test",
	})["File"].(J)["ID"].(string)

	// Default active listing with iOS PageSize=150: excludes draft and trashed.
	res := iorOK(t, c, "GET", basePath+"?Page=0&PageSize=150", nil)
	links := iorReqArr(t, res, "Children", "Links")
	if len(links) != 3 {
		t.Fatalf("Page=0&PageSize=150: got %d links, want 3 active", len(links))
	}
	for i, item := range links {
		iorCheckLink(t, item.(J), fmt.Sprintf("Children.Links[%d]", i))
	}

	// Sort/Desc options sent by NodesFetching.swift.
	for _, q := range []string{
		"?Page=0&PageSize=150&Sort=ModifyTime&Desc=1",
		"?Page=0&PageSize=150&Sort=MIMEType&Desc=0",
		"?Page=0&PageSize=150&Sort=Size&Desc=1",
	} {
		sr := iorOK(t, c, "GET", basePath+q, nil)
		if got := iorReqArr(t, sr, q, "Links"); len(got) != 3 {
			t.Errorf("%s: got %d links, want 3", q, len(got))
		}
	}

	// Paging stops when a page has fewer than PageSize items, and past the end is [].
	p0 := iorReqArr(t, iorOK(t, c, "GET", basePath+"?Page=0&PageSize=2", nil), "Page0", "Links")
	p1 := iorReqArr(t, iorOK(t, c, "GET", basePath+"?Page=1&PageSize=2", nil), "Page1", "Links")
	p2 := iorReqArr(t, iorOK(t, c, "GET", basePath+"?Page=2&PageSize=2", nil), "Page2", "Links")
	if len(p0) != 2 || len(p1) != 1 || len(p2) != 0 {
		t.Errorf("paging lengths: got %d, %d, %d; want 2, 1, 0", len(p0), len(p1), len(p2))
	}

	// ShowAll=1 (ScanNodeOperation.swift): includes draft (State 0) and trashed (State 2).
	allRes := iorOK(t, c, "GET", basePath+"?Page=0&PageSize=150&ShowAll=1", nil)
	allLinks := iorReqArr(t, allRes, "ShowAll", "Links")
	if len(allLinks) != 5 {
		t.Fatalf("ShowAll=1: got %d links, want 5", len(allLinks))
	}
	states := map[string]int64{}
	for i, item := range allLinks {
		lm := item.(J)
		ctx := fmt.Sprintf("ShowAll.Links[%d]", i)
		iorCheckLink(t, lm, ctx)
		id := iorReqStr(t, lm, ctx, "LinkID")
		states[id] = iorReqInt(t, lm, ctx, "State")
		if id == trashed {
			if _, ok := iorOptNum(t, lm, ctx, "Trashed"); !ok {
				t.Errorf("%s.Trashed: expected number on trashed link", ctx)
			}
		}
	}
	if states[f1] != 1 || states[f2] != 1 || states[fileID] != 1 || states[trashed] != 2 || states[draftID] != 0 {
		t.Errorf("unexpected states with ShowAll=1: %v", states)
	}
}

// docs/inventory/apple/reads.md: GET /drive/v2/volumes/{volumeID}/folders/{folderID}/children
// (FolderChildrenListV2Endpoint).
func TestIOSReads_FolderChildrenV2(t *testing.T) {
	c, v, root := setup(t)
	f1 := c.folder(v, root, "one")
	f2 := c.folder(v, root, "two")
	fileID, _ := iorUploadFile(t, c, v, root, "three.bin", [][]byte{randBytes(128)}, nil)
	basePath := "/drive/v2/volumes/" + v + "/folders/" + root + "/children"

	// FoldersOnly=0 returns all active children; More must be a JSON boolean.
	res0 := iorOK(t, c, "GET", basePath+"?FoldersOnly=0", nil)
	ids0 := iorReqStrSlice(t, res0, "V2Children0", "LinkIDs")
	if len(ids0) != 3 || !slices.Contains(ids0, f1) || !slices.Contains(ids0, f2) || !slices.Contains(ids0, fileID) {
		t.Errorf("FoldersOnly=0 LinkIDs: got %v, want [%s %s %s]", ids0, f1, f2, fileID)
	}
	if iorReqBool(t, res0, "V2Children0", "More") {
		t.Errorf("V2Children0.More: got true, want false")
	}
	if anchor, ok := iorOptStr(t, res0, "V2Children0", "AnchorID"); ok {
		t.Errorf("V2Children0.AnchorID: got %q when More=false, want null/absent", anchor)
	}

	// FoldersOnly=1 returns only folders.
	res1 := iorOK(t, c, "GET", basePath+"?FoldersOnly=1", nil)
	ids1 := iorReqStrSlice(t, res1, "V2Children1", "LinkIDs")
	if len(ids1) != 2 || slices.Contains(ids1, fileID) {
		t.Errorf("FoldersOnly=1 LinkIDs: got %v, want only folders [%s %s]", ids1, f1, f2)
	}
	if iorReqBool(t, res1, "V2Children1", "More") {
		t.Errorf("V2Children1.More: got true, want false")
	}

	// AnchorID advances past the named child.
	resAnchor := iorOK(t, c, "GET", basePath+"?FoldersOnly=0&AnchorID="+f1, nil)
	idsAnchor := iorReqStrSlice(t, resAnchor, "V2ChildrenAnchor", "LinkIDs")
	if len(idsAnchor) != 2 || slices.Contains(idsAnchor, f1) {
		t.Errorf("AnchorID=%s LinkIDs: got %v, want [%s %s]", f1, idsAnchor, f2, fileID)
	}
	if iorReqBool(t, resAnchor, "V2ChildrenAnchor", "More") {
		t.Errorf("V2ChildrenAnchor.More: got true, want false")
	}
}

// docs/inventory/apple/reads.md: GET /drive/shares/{shareID}/files/{fileID}/revisions/{revisionID}
// (RevisionEndpoint) and Shared models -> Revision, Block.
func TestIOSReads_Revision(t *testing.T) {
	c, v, root := setup(t)
	mainShare := iorMainShareID(t, c)
	sp := "/drive/shares/" + mainShare

	b1, b2 := randBytes(4096), randBytes(1024)
	thumb := randBytes(256)
	file1, rev1 := iorUploadFile(t, c, v, root, "multi.bin", [][]byte{b1, b2}, thumb)
	file2, rev2 := iorUploadFile(t, c, v, root, "plain.bin", [][]byte{randBytes(512)}, nil)

	// RevisionEndpoint always sends ?random=0..100 and expects all blocks at once.
	res1 := iorOK(t, c, "GET", sp+"/files/"+file1+"/revisions/"+rev1+"?random=42", nil)
	r1, ok := iorReqObj(t, res1, "Revision1Resp", "Revision")
	if !ok {
		return
	}
	iorCheckRevision(t, r1, "Revision1")
	if id := iorReqStr(t, r1, "Revision1", "ID"); id != rev1 {
		t.Errorf("Revision1.ID: got %q, want %q", id, rev1)
	}
	if th := iorReqInt(t, r1, "Revision1", "Thumbnail"); th != 1 {
		t.Errorf("Revision1.Thumbnail: got %d, want 1", th)
	}
	thumbSum := sha256.Sum256(thumb)
	if thHash, ok := iorOptStr(t, r1, "Revision1", "ThumbnailHash"); !ok || thHash != base64.StdEncoding.EncodeToString(thumbSum[:]) {
		t.Errorf("Revision1.ThumbnailHash: got %q, want sha256 of thumbnail", thHash)
	}
	blocks := iorReqArr(t, r1, "Revision1", "Blocks")
	if len(blocks) != 2 {
		t.Fatalf("Revision1.Blocks: got %d, want 2", len(blocks))
	}
	u0 := iorReqStr(t, blocks[0].(J), "Revision1.Blocks[0]", "URL")
	u1 := iorReqStr(t, blocks[1].(J), "Revision1.Blocks[1]", "URL")
	if u0 == u1 {
		t.Errorf("block URLs are not unique (%q); iOS keys DownloadBlock rows by downloadUrl", u0)
	}
	for i, raw := range [][]byte{b1, b2} {
		sum := sha256.Sum256(raw)
		wantHash := base64.StdEncoding.EncodeToString(sum[:])
		bm := blocks[i].(J)
		if idx := iorReqInt(t, bm, fmt.Sprintf("Blocks[%d]", i), "Index"); idx != int64(i+1) {
			t.Errorf("Blocks[%d].Index: got %d, want %d", i, idx, i+1)
		}
		if h := iorReqStr(t, bm, fmt.Sprintf("Blocks[%d]", i), "Hash"); h != wantHash {
			t.Errorf("Blocks[%d].Hash: got %q, want %q", i, h, wantHash)
		}
	}

	// File without a thumbnail must report Thumbnail as integer 0, not bool false.
	res2 := iorOK(t, c, "GET", sp+"/files/"+file2+"/revisions/"+rev2+"?random=0", nil)
	if r2, ok := iorReqObj(t, res2, "Revision2Resp", "Revision"); ok {
		iorCheckRevision(t, r2, "Revision2")
		if th := iorReqInt(t, r2, "Revision2", "Thumbnail"); th != 0 {
			t.Errorf("Revision2.Thumbnail: got %d, want 0", th)
		}
	}
}

// docs/inventory/apple/reads.md: GET {Block.URL} (DownloadBlockEndpoint) and
// docs/inventory/apple.md #11: iOS GETs Revision.Blocks[].URL verbatim with
// bearer session headers and NO pm-storage-token header, accepting only HTTP 200.
func TestIOSReads_DownloadBlock(t *testing.T) {
	c, v, root := setup(t)
	mainShare := iorMainShareID(t, c)
	b1, b2 := randBytes(4096), randBytes(1500)
	fileID, revID := iorUploadFile(t, c, v, root, "download.bin", [][]byte{b1, b2}, nil)

	revRes := iorOK(t, c, "GET", "/drive/shares/"+mainShare+"/files/"+fileID+"/revisions/"+revID+"?random=7", nil)
	rev, ok := iorReqObj(t, revRes, "RevResp", "Revision")
	if !ok {
		return
	}
	blocks := iorReqArr(t, rev, "RevResp.Revision", "Blocks")
	if len(blocks) != 2 {
		t.Fatalf("got %d blocks, want 2", len(blocks))
	}

	want := [][]byte{b1, b2}
	seenURLs := map[string]bool{}
	for i, item := range blocks {
		bm := item.(J)
		blockURL := iorReqStr(t, bm, fmt.Sprintf("Blocks[%d]", i), "URL")
		iorCheckURL(t, fmt.Sprintf("Blocks[%d]", i), "URL", blockURL, true)
		if seenURLs[blockURL] {
			t.Errorf("Blocks[%d].URL duplicates %q", i, blockURL)
		}
		seenURLs[blockURL] = true

		// Exact DownloadBlockEndpoint header set: bypasses ProtonCore, no pm-storage-token.
		req, err := http.NewRequest("GET", blockURL, nil)
		if err != nil {
			t.Fatalf("Blocks[%d] request: %v", i, err)
		}
		req.Header.Set("x-pm-appversion", "ios-drive@3.1.0+1")
		req.Header.Set("Accept", "application/vnd.protonmail.v1+json")
		req.Header.Set("Content-Type", "application/json;charset=utf-8")
		req.Header.Set("Authorization", "Bearer "+c.tok)
		req.Header.Set("x-pm-uid", c.uid)

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", blockURL, err)
		}
		got, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			t.Fatalf("read %s: %v", blockURL, err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Errorf("GET %s without pm-storage-token: status %d, want 200 (body=%s)", blockURL, resp.StatusCode, got)
			continue
		}
		if !bytes.Equal(got, want[i]) {
			t.Errorf("Blocks[%d] downloaded bytes differ (got %d bytes, want %d)", i, len(got), len(want[i]))
		}
	}
}

// docs/inventory/apple/reads.md: GET /drive/volumes/{volumeID}/events/latest (LatestEventEndpoint).
func TestIOSReads_LatestEvent(t *testing.T) {
	c, v, _ := setup(t)
	res := iorOK(t, c, "GET", "/drive/volumes/"+v+"/events/latest", nil)
	if id := iorReqStr(t, res, "LatestEvent", "EventID"); id == "" {
		t.Errorf("LatestEvent.EventID: empty")
	}
}

// docs/inventory/apple/reads.md: GET /drive/volumes/{volumeID}/events/{eventID}
// (EventsEndpoint) and Shared models -> Link, Event types.
func TestIOSReads_Events(t *testing.T) {
	c, v, root := setup(t)
	mainShare := iorMainShareID(t, c)
	start := iorReqStr(t, iorOK(t, c, "GET", "/drive/volumes/"+v+"/events/latest", nil), "Latest", "EventID")

	// Empty poll: More and Refresh must be integers (0), not JSON booleans.
	empty := iorOK(t, c, "GET", "/drive/volumes/"+v+"/events/"+start, nil)
	if gotID := iorReqStr(t, empty, "EmptyEvents", "EventID"); gotID != start {
		t.Errorf("EmptyEvents.EventID: got %q, want %q", gotID, start)
	}
	if more := iorReqInt(t, empty, "EmptyEvents", "More"); more != 0 {
		t.Errorf("EmptyEvents.More: got %d, want 0", more)
	}
	if ref := iorReqInt(t, empty, "EmptyEvents", "Refresh"); ref != 0 {
		t.Errorf("EmptyEvents.Refresh: got %d, want 0", ref)
	}
	if evs := iorReqArr(t, empty, "EmptyEvents", "Events"); len(evs) != 0 {
		t.Errorf("EmptyEvents.Events: got %d, want 0", len(evs))
	}

	// Produce create (1), updateContent (2), and updateMetadata (3) events.
	dir := c.folder(v, root, "events-dir")
	iorUploadFile(t, c, v, root, "thumb.bin", [][]byte{randBytes(512)}, randBytes(128))
	fRev, rev1 := iorUploadFile(t, c, v, root, "doc.bin", [][]byte{randBytes(256)}, nil)
	rev2 := c.ok("POST", "/drive/v2/volumes/"+v+"/files/"+fRev+"/revisions", J{
		"CurrentRevisionID": rev1, "ClientUID": "ios-client-1",
	})["Revision"].(J)["ID"].(string)
	c.ok("PUT", "/drive/v2/volumes/"+v+"/files/"+fRev+"/revisions/"+rev2, J{
		"ManifestSignature": "m2", "SignatureAddress": "alice@example.test",
		"XAttr": "enc:x2", "ChecksumVerified": true,
	})
	c.ok("PUT", "/drive/v2/volumes/"+v+"/links/"+dir+"/rename", J{
		"Name": "enc:events-dir-2", "Hash": "hash:events-dir-2", "OriginalHash": "hash:events-dir",
		"NameSignatureEmail": "alice@example.test",
	})

	page1 := iorOK(t, c, "GET", "/drive/volumes/"+v+"/events/"+start, nil)
	nextCursor := iorReqStr(t, page1, "EventsPage1", "EventID")
	if nextCursor == "" || nextCursor == start {
		t.Errorf("EventsPage1.EventID: got %q, want cursor past %q", nextCursor, start)
	}
	iorCheckEnum(t, "EventsPage1", "More", iorReqInt(t, page1, "EventsPage1", "More"), 0, 1)
	iorCheckEnum(t, "EventsPage1", "Refresh", iorReqInt(t, page1, "EventsPage1", "Refresh"), 0, 1)

	seenTypes := map[int64]bool{}
	for i, item := range iorReqArr(t, page1, "EventsPage1", "Events") {
		ev := item.(J)
		ctx := fmt.Sprintf("EventsPage1.Events[%d]", i)
		if eid := iorReqStr(t, ev, ctx, "EventID"); eid == "" {
			t.Errorf("%s.EventID: empty", ctx)
		}
		et := iorReqInt(t, ev, ctx, "EventType")
		iorCheckEnum(t, ctx, "EventType", et, 0, 1, 2, 3)
		seenTypes[et] = true
		iorReqNum(t, ev, ctx, "CreateTime")
		if data, ok := iorOptObj(t, ev, ctx, "Data"); ok {
			iorOptStr(t, data, ctx+".Data", "ExternalInvitationSignup")
		}
		if et == 0 {
			if lm, ok := iorReqObj(t, ev, ctx, "Link"); ok {
				iorReqStr(t, lm, ctx+".Link", "LinkID")
			}
		} else {
			if cs := iorReqStr(t, ev, ctx, "ContextShareID"); cs != mainShare {
				t.Errorf("%s.ContextShareID: got %q, want %q", ctx, cs, mainShare)
			}
			if lm, ok := iorReqObj(t, ev, ctx, "Link"); ok {
				iorCheckLink(t, lm, ctx+".Link")
			}
		}
	}
	for _, want := range []int64{1, 2, 3} {
		if !seenTypes[want] {
			t.Errorf("EventsPage1 missing EventType %d (saw %v)", want, seenTypes)
		}
	}

	// Produce a delete (0) event and verify minimal {LinkID} Link shape.
	gone := c.folder(v, root, "gone")
	c.ok("POST", "/drive/v2/volumes/"+v+"/trash_multiple", J{"LinkIDs": []string{gone}})
	c.ok("POST", "/drive/v2/volumes/"+v+"/trash/delete_multiple", J{"LinkIDs": []string{gone}})

	page2 := iorOK(t, c, "GET", "/drive/volumes/"+v+"/events/"+nextCursor, nil)
	iorCheckEnum(t, "EventsPage2", "More", iorReqInt(t, page2, "EventsPage2", "More"), 0, 1)
	iorCheckEnum(t, "EventsPage2", "Refresh", iorReqInt(t, page2, "EventsPage2", "Refresh"), 0, 1)
	sawDelete := false
	for i, item := range iorReqArr(t, page2, "EventsPage2", "Events") {
		ev := item.(J)
		ctx := fmt.Sprintf("EventsPage2.Events[%d]", i)
		et := iorReqInt(t, ev, ctx, "EventType")
		iorCheckEnum(t, ctx, "EventType", et, 0, 1, 2, 3)
		iorReqNum(t, ev, ctx, "CreateTime")
		if lm, ok := iorReqObj(t, ev, ctx, "Link"); ok {
			if et == 0 && iorReqStr(t, lm, ctx+".Link", "LinkID") == gone {
				sawDelete = true
			}
		}
	}
	if !sawDelete {
		t.Errorf("EventsPage2 missing delete event (EventType 0) for %q", gone)
	}
}

// docs/inventory/apple/reads.md: GET /drive/volumes/{volumeID}/trash (ListVolumeTrashEndpoint).
func TestIOSReads_VolumeTrash(t *testing.T) {
	c, v, root := setup(t)
	mainShare := iorMainShareID(t, c)
	a := c.folder(v, root, "trash-folder")
	f, _ := iorUploadFile(t, c, v, root, "trash-file.bin", [][]byte{randBytes(128)}, nil)
	c.ok("POST", "/drive/v2/volumes/"+v+"/trash_multiple", J{"LinkIDs": []string{a, f}})

	// iOS always sends Page (0-based) and PageSize=150, stopping on an empty Trash array.
	p0 := iorOK(t, c, "GET", "/drive/volumes/"+v+"/trash?Page=0&PageSize=150", nil)
	trash0 := iorReqArr(t, p0, "TrashPage0", "Trash")
	if len(trash0) != 1 {
		t.Fatalf("TrashPage0.Trash: got %d entries, want 1", len(trash0))
	}
	entry := trash0[0].(J)
	if sid := iorReqStr(t, entry, "Trash[0]", "ShareID"); sid != mainShare {
		t.Errorf("Trash[0].ShareID: got %q, want %q", sid, mainShare)
	}
	linkIDs := iorReqStrSlice(t, entry, "Trash[0]", "LinkIDs")
	parentIDs := iorReqStrSlice(t, entry, "Trash[0]", "ParentIDs")
	if len(linkIDs) != 2 || !slices.Contains(linkIDs, a) || !slices.Contains(linkIDs, f) {
		t.Errorf("Trash[0].LinkIDs: got %v, want [%s %s]", linkIDs, a, f)
	}
	if len(parentIDs) != 2 || parentIDs[0] != root || parentIDs[1] != root {
		t.Errorf("Trash[0].ParentIDs: got %v, want [%s %s]", parentIDs, root, root)
	}

	p1 := iorOK(t, c, "GET", "/drive/volumes/"+v+"/trash?Page=1&PageSize=150", nil)
	if trash1 := iorReqArr(t, p1, "TrashPage1", "Trash"); len(trash1) != 0 {
		t.Errorf("TrashPage1.Trash: got %d entries, want 0", len(trash1))
	}
}

// docs/inventory/apple/reads.md: GET /drive/devices (ListDevicesEndpoint).
func TestIOSReads_Devices(t *testing.T) {
	c, v, _ := setup(t)
	body := deviceBody(c, 2)
	body["Device"].(J)["SyncState"] = 1
	body["Share"].(J)["Name"] = "enc:macbook"
	body["Share"].(J)["Passphrase"] = iorArmoredPassphrase(t)
	created := c.ok("POST", "/drive/devices", body)["Device"].(J)
	devID := created["DeviceID"].(string)
	shareID := created["ShareID"].(string)
	linkID := created["LinkID"].(string)
	c.ok("PUT", "/drive/devices/"+devID, J{"Device": J{"LastSyncTime": 1700000000}})

	res := iorOK(t, c, "GET", "/drive/devices", nil)
	devs := iorReqArr(t, res, "DevicesResp", "Devices")
	if len(devs) != 1 {
		t.Fatalf("Devices: got %d, want 1", len(devs))
	}
	item := devs[0].(J)
	if d, ok := iorReqObj(t, item, "Devices[0]", "Device"); ok {
		if id := iorReqStr(t, d, "Device", "DeviceID"); id != devID {
			t.Errorf("Device.DeviceID: got %q, want %q", id, devID)
		}
		if vid := iorReqStr(t, d, "Device", "VolumeID"); vid != v {
			t.Errorf("Device.VolumeID: got %q, want %q", vid, v)
		}
		// CreationTime, ModifyTime, LastSyncTime are Swift Date -> must be JSON numbers.
		iorReqNum(t, d, "Device", "CreationTime")
		iorOptNum(t, d, "Device", "ModifyTime")
		if ls, ok := iorOptNum(t, d, "Device", "LastSyncTime"); !ok || ls != 1700000000 {
			t.Errorf("Device.LastSyncTime: got %v (ok=%v), want 1700000000", ls, ok)
		}
		if typ := iorReqInt(t, d, "Device", "Type"); typ != 2 {
			t.Errorf("Device.Type: got %d, want 2", typ)
		}
		if ss := iorReqInt(t, d, "Device", "SyncState"); ss != 1 {
			t.Errorf("Device.SyncState: got %d, want 1", ss)
		}
	}
	if sh, ok := iorReqObj(t, item, "Devices[0]", "Share"); ok {
		if sid := iorReqStr(t, sh, "Share", "ShareID"); sid != shareID {
			t.Errorf("Share.ShareID: got %q, want %q", sid, shareID)
		}
		if name := iorReqStr(t, sh, "Share", "Name"); name != "enc:macbook" {
			t.Errorf("Share.Name: got %q, want enc:macbook", name)
		}
		if lid := iorReqStr(t, sh, "Share", "LinkID"); lid != linkID {
			t.Errorf("Share.LinkID: got %q, want %q", lid, linkID)
		}
	}

	// Follow-up share bootstrap per device (reads.md ListDevicesEndpoint notes).
	devShare := iorOK(t, c, "GET", "/drive/shares/"+shareID, nil)
	iorCheckShareBootstrap(t, devShare, "DeviceShare")
	if typ := iorReqInt(t, devShare, "DeviceShare", "Type"); typ != 3 {
		t.Errorf("DeviceShare.Type: got %d, want 3", typ)
	}
}

// docs/inventory/apple/reads.md: GET /drive/v2/shares/{shareID}/members
// (ListShareMemberEndPoint) and Shared models -> ShareMember.
func TestIOSReads_ShareMembers(t *testing.T) {
	alice, bob := twoUsers(t)
	v, root := alice.bootstrap()
	shared := alice.folder(v, root, "team")
	shareID := iorCreateShare(t, alice, v, shared)
	inv := alice.ok("POST", "/drive/v2/shares/"+shareID+"/invitations", J{
		"Invitation": J{
			"InviterEmail": "alice@example.test", "InviteeEmail": "bob@example.test",
			"Permissions": 4, "KeyPacket": base64.StdEncoding.EncodeToString([]byte("kp-bob")),
			"KeyPacketSignature": "kps-bob",
		},
	})["Invitation"].(J)["InvitationID"].(string)
	bob.ok("POST", "/drive/v2/shares/invitations/"+inv+"/accept", J{"SessionKeySignature": "sks-bob"})

	res := iorOK(t, alice, "GET", "/drive/v2/shares/"+shareID+"/members", nil)
	members := iorReqArr(t, res, "MembersResp", "Members")
	if len(members) != 1 {
		t.Fatalf("Members: got %d, want 1", len(members))
	}
	m := members[0].(J)
	iorCheckShareMember(t, m, "Members[0]")
	if email := iorReqStr(t, m, "Members[0]", "Email"); email != "bob@example.test" {
		t.Errorf("Members[0].Email: got %q, want bob@example.test", email)
	}
	if perms := iorReqInt(t, m, "Members[0]", "Permissions"); perms != 4 {
		t.Errorf("Members[0].Permissions: got %d, want 4", perms)
	}
}

// docs/inventory/apple/reads.md: GET /drive/v2/shares/{shareID}/invitations
// (ShareInvitationListEndpoint) and Shared models -> ShareMemberInvitation.
func TestIOSReads_ShareInvitations(t *testing.T) {
	alice, _ := twoUsers(t)
	v, root := alice.bootstrap()
	shared := alice.folder(v, root, "invite-folder")
	shareID := iorCreateShare(t, alice, v, shared)
	invID := alice.ok("POST", "/drive/v2/shares/"+shareID+"/invitations", J{
		"Invitation": J{
			"InviterEmail": "alice@example.test", "InviteeEmail": "bob@example.test",
			"Permissions": 6, "KeyPacket": base64.StdEncoding.EncodeToString([]byte("kp-inv")),
			"KeyPacketSignature": "kps-inv",
		},
	})["Invitation"].(J)["InvitationID"].(string)

	res := iorOK(t, alice, "GET", "/drive/v2/shares/"+shareID+"/invitations", nil)
	invs := iorReqArr(t, res, "InvitationsResp", "Invitations")
	if len(invs) != 1 {
		t.Fatalf("Invitations: got %d, want 1", len(invs))
	}
	inv := invs[0].(J)
	iorCheckShareMemberInvitation(t, inv, "Invitations[0]")
	if got := iorReqStr(t, inv, "Invitations[0]", "InvitationID"); got != invID {
		t.Errorf("Invitations[0].InvitationID: got %q, want %q", got, invID)
	}
	if perms := iorReqInt(t, inv, "Invitations[0]", "Permissions"); perms != 6 {
		t.Errorf("Invitations[0].Permissions: got %d, want 6", perms)
	}
}

// docs/inventory/apple/reads.md: GET /drive/v2/shares/{shareID}/external-invitations
// (ListExternalInvitationsEndpoint) and Shared models -> ExternalInvitation.
func TestIOSReads_ExternalInvitations(t *testing.T) {
	c, st := newAlice(t)
	v, root := c.bootstrap()
	shared := c.folder(v, root, "ext-folder")
	shareID := iorCreateShare(t, c, v, shared)
	addrID, _ := iorAddress(t, c)
	extID := c.ok("POST", "/drive/v2/shares/"+shareID+"/external-invitations", J{
		"ExternalInvitation": J{
			"InviterAddressID": addrID, "InviteeEmail": "outsider@example.test",
			"Permissions": 4, "ExternalInvitationSignature": "ext-sig",
		},
	})["ExternalInvitation"].(J)["ExternalInvitationID"].(string)

	// State 1 = pending before the invitee registers.
	res1 := iorOK(t, c, "GET", "/drive/v2/shares/"+shareID+"/external-invitations", nil)
	list1 := iorReqArr(t, res1, "ExtPending", "ExternalInvitations")
	if len(list1) != 1 {
		t.Fatalf("pending ExternalInvitations: got %d, want 1", len(list1))
	}
	e1 := list1[0].(J)
	iorCheckExternalInvitation(t, e1, "ExtPending[0]")
	if got := iorReqStr(t, e1, "ExtPending[0]", "ExternalInvitationID"); got != extID {
		t.Errorf("ExternalInvitationID: got %q, want %q", got, extID)
	}
	if state := iorReqInt(t, e1, "ExtPending[0]", "State"); state != 1 {
		t.Errorf("ExtPending[0].State: got %d, want 1 (pending)", state)
	}

	// State 2 = registered after the invitee creates an account.
	if _, err := account.Create(st, account.Params{
		Name: "outsider", Email: "outsider@example.test", Password: []byte("password outsider"), MaxSpace: 64 << 20,
	}); err != nil {
		t.Fatal(err)
	}
	res2 := iorOK(t, c, "GET", "/drive/v2/shares/"+shareID+"/external-invitations", nil)
	list2 := iorReqArr(t, res2, "ExtRegistered", "ExternalInvitations")
	if len(list2) != 1 {
		t.Fatalf("registered ExternalInvitations: got %d, want 1", len(list2))
	}
	e2 := list2[0].(J)
	iorCheckExternalInvitation(t, e2, "ExtRegistered[0]")
	if state := iorReqInt(t, e2, "ExtRegistered[0]", "State"); state != 2 {
		t.Errorf("ExtRegistered[0].State: got %d, want 2 (registered)", state)
	}
}

// docs/inventory/apple/reads.md: GET /drive/shares/{shareID}/urls (ShareURLEndpoint)
// and Shared models -> ShareURLMeta.
func TestIOSReads_ShareURLs(t *testing.T) {
	c, v, root := setup(t)
	shared := c.folder(v, root, "pub-folder")
	shareID := iorCreateShare(t, c, v, shared)
	token, urlID := iorCreatePublicURL(t, c, shareID)

	res := iorOK(t, c, "GET", "/drive/shares/"+shareID+"/urls", nil)
	urls := iorReqArr(t, res, "ShareURLsResp", "ShareURLs")
	if len(urls) != 1 {
		t.Fatalf("ShareURLs: got %d, want 1", len(urls))
	}
	u := urls[0].(J)
	iorCheckShareURLMeta(t, u, "ShareURLs[0]")
	if got := iorReqStr(t, u, "ShareURLs[0]", "Token"); got != token {
		t.Errorf("ShareURLs[0].Token: got %q, want %q", got, token)
	}
	if got := iorReqStr(t, u, "ShareURLs[0]", "ShareURLID"); got != urlID {
		t.Errorf("ShareURLs[0].ShareURLID: got %q, want %q", got, urlID)
	}
	if _, ok := iorOptNum(t, u, "ShareURLs[0]", "ExpirationTime"); !ok {
		t.Errorf("ShareURLs[0].ExpirationTime: expected number for expiring URL")
	}
	if linksMap, ok := iorOptObj(t, res, "ShareURLsResp", "Links"); ok {
		for k, val := range linksMap {
			lm, ok := val.(J)
			if !ok {
				t.Errorf("ShareURLsResp.Links[%q]: got %T, want object", k, val)
				continue
			}
			iorCheckLink(t, lm, "ShareURLsResp.Links["+k+"]")
		}
	}
}

// docs/inventory/apple/reads.md: GET /drive/volumes/{volumeID}/urls (ListShareURLEndpoint)
// and Shared models -> ShareURLMeta.
func TestIOSReads_VolumeURLs(t *testing.T) {
	c, v, root := setup(t)
	mainShare := iorMainShareID(t, c)
	shared := c.folder(v, root, "vol-pub")
	shareID := iorCreateShare(t, c, v, shared)
	token, _ := iorCreatePublicURL(t, c, shareID)

	res := iorOK(t, c, "GET", "/drive/volumes/"+v+"/urls?Page=0&PageSize=150", nil)
	if iorReqBool(t, res, "VolumeURLs", "More") {
		t.Errorf("VolumeURLs.More: got true, want false")
	}
	ctxs := iorReqArr(t, res, "VolumeURLs", "ShareURLContexts")
	if len(ctxs) != 1 {
		t.Fatalf("ShareURLContexts: got %d, want 1", len(ctxs))
	}
	entry := ctxs[0].(J)
	if sid := iorReqStr(t, entry, "ShareURLContexts[0]", "ContextShareID"); sid != mainShare {
		t.Errorf("ContextShareID: got %q, want %q", sid, mainShare)
	}
	lids := iorReqStrSlice(t, entry, "ShareURLContexts[0]", "LinkIDs")
	if len(lids) != 1 || lids[0] != shared {
		t.Errorf("LinkIDs: got %v, want [%s]", lids, shared)
	}
	urls := iorReqArr(t, entry, "ShareURLContexts[0]", "ShareURLs")
	if len(urls) != 1 {
		t.Fatalf("ShareURLs: got %d, want 1", len(urls))
	}
	iorCheckShareURLMeta(t, urls[0].(J), "ShareURLContexts[0].ShareURLs[0]")
	if got := iorReqStr(t, urls[0].(J), "ShareURLContexts[0].ShareURLs[0]", "Token"); got != token {
		t.Errorf("Token: got %q, want %q", got, token)
	}
}

// docs/inventory/apple/reads.md: GET /auth/modulus (ShareSRPEndpoint).
func TestIOSReads_ShareSRPModulus(t *testing.T) {
	c, _, _ := setup(t)

	// Path has no /drive prefix; works both with ProtonCore's session and with base headers only.
	for name, cli := range map[string]*client{"authenticated": c, "base_headers_only": c.as("", "")} {
		res := iorOK(t, cli, "GET", "/auth/modulus", nil)
		mod := iorReqStr(t, res, name, "Modulus")
		if !strings.Contains(mod, "BEGIN PGP SIGNED MESSAGE") {
			t.Errorf("%s.Modulus: expected PGP-signed modulus, got %q", name, mod)
		}
		if id := iorReqStr(t, res, name, "ModulusID"); id == "" {
			t.Errorf("%s.ModulusID: empty", name)
		}
	}
}

// docs/inventory/apple/reads.md: GET /drive/me/settings (GetDriveUserSettingsEndpoint).
func TestIOSReads_DriveUserSettings(t *testing.T) {
	c, _, _ := setup(t)

	check := func(label string, res J) (J, J) {
		t.Helper()
		us, _ := iorReqObj(t, res, label, "UserSettings")
		if us != nil {
			iorOptInt(t, us, label+".UserSettings", "Layout")
			iorOptInt(t, us, label+".UserSettings", "Sort")
			iorOptInt(t, us, label+".UserSettings", "RevisionRetentionDays")
			iorOptBool(t, us, label+".UserSettings", "B2BPhotosEnabled")
			iorOptBool(t, us, label+".UserSettings", "DocsCommentsNotificationsEnabled")
			iorOptBool(t, us, label+".UserSettings", "DocsCommentsNotificationsIncludeDocumentName")
			if tags, ok := iorOptArr(t, us, label+".UserSettings", "PhotoTags"); ok {
				for i, item := range tags {
					f, ok := item.(float64)
					if !ok || math.Trunc(f) != f {
						t.Errorf("%s.UserSettings.PhotoTags[%d]: got %T (%v), want JSON integer", label, i, item, item)
					}
				}
			}
		}
		// All five Defaults fields are mandatory in PDClient's DriveUserSettingsResponse.
		def, _ := iorReqObj(t, res, label, "Defaults")
		if def != nil {
			iorReqInt(t, def, label+".Defaults", "RevisionRetentionDays")
			iorReqBool(t, def, label+".Defaults", "B2BPhotosEnabled")
			iorReqBool(t, def, label+".Defaults", "DocsCommentsNotificationsEnabled")
			iorReqBool(t, def, label+".Defaults", "DocsCommentsNotificationsIncludeDocumentName")
			iorReqIntSlice(t, def, label+".Defaults", "PhotoTags")
		}
		return us, def
	}

	check("InitialSettings", iorOK(t, c, "GET", "/drive/me/settings", nil))

	c.ok("PUT", "/drive/me/settings", J{
		"Layout": 1, "Sort": 2, "RevisionRetentionDays": 30,
		"DocsCommentsNotificationsEnabled": true, "DocsCommentsNotificationsIncludeDocumentName": false,
		"PhotoTags": []int{0, 2},
	})
	us, _ := check("UpdatedSettings", iorOK(t, c, "GET", "/drive/me/settings", nil))
	if us != nil {
		if v, ok := iorOptInt(t, us, "UpdatedSettings.UserSettings", "RevisionRetentionDays"); !ok || v != 30 {
			t.Errorf("RevisionRetentionDays: got %d (ok=%v), want 30", v, ok)
		}
		if v, ok := iorOptBool(t, us, "UpdatedSettings.UserSettings", "DocsCommentsNotificationsEnabled"); !ok || !v {
			t.Errorf("DocsCommentsNotificationsEnabled: got %v (ok=%v), want true", v, ok)
		}
	}
}

// docs/inventory/apple/reads.md: GET /drive/entitlements (DriveEntitlementsEndpoint).
func TestIOSReads_Entitlements(t *testing.T) {
	c, _, _ := setup(t)
	res := iorOK(t, c, "GET", "/drive/entitlements", nil)
	if ent, ok := iorReqObj(t, res, "EntitlementsResp", "Entitlements"); ok {
		iorReqBool(t, ent, "Entitlements", "PublicCollaboration")
	}
}

// docs/inventory/apple/reads.md: GET /drive/v2/checklist/get-started (DriveChecklistEndpoint).
func TestIOSReads_Checklist(t *testing.T) {
	c, _, _ := setup(t)
	res := iorOK(t, c, "GET", "/drive/v2/checklist/get-started", nil)
	iorReqStrSlice(t, res, "Checklist", "Items")
	iorOptNum(t, res, "Checklist", "CreatedAt")
	iorOptNum(t, res, "Checklist", "ExpiresAt")
	iorReqBool(t, res, "Checklist", "UserWasRewarded")
	iorReqBool(t, res, "Checklist", "Seen")
	iorReqBool(t, res, "Checklist", "Completed")
	iorReqInt(t, res, "Checklist", "RewardInGB")
	iorReqBool(t, res, "Checklist", "Visible")
}

// docs/inventory/apple/reads.md: GET /drive/me/active (ActiveEndpoint, PDClient/Activity/).
func TestIOSReads_ActivityActive(t *testing.T) {
	c, _, _ := setup(t)
	res := iorOKHeaders(t, c, "GET", "/drive/me/active", nil, map[string]string{
		"x-pm-appversion": "macos-drive@3.2.0+1",
	})
	if !iorReqBool(t, res, "ActiveResp", "Active") {
		t.Errorf("ActiveResp.Active: got false, want true")
	}
}

// docs/inventory/apple/reads.md: GET /drive/v2/shared-bookmarks (ListBookmarksEndpoint)
// and DELETE /drive/v2/urls/{token}/bookmark (DeleteBookmarkEndpoint).
func TestIOSReads_Bookmarks(t *testing.T) {
	c, v, root := setup(t)
	addrID, addrKeyID := iorAddress(t, c)

	dir := c.folder(v, root, "bm-folder")
	dirShare := iorCreateShare(t, c, v, dir)
	dirToken, _ := iorCreatePublicURL(t, c, dirShare)

	fileID, _ := iorUploadFile(t, c, v, root, "bm-file.bin", [][]byte{randBytes(350)}, randBytes(80))
	fileShare := iorCreateShare(t, c, v, fileID)
	fileToken, _ := iorCreatePublicURL(t, c, fileShare)

	bmBody := J{"BookmarkShareURL": J{"AddressID": addrID, "AddressKeyID": addrKeyID, "EncryptedUrlPassword": "enc-url-pw"}}
	c.ok("POST", "/drive/v2/urls/"+dirToken+"/bookmark", bmBody)
	c.ok("POST", "/drive/v2/urls/"+fileToken+"/bookmark", bmBody)

	res := iorOK(t, c, "GET", "/drive/v2/shared-bookmarks", nil)
	bms := iorReqArr(t, res, "BookmarksResp", "Bookmarks")
	if len(bms) != 2 {
		t.Fatalf("Bookmarks: got %d, want 2", len(bms))
	}

	byToken := map[string]J{}
	for i, item := range bms {
		bm := item.(J)
		ctx := fmt.Sprintf("Bookmarks[%d]", i)
		if pw := iorReqStr(t, bm, ctx, "EncryptedUrlPassword"); pw != "enc-url-pw" {
			t.Errorf("%s.EncryptedUrlPassword: got %q, want enc-url-pw", ctx, pw)
		}
		if ct := iorReqInt(t, bm, ctx, "CreateTime"); ct <= 0 {
			t.Errorf("%s.CreateTime: got %d, want > 0", ctx, ct)
		}
		tok, ok := iorReqObj(t, bm, ctx, "Token")
		if !ok {
			continue
		}
		tctx := ctx + ".Token"
		tv := iorReqStr(t, tok, tctx, "Token")
		byToken[tv] = tok
		lt := iorReqInt(t, tok, tctx, "LinkType")
		iorCheckEnum(t, tctx, "LinkType", lt, 1, 2, 3)
		iorReqStr(t, tok, tctx, "LinkID")
		iorReqStr(t, tok, tctx, "SharePasswordSalt")
		iorReqStr(t, tok, tctx, "SharePassphrase")
		iorReqStr(t, tok, tctx, "ShareKey")
		iorReqStr(t, tok, tctx, "NodePassphrase")
		iorReqStr(t, tok, tctx, "NodeKey")
		iorReqStr(t, tok, tctx, "Name")
		iorOptStr(t, tok, tctx, "ContentKeyPacket")
		iorOptStr(t, tok, tctx, "MIMEType")
		iorReqInt(t, tok, tctx, "Permissions")
		iorOptInt(t, tok, tctx, "Size")
		iorOptStr(t, tok, tctx, "NodeHashKey")
		if th, ok := iorOptObj(t, tok, tctx, "ThumbnailURLInfo"); ok {
			iorOptStr(t, th, tctx+".ThumbnailURLInfo", "Url")
			iorOptStr(t, th, tctx+".ThumbnailURLInfo", "BareURL")
			iorOptStr(t, th, tctx+".ThumbnailURLInfo", "Token")
		}
	}

	if dt, ok := byToken[dirToken]; !ok {
		t.Errorf("folder bookmark %q missing", dirToken)
	} else {
		if lt := iorReqInt(t, dt, "DirBookmark.Token", "LinkType"); lt != 1 {
			t.Errorf("DirBookmark.Token.LinkType: got %d, want 1", lt)
		}
		if _, ok := iorOptStr(t, dt, "DirBookmark.Token", "NodeHashKey"); !ok {
			t.Errorf("DirBookmark.Token.NodeHashKey: expected string on folder bookmark")
		}
	}
	if ft, ok := byToken[fileToken]; !ok {
		t.Errorf("file bookmark %q missing", fileToken)
	} else {
		if lt := iorReqInt(t, ft, "FileBookmark.Token", "LinkType"); lt != 2 {
			t.Errorf("FileBookmark.Token.LinkType: got %d, want 2", lt)
		}
		if _, ok := iorOptStr(t, ft, "FileBookmark.Token", "ContentKeyPacket"); !ok {
			t.Errorf("FileBookmark.Token.ContentKeyPacket: expected string on file bookmark")
		}
		if sz, ok := iorOptInt(t, ft, "FileBookmark.Token", "Size"); !ok || sz <= 0 {
			t.Errorf("FileBookmark.Token.Size: got %d (ok=%v), want > 0", sz, ok)
		}
	}

	// DELETE /drive/v2/urls/{token}/bookmark removes the saved bookmark.
	iorOK(t, c, "DELETE", "/drive/v2/urls/"+dirToken+"/bookmark", nil)
	after := iorOK(t, c, "GET", "/drive/v2/shared-bookmarks", nil)
	remaining := iorReqArr(t, after, "BookmarksAfterDelete", "Bookmarks")
	if len(remaining) != 1 {
		t.Fatalf("Bookmarks after delete: got %d, want 1", len(remaining))
	}
	if tok, ok := iorReqObj(t, remaining[0].(J), "Remaining[0]", "Token"); ok {
		if got := iorReqStr(t, tok, "Remaining[0].Token", "Token"); got != fileToken {
			t.Errorf("remaining bookmark token: got %q, want %q", got, fileToken)
		}
	}
}
