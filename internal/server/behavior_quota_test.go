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
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/store"
)

func quotaSHA256(b []byte) string {
	sum := sha256.Sum256(b)
	return base64.StdEncoding.EncodeToString(sum[:])
}

func quotaExpectErr(t *testing.T, label string, status int, res J, wantStatus int, wantCode float64) {
	t.Helper()
	errMsg, _ := res["Error"].(string)
	if status != wantStatus || code(res) != wantCode || strings.TrimSpace(errMsg) == "" {
		t.Fatalf("%s: want status %d code %.0f with non-empty Error, got %d %v", label, wantStatus, wantCode, status, res)
	}
}

func quotaSetupUser(t *testing.T, maxSpace int64) (*client, *store.Store, string, string) {
	t.Helper()
	c, st := newServer(t)
	if _, err := account.Create(st, account.Params{
		Name:     "alice",
		Email:    "alice@example.test",
		Password: []byte("correct horse"),
		MaxSpace: maxSpace,
	}); err != nil {
		t.Fatal(err)
	}
	if status, res := c.login("alice", "correct horse"); status != http.StatusOK {
		t.Fatalf("login: %d %v", status, res)
	}
	v, root := c.bootstrap()
	return c, st, v, root
}

func quotaPrimaryAddr(c *client) (string, string) {
	c.t.Helper()
	addr := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)
	keyID := addr["Keys"].([]any)[0].(J)["ID"].(string)
	return addr["ID"].(string), keyID
}

func quotaDraftBody(parent, name string, ckp []byte, clientUID string) J {
	req := J{
		"ParentLinkID":              parent,
		"Name":                      "enc:" + name,
		"Hash":                      "hash:" + name,
		"MIMEType":                  "application/octet-stream",
		"NodeKey":                   "k",
		"NodePassphrase":            "p",
		"NodePassphraseSignature":   "s",
		"ContentKeyPacket":          base64.StdEncoding.EncodeToString(ckp),
		"ContentKeyPacketSignature": "cks",
		"SignatureAddress":          "alice@example.test",
	}
	if clientUID != "" {
		req["ClientUID"] = clientUID
	}
	return req
}

func quotaCreateDraft(c *client, v, parent, name, clientUID string) (string, string, []byte) {
	c.t.Helper()
	ckp := randBytes(96)
	file := c.ok("POST", "/drive/v2/volumes/"+v+"/files", quotaDraftBody(parent, name, ckp, clientUID))["File"].(J)
	return file["ID"].(string), file["RevisionID"].(string), ckp[len(ckp)-32:]
}

func quotaUploadAndCommit(c *client, v, linkID, revID string, verCode []byte, blocks [][]byte, thumb []byte, manifestSig, xattr string) {
	c.t.Helper()
	blockList := make([]J, 0, len(blocks))
	for i, b := range blocks {
		blockList = append(blockList, J{
			"Index":        i + 1,
			"EncSignature": "sig",
			"Verifier":     J{"Token": xor32(verCode, b)},
		})
	}
	thumbList := []J{}
	if thumb != nil {
		thumbList = append(thumbList, J{"Type": 1})
	}
	if len(blockList) > 0 || len(thumbList) > 0 {
		addrID, _ := quotaPrimaryAddr(c)
		up := c.ok("POST", "/drive/blocks", J{
			"AddressID":     addrID,
			"VolumeID":      v,
			"LinkID":        linkID,
			"RevisionID":    revID,
			"BlockList":     blockList,
			"ThumbnailList": thumbList,
		})
		ul := up["UploadLinks"].([]any)
		for i, item := range ul {
			u := item.(J)
			if status, body := c.storage("POST", u["BareURL"].(string), u["Token"].(string), blocks[i]); status != http.StatusOK {
				c.t.Fatalf("upload block %d: %d %s", i+1, status, body)
			}
		}
		if thumb != nil {
			tl := up["ThumbnailLinks"].([]any)[0].(J)
			if status, body := c.storage("POST", tl["BareURL"].(string), tl["Token"].(string), thumb); status != http.StatusOK {
				c.t.Fatalf("upload thumbnail: %d %s", status, body)
			}
		}
	}
	c.ok("PUT", "/drive/v2/volumes/"+v+"/files/"+linkID+"/revisions/"+revID, J{
		"ManifestSignature": manifestSig,
		"SignatureAddress":  "alice@example.test",
		"XAttr":             xattr,
		"ChecksumVerified":  true,
	})
}

func quotaSmallMeta(parent, name, mime string, ckp, block []byte, manifestSig, xattr string) J {
	meta := J{
		"ParentLinkID":              parent,
		"Name":                      "enc:" + name,
		"NameHash":                  "hash:" + name,
		"NodePassphrase":            "p",
		"NodePassphraseSignature":   "s",
		"SignatureEmail":            "alice@example.test",
		"NodeKey":                   "k",
		"MIMEType":                  mime,
		"ContentKeyPacket":          base64.StdEncoding.EncodeToString(ckp),
		"ContentKeyPacketSignature": "cks",
		"ManifestSignature":         manifestSig,
		"ContentBlockEncSignature":  "es",
		"XAttr":                     xattr,
		"ChecksumVerified":          true,
	}
	if block != nil {
		meta["ContentBlockVerificationToken"] = xor32(ckp[len(ckp)-32:], block)
	}
	return meta
}

func quotaStoragePost(t *testing.T, url, token string, data []byte) (int, http.Header, J) {
	t.Helper()
	buf := &bytes.Buffer{}
	mw := multipart.NewWriter(buf)
	fw, err := mw.CreateFormFile("Block", "blob")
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
	req.Header.Set("pm-storage-token", token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out := J{}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, resp.Header, out
}

func quotaGetRaw(c *client, path string) (int, []byte) {
	c.t.Helper()
	req, err := http.NewRequest("GET", c.base+path, nil)
	if err != nil {
		c.t.Fatal(err)
	}
	if c.uid != "" {
		req.Header.Set("x-pm-uid", c.uid)
		req.Header.Set("Authorization", "Bearer "+c.tok)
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
	return resp.StatusCode, raw
}

func quotaMultipartPost(c *client, path string, parts map[string][]byte) (int, J) {
	c.t.Helper()
	buf := &bytes.Buffer{}
	mw := multipart.NewWriter(buf)
	for name, data := range parts {
		fw, err := mw.CreateFormFile(name, name)
		if err != nil {
			c.t.Fatal(err)
		}
		if _, err := fw.Write(data); err != nil {
			c.t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		c.t.Fatal(err)
	}
	req, err := http.NewRequest("POST", c.base+path, buf)
	if err != nil {
		c.t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("x-pm-uid", c.uid)
	req.Header.Set("Authorization", "Bearer "+c.tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	out := J{}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func quotaLinkByID(list []any, id string) J {
	for _, raw := range list {
		item := raw.(J)
		if l, ok := item["Link"].(J); ok {
			if l["LinkID"] == id {
				return item
			}
			continue
		}
		if item["LinkID"] == id {
			return item
		}
	}
	return nil
}

// Rule 10.1 (docs/server-behavior.md): Storage full is 200002 (web and Android show storage-full only for 200002); returned from draft creation, block request, upload, commit or copy.
func TestBehavior10_1_StorageFullReturns200002(t *testing.T) {
	t.Run("exact_boundary_and_block_upload", func(t *testing.T) {
		c, _, v, root := quotaSetupUser(t, 4096)
		vp := "/drive/v2/volumes/" + v

		linkID, revID, verCode := quotaCreateDraft(c, v, root, "exact.bin", "client-1")
		block := randBytes(4096)
		up := c.ok("POST", "/drive/blocks", J{
			"VolumeID": v, "LinkID": linkID, "RevisionID": revID,
			"BlockList":     []J{{"Index": 1, "Verifier": J{"Token": xor32(verCode, block)}}},
			"ThumbnailList": []J{},
		})
		ul := up["UploadLinks"].([]any)[0].(J)
		if status, _, res := quotaStoragePost(t, ul["BareURL"].(string), ul["Token"].(string), block); status != http.StatusOK || code(res) != 1000 {
			t.Fatalf("exact quota boundary block upload: %d %v", status, res)
		}
		// Retrying the same arrived block while at 100% quota must not falsely fail with 200002.
		if status, _, res := quotaStoragePost(t, ul["BareURL"].(string), ul["Token"].(string), block); status != http.StatusOK || code(res) != 1000 {
			t.Fatalf("retry at 100%% quota: %d %v", status, res)
		}
		c.ok("PUT", vp+"/files/"+linkID+"/revisions/"+revID, J{"ManifestSignature": "m", "SignatureAddress": "alice@example.test"})

		// One additional byte must be rejected with HTTP 422, Code 200002 and application/json.
		overID, overRev, overCode := quotaCreateDraft(c, v, root, "plus-one.bin", "client-1")
		oneByte := []byte{'x'}
		up2 := c.ok("POST", "/drive/blocks", J{
			"VolumeID": v, "LinkID": overID, "RevisionID": overRev,
			"BlockList":     []J{{"Index": 1, "Verifier": J{"Token": xor32(overCode, oneByte)}}},
			"ThumbnailList": []J{},
		})
		ul2 := up2["UploadLinks"].([]any)[0].(J)
		status, hdr, res := quotaStoragePost(t, ul2["BareURL"].(string), ul2["Token"].(string), oneByte)
		if hdr.Get("Content-Type") != "application/json" {
			t.Fatalf("quota error Content-Type: got %q, want application/json", hdr.Get("Content-Type"))
		}
		quotaExpectErr(t, "block upload 1 byte over quota", status, res, http.StatusUnprocessableEntity, 200002)

		// Rejected block must not allow commit or increase UsedSpace.
		if st, _ := c.call("PUT", vp+"/files/"+overID+"/revisions/"+overRev, J{"ManifestSignature": "m", "SignatureAddress": "alice@example.test"}); st != http.StatusUnprocessableEntity {
			t.Fatalf("commit succeeded after quota-rejected block: status %d", st)
		}
		if used := c.ok("GET", "/core/v4/users", nil)["User"].(J)["UsedSpace"].(float64); used != 4096 {
			t.Fatalf("used space after quota rejection: got %v, want 4096", used)
		}

		// Freeing space allows uploading again.
		c.ok("POST", vp+"/delete_multiple", J{"LinkIDs": []string{overID}})
		c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{linkID}})
		c.ok("POST", vp+"/trash/delete_multiple", J{"LinkIDs": []string{linkID}})
		nextID, nextRev, nextCode := quotaCreateDraft(c, v, root, "after-free.bin", "client-1")
		quotaUploadAndCommit(c, v, nextID, nextRev, nextCode, [][]byte{randBytes(4096)}, nil, "m2", "x2")
	})

	t.Run("thumbnail_over_quota", func(t *testing.T) {
		c, _, v, root := quotaSetupUser(t, 1000)
		linkID, revID, verCode := quotaCreateDraft(c, v, root, "thumb.jpg", "client-1")
		content := randBytes(600)
		up := c.ok("POST", "/drive/blocks", J{
			"VolumeID": v, "LinkID": linkID, "RevisionID": revID,
			"BlockList":     []J{{"Index": 1, "Verifier": J{"Token": xor32(verCode, content)}}},
			"ThumbnailList": []J{{"Type": 1}},
		})
		ul := up["UploadLinks"].([]any)[0].(J)
		tl := up["ThumbnailLinks"].([]any)[0].(J)
		if status, _, res := quotaStoragePost(t, ul["BareURL"].(string), ul["Token"].(string), content); status != http.StatusOK || code(res) != 1000 {
			t.Fatalf("content upload: %d %v", status, res)
		}
		status, _, res := quotaStoragePost(t, tl["BareURL"].(string), tl["Token"].(string), randBytes(500))
		quotaExpectErr(t, "thumbnail over quota", status, res, http.StatusUnprocessableEntity, 200002)
		if used := c.ok("GET", "/core/v4/users", nil)["User"].(J)["UsedSpace"].(float64); used != 600 {
			t.Fatalf("used space after rejected thumbnail: got %v, want 600", used)
		}
		if status, _, res := quotaStoragePost(t, tl["BareURL"].(string), tl["Token"].(string), randBytes(400)); status != http.StatusOK || code(res) != 1000 {
			t.Fatalf("thumbnail at exact boundary: %d %v", status, res)
		}
		c.ok("PUT", "/drive/v2/volumes/"+v+"/files/"+linkID+"/revisions/"+revID, J{"ManifestSignature": "m", "SignatureAddress": "alice@example.test"})
	})

	t.Run("small_file_and_small_revision", func(t *testing.T) {
		c, _, v, root := quotaSetupUser(t, 2000)
		vp := "/drive/v2/volumes/" + v

		ckp := randBytes(64)
		bigBlock := randBytes(1500)
		meta := quotaSmallMeta(root, "too-big.bin", "application/octet-stream", ckp, bigBlock, "m", "x")
		status, res := c.small(vp+"/files/small", meta, map[string][]byte{
			"ContentBlock":         bigBlock,
			"ThumbnailBlockType_1": randBytes(600),
		})
		quotaExpectErr(t, "small file over quota", status, res, http.StatusUnprocessableEntity, 200002)
		if len(c.children(v, root)) != 0 {
			t.Fatalf("failed small file created a child: %v", c.children(v, root))
		}
		if used := c.ok("GET", "/core/v4/users", nil)["User"].(J)["UsedSpace"].(float64); used != 0 {
			t.Fatalf("failed small file consumed quota: %v", used)
		}

		// Same name hash stays free and succeeds within quota.
		fitBlock := randBytes(1200)
		fitMeta := quotaSmallMeta(root, "too-big.bin", "application/octet-stream", ckp, fitBlock, "m1", "x1")
		status, res = c.small(vp+"/files/small", fitMeta, map[string][]byte{
			"ContentBlock":         fitBlock,
			"ThumbnailBlockType_1": randBytes(300),
		})
		if status != http.StatusOK || code(res) != 1000 {
			t.Fatalf("small file within quota: %d %v", status, res)
		}
		linkID, rev1 := res["LinkID"].(string), res["RevisionID"].(string)

		// Small revision crossing remaining 500 bytes fails with 200002.
		overRevBlock := randBytes(600)
		status, res = c.small(vp+"/files/"+linkID+"/revisions/small", J{
			"CurrentRevisionID":             rev1,
			"SignatureEmail":                "alice@example.test",
			"ManifestSignature":             "m2",
			"ContentBlockVerificationToken": xor32(ckp[32:], overRevBlock),
		}, map[string][]byte{"ContentBlock": overRevBlock})
		quotaExpectErr(t, "small revision over quota", status, res, http.StatusUnprocessableEntity, 200002)

		// Exact-fit 500-byte small revision succeeds; deleting obsolete rev1 then frees 1500 bytes.
		fitRevBlock := randBytes(500)
		status, res = c.small(vp+"/files/"+linkID+"/revisions/small", J{
			"CurrentRevisionID":             rev1,
			"SignatureEmail":                "alice@example.test",
			"ManifestSignature":             "m2",
			"ContentBlockVerificationToken": xor32(ckp[32:], fitRevBlock),
		}, map[string][]byte{"ContentBlock": fitRevBlock})
		if status != http.StatusOK || code(res) != 1000 {
			t.Fatalf("exact-fit small revision: %d %v", status, res)
		}
		rev2 := res["RevisionID"].(string)
		c.ok("DELETE", vp+"/files/"+linkID+"/revisions/"+rev1, nil)

		rev3Block := randBytes(1500)
		status, res = c.small(vp+"/files/"+linkID+"/revisions/small", J{
			"CurrentRevisionID":             rev2,
			"SignatureEmail":                "alice@example.test",
			"ManifestSignature":             "m3",
			"ContentBlockVerificationToken": xor32(ckp[32:], rev3Block),
		}, map[string][]byte{"ContentBlock": rev3Block})
		if status != http.StatusOK || code(res) != 1000 {
			t.Fatalf("small revision after freeing obsolete revision: %d %v", status, res)
		}
	})

	t.Run("copy_over_quota", func(t *testing.T) {
		c, _, v, root := quotaSetupUser(t, 2500)
		vp := "/drive/v2/volumes/" + v

		ckp := randBytes(64)
		b1 := randBytes(1500)
		status, res := c.small(vp+"/files/small", quotaSmallMeta(root, "orig.bin", "application/octet-stream", ckp, b1, "m1", "x1"), map[string][]byte{"ContentBlock": b1})
		if status != http.StatusOK {
			t.Fatalf("upload orig: %d %v", status, res)
		}
		origID, rev1 := res["LinkID"].(string), res["RevisionID"].(string)

		copyReq := J{
			"TargetVolumeID":     v,
			"TargetParentLinkID": root,
			"Name":               "enc:orig-copy.bin",
			"Hash":               "hash:orig-copy.bin",
			"NodePassphrase":     "p2",
			"NameSignatureEmail": "alice@example.test",
		}
		status, res = c.call("POST", "/drive/volumes/"+v+"/links/"+origID+"/copy", copyReq)
		quotaExpectErr(t, "copy over quota", status, res, http.StatusUnprocessableEntity, 200002)
		if len(c.children(v, root)) != 1 {
			t.Fatalf("failed copy left child: %v", c.children(v, root))
		}

		// Replace with a 1000-byte revision, delete obsolete 1500-byte rev1, then copy fits (1000 + 1000 <= 2500).
		b2 := randBytes(1000)
		status, res = c.small(vp+"/files/"+origID+"/revisions/small", J{
			"CurrentRevisionID":             rev1,
			"SignatureEmail":                "alice@example.test",
			"ManifestSignature":             "m2",
			"ContentBlockVerificationToken": xor32(ckp[32:], b2),
		}, map[string][]byte{"ContentBlock": b2})
		if status != http.StatusOK {
			t.Fatalf("upload rev2: %d %v", status, res)
		}
		c.ok("DELETE", vp+"/files/"+origID+"/revisions/"+rev1, nil)
		c.ok("POST", "/drive/volumes/"+v+"/links/"+origID+"/copy", copyReq)
	})

	t.Run("shared_across_regular_and_photos_volumes", func(t *testing.T) {
		c, _, v, root := quotaSetupUser(t, 1500)
		pv, proot := c.photoVolume()
		c.photo(pv, proot, "p1", 100, "", nil) // 1000 bytes

		ckp := randBytes(64)
		block := randBytes(600)
		status, res := c.small("/drive/v2/volumes/"+v+"/files/small",
			quotaSmallMeta(root, "cross.bin", "application/octet-stream", ckp, block, "m", "x"),
			map[string][]byte{"ContentBlock": block})
		quotaExpectErr(t, "regular upload blocked by photos usage", status, res, http.StatusUnprocessableEntity, 200002)

		status, res = c.uploadPhoto(pv, proot, "p2", J{"CaptureTime": 200, "ContentHash": "ch:p2"})
		quotaExpectErr(t, "second photo over quota", status, res, http.StatusUnprocessableEntity, 200002)
	})

	t.Run("block_request_over_quota", func(t *testing.T) {
		c, _, v, root := quotaSetupUser(t, 1000)
		vp := "/drive/v2/volumes/" + v

		ckp := randBytes(64)
		fill := randBytes(1000)
		if status, res := c.small(vp+"/files/small", quotaSmallMeta(root, "fill.bin", "application/octet-stream", ckp, fill, "m", "x"), map[string][]byte{"ContentBlock": fill}); status != http.StatusOK {
			t.Fatalf("fill quota: %d %v", status, res)
		}

		ckp2 := randBytes(96)
		status, res := c.call("POST", vp+"/files", quotaDraftBody(root, "overflow.bin", ckp2, "client-1"))
		if status == http.StatusUnprocessableEntity {
			quotaExpectErr(t, "draft creation when storage full", status, res, http.StatusUnprocessableEntity, 200002)
			return
		}
		if status != http.StatusOK {
			t.Fatalf("draft creation when storage full: %d %v", status, res)
		}
		file := res["File"].(J)
		block := randBytes(500)
		status, res = c.call("POST", "/drive/blocks", J{
			"VolumeID":   v,
			"LinkID":     file["ID"],
			"RevisionID": file["RevisionID"],
			"BlockList": []J{{
				"Index":    1,
				"Size":     len(block),
				"Hash":     quotaSHA256(block),
				"Verifier": J{"Token": xor32(ckp2[len(ckp2)-32:], block)},
			}},
			"ThumbnailList": []J{},
		})
		quotaExpectErr(t, "block request when storage full", status, res, http.StatusUnprocessableEntity, 200002)
	})
}

// Rule 10.2 (docs/server-behavior.md): Clients pre-check quota from GET /core/v4/users (MaxDriveSpace/UsedDriveSpace and MaxSpace/UsedSpace); numbers stay current and MaxSpace is non-zero.
func TestBehavior10_2_UserObjectQuotaAccounting(t *testing.T) {
	const aliceMax = int64(1 << 20)
	const bobMax = int64(2 << 20)

	c, st, v, root := quotaSetupUser(t, aliceMax)
	if _, err := account.Create(st, account.Params{
		Name:     "bob",
		Email:    "bob@example.test",
		Password: []byte("correct horse"),
		MaxSpace: bobMax,
	}); err != nil {
		t.Fatal(err)
	}
	vp := "/drive/v2/volumes/" + v

	checkQuota := func(label string, cl *client, volID string, wantMax, wantUsed int64) {
		t.Helper()
		u := cl.ok("GET", "/core/v4/users", nil)["User"].(J)
		if u["MaxSpace"].(float64) <= 0 || u["MaxSpace"].(float64) != float64(wantMax) {
			t.Fatalf("%s: MaxSpace got %v, want %d (> 0)", label, u["MaxSpace"], wantMax)
		}
		if u["MaxDriveSpace"].(float64) != float64(wantMax) {
			t.Fatalf("%s: MaxDriveSpace got %v, want %d", label, u["MaxDriveSpace"], wantMax)
		}
		if u["UsedSpace"].(float64) != float64(wantUsed) || u["UsedDriveSpace"].(float64) != float64(wantUsed) {
			t.Fatalf("%s: UsedSpace=%v UsedDriveSpace=%v, want %d", label, u["UsedSpace"], u["UsedDriveSpace"], wantUsed)
		}
		if prod, ok := u["ProductUsedSpace"].(J); !ok || prod["Drive"].(float64) != float64(wantUsed) {
			t.Fatalf("%s: ProductUsedSpace.Drive got %v, want %d", label, u["ProductUsedSpace"], wantUsed)
		}
		vol := cl.ok("GET", "/drive/volumes/"+volID, nil)["Volume"].(J)
		if vol["MaxSpace"].(float64) != float64(wantMax) || vol["UsedSpace"].(float64) != float64(wantUsed) {
			t.Fatalf("%s: volume quota MaxSpace=%v UsedSpace=%v, want %d/%d", label, vol["MaxSpace"], vol["UsedSpace"], wantMax, wantUsed)
		}
		my := cl.ok("GET", "/drive/v2/shares/my-files", nil)
		if my["Volume"].(J)["UsedSpace"].(float64) != float64(wantUsed) {
			t.Fatalf("%s: my-files UsedSpace got %v, want %d", label, my["Volume"].(J)["UsedSpace"], wantUsed)
		}
	}

	checkQuota("initial", c, v, aliceMax, 0)

	// Uploading blocks to a draft updates UsedSpace immediately; thumbnail adds to it.
	fileID, rev1, verCode := quotaCreateDraft(c, v, root, "tracked.bin", "client-1")
	b1 := randBytes(1024)
	th1 := randBytes(200)
	up := c.ok("POST", "/drive/blocks", J{
		"VolumeID": v, "LinkID": fileID, "RevisionID": rev1,
		"BlockList":     []J{{"Index": 1, "Verifier": J{"Token": xor32(verCode, b1)}}},
		"ThumbnailList": []J{{"Type": 1}},
	})
	ul := up["UploadLinks"].([]any)[0].(J)
	tl := up["ThumbnailLinks"].([]any)[0].(J)
	if status, body := c.storage("POST", ul["BareURL"].(string), ul["Token"].(string), b1); status != http.StatusOK {
		t.Fatalf("upload b1: %d %s", status, body)
	}
	checkQuota("after uncommitted block upload", c, v, aliceMax, 1024)

	if status, body := c.storage("POST", tl["BareURL"].(string), tl["Token"].(string), th1); status != http.StatusOK {
		t.Fatalf("upload th1: %d %s", status, body)
	}
	c.ok("PUT", vp+"/files/"+fileID+"/revisions/"+rev1, J{"ManifestSignature": "m1", "SignatureAddress": "alice@example.test"})
	checkQuota("after commit", c, v, aliceMax, 1224)

	// Uncommitted revision draft counts while open and is freed when deleted.
	rev2 := c.ok("POST", vp+"/files/"+fileID+"/revisions", J{"CurrentRevisionID": rev1, "ClientUID": "client-1"})["Revision"].(J)["ID"].(string)
	b2 := randBytes(500)
	up2 := c.ok("POST", "/drive/blocks", J{
		"VolumeID": v, "LinkID": fileID, "RevisionID": rev2,
		"BlockList":     []J{{"Index": 1, "Verifier": J{"Token": xor32(verCode, b2)}}},
		"ThumbnailList": []J{},
	})
	ul2 := up2["UploadLinks"].([]any)[0].(J)
	if status, body := c.storage("POST", ul2["BareURL"].(string), ul2["Token"].(string), b2); status != http.StatusOK {
		t.Fatalf("upload b2: %d %s", status, body)
	}
	checkQuota("after draft revision upload", c, v, aliceMax, 1724)

	c.ok("DELETE", vp+"/files/"+fileID+"/revisions/"+rev2, nil)
	checkQuota("after deleting draft revision", c, v, aliceMax, 1224)

	// Committed new revision adds to quota (both active and obsolete revisions count).
	rev3 := c.ok("POST", vp+"/files/"+fileID+"/revisions", J{"CurrentRevisionID": rev1, "ClientUID": "client-1"})["Revision"].(J)["ID"].(string)
	quotaUploadAndCommit(c, v, fileID, rev3, verCode, [][]byte{randBytes(800)}, nil, "m3", "x3")
	checkQuota("after rev3 commit", c, v, aliceMax, 2024)

	// Copy duplicates only the active revision (800 bytes), not obsolete rev1.
	copyID := c.ok("POST", "/drive/volumes/"+v+"/links/"+fileID+"/copy", J{
		"TargetVolumeID":     v,
		"TargetParentLinkID": root,
		"Name":               "enc:tracked-copy.bin",
		"Hash":               "hash:tracked-copy.bin",
		"NodePassphrase":     "p2",
		"NameSignatureEmail": "alice@example.test",
	})["LinkID"].(string)
	checkQuota("after copy", c, v, aliceMax, 2824)

	// Deleting obsolete rev1 frees its 1224 bytes.
	c.ok("DELETE", vp+"/files/"+fileID+"/revisions/"+rev1, nil)
	checkQuota("after deleting obsolete revision", c, v, aliceMax, 1600)

	// Trashing keeps space counted; permanent delete and empty trash free it.
	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{fileID}})
	checkQuota("after trashing file", c, v, aliceMax, 1600)

	c.ok("POST", vp+"/trash/delete_multiple", J{"LinkIDs": []string{fileID}})
	checkQuota("after permanent delete", c, v, aliceMax, 800)

	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{copyID}})
	c.ok("DELETE", "/drive/volumes/"+v+"/trash", nil)
	checkQuota("after emptying trash", c, v, aliceMax, 0)

	// Deleting an uncommitted draft link via delete_multiple frees its uploaded blocks.
	abortedID, abortedRev, abortedCode := quotaCreateDraft(c, v, root, "aborted.bin", "client-1")
	abortedBlock := randBytes(700)
	upA := c.ok("POST", "/drive/blocks", J{
		"VolumeID": v, "LinkID": abortedID, "RevisionID": abortedRev,
		"BlockList":     []J{{"Index": 1, "Verifier": J{"Token": xor32(abortedCode, abortedBlock)}}},
		"ThumbnailList": []J{},
	})
	ulA := upA["UploadLinks"].([]any)[0].(J)
	if status, body := c.storage("POST", ulA["BareURL"].(string), ulA["Token"].(string), abortedBlock); status != http.StatusOK {
		t.Fatalf("upload aborted block: %d %s", status, body)
	}
	checkQuota("after aborted draft block", c, v, aliceMax, 700)
	c.ok("POST", vp+"/delete_multiple", J{"LinkIDs": []string{abortedID}})
	checkQuota("after delete_multiple on draft", c, v, aliceMax, 0)

	// Photos volume and device uploads count toward the same user quota; deleting a device frees its files.
	pv, proot := c.photoVolume()
	c.photo(pv, proot, "p1", 100, "", nil) // 1000 bytes
	checkQuota("after photo upload", c, v, aliceMax, 1000)

	dev := c.ok("POST", "/drive/devices", deviceBody(c, 1))["Device"].(J)
	devID, devRoot := dev["DeviceID"].(string), dev["LinkID"].(string)
	c.smallFile(v, devRoot, "synced.txt") // 1500 content + 100 thumb = 1600 bytes
	checkQuota("after device upload", c, v, aliceMax, 2600)
	c.ok("DELETE", "/drive/devices/"+devID, nil)
	checkQuota("after device delete", c, v, aliceMax, 1000)

	// Another user's uploads do not affect Alice's quota.
	bob := c.as("", "")
	if status, res := bob.login("bob", "correct horse"); status != http.StatusOK {
		t.Fatalf("bob login: %d %v", status, res)
	}
	bv, broot := bob.bootstrap()
	bob.smallFile(bv, broot, "bob.txt")
	checkQuota("bob after upload", bob, bv, bobMax, 1600)
	checkQuota("alice unaffected by bob", c, v, aliceMax, 1000)
}

// Rule 10.4 (docs/server-behavior.md): Volume states are 1 active, 2 deleted, 3 locked; types are 1 regular, 2 photos; duplicate active volume creation returns 2500.
func TestBehavior10_4_VolumeStatesAndTypes(t *testing.T) {
	c, st := newServer(t)
	for _, u := range []string{"alice", "bob"} {
		if _, err := account.Create(st, account.Params{
			Name:     u,
			Email:    u + "@example.test",
			Password: []byte("correct horse"),
			MaxSpace: 64 << 20,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if status, res := c.login("alice", "correct horse"); status != http.StatusOK {
		t.Fatalf("alice login: %d %v", status, res)
	}

	// Before any volume exists: empty list, and my-files/photos return 422 / 2501.
	volsBefore := c.ok("GET", "/drive/volumes", nil)["Volumes"].([]any)
	if len(volsBefore) != 0 {
		t.Fatalf("volumes before creation: %v", volsBefore)
	}
	status, res := c.call("GET", "/drive/v2/shares/my-files", nil)
	quotaExpectErr(t, "my-files before volume", status, res, http.StatusUnprocessableEntity, 2501)
	status, res = c.call("GET", "/drive/v2/shares/photos", nil)
	quotaExpectErr(t, "photos share before volume", status, res, http.StatusUnprocessableEntity, 2501)

	// Creating a photos volume first (Type 2, State 1) does not satisfy my-files (Type 1).
	addrID, addrKeyID := quotaPrimaryAddr(c)
	photoReq := J{
		"Share": J{
			"AddressID": addrID, "AddressKeyID": addrKeyID,
			"Key": "psk", "Passphrase": "psp", "PassphraseSignature": "psig",
		},
		"Link": J{
			"Name": "photo-root", "NodeKey": "pk", "NodePassphrase": "pp",
			"NodePassphraseSignature": "ps", "NodeHashKey": "phk",
		},
	}
	photoVol := c.ok("POST", "/drive/photos/volumes", photoReq)["Volume"].(J)
	pvID := photoVol["ID"].(string)
	if photoVol["VolumeID"] != pvID || photoVol["State"].(float64) != 1 || photoVol["Type"].(float64) != 2 {
		t.Fatalf("photos volume: %v", photoVol)
	}
	status, res = c.call("GET", "/drive/v2/shares/my-files", nil)
	quotaExpectErr(t, "my-files with only photos volume", status, res, http.StatusUnprocessableEntity, 2501)
	status, res = c.call("POST", "/drive/photos/volumes", photoReq)
	quotaExpectErr(t, "duplicate photos volume", status, res, http.StatusUnprocessableEntity, 2500)

	// Validation on POST /drive/volumes.
	regReq := J{
		"AddressID":                 addrID,
		"AddressKeyID":              addrKeyID,
		"ShareKey":                  "share-key",
		"SharePassphrase":           "share-pass",
		"SharePassphraseSignature":  "share-sig",
		"FolderName":                "root-name",
		"FolderKey":                 "root-key",
		"FolderPassphrase":          "root-pass",
		"FolderPassphraseSignature": "root-sig",
		"FolderHashKey":             "root-hashkey",
	}
	status, res = c.call("POST", "/drive/volumes", J{"AddressID": addrID})
	quotaExpectErr(t, "volume create missing fields", status, res, http.StatusUnprocessableEntity, 2001)
	badAddr := J{}
	for k, v := range regReq {
		badAddr[k] = v
	}
	badAddr["AddressID"] = "unknown-address"
	status, res = c.call("POST", "/drive/volumes", badAddr)
	quotaExpectErr(t, "volume create unknown address", status, res, http.StatusUnprocessableEntity, 2001)
	badKey := J{}
	for k, v := range regReq {
		badKey[k] = v
	}
	badKey["AddressKeyID"] = "wrong-key"
	status, res = c.call("POST", "/drive/volumes", badKey)
	quotaExpectErr(t, "volume create non-primary address key", status, res, http.StatusUnprocessableEntity, 2001)

	// Creating the regular main volume (Type 1, State 1); a second attempt must fail with 2500.
	regVol := c.ok("POST", "/drive/volumes", regReq)["Volume"].(J)
	rvID := regVol["ID"].(string)
	if regVol["VolumeID"] != rvID || regVol["State"].(float64) != 1 || regVol["Type"].(float64) != 1 ||
		regVol["MaxSpace"].(float64) != float64(64<<20) || regVol["UsedSpace"].(float64) != 0 ||
		regVol["CreateTime"].(float64) <= 0 || regVol["CreationTime"] != regVol["CreateTime"] {
		t.Fatalf("regular volume: %v", regVol)
	}
	status, res = c.call("POST", "/drive/volumes", regReq)
	quotaExpectErr(t, "duplicate main volume", status, res, http.StatusUnprocessableEntity, 2500)

	// GET /drive/volumes lists both active volumes with their distinct types.
	vols := c.ok("GET", "/drive/volumes", nil)["Volumes"].([]any)
	if len(vols) != 2 {
		t.Fatalf("GET /drive/volumes: got %d volumes, want 2 (%v)", len(vols), vols)
	}
	byID := map[string]J{}
	for _, raw := range vols {
		v := raw.(J)
		byID[v["ID"].(string)] = v
	}
	if byID[rvID] == nil || byID[rvID]["State"].(float64) != 1 || byID[rvID]["Type"].(float64) != 1 {
		t.Fatalf("listed regular volume: %v", byID[rvID])
	}
	if byID[pvID] == nil || byID[pvID]["State"].(float64) != 1 || byID[pvID]["Type"].(float64) != 2 {
		t.Fatalf("listed photos volume: %v", byID[pvID])
	}

	// GET /drive/volumes/{id}, my-files and photos point to their respective volumes.
	if got := c.ok("GET", "/drive/volumes/"+rvID, nil)["Volume"].(J); got["State"].(float64) != 1 || got["Type"].(float64) != 1 {
		t.Fatalf("get regular volume: %v", got)
	}
	if got := c.ok("GET", "/drive/volumes/"+pvID, nil)["Volume"].(J); got["State"].(float64) != 1 || got["Type"].(float64) != 2 {
		t.Fatalf("get photos volume: %v", got)
	}
	if my := c.ok("GET", "/drive/v2/shares/my-files", nil); my["Volume"].(J)["VolumeID"] != rvID {
		t.Fatalf("my-files VolumeID: %v, want %s", my["Volume"], rvID)
	}
	if ph := c.ok("GET", "/drive/v2/shares/photos", nil); ph["Volume"].(J)["VolumeID"] != pvID {
		t.Fatalf("photos VolumeID: %v, want %s", ph["Volume"], pvID)
	}

	// Missing and foreign volumes return 422 / 2501.
	status, res = c.call("GET", "/drive/volumes/no-such-volume", nil)
	quotaExpectErr(t, "missing volume", status, res, http.StatusUnprocessableEntity, 2501)

	bob := c.as("", "")
	if st, r := bob.login("bob", "correct horse"); st != http.StatusOK {
		t.Fatalf("bob login: %d %v", st, r)
	}
	if bobVols := bob.ok("GET", "/drive/volumes", nil)["Volumes"].([]any); len(bobVols) != 0 {
		t.Fatalf("bob sees alice's volumes: %v", bobVols)
	}
	status, res = bob.call("GET", "/drive/volumes/"+rvID, nil)
	quotaExpectErr(t, "bob reading alice regular volume", status, res, http.StatusUnprocessableEntity, 2501)
	status, res = bob.call("GET", "/drive/volumes/"+pvID, nil)
	quotaExpectErr(t, "bob reading alice photos volume", status, res, http.StatusUnprocessableEntity, 2501)
}

// Rule 10.5 (docs/server-behavior.md): The main share has Type 1 and Flags exactly 1, matching the volume's ShareID/LinkID, with AddressID, Key, Passphrase, PassphraseSignature, LinkID, Creator and Locked: false.
func TestBehavior10_5_MainShareTypeAndFlags(t *testing.T) {
	c, st := newServer(t)
	for _, u := range []string{"alice", "bob"} {
		if _, err := account.Create(st, account.Params{
			Name:     u,
			Email:    u + "@example.test",
			Password: []byte("correct horse"),
			MaxSpace: 64 << 20,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if status, res := c.login("alice", "correct horse"); status != http.StatusOK {
		t.Fatalf("alice login: %d %v", status, res)
	}
	addrID, addrKeyID := quotaPrimaryAddr(c)

	vol := c.ok("POST", "/drive/volumes", J{
		"AddressID":                 addrID,
		"AddressKeyID":              addrKeyID,
		"ShareKey":                  "main-share-key",
		"SharePassphrase":           "main-share-pass",
		"SharePassphraseSignature":  "main-share-sig",
		"FolderName":                "enc:root",
		"FolderKey":                 "root-key",
		"FolderPassphrase":          "root-pass",
		"FolderPassphraseSignature": "root-sig",
		"FolderHashKey":             "root-hashkey",
	})["Volume"].(J)
	volID := vol["ID"].(string)
	volShare := vol["Share"].(J)
	mainShareID := volShare["ShareID"].(string)
	mainRootID := volShare["LinkID"].(string)

	// Cross-check with my-files.
	my := c.ok("GET", "/drive/v2/shares/my-files", nil)
	if my["Volume"].(J)["VolumeID"] != volID ||
		my["Share"].(J)["ShareID"] != mainShareID ||
		my["Link"].(J)["Link"].(J)["LinkID"] != mainRootID ||
		my["Link"].(J)["Link"].(J)["ParentLinkID"] != nil {
		t.Fatalf("my-files mismatch with volume: %v", my)
	}

	// GET /drive/shares/{id} must return Type==1, Flags==1, Locked:false and all key fields.
	sh := c.ok("GET", "/drive/shares/"+mainShareID, nil)
	if sh["ShareID"] != mainShareID || sh["VolumeID"] != volID || sh["LinkID"] != mainRootID ||
		sh["Type"].(float64) != 1 || sh["Flags"].(float64) != 1 || sh["State"].(float64) != 1 ||
		sh["VolumeType"].(float64) != 1 || sh["Locked"] != false ||
		sh["AddressID"] != addrID || sh["AddressKeyID"] != addrKeyID ||
		sh["Key"] != "main-share-key" || sh["Passphrase"] != "main-share-pass" ||
		sh["PassphraseSignature"] != "main-share-sig" || sh["Creator"] != "alice@example.test" ||
		sh["BlockSize"].(float64) != float64(4<<20) ||
		sh["CreateTime"].(float64) <= 0 || sh["ModifyTime"].(float64) <= 0 {
		t.Fatalf("main share details: %v", sh)
	}

	// Create a photos volume (Type 4 share) and a device (Type 3 share); only the main share has Type==1 and Flags==1.
	pvID, _ := c.photoVolume()
	photoShareID := c.ok("GET", "/drive/v2/shares/photos", nil)["Share"].(J)["ShareID"].(string)
	devShareID := c.ok("POST", "/drive/devices", deviceBody(c, 1))["Device"].(J)["ShareID"].(string)

	shares := c.ok("GET", "/drive/shares", nil)["Shares"].([]any)
	byShareID := map[string]J{}
	for _, raw := range shares {
		s := raw.(J)
		byShareID[s["ShareID"].(string)] = s
	}
	if len(byShareID) != 3 {
		t.Fatalf("expected 3 shares (main, photos, device), got %d: %v", len(byShareID), shares)
	}
	if m := byShareID[mainShareID]; m["Type"].(float64) != 1 || m["Flags"].(float64) != 1 || m["Locked"] != false || m["LinkID"] != mainRootID {
		t.Fatalf("listed main share: %v", m)
	}
	if p := byShareID[photoShareID]; p["Type"].(float64) != 4 || p["Flags"].(float64) != 0 || p["VolumeID"] != pvID || p["VolumeType"].(float64) != 2 || p["Locked"] != false {
		t.Fatalf("listed photos share: %v", p)
	}
	if d := byShareID[devShareID]; d["Type"].(float64) != 3 || d["Flags"].(float64) != 0 || d["VolumeID"] != volID || d["Locked"] != false {
		t.Fatalf("listed device share: %v", d)
	}

	// Unknown share and another user's share return 422 / 2501.
	status, res := c.call("GET", "/drive/shares/no-such-share", nil)
	quotaExpectErr(t, "unknown share", status, res, http.StatusUnprocessableEntity, 2501)

	bob := c.as("", "")
	if st, r := bob.login("bob", "correct horse"); st != http.StatusOK {
		t.Fatalf("bob login: %d %v", st, r)
	}
	status, res = bob.call("GET", "/drive/shares/"+mainShareID, nil)
	quotaExpectErr(t, "bob reading alice main share", status, res, http.StatusUnprocessableEntity, 2501)
}

// Rule 10.6 (docs/server-behavior.md): Devices are shares of type 3 (Type 1 Windows, 2 macOS; SyncState 0/1) with their own root folder; root links must be renamable without a hash-uniqueness check.
func TestBehavior10_6_DevicesAreType3Shares(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v

	winBody := deviceBody(c, 1)
	winBody["Device"].(J)["SyncState"] = 0
	winBody["Link"].(J)["Name"] = "enc:windows-pc"
	win := c.ok("POST", "/drive/devices", winBody)["Device"].(J)
	winID, winShareID, winLinkID := win["DeviceID"].(string), win["ShareID"].(string), win["LinkID"].(string)

	macBody := deviceBody(c, 2)
	macBody["Device"].(J)["SyncState"] = 1
	macBody["Link"].(J)["Name"] = "enc:macbook-pro"
	mac := c.ok("POST", "/drive/devices", macBody)["Device"].(J)
	macID, macShareID, macLinkID := mac["DeviceID"].(string), mac["ShareID"].(string), mac["LinkID"].(string)

	// Verify GET /drive/devices wire shape including integer SyncState 0/1 and numeric timestamps.
	status, raw := quotaGetRaw(c, "/drive/devices")
	if status != http.StatusOK {
		t.Fatalf("GET /drive/devices: status %d body %s", status, string(raw))
	}
	var devResp struct {
		Devices []struct {
			Device struct {
				DeviceID   string          `json:"DeviceID"`
				VolumeID   string          `json:"VolumeID"`
				Type       int             `json:"Type"`
				SyncState  json.RawMessage `json:"SyncState"`
				CreateTime float64         `json:"CreateTime"`
				ModifyTime float64         `json:"ModifyTime"`
			} `json:"Device"`
			Share struct {
				ShareID string `json:"ShareID"`
				LinkID  string `json:"LinkID"`
				Name    string `json:"Name"`
			} `json:"Share"`
		} `json:"Devices"`
	}
	if err := json.Unmarshal(raw, &devResp); err != nil {
		t.Fatalf("decode /drive/devices: %v", err)
	}
	if len(devResp.Devices) != 2 {
		t.Fatalf("expected 2 devices, got %d", len(devResp.Devices))
	}
	seenDev := map[string]bool{}
	for _, entry := range devResp.Devices {
		seenDev[entry.Device.DeviceID] = true
		syncTok := strings.TrimSpace(string(entry.Device.SyncState))
		if entry.Device.VolumeID != v || entry.Device.CreateTime <= 0 || entry.Device.ModifyTime <= 0 {
			t.Fatalf("device metadata invalid: %+v", entry.Device)
		}
		switch entry.Device.DeviceID {
		case winID:
			if entry.Device.Type != 1 || syncTok != "0" || entry.Share.ShareID != winShareID || entry.Share.LinkID != winLinkID {
				t.Fatalf("windows device mismatch: %+v", entry)
			}
		case macID:
			if entry.Device.Type != 2 || syncTok != "1" || entry.Share.ShareID != macShareID || entry.Share.LinkID != macLinkID {
				t.Fatalf("macos device mismatch: %+v", entry)
			}
		default:
			t.Fatalf("unexpected device ID: %s", entry.Device.DeviceID)
		}
	}
	if !seenDev[winID] || !seenDev[macID] {
		t.Fatalf("missing devices: %v", seenDev)
	}

	// Each device has a Type 3 share and an independent root folder in the main volume.
	for _, pair := range []struct{ shareID, linkID string }{{winShareID, winLinkID}, {macShareID, macLinkID}} {
		sh := c.ok("GET", "/drive/shares/"+pair.shareID, nil)
		if sh["Type"].(float64) != 3 || sh["Flags"].(float64) != 0 || sh["VolumeID"] != v || sh["LinkID"] != pair.linkID || sh["Locked"] != false {
			t.Fatalf("device share %s: %v", pair.shareID, sh)
		}
		l := c.links(v, pair.linkID)[0].(J)["Link"].(J)
		if l["ParentLinkID"] != nil || l["Type"].(float64) != 1 || l["State"].(float64) != 1 {
			t.Fatalf("device root link %s: %v", pair.linkID, l)
		}
	}

	// Children inside a device root stay isolated from My Files root.
	winSub := c.folder(v, winLinkID, "Work")
	if kids := c.children(v, winLinkID); len(kids) != 1 || kids[0] != winSub {
		t.Fatalf("windows device children: %v", kids)
	}
	if kids := c.children(v, root); len(kids) != 0 {
		t.Fatalf("device child leaked into main root: %v", kids)
	}

	// Root links must be renamable with arbitrary/random NameHash without a hash-uniqueness check or OriginalHash match.
	c.ok("PUT", vp+"/links/"+winLinkID+"/rename", J{
		"Name":               "enc:win-renamed-1",
		"Hash":               "hash:shared-random-root-hash",
		"NameSignatureEmail": "alice@example.test",
	})
	c.ok("PUT", vp+"/links/"+macLinkID+"/rename", J{
		"Name":               "enc:mac-renamed",
		"Hash":               "hash:shared-random-root-hash",
		"NameSignatureEmail": "alice@example.test",
	})
	c.ok("PUT", vp+"/links/"+root+"/rename", J{
		"Name":               "enc:main-root-renamed",
		"Hash":               "hash:shared-random-root-hash",
		"NameSignatureEmail": "alice@example.test",
	})
	// Re-renaming a root link with a non-matching OriginalHash must also succeed.
	c.ok("PUT", vp+"/links/"+winLinkID+"/rename", J{
		"Name":               "enc:win-renamed-2",
		"Hash":               "hash:another-random-hash",
		"OriginalHash":       "hash:arbitrary-non-matching",
		"NameSignatureEmail": "alice@example.test",
	})
	renamedLinks := c.links(v, winLinkID, macLinkID)
	if l := quotaLinkByID(renamedLinks, winLinkID)["Link"].(J); l["Name"] != "enc:win-renamed-2" || l["NameHash"] != "hash:another-random-hash" {
		t.Fatalf("renamed windows root link: %v", l)
	}
	if l := quotaLinkByID(renamedLinks, macLinkID)["Link"].(J); l["Name"] != "enc:mac-renamed" || l["NameHash"] != "hash:shared-random-root-hash" {
		t.Fatalf("renamed macos root link: %v", l)
	}

	// Device root cannot be moved or trashed, only deleted via DELETE /drive/devices/{id}.
	status, res := c.call("PUT", vp+"/links/"+winLinkID+"/move", J{
		"ParentLinkID": root, "NodePassphrase": "p2", "Name": "enc:moved", "Hash": "hash:moved",
	})
	quotaExpectErr(t, "move device root", status, res, http.StatusUnprocessableEntity, 2000)
	trashRes := c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{winLinkID}})
	if code(responses(trashRes)[winLinkID]) == 1000 {
		t.Fatalf("trashing device root succeeded: %v", trashRes)
	}

	// Updating SyncState and deleting a device frees its files and removes its Type 3 share.
	c.ok("PUT", "/drive/devices/"+winID, J{"Device": J{"SyncState": 1, "LastSyncTime": 1700000000}})
	status, res = c.call("PUT", "/drive/devices/"+winID, J{"Device": J{"SyncState": 2}})
	quotaExpectErr(t, "invalid device SyncState", status, res, http.StatusUnprocessableEntity, 2001)

	c.smallFile(v, winSub, "doc.txt")
	if used := c.ok("GET", "/core/v4/users", nil)["User"].(J)["UsedSpace"].(float64); used == 0 {
		t.Fatal("device file did not count toward UsedSpace")
	}
	c.ok("DELETE", "/drive/devices/"+winID, nil)
	status, res = c.call("GET", "/drive/shares/"+winShareID, nil)
	quotaExpectErr(t, "deleted device share", status, res, http.StatusUnprocessableEntity, 2501)
	if len(c.links(v, winLinkID, winSub)) != 0 {
		t.Fatal("deleted device links survived")
	}
	if used := c.ok("GET", "/core/v4/users", nil)["User"].(J)["UsedSpace"].(float64); used != 0 {
		t.Fatalf("UsedSpace after deleting device: got %v, want 0", used)
	}
	if devs := c.ok("GET", "/drive/v2/devices", nil)["Devices"].([]any); len(devs) != 1 || devs[0].(J)["Device"].(J)["DeviceID"] != macID {
		t.Fatalf("remaining v2 devices after delete: %v", devs)
	}
}

// Rule 10.7 (docs/server-behavior.md): GET /drive/me/settings returns UserSettings and Defaults with RevisionRetentionDays in {0, 7, 30, 180, 365, 3650}.
func TestBehavior10_7_RevisionRetentionSettings(t *testing.T) {
	c, st := newServer(t)
	for _, u := range []string{"alice", "bob"} {
		if _, err := account.Create(st, account.Params{
			Name:     u,
			Email:    u + "@example.test",
			Password: []byte("correct horse"),
			MaxSpace: 64 << 20,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if status, res := c.login("alice", "correct horse"); status != http.StatusOK {
		t.Fatalf("alice login: %d %v", status, res)
	}

	allowed := []int{0, 7, 30, 180, 365, 3650}
	allowedSet := map[float64]bool{}
	for _, d := range allowed {
		allowedSet[float64(d)] = true
	}

	got := c.ok("GET", "/drive/me/settings", nil)
	us, okUS := got["UserSettings"].(J)
	def, okDef := got["Defaults"].(J)
	if !okUS || !okDef {
		t.Fatalf("GET /drive/me/settings missing UserSettings or Defaults: %v", got)
	}
	defDays, okNum := def["RevisionRetentionDays"].(float64)
	if !okNum || !allowedSet[defDays] {
		t.Fatalf("Defaults.RevisionRetentionDays=%#v not in allowed set %v", def["RevisionRetentionDays"], allowed)
	}
	if us["RevisionRetentionDays"] != nil {
		if v, ok := us["RevisionRetentionDays"].(float64); !ok || !allowedSet[v] {
			t.Fatalf("initial UserSettings.RevisionRetentionDays=%#v invalid", us["RevisionRetentionDays"])
		}
	}

	// Every documented value must be accepted, echoed and persisted.
	for _, days := range allowed {
		putRes := c.ok("PUT", "/drive/me/settings", J{"RevisionRetentionDays": days})
		if v, ok := putRes["UserSettings"].(J)["RevisionRetentionDays"].(float64); !ok || v != float64(days) {
			t.Fatalf("PUT RevisionRetentionDays=%d response: %v", days, putRes)
		}
		if d, ok := putRes["Defaults"].(J)["RevisionRetentionDays"].(float64); !ok || !allowedSet[d] {
			t.Fatalf("PUT RevisionRetentionDays=%d corrupted Defaults: %v", days, putRes["Defaults"])
		}
		getRes := c.ok("GET", "/drive/me/settings", nil)
		if v, ok := getRes["UserSettings"].(J)["RevisionRetentionDays"].(float64); !ok || v != float64(days) {
			t.Fatalf("GET after PUT RevisionRetentionDays=%d: %v", days, getRes)
		}
	}

	// Invalid retention values must fail with HTTP 422, Code 2001 and preserve the stored value (3650).
	for _, bad := range []any{-1, 1, 14, 90, 3651, "30", true} {
		status, res := c.call("PUT", "/drive/me/settings", J{"RevisionRetentionDays": bad})
		quotaExpectErr(t, fmt.Sprintf("invalid RevisionRetentionDays=%#v", bad), status, res, http.StatusUnprocessableEntity, 2001)
	}
	if v := c.ok("GET", "/drive/me/settings", nil)["UserSettings"].(J)["RevisionRetentionDays"].(float64); v != 3650 {
		t.Fatalf("invalid PUT altered stored RevisionRetentionDays: got %v, want 3650", v)
	}

	// Null resets RevisionRetentionDays without disturbing unrelated settings.
	c.ok("PUT", "/drive/me/settings", J{"Layout": 1, "RevisionRetentionDays": 30})
	c.ok("PUT", "/drive/me/settings", J{"RevisionRetentionDays": nil})
	us = c.ok("GET", "/drive/me/settings", nil)["UserSettings"].(J)
	if us["RevisionRetentionDays"] != nil || us["Layout"].(float64) != 1 {
		t.Fatalf("after null reset: %v", us)
	}

	// Per-user isolation: Alice's setting does not affect Bob.
	c.ok("PUT", "/drive/me/settings", J{"RevisionRetentionDays": 180})
	bob := c.as("", "")
	if st, r := bob.login("bob", "correct horse"); st != http.StatusOK {
		t.Fatalf("bob login: %d %v", st, r)
	}
	if bobUS := bob.ok("GET", "/drive/me/settings", nil)["UserSettings"].(J); bobUS["RevisionRetentionDays"] != nil {
		t.Fatalf("alice's setting leaked to bob: %v", bobUS)
	}
}

// Rule 7.1 (docs/server-behavior.md): Link states are 0 draft, 1 active, 2 trashed, 3 deleted, 4 restoring; types are 1 folder, 2 file, 3 album.
func TestBehavior7_1_LinkStatesAndTypes(t *testing.T) {
	c, _, v, pv, proot := photosSetup(t)
	regRoot := c.ok("GET", "/drive/v2/shares/my-files", nil)["Link"].(J)["Link"].(J)["LinkID"].(string)
	vp := "/drive/v2/volumes/" + v

	dir := c.folder(v, regRoot, "docs")
	fileID, _, _ := c.smallFile(v, dir, "note.txt")
	draftID, _, _ := quotaCreateDraft(c, v, dir, "draft.txt", "client-1")

	// Type 1 (folder) and Type 2 (file) on regular volume.
	regLinks := c.links(v, regRoot, dir, fileID)
	for _, id := range []string{regRoot, dir} {
		item := quotaLinkByID(regLinks, id)
		l := item["Link"].(J)
		if l["Type"].(float64) != 1 || l["State"].(float64) != 1 || l["TrashTime"] != nil ||
			item["Folder"] == nil || item["File"] != nil || item["Album"] != nil {
			t.Fatalf("folder link %s: %v", id, item)
		}
	}
	fileItem := quotaLinkByID(regLinks, fileID)
	if l := fileItem["Link"].(J); l["Type"].(float64) != 2 || l["State"].(float64) != 1 || l["TrashTime"] != nil ||
		fileItem["File"] == nil || fileItem["Folder"] != nil || fileItem["Album"] != nil {
		t.Fatalf("file link %s: %v", fileID, fileItem)
	}

	// Type 3 (album) and Type 2 (photo file) on photos volume.
	albumID := c.ok("POST", "/drive/photos/volumes/"+pv+"/albums", J{
		"Locked": false,
		"Link": J{
			"Name": "enc:vacation", "Hash": "hash:vacation",
			"NodePassphrase": "p", "NodePassphraseSignature": "s",
			"SignatureEmail": "alice@example.test",
			"NodeKey":        "k", "NodeHashKey": "hk:vacation", "XAttr": nil,
		},
	})["Album"].(J)["Link"].(J)["LinkID"].(string)
	photoID := c.photo(pv, proot, "img1", 100, "", nil)
	pLinks := c.photoLinks(pv, albumID, photoID)
	if al := pLinks[albumID]; al == nil || al["Link"].(J)["Type"].(float64) != 3 || al["Link"].(J)["State"].(float64) != 1 ||
		al["Album"] == nil || al["Photo"] != nil || al["Folder"] != nil || al["File"] != nil {
		t.Fatalf("album link: %v", al)
	}
	if ph := pLinks[photoID]; ph == nil || ph["Link"].(J)["Type"].(float64) != 2 || ph["Link"].(J)["State"].(float64) != 1 || ph["Photo"] == nil {
		t.Fatalf("photo link: %v", ph)
	}

	// Draft (state 0) refuses trash, restore and trash/delete.
	for _, step := range []struct{ method, path string }{
		{"POST", vp + "/trash_multiple"},
		{"PUT", vp + "/trash/restore_multiple"},
		{"POST", vp + "/trash/delete_multiple"},
	} {
		r := responses(c.ok(step.method, step.path, J{"LinkIDs": []string{draftID}}))[draftID]
		if code(r) != 2000 {
			t.Fatalf("%s %s on draft: want per-link 2000, got %v", step.method, step.path, r)
		}
	}

	// State transitions: active (1) -> trashed (2) -> restore guards -> active (1) -> permanently deleted.
	if r := responses(c.ok("PUT", vp+"/trash/restore_multiple", J{"LinkIDs": []string{fileID}}))[fileID]; code(r) != 2000 {
		t.Fatalf("restore active file: want per-link 2000, got %v", r)
	}
	if r := responses(c.ok("POST", vp+"/trash/delete_multiple", J{"LinkIDs": []string{fileID}}))[fileID]; code(r) != 2000 {
		t.Fatalf("permanent delete active file: want per-link 2000, got %v", r)
	}

	if r := responses(c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{fileID}}))[fileID]; code(r) != 1000 {
		t.Fatalf("trash active file: %v", r)
	}
	if l := c.links(v, fileID)[0].(J)["Link"].(J); l["State"].(float64) != 2 || l["TrashTime"] == nil || l["TrashTime"].(float64) <= 0 {
		t.Fatalf("trashed link state: %v", l)
	}
	if r := responses(c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{fileID}}))[fileID]; code(r) != 2000 {
		t.Fatalf("re-trash trashed file: want per-link 2000, got %v", r)
	}

	// Restoring onto a name collision returns per-link 2500 and keeps state 2.
	blockerID, _, _ := c.smallFile(v, dir, "note.txt")
	if r := responses(c.ok("PUT", vp+"/trash/restore_multiple", J{"LinkIDs": []string{fileID}}))[fileID]; code(r) != 2500 {
		t.Fatalf("restore onto name collision: want per-link 2500, got %v", r)
	}
	if st := c.links(v, fileID)[0].(J)["Link"].(J)["State"].(float64); st != 2 {
		t.Fatalf("state after blocked restore: got %v, want 2", st)
	}
	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{blockerID}})
	c.ok("POST", vp+"/trash/delete_multiple", J{"LinkIDs": []string{blockerID}})

	// Restoring while parent folder is trashed returns per-link 2000 and keeps state 2.
	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{dir}})
	if r := responses(c.ok("PUT", vp+"/trash/restore_multiple", J{"LinkIDs": []string{fileID}}))[fileID]; code(r) != 2000 {
		t.Fatalf("restore under trashed parent: want per-link 2000, got %v", r)
	}
	c.ok("PUT", vp+"/trash/restore_multiple", J{"LinkIDs": []string{dir}})
	if r := responses(c.ok("PUT", vp+"/trash/restore_multiple", J{"LinkIDs": []string{fileID}}))[fileID]; code(r) != 1000 {
		t.Fatalf("restore after parent restored: %v", r)
	}
	if l := c.links(v, fileID)[0].(J)["Link"].(J); l["State"].(float64) != 1 || l["TrashTime"] != nil {
		t.Fatalf("restored link state: %v", l)
	}

	// Permanent deletion removes the link completely.
	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{fileID}})
	if r := responses(c.ok("POST", vp+"/trash/delete_multiple", J{"LinkIDs": []string{fileID}}))[fileID]; code(r) != 1000 {
		t.Fatalf("permanent delete trashed file: %v", r)
	}
	if len(c.links(v, fileID)) != 0 {
		t.Fatal("permanently deleted file still returned by links")
	}
	status, res := c.call("GET", vp+"/files/"+fileID+"/revisions", nil)
	quotaExpectErr(t, "revisions of deleted file", status, res, http.StatusUnprocessableEntity, 2501)
}

// Rule 7.4 (docs/server-behavior.md): POST /drive/v2/volumes/{v}/files creates a draft link (state 0) with one draft revision and occupies its name hash until committed or deleted.
func TestBehavior7_4_CreateFileDraftAndHashReservation(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v

	dirA := c.folder(v, root, "dirA")
	dirB := c.folder(v, root, "dirB")
	sibling := c.folder(v, dirA, "sibling")
	mover := c.folder(v, dirB, "mover")

	// Creating a draft file returns distinct link ID and draft revision ID (state 0, empty blocks).
	draftID, draftRevID, verCode := quotaCreateDraft(c, v, dirA, "reserved.bin", "client-1")
	if draftID == "" || draftRevID == "" || draftID == draftRevID {
		t.Fatalf("draft file IDs invalid: link=%q rev=%q", draftID, draftRevID)
	}
	rev := c.ok("GET", vp+"/files/"+draftID+"/revisions/"+draftRevID, nil)["Revision"].(J)
	if rev["ID"] != draftRevID || rev["State"].(float64) != 0 || len(rev["Blocks"].([]any)) != 0 {
		t.Fatalf("initial draft revision: %v", rev)
	}

	// While uncommitted, the draft occupies its name hash in dirA against folder create, rename and move.
	status, res := c.call("POST", vp+"/folders", J{
		"ParentLinkID": dirA, "NodeKey": "k", "NodeHashKey": "hk", "NodePassphrase": "p", "NodePassphraseSignature": "s",
		"Name": "enc:reserved.bin", "Hash": "hash:reserved.bin",
	})
	quotaExpectErr(t, "folder create colliding with file draft", status, res, http.StatusUnprocessableEntity, 2500)
	if det, ok := res["Details"].(J); !ok || det["ConflictLinkID"] != draftID || det["ConflictDraftRevisionID"] != draftRevID {
		t.Fatalf("folder vs draft conflict Details: %v", res)
	}

	status, res = c.call("PUT", vp+"/links/"+sibling+"/rename", J{
		"Name": "enc:reserved.bin", "Hash": "hash:reserved.bin", "OriginalHash": "hash:sibling",
	})
	quotaExpectErr(t, "rename colliding with file draft", status, res, http.StatusUnprocessableEntity, 2500)
	if det, ok := res["Details"].(J); !ok || det["ConflictLinkID"] != draftID {
		t.Fatalf("rename vs draft conflict Details: %v", res)
	}

	status, res = c.call("PUT", vp+"/links/"+mover+"/move", J{
		"ParentLinkID": dirA, "NodePassphrase": "p2",
		"Name": "enc:reserved.bin", "Hash": "hash:reserved.bin", "OriginalHash": "hash:mover",
	})
	quotaExpectErr(t, "move colliding with file draft", status, res, http.StatusUnprocessableEntity, 2500)
	if det, ok := res["Details"].(J); !ok || det["ConflictLinkID"] != draftID {
		t.Fatalf("move vs draft conflict Details: %v", res)
	}

	// The same name hash is free in a different folder.
	c.folder(v, dirB, "reserved.bin")

	// A draft file cannot accept a new revision before its first commit.
	status, res = c.call("POST", vp+"/files/"+draftID+"/revisions", J{"CurrentRevisionID": draftRevID})
	quotaExpectErr(t, "new revision on uncommitted draft file", status, res, http.StatusUnprocessableEntity, 2000)

	// Input validation on POST /drive/v2/volumes/{v}/files.
	validBody := quotaDraftBody(dirA, "bad.bin", randBytes(64), "")
	badNoName := J{}
	for k, val := range validBody {
		badNoName[k] = val
	}
	badNoName["Name"] = ""
	status, res = c.call("POST", vp+"/files", badNoName)
	quotaExpectErr(t, "draft missing Name", status, res, http.StatusUnprocessableEntity, 2001)

	badCKP := J{}
	for k, val := range validBody {
		badCKP[k] = val
	}
	badCKP["ContentKeyPacket"] = base64.StdEncoding.EncodeToString(randBytes(16)) // < 32 bytes
	status, res = c.call("POST", vp+"/files", badCKP)
	quotaExpectErr(t, "draft short ContentKeyPacket", status, res, http.StatusUnprocessableEntity, 2001)

	badB64 := J{}
	for k, val := range validBody {
		badB64[k] = val
	}
	badB64["ContentKeyPacket"] = "!!!not-base64!!!"
	status, res = c.call("POST", vp+"/files", badB64)
	quotaExpectErr(t, "draft invalid base64 ContentKeyPacket", status, res, http.StatusUnprocessableEntity, 2001)

	status, res = c.call("POST", vp+"/files", quotaDraftBody("no-such-parent", "orphan.bin", randBytes(64), ""))
	quotaExpectErr(t, "draft under missing parent", status, res, http.StatusUnprocessableEntity, 2501)

	trashedDir := c.folder(v, root, "trashed-dir")
	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{trashedDir}})
	status, res = c.call("POST", vp+"/files", quotaDraftBody(trashedDir, "in-trash.bin", randBytes(64), ""))
	quotaExpectErr(t, "draft under trashed parent", status, res, http.StatusUnprocessableEntity, 2000)

	// Empty MIMEType defaults cleanly to application/octet-stream.
	noMimeReq := quotaDraftBody(dirA, "default-mime.bin", randBytes(64), "")
	noMimeReq["MIMEType"] = ""
	dm := c.ok("POST", vp+"/files", noMimeReq)["File"].(J)
	c.ok("PUT", vp+"/files/"+dm["ID"].(string)+"/revisions/"+dm["RevisionID"].(string), J{"ManifestSignature": "m", "SignatureAddress": "alice@example.test"})
	if mt := c.links(v, dm["ID"].(string))[0].(J)["File"].(J)["MediaType"]; mt != "application/octet-stream" {
		t.Fatalf("default MediaType: got %v, want application/octet-stream", mt)
	}

	// Committing the draft transitions it to active (state 1); a file cannot be used as a parent.
	quotaUploadAndCommit(c, v, draftID, draftRevID, verCode, [][]byte{randBytes(256)}, nil, "msig", "xattr")
	got := c.links(v, draftID)[0].(J)
	if got["Link"].(J)["State"].(float64) != 1 || got["File"].(J)["ActiveRevision"].(J)["RevisionID"] != draftRevID {
		t.Fatalf("committed file link: %v", got)
	}
	status, res = c.call("POST", vp+"/files", quotaDraftBody(draftID, "child-of-file.bin", randBytes(64), ""))
	quotaExpectErr(t, "draft under file parent", status, res, http.StatusUnprocessableEntity, 2000)
}

// Rule 7.12 (docs/server-behavior.md): POST .../revisions/{id}/restore returns 1000 (done) or 1002 (deferred) and switches the active revision.
func TestBehavior7_12_RevisionRestore(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v

	linkID, rev1, verCode := quotaCreateDraft(c, v, root, "versioned.bin", "client-1")
	b1 := randBytes(512)
	quotaUploadAndCommit(c, v, linkID, rev1, verCode, [][]byte{b1}, nil, "msig-1", "xattr-1")

	rev2 := c.ok("POST", vp+"/files/"+linkID+"/revisions", J{"CurrentRevisionID": rev1, "ClientUID": "client-1"})["Revision"].(J)["ID"].(string)
	b2 := randBytes(768)
	quotaUploadAndCommit(c, v, linkID, rev2, verCode, [][]byte{b2}, nil, "msig-2", "xattr-2")

	// Restore rev1: response must be HTTP 200 with Code 1000 or 1002.
	status, res := c.call("POST", vp+"/files/"+linkID+"/revisions/"+rev1+"/restore", nil)
	if status != http.StatusOK || (code(res) != 1000 && code(res) != 1002) {
		t.Fatalf("restore rev1: want 200 with code 1000 or 1002, got %d %v", status, res)
	}
	if code(res) == 1000 {
		file := c.links(v, linkID)[0].(J)["File"].(J)
		ar := file["ActiveRevision"].(J)
		if ar["RevisionID"] != rev1 || ar["XAttr"] != "xattr-1" || ar["EncryptedSize"].(float64) != 512 ||
			file["TotalEncryptedSize"].(float64) != 1280 {
			t.Fatalf("active revision after restore: %v", file)
		}
		revs := c.ok("GET", vp+"/files/"+linkID+"/revisions", nil)["Revisions"].([]any)
		states := map[string]float64{}
		for _, raw := range revs {
			rm := raw.(J)
			states[rm["ID"].(string)] = rm["State"].(float64)
		}
		if len(revs) != 2 || states[rev1] != 1 || states[rev2] != 2 {
			t.Fatalf("revision states after restore: got %v, want rev1=1 rev2=2", states)
		}
		// The active revision is listed first: the web client shows the first entry as the
		// current version, even though rev1 is older than rev2.
		if revs[0].(J)["ID"] != rev1 {
			t.Fatalf("revision list after restore: first entry %v, want the restored rev1 %s", revs[0].(J)["ID"], rev1)
		}
		// Both revisions remain downloadable with their original bytes.
		for _, tc := range []struct {
			id   string
			want []byte
		}{{rev1, b1}, {rev2, b2}} {
			blk := c.ok("GET", vp+"/files/"+linkID+"/revisions/"+tc.id, nil)["Revision"].(J)["Blocks"].([]any)[0].(J)
			st, data := c.storage("GET", blk["BareURL"].(string), blk["Token"].(string), nil)
			if st != http.StatusOK || !bytes.Equal(data, tc.want) {
				t.Fatalf("download revision %s after restore: status %d match=%v", tc.id, st, bytes.Equal(data, tc.want))
			}
		}
	}

	// Error edge cases: active revision, draft revision, missing revision, folder link, trashed file.
	status, res = c.call("POST", vp+"/files/"+linkID+"/revisions/"+rev1+"/restore", nil)
	quotaExpectErr(t, "restore already-active revision", status, res, http.StatusUnprocessableEntity, 2000)

	draftRev := c.ok("POST", vp+"/files/"+linkID+"/revisions", J{"CurrentRevisionID": rev1, "ClientUID": "client-1"})["Revision"].(J)["ID"].(string)
	status, res = c.call("POST", vp+"/files/"+linkID+"/revisions/"+draftRev+"/restore", nil)
	quotaExpectErr(t, "restore draft revision", status, res, http.StatusUnprocessableEntity, 2000)
	c.ok("DELETE", vp+"/files/"+linkID+"/revisions/"+draftRev, nil)

	status, res = c.call("POST", vp+"/files/"+linkID+"/revisions/no-such-rev/restore", nil)
	quotaExpectErr(t, "restore missing revision", status, res, http.StatusUnprocessableEntity, 2501)

	dir := c.folder(v, root, "folder")
	status, res = c.call("POST", vp+"/files/"+dir+"/revisions/"+rev2+"/restore", nil)
	quotaExpectErr(t, "restore revision on folder", status, res, http.StatusUnprocessableEntity, 2001)

	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{linkID}})
	status, res = c.call("POST", vp+"/files/"+linkID+"/revisions/"+rev2+"/restore", nil)
	quotaExpectErr(t, "restore revision of trashed file", status, res, http.StatusUnprocessableEntity, 2000)
	c.ok("PUT", vp+"/trash/restore_multiple", J{"LinkIDs": []string{linkID}})

	// Restoring rev2 back works; deleting rev1 makes restoring rev1 return 2501.
	status, res = c.call("POST", vp+"/files/"+linkID+"/revisions/"+rev2+"/restore", nil)
	if status != http.StatusOK || (code(res) != 1000 && code(res) != 1002) {
		t.Fatalf("restore rev2: %d %v", status, res)
	}
	c.ok("DELETE", vp+"/files/"+linkID+"/revisions/"+rev1, nil)
	status, res = c.call("POST", vp+"/files/"+linkID+"/revisions/"+rev1+"/restore", nil)
	quotaExpectErr(t, "restore deleted revision", status, res, http.StatusUnprocessableEntity, 2501)
}

// Rule 7.13 (docs/server-behavior.md): File links embed their active revision and encrypted XAttr; the root link has a null ParentLinkID.
func TestBehavior7_13_FileLinksEmbedActiveRevision(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v
	dir := c.folder(v, root, "reports")

	ckp := randBytes(96)
	ckpB64 := base64.StdEncoding.EncodeToString(ckp)
	req := quotaDraftBody(dir, "q4.pdf", ckp, "client-1")
	req["MIMEType"] = "application/pdf"
	created := c.ok("POST", vp+"/files", req)["File"].(J)
	fileID, rev1 := created["ID"].(string), created["RevisionID"].(string)
	verCode := ckp[len(ckp)-32:]

	b1, th1 := randBytes(600), randBytes(150)
	quotaUploadAndCommit(c, v, fileID, rev1, verCode, [][]byte{b1}, th1, "msig-1", "enc-xattr-1")

	// v2 link metadata: root has null ParentLinkID, file embeds ActiveRevision and TotalEncryptedSize.
	v2Links := c.links(v, root, dir, fileID)
	v2Root := quotaLinkByID(v2Links, root)
	if v2Root["Link"].(J)["ParentLinkID"] != nil || v2Root["Folder"] == nil || v2Root["File"] != nil {
		t.Fatalf("v2 root link: %v", v2Root)
	}
	v2File := quotaLinkByID(v2Links, fileID)
	f2 := v2File["File"].(J)
	ar2 := f2["ActiveRevision"].(J)
	if v2File["Link"].(J)["ParentLinkID"] != dir || f2["MediaType"] != "application/pdf" ||
		f2["ContentKeyPacket"] != ckpB64 || f2["TotalEncryptedSize"].(float64) != 750 ||
		ar2["RevisionID"] != rev1 || ar2["EncryptedSize"].(float64) != 750 ||
		ar2["XAttr"] != "enc-xattr-1" || ar2["ManifestSignature"] != "msig-1" ||
		ar2["CreateTime"].(float64) <= 0 || ar2["ChecksumVerified"] != true ||
		len(ar2["Thumbnails"].([]any)) != 1 {
		t.Fatalf("v2 file link ActiveRevision: %v", v2File)
	}

	// Volume-scoped legacy flat metadata (POST /drive/volumes/{v}/links/fetch_metadata):
	// embeds FileProperties.ActiveRevision and top-level encrypted XAttr; root has null ParentLinkID.
	flat := c.ok("POST", "/drive/volumes/"+v+"/links/fetch_metadata", J{"LinkIDs": []string{root, dir, fileID}})["Links"].([]any)
	flatRoot := quotaLinkByID(flat, root)
	if flatRoot["ParentLinkID"] != nil || flatRoot["Type"].(float64) != 1 || flatRoot["FolderProperties"] == nil || flatRoot["FileProperties"] != nil {
		t.Fatalf("flat root link: %v", flatRoot)
	}
	flatFile := quotaLinkByID(flat, fileID)
	fp, ok := flatFile["FileProperties"].(J)
	if !ok {
		t.Fatalf("flat file missing FileProperties: %v", flatFile)
	}
	far, ok := fp["ActiveRevision"].(J)
	if !ok {
		t.Fatalf("flat file missing FileProperties.ActiveRevision: %v", flatFile)
	}
	if flatFile["ParentLinkID"] != dir || flatFile["XAttr"] != "enc-xattr-1" ||
		flatFile["Size"].(float64) != 750 || flatFile["TotalSize"].(float64) != 750 ||
		fp["ContentKeyPacket"] != ckpB64 ||
		far["ID"] != rev1 || far["State"].(float64) != 1 || far["Size"].(float64) != 750 ||
		far["XAttr"] != "enc-xattr-1" || far["ManifestSignature"] != "msig-1" ||
		far["CreateTime"].(float64) <= 0 || far["Thumbnail"].(float64) != 1 ||
		far["ThumbnailSize"].(float64) != 150 || len(far["Thumbnails"].([]any)) != 1 {
		t.Fatalf("flat file FileProperties.ActiveRevision: %v", flatFile)
	}

	// Committing rev2 updates embedded ActiveRevision and XAttr while TotalSize sums active + obsolete.
	rev2 := c.ok("POST", vp+"/files/"+fileID+"/revisions", J{"CurrentRevisionID": rev1, "ClientUID": "client-1"})["Revision"].(J)["ID"].(string)
	quotaUploadAndCommit(c, v, fileID, rev2, verCode, [][]byte{randBytes(400)}, nil, "msig-2", "enc-xattr-2")

	v2After := quotaLinkByID(c.links(v, fileID), fileID)["File"].(J)
	if ar := v2After["ActiveRevision"].(J); ar["RevisionID"] != rev2 || ar["XAttr"] != "enc-xattr-2" ||
		ar["EncryptedSize"].(float64) != 400 || len(ar["Thumbnails"].([]any)) != 0 ||
		v2After["TotalEncryptedSize"].(float64) != 1150 {
		t.Fatalf("v2 file after rev2: %v", v2After)
	}
	flatAfter := quotaLinkByID(c.ok("POST", "/drive/volumes/"+v+"/links/fetch_metadata", J{"LinkIDs": []string{fileID}})["Links"].([]any), fileID)
	farAfter := flatAfter["FileProperties"].(J)["ActiveRevision"].(J)
	if flatAfter["XAttr"] != "enc-xattr-2" || flatAfter["Size"].(float64) != 400 || flatAfter["TotalSize"].(float64) != 1150 ||
		farAfter["ID"] != rev2 || farAfter["XAttr"] != "enc-xattr-2" || farAfter["Size"].(float64) != 400 || farAfter["Thumbnail"].(float64) != 0 {
		t.Fatalf("flat file after rev2: %v", flatAfter)
	}
}

// Rule 8.5 (docs/server-behavior.md): Hash and Size in POST /drive/blocks BlockList are optional (computed from uploaded bytes), and ShareID is accepted instead of VolumeID.
func TestBehavior8_5_BlockListOptionalHashSizeAndShareID(t *testing.T) {
	c, st, v, root := quotaSetupUser(t, 64<<20)
	if _, err := account.Create(st, account.Params{
		Name:     "bob",
		Email:    "bob@example.test",
		Password: []byte("correct horse"),
		MaxSpace: 64 << 20,
	}); err != nil {
		t.Fatal(err)
	}
	bob := c.as("", "")
	if st, r := bob.login("bob", "correct horse"); st != http.StatusOK {
		t.Fatalf("bob login: %d %v", st, r)
	}
	bob.bootstrap()
	bobShareID := bob.ok("GET", "/drive/v2/shares/my-files", nil)["Share"].(J)["ShareID"].(string)

	vp := "/drive/v2/volumes/" + v
	mainShareID := c.ok("GET", "/drive/v2/shares/my-files", nil)["Share"].(J)["ShareID"].(string)
	addrID, _ := quotaPrimaryAddr(c)

	// 1. JS SDK style: omit Hash, Size and AddressID; server computes Hash and Size from uploaded bytes.
	link1, rev1, code1 := quotaCreateDraft(c, v, root, "js-sdk.bin", "client-1")
	b1, th1 := randBytes(900), randBytes(180)
	up1 := c.ok("POST", "/drive/blocks", J{
		"VolumeID": v, "LinkID": link1, "RevisionID": rev1,
		"BlockList":     []J{{"Index": 1, "EncSignature": "sig-js", "Verifier": J{"Token": xor32(code1, b1)}}},
		"ThumbnailList": []J{{"Type": 1}},
	})
	ul1, tl1 := up1["UploadLinks"].([]any)[0].(J), up1["ThumbnailLinks"].([]any)[0].(J)
	if st, body := c.storage("POST", ul1["BareURL"].(string), ul1["Token"].(string), b1); st != http.StatusOK {
		t.Fatalf("upload b1: %d %s", st, body)
	}
	if st, body := c.storage("POST", tl1["BareURL"].(string), tl1["Token"].(string), th1); st != http.StatusOK {
		t.Fatalf("upload th1: %d %s", st, body)
	}
	c.ok("PUT", vp+"/files/"+link1+"/revisions/"+rev1, J{"ManifestSignature": "m1", "SignatureAddress": "alice@example.test"})

	det1 := c.ok("GET", vp+"/files/"+link1+"/revisions/"+rev1, nil)["Revision"].(J)
	blk1 := det1["Blocks"].([]any)[0].(J)
	thumb1 := det1["Thumbnails"].([]any)[0].(J)
	if det1["Size"].(float64) != 1080 || blk1["Hash"] != quotaSHA256(b1) ||
		thumb1["Hash"] != quotaSHA256(th1) || thumb1["Size"].(float64) != 180 {
		t.Fatalf("js-style server-computed metadata: %v", det1)
	}

	// 2. C# SDK / rclone style: declare Hash and Size in BlockList and ThumbnailList.
	link2, rev2, code2 := quotaCreateDraft(c, v, root, "cs-sdk.bin", "client-1")
	b2, th2 := randBytes(1100), randBytes(220)
	up2 := c.ok("POST", "/drive/blocks", J{
		"AddressID": addrID, "VolumeID": v, "LinkID": link2, "RevisionID": rev2,
		"BlockList": []J{{
			"Index": 1, "Size": len(b2), "Hash": quotaSHA256(b2),
			"EncSignature": "sig-cs", "Verifier": J{"Token": xor32(code2, b2)},
		}},
		"ThumbnailList": []J{{"Type": 1, "Size": len(th2), "Hash": quotaSHA256(th2)}},
	})
	ul2, tl2 := up2["UploadLinks"].([]any)[0].(J), up2["ThumbnailLinks"].([]any)[0].(J)
	if st, body := c.storage("POST", ul2["BareURL"].(string), ul2["Token"].(string), b2); st != http.StatusOK {
		t.Fatalf("upload b2: %d %s", st, body)
	}
	if st, body := c.storage("POST", tl2["BareURL"].(string), tl2["Token"].(string), th2); st != http.StatusOK {
		t.Fatalf("upload th2: %d %s", st, body)
	}
	c.ok("PUT", vp+"/files/"+link2+"/revisions/"+rev2, J{"ManifestSignature": "m2", "SignatureAddress": "alice@example.test"})

	det2 := c.ok("GET", vp+"/files/"+link2+"/revisions/"+rev2, nil)["Revision"].(J)
	if det2["Size"].(float64) != 1320 || det2["Blocks"].([]any)[0].(J)["Hash"] != quotaSHA256(b2) ||
		det2["Thumbnails"].([]any)[0].(J)["Hash"] != quotaSHA256(th2) {
		t.Fatalf("cs-style metadata: %v", det2)
	}

	// 3. Legacy ShareID instead of VolumeID (no VolumeID sent at all).
	link3, rev3, code3 := quotaCreateDraft(c, v, root, "share-id.bin", "client-1")
	b3 := randBytes(640)
	up3 := c.ok("POST", "/drive/blocks", J{
		"ShareID": mainShareID, "LinkID": link3, "RevisionID": rev3,
		"BlockList": []J{{
			"Index": 1, "Size": len(b3), "Hash": quotaSHA256(b3),
			"EncSignature": "sig-sh", "Verifier": J{"Token": xor32(code3, b3)},
		}},
		"ThumbnailList": []J{},
	})
	ul3 := up3["UploadLinks"].([]any)[0].(J)
	if st, body := c.storage("POST", ul3["BareURL"].(string), ul3["Token"].(string), b3); st != http.StatusOK {
		t.Fatalf("upload b3: %d %s", st, body)
	}
	c.ok("PUT", vp+"/files/"+link3+"/revisions/"+rev3, J{"ManifestSignature": "m3", "SignatureAddress": "alice@example.test"})

	det3 := c.ok("GET", vp+"/files/"+link3+"/revisions/"+rev3, nil)["Revision"].(J)
	blk3 := det3["Blocks"].([]any)[0].(J)
	if det3["Size"].(float64) != 640 || blk3["Hash"] != quotaSHA256(b3) {
		t.Fatalf("ShareID upload metadata: %v", det3)
	}
	if st, data := c.storage("GET", blk3["BareURL"].(string), blk3["Token"].(string), nil); st != http.StatusOK || !bytes.Equal(data, b3) {
		t.Fatalf("ShareID block download: status %d match=%v", st, bytes.Equal(data, b3))
	}

	// 4. Error edge cases: missing scope, unknown ShareID, foreign ShareID, unknown AddressID.
	draftID, draftRev, _ := quotaCreateDraft(c, v, root, "err-scope.bin", "client-1")
	status, res := c.call("POST", "/drive/blocks", J{"LinkID": draftID, "RevisionID": draftRev, "BlockList": []J{{"Index": 1}}})
	quotaExpectErr(t, "blocks without VolumeID or ShareID", status, res, http.StatusUnprocessableEntity, 2501)

	status, res = c.call("POST", "/drive/blocks", J{"ShareID": "no-such-share", "LinkID": draftID, "RevisionID": draftRev, "BlockList": []J{{"Index": 1}}})
	quotaExpectErr(t, "blocks with unknown ShareID", status, res, http.StatusUnprocessableEntity, 2501)

	status, res = c.call("POST", "/drive/blocks", J{"ShareID": bobShareID, "LinkID": draftID, "RevisionID": draftRev, "BlockList": []J{{"Index": 1}}})
	quotaExpectErr(t, "blocks with foreign ShareID", status, res, http.StatusUnprocessableEntity, 2501)

	status, res = c.call("POST", "/drive/blocks", J{"VolumeID": v, "AddressID": "unknown-addr", "LinkID": draftID, "RevisionID": draftRev, "BlockList": []J{{"Index": 1}}})
	quotaExpectErr(t, "blocks with unknown AddressID", status, res, http.StatusUnprocessableEntity, 2001)
}

// Rule 8.12 (docs/server-behavior.md): Small files (< 128 KiB) and revisions upload in a single multipart request with no draft step; conflicts return 2500 with Details so clients can fall back.
func TestBehavior8_12_SmallFileAndRevisionUpload(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v

	// 1. Single-request small file near the 128 KiB threshold with Type 1 and Type 2 thumbnails.
	ckp := randBytes(64)
	content := randBytes(120 * 1024)
	th1, th2 := randBytes(4096), randBytes(8192)
	meta := quotaSmallMeta(root, "small-full.bin", "image/jpeg", ckp, content, "msig-small", "xattr-small")
	meta["ContentBlockEncSignature"] = "es-small"
	status, res := c.small(vp+"/files/small", meta, map[string][]byte{
		"ContentBlock":         content,
		"ThumbnailBlockType_1": th1,
		"ThumbnailBlockType_2": th2,
	})
	if status != http.StatusOK || code(res) != 1000 {
		t.Fatalf("small file upload: %d %v", status, res)
	}
	linkID, rev1 := res["LinkID"].(string), res["RevisionID"].(string)
	if linkID == "" || rev1 == "" {
		t.Fatalf("small upload missing IDs: %v", res)
	}

	// Immediately active and listed in children with full metadata and downloadable content.
	if kids := c.children(v, root); len(kids) != 1 || kids[0] != linkID {
		t.Fatalf("children after small upload: %v", kids)
	}
	wantSize := float64(len(content) + len(th1) + len(th2))
	fLink := c.links(v, linkID)[0].(J)
	ar := fLink["File"].(J)["ActiveRevision"].(J)
	if fLink["Link"].(J)["State"].(float64) != 1 || ar["RevisionID"] != rev1 ||
		ar["EncryptedSize"].(float64) != wantSize || ar["XAttr"] != "xattr-small" ||
		ar["ManifestSignature"] != "msig-small" || len(ar["Thumbnails"].([]any)) != 2 {
		t.Fatalf("small file link metadata: %v", fLink)
	}
	revDetails := c.ok("GET", vp+"/files/"+linkID+"/revisions/"+rev1, nil)["Revision"].(J)
	blk0 := revDetails["Blocks"].([]any)[0].(J)
	if blk0["Hash"] != quotaSHA256(content) || blk0["EncSignature"] != "es-small" {
		t.Fatalf("small file block metadata: %v", blk0)
	}
	if st, data := c.storage("GET", blk0["BareURL"].(string), blk0["Token"].(string), nil); st != http.StatusOK || !bytes.Equal(data, content) {
		t.Fatalf("small file download: status %d match=%v", st, bytes.Equal(data, content))
	}
	thumbs := revDetails["Thumbnails"].([]any)
	if len(thumbs) != 2 || thumbs[0].(J)["Type"].(float64) != 1 || thumbs[0].(J)["Hash"] != quotaSHA256(th1) ||
		thumbs[1].(J)["Type"].(float64) != 2 || thumbs[1].(J)["Hash"] != quotaSHA256(th2) {
		t.Fatalf("small file thumbnails: %v", thumbs)
	}

	// 2. Empty small file (no ContentBlock part) commits cleanly in one step.
	emptyCKP := randBytes(64)
	emptyMeta := quotaSmallMeta(root, "empty-small.txt", "text/plain", emptyCKP, nil, "msig-empty", "xattr-empty")
	status, res = c.small(vp+"/files/small", emptyMeta, nil)
	if status != http.StatusOK || code(res) != 1000 {
		t.Fatalf("empty small file upload: %d %v", status, res)
	}
	emptyID, emptyRev := res["LinkID"].(string), res["RevisionID"].(string)
	emptyDet := c.ok("GET", vp+"/files/"+emptyID+"/revisions/"+emptyRev, nil)["Revision"].(J)
	if emptyDet["State"].(float64) != 1 || emptyDet["Size"].(float64) != 0 || len(emptyDet["Blocks"].([]any)) != 0 {
		t.Fatalf("empty small file revision: %v", emptyDet)
	}

	// 3. Name collisions on /files/small return 2500 with Conflict Details and consume no quota.
	usedBefore := c.ok("GET", "/core/v4/users", nil)["User"].(J)["UsedSpace"].(float64)
	status, res = c.small(vp+"/files/small", meta, map[string][]byte{"ContentBlock": content})
	quotaExpectErr(t, "small file collision with committed file", status, res, http.StatusUnprocessableEntity, 2500)
	if det, ok := res["Details"].(J); !ok || det["ConflictLinkID"] != linkID || det["ConflictRevisionID"] != rev1 {
		t.Fatalf("small file committed collision Details: %v", res)
	}

	draftID, draftRev, _ := quotaCreateDraft(c, v, root, "in-progress.bin", "client-draft")
	draftDupBlock := randBytes(256)
	draftDupMeta := quotaSmallMeta(root, "in-progress.bin", "application/octet-stream", randBytes(64), draftDupBlock, "m", "x")
	status, res = c.small(vp+"/files/small", draftDupMeta, map[string][]byte{"ContentBlock": draftDupBlock})
	quotaExpectErr(t, "small file collision with draft", status, res, http.StatusUnprocessableEntity, 2500)
	if det, ok := res["Details"].(J); !ok || det["ConflictLinkID"] != draftID ||
		det["ConflictDraftRevisionID"] != draftRev || det["ConflictDraftClientUID"] != "client-draft" {
		t.Fatalf("small file draft collision Details: %v", res)
	}
	if usedAfter := c.ok("GET", "/core/v4/users", nil)["User"].(J)["UsedSpace"].(float64); usedAfter != usedBefore {
		t.Fatalf("rejected small collisions changed UsedSpace: %v -> %v", usedBefore, usedAfter)
	}

	// 4. Single-request small revision upload: success, stale CurrentRevisionID, and 2500 conflict with open draft revision.
	content2 := randBytes(2048)
	status, res = c.small(vp+"/files/"+linkID+"/revisions/small", J{
		"CurrentRevisionID":             rev1,
		"SignatureEmail":                "alice@example.test",
		"ManifestSignature":             "msig-v2",
		"ContentBlockEncSignature":      "es-v2",
		"ContentBlockVerificationToken": xor32(ckp[32:], content2),
		"XAttr":                         "xattr-v2",
		"ChecksumVerified":              true,
	}, map[string][]byte{"ContentBlock": content2})
	if status != http.StatusOK || code(res) != 1000 || res["LinkID"] != linkID || res["RevisionID"] == rev1 {
		t.Fatalf("small revision upload: %d %v", status, res)
	}
	rev2 := res["RevisionID"].(string)
	if ar := c.links(v, linkID)[0].(J)["File"].(J)["ActiveRevision"].(J); ar["RevisionID"] != rev2 || ar["XAttr"] != "xattr-v2" {
		t.Fatalf("active revision after small revision: %v", ar)
	}
	blk2 := c.ok("GET", vp+"/files/"+linkID+"/revisions/"+rev2, nil)["Revision"].(J)["Blocks"].([]any)[0].(J)
	if st, data := c.storage("GET", blk2["BareURL"].(string), blk2["Token"].(string), nil); st != http.StatusOK || !bytes.Equal(data, content2) {
		t.Fatalf("small revision download: status %d match=%v", st, bytes.Equal(data, content2))
	}

	// Stale CurrentRevisionID must fail with 2000 and leave quota unchanged.
	usedBefore = c.ok("GET", "/core/v4/users", nil)["User"].(J)["UsedSpace"].(float64)
	b3 := randBytes(512)
	status, res = c.small(vp+"/files/"+linkID+"/revisions/small", J{
		"CurrentRevisionID":             rev1,
		"SignatureEmail":                "alice@example.test",
		"ManifestSignature":             "msig-stale",
		"ContentBlockVerificationToken": xor32(ckp[32:], b3),
	}, map[string][]byte{"ContentBlock": b3})
	quotaExpectErr(t, "small revision stale CurrentRevisionID", status, res, http.StatusUnprocessableEntity, 2000)

	// Open draft revision on the file makes small revision return 2500 with conflict Details.
	openDraftRev := c.ok("POST", vp+"/files/"+linkID+"/revisions", J{"CurrentRevisionID": rev2, "ClientUID": "client-rev"})["Revision"].(J)["ID"].(string)
	status, res = c.small(vp+"/files/"+linkID+"/revisions/small", J{
		"CurrentRevisionID":             rev2,
		"SignatureEmail":                "alice@example.test",
		"ManifestSignature":             "msig-conflict",
		"ContentBlockVerificationToken": xor32(ckp[32:], b3),
	}, map[string][]byte{"ContentBlock": b3})
	quotaExpectErr(t, "small revision with existing draft revision", status, res, http.StatusUnprocessableEntity, 2500)
	if det, ok := res["Details"].(J); !ok || det["ConflictLinkID"] != linkID ||
		det["ConflictDraftRevisionID"] != openDraftRev || det["ConflictDraftClientUID"] != "client-rev" {
		t.Fatalf("small revision draft conflict Details: %v", res)
	}
	c.ok("DELETE", vp+"/files/"+linkID+"/revisions/"+openDraftRev, nil)
	if usedAfter := c.ok("GET", "/core/v4/users", nil)["User"].(J)["UsedSpace"].(float64); usedAfter != usedBefore {
		t.Fatalf("failed small revisions changed UsedSpace: %v -> %v", usedBefore, usedAfter)
	}

	// 5. Validation and rollback edge cases: missing Metadata, missing ManifestSignature, non-file/missing/trashed targets.
	status, res = quotaMultipartPost(c, vp+"/files/small", map[string][]byte{"ContentBlock": randBytes(64)})
	quotaExpectErr(t, "small upload without Metadata part", status, res, http.StatusUnprocessableEntity, 2001)

	noSigBlock := randBytes(128)
	noSigMeta := quotaSmallMeta(root, "rollback.bin", "application/octet-stream", randBytes(64), noSigBlock, "", "x")
	status, res = c.small(vp+"/files/small", noSigMeta, map[string][]byte{"ContentBlock": noSigBlock})
	quotaExpectErr(t, "small upload without ManifestSignature", status, res, http.StatusUnprocessableEntity, 2001)
	if usedAfter := c.ok("GET", "/core/v4/users", nil)["User"].(J)["UsedSpace"].(float64); usedAfter != usedBefore {
		t.Fatalf("rolled-back small upload changed UsedSpace: %v -> %v", usedBefore, usedAfter)
	}
	// Name hash must still be free after rollback.
	noSigMeta["ManifestSignature"] = "msig-ok"
	if status, res = c.small(vp+"/files/small", noSigMeta, map[string][]byte{"ContentBlock": noSigBlock}); status != http.StatusOK {
		t.Fatalf("retry after small rollback failed: %d %v", status, res)
	}

	dir := c.folder(v, root, "not-a-file")
	status, res = c.small(vp+"/files/"+dir+"/revisions/small", J{"ManifestSignature": "m"}, map[string][]byte{"ContentBlock": randBytes(32)})
	quotaExpectErr(t, "small revision on folder", status, res, http.StatusUnprocessableEntity, 2001)

	status, res = c.small(vp+"/files/no-such-link/revisions/small", J{"ManifestSignature": "m"}, map[string][]byte{"ContentBlock": randBytes(32)})
	quotaExpectErr(t, "small revision on missing link", status, res, http.StatusUnprocessableEntity, 2501)

	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{dir, linkID}})
	status, res = c.small(vp+"/files/small", quotaSmallMeta(dir, "in-trash.bin", "text/plain", randBytes(64), noSigBlock, "m", "x"), map[string][]byte{"ContentBlock": noSigBlock})
	quotaExpectErr(t, "small upload into trashed folder", status, res, http.StatusUnprocessableEntity, 2000)

	status, res = c.small(vp+"/files/"+linkID+"/revisions/small", J{
		"CurrentRevisionID": rev2, "ManifestSignature": "m",
		"ContentBlockVerificationToken": xor32(ckp[32:], b3),
	}, map[string][]byte{"ContentBlock": b3})
	quotaExpectErr(t, "small revision on trashed file", status, res, http.StatusUnprocessableEntity, 2000)
}

// Proton's SDK announces the file's size (IntendedUploadSize) when it makes
// the draft so that an upload that cannot fit is refused before any block is
// sent; the web client shows "Out of storage space" only for that answer.
// Without this check a 110 MB upload into 100 MB went block by block until
// the quota ran out.
func TestBehavior10_1b_IntendedUploadSizeRefusedEarly(t *testing.T) {
	c, _, v, root := quotaSetupUser(t, 1_000_000)
	vp := "/drive/v2/volumes/" + v

	body := quotaDraftBody(root, "too-big.bin", randBytes(96), "client-1")
	body["IntendedUploadSize"] = 1_100_000
	status, res := c.call("POST", vp+"/files", body)
	quotaExpectErr(t, "draft larger than the quota", status, res, http.StatusUnprocessableEntity, 200002)
	// Nothing was made: the same name is free, and an upload that fits goes through.
	body = quotaDraftBody(root, "too-big.bin", randBytes(96), "client-1")
	body["IntendedUploadSize"] = 900_000
	c.ok("POST", vp+"/files", body)
	// No size (older clients, small files: the SDK sends null below 100 kB) is checked by blocks only.
	body = quotaDraftBody(root, "no-size.bin", randBytes(96), "client-1")
	body["IntendedUploadSize"] = nil
	c.ok("POST", vp+"/files", body)

	// A new revision of an existing file is checked the same way.
	linkID, revID, verCode := quotaCreateDraft(c, v, root, "small.bin", "client-1")
	quotaUploadAndCommit(c, v, linkID, revID, verCode, [][]byte{randBytes(1000)}, nil, "m", "x")
	status, res = c.call("POST", vp+"/files/"+linkID+"/revisions", J{"IntendedUploadSize": 1_000_000})
	quotaExpectErr(t, "revision larger than what is left", status, res, http.StatusUnprocessableEntity, 200002)
	c.ok("POST", vp+"/files/"+linkID+"/revisions", J{"IntendedUploadSize": 500_000})
}
