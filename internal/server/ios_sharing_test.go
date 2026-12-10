package server_test

import (
	"encoding/base64"
	"math"
	"regexp"
	"testing"

	"github.com/ProtonMail/go-srp"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/store"
)

var iosUUIDRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// iosNoErrorEnvelope checks the PDClient error-detection rule: a success body
// must not contain top-level Error and ErrorDescription, which PDClient treats
// as an error even on HTTP 200 (docs/inventory/apple/edits-sharing.md, Conventions).
func iosNoErrorEnvelope(t *testing.T, res J) {
	t.Helper()
	if res["Error"] != nil {
		t.Errorf("success response unexpectedly contains top-level Error: %#v", res["Error"])
	}
	if res["ErrorDescription"] != nil {
		t.Errorf("success response unexpectedly contains top-level ErrorDescription: %#v", res["ErrorDescription"])
	}
}

func iosRequireInt(t *testing.T, obj J, key string) int64 {
	t.Helper()
	v, ok := obj[key]
	if !ok || v == nil {
		t.Errorf("field %q is missing or null in %v", key, obj)
		return 0
	}
	f, ok := v.(float64)
	if !ok {
		t.Errorf("field %q has JSON type %T (%v), want integer number", key, v, v)
		return 0
	}
	if math.IsNaN(f) || math.IsInf(f, 0) || math.Trunc(f) != f {
		t.Errorf("field %q = %v, want integer", key, f)
		return 0
	}
	return int64(f)
}

func iosRequireNumber(t *testing.T, obj J, key string) float64 {
	t.Helper()
	v, ok := obj[key]
	if !ok || v == nil {
		t.Errorf("field %q is missing or null in %v", key, obj)
		return 0
	}
	f, ok := v.(float64)
	if !ok {
		t.Errorf("field %q has JSON type %T (%v), want JSON number", key, v, v)
		return 0
	}
	return f
}

func iosRequireString(t *testing.T, obj J, key string) string {
	t.Helper()
	v, ok := obj[key]
	if !ok || v == nil {
		t.Errorf("field %q is missing or null in %v", key, obj)
		return ""
	}
	s, ok := v.(string)
	if !ok {
		t.Errorf("field %q has JSON type %T (%v), want string", key, v, v)
		return ""
	}
	return s
}

func iosRequireNonEmptyString(t *testing.T, obj J, key string) string {
	t.Helper()
	s := iosRequireString(t, obj, key)
	if s == "" {
		t.Errorf("field %q is empty, want non-empty string", key)
	}
	return s
}

func iosRequireBool(t *testing.T, obj J, key string) bool {
	t.Helper()
	v, ok := obj[key]
	if !ok || v == nil {
		t.Errorf("field %q is missing or null in %v", key, obj)
		return false
	}
	b, ok := v.(bool)
	if !ok {
		t.Errorf("field %q has JSON type %T (%v), want JSON bool", key, v, v)
		return false
	}
	return b
}

func iosRequireObject(t *testing.T, obj J, key string) J {
	t.Helper()
	v, ok := obj[key]
	if !ok || v == nil {
		t.Fatalf("object field %q is missing or null in %v", key, obj)
	}
	m, ok := v.(J)
	if !ok {
		t.Fatalf("object field %q has JSON type %T (%v), want object", key, v, v)
	}
	return m
}

func iosRequireArray(t *testing.T, obj J, key string) []any {
	t.Helper()
	v, ok := obj[key]
	if !ok || v == nil {
		t.Fatalf("array field %q is missing or null in %v", key, obj)
	}
	arr, ok := v.([]any)
	if !ok {
		t.Fatalf("array field %q has JSON type %T (%v), want array", key, v, v)
	}
	return arr
}

func iosRequireCode(t *testing.T, res J, want int64) {
	t.Helper()
	iosNoErrorEnvelope(t, res)
	if got := iosRequireInt(t, res, "Code"); got != want {
		t.Errorf("Code = %d, want %d (body: %v)", got, want, res)
	}
}

func iosRequireError(t *testing.T, status int, res J, wantStatus int, wantCode int64) {
	t.Helper()
	if status != wantStatus {
		t.Errorf("HTTP status = %d, want %d (body: %v)", status, wantStatus, res)
	}
	if got := iosRequireInt(t, res, "Code"); got != wantCode {
		t.Errorf("error Code = %d, want %d (body: %v)", got, wantCode, res)
	}
	iosRequireNonEmptyString(t, res, "Error")
}

// iosCheckMultiResponses validates the multi-link response envelope and per-item
// rules required by iOS PDClient and the Drive SDK (docs/server-behavior.md 9.1-9.3).
func iosCheckMultiResponses(t *testing.T, res J, wantOrder []string) map[string]J {
	t.Helper()
	iosRequireCode(t, res, 1001)
	items := iosRequireArray(t, res, "Responses")
	if len(items) != len(wantOrder) {
		t.Fatalf("Responses len = %d, want %d: %v", len(items), len(wantOrder), items)
	}
	out := make(map[string]J, len(items))
	for i, raw := range items {
		entry, ok := raw.(J)
		if !ok {
			t.Fatalf("Responses[%d] has type %T, want object", i, raw)
		}
		linkID := iosRequireNonEmptyString(t, entry, "LinkID")
		if linkID != wantOrder[i] {
			t.Errorf("Responses[%d].LinkID = %q, want %q (must match request order)", i, linkID, wantOrder[i])
		}
		resp := iosRequireObject(t, entry, "Response")
		itemCode := iosRequireInt(t, resp, "Code")
		if itemCode == 1000 {
			if resp["Error"] != nil {
				t.Errorf("Responses[%d] (%s): Code 1000 must not carry Error (%v)", i, linkID, resp["Error"])
			}
		} else {
			iosRequireNonEmptyString(t, resp, "Error")
		}
		out[linkID] = resp
	}
	return out
}

// iosCheckShareURLMeta validates every required field and JSON type of Swift
// ShareURLMeta (docs/inventory/apple/edits-sharing.md, PUT /drive/shares/{shareID}/urls/{shareURLID};
// docs/inventory/apple/reads.md, ShareURLMeta).
func iosCheckShareURLMeta(t *testing.T, u J) {
	t.Helper()
	for _, k := range []string{
		"Token", "ShareURLID", "ShareID", "CreatorEmail",
		"UrlPasswordSalt", "SharePasswordSalt", "SRPVerifier", "SRPModulusID",
		"Password", "PublicUrl", "SharePassphraseKeyPacket",
	} {
		iosRequireNonEmptyString(t, u, k)
	}
	iosRequireInt(t, u, "MaxAccesses")
	iosRequireInt(t, u, "NumAccesses")
	perms := iosRequireInt(t, u, "Permissions")
	if perms != 4 && perms != 6 {
		t.Errorf("ShareURL.Permissions = %d, want 4 or 6", perms)
	}
	flags := iosRequireInt(t, u, "Flags")
	if flags < 0 || flags > 3 {
		t.Errorf("ShareURL.Flags = %d, must be in 0..3 for Swift ShareURLMeta.Flags", flags)
	}
	if ct := iosRequireNumber(t, u, "CreateTime"); ct <= 0 {
		t.Errorf("ShareURL.CreateTime = %v, want positive JSON number", ct)
	}
	if u["ExpirationTime"] != nil {
		iosRequireNumber(t, u, "ExpirationTime")
	}
	if u["LastAccessTime"] != nil {
		iosRequireNumber(t, u, "LastAccessTime")
	}
	if u["Name"] != nil {
		iosRequireString(t, u, "Name")
	}
}

// iosCheckInvitation validates every required field and JSON type of Swift
// ShareMemberInvitation (docs/inventory/apple/reads.md, ShareMember;
// docs/inventory/apple/edits-sharing.md, GET /drive/v2/shares/invitations/{invitationID}).
func iosCheckInvitation(t *testing.T, inv J) {
	t.Helper()
	for _, k := range []string{"InvitationID", "InviterEmail", "InviteeEmail", "KeyPacket", "KeyPacketSignature"} {
		iosRequireNonEmptyString(t, inv, k)
	}
	perms := iosRequireInt(t, inv, "Permissions")
	if perms != 4 && perms != 6 && perms != 22 {
		t.Errorf("Invitation.Permissions = %d, want 4, 6 or 22", perms)
	}
	if ct := iosRequireNumber(t, inv, "CreateTime"); ct <= 0 {
		t.Errorf("Invitation.CreateTime = %v, want positive JSON number", ct)
	}
	iosRequireInt(t, inv, "CreateTime")
}

// iosCheckExternalInvitation validates every required field and JSON type of
// Swift ExternalInvitation (docs/inventory/apple/reads.md, ExternalInvitation).
func iosCheckExternalInvitation(t *testing.T, inv J) {
	t.Helper()
	for _, k := range []string{"ExternalInvitationID", "ExternalInvitationSignature", "InviteeEmail", "InviterEmail"} {
		iosRequireNonEmptyString(t, inv, k)
	}
	perms := iosRequireInt(t, inv, "Permissions")
	if perms != 4 && perms != 6 && perms != 22 {
		t.Errorf("ExternalInvitation.Permissions = %d, want 4, 6 or 22", perms)
	}
	state := iosRequireInt(t, inv, "State")
	if state != 1 && state != 2 {
		t.Errorf("ExternalInvitation.State = %d, must be 1 (pending) or 2 (registered)", state)
	}
	if ct := iosRequireNumber(t, inv, "CreateTime"); ct <= 0 {
		t.Errorf("ExternalInvitation.CreateTime = %v, want positive JSON number", ct)
	}
}

// iosCheckShareMember validates every required field and JSON type of Swift
// ShareMember (docs/inventory/apple/reads.md, ShareMember).
func iosCheckShareMember(t *testing.T, m J) {
	t.Helper()
	for _, k := range []string{"MemberID", "Email", "InviterEmail", "KeyPacket", "KeyPacketSignature", "SessionKeySignature"} {
		iosRequireNonEmptyString(t, m, k)
	}
	perms := iosRequireInt(t, m, "Permissions")
	if perms != 4 && perms != 6 && perms != 22 {
		t.Errorf("ShareMember.Permissions = %d, want 4, 6 or 22", perms)
	}
	if ct := iosRequireNumber(t, m, "CreateTime"); ct <= 0 {
		t.Errorf("ShareMember.CreateTime = %v, want positive JSON number", ct)
	}
}

func iosMainShareID(c *client) string {
	c.t.Helper()
	return c.ok("GET", "/drive/v2/shares/my-files", nil)["Share"].(J)["ShareID"].(string)
}

func iosPhotoShareID(c *client) string {
	c.t.Helper()
	return c.ok("GET", "/drive/v2/shares/photos", nil)["Share"].(J)["ShareID"].(string)
}

func iosPrimaryAddressID(c *client) string {
	c.t.Helper()
	return c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"].(string)
}

func iosCreateShare(t *testing.T, c *client, volumeID, linkID string) string {
	t.Helper()
	res := c.ok("POST", "/drive/volumes/"+volumeID+"/shares", J{
		"AddressID": iosPrimaryAddressID(c), "Name": "New share", "RootLinkID": linkID,
		"ShareKey": "share-key", "SharePassphrase": "share-pass", "SharePassphraseSignature": "share-pass-sig",
		"PassphraseKeyPacket": base64.StdEncoding.EncodeToString([]byte("pkp")),
		"NameKeyPacket":       base64.StdEncoding.EncodeToString([]byte("nkp")),
	})
	iosRequireCode(t, res, 1000)
	sh := iosRequireObject(t, res, "Share")
	return iosRequireNonEmptyString(t, sh, "ID")
}

func iosInviteProton(t *testing.T, c *client, shareID, inviteeEmail string, perms int) J {
	t.Helper()
	res := c.ok("POST", "/drive/v2/shares/"+shareID+"/invitations", J{
		"Invitation": J{
			"InviterEmail": "alice@example.test", "InviteeEmail": inviteeEmail, "Permissions": perms,
			"KeyPacket":          base64.StdEncoding.EncodeToString([]byte("kp-" + inviteeEmail)),
			"KeyPacketSignature": base64.StdEncoding.EncodeToString([]byte("kps-" + inviteeEmail)),
		},
		"EmailDetails": J{"ItemName": "shared-item", "Message": "hello"},
	})
	iosRequireCode(t, res, 1000)
	inv := iosRequireObject(t, res, "Invitation")
	iosCheckInvitation(t, inv)
	return inv
}

func iosSRPVerifier(t *testing.T, c *client, password string) (modulusID, saltB64, verifierB64 string) {
	t.Helper()
	mod := c.ok("GET", "/auth/modulus", nil)
	iosRequireCode(t, mod, 1000)
	modulus := iosRequireNonEmptyString(t, mod, "Modulus")
	modulusID = iosRequireNonEmptyString(t, mod, "ModulusID")
	salt := randBytes(10)
	vauth, err := srp.NewAuthForVerifier([]byte(password), modulus, salt)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := vauth.GenerateVerifier(2048)
	if err != nil {
		t.Fatal(err)
	}
	return modulusID, base64.StdEncoding.EncodeToString(salt), base64.StdEncoding.EncodeToString(verifier)
}

func iosThreeUsers(t *testing.T) (alice, bob, carol *client, st *store.Store) {
	t.Helper()
	alice, st = newServer(t)
	bob = &client{t: t, base: alice.base}
	carol = &client{t: t, base: alice.base}
	for _, u := range []struct {
		c    *client
		name string
	}{{alice, "alice"}, {bob, "bob"}, {carol, "carol"}} {
		if _, err := account.Create(st, account.Params{
			Name: u.name, Email: u.name + "@example.test", Password: []byte("password " + u.name), MaxSpace: 64 << 20,
		}); err != nil {
			t.Fatal(err)
		}
		if status, res := u.c.login(u.name, "password "+u.name); status != 200 {
			t.Fatalf("login %s: %d %v", u.name, status, res)
		}
	}
	return alice, bob, carol, st
}

// TestIOSSharing_CreateFolderBothFamilies checks folder creation through both
// the legacy share-scoped Swift endpoint (SignatureAddress) and the SDK
// volume-scoped endpoint (SignatureEmail), including strict response fields,
// non-UUID link IDs, and 2500 collision details.
// Refs: docs/inventory/apple.md item 9; docs/inventory/apple/writes.md
// (POST /drive/shares/{shareID}/folders); docs/inventory/apple/reads.md (LinkEndpoint).
func TestIOSSharing_CreateFolderBothFamilies(t *testing.T) {
	c, v, root := setup(t)
	shareID := iosMainShareID(c)

	legacyReq := J{
		"ParentLinkID": root, "Name": "enc:legacy-dir", "Hash": "hash:legacy-dir",
		"NodeKey": "nk", "NodeHashKey": "nhk", "NodePassphrase": "np", "NodePassphraseSignature": "nps",
		"SignatureAddress": "alice@example.test",
	}
	legacyRes := c.ok("POST", "/drive/shares/"+shareID+"/folders", legacyReq)
	iosRequireCode(t, legacyRes, 1000)
	legacyFolder := iosRequireObject(t, legacyRes, "Folder")
	legacyID := iosRequireNonEmptyString(t, legacyFolder, "ID")
	if iosUUIDRe.MatchString(legacyID) {
		t.Errorf("legacy folder ID %q must not be UUID-formatted", legacyID)
	}

	sdkReq := J{
		"ParentLinkID": root, "Name": "enc:sdk-dir", "Hash": "hash:sdk-dir",
		"NodeKey": "nk", "NodeHashKey": "nhk", "NodePassphrase": "np", "NodePassphraseSignature": "nps",
		"SignatureEmail": "alice@example.test",
	}
	sdkRes := c.ok("POST", "/drive/v2/volumes/"+v+"/folders", sdkReq)
	iosRequireCode(t, sdkRes, 1000)
	sdkFolder := iosRequireObject(t, sdkRes, "Folder")
	sdkID := iosRequireNonEmptyString(t, sdkFolder, "ID")
	if iosUUIDRe.MatchString(sdkID) {
		t.Errorf("SDK folder ID %q must not be UUID-formatted", sdkID)
	}

	for _, raw := range c.links(v, legacyID, sdkID) {
		ln := raw.(J)["Link"].(J)
		if ln["SignatureEmail"] != "alice@example.test" {
			t.Errorf("folder %v SignatureEmail = %v, want alice@example.test", ln["LinkID"], ln["SignatureEmail"])
		}
	}

	// Name collision must return 422 / 2500 with Details.ConflictLinkID on both families.
	for _, tc := range []struct {
		name, path string
		body       J
		wantID     string
	}{
		{"legacy", "/drive/shares/" + shareID + "/folders", legacyReq, legacyID},
		{"sdk", "/drive/v2/volumes/" + v + "/folders", sdkReq, sdkID},
	} {
		status, res := c.call("POST", tc.path, tc.body)
		iosRequireError(t, status, res, 422, 2500)
		details := iosRequireObject(t, res, "Details")
		if got := iosRequireNonEmptyString(t, details, "ConflictLinkID"); got != tc.wantID {
			t.Errorf("%s collision ConflictLinkID = %q, want %q", tc.name, got, tc.wantID)
		}
	}
}

// TestIOSSharing_RenameBothFamilies checks renaming through both the legacy
// share-scoped Swift endpoint (SignatureAddress, MIMEType, OriginalHash) and
// the SDK volume-scoped endpoint, including 2000 out-of-sync and 2500 conflict.
// Refs: docs/inventory/apple/edits-sharing.md (PUT /drive/shares/{shareID}/links/{linkID}/rename);
// docs/inventory/apple.md item 9.
func TestIOSSharing_RenameBothFamilies(t *testing.T) {
	c, v, root := setup(t)
	shareID := iosMainShareID(c)
	fileID, _, _ := c.smallFile(v, root, "doc.txt")
	alpha := c.folder(v, root, "alpha")
	beta := c.folder(v, root, "beta")

	// Legacy share-scoped rename of a file with SignatureAddress and new MIMEType.
	legacyPath := "/drive/shares/" + shareID + "/links/" + fileID + "/rename"
	status, res := c.call("PUT", legacyPath, J{
		"Name": "enc:doc.md", "Hash": "hash:doc.md", "OriginalHash": "hash:stale",
		"SignatureAddress": "alice@example.test",
	})
	iosRequireError(t, status, res, 422, 2000)

	status, res = c.call("PUT", legacyPath, J{
		"Name": "enc:alpha", "Hash": "hash:alpha", "OriginalHash": "hash:doc.txt",
		"SignatureAddress": "alice@example.test",
	})
	iosRequireError(t, status, res, 422, 2500)
	if got := iosRequireNonEmptyString(t, iosRequireObject(t, res, "Details"), "ConflictLinkID"); got != alpha {
		t.Errorf("legacy rename conflict link = %q, want %q", got, alpha)
	}

	okRes := c.ok("PUT", legacyPath, J{
		"Name": "enc:doc.md", "Hash": "hash:doc.md", "OriginalHash": "hash:doc.txt",
		"MIMEType": "text/markdown", "SignatureAddress": "alice@example.test",
	})
	iosRequireCode(t, okRes, 1000)
	f := c.links(v, fileID)[0].(J)
	if fl := f["Link"].(J); fl["Name"] != "enc:doc.md" || fl["NameHash"] != "hash:doc.md" || fl["NameSignatureEmail"] != "alice@example.test" {
		t.Errorf("file after legacy rename: %v", fl)
	}
	if f["File"].(J)["MediaType"] != "text/markdown" {
		t.Errorf("file MediaType after legacy rename = %v, want text/markdown", f["File"].(J)["MediaType"])
	}

	// SDK volume-scoped rename of a folder.
	sdkPath := "/drive/v2/volumes/" + v + "/links/" + alpha + "/rename"
	status, res = c.call("PUT", sdkPath, J{
		"Name": "enc:alpha2", "Hash": "hash:alpha2", "OriginalHash": "hash:stale",
		"NameSignatureEmail": "alice@example.test",
	})
	iosRequireError(t, status, res, 422, 2000)

	status, res = c.call("PUT", sdkPath, J{
		"Name": "enc:beta", "Hash": "hash:beta", "OriginalHash": "hash:alpha",
		"NameSignatureEmail": "alice@example.test",
	})
	iosRequireError(t, status, res, 422, 2500)
	if got := iosRequireNonEmptyString(t, iosRequireObject(t, res, "Details"), "ConflictLinkID"); got != beta {
		t.Errorf("SDK rename conflict link = %q, want %q", got, beta)
	}

	okRes = c.ok("PUT", sdkPath, J{
		"Name": "enc:alpha2", "Hash": "hash:alpha2", "OriginalHash": "hash:alpha",
		"NameSignatureEmail": "alice@example.test",
	})
	iosRequireCode(t, okRes, 1000)
	if al := c.links(v, alpha)[0].(J)["Link"].(J); al["Name"] != "enc:alpha2" || al["NameHash"] != "hash:alpha2" || al["NameSignatureEmail"] != "alice@example.test" {
		t.Errorf("folder after SDK rename: %v", al)
	}
}

// TestIOSSharing_MoveSingle checks PUT /drive/shares/{shareID}/links/{linkID}/move
// for normal nodes (passphrase signature omitted and preserved), anonymous nodes
// (NodePassphraseSignature and SignatureEmail updated), 2000 out-of-sync, and 2500 conflict.
// Refs: docs/inventory/apple/edits-sharing.md (PUT /drive/shares/{shareID}/links/{linkID}/move).
func TestIOSSharing_MoveSingle(t *testing.T) {
	c, v, root := setup(t)
	shareID := iosMainShareID(c)
	dst := c.folder(v, root, "dst")
	existing := c.folder(v, dst, "existing")
	item := c.folder(v, root, "item")
	anonItem := c.folder(v, root, "anon-item")

	movePath := "/drive/shares/" + shareID + "/links/" + item + "/move"
	// Stale OriginalHash -> 422 / 2000 (ResponseError.isDriveItemOutOfSync).
	status, res := c.call("PUT", movePath, J{
		"ParentLinkID": dst, "Name": "enc:item2", "NodePassphrase": "np2",
		"Hash": "hash:item2", "OriginalHash": "hash:stale", "NameSignatureEmail": "alice@example.test",
	})
	iosRequireError(t, status, res, 422, 2000)

	// Target name collision -> 422 / 2500 with Details.ConflictLinkID.
	status, res = c.call("PUT", movePath, J{
		"ParentLinkID": dst, "Name": "enc:existing", "NodePassphrase": "np2",
		"Hash": "hash:existing", "OriginalHash": "hash:item", "NameSignatureEmail": "alice@example.test",
	})
	iosRequireError(t, status, res, 422, 2500)
	if got := iosRequireNonEmptyString(t, iosRequireObject(t, res, "Details"), "ConflictLinkID"); got != existing {
		t.Errorf("move collision ConflictLinkID = %q, want %q", got, existing)
	}

	// Normal node move omits NodePassphraseSignature and SignatureEmail.
	okRes := c.ok("PUT", movePath, J{
		"ParentLinkID": dst, "Name": "enc:item-moved", "NodePassphrase": "np-moved",
		"Hash": "hash:item-moved", "OriginalHash": "hash:item", "NameSignatureEmail": "alice@example.test",
	})
	iosRequireCode(t, okRes, 1000)
	moved := c.links(v, item)[0].(J)["Link"].(J)
	if moved["ParentLinkID"] != dst || moved["Name"] != "enc:item-moved" || moved["NodePassphrase"] != "np-moved" ||
		moved["NodePassphraseSignature"] != "s" || moved["NameSignatureEmail"] != "alice@example.test" {
		t.Errorf("normal node after move: %v", moved)
	}

	// Anonymous node move sends NodePassphraseSignature and SignatureEmail.
	anonRes := c.ok("PUT", "/drive/shares/"+shareID+"/links/"+anonItem+"/move", J{
		"ParentLinkID": dst, "Name": "enc:anon-moved", "NodePassphrase": "np-anon",
		"Hash": "hash:anon-moved", "OriginalHash": "hash:anon-item", "NameSignatureEmail": "alice@example.test",
		"NodePassphraseSignature": "anon-pass-sig", "SignatureEmail": "alice@example.test",
	})
	iosRequireCode(t, anonRes, 1000)
	anonMoved := c.links(v, anonItem)[0].(J)["Link"].(J)
	if anonMoved["ParentLinkID"] != dst || anonMoved["NodePassphraseSignature"] != "anon-pass-sig" || anonMoved["SignatureEmail"] != "alice@example.test" {
		t.Errorf("anonymous node after move: %v", anonMoved)
	}
}

// TestIOSSharing_MovePhotoContentHash checks NodeMover.move(photo:from:to:)
// moving a photo from an album to the photo root via PUT /drive/shares/{shareID}/links/{linkID}/move
// with a re-keyed ContentHash.
// Refs: docs/inventory/apple/edits-sharing.md (PUT /drive/shares/{shareID}/links/{linkID}/move, ContentHash note).
func TestIOSSharing_MovePhotoContentHash(t *testing.T) {
	c, _, _, pv, photoRoot := photosSetup(t)
	photoShareID := iosPhotoShareID(c)
	album := c.ok("POST", "/drive/photos/volumes/"+pv+"/albums", J{
		"Locked": false,
		"Link": J{
			"Name": "enc:trip", "Hash": "hash:trip", "NodePassphrase": "p", "NodePassphraseSignature": "s",
			"SignatureEmail": "alice@example.test", "NodeKey": "k", "NodeHashKey": "hk:trip", "XAttr": nil,
		},
	})["Album"].(J)["Link"].(J)["LinkID"].(string)
	p := c.photo(pv, album, "img1", 100, "", nil)

	res := c.ok("PUT", "/drive/shares/"+photoShareID+"/links/"+p+"/move", J{
		"ParentLinkID": photoRoot, "Name": "enc:img1-root", "NodePassphrase": "p2",
		"Hash": "hash:img1-root", "OriginalHash": "hash:img1",
		"NameSignatureEmail": "alice@example.test", "ContentHash": "ch:img1-root",
	})
	iosRequireCode(t, res, 1000)

	got := c.photoLinks(pv, p)[p]
	if got["Link"].(J)["ParentLinkID"] != photoRoot {
		t.Errorf("photo ParentLinkID = %v, want %q", got["Link"].(J)["ParentLinkID"], photoRoot)
	}
	if ch := got["Photo"].(J)["ContentHash"]; ch != "ch:img1-root" {
		t.Errorf("photo ContentHash after single move = %v, want %q", ch, "ch:img1-root")
	}
}

// TestIOSSharing_MoveMultiple checks PUT /drive/volumes/{volumeID}/links/move-multiple
// strict MoveMultipleResponse shape, request ordering, absence of Error on 1000,
// per-link 2000 stale hash and 2500 conflict Details.ConflictLinkID, and anonymous batches.
// Refs: docs/inventory/apple/edits-sharing.md (PUT /drive/volumes/{volumeID}/links/move-multiple);
// docs/server-behavior.md 9.1-9.3, 9.7.
func TestIOSSharing_MoveMultiple(t *testing.T) {
	c, v, root := setup(t)
	dst := c.folder(v, root, "dst")
	taken := c.folder(v, dst, "taken")
	okItem := c.folder(v, root, "ok-item")
	staleItem := c.folder(v, root, "stale-item")
	clashItem := c.folder(v, root, "clash-item")
	anonItem := c.folder(v, root, "anon-item")

	res := c.ok("PUT", "/drive/volumes/"+v+"/links/move-multiple", J{
		"ParentLinkID": dst, "NameSignatureEmail": "alice@example.test",
		"Links": []J{
			{"LinkID": okItem, "Name": "enc:ok-moved", "NodePassphrase": "p2", "Hash": "hash:ok-moved", "OriginalHash": "hash:ok-item"},
			{"LinkID": staleItem, "Name": "enc:stale", "NodePassphrase": "p2", "Hash": "hash:stale", "OriginalHash": "hash:wrong"},
			{"LinkID": clashItem, "Name": "enc:taken", "NodePassphrase": "p2", "Hash": "hash:taken", "OriginalHash": "hash:clash-item"},
		},
	})
	rm := iosCheckMultiResponses(t, res, []string{okItem, staleItem, clashItem})
	if iosRequireInt(t, rm[okItem], "Code") != 1000 {
		t.Errorf("okItem Code = %v, want 1000", rm[okItem]["Code"])
	}
	if iosRequireInt(t, rm[staleItem], "Code") != 2000 {
		t.Errorf("staleItem Code = %v, want 2000", rm[staleItem]["Code"])
	}
	if iosRequireInt(t, rm[clashItem], "Code") != 2500 {
		t.Errorf("clashItem Code = %v, want 2500", rm[clashItem]["Code"])
	}
	details := iosRequireObject(t, rm[clashItem], "Details")
	if got := iosRequireNonEmptyString(t, details, "ConflictLinkID"); got != taken {
		t.Errorf("clashItem Details.ConflictLinkID = %q, want %q", got, taken)
	}

	// Anonymous batch sends SignatureEmail at top level and NodePassphraseSignature per link.
	anonRes := c.ok("PUT", "/drive/volumes/"+v+"/links/move-multiple", J{
		"ParentLinkID": dst, "NameSignatureEmail": "alice@example.test", "SignatureEmail": "alice@example.test",
		"Links": []J{
			{
				"LinkID": anonItem, "Name": "enc:anon2", "NodePassphrase": "p3",
				"Hash": "hash:anon2", "OriginalHash": "hash:anon-item", "NodePassphraseSignature": "anon-batch-sig",
			},
		},
	})
	anonRM := iosCheckMultiResponses(t, anonRes, []string{anonItem})
	if iosRequireInt(t, anonRM[anonItem], "Code") != 1000 {
		t.Errorf("anonItem Code = %v, want 1000", anonRM[anonItem]["Code"])
	}
	if ln := c.links(v, anonItem)[0].(J)["Link"].(J); ln["ParentLinkID"] != dst || ln["NodePassphraseSignature"] != "anon-batch-sig" {
		t.Errorf("anonItem after move-multiple: %v", ln)
	}
}

// TestIOSSharing_TransferMultiplePhotos checks PUT /drive/photos/volumes/{volumeID}/links/transfer-multiple
// for both normal and anonymous photo batches moving out of an album to the photo root.
// Refs: docs/inventory/apple/edits-sharing.md (PUT /drive/photos/volumes/{volumeID}/links/transfer-multiple).
func TestIOSSharing_TransferMultiplePhotos(t *testing.T) {
	c, _, _, pv, photoRoot := photosSetup(t)
	pp := "/drive/photos/volumes/" + pv
	album := c.ok("POST", pp+"/albums", J{
		"Locked": false,
		"Link": J{
			"Name": "enc:album1", "Hash": "hash:album1", "NodePassphrase": "p", "NodePassphraseSignature": "s",
			"SignatureEmail": "alice@example.test", "NodeKey": "k", "NodeHashKey": "hk:album1", "XAttr": nil,
		},
	})["Album"].(J)["Link"].(J)["LinkID"].(string)
	p1 := c.photo(pv, album, "p1", 100, "", nil)
	p2 := c.photo(pv, album, "p2", 200, "", nil)

	// Normal photo batch.
	res := c.ok("PUT", pp+"/links/transfer-multiple", J{
		"ParentLinkID": photoRoot, "NameSignatureEmail": "alice@example.test",
		"Links": []J{
			{
				"LinkID": p1, "Name": "enc:p1-root", "NodePassphrase": "p2",
				"Hash": "hash:p1-root", "OriginalHash": "hash:p1", "ContentHash": "ch:p1-root",
			},
		},
	})
	iosNoErrorEnvelope(t, res)
	if apiCode := iosRequireInt(t, res, "Code"); apiCode != 1000 && apiCode != 1001 {
		t.Errorf("transfer-multiple Code = %d, want 1000 or 1001", apiCode)
	}
	got1 := c.photoLinks(pv, p1)[p1]
	if got1["Link"].(J)["ParentLinkID"] != photoRoot || got1["Photo"].(J)["ContentHash"] != "ch:p1-root" {
		t.Errorf("normal photo after transfer: %v", got1)
	}

	// Anonymous photo batch with SignatureEmail and NodePassphraseSignature.
	anonRes := c.ok("PUT", pp+"/links/transfer-multiple", J{
		"ParentLinkID": photoRoot, "NameSignatureEmail": "alice@example.test", "SignatureEmail": "alice@example.test",
		"Links": []J{
			{
				"LinkID": p2, "Name": "enc:p2-root", "NodePassphrase": "p3",
				"Hash": "hash:p2-root", "OriginalHash": "hash:p2", "ContentHash": "ch:p2-root",
				"NodePassphraseSignature": "anon-photo-sig",
			},
		},
	})
	iosNoErrorEnvelope(t, anonRes)
	if apiCode := iosRequireInt(t, anonRes, "Code"); apiCode != 1000 && apiCode != 1001 {
		t.Errorf("anonymous transfer-multiple Code = %d, want 1000 or 1001", apiCode)
	}
	got2 := c.photoLinks(pv, p2)[p2]
	if ln := got2["Link"].(J); ln["ParentLinkID"] != photoRoot || ln["NodePassphraseSignature"] != "anon-photo-sig" || ln["SignatureEmail"] != "alice@example.test" {
		t.Errorf("anonymous photo link after transfer: %v", ln)
	}
	if got2["Photo"].(J)["ContentHash"] != "ch:p2-root" {
		t.Errorf("anonymous photo ContentHash = %v, want ch:p2-root", got2["Photo"].(J)["ContentHash"])
	}
}

// TestIOSSharing_TrashBothFamilies checks trashing via both the legacy
// share-scoped Swift endpoint and the SDK volume-scoped endpoint, verifying
// strict MultipleLinkResponse types, absence of Error on 1000, and 2501 for missing links.
// Refs: docs/inventory/apple.md item 9; docs/inventory/apple/writes.md
// (POST /drive/shares/{shareID}/folders/{parentLinkID}/trash_multiple,
// POST /drive/v2/volumes/{volumeID}/trash_multiple); docs/server-behavior.md 9.1-9.5.
func TestIOSSharing_TrashBothFamilies(t *testing.T) {
	c, v, root := setup(t)
	shareID := iosMainShareID(c)
	legacyDir := c.folder(v, root, "legacy-trash")
	sdkDir := c.folder(v, root, "sdk-trash")

	legacyRes := c.ok("POST", "/drive/shares/"+shareID+"/folders/"+root+"/trash_multiple", J{"LinkIDs": []string{legacyDir, "missing-id"}})
	legacyRM := iosCheckMultiResponses(t, legacyRes, []string{legacyDir, "missing-id"})
	if iosRequireInt(t, legacyRM[legacyDir], "Code") != 1000 {
		t.Errorf("legacy trash valid item Code = %v, want 1000", legacyRM[legacyDir]["Code"])
	}
	if iosRequireInt(t, legacyRM["missing-id"], "Code") != 2501 {
		t.Errorf("legacy trash missing item Code = %v, want 2501", legacyRM["missing-id"]["Code"])
	}

	sdkRes := c.ok("POST", "/drive/v2/volumes/"+v+"/trash_multiple", J{"LinkIDs": []string{sdkDir, "missing-id"}})
	sdkRM := iosCheckMultiResponses(t, sdkRes, []string{sdkDir, "missing-id"})
	if iosRequireInt(t, sdkRM[sdkDir], "Code") != 1000 {
		t.Errorf("SDK trash valid item Code = %v, want 1000", sdkRM[sdkDir]["Code"])
	}
	if iosRequireInt(t, sdkRM["missing-id"], "Code") != 2501 {
		t.Errorf("SDK trash missing item Code = %v, want 2501", sdkRM["missing-id"]["Code"])
	}

	if kids := c.children(v, root); len(kids) != 0 {
		t.Errorf("root children after trashing both = %v, want empty", kids)
	}
	for _, raw := range c.links(v, legacyDir, sdkDir) {
		ln := raw.(J)["Link"].(J)
		if iosRequireInt(t, ln, "State") != 2 {
			t.Errorf("trashed link %v State = %v, want 2", ln["LinkID"], ln["State"])
		}
		if iosRequireNumber(t, ln, "TrashTime") <= 0 {
			t.Errorf("trashed link %v TrashTime = %v, want positive number", ln["LinkID"], ln["TrashTime"])
		}
	}
}

// TestIOSSharing_RestoreBothFamilies checks restoring from trash through both
// the legacy share-scoped endpoint and the volume-scoped / SDK endpoint,
// including strict partial-failure responses.
// Refs: docs/inventory/apple/edits-sharing.md (PUT /drive/shares/{shareID}/trash/restore_multiple,
// PUT /drive/v2/volumes/{volumeID}/trash/restore_multiple); docs/inventory/apple.md item 9.
func TestIOSSharing_RestoreBothFamilies(t *testing.T) {
	c, v, root := setup(t)
	shareID := iosMainShareID(c)
	legacyDir := c.folder(v, root, "restore-legacy")
	sdkDir := c.folder(v, root, "restore-sdk")
	activeDir := c.folder(v, root, "still-active")
	c.ok("POST", "/drive/v2/volumes/"+v+"/trash_multiple", J{"LinkIDs": []string{legacyDir, sdkDir}})

	legacyRes := c.ok("PUT", "/drive/shares/"+shareID+"/trash/restore_multiple", J{"LinkIDs": []string{legacyDir, activeDir}})
	legacyRM := iosCheckMultiResponses(t, legacyRes, []string{legacyDir, activeDir})
	if iosRequireInt(t, legacyRM[legacyDir], "Code") != 1000 {
		t.Errorf("legacy restore trashed item Code = %v, want 1000", legacyRM[legacyDir]["Code"])
	}
	if iosRequireInt(t, legacyRM[activeDir], "Code") != 2000 {
		t.Errorf("legacy restore active item Code = %v, want 2000", legacyRM[activeDir]["Code"])
	}

	sdkRes := c.ok("PUT", "/drive/v2/volumes/"+v+"/trash/restore_multiple", J{"LinkIDs": []string{sdkDir, activeDir}})
	sdkRM := iosCheckMultiResponses(t, sdkRes, []string{sdkDir, activeDir})
	if iosRequireInt(t, sdkRM[sdkDir], "Code") != 1000 {
		t.Errorf("SDK restore trashed item Code = %v, want 1000", sdkRM[sdkDir]["Code"])
	}
	if iosRequireInt(t, sdkRM[activeDir], "Code") != 2000 {
		t.Errorf("SDK restore active item Code = %v, want 2000", sdkRM[activeDir]["Code"])
	}

	if kids := c.children(v, root); len(kids) != 3 {
		t.Errorf("root children after restore = %d, want 3", len(kids))
	}
	for _, raw := range c.links(v, legacyDir, sdkDir) {
		ln := raw.(J)["Link"].(J)
		if iosRequireInt(t, ln, "State") != 1 || ln["TrashTime"] != nil {
			t.Errorf("restored link %v: State=%v TrashTime=%v", ln["LinkID"], ln["State"], ln["TrashTime"])
		}
	}
}

// TestIOSSharing_DeleteBothFamilies checks permanent deletion through both
// legacy share-scoped and SDK volume-scoped endpoints, for both trashed items
// and unfinished draft uploads skipping trash.
// Refs: docs/inventory/apple.md item 9; docs/inventory/apple/writes.md
// (POST /drive/shares/{shareID}/trash/delete_multiple,
// POST /drive/v2/volumes/{volumeID}/trash/delete_multiple,
// POST /drive/shares/{shareID}/folders/{folderID}/delete_multiple);
// docs/server-behavior.md 7.8, 9.1-9.3.
func TestIOSSharing_DeleteBothFamilies(t *testing.T) {
	c, v, root := setup(t)
	shareID := iosMainShareID(c)
	active := c.folder(v, root, "keep-active")
	tLegacy := c.folder(v, root, "del-legacy")
	tSDK := c.folder(v, root, "del-sdk")
	c.ok("POST", "/drive/v2/volumes/"+v+"/trash_multiple", J{"LinkIDs": []string{tLegacy, tSDK}})

	// Permanent delete of trashed items: legacy share-scoped and SDK volume-scoped.
	lRes := c.ok("POST", "/drive/shares/"+shareID+"/trash/delete_multiple", J{"LinkIDs": []string{tLegacy, active}})
	lRM := iosCheckMultiResponses(t, lRes, []string{tLegacy, active})
	if iosRequireInt(t, lRM[tLegacy], "Code") != 1000 || iosRequireInt(t, lRM[active], "Code") != 2000 {
		t.Errorf("legacy trash delete_multiple: %v", lRes)
	}
	status, errBody := c.call("GET", "/drive/shares/"+shareID+"/links/"+tLegacy, nil)
	iosRequireError(t, status, errBody, 422, 2501)

	sRes := c.ok("POST", "/drive/v2/volumes/"+v+"/trash/delete_multiple", J{"LinkIDs": []string{tSDK, active}})
	sRM := iosCheckMultiResponses(t, sRes, []string{tSDK, active})
	if iosRequireInt(t, sRM[tSDK], "Code") != 1000 || iosRequireInt(t, sRM[active], "Code") != 2000 {
		t.Errorf("SDK trash delete_multiple: %v", sRes)
	}
	status, errBody = c.call("GET", "/drive/shares/"+shareID+"/links/"+tSDK, nil)
	iosRequireError(t, status, errBody, 422, 2501)

	// Permanent delete of draft uploads skipping trash: legacy folder-scoped and SDK volume-scoped.
	dLegacy, _, _ := c.draftFile(v, root, "draft-legacy")
	dSDK, _, _ := c.draftFile(v, root, "draft-sdk")

	dlRes := c.ok("POST", "/drive/shares/"+shareID+"/folders/"+root+"/delete_multiple", J{"LinkIDs": []string{dLegacy, active}})
	dlRM := iosCheckMultiResponses(t, dlRes, []string{dLegacy, active})
	if iosRequireInt(t, dlRM[dLegacy], "Code") != 1000 || iosRequireInt(t, dlRM[active], "Code") != 2000 {
		t.Errorf("legacy folder delete_multiple: %v", dlRes)
	}
	// Name hash must be freed immediately after draft deletion.
	c.draftFile(v, root, "draft-legacy")

	dsRes := c.ok("POST", "/drive/v2/volumes/"+v+"/delete_multiple", J{"LinkIDs": []string{dSDK, active}})
	dsRM := iosCheckMultiResponses(t, dsRes, []string{dSDK, active})
	if iosRequireInt(t, dsRM[dSDK], "Code") != 1000 || iosRequireInt(t, dsRM[active], "Code") != 2000 {
		t.Errorf("SDK volume delete_multiple: %v", dsRes)
	}
	c.draftFile(v, root, "draft-sdk")
}

// TestIOSSharing_EmptyTrashBothFamilies checks emptying trash through both
// DELETE /drive/shares/{shareID}/trash (strict HTTP 200 with Code 1000) and
// DELETE /drive/volumes/{volumeID}/trash (HTTP 200 with Code 1000 or HTTP 202),
// including emptying an already-empty trash.
// Refs: docs/inventory/apple/edits-sharing.md (DELETE /drive/shares/{shareID}/trash,
// DELETE /drive/volumes/{volumeID}/trash); docs/inventory/apple.md item 9;
// docs/server-behavior.md 9.6.
func TestIOSSharing_EmptyTrashBothFamilies(t *testing.T) {
	c, v, root := setup(t)
	shareID := iosMainShareID(c)

	// Legacy share-scoped empty trash (no 202 workaround on this endpoint).
	a := c.folder(v, root, "empty-legacy")
	c.ok("POST", "/drive/shares/"+shareID+"/folders/"+root+"/trash_multiple", J{"LinkIDs": []string{a}})
	status, res := c.call("DELETE", "/drive/shares/"+shareID+"/trash", nil)
	if status != 200 {
		t.Fatalf("DELETE /drive/shares/%s/trash status = %d, want 200 (body: %v)", shareID, status, res)
	}
	iosRequireCode(t, res, 1000)
	status, errBody := c.call("GET", "/drive/shares/"+shareID+"/links/"+a, nil)
	iosRequireError(t, status, errBody, 422, 2501)
	if tr := iosRequireArray(t, c.ok("GET", "/drive/volumes/"+v+"/trash", nil), "Trash"); len(tr) != 0 {
		t.Errorf("trash after legacy empty = %v, want empty", tr)
	}
	// Emptying an already-empty trash must still succeed.
	iosRequireCode(t, c.ok("DELETE", "/drive/shares/"+shareID+"/trash", nil), 1000)

	// Volume-scoped / SDK empty trash (accepts HTTP 200 with Code 1000 or HTTP 202).
	b := c.folder(v, root, "empty-sdk")
	c.ok("POST", "/drive/v2/volumes/"+v+"/trash_multiple", J{"LinkIDs": []string{b}})
	checkVolEmpty := func(label string) {
		t.Helper()
		st, body := c.call("DELETE", "/drive/volumes/"+v+"/trash", nil)
		switch st {
		case 200:
			iosRequireCode(t, body, 1000)
		case 202:
			// Accepted by iOS EmptyVolumeTrashEndpoint.
		default:
			t.Fatalf("%s: DELETE /drive/volumes/%s/trash status = %d, want 200 or 202 (body: %v)", label, v, st, body)
		}
	}
	checkVolEmpty("populated")
	status, errBody = c.call("GET", "/drive/shares/"+shareID+"/links/"+b, nil)
	iosRequireError(t, status, errBody, 422, 2501)
	if tr := iosRequireArray(t, c.ok("GET", "/drive/volumes/"+v+"/trash", nil), "Trash"); len(tr) != 0 {
		t.Errorf("trash after volume empty = %v, want empty", tr)
	}
	checkVolEmpty("already empty")
}

// TestIOSSharing_DeviceOperationsBothFamilies checks GET /drive/devices strict
// Codable fields (CreationTime JSON number, Type/SyncState ints), renaming a
// device via both legacy DeviceRenamer (omitting Hash and OriginalHash) and SDK
// endpoints (v2 rename and PUT /drive/devices/{deviceID}), and DELETE /drive/devices/{deviceID}.
// Refs: docs/inventory/apple/edits-sharing.md (RenameNodeEndpoint DeviceRenamer,
// DELETE /drive/devices/{deviceID}); docs/inventory/apple.md item 9;
// docs/inventory/apple/reads.md (GET /drive/devices).
func TestIOSSharing_DeviceOperationsBothFamilies(t *testing.T) {
	c, v, _ := setup(t)
	createdRes := c.ok("POST", "/drive/devices", deviceBody(c, 2))
	iosRequireCode(t, createdRes, 1000)
	created := iosRequireObject(t, createdRes, "Device")
	devID := iosRequireNonEmptyString(t, created, "DeviceID")
	devShareID := iosRequireNonEmptyString(t, created, "ShareID")
	devLinkID := iosRequireNonEmptyString(t, created, "LinkID")

	// Verify GET /drive/devices required Swift Codable fields and types.
	listRes := c.ok("GET", "/drive/devices", nil)
	iosRequireCode(t, listRes, 1000)
	devs := iosRequireArray(t, listRes, "Devices")
	if len(devs) != 1 {
		t.Fatalf("Devices len = %d, want 1", len(devs))
	}
	entry := devs[0].(J)
	devObj := iosRequireObject(t, entry, "Device")
	shareObj := iosRequireObject(t, entry, "Share")
	if iosRequireNonEmptyString(t, devObj, "DeviceID") != devID || iosRequireNonEmptyString(t, devObj, "VolumeID") != v {
		t.Errorf("device IDs mismatch: %v", devObj)
	}
	if ct := iosRequireNumber(t, devObj, "CreationTime"); ct <= 0 {
		t.Errorf("Device.CreationTime = %v, want positive JSON number", ct)
	}
	if devObj["ModifyTime"] != nil {
		iosRequireNumber(t, devObj, "ModifyTime")
	}
	if iosRequireInt(t, devObj, "Type") != 2 || iosRequireInt(t, devObj, "SyncState") != 0 {
		t.Errorf("Device Type/SyncState: %v", devObj)
	}
	if iosRequireNonEmptyString(t, shareObj, "ShareID") != devShareID || iosRequireNonEmptyString(t, shareObj, "LinkID") != devLinkID {
		t.Errorf("device Share IDs mismatch: %v", shareObj)
	}
	iosRequireString(t, shareObj, "Name")

	// Legacy Swift DeviceRenamer: PUT /drive/shares/{shareID}/links/{linkID}/rename
	// sends only Name and SignatureAddress (Hash, OriginalHash, MIMEType omitted).
	legacyRename := c.ok("PUT", "/drive/shares/"+devShareID+"/links/"+devLinkID+"/rename", J{
		"Name": "enc:MacBook-Legacy", "SignatureAddress": "alice@example.test",
	})
	iosRequireCode(t, legacyRename, 1000)
	if ln := c.links(v, devLinkID)[0].(J)["Link"].(J); ln["Name"] != "enc:MacBook-Legacy" || ln["NameSignatureEmail"] != "alice@example.test" {
		t.Errorf("device root after legacy DeviceRenamer: %v", ln)
	}

	// SDK device operations: volume-scoped rename and PUT /drive/devices/{deviceID}.
	sdkRename := c.ok("PUT", "/drive/v2/volumes/"+v+"/links/"+devLinkID+"/rename", J{
		"Name": "enc:MacBook-SDK", "NameSignatureEmail": "alice@example.test",
	})
	iosRequireCode(t, sdkRename, 1000)
	if ln := c.links(v, devLinkID)[0].(J)["Link"].(J); ln["Name"] != "enc:MacBook-SDK" {
		t.Errorf("device root after SDK rename: %v", ln)
	}
	upd := c.ok("PUT", "/drive/devices/"+devID, J{
		"Device": J{"SyncState": 1, "LastSyncTime": 1700000000},
		"Share":  J{"Name": ""},
	})
	iosRequireCode(t, upd, 1000)
	afterUpd := iosRequireArray(t, c.ok("GET", "/drive/devices", nil), "Devices")[0].(J)["Device"].(J)
	if iosRequireInt(t, afterUpd, "SyncState") != 1 || iosRequireNumber(t, afterUpd, "LastSyncTime") != 1700000000 {
		t.Errorf("device after SDK PUT: %v", afterUpd)
	}

	// DELETE /drive/devices/{deviceID} with no body.
	delRes := c.ok("DELETE", "/drive/devices/"+devID, nil)
	iosRequireCode(t, delRes, 1000)
	if rem := iosRequireArray(t, c.ok("GET", "/drive/devices", nil), "Devices"); len(rem) != 0 {
		t.Errorf("devices after delete = %v, want empty", rem)
	}
	status, errBody := c.call("GET", "/drive/shares/"+devShareID, nil)
	iosRequireError(t, status, errBody, 422, 2501)
	status, errBody = c.call("DELETE", "/drive/devices/"+devID, nil)
	iosRequireError(t, status, errBody, 422, 2501)
}

// TestIOSSharing_EditAndDeleteShareURL checks PUT /drive/shares/{shareID}/urls/{shareURLID}
// for every required ShareURLMeta field, independent update groups (expiration,
// permissions-only preserving expiration, clearing expiration with null, password group),
// and DELETE /drive/shares/{shareID}/urls/{shareURLID} followed by non-forced share cleanup.
// Refs: docs/inventory/apple/edits-sharing.md (PUT /drive/shares/{shareID}/urls/{shareURLID},
// DELETE /drive/shares/{shareID}/urls/{shareURLID}); docs/inventory/apple/reads.md (ShareURLMeta).
func TestIOSSharing_EditAndDeleteShareURL(t *testing.T) {
	c, v, root := setup(t)
	shared := c.folder(v, root, "public-item")
	shareID := iosCreateShare(t, c, v, shared)
	modID1, salt1, verifier1 := iosSRPVerifier(t, c, "abcdefghijkl")

	createRes := c.ok("POST", "/drive/shares/"+shareID+"/urls", J{
		"CreatorEmail": "alice@example.test", "Permissions": 4, "Flags": 2, "MaxAccesses": 0,
		"UrlPasswordSalt": salt1, "SharePasswordSalt": "c2FsdDE=",
		"SRPVerifier": verifier1, "SRPModulusID": modID1,
		"SharePassphraseKeyPacket": "kp1", "Password": "enc-pw-1",
	})
	iosRequireCode(t, createRes, 1000)
	created := iosRequireObject(t, createRes, "ShareURL")
	iosCheckShareURLMeta(t, created)
	urlID := created["ShareURLID"].(string)
	urlPath := "/drive/shares/" + shareID + "/urls/" + urlID

	// 1. Expiration group only: sets ExpirationTime.
	expRes := c.ok("PUT", urlPath, J{"ExpirationDuration": 3600})
	iosRequireCode(t, expRes, 1000)
	u1 := iosRequireObject(t, expRes, "ShareURL")
	iosCheckShareURLMeta(t, u1)
	expTime := iosRequireNumber(t, u1, "ExpirationTime")
	if expTime <= 0 {
		t.Errorf("ExpirationTime after setting ExpirationDuration = %v, want positive", expTime)
	}

	// 2. Permissions group only (ExpirationDuration omitted): must preserve ExpirationTime.
	permRes := c.ok("PUT", urlPath, J{"Permissions": 6})
	iosRequireCode(t, permRes, 1000)
	u2 := iosRequireObject(t, permRes, "ShareURL")
	iosCheckShareURLMeta(t, u2)
	if iosRequireInt(t, u2, "Permissions") != 6 {
		t.Errorf("Permissions = %v, want 6", u2["Permissions"])
	}
	if u2["ExpirationTime"] == nil {
		t.Errorf("PUT with only Permissions wiped ExpirationTime to nil (want preserved %v)", expTime)
	} else if gotExp := iosRequireNumber(t, u2, "ExpirationTime"); gotExp != expTime {
		t.Errorf("PUT with only Permissions changed ExpirationTime from %v to %v", expTime, gotExp)
	}

	// 3. Expiration group set to null ("never expires"): clears ExpirationTime.
	clearRes := c.ok("PUT", urlPath, J{"ExpirationDuration": nil})
	iosRequireCode(t, clearRes, 1000)
	u3 := iosRequireObject(t, clearRes, "ShareURL")
	iosCheckShareURLMeta(t, u3)
	if u3["ExpirationTime"] != nil {
		t.Errorf("ExpirationTime after ExpirationDuration: null = %v, want nil", u3["ExpirationTime"])
	}

	// 4. Password group only: updates password fields and Flags (3 = newCustomPassword).
	modID2, salt2, verifier2 := iosSRPVerifier(t, c, "custom-password-1234")
	pwRes := c.ok("PUT", urlPath, J{
		"UrlPasswordSalt": salt2, "SharePasswordSalt": "c2FsdDI=",
		"SRPVerifier": verifier2, "SRPModulusID": modID2,
		"Flags": 3, "SharePassphraseKeyPacket": "kp2", "Password": "enc-pw-2",
	})
	iosRequireCode(t, pwRes, 1000)
	u4 := iosRequireObject(t, pwRes, "ShareURL")
	iosCheckShareURLMeta(t, u4)
	if iosRequireInt(t, u4, "Flags") != 3 || u4["SRPVerifier"] != verifier2 || u4["Password"] != "enc-pw-2" ||
		u4["SharePassphraseKeyPacket"] != "kp2" || iosRequireInt(t, u4, "Permissions") != 6 {
		t.Errorf("ShareURL after password group update: %v", u4)
	}

	// 5. Delete public link, then clean up empty share without Force (PublicLinkDeleter flow).
	iosRequireCode(t, c.ok("DELETE", urlPath, nil), 1000)
	iosRequireCode(t, c.ok("DELETE", "/drive/shares/"+shareID, nil), 1000)
}

// TestIOSSharing_UpdateShareEditorsCanShare checks PUT /drive/shares/{shareID}/editors-can-share
// toggling both true and false, persisting as a JSON boolean on GET /drive/shares/{shareID},
// and refusing non-admin members.
// Refs: docs/inventory/apple/edits-sharing.md (PUT /drive/shares/{shareID}/editors-can-share).
func TestIOSSharing_UpdateShareEditorsCanShare(t *testing.T) {
	alice, bob, _, _ := iosThreeUsers(t)
	v, root := alice.bootstrap()
	shared := alice.folder(v, root, "collab")
	shareID := iosCreateShare(t, alice, v, shared)
	inv := iosInviteProton(t, alice, shareID, "bob@example.test", 6)
	bob.ok("POST", "/drive/v2/shares/invitations/"+inv["InvitationID"].(string)+"/accept", J{
		"SessionKeySignature": base64.StdEncoding.EncodeToString([]byte("sks-bob")),
	})

	path := "/drive/shares/" + shareID + "/editors-can-share"
	iosRequireCode(t, alice.ok("PUT", path, J{"Value": true}), 1000)
	sh := alice.ok("GET", "/drive/shares/"+shareID, nil)
	if !iosRequireBool(t, sh, "EditorsCanShare") {
		t.Errorf("EditorsCanShare after setting true = false")
	}

	iosRequireCode(t, alice.ok("PUT", path, J{"Value": false}), 1000)
	sh = alice.ok("GET", "/drive/shares/"+shareID, nil)
	if iosRequireBool(t, sh, "EditorsCanShare") {
		t.Errorf("EditorsCanShare after setting false = true")
	}

	status, res := bob.call("PUT", path, J{"Value": true})
	iosRequireError(t, status, res, 422, 2011)
}

// TestIOSSharing_PutDriveUserSettings checks PUT /drive/me/settings as called by
// iOS PhotosSettingsViewModel (sending B2BPhotosEnabled) and verifies every
// required field and JSON type in Defaults and UserSettings.
// Refs: docs/inventory/apple/edits-sharing.md (PUT /drive/me/settings);
// docs/inventory/apple/reads.md (GET /drive/me/settings).
func TestIOSSharing_PutDriveUserSettings(t *testing.T) {
	c, _, _ := setup(t)

	checkDefaults := func(res J) {
		t.Helper()
		def := iosRequireObject(t, res, "Defaults")
		iosRequireInt(t, def, "RevisionRetentionDays")
		iosRequireBool(t, def, "B2BPhotosEnabled")
		iosRequireBool(t, def, "DocsCommentsNotificationsEnabled")
		iosRequireBool(t, def, "DocsCommentsNotificationsIncludeDocumentName")
		tags := iosRequireArray(t, def, "PhotoTags")
		for i, raw := range tags {
			f, ok := raw.(float64)
			if !ok || math.Trunc(f) != f {
				t.Errorf("Defaults.PhotoTags[%d] = %#v, want JSON integer", i, raw)
			}
		}
	}

	putFalse := c.ok("PUT", "/drive/me/settings", J{"B2BPhotosEnabled": false})
	iosRequireCode(t, putFalse, 1000)
	checkDefaults(putFalse)
	us := iosRequireObject(t, putFalse, "UserSettings")
	if b, ok := us["B2BPhotosEnabled"].(bool); !ok || b {
		t.Errorf("PUT UserSettings.B2BPhotosEnabled = %#v, want bool(false)", us["B2BPhotosEnabled"])
	}

	getRes := c.ok("GET", "/drive/me/settings", nil)
	iosRequireCode(t, getRes, 1000)
	checkDefaults(getRes)
	getUS := iosRequireObject(t, getRes, "UserSettings")
	if b, ok := getUS["B2BPhotosEnabled"].(bool); !ok || b {
		t.Errorf("GET UserSettings.B2BPhotosEnabled after PUT false = %#v, want bool(false)", getUS["B2BPhotosEnabled"])
	}

	putTrue := c.ok("PUT", "/drive/me/settings", J{"B2BPhotosEnabled": true})
	iosRequireCode(t, putTrue, 1000)
	checkDefaults(putTrue)
	usTrue := iosRequireObject(t, putTrue, "UserSettings")
	if b, ok := usTrue["B2BPhotosEnabled"].(bool); !ok || !b {
		t.Errorf("PUT UserSettings.B2BPhotosEnabled = %#v, want bool(true)", usTrue["B2BPhotosEnabled"])
	}
}

// TestIOSSharing_UpdatePhotoXAttr checks PUT /drive/photos/volumes/{volumeID}/links/{linkID}/revisions/{revisionID}/xattr
// strict CodeResponse, persistence on the active revision, and rejection of a changed SignatureEmail.
// Refs: docs/inventory/apple/edits-sharing.md
// (PUT /drive/photos/volumes/{volumeID}/links/{linkID}/revisions/{revisionID}/xattr).
func TestIOSSharing_UpdatePhotoXAttr(t *testing.T) {
	c, _, _, pv, photoRoot := photosSetup(t)
	p := c.photo(pv, photoRoot, "sunset", 1700000000, "", nil)
	revID := c.photoLinks(pv, p)[p]["Photo"].(J)["ActiveRevision"].(J)["RevisionID"].(string)

	path := "/drive/photos/volumes/" + pv + "/links/" + p + "/revisions/" + revID + "/xattr"
	res := c.ok("PUT", path, J{"SignatureEmail": "alice@example.test", "XAttr": "enc-backfill-xattr"})
	iosRequireCode(t, res, 1000)
	if got := c.photoLinks(pv, p)[p]["Photo"].(J)["ActiveRevision"].(J)["XAttr"]; got != "enc-backfill-xattr" {
		t.Errorf("ActiveRevision.XAttr = %v, want enc-backfill-xattr", got)
	}

	status, errBody := c.call("PUT", path, J{"SignatureEmail": "other@example.test", "XAttr": "enc-other"})
	iosRequireError(t, status, errBody, 422, 2001)
}

// TestIOSSharing_DeleteShareForceFlag checks DELETE /drive/shares/{shareID}:
// omitting Force refuses when members, invitations, external invitations or URLs
// remain; Force=1 removes all of them; omitting Force succeeds on an empty share.
// Refs: docs/inventory/apple/edits-sharing.md (DELETE /drive/shares/{shareID});
// docs/server-behavior.md 11.3.
func TestIOSSharing_DeleteShareForceFlag(t *testing.T) {
	alice, bob, carol, _ := iosThreeUsers(t)
	v, root := alice.bootstrap()
	shared := alice.folder(v, root, "stop-share")
	shareID := iosCreateShare(t, alice, v, shared)

	// Populate member, Proton invitation, external invitation, and public URL.
	bobInv := iosInviteProton(t, alice, shareID, "bob@example.test", 4)
	bob.ok("POST", "/drive/v2/shares/invitations/"+bobInv["InvitationID"].(string)+"/accept", J{
		"SessionKeySignature": base64.StdEncoding.EncodeToString([]byte("sks-bob")),
	})
	iosInviteProton(t, alice, shareID, "carol@example.test", 4)
	alice.ok("POST", "/drive/v2/shares/"+shareID+"/external-invitations", J{
		"ExternalInvitation": J{
			"InviterAddressID": iosPrimaryAddressID(alice), "InviteeEmail": "outsider@example.test",
			"Permissions": 4, "ExternalInvitationSignature": "ext-sig",
		},
	})
	modID, salt, verifier := iosSRPVerifier(t, alice, "abcdefghijkl")
	token := alice.ok("POST", "/drive/shares/"+shareID+"/urls", J{
		"CreatorEmail": "alice@example.test", "Permissions": 4, "Flags": 2, "MaxAccesses": 0,
		"UrlPasswordSalt": salt, "SharePasswordSalt": "c2FsdA==", "SRPVerifier": verifier, "SRPModulusID": modID,
		"SharePassphraseKeyPacket": "kp", "Password": "enc-pw",
	})["ShareURL"].(J)["Token"].(string)

	// Non-forced DELETE (no Force query param, as iOS sends for force: false) must refuse.
	status, res := alice.call("DELETE", "/drive/shares/"+shareID, nil)
	iosRequireError(t, status, res, 422, 2000)

	// Forced DELETE (?Force=1, "Stop sharing") must remove everything.
	iosRequireCode(t, alice.ok("DELETE", "/drive/shares/"+shareID+"?Force=1", nil), 1000)
	if got := iosRequireArray(t, bob.ok("GET", "/drive/v2/sharedwithme", nil), "Links"); len(got) != 0 {
		t.Errorf("bob sharedwithme after Force=1 delete = %v, want empty", got)
	}
	if got := iosRequireArray(t, carol.ok("GET", "/drive/v2/shares/invitations", nil), "Invitations"); len(got) != 0 {
		t.Errorf("carol invitations after Force=1 delete = %v, want empty", got)
	}
	status, errBody := alice.as("", "").call("GET", "/drive/urls/"+token+"/info", nil)
	iosRequireError(t, status, errBody, 422, 2501)

	// Non-forced DELETE on an empty share succeeds.
	emptyDir := alice.folder(v, root, "empty-share")
	emptyShareID := iosCreateShare(t, alice, v, emptyDir)
	iosRequireCode(t, alice.ok("DELETE", "/drive/shares/"+emptyShareID, nil), 1000)
}

// TestIOSSharing_ProtonInvitationsCRUD checks creating, listing, updating
// permissions (4, 6, 22), resending and revoking Proton user invitations with
// strict ShareMemberInvitation Codable field types (CreateTime JSON number, integer Permissions).
// Refs: docs/inventory/apple/edits-sharing.md
// (PUT /drive/v2/shares/{shareID}/invitations/{invitationID},
// DELETE /drive/v2/shares/{shareID}/invitations/{invitationID});
// docs/inventory/apple/reads.md (ShareMemberInvitation).
func TestIOSSharing_ProtonInvitationsCRUD(t *testing.T) {
	alice, bob, _, _ := iosThreeUsers(t)
	v, root := alice.bootstrap()
	shared := alice.folder(v, root, "inv-dir")
	shareID := iosCreateShare(t, alice, v, shared)
	sp := "/drive/v2/shares/" + shareID

	inv := iosInviteProton(t, alice, shareID, "bob@example.test", 4)
	invID := inv["InvitationID"].(string)
	if iosRequireInt(t, inv, "Permissions") != 4 {
		t.Errorf("initial Permissions = %v, want 4", inv["Permissions"])
	}

	listRes := alice.ok("GET", sp+"/invitations", nil)
	iosRequireCode(t, listRes, 1000)
	items := iosRequireArray(t, listRes, "Invitations")
	if len(items) != 1 {
		t.Fatalf("share invitations len = %d, want 1", len(items))
	}
	iosCheckInvitation(t, items[0].(J))

	for _, wantPerm := range []int64{6, 22} {
		iosRequireCode(t, alice.ok("PUT", sp+"/invitations/"+invID, J{"Permissions": wantPerm}), 1000)
		listed := iosRequireArray(t, alice.ok("GET", sp+"/invitations", nil), "Invitations")[0].(J)
		iosCheckInvitation(t, listed)
		if got := iosRequireInt(t, listed, "Permissions"); got != wantPerm {
			t.Errorf("listed invitation Permissions = %d, want %d", got, wantPerm)
		}
		det := bob.ok("GET", "/drive/v2/shares/invitations/"+invID, nil)
		if got := iosRequireInt(t, iosRequireObject(t, det, "Invitation"), "Permissions"); got != wantPerm {
			t.Errorf("invitee detail Permissions = %d, want %d", got, wantPerm)
		}
	}

	status, errBody := alice.call("PUT", sp+"/invitations/"+invID, J{"Permissions": 99})
	iosRequireError(t, status, errBody, 422, 2001)

	iosRequireCode(t, alice.ok("POST", sp+"/invitations/"+invID+"/sendemail", nil), 1000)

	// Revoke pending invitation.
	iosRequireCode(t, alice.ok("DELETE", sp+"/invitations/"+invID, nil), 1000)
	if rem := iosRequireArray(t, alice.ok("GET", sp+"/invitations", nil), "Invitations"); len(rem) != 0 {
		t.Errorf("invitations after revoke = %v, want empty", rem)
	}
	status, errBody = bob.call("GET", "/drive/v2/shares/invitations/"+invID, nil)
	iosRequireError(t, status, errBody, 422, 2501)
	status, errBody = alice.call("DELETE", sp+"/invitations/"+invID, nil)
	iosRequireError(t, status, errBody, 422, 2501)
}

// TestIOSSharing_ExternalInvitationsCRUD checks creating, listing, updating
// permissions, resending, state transition (1 pending -> 2 registered), and
// revoking external invitations with strict ExternalInvitation Codable field types.
// Refs: docs/inventory/apple/edits-sharing.md
// (PUT /drive/v2/shares/{shareID}/external-invitations/{invitationID},
// DELETE /drive/v2/shares/{shareID}/external-invitations/{invitationID});
// docs/inventory/apple/reads.md (ExternalInvitation).
func TestIOSSharing_ExternalInvitationsCRUD(t *testing.T) {
	alice, _, _, st := iosThreeUsers(t)
	v, root := alice.bootstrap()
	shared := alice.folder(v, root, "ext-dir")
	shareID := iosCreateShare(t, alice, v, shared)
	ep := "/drive/v2/shares/" + shareID + "/external-invitations"

	createRes := alice.ok("POST", ep, J{
		"ExternalInvitation": J{
			"InviterAddressID": iosPrimaryAddressID(alice), "InviteeEmail": "dave@example.test",
			"Permissions": 4, "ExternalInvitationSignature": "ext-sig-dave",
		},
		"EmailDetails": J{"ItemName": "ext-dir", "Message": "join"},
	})
	iosRequireCode(t, createRes, 1000)
	created := iosRequireObject(t, createRes, "ExternalInvitation")
	iosCheckExternalInvitation(t, created)
	extID := created["ExternalInvitationID"].(string)
	if iosRequireInt(t, created, "State") != 1 || iosRequireInt(t, created, "Permissions") != 4 {
		t.Errorf("created external invitation State/Permissions: %v", created)
	}

	iosRequireCode(t, alice.ok("PUT", ep+"/"+extID, J{"Permissions": 22}), 1000)
	status, errBody := alice.call("PUT", ep+"/"+extID, J{"Permissions": 99})
	iosRequireError(t, status, errBody, 422, 2001)
	iosRequireCode(t, alice.ok("POST", ep+"/"+extID+"/sendemail", nil), 1000)

	// Once the invitee registers, State must transition from 1 to 2 (registered).
	if _, err := account.Create(st, account.Params{
		Name: "dave", Email: "dave@example.test", Password: []byte("password dave"), MaxSpace: 64 << 20,
	}); err != nil {
		t.Fatal(err)
	}
	listRes := alice.ok("GET", ep, nil)
	iosRequireCode(t, listRes, 1000)
	items := iosRequireArray(t, listRes, "ExternalInvitations")
	if len(items) != 1 {
		t.Fatalf("external invitations len = %d, want 1", len(items))
	}
	item := items[0].(J)
	iosCheckExternalInvitation(t, item)
	if iosRequireInt(t, item, "State") != 2 || iosRequireInt(t, item, "Permissions") != 22 {
		t.Errorf("external invitation after signup/update: %v", item)
	}

	iosRequireCode(t, alice.ok("DELETE", ep+"/"+extID, nil), 1000)
	if rem := iosRequireArray(t, alice.ok("GET", ep, nil), "ExternalInvitations"); len(rem) != 0 {
		t.Errorf("external invitations after delete = %v, want empty", rem)
	}
	status, errBody = alice.call("DELETE", ep+"/"+extID, nil)
	iosRequireError(t, status, errBody, 422, 2501)
}

// TestIOSSharing_MembersUpdateRemoveAndLeave checks GET /drive/v2/shares/{shareID}/members
// strict ShareMember fields (CreateTime number, KeyPacketSignature & SessionKeySignature
// required), PUT /drive/v2/shares/{shareID}/members/{memberID}, owner removing a member,
// and a member removing themselves ("leave").
// Refs: docs/inventory/apple/edits-sharing.md
// (PUT /drive/v2/shares/{shareID}/members/{memberID},
// DELETE /drive/v2/shares/{shareID}/members/{memberID});
// docs/inventory/apple/reads.md (ShareMember).
func TestIOSSharing_MembersUpdateRemoveAndLeave(t *testing.T) {
	alice, bob, carol, _ := iosThreeUsers(t)
	v, root := alice.bootstrap()
	shared := alice.folder(v, root, "members-dir")
	shareID := iosCreateShare(t, alice, v, shared)
	sp := "/drive/v2/shares/" + shareID

	bobInv := iosInviteProton(t, alice, shareID, "bob@example.test", 4)
	carolInv := iosInviteProton(t, alice, shareID, "carol@example.test", 4)
	bobSKS := base64.StdEncoding.EncodeToString([]byte("sks-bob"))
	carolSKS := base64.StdEncoding.EncodeToString([]byte("sks-carol"))
	bob.ok("POST", "/drive/v2/shares/invitations/"+bobInv["InvitationID"].(string)+"/accept", J{"SessionKeySignature": bobSKS})
	carol.ok("POST", "/drive/v2/shares/invitations/"+carolInv["InvitationID"].(string)+"/accept", J{"SessionKeySignature": carolSKS})

	listRes := alice.ok("GET", sp+"/members", nil)
	iosRequireCode(t, listRes, 1000)
	members := iosRequireArray(t, listRes, "Members")
	if len(members) != 2 {
		t.Fatalf("members len = %d, want 2", len(members))
	}
	byEmail := map[string]J{}
	for _, raw := range members {
		m := raw.(J)
		iosCheckShareMember(t, m)
		byEmail[m["Email"].(string)] = m
	}
	bobM := byEmail["bob@example.test"]
	carolM := byEmail["carol@example.test"]
	if bobM == nil || carolM == nil {
		t.Fatalf("missing expected members: %v", byEmail)
	}
	bobID := bobM["MemberID"].(string)
	carolID := carolM["MemberID"].(string)
	origKP := bobM["KeyPacket"].(string)
	origKPSig := bobM["KeyPacketSignature"].(string)

	// Update bob's permissions (4 -> 6 -> 22); crypto fields must remain unchanged.
	for _, wantPerm := range []int64{6, 22} {
		iosRequireCode(t, alice.ok("PUT", sp+"/members/"+bobID, J{"Permissions": wantPerm}), 1000)
		var updated J
		for _, raw := range iosRequireArray(t, alice.ok("GET", sp+"/members", nil), "Members") {
			if m := raw.(J); m["MemberID"] == bobID {
				updated = m
			}
		}
		if updated == nil {
			t.Fatalf("bob disappeared after permission update")
		}
		iosCheckShareMember(t, updated)
		if iosRequireInt(t, updated, "Permissions") != wantPerm ||
			updated["KeyPacket"] != origKP || updated["KeyPacketSignature"] != origKPSig || updated["SessionKeySignature"] != bobSKS {
			t.Errorf("bob member after perm=%d: %v", wantPerm, updated)
		}
	}

	// Viewer carol cannot remove another member.
	status, errBody := carol.call("DELETE", sp+"/members/"+bobID, nil)
	iosRequireError(t, status, errBody, 422, 2011)

	// Owner removes bob.
	iosRequireCode(t, alice.ok("DELETE", sp+"/members/"+bobID, nil), 1000)
	if got := iosRequireArray(t, bob.ok("GET", "/drive/v2/sharedwithme", nil), "Links"); len(got) != 0 {
		t.Errorf("bob sharedwithme after removal = %v, want empty", got)
	}

	// Carol removes herself ("leave" flow).
	iosRequireCode(t, carol.ok("DELETE", sp+"/members/"+carolID, nil), 1000)
	if rem := iosRequireArray(t, alice.ok("GET", sp+"/members", nil), "Members"); len(rem) != 0 {
		t.Errorf("members after carol left = %v, want empty", rem)
	}
	if got := iosRequireArray(t, carol.ok("GET", "/drive/v2/sharedwithme", nil), "Links"); len(got) != 0 {
		t.Errorf("carol sharedwithme after leaving = %v, want empty", got)
	}
	status, errBody = carol.call("POST", "/drive/v2/volumes/"+v+"/links", J{"LinkIDs": []string{shared}})
	iosRequireError(t, status, errBody, 422, 2501)
}

// TestIOSSharing_ListUserInvitations checks GET /drive/v2/shares/invitations
// strict ListUserInvitationsResponse fields (More as JSON bool, required
// VolumeID/ShareID/InvitationID strings), ShareTargetTypes[] filtering, and
// PageSize/AnchorID pagination.
// Refs: docs/inventory/apple/edits-sharing.md (GET /drive/v2/shares/invitations);
// docs/server-behavior.md 6.1.
func TestIOSSharing_ListUserInvitations(t *testing.T) {
	alice, bob, _, _ := iosThreeUsers(t)
	v, root := alice.bootstrap()
	dirID := alice.folder(v, root, "shared-dir")
	fileID, _, _ := alice.smallFile(v, root, "shared.txt")
	dirShare := iosCreateShare(t, alice, v, dirID)
	fileShare := iosCreateShare(t, alice, v, fileID)
	invDir := iosInviteProton(t, alice, dirShare, "bob@example.test", 4)["InvitationID"].(string)
	invFile := iosInviteProton(t, alice, fileShare, "bob@example.test", 6)["InvitationID"].(string)

	// Default iOS query: ShareTargetTypes[] = 0,1,2,5,4.
	allRes := bob.ok("GET", "/drive/v2/shares/invitations?ShareTargetTypes[]=0&ShareTargetTypes[]=1&ShareTargetTypes[]=2&ShareTargetTypes[]=5&ShareTargetTypes[]=4", nil)
	iosRequireCode(t, allRes, 1000)
	allInvs := iosRequireArray(t, allRes, "Invitations")
	if len(allInvs) != 2 {
		t.Fatalf("all invitations len = %d, want 2: %v", len(allInvs), allInvs)
	}
	seen := map[string]bool{}
	for i, raw := range allInvs {
		item := raw.(J)
		if iosRequireNonEmptyString(t, item, "VolumeID") != v {
			t.Errorf("Invitations[%d].VolumeID = %v, want %q", i, item["VolumeID"], v)
		}
		iosRequireNonEmptyString(t, item, "ShareID")
		seen[iosRequireNonEmptyString(t, item, "InvitationID")] = true
	}
	if !seen[invDir] || !seen[invFile] {
		t.Errorf("missing expected invitations in %v (want %s and %s)", seen, invDir, invFile)
	}
	if iosRequireBool(t, allRes, "More") {
		t.Errorf("all invitations More = true, want false")
	}
	if allRes["AnchorID"] != nil {
		t.Errorf("AnchorID with More=false = %v, want nil", allRes["AnchorID"])
	}

	// Albums-only query (ShareTargetTypes[]=3) must exclude folder and file invitations.
	albumRes := bob.ok("GET", "/drive/v2/shares/invitations?ShareTargetTypes[]=3", nil)
	iosRequireCode(t, albumRes, 1000)
	if albumInvs := iosRequireArray(t, albumRes, "Invitations"); len(albumInvs) != 0 {
		t.Errorf("ShareTargetTypes[]=3 returned %d non-album invitations: %v", len(albumInvs), albumInvs)
	}
	if iosRequireBool(t, albumRes, "More") {
		t.Errorf("ShareTargetTypes[]=3 More = true, want false")
	}

	// Folder-only query (ShareTargetTypes[]=1) must return only the folder invitation.
	dirRes := bob.ok("GET", "/drive/v2/shares/invitations?ShareTargetTypes[]=1", nil)
	iosRequireCode(t, dirRes, 1000)
	if dirInvs := iosRequireArray(t, dirRes, "Invitations"); len(dirInvs) != 1 || dirInvs[0].(J)["InvitationID"] != invDir {
		t.Errorf("ShareTargetTypes[]=1 returned %v, want only %s", dirInvs, invDir)
	}

	// PageSize=1 must paginate with More=true and a non-empty AnchorID, ending with More=false and AnchorID=nil.
	p1 := bob.ok("GET", "/drive/v2/shares/invitations?ShareTargetTypes[]=1&ShareTargetTypes[]=2&PageSize=1", nil)
	iosRequireCode(t, p1, 1000)
	p1Invs := iosRequireArray(t, p1, "Invitations")
	p1More := iosRequireBool(t, p1, "More")
	if len(p1Invs) != 1 || !p1More {
		t.Errorf("PageSize=1 page 1: len=%d More=%v, want len=1 More=true", len(p1Invs), p1More)
		return
	}
	anchor := iosRequireNonEmptyString(t, p1, "AnchorID")
	firstID := p1Invs[0].(J)["InvitationID"].(string)

	p2 := bob.ok("GET", "/drive/v2/shares/invitations?ShareTargetTypes[]=1&ShareTargetTypes[]=2&PageSize=1&AnchorID="+anchor, nil)
	iosRequireCode(t, p2, 1000)
	p2Invs := iosRequireArray(t, p2, "Invitations")
	if len(p2Invs) != 1 || p2Invs[0].(J)["InvitationID"] == firstID {
		t.Errorf("PageSize=1 page 2 = %v, want the other invitation (not %s)", p2Invs, firstID)
	}
	if iosRequireBool(t, p2, "More") || p2["AnchorID"] != nil {
		t.Errorf("PageSize=1 final page: More=%v AnchorID=%v, want false / nil", p2["More"], p2["AnchorID"])
	}
}

// TestIOSSharing_GetInvitationAndAcceptReject checks GET /drive/v2/shares/invitations/{invitationID}
// strict ReturnInvitationInformationResponse fields (for both folder and file),
// POST .../accept (requiring SessionKeySignature), and POST .../reject (empty POST body).
// Refs: docs/inventory/apple/edits-sharing.md
// (GET /drive/v2/shares/invitations/{invitationID},
// POST /drive/v2/shares/invitations/{invitationID}/accept,
// POST /drive/v2/shares/invitations/{invitationID}/reject).
func TestIOSSharing_GetInvitationAndAcceptReject(t *testing.T) {
	alice, bob, carol, _ := iosThreeUsers(t)
	v, root := alice.bootstrap()
	dirID := alice.folder(v, root, "inv-dir")
	fileID, _, _ := alice.smallFile(v, root, "inv-file.txt")
	dirShare := iosCreateShare(t, alice, v, dirID)
	fileShare := iosCreateShare(t, alice, v, fileID)

	bobDirInv := iosInviteProton(t, alice, dirShare, "bob@example.test", 6)["InvitationID"].(string)
	bobFileInv := iosInviteProton(t, alice, fileShare, "bob@example.test", 4)["InvitationID"].(string)
	carolInv := iosInviteProton(t, alice, dirShare, "carol@example.test", 4)["InvitationID"].(string)

	// Folder invitation details.
	dirDet := bob.ok("GET", "/drive/v2/shares/invitations/"+bobDirInv, nil)
	iosRequireCode(t, dirDet, 1000)
	iosCheckInvitation(t, iosRequireObject(t, dirDet, "Invitation"))
	dirSh := iosRequireObject(t, dirDet, "Share")
	if iosRequireNonEmptyString(t, dirSh, "ShareID") != dirShare || iosRequireNonEmptyString(t, dirSh, "VolumeID") != v ||
		iosRequireNonEmptyString(t, dirSh, "CreatorEmail") != "alice@example.test" {
		t.Errorf("folder invitation Share mismatch: %v", dirSh)
	}
	iosRequireNonEmptyString(t, dirSh, "Passphrase")
	iosRequireNonEmptyString(t, dirSh, "ShareKey")
	dirLn := iosRequireObject(t, dirDet, "Link")
	if iosRequireInt(t, dirLn, "Type") != 1 || iosRequireNonEmptyString(t, dirLn, "LinkID") != dirID {
		t.Errorf("folder invitation Link mismatch: %v", dirLn)
	}
	iosRequireNonEmptyString(t, dirLn, "Name")
	if dirLn["MIMEType"] != nil {
		iosRequireString(t, dirLn, "MIMEType")
	}

	// File invitation details: wire key MIMEType must be present as a string.
	fileDet := bob.ok("GET", "/drive/v2/shares/invitations/"+bobFileInv, nil)
	iosRequireCode(t, fileDet, 1000)
	iosCheckInvitation(t, iosRequireObject(t, fileDet, "Invitation"))
	fileLn := iosRequireObject(t, fileDet, "Link")
	if iosRequireInt(t, fileLn, "Type") != 2 || iosRequireNonEmptyString(t, fileLn, "LinkID") != fileID {
		t.Errorf("file invitation Link mismatch: %v", fileLn)
	}
	iosRequireNonEmptyString(t, fileLn, "Name")
	if mime := iosRequireNonEmptyString(t, fileLn, "MIMEType"); mime != "text/plain" {
		t.Errorf("file invitation Link.MIMEType = %q, want text/plain", mime)
	}

	// Another user cannot read bob's invitation.
	status, errBody := carol.call("GET", "/drive/v2/shares/invitations/"+bobDirInv, nil)
	iosRequireError(t, status, errBody, 422, 2501)

	// Accept requires non-empty SessionKeySignature.
	status, errBody = bob.call("POST", "/drive/v2/shares/invitations/"+bobDirInv+"/accept", J{"SessionKeySignature": ""})
	iosRequireError(t, status, errBody, 422, 2001)

	acceptRes := bob.ok("POST", "/drive/v2/shares/invitations/"+bobDirInv+"/accept", J{
		"SessionKeySignature": base64.StdEncoding.EncodeToString([]byte("sks-bob-dir")),
	})
	iosRequireCode(t, acceptRes, 1000)
	// Accepting twice must fail with 2501; accepted invitation must leave the pending list.
	status, errBody = bob.call("POST", "/drive/v2/shares/invitations/"+bobDirInv+"/accept", J{"SessionKeySignature": "sks"})
	iosRequireError(t, status, errBody, 422, 2501)
	if rem := iosRequireArray(t, bob.ok("GET", "/drive/v2/shares/invitations", nil), "Invitations"); len(rem) != 1 || rem[0].(J)["InvitationID"] != bobFileInv {
		t.Errorf("bob pending invitations after accept = %v, want only %s", rem, bobFileInv)
	}

	// Reject sends an empty POST body (no httpBody set in RejectInvitationEndpoint).
	rejectRes := carol.ok("POST", "/drive/v2/shares/invitations/"+carolInv+"/reject", nil)
	iosRequireCode(t, rejectRes, 1000)
	status, errBody = carol.call("POST", "/drive/v2/shares/invitations/"+carolInv+"/reject", nil)
	iosRequireError(t, status, errBody, 422, 2501)
	if rem := iosRequireArray(t, carol.ok("GET", "/drive/v2/shares/invitations", nil), "Invitations"); len(rem) != 0 {
		t.Errorf("carol invitations after reject = %v, want empty", rem)
	}
	if swm := iosRequireArray(t, carol.ok("GET", "/drive/v2/sharedwithme", nil), "Links"); len(swm) != 0 {
		t.Errorf("carol sharedwithme after reject = %v, want empty", swm)
	}
}

// TestIOSSharing_SharedByMeAndSharedWithMe checks GET /drive/v2/volumes/{volumeID}/shares
// and GET /drive/v2/sharedwithme strict response shapes (Links array, More JSON
// bool, AnchorID nil when More is false, required entry strings), pending vs
// accepted visibility, trash/restore visibility, and owner-only enforcement.
// Refs: docs/inventory/apple/edits-sharing.md
// (GET /drive/v2/volumes/{volumeID}/shares, GET /drive/v2/sharedwithme);
// docs/server-behavior.md 6.1.
func TestIOSSharing_SharedByMeAndSharedWithMe(t *testing.T) {
	alice, bob, _, _ := iosThreeUsers(t)
	v, root := alice.bootstrap()
	mainShare := iosMainShareID(alice)

	// Empty state: Links must be JSON array [], More must be JSON bool false, AnchorID nil.
	emptyByMe := alice.ok("GET", "/drive/v2/volumes/"+v+"/shares", nil)
	iosRequireCode(t, emptyByMe, 1000)
	if len(iosRequireArray(t, emptyByMe, "Links")) != 0 || iosRequireBool(t, emptyByMe, "More") || emptyByMe["AnchorID"] != nil {
		t.Errorf("empty sharedByMe: %v", emptyByMe)
	}
	emptyWithMe := bob.ok("GET", "/drive/v2/sharedwithme", nil)
	iosRequireCode(t, emptyWithMe, 1000)
	if len(iosRequireArray(t, emptyWithMe, "Links")) != 0 || iosRequireBool(t, emptyWithMe, "More") || emptyWithMe["AnchorID"] != nil {
		t.Errorf("empty sharedWithMe: %v", emptyWithMe)
	}

	dirID := alice.folder(v, root, "shared-dir")
	fileID, _, _ := alice.smallFile(v, root, "shared-file.txt")
	dirShare := iosCreateShare(t, alice, v, dirID)
	fileShare := iosCreateShare(t, alice, v, fileID)
	inv1 := iosInviteProton(t, alice, dirShare, "bob@example.test", 4)["InvitationID"].(string)
	inv2 := iosInviteProton(t, alice, fileShare, "bob@example.test", 6)["InvitationID"].(string)

	// Pending invitations show in shared-by-me, not yet in shared-with-me.
	byMe := alice.ok("GET", "/drive/v2/volumes/"+v+"/shares", nil)
	iosRequireCode(t, byMe, 1000)
	byMeLinks := iosRequireArray(t, byMe, "Links")
	if len(byMeLinks) != 2 || iosRequireBool(t, byMe, "More") || byMe["AnchorID"] != nil {
		t.Fatalf("sharedByMe: %v", byMe)
	}
	for i, raw := range byMeLinks {
		item := raw.(J)
		if iosRequireNonEmptyString(t, item, "ContextShareID") != mainShare {
			t.Errorf("sharedByMe[%d].ContextShareID = %v, want %q", i, item["ContextShareID"], mainShare)
		}
		iosRequireNonEmptyString(t, item, "ShareID")
		iosRequireNonEmptyString(t, item, "LinkID")
	}
	if len(iosRequireArray(t, bob.ok("GET", "/drive/v2/sharedwithme", nil), "Links")) != 0 {
		t.Errorf("pending invitation leaked into sharedwithme")
	}

	// After bob accepts both, both appear in sharedwithme.
	sks := base64.StdEncoding.EncodeToString([]byte("sks-bob"))
	bob.ok("POST", "/drive/v2/shares/invitations/"+inv1+"/accept", J{"SessionKeySignature": sks})
	bob.ok("POST", "/drive/v2/shares/invitations/"+inv2+"/accept", J{"SessionKeySignature": sks})

	withMe := bob.ok("GET", "/drive/v2/sharedwithme", nil)
	iosRequireCode(t, withMe, 1000)
	withMeLinks := iosRequireArray(t, withMe, "Links")
	if len(withMeLinks) != 2 || iosRequireBool(t, withMe, "More") || withMe["AnchorID"] != nil {
		t.Fatalf("sharedWithMe: %v", withMe)
	}
	seenLinks := map[string]string{}
	for i, raw := range withMeLinks {
		item := raw.(J)
		if iosRequireNonEmptyString(t, item, "VolumeID") != v {
			t.Errorf("sharedWithMe[%d].VolumeID = %v, want %q", i, item["VolumeID"], v)
		}
		seenLinks[iosRequireNonEmptyString(t, item, "LinkID")] = iosRequireNonEmptyString(t, item, "ShareID")
	}
	if seenLinks[dirID] != dirShare || seenLinks[fileID] != fileShare {
		t.Errorf("sharedWithMe entries = %v, want %s->%s and %s->%s", seenLinks, dirID, dirShare, fileID, fileShare)
	}

	// Trashing a shared link hides it from both listings; restoring brings it back.
	alice.ok("POST", "/drive/v2/volumes/"+v+"/trash_multiple", J{"LinkIDs": []string{fileID}})
	if len(iosRequireArray(t, alice.ok("GET", "/drive/v2/volumes/"+v+"/shares", nil), "Links")) != 1 {
		t.Errorf("trashed shared link remained in sharedByMe")
	}
	if len(iosRequireArray(t, bob.ok("GET", "/drive/v2/sharedwithme", nil), "Links")) != 1 {
		t.Errorf("trashed shared link remained in sharedWithMe")
	}
	alice.ok("PUT", "/drive/v2/volumes/"+v+"/trash/restore_multiple", J{"LinkIDs": []string{fileID}})
	if len(iosRequireArray(t, alice.ok("GET", "/drive/v2/volumes/"+v+"/shares", nil), "Links")) != 2 ||
		len(iosRequireArray(t, bob.ok("GET", "/drive/v2/sharedwithme", nil), "Links")) != 2 {
		t.Errorf("restored shared link did not reappear in both listings")
	}

	// Non-owner cannot list owner's shared-by-me shares.
	status, errBody := bob.call("GET", "/drive/v2/volumes/"+v+"/shares", nil)
	iosRequireError(t, status, errBody, 422, 2011)
}

// TestIOSSharing_LegacyAndSDKRevisionsCommitDelete checks committing and
// deleting revisions through both legacy share-scoped routes (UpdateRevisionParameters
// without ChecksumVerified or BlockList) and SDK volume-scoped routes, including
// 2511 on repeated commit and refusal to delete the active revision.
// Refs: docs/inventory/apple/edits-sharing.md
// (PUT /drive/shares/{shareID}/files/{linkID}/revisions/{revisionID},
// DELETE /drive/shares/{shareID}/files/{linkID}/revisions/{revisionID});
// docs/server-behavior.md 2.9, 8.10.
func TestIOSSharing_LegacyAndSDKRevisionsCommitDelete(t *testing.T) {
	c, v, root := setup(t)
	shareID := iosMainShareID(c)
	sp := "/drive/shares/" + shareID
	vp := "/drive/v2/volumes/" + v

	linkID, rev1, _ := c.draftFile(v, root, "revisions.bin")

	// Legacy share-scoped commit: no block list, no ChecksumVerified.
	legacyCommit := c.ok("PUT", sp+"/files/"+linkID+"/revisions/"+rev1, J{
		"ManifestSignature": "sig-1", "SignatureAddress": "alice@example.test", "XAttr": "xattr-1",
	})
	iosRequireCode(t, legacyCommit, 1000)

	// Repeated commit on a non-draft revision must return 422 / 2511.
	status, errBody := c.call("PUT", sp+"/files/"+linkID+"/revisions/"+rev1, J{
		"ManifestSignature": "sig-1", "SignatureAddress": "alice@example.test",
	})
	iosRequireError(t, status, errBody, 422, 2511)

	// SDK volume-scoped commit of a second revision (with ChecksumVerified: true).
	rev2 := c.ok("POST", vp+"/files/"+linkID+"/revisions", J{"CurrentRevisionID": rev1, "ClientUID": "ios-1"})["Revision"].(J)["ID"].(string)
	sdkCommit := c.ok("PUT", vp+"/files/"+linkID+"/revisions/"+rev2, J{
		"ManifestSignature": "sig-2", "SignatureAddress": "alice@example.test",
		"ChecksumVerified": true, "XAttr": "xattr-2",
	})
	iosRequireCode(t, sdkCommit, 1000)
	if active := c.links(v, linkID)[0].(J)["File"].(J)["ActiveRevision"].(J); active["RevisionID"] != rev2 || active["XAttr"] != "xattr-2" {
		t.Errorf("active revision after SDK commit: %v", active)
	}

	// Delete obsolete rev1 via legacy share-scoped DELETE.
	iosRequireCode(t, c.ok("DELETE", sp+"/files/"+linkID+"/revisions/"+rev1, nil), 1000)

	// Abandon draft rev3 via SDK volume-scoped DELETE.
	rev3 := c.ok("POST", vp+"/files/"+linkID+"/revisions", J{"CurrentRevisionID": rev2, "ClientUID": "ios-1"})["Revision"].(J)["ID"].(string)
	iosRequireCode(t, c.ok("DELETE", vp+"/files/"+linkID+"/revisions/"+rev3, nil), 1000)

	// Deleting the active revision must fail on both families.
	for _, p := range []string{sp + "/files/" + linkID + "/revisions/" + rev2, vp + "/files/" + linkID + "/revisions/" + rev2} {
		status, errBody = c.call("DELETE", p, nil)
		iosRequireError(t, status, errBody, 422, 2000)
	}
}
