package server_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// cdDo sends a JSON request and verifies the common response headers from
// docs/server-behavior.md (rules 1.6 and 1.7).
func cdDo(c *client, method, path string, body any) (int, J) {
	c.t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			c.t.Fatal(err)
		}
		rd = bytes.NewReader(b)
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
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
		c.t.Fatalf("%s %s: Content-Type = %q, want application/json", method, path, ct)
	}
	if d := resp.Header.Get("Date"); d == "" {
		c.t.Fatalf("%s %s: missing Date header", method, path)
	} else if _, err := time.Parse(time.RFC1123, d); err != nil {
		c.t.Fatalf("%s %s: invalid Date header %q: %v", method, path, d, err)
	}
	out := J{}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		c.t.Fatalf("%s %s: decode JSON (status %d): %v", method, path, resp.StatusCode, err)
	}
	return resp.StatusCode, out
}

// cdExpectErr verifies an error response against docs/server-behavior.md
// rules 1.2, 1.3, 1.4, 1.6 and 1.7.
func cdExpectErr(c *client, wantStatus int, wantCode float64, method, path string, body any) J {
	c.t.Helper()
	status, res := cdDo(c, method, path, body)
	if status != wantStatus || code(res) != wantCode {
		c.t.Fatalf("%s %s: want status %d code %v, got %d %v", method, path, wantStatus, wantCode, status, res)
	}
	if msg, ok := res["Error"].(string); !ok || msg == "" {
		c.t.Fatalf("%s %s: want non-empty Error string, got %v", method, path, res)
	}
	return res
}

// cdNewUser creates and signs in a user on an existing test server.
func cdNewUser(t *testing.T, st *store.Store, base, name string) *client {
	t.Helper()
	if _, err := account.Create(st, account.Params{
		Name:     name,
		Email:    name + "@example.test",
		Password: []byte("password " + name),
		MaxSpace: 64 << 20,
	}); err != nil {
		t.Fatal(err)
	}
	u := &client{t: t, base: base}
	if status, res := u.login(name, "password "+name); status != 200 {
		t.Fatalf("login %s: %d %v", name, status, res)
	}
	return u
}

// cdAlbum creates an album in alice's photos volume and returns its link ID.
func cdAlbum(c *client, pv, name string) string {
	c.t.Helper()
	res := c.ok("POST", "/drive/photos/volumes/"+pv+"/albums", J{
		"Locked": false,
		"Link": J{
			"Name":                    "enc:" + name,
			"Hash":                    "hash:" + name,
			"NodePassphrase":          "p",
			"NodePassphraseSignature": "s",
			"SignatureEmail":          "alice@example.test",
			"NodeKey":                 "k",
			"NodeHashKey":             "hk:" + name,
			"XAttr":                   nil,
		},
	})
	return res["Album"].(J)["Link"].(J)["LinkID"].(string)
}

func cdTransferItem(id, name, origHash string) J {
	return J{
		"LinkID":         id,
		"Name":           "enc:" + name,
		"NodePassphrase": "p2",
		"Hash":           "hash:" + name,
		"OriginalHash":   origHash,
	}
}

func cdFindMHK(nodes []any, linkID string) J {
	for _, n := range nodes {
		if m := n.(J); m["LinkID"] == linkID {
			return m
		}
	}
	return nil
}

// TestContractTransferMultiple covers PUT /drive/volumes/{volumeID}/links/transfer-multiple
// (success, batch result shape and per-item codes from docs/server-behavior.md 9.1-9.3,
// volume event 5.6, and access/validation errors).
func TestContractTransferMultiple(t *testing.T) {
	c, st, regular, pv, root := photosSetup(t)
	bob := cdNewUser(t, st, c.base, "bob")
	bob.bootstrap()
	bpv, broot := bob.photoVolume()

	albumA := cdAlbum(c, pv, "album-a")
	albumB := cdAlbum(c, pv, "album-b")

	// Photos uploaded directly into albumA (not in the timeline yet).
	pMove := c.photo(pv, albumA, "p-move", 100, "", nil)
	pOk2 := c.photo(pv, albumA, "p-ok2", 105, "", nil)
	pStale := c.photo(pv, albumA, "p-stale", 110, "", nil)
	pClashSrc := c.photo(pv, albumA, "p-clash-src", 120, "", nil)
	pTrashed := c.photo(pv, albumA, "p-trashed", 130, "", nil)

	// Photos in the timeline root, including a main + related pair.
	pExisting := c.photo(pv, root, "p-existing", 200, "", nil)
	pMain := c.photo(pv, root, "p-main", 300, "", nil)
	pRel := c.photo(pv, root, "p-rel", 300, pMain, nil)

	c.ok("POST", "/drive/v2/volumes/"+pv+"/trash_multiple", J{"LinkIDs": []string{pTrashed}})

	tp := "/drive/volumes/" + pv + "/links/transfer-multiple"

	// Contract success: move a photo from an album to the timeline root.
	beforeEv := c.ok("GET", "/drive/volumes/"+pv+"/events/latest", nil)["EventID"].(string)
	item := cdTransferItem(pMove, "p-move-renamed", "hash:p-move")
	item["ContentHash"] = "ch:p-move-new"
	item["NodePassphraseSignature"] = "new-sig"
	status, res := cdDo(c, "PUT", tp, J{
		"ParentLinkID":       root,
		"NameSignatureEmail": "alice@example.test",
		"SignatureEmail":     "alice@example.test",
		"Links":              []J{item},
	})
	if status != 200 || code(res) != 1001 {
		t.Fatalf("transfer-multiple success: status %d body %v", status, res)
	}
	rs := res["Responses"].([]any)
	if len(rs) != 1 {
		t.Fatalf("responses len: %v", rs)
	}
	r0 := rs[0].(J)
	resp0 := r0["Response"].(J)
	if r0["LinkID"] != pMove || code(resp0) != 1000 {
		t.Fatalf("response[0]: %v", r0)
	}
	if _, hasErr := resp0["Error"]; hasErr {
		t.Fatalf("successful per-link response must omit Error (rule 9.2): %v", resp0)
	}
	if got := c.timeline(pv, ""); !same(got, pMain, pExisting, pMove) {
		t.Fatalf("timeline after transfer: %v", got)
	}
	moved := c.photoLinks(pv, pMove)[pMove]
	ml, mp := moved["Link"].(J), moved["Photo"].(J)
	if ml["ParentLinkID"] != root || ml["Name"] != "enc:p-move-renamed" || ml["NameHash"] != "hash:p-move-renamed" ||
		ml["NodePassphrase"] != "p2" || ml["NodePassphraseSignature"] != "new-sig" || mp["ContentHash"] != "ch:p-move-new" {
		t.Fatalf("moved photo metadata: %v", moved)
	}
	evs := c.ok("GET", "/drive/v2/volumes/"+pv+"/events/"+beforeEv, nil)["Events"].([]any)
	if len(evs) != 1 || evs[0].(J)["EventType"].(float64) != 3 ||
		evs[0].(J)["Link"].(J)["LinkID"] != pMove || evs[0].(J)["Link"].(J)["ParentLinkID"] != root {
		t.Fatalf("move event (rule 5.6): %v", evs)
	}

	// Edge case: mixed batch preserves request order and reports per-item
	// codes (1000, 2000 stale/trashed/missing-related, 2500 collision, 2501 missing).
	clashItem := cdTransferItem(pClashSrc, "p-existing", "hash:p-clash-src")
	status, res = cdDo(c, "PUT", tp, J{
		"ParentLinkID":       root,
		"NameSignatureEmail": "alice@example.test",
		"Links": []J{
			cdTransferItem(pOk2, "p-ok2-moved", "hash:p-ok2"),
			cdTransferItem(pStale, "p-stale-2", "hash:wrong"),
			clashItem,
			cdTransferItem("no-such-photo", "ghost", "hash:ghost"),
			cdTransferItem(pTrashed, "p-trashed-2", "hash:p-trashed"),
			cdTransferItem(pMain, "p-main-2", "hash:p-main"),
		},
	})
	if status != 200 || code(res) != 1001 {
		t.Fatalf("mixed batch: status %d body %v", status, res)
	}
	rs = res["Responses"].([]any)
	want := []struct {
		id   string
		code float64
	}{
		{pOk2, 1000},
		{pStale, 2000},
		{pClashSrc, 2500},
		{"no-such-photo", 2501},
		{pTrashed, 2000},
		{pMain, 2000},
	}
	if len(rs) != len(want) {
		t.Fatalf("mixed batch length: got %d, want %d (%v)", len(rs), len(want), rs)
	}
	for i, w := range want {
		entry := rs[i].(J)
		r := entry["Response"].(J)
		if entry["LinkID"] != w.id || code(r) != w.code {
			t.Fatalf("response[%d]: got %v, want LinkID=%s Code=%v", i, entry, w.id, w.code)
		}
		if w.code == 1000 {
			if _, hasErr := r["Error"]; hasErr {
				t.Fatalf("response[%d] succeeded with Error field: %v", i, r)
			}
		} else if msg, ok := r["Error"].(string); !ok || msg == "" {
			t.Fatalf("response[%d] failed without non-empty Error: %v", i, r)
		}
	}
	// Collision details (rule 2.2 / 7.6).
	clashDet, ok := rs[2].(J)["Response"].(J)["Details"].(J)
	if !ok || clashDet["ConflictLinkID"] != pExisting {
		t.Fatalf("collision details: %v", rs[2])
	}
	if revID, ok := clashDet["ConflictRevisionID"].(string); !ok || revID == "" {
		t.Fatalf("collision ConflictRevisionID: %v", clashDet)
	}
	// Missing related photo details.
	missingDet, ok := rs[5].(J)["Response"].(J)["Details"].(J)
	if !ok || !same(toStrings(missingDet["Missing"]), pRel) {
		t.Fatalf("missing related details: %v", rs[5])
	}
	// Successful item moved; failed items stayed in albumA.
	afterMixed := c.photoLinks(pv, pOk2, pStale, pClashSrc, pTrashed)
	if afterMixed[pOk2]["Link"].(J)["ParentLinkID"] != root ||
		afterMixed[pStale]["Link"].(J)["ParentLinkID"] != albumA ||
		afterMixed[pClashSrc]["Link"].(J)["ParentLinkID"] != albumA ||
		afterMixed[pTrashed]["Link"].(J)["ParentLinkID"] != albumA ||
		afterMixed[pTrashed]["Link"].(J)["State"].(float64) != 2 {
		t.Fatalf("links after mixed batch: %v", afterMixed)
	}

	// Main photo and its related photo move together into an album.
	status, res = cdDo(c, "PUT", tp, J{
		"ParentLinkID":       albumB,
		"NameSignatureEmail": "alice@example.test",
		"Links": []J{
			cdTransferItem(pMain, "p-main-b", "hash:p-main"),
			cdTransferItem(pRel, "p-rel-b", "hash:p-rel"),
		},
	})
	if status != 200 || code(res) != 1001 {
		t.Fatalf("transfer main+related: status %d body %v", status, res)
	}
	for i, id := range []string{pMain, pRel} {
		entry := res["Responses"].([]any)[i].(J)
		r := entry["Response"].(J)
		if entry["LinkID"] != id || code(r) != 1000 {
			t.Fatalf("main+related response[%d]: %v", i, entry)
		}
		if _, hasErr := r["Error"]; hasErr {
			t.Fatalf("main+related response[%d] has Error: %v", i, r)
		}
	}
	if got := c.timeline(pv, ""); !same(got, pExisting, pOk2, pMove) {
		t.Fatalf("timeline after moving main+related out: %v", got)
	}
	inB := c.photoLinks(pv, pMain, pRel)
	if inB[pMain]["Link"].(J)["ParentLinkID"] != albumB || inB[pRel]["Link"].(J)["ParentLinkID"] != albumB {
		t.Fatalf("main+related parents: %v", inB)
	}

	// Edge cases: access by another user, non-photo/unknown volume, and bad input.
	validReq := J{
		"ParentLinkID":       root,
		"NameSignatureEmail": "alice@example.test",
		"Links":              []J{cdTransferItem(pMove, "p-move-x", "hash:p-move-renamed")},
	}
	cdExpectErr(c.as("", ""), 401, 401, "PUT", tp, validReq)
	cdExpectErr(bob, 422, 2501, "PUT", tp, validReq)
	cdExpectErr(c, 422, 2501, "PUT", "/drive/volumes/"+regular+"/links/transfer-multiple", validReq)
	cdExpectErr(c, 422, 2501, "PUT", "/drive/volumes/no-such-volume/links/transfer-multiple", validReq)
	cdExpectErr(c, 422, 2001, "PUT", tp, J{"ParentLinkID": root, "NameSignatureEmail": "alice@example.test", "Links": []J{}})
	cdExpectErr(c, 422, 2001, "PUT", tp, J{"ParentLinkID": root, "NameSignatureEmail": "", "Links": []J{cdTransferItem(pMove, "x", "hash:p-move-renamed")}})
	cdExpectErr(c, 422, 2501, "PUT", tp, J{"ParentLinkID": "no-such-album", "NameSignatureEmail": "alice@example.test", "Links": []J{cdTransferItem(pMove, "x", "hash:p-move-renamed")}})
	cdExpectErr(c, 422, 2501, "PUT", tp, J{"ParentLinkID": pExisting, "NameSignatureEmail": "alice@example.test", "Links": []J{cdTransferItem(pMove, "x", "hash:p-move-renamed")}})

	// Another user naming alice's photo inside their own photos volume gets per-item 2501.
	status, res = cdDo(bob, "PUT", "/drive/volumes/"+bpv+"/links/transfer-multiple", J{
		"ParentLinkID":       broot,
		"NameSignatureEmail": "bob@example.test",
		"Links":              []J{cdTransferItem(pMove, "stolen", "hash:p-move-renamed")},
	})
	if status != 200 || code(res) != 1001 {
		t.Fatalf("bob cross-volume transfer: status %d body %v", status, res)
	}
	bobResp := res["Responses"].([]any)[0].(J)["Response"].(J)
	if code(bobResp) != 2501 {
		t.Fatalf("bob cross-volume per-item code: %v", res)
	}
	if c.photoLinks(pv, pMove)[pMove]["Link"].(J)["ParentLinkID"] != root {
		t.Fatal("bob affected alice's photo")
	}
}

// TestContractSanitizationMHK covers POST /drive/sanitization/mhk (contract
// success on missing node hash keys, atomic batch rollback, replay refusal,
// bad input, non-folder refusal, and access by another user including a share
// admin).
func TestContractSanitizationMHK(t *testing.T) {
	anon, st := newServer(t)
	alice := cdNewUser(t, st, anon.base, "alice")
	bob := cdNewUser(t, st, anon.base, "bob")

	v, root := alice.bootstrap()
	bv, _ := bob.bootstrap()
	shareID := alice.ok("GET", "/drive/v2/shares/my-files", nil)["Share"].(J)["ShareID"].(string)

	fNull := alice.folder(v, root, "missing-null")
	fEmpty := alice.folder(v, root, "missing-empty")
	fTrashed := alice.folder(v, root, "missing-trashed")
	fAtomic := alice.folder(v, root, "atomic")
	fShared := alice.folder(v, root, "shared-missing")
	fileID, _, _ := alice.smallFile(v, root, "file.txt")

	alice.ok("POST", "/drive/v2/volumes/"+v+"/trash_multiple", J{"LinkIDs": []string{fTrashed}})
	alice.shareWith(v, fShared, bob, "bob@example.test", 22)

	// Folder creation always requires a node hash key, so seed legacy folders
	// missing one directly in the store (both NULL and empty string).
	for _, s := range []struct {
		query string
		id    string
	}{
		{`UPDATE links SET node_hash_key=NULL WHERE id=?`, fNull},
		{`UPDATE links SET node_hash_key='' WHERE id=?`, fEmpty},
		{`UPDATE links SET node_hash_key=NULL WHERE id=?`, fTrashed},
		{`UPDATE links SET node_hash_key=NULL WHERE id=?`, fAtomic},
		{`UPDATE links SET node_hash_key=NULL WHERE id=?`, fShared},
	} {
		if _, err := st.SystemQ("test").Exec(s.query, s.id); err != nil {
			t.Fatal(err)
		}
	}

	before := alice.ok("GET", "/drive/sanitization/mhk", nil)["NodesWithMissingNodeHashKey"].([]any)
	if len(before) != 5 {
		t.Fatalf("missing hash keys before fix: got %d (%v), want 5", len(before), before)
	}
	for _, id := range []string{fNull, fEmpty, fTrashed, fAtomic, fShared} {
		m := cdFindMHK(before, id)
		if m == nil || m["VolumeID"] != v || m["ShareID"] != shareID {
			t.Fatalf("missing hash key entry for %s: %v", id, m)
		}
	}
	if got := bob.ok("GET", "/drive/sanitization/mhk", nil)["NodesWithMissingNodeHashKey"].([]any); len(got) != 0 {
		t.Fatalf("bob saw alice's missing hash keys: %v", got)
	}

	// Contract success: sanitize NULL, empty-string, and trashed folders in one call.
	status, res := cdDo(alice, "POST", "/drive/sanitization/mhk", J{
		"NodesWithMissingNodeHashKey": []J{
			{"LinkID": fNull, "VolumeID": v, "PGPArmoredEncryptedNodeHashKey": "armored-hk-null"},
			{"LinkID": fEmpty, "VolumeID": v, "PGPArmoredEncryptedNodeHashKey": "armored-hk-empty"},
			{"LinkID": fTrashed, "VolumeID": v, "PGPArmoredEncryptedNodeHashKey": "armored-hk-trashed"},
		},
	})
	if status != 200 || code(res) != 1000 {
		t.Fatalf("POST /drive/sanitization/mhk: status %d body %v", status, res)
	}
	after := alice.ok("GET", "/drive/sanitization/mhk", nil)["NodesWithMissingNodeHashKey"].([]any)
	if len(after) != 2 || cdFindMHK(after, fAtomic) == nil || cdFindMHK(after, fShared) == nil {
		t.Fatalf("remaining missing hash keys: %v", after)
	}
	fixed := alice.links(v, fNull, fEmpty, fTrashed)
	if len(fixed) != 3 ||
		fixed[0].(J)["Folder"].(J)["NodeHashKey"] != "armored-hk-null" ||
		fixed[1].(J)["Folder"].(J)["NodeHashKey"] != "armored-hk-empty" ||
		fixed[2].(J)["Folder"].(J)["NodeHashKey"] != "armored-hk-trashed" ||
		fixed[2].(J)["Link"].(J)["State"].(float64) != 2 {
		t.Fatalf("links after sanitization: %v", fixed)
	}

	// An empty batch is accepted with Code 1000.
	status, res = cdDo(alice, "POST", "/drive/sanitization/mhk", J{"NodesWithMissingNodeHashKey": []J{}})
	if status != 200 || code(res) != 1000 {
		t.Fatalf("empty mhk batch: status %d body %v", status, res)
	}

	// Edge case: replaying sanitization on a folder that now has a key fails
	// with 422 / 2501 without overwriting it.
	cdExpectErr(alice, 422, 2501, "POST", "/drive/sanitization/mhk", J{
		"NodesWithMissingNodeHashKey": []J{
			{"LinkID": fNull, "VolumeID": v, "PGPArmoredEncryptedNodeHashKey": "overwrite"},
		},
	})
	if got := alice.links(v, fNull)[0].(J)["Folder"].(J)["NodeHashKey"]; got != "armored-hk-null" {
		t.Fatalf("existing hash key was overwritten: %v", got)
	}

	// Edge case: transactional batch rolls back if a later entry is unknown.
	cdExpectErr(alice, 422, 2501, "POST", "/drive/sanitization/mhk", J{
		"NodesWithMissingNodeHashKey": []J{
			{"LinkID": fAtomic, "VolumeID": v, "PGPArmoredEncryptedNodeHashKey": "armored-hk-atomic"},
			{"LinkID": "no-such-link", "VolumeID": v, "PGPArmoredEncryptedNodeHashKey": "armored-hk-ghost"},
		},
	})
	if got := alice.links(v, fAtomic)[0].(J)["Folder"].(J)["NodeHashKey"]; got != nil {
		t.Fatalf("failed batch did not roll back: %v", got)
	}

	// Edge cases: bad input, file link, wrong volume ID, unauthenticated.
	cdExpectErr(anon, 401, 401, "POST", "/drive/sanitization/mhk", J{
		"NodesWithMissingNodeHashKey": []J{
			{"LinkID": fAtomic, "VolumeID": v, "PGPArmoredEncryptedNodeHashKey": "armored-hk-atomic"},
		},
	})
	cdExpectErr(alice, 422, 2001, "POST", "/drive/sanitization/mhk", J{
		"NodesWithMissingNodeHashKey": []J{
			{"LinkID": fAtomic, "VolumeID": v, "PGPArmoredEncryptedNodeHashKey": ""},
		},
	})
	cdExpectErr(alice, 422, 2001, "POST", "/drive/sanitization/mhk", J{"NodesWithMissingNodeHashKey": "bad"})
	cdExpectErr(alice, 422, 2501, "POST", "/drive/sanitization/mhk", J{
		"NodesWithMissingNodeHashKey": []J{
			{"LinkID": fileID, "VolumeID": v, "PGPArmoredEncryptedNodeHashKey": "armored-hk-file"},
		},
	})
	cdExpectErr(alice, 422, 2501, "POST", "/drive/sanitization/mhk", J{
		"NodesWithMissingNodeHashKey": []J{
			{"LinkID": fAtomic, "VolumeID": bv, "PGPArmoredEncryptedNodeHashKey": "armored-hk-wrong-vol"},
		},
	})

	// Edge case: another user cannot sanitize alice's folders, even as share admin.
	cdExpectErr(bob, 422, 2501, "POST", "/drive/sanitization/mhk", J{
		"NodesWithMissingNodeHashKey": []J{
			{"LinkID": fAtomic, "VolumeID": v, "PGPArmoredEncryptedNodeHashKey": "bob-hk"},
		},
	})
	cdExpectErr(bob, 422, 2501, "POST", "/drive/sanitization/mhk", J{
		"NodesWithMissingNodeHashKey": []J{
			{"LinkID": fShared, "VolumeID": v, "PGPArmoredEncryptedNodeHashKey": "bob-hk-shared"},
		},
	})

	// Alice can still sanitize the remaining two folders cleanly.
	status, res = cdDo(alice, "POST", "/drive/sanitization/mhk", J{
		"NodesWithMissingNodeHashKey": []J{
			{"LinkID": fAtomic, "VolumeID": v, "PGPArmoredEncryptedNodeHashKey": "armored-hk-atomic"},
			{"LinkID": fShared, "VolumeID": v, "PGPArmoredEncryptedNodeHashKey": "armored-hk-shared"},
		},
	})
	if status != 200 || code(res) != 1000 {
		t.Fatalf("final sanitization: status %d body %v", status, res)
	}
	if rem := alice.ok("GET", "/drive/sanitization/mhk", nil)["NodesWithMissingNodeHashKey"].([]any); len(rem) != 0 {
		t.Fatalf("folders still missing hash key: %v", rem)
	}
}

// TestContractLegacyPhotoShare covers POST /drive/volumes/{volumeID}/photos/share.
// The server intentionally retires legacy photo shares in favor of photos
// volumes and always answers the owner with 422 / Code 2000.
func TestContractLegacyPhotoShare(t *testing.T) {
	alice, st, regular, pv, _ := photosSetup(t)
	root := alice.ok("GET", "/drive/v2/shares/my-files", nil)["Link"].(J)["Link"].(J)["LinkID"].(string)
	bob := cdNewUser(t, st, alice.base, "bob")

	addr := alice.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)
	body := J{
		"Share": J{
			"AddressID":           addr["ID"],
			"AddressKeyID":        addr["Keys"].([]any)[0].(J)["ID"],
			"Key":                 "legacy-photo-share-key",
			"Passphrase":          "legacy-photo-share-pass",
			"PassphraseSignature": "legacy-photo-share-sig",
		},
		"Link": J{
			"NodeKey":                 "k",
			"NodePassphrase":          "p",
			"NodePassphraseSignature": "s",
			"NodeHashKey":             "hk",
			"Name":                    "enc:photos",
		},
	}

	sharesBefore := len(alice.ok("GET", "/drive/shares", nil)["Shares"].([]any))

	// Owner gets 422 / 2000 on both regular and photos volumes, creating no share.
	cdExpectErr(alice, 422, 2000, "POST", "/drive/volumes/"+regular+"/photos/share", body)
	cdExpectErr(alice, 422, 2000, "POST", "/drive/volumes/"+pv+"/photos/share", body)
	if got := len(alice.ok("GET", "/drive/shares", nil)["Shares"].([]any)); got != sharesBefore {
		t.Fatalf("share count changed: got %d, want %d", got, sharesBefore)
	}

	// Unknown volume is 422 / 2501 (never 404, rule 1.5 / 2.4).
	cdExpectErr(alice, 422, 2501, "POST", "/drive/volumes/no-such-volume/photos/share", body)

	// Unauthenticated request is 401 (rule 3.1).
	cdExpectErr(alice.as("", ""), 401, 401, "POST", "/drive/volumes/"+regular+"/photos/share", body)

	// Access by another user: stranger gets 2501, share member gets 2011 (ownerOnly).
	cdExpectErr(bob, 422, 2501, "POST", "/drive/volumes/"+regular+"/photos/share", body)
	shared := alice.folder(regular, root, "shared")
	alice.shareWith(regular, shared, bob, "bob@example.test", 22)
	cdExpectErr(bob, 422, 2011, "POST", "/drive/volumes/"+regular+"/photos/share", body)
}

// TestContractOrganizationVolumes covers the shared drives of an
// organization: POST /drive/organization/volumes and its two lists
// (CreateOrgVolumeRequestDto, GetVolumeResponseDto, ListOrgVolumesResponseDto
// and ListOrgVolumesForAdminResponseDto in the SDK's driveTypes.ts).
func TestContractOrganizationVolumes(t *testing.T) {
	anon, st := newServer(t)
	alice := cdNewUser(t, st, anon.base, "alice")
	bob := cdNewUser(t, st, anon.base, "bob")
	body := orgVolumeBody(alice, "org-vol", 1<<20)

	// Unauthenticated requests are 401 (rule 3.1).
	cdExpectErr(anon, 401, 401, "POST", "/drive/organization/volumes", body)
	cdExpectErr(anon, 401, 401, "GET", "/drive/organization/volumes", nil)
	cdExpectErr(anon, 401, 401, "GET", "/drive/organization/volumes/admin", nil)

	// A request without the key material, a name or an allowance is invalid.
	cdExpectErr(alice, 422, 2001, "POST", "/drive/organization/volumes", nil)
	cdExpectErr(alice, 422, 2001, "POST", "/drive/organization/volumes", J{"VolumeName": "org-vol"})

	// The answer is a volume of type 3 with its own allowance, and it works
	// through the web client's /api prefix too (rule 1.9).
	alice.bootstrap()
	vol := alice.ok("POST", "/api/drive/organization/volumes", body)["Volume"].(J)
	for _, k := range []string{"ID", "VolumeID", "CreateTime", "ModifyTime", "MaxSpace", "UsedSpace", "State", "Type", "Share"} {
		if _, ok := vol[k]; !ok {
			t.Fatalf("Volume lacks %s: %v", k, vol)
		}
	}
	share := vol["Share"].(J)
	if vol["Type"].(float64) != 3 || vol["MaxSpace"].(float64) != 1<<20 || share["ShareID"] == "" || share["LinkID"] == "" {
		t.Fatalf("Volume: %v", vol)
	}
	cdExpectErr(alice, 422, 2500, "POST", "/drive/organization/volumes", body)

	// Lists: ShareID, VolumeID, Name and CreateTime for the people who can
	// open the drive; VolumeID and Name for administrators.
	mine := alice.ok("GET", "/drive/organization/volumes", nil)["Volumes"].([]any)
	if len(mine) != 1 {
		t.Fatalf("organization volumes: %v", mine)
	}
	if v := mine[0].(J); v["ShareID"] != share["ShareID"] || v["VolumeID"] != vol["VolumeID"] || v["Name"] != "org-vol" || v["CreateTime"].(float64) <= 0 {
		t.Fatalf("organization volume: %v", v)
	}
	all := alice.ok("GET", "/drive/organization/volumes/admin", nil)["Volumes"].([]any)
	if len(all) != 1 || all[0].(J)["VolumeID"] != vol["VolumeID"] || all[0].(J)["Name"] != "org-vol" || len(all[0].(J)) != 2 {
		t.Fatalf("admin organization volumes: %v", all)
	}

	// Another organization sees none of it, and the personal volume list
	// does not include shared drives.
	for _, path := range []string{"/drive/organization/volumes", "/drive/organization/volumes/admin"} {
		if got := bob.ok("GET", path, nil)["Volumes"].([]any); len(got) != 0 {
			t.Fatalf("bob sees %s: %v", path, got)
		}
	}
	cdExpectErr(bob, 422, 2501, "GET", "/drive/volumes/"+vol["VolumeID"].(string), nil)
	if got := alice.ok("GET", "/drive/volumes", nil)["Volumes"].([]any); len(got) != 1 {
		t.Fatalf("alice volumes: got %d, want 1", len(got))
	}
}

// TestContractVolumeRestore covers PUT /drive/volumes/{volumeID}/restore.
// This server has no password reset that locks volumes, so restoreVolume has
// no success path: active volumes return 422 / Code 2000 and volumes marked
// locked (state 3) in the store return 422 / Code 2501 because volumeAccess
// only loads state 1 volumes.
func TestContractVolumeRestore(t *testing.T) {
	anon, st := newServer(t)
	alice := cdNewUser(t, st, anon.base, "alice")
	bob := cdNewUser(t, st, anon.base, "bob")

	v, root := alice.bootstrap()
	bv, _ := bob.bootstrap()

	addr := alice.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)
	shareID := alice.ok("GET", "/drive/v2/shares/my-files", nil)["Share"].(J)["ShareID"].(string)
	body := J{
		"SignatureAddress": "alice@example.test",
		"AddressKeyID":     addr["Keys"].([]any)[0].(J)["ID"],
		"MainShares": []J{{
			"LockedShareID":           shareID,
			"Name":                    "enc:restored",
			"Hash":                    "hash:restored",
			"NodePassphrase":          "p",
			"NodePassphraseSignature": "s",
			"NodeHashKey":             "hk",
		}},
	}

	if stVal := alice.ok("GET", "/drive/volumes/"+v, nil)["Volume"].(J)["State"].(float64); stVal != 1 {
		t.Fatalf("active volume state: %v", stVal)
	}

	// Active volume: owner gets 422 / 2000 ("The volume is not locked").
	cdExpectErr(alice, 422, 2000, "PUT", "/drive/volumes/"+v+"/restore", body)
	cdExpectErr(alice, 422, 2000, "PUT", "/api/drive/volumes/"+v+"/restore", body)

	// Unknown volume is 422 / 2501 (never 404, rule 1.5 / 2.4).
	cdExpectErr(alice, 422, 2501, "PUT", "/drive/volumes/no-such-volume/restore", body)

	// Unauthenticated request is 401 (rule 3.1).
	cdExpectErr(anon, 401, 401, "PUT", "/drive/volumes/"+v+"/restore", body)

	// Access by another user: stranger gets 2501, share member gets 2011 (ownerOnly).
	cdExpectErr(bob, 422, 2501, "PUT", "/drive/volumes/"+v+"/restore", body)
	shared := alice.folder(v, root, "shared")
	alice.shareWith(v, shared, bob, "bob@example.test", 22)
	cdExpectErr(bob, 422, 2011, "PUT", "/drive/volumes/"+v+"/restore", body)

	// A volume marked locked (state 3, rule 10.4) disappears from GET /drive/volumes
	// and currently returns 422 / 2501 on restore because volumeAccess requires state 1.
	if _, err := st.SystemQ("test").Exec(`UPDATE volumes SET state=3 WHERE id=?`, bv); err != nil {
		t.Fatal(err)
	}
	if vols := bob.ok("GET", "/drive/volumes", nil)["Volumes"].([]any); len(vols) != 0 {
		t.Fatalf("locked volume listed as active: %v", vols)
	}
	cdExpectErr(bob, 422, 2501, "PUT", "/drive/volumes/"+bv+"/restore", J{
		"SignatureAddress": "bob@example.test",
		"MainShares":       []J{},
	})
}
