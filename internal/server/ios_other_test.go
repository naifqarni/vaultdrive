package server_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ProtonMail/go-srp"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

type iooResp struct {
	status int
	header http.Header
	body   J
	raw    []byte
}

// iooDefaultHeaders returns the headers ProtonCore and PDClient attach on iOS
// requests (docs/inventory/apple/transport-crypto.md "Default headers and
// request conventions", docs/inventory/apple/other.md "Transport facts").
func iooDefaultHeaders() map[string]string {
	return map[string]string{
		"Accept":               "application/vnd.protonmail.v1+json",
		"x-pm-appversion":      "ios-drive@3.1.0+1",
		"x-pm-locale":          "en_US",
		"User-Agent":           "ProtonDrive/3 (iOS 18.0; iPhone)",
		"x-pm-client-features": "Drive.DriveiOSPaymentsV2",
	}
}

// iooCheckNoUpgradeHeaders enforces apple.md item 7 and transport-crypto.md:
// the server must never send x-pm-drive-requirements or
// x-pm-drive-platform-requirements.
func iooCheckNoUpgradeHeaders(t testing.TB, where string, hdr http.Header) {
	t.Helper()
	for _, name := range []string{"x-pm-drive-requirements", "x-pm-drive-platform-requirements"} {
		if vals := hdr.Values(name); len(vals) > 0 {
			t.Errorf("%s: forbidden upgrade header %s sent: %v", where, name, vals)
		}
	}
}

// iooCheckDateHeader verifies the Date header that ProtonCore parses into the
// OpenPGP clock on every response (transport-crypto.md "Default headers").
func iooCheckDateHeader(t testing.TB, where string, hdr http.Header) {
	t.Helper()
	raw := hdr.Get("Date")
	if raw == "" {
		t.Errorf("%s: missing Date response header", where)
		return
	}
	parsed, err := time.Parse(http.TimeFormat, raw)
	if err != nil {
		t.Errorf("%s: invalid Date header %q: %v", where, raw, err)
		return
	}
	diff := time.Since(parsed)
	if diff < -2*time.Minute || diff > 2*time.Minute {
		t.Errorf("%s: Date header %q skews from UTC now by %v", where, raw, diff)
	}
}

// iooDo sends an HTTP request with iOS default headers, optional session auth,
// and optional JSON body, returning the status, headers, raw body and decoded
// JSON map. It checks every response for forbidden upgrade headers.
func iooDo(t testing.TB, c *client, method, path string, body any, extra map[string]string) iooResp {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.base+path, rd)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range iooDefaultHeaders() {
		req.Header.Set(k, v)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json;charset=utf-8")
	}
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
	iooCheckNoUpgradeHeaders(t, method+" "+path, resp.Header)
	out := J{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil || out == nil {
			out = J{}
		}
	}
	return iooResp{status: resp.StatusCode, header: resp.Header, body: out, raw: raw}
}

// iooCheckSuccessEnvelope verifies apple.md item 7 and transport-crypto.md:
// HTTP 200, JSON Content-Type, valid Date, Code 1000/1001 (or wantCode if
// non-zero), and no Error / ErrorDescription fields on success.
func iooCheckSuccessEnvelope(t testing.TB, where string, r iooResp, wantCode int64) {
	t.Helper()
	if r.status != http.StatusOK {
		t.Fatalf("%s: HTTP status = %d, want 200 (body: %s)", where, r.status, r.raw)
	}
	if ct := r.header.Get("Content-Type"); ct != "application/json" {
		t.Errorf("%s: Content-Type = %q, want %q", where, ct, "application/json")
	}
	iooCheckDateHeader(t, where, r.header)
	gotCode := iooInt(t, r.body, "Code", where)
	if wantCode != 0 {
		if gotCode != wantCode {
			t.Fatalf("%s: Code = %d, want %d (body: %s)", where, gotCode, wantCode, r.raw)
		}
	} else if gotCode != 1000 && gotCode != 1001 {
		t.Fatalf("%s: Code = %d, want 1000 or 1001 (body: %s)", where, gotCode, r.raw)
	}
	if _, hasErr := r.body["Error"]; hasErr {
		t.Errorf("%s: 200 success body must not carry Error (body: %s)", where, r.raw)
	}
	if _, hasDesc := r.body["ErrorDescription"]; hasDesc {
		t.Errorf("%s: 200 success body must not carry ErrorDescription (body: %s)", where, r.raw)
	}
}

// iooOK performs iooDo and asserts the iOS success envelope rules.
func iooOK(t testing.TB, c *client, method, path string, body any, extra map[string]string) iooResp {
	t.Helper()
	r := iooDo(t, c, method, path, body, extra)
	iooCheckSuccessEnvelope(t, method+" "+path, r, 0)
	return r
}

// iooCheckErrorEnvelope verifies that a failed response uses a non-2xx status,
// JSON envelope {Code, Error}, valid Date, and never sends force-upgrade or
// human-verification / locked-scope control codes on ordinary iOS calls.
func iooCheckErrorEnvelope(t testing.TB, where string, r iooResp) int64 {
	t.Helper()
	if r.status >= 200 && r.status < 300 {
		t.Errorf("%s: expected non-2xx error status, got %d (body: %s)", where, r.status, r.raw)
	}
	if ct := r.header.Get("Content-Type"); ct != "application/json" {
		t.Errorf("%s: error Content-Type = %q, want %q", where, ct, "application/json")
	}
	iooCheckDateHeader(t, where, r.header)
	errCode := iooInt(t, r.body, "Code", where)
	iooNonEmptyStr(t, r.body, "Error", where)
	for _, forbidden := range []int64{5003, 5005, 9001, 9101} {
		if errCode == forbidden {
			t.Errorf("%s: returned forbidden control code %d on ordinary iOS call (body: %s)", where, errCode, r.raw)
		}
	}
	return errCode
}

func iooRequireKey(t testing.TB, obj J, key, where string) (any, bool) {
	t.Helper()
	if obj == nil {
		t.Errorf("%s: parent object is nil when reading %q", where, key)
		return nil, false
	}
	v, ok := obj[key]
	if !ok || v == nil {
		t.Errorf("%s: required field %q missing or null (object: %v)", where, key, obj)
		return nil, false
	}
	return v, true
}

func iooStr(t testing.TB, obj J, key, where string) string {
	t.Helper()
	v, ok := iooRequireKey(t, obj, key, where)
	if !ok {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		t.Errorf("%s.%s: want JSON string, got %T (%v)", where, key, v, v)
		return ""
	}
	return s
}

func iooNonEmptyStr(t testing.TB, obj J, key, where string) string {
	t.Helper()
	s := iooStr(t, obj, key, where)
	if s == "" {
		t.Errorf("%s.%s: want non-empty string", where, key)
	}
	return s
}

func iooOptStr(t testing.TB, obj J, key, where string) {
	t.Helper()
	if obj == nil {
		return
	}
	v, ok := obj[key]
	if !ok || v == nil {
		return
	}
	if _, ok := v.(string); !ok {
		t.Errorf("%s.%s: optional field must be string or null, got %T (%v)", where, key, v, v)
	}
}

func iooNum(t testing.TB, obj J, key, where string) float64 {
	t.Helper()
	v, ok := iooRequireKey(t, obj, key, where)
	if !ok {
		return 0
	}
	n, ok := v.(float64)
	if !ok {
		t.Errorf("%s.%s: want JSON number, got %T (%v)", where, key, v, v)
		return 0
	}
	return n
}

func iooInt(t testing.TB, obj J, key, where string) int64 {
	t.Helper()
	v, ok := iooRequireKey(t, obj, key, where)
	if !ok {
		return 0
	}
	n, ok := v.(float64)
	if !ok || math.Trunc(n) != n {
		t.Errorf("%s.%s: want JSON integer, got %T (%v)", where, key, v, v)
		return 0
	}
	return int64(n)
}

func iooIntIn(t testing.TB, obj J, key, where string, lo, hi int64) int64 {
	t.Helper()
	n := iooInt(t, obj, key, where)
	if n < lo || n > hi {
		t.Errorf("%s.%s: integer %d outside allowed enum range [%d..%d]", where, key, n, lo, hi)
	}
	return n
}

func iooBool(t testing.TB, obj J, key, where string) bool {
	t.Helper()
	v, ok := iooRequireKey(t, obj, key, where)
	if !ok {
		return false
	}
	b, ok := v.(bool)
	if !ok {
		t.Errorf("%s.%s: want JSON bool, got %T (%v)", where, key, v, v)
		return false
	}
	return b
}

func iooObj(t testing.TB, obj J, key, where string) J {
	t.Helper()
	v, ok := iooRequireKey(t, obj, key, where)
	if !ok {
		return nil
	}
	m, ok := v.(J)
	if !ok {
		t.Errorf("%s.%s: want JSON object, got %T (%v)", where, key, v, v)
		return nil
	}
	return m
}

func iooArr(t testing.TB, obj J, key, where string) []any {
	t.Helper()
	v, ok := iooRequireKey(t, obj, key, where)
	if !ok {
		return nil
	}
	a, ok := v.([]any)
	if !ok {
		t.Errorf("%s.%s: want JSON array, got %T (%v)", where, key, v, v)
		return nil
	}
	return a
}

func iooStrArr(t testing.TB, obj J, key, where string) []string {
	t.Helper()
	arr := iooArr(t, obj, key, where)
	out := make([]string, 0, len(arr))
	for i, item := range arr {
		s, ok := item.(string)
		if !ok {
			t.Errorf("%s.%s[%d]: want JSON string, got %T (%v)", where, key, i, item, item)
			continue
		}
		out = append(out, s)
	}
	return out
}

// iooCheckLink validates every required field of PDClient's iOS Link model
// (docs/inventory/apple/reads.md "Shared models: Link, RevisionShort").
func iooCheckLink(t testing.TB, link J, wantVolID string, wantType, wantState int64, where string) {
	t.Helper()
	if link == nil {
		t.Errorf("%s: Link is nil", where)
		return
	}
	if volID := iooNonEmptyStr(t, link, "VolumeID", where); wantVolID != "" && volID != wantVolID {
		t.Errorf("%s.VolumeID = %q, want %q", where, volID, wantVolID)
	}
	iooNonEmptyStr(t, link, "LinkID", where)
	gotType := iooIntIn(t, link, "Type", where, 1, 3)
	if wantType != 0 && gotType != wantType {
		t.Errorf("%s.Type = %d, want %d", where, gotType, wantType)
	}
	iooNonEmptyStr(t, link, "Name", where)
	iooNonEmptyStr(t, link, "Hash", where)
	gotState := iooIntIn(t, link, "State", where, 0, 3)
	if wantState >= 0 && gotState != wantState {
		t.Errorf("%s.State = %d, want %d", where, gotState, wantState)
	}
	if sz := iooInt(t, link, "Size", where); sz < 0 {
		t.Errorf("%s.Size = %d, want >= 0", where, sz)
	}
	iooNonEmptyStr(t, link, "MIMEType", where)
	iooInt(t, link, "Attributes", where)
	iooInt(t, link, "Permissions", where)
	iooNonEmptyStr(t, link, "NodeKey", where)
	iooNonEmptyStr(t, link, "NodePassphrase", where)
	iooNonEmptyStr(t, link, "NodePassphraseSignature", where)
	iooNonEmptyStr(t, link, "SignatureEmail", where)
	iooNum(t, link, "CreateTime", where)
	iooNum(t, link, "ModifyTime", where)
	iooInt(t, link, "NbUrls", where)
	iooInt(t, link, "ActiveUrls", where)
	iooInt(t, link, "UrlsExpired", where)

	switch wantType {
	case 1:
		fp := iooObj(t, link, "FolderProperties", where)
		if fp != nil {
			iooNonEmptyStr(t, fp, "NodeHashKey", where+".FolderProperties")
		}
	case 2:
		fp := iooObj(t, link, "FileProperties", where)
		if fp != nil {
			iooNonEmptyStr(t, fp, "ContentKeyPacket", where+".FileProperties")
			if rawRev, ok := fp["ActiveRevision"]; ok && rawRev != nil {
				rev := iooObj(t, fp, "ActiveRevision", where+".FileProperties")
				if rev != nil {
					rwhere := where + ".FileProperties.ActiveRevision"
					iooNonEmptyStr(t, rev, "ID", rwhere)
					iooNum(t, rev, "CreateTime", rwhere)
					iooInt(t, rev, "Size", rwhere)
					iooIntIn(t, rev, "State", rwhere, 0, 3)
					iooIntIn(t, rev, "Thumbnail", rwhere, 0, 1)
					if rawThumbs, ok := rev["Thumbnails"]; ok && rawThumbs != nil {
						for i, rawTh := range iooArr(t, rev, "Thumbnails", rwhere) {
							th, ok := rawTh.(J)
							if !ok {
								t.Errorf("%s.Thumbnails[%d]: want object, got %T", rwhere, i, rawTh)
								continue
							}
							twhere := fmt.Sprintf("%s.Thumbnails[%d]", rwhere, i)
							iooNonEmptyStr(t, th, "ThumbnailID", twhere)
							iooInt(t, th, "Type", twhere)
							iooNonEmptyStr(t, th, "Hash", twhere)
							iooInt(t, th, "Size", twhere)
						}
					}
				}
			}
		}
	case 3:
		ap := iooObj(t, link, "AlbumProperties", where)
		if ap != nil {
			awhere := where + ".AlbumProperties"
			iooBool(t, ap, "Locked", awhere)
			iooNum(t, ap, "LastActivityTime", awhere)
			iooNonEmptyStr(t, ap, "NodeHashKey", awhere)
			iooInt(t, ap, "PhotoCount", awhere)
		}
	}
}

// iooCheckVolumeEventsPage verifies EventsResponse from
// GET /drive/volumes/{volumeID}/events/{eventID} (other.md, reads.md).
func iooCheckVolumeEventsPage(t testing.TB, body J, where string) (string, []any) {
	t.Helper()
	if c := iooInt(t, body, "Code", where); c != 1000 {
		t.Errorf("%s.Code = %d, want 1000", where, c)
	}
	eventID := iooNonEmptyStr(t, body, "EventID", where)
	iooIntIn(t, body, "More", where, 0, 1)
	iooIntIn(t, body, "Refresh", where, 0, 1)
	events := iooArr(t, body, "Events", where)
	for i, rawEv := range events {
		ev, ok := rawEv.(J)
		if !ok {
			t.Errorf("%s.Events[%d]: want object, got %T", where, i, rawEv)
			continue
		}
		ewhere := fmt.Sprintf("%s.Events[%d]", where, i)
		iooNonEmptyStr(t, ev, "EventID", ewhere)
		evType := iooIntIn(t, ev, "EventType", ewhere, 0, 3)
		iooNum(t, ev, "CreateTime", ewhere)
		if evType != 0 {
			iooNonEmptyStr(t, ev, "ContextShareID", ewhere)
		}
		link := iooObj(t, ev, "Link", ewhere)
		if link != nil {
			iooNonEmptyStr(t, link, "LinkID", ewhere+".Link")
		}
	}
	return eventID, events
}

// iooFindEvent returns the last event in events matching linkID and EventType.
func iooFindEvent(events []any, linkID string, wantType int64) (J, bool) {
	var found J
	for _, rawEv := range events {
		ev, ok := rawEv.(J)
		if !ok {
			continue
		}
		link, ok := ev["Link"].(J)
		if !ok {
			continue
		}
		ty, ok := ev["EventType"].(float64)
		if !ok {
			continue
		}
		if link["LinkID"] == linkID && int64(ty) == wantType {
			found = ev
		}
	}
	return found, found != nil
}

// iooCheckUser validates ProtonCore's required User fields
// (docs/inventory/apple/protoncore.md GET /users, other.md GET /core/v5/events).
func iooCheckUser(t testing.TB, u J, where string) {
	t.Helper()
	if u == nil {
		t.Errorf("%s: User is nil", where)
		return
	}
	iooNonEmptyStr(t, u, "ID", where)
	iooInt(t, u, "UsedSpace", where)
	iooNonEmptyStr(t, u, "Currency", where)
	iooInt(t, u, "Credit", where)
	iooInt(t, u, "MaxSpace", where)
	iooInt(t, u, "MaxUpload", where)
	iooInt(t, u, "Role", where)
	iooInt(t, u, "Private", where)
	iooInt(t, u, "Subscribed", where)
	iooInt(t, u, "Services", where)
	if del := iooInt(t, u, "Delinquent", where); del != 0 {
		t.Errorf("%s.Delinquent = %d, want 0", where, del)
	}
	keys := iooArr(t, u, "Keys", where)
	if len(keys) == 0 {
		t.Errorf("%s.Keys: want non-empty array", where)
	}
	for i, rawK := range keys {
		k, ok := rawK.(J)
		if !ok {
			t.Errorf("%s.Keys[%d]: want object, got %T", where, i, rawK)
			continue
		}
		iooNonEmptyStr(t, k, "ID", fmt.Sprintf("%s.Keys[%d]", where, i))
	}
}

// iooCheckUserSettings validates every required field and exact JSON type of
// PMEventsManager's UserSettings model (docs/inventory/apple/other.md
// GET /core/v4/settings and GET /core/v5/events/{eventID}).
func iooCheckUserSettings(t testing.TB, set J, where string) {
	t.Helper()
	if set == nil {
		t.Errorf("%s: UserSettings is nil", where)
		return
	}
	pw := iooObj(t, set, "Password", where)
	if pw != nil {
		iooIntIn(t, pw, "Mode", where+".Password", 1, 2)
		iooOptStr(t, pw, "ExpirationTime", where+".Password")
	}
	tf := iooObj(t, set, "2FA", where)
	if tf != nil {
		twhere := where + ".2FA"
		iooInt(t, tf, "Enabled", twhere)
		iooInt(t, tf, "Allowed", twhere)
		iooOptStr(t, tf, "ExpirationTime", twhere)
		for i, rawU := range iooArr(t, tf, "U2FKeys", twhere) {
			u, ok := rawU.(J)
			if !ok {
				t.Errorf("%s.U2FKeys[%d]: want object, got %T", twhere, i, rawU)
				continue
			}
			uwhere := fmt.Sprintf("%s.U2FKeys[%d]", twhere, i)
			iooStr(t, u, "Label", uwhere)
			iooStr(t, u, "KeyHandle", uwhere)
			iooInt(t, u, "Compromised", uwhere)
		}
		for i, rawRK := range iooArr(t, tf, "RegisteredKeys", twhere) {
			rk, ok := rawRK.(J)
			if !ok {
				t.Errorf("%s.RegisteredKeys[%d]: want object, got %T", twhere, i, rawRK)
				continue
			}
			rwhere := fmt.Sprintf("%s.RegisteredKeys[%d]", twhere, i)
			iooStr(t, rk, "AttestationFormat", rwhere)
			iooStr(t, rk, "Name", rwhere)
			cred := iooArr(t, rk, "CredentialID", rwhere)
			for j, b := range cred {
				n, ok := b.(float64)
				if !ok || math.Trunc(n) != n || n < 0 || n > 255 {
					t.Errorf("%s.CredentialID[%d]: want byte integer [0..255], got %T (%v)", rwhere, j, b, b)
				}
			}
		}
	}
	for _, intKey := range []string{
		"News", "LogAuth", "Density", "ThemeType", "WeekStart",
		"DateFormat", "TimeFormat", "Welcome", "WelcomeFlag", "EarlyAccess",
		"Telemetry", "CrashReports", "PasswordMode", "DeviceRecovery", "TOTP",
	} {
		iooInt(t, set, intKey, where)
	}
	iooStr(t, set, "Locale", where)
	iooStr(t, set, "InvoiceText", where)
	iooOptStr(t, set, "Theme", where)

	flags := iooObj(t, set, "Flags", where)
	if flags != nil {
		iooInt(t, flags, "Welcomed", where+".Flags")
	}
	ref := iooObj(t, set, "Referral", where)
	if ref != nil {
		iooStr(t, ref, "Link", where+".Referral")
		iooBool(t, ref, "Eligible", where+".Referral")
	}
}

// iooShareFolder shares folderID on owner's volumeID with member at perms and
// accepts the invitation, returning shareID and memberID.
func iooShareFolder(t testing.TB, owner *client, volumeID, folderID string, member *client, memberEmail string, perms int) (string, string) {
	t.Helper()
	addr := owner.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"]
	shareID := owner.ok("POST", "/drive/volumes/"+volumeID+"/shares", J{
		"AddressID":                addr,
		"RootLinkID":               folderID,
		"ShareKey":                 "sk",
		"SharePassphrase":          "sp",
		"SharePassphraseSignature": "sps",
		"PassphraseKeyPacket":      "pkp",
		"NameKeyPacket":            "nkp",
		"Name":                     "Shared Folder",
	})["Share"].(J)["ID"].(string)
	inv := owner.ok("POST", "/drive/v2/shares/"+shareID+"/invitations", J{
		"Invitation": J{
			"InviterEmail":       "alice@example.test",
			"InviteeEmail":       memberEmail,
			"Permissions":        perms,
			"KeyPacket":          base64.StdEncoding.EncodeToString([]byte("kp")),
			"KeyPacketSignature": "kps",
		},
	})["Invitation"].(J)
	member.ok("POST", "/drive/v2/shares/invitations/"+inv["InvitationID"].(string)+"/accept", J{"SessionKeySignature": "sks"})
	members := owner.ok("GET", "/drive/v2/shares/"+shareID+"/members", nil)["Members"].([]any)
	memberID := members[0].(J)["MemberID"].(string)
	return shareID, memberID
}

// iooNewRevisionCommit creates and commits a new revision on an existing file,
// emitting a content-update (EventType 2) event on volumeID.
func iooNewRevisionCommit(t testing.TB, c *client, volumeID, linkID, currentRevID string) string {
	t.Helper()
	vp := "/drive/v2/volumes/" + volumeID
	newRev := c.ok("POST", vp+"/files/"+linkID+"/revisions", J{
		"CurrentRevisionID": currentRevID,
		"ClientUID":         "ios-client",
	})["Revision"].(J)["ID"].(string)
	c.ok("PUT", vp+"/files/"+linkID+"/revisions/"+newRev, J{
		"ManifestSignature": "manifest-v2",
		"SignatureAddress":  "alice@example.test",
		"XAttr":             "xattr-v2",
		"ChecksumVerified":  true,
	})
	return newRev
}

// iooCreateContact creates a personal contact with a clear vCard 4.0 and
// returns its Contact ID.
func iooCreateContact(t testing.TB, c *client, fn string, emails ...string) string {
	t.Helper()
	lines := []string{"BEGIN:VCARD", "VERSION:4.0", "FN:" + fn}
	for i, email := range emails {
		lines = append(lines, fmt.Sprintf("item%d.EMAIL;TYPE=work:%s", i+1, email))
	}
	lines = append(lines, "END:VCARD")
	card := J{"Type": 2, "Data": strings.Join(lines, "\r\n"), "Signature": "sig"}
	res := c.ok("POST", "/contacts/v4/contacts", J{
		"Contacts":  []J{{"Cards": []J{card}}},
		"Overwrite": 0,
		"Labels":    0,
	})["Responses"].([]any)
	return res[0].(J)["Response"].(J)["Contact"].(J)["ID"].(string)
}

// TestIOSOther_FeatureFlagsFrontend verifies GET /feature/v2/frontend as called
// by both Drive's Unleash Poller (unleash-proxy-client-swift 2.4.0) and
// ProtonCore's FeatureFlagsRepository (docs/inventory/apple/other.md
// "GET /feature/v2/frontend", docs/inventory/apple/protoncore.md section 6).
func TestIOSOther_FeatureFlagsFrontend(t *testing.T) {
	c, _ := newAlice(t)

	unleashHdrs := map[string]string{
		"If-None-Match":         "",
		"unleash-appname":       "Proton Drive",
		"unleash-connection-id": "11111111-2222-3333-4444-555555555555",
		"unleash-sdk":           "unleash-client-swift:2.4.0",
	}
	path := "/feature/v2/frontend?appName=unleash-swift-client&environment=atlas-example.com&sessionId=12345"

	checkBody := func(where string, body J) {
		t.Helper()
		toggles := iooArr(t, body, "toggles", where)
		foundSheetsKillSwitch := false
		for i, raw := range toggles {
			tg, ok := raw.(J)
			if !ok {
				t.Errorf("%s.toggles[%d]: want object, got %T", where, i, raw)
				continue
			}
			twhere := fmt.Sprintf("%s.toggles[%d]", where, i)
			name := iooNonEmptyStr(t, tg, "name", twhere)
			enabled := iooBool(t, tg, "enabled", twhere)
			iooBool(t, tg, "impressionData", twhere)
			variant := iooObj(t, tg, "variant", twhere)
			if variant != nil {
				iooNonEmptyStr(t, variant, "name", twhere+".variant")
				iooBool(t, variant, "enabled", twhere+".variant")
				if rawPayload, ok := variant["payload"]; ok && rawPayload != nil {
					p := iooObj(t, variant, "payload", twhere+".variant")
					if p != nil {
						iooStr(t, p, "value", twhere+".variant.payload")
					}
				}
			}
			if name == "DocsSheetsDisabled" && enabled {
				foundSheetsKillSwitch = true
			}
		}
		if !foundSheetsKillSwitch {
			t.Errorf("%s: DocsSheetsDisabled toggle missing or not enabled (toggles: %v)", where, toggles)
		}
	}

	// Authenticated Drive Unleash poll.
	r := iooOK(t, c, "GET", path, nil, unleashHdrs)
	checkBody("auth feature flags", r.body)

	// Unauthenticated guest session poll (ProtonCore InitialServices).
	guestRes := iooOK(t, c.as("", ""), "POST", "/auth/v4/sessions", J{}, nil)
	guest := c.as(iooNonEmptyStr(t, guestRes.body, "UID", "guest"), iooNonEmptyStr(t, guestRes.body, "AccessToken", "guest"))
	gr := iooOK(t, guest, "GET", "/feature/v2/frontend", nil, nil)
	checkBody("unauth feature flags", gr.body)
}

// TestIOSOther_LegacyRatingFeatureFlag verifies GET /core/v4/features/RatingIOSDrive
// and PUT /core/v4/features/RatingIOSDrive/value (docs/inventory/apple/other.md
// "GET /core/v4/features/RatingIOSDrive", "PUT /core/v4/features/RatingIOSDrive/value").
func TestIOSOther_LegacyRatingFeatureFlag(t *testing.T) {
	c, _ := newAlice(t)

	getRes := iooOK(t, c, "GET", "/core/v4/features/RatingIOSDrive", nil, nil)
	feat := iooObj(t, getRes.body, "Feature", "GET RatingIOSDrive")
	if feat != nil {
		if val := iooBool(t, feat, "Value", "GET RatingIOSDrive.Feature"); val {
			t.Errorf("RatingIOSDrive.Feature.Value = true, want false")
		}
	}

	iooOK(t, c, "PUT", "/core/v4/features/RatingIOSDrive/value", J{"Value": false}, nil)
}

// TestIOSOther_MainVolumeEventsLifecycle verifies the per-volume event loop on
// the main volume (/drive/volumes/{id}/events/latest and /events/{eventID}) for
// event types 1 create, 2 updateContent, 3 updateMetadata and 0 delete after
// real changes (docs/inventory/apple/other.md "GET /drive/volumes/{volumeID}/events/{eventID}",
// "Event system"; docs/inventory/apple/reads.md "Shared models").
func TestIOSOther_MainVolumeEventsLifecycle(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v

	volRes := iooOK(t, c, "GET", "/drive/volumes/"+v, nil, nil)
	mainShare := iooNonEmptyStr(t, iooObj(t, iooObj(t, volRes.body, "Volume", "main vol"), "Share", "main vol"), "ShareID", "main share")

	// Initial anchor + idle poll.
	latestRes := iooOK(t, c, "GET", "/drive/volumes/"+v+"/events/latest", nil, nil)
	cur := iooNonEmptyStr(t, latestRes.body, "EventID", "main latest")

	idleRes := iooOK(t, c, "GET", "/drive/volumes/"+v+"/events/"+cur, nil, nil)
	idleID, idleEvs := iooCheckVolumeEventsPage(t, idleRes.body, "main idle")
	if idleID != cur || len(idleEvs) != 0 {
		t.Fatalf("main idle events: EventID=%q (want %q), len=%d", idleID, cur, len(idleEvs))
	}

	poll := func(label string) []any {
		t.Helper()
		res := iooOK(t, c, "GET", "/drive/volumes/"+v+"/events/"+cur, nil, nil)
		next, evs := iooCheckVolumeEventsPage(t, res.body, label)
		cur = next
		return evs
	}

	// EventType 1 (create): folder + file with thumbnail.
	folderID := c.folder(v, root, "docs")
	dstID := c.folder(v, root, "archive")
	fileID, rev1, _ := c.smallFile(v, root, "report.txt")
	evs := poll("main create")

	folderEv, ok := iooFindEvent(evs, folderID, 1)
	if !ok {
		t.Fatalf("missing EventType 1 for folder %s in %v", folderID, evs)
	}
	if iooNonEmptyStr(t, folderEv, "ContextShareID", "main folder create") != mainShare {
		t.Errorf("folder create ContextShareID = %v, want %q", folderEv["ContextShareID"], mainShare)
	}
	iooCheckLink(t, iooObj(t, folderEv, "Link", "main folder create"), v, 1, 1, "main folder create.Link")

	fileEv, ok := iooFindEvent(evs, fileID, 1)
	if !ok {
		t.Fatalf("missing EventType 1 for file %s in %v", fileID, evs)
	}
	if iooNonEmptyStr(t, fileEv, "ContextShareID", "main file create") != mainShare {
		t.Errorf("file create ContextShareID = %v, want %q", fileEv["ContextShareID"], mainShare)
	}
	fileLink := iooObj(t, fileEv, "Link", "main file create")
	iooCheckLink(t, fileLink, v, 2, 1, "main file create.Link")
	if fileLink != nil {
		fp := iooObj(t, fileLink, "FileProperties", "main file create")
		if fp != nil {
			ar := iooObj(t, fp, "ActiveRevision", "main file create.FileProperties")
			if ar != nil {
				if iooNonEmptyStr(t, ar, "ID", "main file create.ActiveRevision") != rev1 {
					t.Errorf("ActiveRevision.ID = %v, want %q", ar["ID"], rev1)
				}
				if th := iooIntIn(t, ar, "Thumbnail", "main file create.ActiveRevision", 0, 1); th != 1 {
					t.Errorf("ActiveRevision.Thumbnail = %d, want 1", th)
				}
			}
		}
	}

	// EventType 2 (updateContent): commit a new revision without thumbnail.
	rev2 := iooNewRevisionCommit(t, c, v, fileID, rev1)
	evs = poll("main updateContent")
	updEv, ok := iooFindEvent(evs, fileID, 2)
	if !ok {
		t.Fatalf("missing EventType 2 for file %s in %v", fileID, evs)
	}
	updLink := iooObj(t, updEv, "Link", "main updateContent")
	iooCheckLink(t, updLink, v, 2, 1, "main updateContent.Link")
	if updLink != nil {
		ar := iooObj(t, iooObj(t, updLink, "FileProperties", "main updateContent"), "ActiveRevision", "main updateContent")
		if ar != nil {
			if iooNonEmptyStr(t, ar, "ID", "main updateContent.ActiveRevision") != rev2 {
				t.Errorf("updated ActiveRevision.ID = %v, want %q", ar["ID"], rev2)
			}
			if th := iooIntIn(t, ar, "Thumbnail", "main updateContent.ActiveRevision", 0, 1); th != 0 {
				t.Errorf("updated ActiveRevision.Thumbnail = %d, want 0", th)
			}
		}
	}

	// EventType 3 (updateMetadata): rename, move, trash, restore.
	c.ok("PUT", vp+"/links/"+folderID+"/rename", J{
		"Name": "enc:docs2", "Hash": "hash:docs2", "OriginalHash": "hash:docs", "NameSignatureEmail": "alice@example.test",
	})
	evs = poll("main rename")
	renEv, ok := iooFindEvent(evs, folderID, 3)
	if !ok {
		t.Fatalf("missing EventType 3 after rename of %s in %v", folderID, evs)
	}
	iooCheckLink(t, iooObj(t, renEv, "Link", "main rename"), v, 1, 1, "main rename.Link")

	c.ok("PUT", vp+"/links/"+folderID+"/move", J{
		"ParentLinkID": dstID, "NodePassphrase": "p2", "Name": "enc:docs2", "Hash": "hash:docs2", "OriginalHash": "hash:docs2",
	})
	evs = poll("main move")
	mvEv, ok := iooFindEvent(evs, folderID, 3)
	if !ok {
		t.Fatalf("missing EventType 3 after move of %s in %v", folderID, evs)
	}
	iooCheckLink(t, iooObj(t, mvEv, "Link", "main move"), v, 1, 1, "main move.Link")

	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{fileID}})
	evs = poll("main trash")
	trEv, ok := iooFindEvent(evs, fileID, 3)
	if !ok {
		t.Fatalf("missing EventType 3 after trash of %s in %v", fileID, evs)
	}
	iooCheckLink(t, iooObj(t, trEv, "Link", "main trash"), v, 2, 2, "main trash.Link")

	c.ok("PUT", vp+"/trash/restore_multiple", J{"LinkIDs": []string{fileID}})
	evs = poll("main restore")
	restEv, ok := iooFindEvent(evs, fileID, 3)
	if !ok {
		t.Fatalf("missing EventType 3 after restore of %s in %v", fileID, evs)
	}
	iooCheckLink(t, iooObj(t, restEv, "Link", "main restore"), v, 2, 1, "main restore.Link")

	// EventType 0 (delete): trash then permanently delete.
	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{fileID}})
	poll("main trash before delete")
	c.ok("POST", vp+"/trash/delete_multiple", J{"LinkIDs": []string{fileID}})
	evs = poll("main delete")
	delEv, ok := iooFindEvent(evs, fileID, 0)
	if !ok {
		t.Fatalf("missing EventType 0 after permanent delete of %s in %v", fileID, evs)
	}
	if iooNonEmptyStr(t, iooObj(t, delEv, "Link", "main delete"), "LinkID", "main delete.Link") != fileID {
		t.Errorf("delete event LinkID mismatch: %v", delEv)
	}

	// Idle after delete returns empty Events and same cursor.
	prevCur := cur
	evs = poll("main final idle")
	if len(evs) != 0 || cur != prevCur {
		t.Errorf("final idle poll: EventID=%q (want %q), len=%d", cur, prevCur, len(evs))
	}
}

// TestIOSOther_PhotosVolumeEventsLifecycle verifies the per-volume event loop
// on a dedicated photos volume (/drive/volumes/{pv}/events/latest and
// /events/{eventID}) across photo create (1), content update (2), metadata
// updates (3: capture-time, tags, favorite, trash), and permanent delete (0)
// (docs/inventory/apple/other.md "Event system", "GET /drive/volumes/{volumeID}/events/{eventID}").
func TestIOSOther_PhotosVolumeEventsLifecycle(t *testing.T) {
	c, _, _, pv, root := photosSetup(t)
	pp := "/drive/photos/volumes/" + pv
	vp := "/drive/v2/volumes/" + pv

	volRes := iooOK(t, c, "GET", "/drive/volumes/"+pv, nil, nil)
	photoShare := iooNonEmptyStr(t, iooObj(t, iooObj(t, volRes.body, "Volume", "photo vol"), "Share", "photo vol"), "ShareID", "photo share")

	cur := iooNonEmptyStr(t, iooOK(t, c, "GET", "/drive/volumes/"+pv+"/events/latest", nil, nil).body, "EventID", "photos latest")
	idleID, idleEvs := iooCheckVolumeEventsPage(t, iooOK(t, c, "GET", "/drive/volumes/"+pv+"/events/"+cur, nil, nil).body, "photos idle")
	if idleID != cur || len(idleEvs) != 0 {
		t.Fatalf("photos idle events: EventID=%q (want %q), len=%d", idleID, cur, len(idleEvs))
	}

	poll := func(label string) []any {
		t.Helper()
		res := iooOK(t, c, "GET", "/drive/volumes/"+pv+"/events/"+cur, nil, nil)
		next, evs := iooCheckVolumeEventsPage(t, res.body, label)
		cur = next
		return evs
	}

	// EventType 1 (create): upload a photo.
	photoID := c.photo(pv, root, "sunset.jpg", 1700000000, "", nil)
	evs := poll("photos create")
	crEv, ok := iooFindEvent(evs, photoID, 1)
	if !ok {
		t.Fatalf("missing EventType 1 for photo %s in %v", photoID, evs)
	}
	if iooNonEmptyStr(t, crEv, "ContextShareID", "photos create") != photoShare {
		t.Errorf("photos create ContextShareID = %v, want %q", crEv["ContextShareID"], photoShare)
	}
	crLink := iooObj(t, crEv, "Link", "photos create")
	iooCheckLink(t, crLink, pv, 2, 1, "photos create.Link")
	rev1 := iooNonEmptyStr(t, iooObj(t, iooObj(t, crLink, "FileProperties", "photos create"), "ActiveRevision", "photos create"), "ID", "photos create.ActiveRevision")

	// EventType 2 (updateContent): commit a new revision on the photo.
	rev2 := iooNewRevisionCommit(t, c, pv, photoID, rev1)
	evs = poll("photos updateContent")
	updEv, ok := iooFindEvent(evs, photoID, 2)
	if !ok {
		t.Fatalf("missing EventType 2 for photo %s in %v", photoID, evs)
	}
	updLink := iooObj(t, updEv, "Link", "photos updateContent")
	iooCheckLink(t, updLink, pv, 2, 1, "photos updateContent.Link")
	if updLink != nil {
		ar := iooObj(t, iooObj(t, updLink, "FileProperties", "photos updateContent"), "ActiveRevision", "photos updateContent")
		if ar != nil && iooNonEmptyStr(t, ar, "ID", "photos updateContent.ActiveRevision") != rev2 {
			t.Errorf("photos ActiveRevision.ID = %v, want %q", ar["ID"], rev2)
		}
	}

	// EventType 3 (updateMetadata): capture time, tags, favorite, trash.
	iooOK(t, c, "PUT", pp+"/links/"+photoID+"/capture-time", J{"CaptureTime": 1700000100}, nil)
	evs = poll("photos capture-time")
	if ev, ok := iooFindEvent(evs, photoID, 3); !ok {
		t.Fatalf("missing EventType 3 after capture-time update: %v", evs)
	} else {
		iooCheckLink(t, iooObj(t, ev, "Link", "photos capture-time"), pv, 2, 1, "photos capture-time.Link")
	}

	iooOK(t, c, "POST", pp+"/links/"+photoID+"/tags", J{"Tags": []int{3}}, nil)
	evs = poll("photos tags")
	if ev, ok := iooFindEvent(evs, photoID, 3); !ok {
		t.Fatalf("missing EventType 3 after tag add: %v", evs)
	} else {
		iooCheckLink(t, iooObj(t, ev, "Link", "photos tags"), pv, 2, 1, "photos tags.Link")
	}

	iooOK(t, c, "POST", pp+"/links/"+photoID+"/favorite", nil, nil)
	evs = poll("photos favorite")
	if ev, ok := iooFindEvent(evs, photoID, 3); !ok {
		t.Fatalf("missing EventType 3 after favorite: %v", evs)
	} else {
		iooCheckLink(t, iooObj(t, ev, "Link", "photos favorite"), pv, 2, 1, "photos favorite.Link")
	}

	iooOK(t, c, "POST", vp+"/trash_multiple", J{"LinkIDs": []string{photoID}}, nil)
	evs = poll("photos trash")
	if ev, ok := iooFindEvent(evs, photoID, 3); !ok {
		t.Fatalf("missing EventType 3 after photo trash: %v", evs)
	} else {
		iooCheckLink(t, iooObj(t, ev, "Link", "photos trash"), pv, 2, 2, "photos trash.Link")
	}

	// EventType 0 (delete): permanently delete trashed photo.
	iooOK(t, c, "POST", vp+"/trash/delete_multiple", J{"LinkIDs": []string{photoID}}, nil)
	evs = poll("photos delete")
	if ev, ok := iooFindEvent(evs, photoID, 0); !ok {
		t.Fatalf("missing EventType 0 after permanent photo delete: %v", evs)
	} else if iooNonEmptyStr(t, iooObj(t, ev, "Link", "photos delete"), "LinkID", "photos delete.Link") != photoID {
		t.Errorf("photos delete event LinkID mismatch: %v", ev)
	}
}

// TestIOSOther_PhotosVolumeAlbumEvent verifies that album create (1), update
// metadata (3) and delete (0) events on a photos volume satisfy iOS's strict
// Link + AlbumProperties Codable schema, including non-null required MIMEType
// and AlbumProperties (docs/inventory/apple/reads.md "Shared models: Link,
// AlbumProperties"; docs/inventory/apple/other.md "Event system").
func TestIOSOther_PhotosVolumeAlbumEvent(t *testing.T) {
	c, _, _, pv, _ := photosSetup(t)
	pp := "/drive/photos/volumes/" + pv

	cur := iooNonEmptyStr(t, iooOK(t, c, "GET", "/drive/volumes/"+pv+"/events/latest", nil, nil).body, "EventID", "album latest")
	poll := func(label string) []any {
		t.Helper()
		res := iooOK(t, c, "GET", "/drive/volumes/"+pv+"/events/"+cur, nil, nil)
		next, evs := iooCheckVolumeEventsPage(t, res.body, label)
		cur = next
		return evs
	}

	created := iooOK(t, c, "POST", pp+"/albums", J{
		"Locked": false,
		"Link": J{
			"Name": "enc:holiday", "Hash": "hash:holiday",
			"NodePassphrase": "p", "NodePassphraseSignature": "s",
			"SignatureEmail": "alice@example.test",
			"NodeKey":        "k", "NodeHashKey": "hk:holiday", "XAttr": nil,
		},
	}, nil)
	albumID := iooNonEmptyStr(t, iooObj(t, iooObj(t, created.body, "Album", "create album"), "Link", "create album"), "LinkID", "create album")

	evs := poll("album create")
	crEv, ok := iooFindEvent(evs, albumID, 1)
	if !ok {
		t.Fatalf("missing EventType 1 for album %s in %v", albumID, evs)
	}
	iooCheckLink(t, iooObj(t, crEv, "Link", "album create"), pv, 3, 1, "album create.Link")

	iooOK(t, c, "PUT", pp+"/albums/"+albumID, J{
		"Link": J{
			"Name": "enc:summer", "Hash": "hash:summer", "OriginalHash": "hash:holiday",
			"NameSignatureEmail": "alice@example.test",
		},
	}, nil)
	evs = poll("album update")
	updEv, ok := iooFindEvent(evs, albumID, 3)
	if !ok {
		t.Fatalf("missing EventType 3 for album %s in %v", albumID, evs)
	}
	iooCheckLink(t, iooObj(t, updEv, "Link", "album update"), pv, 3, 1, "album update.Link")

	iooOK(t, c, "DELETE", pp+"/albums/"+albumID, nil, nil)
	evs = poll("album delete")
	if _, ok := iooFindEvent(evs, albumID, 0); !ok {
		t.Fatalf("missing EventType 0 after album delete of %s in %v", albumID, evs)
	}
}

// TestIOSOther_SharedVolumeEventsLifecycle verifies the per-volume event loop
// for a shared volume polled by a share member across event types 1 create,
// 2 updateContent, 3 updateMetadata and 0 delete, confirming ContextShareID
// matches the member's share and private sibling writes are never leaked
// (docs/inventory/apple/other.md "Event system", "GET /drive/volumes/{volumeID}/events/{eventID}").
func TestIOSOther_SharedVolumeEventsLifecycle(t *testing.T) {
	alice, bob := twoUsers(t)
	v, root := alice.bootstrap()
	vp := "/drive/v2/volumes/" + v

	shared := alice.folder(v, root, "shared")
	shareID, _ := iooShareFolder(t, alice, v, shared, bob, "bob@example.test", 6)

	cur := iooNonEmptyStr(t, iooOK(t, bob, "GET", "/drive/volumes/"+v+"/events/latest", nil, nil).body, "EventID", "shared latest")
	idleID, idleEvs := iooCheckVolumeEventsPage(t, iooOK(t, bob, "GET", "/drive/volumes/"+v+"/events/"+cur, nil, nil).body, "shared idle")
	if idleID != cur || len(idleEvs) != 0 {
		t.Fatalf("shared idle events: EventID=%q (want %q), len=%d", idleID, cur, len(idleEvs))
	}

	poll := func(label string) []any {
		t.Helper()
		res := iooOK(t, bob, "GET", "/drive/volumes/"+v+"/events/"+cur, nil, nil)
		next, evs := iooCheckVolumeEventsPage(t, res.body, label)
		cur = next
		return evs
	}

	// EventType 1 (create): file inside shared folder; private folder outside must not appear.
	fileID, rev1, _ := alice.smallFile(v, shared, "team.txt")
	privateID := alice.folder(v, root, "private-only")
	evs := poll("shared create")
	if _, leaked := iooFindEvent(evs, privateID, 1); leaked {
		t.Fatalf("private folder %s leaked into bob's shared-volume events", privateID)
	}
	crEv, ok := iooFindEvent(evs, fileID, 1)
	if !ok {
		t.Fatalf("missing EventType 1 for shared file %s in %v", fileID, evs)
	}
	if iooNonEmptyStr(t, crEv, "ContextShareID", "shared create") != shareID {
		t.Errorf("shared create ContextShareID = %v, want %q", crEv["ContextShareID"], shareID)
	}
	iooCheckLink(t, iooObj(t, crEv, "Link", "shared create"), v, 2, 1, "shared create.Link")

	// EventType 2 (updateContent): new revision commit.
	rev2 := iooNewRevisionCommit(t, alice, v, fileID, rev1)
	evs = poll("shared updateContent")
	updEv, ok := iooFindEvent(evs, fileID, 2)
	if !ok {
		t.Fatalf("missing EventType 2 for shared file %s in %v", fileID, evs)
	}
	if iooNonEmptyStr(t, updEv, "ContextShareID", "shared updateContent") != shareID {
		t.Errorf("shared updateContent ContextShareID = %v, want %q", updEv["ContextShareID"], shareID)
	}
	updLink := iooObj(t, updEv, "Link", "shared updateContent")
	iooCheckLink(t, updLink, v, 2, 1, "shared updateContent.Link")
	if updLink != nil {
		ar := iooObj(t, iooObj(t, updLink, "FileProperties", "shared updateContent"), "ActiveRevision", "shared updateContent")
		if ar != nil && iooNonEmptyStr(t, ar, "ID", "shared updateContent.ActiveRevision") != rev2 {
			t.Errorf("shared ActiveRevision.ID = %v, want %q", ar["ID"], rev2)
		}
	}

	// EventType 3 (updateMetadata): rename, trash, restore.
	alice.ok("PUT", vp+"/links/"+fileID+"/rename", J{
		"Name": "enc:team2.txt", "Hash": "hash:team2.txt", "OriginalHash": "hash:team.txt", "NameSignatureEmail": "alice@example.test",
	})
	evs = poll("shared rename")
	if ev, ok := iooFindEvent(evs, fileID, 3); !ok {
		t.Fatalf("missing EventType 3 after shared rename: %v", evs)
	} else {
		if iooNonEmptyStr(t, ev, "ContextShareID", "shared rename") != shareID {
			t.Errorf("shared rename ContextShareID = %v, want %q", ev["ContextShareID"], shareID)
		}
		iooCheckLink(t, iooObj(t, ev, "Link", "shared rename"), v, 2, 1, "shared rename.Link")
	}

	alice.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{fileID}})
	evs = poll("shared trash")
	if ev, ok := iooFindEvent(evs, fileID, 3); !ok {
		t.Fatalf("missing EventType 3 after shared trash: %v", evs)
	} else {
		iooCheckLink(t, iooObj(t, ev, "Link", "shared trash"), v, 2, 2, "shared trash.Link")
	}

	alice.ok("PUT", vp+"/trash/restore_multiple", J{"LinkIDs": []string{fileID}})
	evs = poll("shared restore")
	if ev, ok := iooFindEvent(evs, fileID, 3); !ok {
		t.Fatalf("missing EventType 3 after shared restore: %v", evs)
	} else {
		iooCheckLink(t, iooObj(t, ev, "Link", "shared restore"), v, 2, 1, "shared restore.Link")
	}

	// EventType 0 (delete): trash then permanently delete.
	alice.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{fileID}})
	poll("shared trash before delete")
	alice.ok("POST", vp+"/trash/delete_multiple", J{"LinkIDs": []string{fileID}})
	evs = poll("shared delete")
	if ev, ok := iooFindEvent(evs, fileID, 0); !ok {
		t.Fatalf("missing EventType 0 after permanent delete in share: %v", evs)
	} else if iooNonEmptyStr(t, iooObj(t, ev, "Link", "shared delete"), "LinkID", "shared delete.Link") != fileID {
		t.Errorf("shared delete event LinkID mismatch: %v", ev)
	}
}

// TestIOSOther_SharedVolumeRemovedReturns2011 verifies the documented iOS
// shared-volume loop teardown error code: when a user loses all share
// memberships in a volume, GET /drive/volumes/{volumeID}/events/{eventID}
// returns API Code 2011 so iOS removes that shared-volume loop
// (docs/inventory/apple/other.md "GET /drive/volumes/{volumeID}/events/{eventID}",
// "Event system").
func TestIOSOther_SharedVolumeRemovedReturns2011(t *testing.T) {
	alice, bob := twoUsers(t)
	v, root := alice.bootstrap()
	shared := alice.folder(v, root, "shared")
	shareID, memberID := iooShareFolder(t, alice, v, shared, bob, "bob@example.test", 4)

	cur := iooNonEmptyStr(t, iooOK(t, bob, "GET", "/drive/volumes/"+v+"/events/latest", nil, nil).body, "EventID", "shared latest")
	alice.ok("DELETE", "/drive/v2/shares/"+shareID+"/members/"+memberID, nil)

	r := iooDo(t, bob, "GET", "/drive/volumes/"+v+"/events/"+cur, nil, nil)
	errCode := iooCheckErrorEnvelope(t, "removed shared volume poll", r)
	if errCode != 2011 {
		t.Errorf("removed shared-volume event poll: Code = %d, want 2011 so iOS removes the loop (status %d, body %s)", errCode, r.status, r.raw)
	}
}

// TestIOSOther_CoreEventsLoop verifies GET /core/v4/events/latest and
// GET /core/v5/events/{eventID} against GeneralLoopResponse's strict Codable
// rules: integer More and Refresh, User + UsedSpace on storage changes,
// Labels[] with Action in 0..2 and Label.Type in 1..3 on contact-group changes,
// and DriveShareRefresh {Action: 2} on share invitations
// (docs/inventory/apple/other.md "GET /core/v4/events/latest",
// "GET /core/v5/events/{eventID}").
func TestIOSOther_CoreEventsLoop(t *testing.T) {
	alice, bob := twoUsers(t)
	v, root := alice.bootstrap()

	aliceCur := iooNonEmptyStr(t, iooOK(t, alice, "GET", "/core/v4/events/latest", nil, nil).body, "EventID", "alice core latest")
	bobCur := iooNonEmptyStr(t, iooOK(t, bob, "GET", "/core/v4/events/latest", nil, nil).body, "EventID", "bob core latest")

	// Idle poll returns same EventID with integer More=0 and Refresh=0.
	idle := iooOK(t, alice, "GET", "/core/v5/events/"+aliceCur, nil, nil).body
	if iooNonEmptyStr(t, idle, "EventID", "core idle") != aliceCur {
		t.Errorf("core idle EventID = %v, want %q", idle["EventID"], aliceCur)
	}
	if iooInt(t, idle, "More", "core idle") != 0 || iooInt(t, idle, "Refresh", "core idle") != 0 {
		t.Errorf("core idle More/Refresh = %v/%v, want 0/0", idle["More"], idle["Refresh"])
	}

	// Upload updates UsedSpace and User.
	alice.smallFile(v, root, "quota.txt")
	afterUp := iooOK(t, alice, "GET", "/core/v5/events/"+aliceCur, nil, nil).body
	aliceCur = iooNonEmptyStr(t, afterUp, "EventID", "core after upload")
	iooIntIn(t, afterUp, "More", "core after upload", 0, 1)
	iooInt(t, afterUp, "Refresh", "core after upload")
	userObj := iooObj(t, afterUp, "User", "core after upload")
	iooCheckUser(t, userObj, "core after upload.User")
	used := iooNum(t, afterUp, "UsedSpace", "core after upload")
	if used <= 0 {
		t.Errorf("core after upload UsedSpace = %v, want > 0", used)
	}

	// Contact group creation and deletion emit Labels[] with valid Action (0..2)
	// and Label.Type (1..3).
	grp := alice.ok("POST", "/core/v4/labels", J{"Name": "Friends", "Type": 2, "Color": "#1DA583"})["Label"].(J)
	grpID := grp["ID"].(string)

	afterGrp := iooOK(t, alice, "GET", "/core/v5/events/"+aliceCur, nil, nil).body
	aliceCur = iooNonEmptyStr(t, afterGrp, "EventID", "core after label create")
	iooIntIn(t, afterGrp, "More", "core after label create", 0, 1)
	iooInt(t, afterGrp, "Refresh", "core after label create")
	labels := iooArr(t, afterGrp, "Labels", "core after label create")
	foundGrp := false
	for i, rawL := range labels {
		ev, ok := rawL.(J)
		if !ok {
			t.Errorf("Labels[%d]: want object, got %T", i, rawL)
			continue
		}
		lwhere := fmt.Sprintf("Labels[%d]", i)
		id := iooNonEmptyStr(t, ev, "ID", lwhere)
		action := iooIntIn(t, ev, "Action", lwhere, 0, 2)
		if action != 0 {
			lbl := iooObj(t, ev, "Label", lwhere)
			if lbl != nil {
				iooNonEmptyStr(t, lbl, "ID", lwhere+".Label")
				iooNonEmptyStr(t, lbl, "Name", lwhere+".Label")
				iooNonEmptyStr(t, lbl, "Path", lwhere+".Label")
				iooIntIn(t, lbl, "Type", lwhere+".Label", 1, 3)
				iooStr(t, lbl, "Color", lwhere+".Label")
				iooInt(t, lbl, "Order", lwhere+".Label")
			}
		}
		if id == grpID {
			foundGrp = true
		}
	}
	if !foundGrp {
		t.Errorf("created contact group %s missing from core Labels event: %v", grpID, labels)
	}

	alice.ok("DELETE", "/core/v4/labels/"+grpID, nil)
	afterDel := iooOK(t, alice, "GET", "/core/v5/events/"+aliceCur, nil, nil).body
	iooNonEmptyStr(t, afterDel, "EventID", "core after label delete")
	delLabels := iooArr(t, afterDel, "Labels", "core after label delete")
	foundDel := false
	for i, rawL := range delLabels {
		ev, ok := rawL.(J)
		if !ok {
			continue
		}
		lwhere := fmt.Sprintf("delLabels[%d]", i)
		id := iooNonEmptyStr(t, ev, "ID", lwhere)
		action := iooIntIn(t, ev, "Action", lwhere, 0, 2)
		if id == grpID && action == 0 {
			foundDel = true
		}
	}
	if !foundDel {
		t.Errorf("deleted contact group %s missing Action=0 in core Labels event: %v", grpID, delLabels)
	}

	// Share invitation delivers DriveShareRefresh {Action: 2} to the invitee.
	shared := alice.folder(v, root, "for-bob")
	iooShareFolder(t, alice, v, shared, bob, "bob@example.test", 4)
	bobEv := iooOK(t, bob, "GET", "/core/v5/events/"+bobCur, nil, nil).body
	iooNonEmptyStr(t, bobEv, "EventID", "bob core after share")
	iooIntIn(t, bobEv, "More", "bob core after share", 0, 1)
	iooInt(t, bobEv, "Refresh", "bob core after share")
	dsr := iooObj(t, bobEv, "DriveShareRefresh", "bob core after share")
	if dsr != nil && iooInt(t, dsr, "Action", "bob DriveShareRefresh") != 2 {
		t.Errorf("DriveShareRefresh.Action = %v, want 2", dsr["Action"])
	}
}

// TestIOSOther_CoreSettings verifies GET /core/v4/settings against every
// required field and exact JSON type of UserSettings, including Referral.Eligible
// as a JSON bool and RegisteredKeys[].CredentialID as a JSON byte-integer array
// (docs/inventory/apple/other.md "GET /core/v4/settings",
// docs/inventory/apple/protoncore.md "GET /core/v4/settings").
func TestIOSOther_CoreSettings(t *testing.T) {
	c, _ := newAlice(t)

	// Default settings before any changes.
	res := iooOK(t, c, "GET", "/core/v4/settings", nil, nil)
	set := iooObj(t, res.body, "UserSettings", "GET /core/v4/settings default")
	iooCheckUserSettings(t, set, "UserSettings(default)")

	// Register a FIDO2 security key and toggle telemetry / crash reports to
	// verify populated RegisteredKeys[].CredentialID byte integers and opt-in flags.
	key := newSecurityKey(t)
	opts := c.ok("GET", "/core/v4/settings/2fa/register?CrossPlatform=1", nil)
	reg := key.register(opts, c.base)
	c.ok("POST", "/core/v4/settings/2fa/register", merge(merge(reg, c.proof("correct horse")), J{"Name": "iOS Key"}))
	c.ok("PUT", "/core/v4/settings/telemetry", J{"Telemetry": 1})
	c.ok("PUT", "/core/v4/settings/crashreports", J{"CrashReports": 1})

	res2 := iooOK(t, c, "GET", "/core/v4/settings", nil, nil)
	set2 := iooObj(t, res2.body, "UserSettings", "GET /core/v4/settings populated")
	iooCheckUserSettings(t, set2, "UserSettings(populated)")
	if set2 != nil {
		if iooInt(t, set2, "Telemetry", "UserSettings(populated)") != 1 {
			t.Errorf("Telemetry = %v, want 1", set2["Telemetry"])
		}
		if iooInt(t, set2, "CrashReports", "UserSettings(populated)") != 1 {
			t.Errorf("CrashReports = %v, want 1", set2["CrashReports"])
		}
		tf := iooObj(t, set2, "2FA", "UserSettings(populated)")
		if tf != nil {
			if iooInt(t, tf, "Enabled", "UserSettings(populated).2FA") != 2 {
				t.Errorf("2FA.Enabled = %v, want 2", tf["Enabled"])
			}
			rks := iooArr(t, tf, "RegisteredKeys", "UserSettings(populated).2FA")
			if len(rks) != 1 {
				t.Fatalf("RegisteredKeys len = %d, want 1", len(rks))
			}
			rk := rks[0].(J)
			cred := iooArr(t, rk, "CredentialID", "RegisteredKeys[0]")
			if len(cred) != len(key.id) {
				t.Fatalf("CredentialID len = %d, want %d", len(cred), len(key.id))
			}
			for i, wantByte := range key.id {
				if int(cred[i].(float64)) != int(wantByte) {
					t.Fatalf("CredentialID[%d] = %v, want %d", i, cred[i], wantByte)
				}
			}
		}
	}
}

// TestIOSOther_UsersAndAddressesUnversioned verifies the unversioned ProtonCore
// GET /users and GET /addresses routes and every required Swift Codable field
// (docs/inventory/apple.md item 6, docs/inventory/apple/other.md
// "GET /users and GET /addresses", docs/inventory/apple/protoncore.md).
func TestIOSOther_UsersAndAddressesUnversioned(t *testing.T) {
	c, _ := newAlice(t)

	userRes := iooOK(t, c, "GET", "/users", nil, nil)
	iooCheckUser(t, iooObj(t, userRes.body, "User", "GET /users"), "GET /users.User")

	addrRes := iooOK(t, c, "GET", "/addresses", nil, nil)
	addrs := iooArr(t, addrRes.body, "Addresses", "GET /addresses")
	if len(addrs) == 0 {
		t.Fatal("GET /addresses returned empty Addresses")
	}
	for i, rawA := range addrs {
		a, ok := rawA.(J)
		if !ok {
			t.Errorf("Addresses[%d]: want object, got %T", i, rawA)
			continue
		}
		awhere := fmt.Sprintf("Addresses[%d]", i)
		iooNonEmptyStr(t, a, "ID", awhere)
		iooNonEmptyStr(t, a, "Email", awhere)
		iooIntIn(t, a, "Send", awhere, 0, 1)
		iooIntIn(t, a, "Receive", awhere, 0, 1)
		iooIntIn(t, a, "Status", awhere, 0, 1)
		iooIntIn(t, a, "Type", awhere, 1, 5)
		iooInt(t, a, "Order", awhere)
	}
}

// TestIOSOther_OrganizationsB2BCheck verifies GET /core/v4/organizations used
// by iOS B2BUserStatusStarter and TabbarSettingUpdater to read
// Organization.PlanName (docs/inventory/apple/other.md "GET /core/v4/organizations").
func TestIOSOther_OrganizationsB2BCheck(t *testing.T) {
	// Default server configuration (plan enabled): PlanName is a string.
	c, _ := newAlice(t)
	res := iooOK(t, c, "GET", "/core/v4/organizations", nil, nil)
	org := iooObj(t, res.body, "Organization", "GET /core/v4/organizations")
	if org != nil {
		iooNonEmptyStr(t, org, "PlanName", "Organization(default plan)")
	}

	// Single-user free server configuration: PlanName is nil (not a B2B plan).
	cFree, _ := newAliceWith(t, server.Config{Plan: "free"})
	resFree := iooOK(t, cFree, "GET", "/core/v4/organizations", nil, nil)
	orgFree := iooObj(t, resFree.body, "Organization", "GET /core/v4/organizations(free)")
	if orgFree != nil && orgFree["PlanName"] != nil {
		t.Errorf("free plan Organization.PlanName = %v, want nil", orgFree["PlanName"])
	}
}

// TestIOSOther_ContactsListAndPagination verifies GET /contacts/v4/contacts
// with Page and PageSize query parameters, strict PDContacts Contact decoding,
// and exact Total matching accumulated count so iOS pagination terminates
// (docs/inventory/apple/other.md "GET /contacts/v4/contacts").
func TestIOSOther_ContactsListAndPagination(t *testing.T) {
	c, _ := newAlice(t)

	grpID := c.ok("POST", "/core/v4/labels", J{"Name": "Team", "Type": 2, "Color": "#1DA583"})["Label"].(J)["ID"].(string)
	c1 := iooCreateContact(t, c, "Alpha One", "alpha@example.test")
	c2 := iooCreateContact(t, c, "Beta Two", "beta@example.test")
	c3 := iooCreateContact(t, c, "Gamma Three", "gamma@example.test")
	c.ok("PUT", "/contacts/v4/contacts/label", J{"LabelID": grpID, "ContactIDs": []string{c1}})

	// Standard iOS request: Page=0&PageSize=1000.
	res := iooOK(t, c, "GET", "/contacts/v4/contacts?Page=0&PageSize=1000", nil, nil)
	total := iooInt(t, res.body, "Total", "GET /contacts/v4/contacts")
	if total != 3 {
		t.Fatalf("Total = %d, want 3", total)
	}
	contacts := iooArr(t, res.body, "Contacts", "GET /contacts/v4/contacts")
	if len(contacts) != 3 {
		t.Fatalf("Contacts len = %d, want 3", len(contacts))
	}
	seenIDs := map[string]bool{}
	for i, raw := range contacts {
		ct, ok := raw.(J)
		if !ok {
			t.Errorf("Contacts[%d]: want object, got %T", i, raw)
			continue
		}
		cwhere := fmt.Sprintf("Contacts[%d]", i)
		id := iooNonEmptyStr(t, ct, "ID", cwhere)
		iooNonEmptyStr(t, ct, "Name", cwhere)
		iooNonEmptyStr(t, ct, "UID", cwhere)
		iooNum(t, ct, "CreateTime", cwhere)
		iooNum(t, ct, "ModifyTime", cwhere)
		lids := iooStrArr(t, ct, "LabelIDs", cwhere)
		if id == c1 && !slices.Contains(lids, grpID) {
			t.Errorf("contact %s LabelIDs = %v, want %q", c1, lids, grpID)
		}
		seenIDs[id] = true
	}
	for _, want := range []string{c1, c2, c3} {
		if !seenIDs[want] {
			t.Errorf("contact %s missing from listing", want)
		}
	}

	// Paginated loop terminates cleanly with accumulated count == Total.
	accumulated := 0
	for page := 0; page < 10; page++ {
		pr := iooOK(t, c, "GET", fmt.Sprintf("/contacts/v4/contacts?Page=%d&PageSize=2", page), nil, nil)
		pt := iooInt(t, pr.body, "Total", "contacts page")
		items := iooArr(t, pr.body, "Contacts", "contacts page")
		accumulated += len(items)
		if int64(accumulated) == pt {
			break
		}
		if len(items) == 0 {
			t.Fatalf("pagination stalled before reaching Total=%d (accumulated=%d)", pt, accumulated)
		}
	}
	if accumulated != 3 {
		t.Errorf("paginated contacts accumulated = %d, want 3", accumulated)
	}
}

// TestIOSOther_ContactEmailsList verifies GET /contacts/v4/contacts/emails
// with Page and PageSize, exact Total matching accumulated items, and every
// required PDContacts ContactEmail field including integer Defaults and
// IsProton (docs/inventory/apple/other.md "GET /contacts/v4/contacts/emails").
func TestIOSOther_ContactEmailsList(t *testing.T) {
	alice, _ := twoUsers(t)

	cBob := iooCreateContact(t, alice, "Bob Local", "bob@example.test")
	cExt := iooCreateContact(t, alice, "External User", "ext@outside.test", "ext2@outside.test")

	res := iooOK(t, alice, "GET", "/contacts/v4/contacts/emails?Page=0&PageSize=1000", nil, nil)
	total := iooInt(t, res.body, "Total", "GET /contacts/v4/contacts/emails")
	if total != 3 {
		t.Fatalf("Total = %d, want 3", total)
	}
	emails := iooArr(t, res.body, "ContactEmails", "GET /contacts/v4/contacts/emails")
	if len(emails) != 3 {
		t.Fatalf("ContactEmails len = %d, want 3", len(emails))
	}
	byEmail := map[string]J{}
	for i, raw := range emails {
		em, ok := raw.(J)
		if !ok {
			t.Errorf("ContactEmails[%d]: want object, got %T", i, raw)
			continue
		}
		ewhere := fmt.Sprintf("ContactEmails[%d]", i)
		iooNonEmptyStr(t, em, "ContactID", ewhere)
		addr := iooNonEmptyStr(t, em, "Email", ewhere)
		iooIntIn(t, em, "Defaults", ewhere, 0, 1)
		iooInt(t, em, "Order", ewhere)
		iooIntIn(t, em, "IsProton", ewhere, 0, 1)
		iooNum(t, em, "LastUsedTime", ewhere)
		byEmail[addr] = em
	}
	if bobRow := byEmail["bob@example.test"]; bobRow == nil || bobRow["ContactID"] != cBob || iooInt(t, bobRow, "IsProton", "bob email") != 1 {
		t.Errorf("bob contact email row = %v, want ContactID=%q IsProton=1", bobRow, cBob)
	}
	if extRow := byEmail["ext@outside.test"]; extRow == nil || extRow["ContactID"] != cExt || iooInt(t, extRow, "IsProton", "ext email") != 0 {
		t.Errorf("external contact email row = %v, want ContactID=%q IsProton=0", extRow, cExt)
	}

	// Verify pagination accumulates to Total exactly.
	accumulated := 0
	for page := 0; page < 10; page++ {
		pr := iooOK(t, alice, "GET", fmt.Sprintf("/contacts/v4/contacts/emails?Page=%d&PageSize=2", page), nil, nil)
		pt := iooInt(t, pr.body, "Total", "contact emails page")
		items := iooArr(t, pr.body, "ContactEmails", "contact emails page")
		accumulated += len(items)
		if int64(accumulated) == pt {
			break
		}
		if len(items) == 0 {
			t.Fatalf("contact email pagination stalled at %d / %d", accumulated, pt)
		}
	}
	if accumulated != 3 {
		t.Errorf("paginated contact emails accumulated = %d, want 3", accumulated)
	}
}

// TestIOSOther_ContactGroupLabels verifies GET /core/v4/labels?Type=2 used by
// PDContacts GroupLabelRequest, checking that only contact-group labels are
// returned with required ID, Name, Order and Color fields
// (docs/inventory/apple/other.md "GET /core/v4/labels").
func TestIOSOther_ContactGroupLabels(t *testing.T) {
	c, _ := newAlice(t)

	c.ok("POST", "/core/v4/labels", J{"Name": "InboxTag", "Type": 1, "Color": "#ff0000"})
	g1 := c.ok("POST", "/core/v4/labels", J{"Name": "Engineering", "Type": 2, "Color": "#1DA583"})["Label"].(J)["ID"].(string)
	g2 := c.ok("POST", "/core/v4/labels", J{"Name": "Design", "Type": 2, "Color": "#8080FF"})["Label"].(J)["ID"].(string)

	res := iooOK(t, c, "GET", "/core/v4/labels?Type=2", nil, nil)
	labels := iooArr(t, res.body, "Labels", "GET /core/v4/labels?Type=2")
	if len(labels) != 2 {
		t.Fatalf("Labels len = %d, want 2 (body: %s)", len(labels), res.raw)
	}
	seen := map[string]bool{}
	for i, raw := range labels {
		l, ok := raw.(J)
		if !ok {
			t.Errorf("Labels[%d]: want object, got %T", i, raw)
			continue
		}
		lwhere := fmt.Sprintf("Labels[%d]", i)
		id := iooNonEmptyStr(t, l, "ID", lwhere)
		iooNonEmptyStr(t, l, "Name", lwhere)
		iooInt(t, l, "Order", lwhere)
		iooNonEmptyStr(t, l, "Color", lwhere)
		seen[id] = true
	}
	if !seen[g1] || !seen[g2] {
		t.Errorf("expected contact groups %q and %q, got %v", g1, g2, seen)
	}
}

// TestIOSOther_PublicKeysLookup verifies GET /core/v4/keys/all?Email=...&InternalOnly=1
// as decoded by PDContacts PublicKeyRequest, including ProtonMX as JSON bool,
// IsProton as integer 1, Warnings as []string, and Address.Keys[] entries
// (docs/inventory/apple/other.md "GET /core/v4/keys/all").
func TestIOSOther_PublicKeysLookup(t *testing.T) {
	alice, _ := twoUsers(t)

	res := iooOK(t, alice, "GET", "/core/v4/keys/all?Email=bob@example.test&InternalOnly=1", nil, nil)
	if isP := iooInt(t, res.body, "IsProton", "keys/all"); isP != 1 {
		t.Errorf("IsProton = %d, want 1", isP)
	}
	iooBool(t, res.body, "ProtonMX", "keys/all")
	iooStrArr(t, res.body, "Warnings", "keys/all")
	addr := iooObj(t, res.body, "Address", "keys/all")
	if addr != nil {
		keys := iooArr(t, addr, "Keys", "keys/all.Address")
		if len(keys) == 0 {
			t.Fatal("Address.Keys is empty for bob@example.test")
		}
		for i, rawK := range keys {
			k, ok := rawK.(J)
			if !ok {
				t.Errorf("Address.Keys[%d]: want object, got %T", i, rawK)
				continue
			}
			kwhere := fmt.Sprintf("Address.Keys[%d]", i)
			flags := iooInt(t, k, "Flags", kwhere)
			if flags&3 != 3 {
				t.Errorf("%s.Flags = %d, want verify+encrypt bits (3) set", kwhere, flags)
			}
			pub := iooNonEmptyStr(t, k, "PublicKey", kwhere)
			if !strings.Contains(pub, "BEGIN PGP PUBLIC KEY BLOCK") {
				t.Errorf("%s.PublicKey is not armored PGP: %q", kwhere, pub)
			}
			iooInt(t, k, "Source", kwhere)
		}
	}

	// Unknown external email fails with non-2xx JSON error envelope.
	missing := iooDo(t, alice, "GET", "/core/v4/keys/all?Email=nobody@outside.test&InternalOnly=1", nil, nil)
	iooCheckErrorEnvelope(t, "keys/all unknown email", missing)
}

// TestIOSOther_ConnectivityPing verifies unauthenticated HEAD /core/v4/tests/ping
// (and /api/core/v4/tests/ping) sent with zero Proton headers, matching
// HostPingInteractor's raw URLSession.shared call
// (docs/inventory/apple/other.md "HEAD /core/v4/tests/ping").
func TestIOSOther_ConnectivityPing(t *testing.T) {
	c, _ := newServer(t)

	for _, path := range []string{"/core/v4/tests/ping", "/api/core/v4/tests/ping"} {
		req, err := http.NewRequest("HEAD", c.base+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Errorf("HEAD %s: status = %d, want 200", path, resp.StatusCode)
		}
		if len(body) != 0 {
			t.Errorf("HEAD %s: want empty body, got %d bytes", path, len(body))
		}
		iooCheckDateHeader(t, "HEAD "+path, resp.Header)
		iooCheckNoUpgradeHeaders(t, "HEAD "+path, resp.Header)
	}
}

// TestIOSOther_SessionForkExtensionChild verifies the iOS File Provider
// extension child-session flow: POST /auth/v4/sessions/forks (ChildClientID
// "iOSDrive", Independent 0, no Payload), GET /auth/v4/sessions/forks/{selector}
// authenticated with the parent Bearer session, and immediate child
// POST /auth/v4/refresh without UID in the JSON body
// (docs/inventory/apple/other.md "POST /auth/v4/sessions/forks",
// "GET /auth/v4/sessions/forks/{selector}"; docs/inventory/apple/protoncore.md).
func TestIOSOther_SessionForkExtensionChild(t *testing.T) {
	parent, _ := newAlice(t)

	push := iooOK(t, parent, "POST", "/auth/v4/sessions/forks", J{
		"ChildClientID": "iOSDrive",
		"Independent":   0,
	}, nil)
	selector := iooNonEmptyStr(t, push.body, "Selector", "push extension fork")

	// ProtonCore ChildSessionEndpoint sends the parent's Bearer + x-pm-uid.
	pull := iooOK(t, parent, "GET", "/auth/v4/sessions/forks/"+selector, nil, nil)
	childUID := iooNonEmptyStr(t, pull.body, "UID", "pull extension fork")
	childAccess := iooNonEmptyStr(t, pull.body, "AccessToken", "pull extension fork")
	childRefresh := iooNonEmptyStr(t, pull.body, "RefreshToken", "pull extension fork")
	iooNonEmptyStr(t, pull.body, "UserID", "pull extension fork")
	childScopes := iooStrArr(t, pull.body, "Scopes", "pull extension fork")
	if childUID == parent.uid {
		t.Errorf("child UID equals parent UID %q", childUID)
	}
	if !slices.Contains(childScopes, "drive") {
		t.Errorf("child Scopes = %v, want \"drive\"", childScopes)
	}

	// ProtonCore immediately refreshes the child session without UID in body.
	child := parent.as(childUID, childAccess)
	ref := iooOK(t, child, "POST", "/auth/v4/refresh", J{
		"ResponseType": "token",
		"GrantType":    "refresh_token",
		"RefreshToken": childRefresh,
		"RedirectURI":  "http://protonmail.ch",
	}, nil)
	newAccess := iooNonEmptyStr(t, ref.body, "AccessToken", "child refresh")
	iooNonEmptyStr(t, ref.body, "RefreshToken", "child refresh")
	if tt := iooNonEmptyStr(t, ref.body, "TokenType", "child refresh"); tt != "Bearer" {
		t.Errorf("child refresh TokenType = %q, want Bearer", tt)
	}
	refScopes := iooStrArr(t, ref.body, "Scopes", "child refresh")
	if !slices.Contains(refScopes, "drive") {
		t.Errorf("child refresh Scopes = %v, want \"drive\"", refScopes)
	}

	childRefreshed := parent.as(childUID, newAccess)
	iooOK(t, childRefreshed, "GET", "/users", nil, nil)

	// Dependent fork ends when parent signs out via DELETE /auth/v4.
	iooOK(t, parent, "DELETE", "/auth/v4", nil, nil)
	afterLogout := iooDo(t, childRefreshed, "GET", "/users", nil, nil)
	if afterLogout.status != http.StatusUnauthorized {
		t.Errorf("dependent child after parent logout: status = %d, want 401", afterLogout.status)
	}
}

// TestIOSOther_SessionForkWebHandoff verifies the web hand-off fork flow used
// for Proton Docs, Account Lite and Web Drive: opaque base64 Payload stored
// verbatim on push, returned verbatim on pull, and single-use selector
// (docs/inventory/apple/other.md "POST /auth/v4/sessions/forks").
func TestIOSOther_SessionForkWebHandoff(t *testing.T) {
	parent, _ := newAlice(t)

	opaquePayload := base64.StdEncoding.EncodeToString([]byte("aes-gcm-ciphertext-for-docs"))
	push := iooOK(t, parent, "POST", "/auth/v4/sessions/forks", J{
		"ChildClientID": "web-docs",
		"Independent":   0,
		"Payload":       opaquePayload,
	}, nil)
	selector := iooNonEmptyStr(t, push.body, "Selector", "web fork push")

	anon := parent.as("", "")
	pull := iooOK(t, anon, "GET", "/auth/v4/sessions/forks/"+selector, nil, nil)
	if got := iooStr(t, pull.body, "Payload", "web fork pull"); got != opaquePayload {
		t.Errorf("Payload = %q, want %q", got, opaquePayload)
	}
	iooNonEmptyStr(t, pull.body, "UID", "web fork pull")
	iooNonEmptyStr(t, pull.body, "AccessToken", "web fork pull")
	iooNonEmptyStr(t, pull.body, "RefreshToken", "web fork pull")
	iooNonEmptyStr(t, pull.body, "UserID", "web fork pull")
	iooStrArr(t, pull.body, "Scopes", "web fork pull")

	// Selector must be single-use.
	replay := iooDo(t, anon, "GET", "/auth/v4/sessions/forks/"+selector, nil, nil)
	iooCheckErrorEnvelope(t, "web fork replay", replay)
}

// TestIOSOther_TelemetryPushAndBugReport verifies the telemetry, observability,
// APNs push registration and multipart bug-report endpoints called by iOS
// (docs/inventory/apple/other.md "POST /data/v1/stats/multiple",
// "POST /data/v1/metrics", "POST /core/v4/devices", "POST /core/v4/reports/bug";
// docs/inventory/apple.md item 13).
func TestIOSOther_TelemetryPushAndBugReport(t *testing.T) {
	c, _ := newAlice(t)

	iooOK(t, c, "POST", "/data/v1/stats/multiple", J{
		"EventInfo": []J{{
			"MeasurementGroup": "drive.any.photos",
			"Event":            "upload.done",
			"Values":           J{"duration": 1.25},
			"Dimensions":       J{"result": "success"},
		}},
	}, nil)

	iooOK(t, c, "POST", "/data/v1/metrics", J{
		"Metrics": []J{{
			"Name":    "drive_ios_upload_total",
			"Version": 1,
			"Data":    J{"Value": 1, "Labels": J{"status": "success"}},
		}},
	}, nil)

	iooOK(t, c, "POST", "/core/v4/devices", J{
		"DeviceToken": "deadbeef0123456789",
		"Environment": 16,
		"PublicKey":   "-----BEGIN PGP PUBLIC KEY BLOCK-----\ntest\n-----END PGP PUBLIC KEY BLOCK-----",
	}, nil)

	// iOS BugReportService uploads multipart/form-data with form fields + log file.
	buf := &bytes.Buffer{}
	mw := multipart.NewWriter(buf)
	for k, v := range map[string]string{
		"OS":            "iOS",
		"OSVersion":     "18.0",
		"Client":        "ProtonDrive",
		"ClientVersion": "ios-drive@3.1.0+1",
		"ClientType":    "1",
		"Title":         "Sync issue",
		"Description":   "Logs attached",
		"Username":      "alice",
		"Email":         "alice@example.test",
	} {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	fw, err := mw.CreateFormFile("drive.log", "drive.log")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write([]byte("sample ios log line\n")); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}

	req, err := http.NewRequest("POST", c.base+"/core/v4/reports/bug", buf)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range iooDefaultHeaders() {
		req.Header.Set(k, v)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("x-pm-uid", c.uid)
	req.Header.Set("Authorization", "Bearer "+c.tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	iooCheckNoUpgradeHeaders(t, "POST /core/v4/reports/bug", resp.Header)
	out := J{}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("bug report response not JSON: %v (raw: %s)", err, raw)
	}
	iooCheckSuccessEnvelope(t, "POST /core/v4/reports/bug", iooResp{
		status: resp.StatusCode, header: resp.Header, body: out, raw: raw,
	}, 1000)
}

// TestIOSOther_TransportEnvelopeAndHeaders verifies the transport rules from
// docs/inventory/apple.md item 7 and docs/inventory/apple/transport-crypto.md:
// only HTTP 200 with Code 1000 or 1001 on success, no Error/ErrorDescription on
// success, non-2xx JSON errors on failures, application/json Content-Type, valid
// Date header, no upgrade-requirement headers, and no 5003/5005/9001/9101 codes
// on ordinary iOS calls.
func TestIOSOther_TransportEnvelopeAndHeaders(t *testing.T) {
	c, v, root := setup(t)
	folderID := c.folder(v, root, "env-test")
	shareID := c.ok("GET", "/drive/volumes/"+v, nil)["Volume"].(J)["Share"].(J)["ShareID"].(string)

	// Single-result endpoints: strictly HTTP 200 + Code 1000, no Error/ErrorDescription.
	singlePaths := []string{
		"/feature/v2/frontend",
		"/core/v4/features/RatingIOSDrive",
		"/users",
		"/addresses",
		"/keys/salts",
		"/core/v4/settings",
		"/core/v4/events/latest",
		"/contacts/v4/contacts?Page=0&PageSize=1000",
		"/contacts/v4/contacts/emails?Page=0&PageSize=1000",
		"/core/v4/labels?Type=2",
		"/drive/volumes",
		"/drive/volumes/" + v + "/events/latest",
	}
	for _, p := range singlePaths {
		r := iooDo(t, c, "GET", p, nil, nil)
		iooCheckSuccessEnvelope(t, "GET "+p, r, 1000)
	}

	// Multi-response endpoint: strictly HTTP 200 + Code 1001, no Error/ErrorDescription.
	multi := iooDo(t, c, "POST", "/drive/v2/volumes/"+v+"/trash_multiple", J{"LinkIDs": []string{folderID}}, nil)
	iooCheckSuccessEnvelope(t, "POST trash_multiple", multi, 1001)

	// Failure responses: non-2xx with JSON {Code, Error}, never 200, never
	// 5003/5005/9001/9101, and never upgrade-requirement headers.
	notFound := iooDo(t, c, "GET", "/drive/shares/"+shareID+"/links/no-such-link", nil, nil)
	iooCheckErrorEnvelope(t, "missing link", notFound)

	unauth := iooDo(t, c.as("", ""), "GET", "/users", nil, nil)
	if unauth.status != http.StatusUnauthorized {
		t.Errorf("unauthenticated GET /users: status = %d, want 401", unauth.status)
	}
	iooCheckErrorEnvelope(t, "unauth GET /users", unauth)
}

// TestIOSOther_ExpiredToken401AndRefresh verifies apple.md item 7 and
// transport-crypto.md ("Status and code handling"): an expired access token
// returns HTTP 401 without dropping the session, POST /auth/v4/refresh works
// with iOS RefreshEndpoint's body (no UID field in body; UID in x-pm-uid
// header) and returns all required RefreshResponse fields, retrying the call
// succeeds, and an invalid refresh token returns HTTP 400 or 422.
func TestIOSOther_ExpiredToken401AndRefresh(t *testing.T) {
	c, st := newServer(t)
	if _, err := account.Create(st, account.Params{
		Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 64 << 20,
	}); err != nil {
		t.Fatal(err)
	}
	status, loginRes := c.login("alice", "correct horse")
	if status != http.StatusOK {
		t.Fatalf("login failed: %d %v", status, loginRes)
	}
	c.bootstrap()
	oldAccess := c.tok
	oldRefresh := loginRes["RefreshToken"].(string)

	// Expire access token directly in the store.
	res, err := st.DB.Exec(`UPDATE sessions SET access_expires=? WHERE uid=?`, store.Now()-60, c.uid)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		t.Fatalf("expire access token: rows=%d err=%v", n, err)
	}

	// Authenticated calls must return HTTP 401.
	for _, p := range []string{"/users", "/drive/volumes"} {
		r := iooDo(t, c, "GET", p, nil, nil)
		if r.status != http.StatusUnauthorized {
			t.Fatalf("GET %s with expired token: status = %d, want 401 (body: %s)", p, r.status, r.raw)
		}
		iooCheckErrorEnvelope(t, "expired GET "+p, r)
	}

	// iOS RefreshEndpoint sends expired Bearer + x-pm-uid header and omits UID from JSON body.
	ref := iooOK(t, c, "POST", "/auth/v4/refresh", J{
		"ResponseType": "token",
		"GrantType":    "refresh_token",
		"RefreshToken": oldRefresh,
		"RedirectURI":  "http://protonmail.ch",
	}, nil)
	newAccess := iooNonEmptyStr(t, ref.body, "AccessToken", "refresh")
	newRefresh := iooNonEmptyStr(t, ref.body, "RefreshToken", "refresh")
	if tt := iooNonEmptyStr(t, ref.body, "TokenType", "refresh"); tt != "Bearer" {
		t.Errorf("refresh TokenType = %q, want Bearer", tt)
	}
	scopes := iooStrArr(t, ref.body, "Scopes", "refresh")
	if !slices.Contains(scopes, "drive") {
		t.Errorf("refresh Scopes = %v, want \"drive\"", scopes)
	}
	if newAccess == oldAccess || newRefresh == oldRefresh {
		t.Errorf("refresh did not rotate both tokens")
	}

	// Retrying the original calls with the refreshed token succeeds.
	refreshed := c.as(c.uid, newAccess)
	iooOK(t, refreshed, "GET", "/users", nil, nil)
	iooOK(t, refreshed, "GET", "/drive/volumes", nil, nil)

	// Invalid refresh token returns HTTP 400 or 422 (the statuses that trigger iOS logout).
	badRef := iooDo(t, refreshed, "POST", "/auth/v4/refresh", J{
		"ResponseType": "token",
		"GrantType":    "refresh_token",
		"RefreshToken": "not-a-valid-refresh-token",
		"RedirectURI":  "http://protonmail.ch",
	}, nil)
	if badRef.status != http.StatusBadRequest && badRef.status != http.StatusUnprocessableEntity {
		t.Errorf("invalid refresh status = %d, want 400 or 422 (body: %s)", badRef.status, badRef.raw)
	}
	iooCheckErrorEnvelope(t, "invalid refresh", badRef)
}

// TestIOSOther_APIPrefix verifies that the entire iOS API surface answers
// under the /api prefix that ProtonCore's Environment.custom("example.com")
// prepends to every path (docs/inventory/apple.md item 1,
// docs/inventory/apple/transport-crypto.md "Does a custom environment already exist?",
// docs/inventory/apple/other.md "Transport facts").
func TestIOSOther_APIPrefix(t *testing.T) {
	baseClient, st := newServer(t)
	if _, err := account.Create(st, account.Params{
		Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 64 << 20,
	}); err != nil {
		t.Fatal(err)
	}

	// Unauthenticated ping under /api.
	pingReq, err := http.NewRequest("HEAD", baseClient.base+"/api/core/v4/tests/ping", nil)
	if err != nil {
		t.Fatal(err)
	}
	pingResp, err := http.DefaultClient.Do(pingReq)
	if err != nil {
		t.Fatal(err)
	}
	pingResp.Body.Close()
	if pingResp.StatusCode != http.StatusOK {
		t.Fatalf("HEAD /api/core/v4/tests/ping: status = %d, want 200", pingResp.StatusCode)
	}
	iooCheckNoUpgradeHeaders(t, "HEAD /api/core/v4/tests/ping", pingResp.Header)

	// Guest session & SRP modulus under /api.
	guestRes := iooOK(t, baseClient, "POST", "/api/auth/v4/sessions", J{}, nil)
	guest := baseClient.as(
		iooNonEmptyStr(t, guestRes.body, "UID", "/api guest"),
		iooNonEmptyStr(t, guestRes.body, "AccessToken", "/api guest"),
	)
	modRes := iooOK(t, guest, "GET", "/api/auth/modulus", nil, nil)
	iooNonEmptyStr(t, modRes.body, "Modulus", "/api modulus")
	iooNonEmptyStr(t, modRes.body, "ModulusID", "/api modulus")

	// Full SRP login under /api/core/v4/auth/info + /api/auth/v4.
	info := iooOK(t, guest, "POST", "/api/core/v4/auth/info", J{"Username": "alice", "Intent": "Proton"}, nil).body
	auth, err := srp.NewAuth(
		int(iooInt(t, info, "Version", "/api auth/info")),
		"alice",
		[]byte("correct horse"),
		iooNonEmptyStr(t, info, "Salt", "/api auth/info"),
		iooNonEmptyStr(t, info, "Modulus", "/api auth/info"),
		iooNonEmptyStr(t, info, "ServerEphemeral", "/api auth/info"),
	)
	if err != nil {
		t.Fatal(err)
	}
	proofs, err := auth.GenerateProofs(2048)
	if err != nil {
		t.Fatal(err)
	}
	loginRes := iooOK(t, guest, "POST", "/api/auth/v4", J{
		"Username":        "alice",
		"SRPSession":      iooNonEmptyStr(t, info, "SRPSession", "/api auth/info"),
		"ClientEphemeral": base64.StdEncoding.EncodeToString(proofs.ClientEphemeral),
		"ClientProof":     base64.StdEncoding.EncodeToString(proofs.ClientProof),
	}, nil).body
	if iooNonEmptyStr(t, loginRes, "ServerProof", "/api login") != base64.StdEncoding.EncodeToString(proofs.ExpectedServerProof) {
		t.Fatal("/api/auth/v4 ServerProof mismatch")
	}
	c := baseClient.as(
		iooNonEmptyStr(t, loginRes, "UID", "/api login"),
		iooNonEmptyStr(t, loginRes, "AccessToken", "/api login"),
	)
	refreshTok := iooNonEmptyStr(t, loginRes, "RefreshToken", "/api login")

	// Bootstrap volume, then exercise every iOS subsystem under /api.
	v, _ := c.bootstrap()

	iooOK(t, c, "GET", "/api/feature/v2/frontend", nil, nil)
	iooOK(t, c, "GET", "/api/core/v4/features/RatingIOSDrive", nil, nil)
	iooOK(t, c, "PUT", "/api/core/v4/features/RatingIOSDrive/value", J{"Value": false}, nil)
	iooCheckUser(t, iooObj(t, iooOK(t, c, "GET", "/api/users", nil, nil).body, "User", "/api/users"), "/api/users.User")
	iooOK(t, c, "GET", "/api/addresses", nil, nil)
	iooOK(t, c, "GET", "/api/keys/salts", nil, nil)
	iooCheckUserSettings(t, iooObj(t, iooOK(t, c, "GET", "/api/core/v4/settings", nil, nil).body, "UserSettings", "/api/core/v4/settings"), "/api/core/v4/settings")
	iooOK(t, c, "GET", "/api/core/v4/organizations", nil, nil)

	coreCur := iooNonEmptyStr(t, iooOK(t, c, "GET", "/api/core/v4/events/latest", nil, nil).body, "EventID", "/api core latest")
	iooOK(t, c, "GET", "/api/core/v5/events/"+coreCur, nil, nil)

	iooOK(t, c, "GET", "/api/contacts/v4/contacts?Page=0&PageSize=1000", nil, nil)
	iooOK(t, c, "GET", "/api/contacts/v4/contacts/emails?Page=0&PageSize=1000", nil, nil)
	iooOK(t, c, "GET", "/api/core/v4/labels?Type=2", nil, nil)
	iooOK(t, c, "GET", "/api/core/v4/keys/all?Email=alice@example.test&InternalOnly=1", nil, nil)

	iooOK(t, c, "GET", "/api/drive/volumes", nil, nil)
	volCur := iooNonEmptyStr(t, iooOK(t, c, "GET", "/api/drive/volumes/"+v+"/events/latest", nil, nil).body, "EventID", "/api vol latest")
	iooCheckVolumeEventsPage(t, iooOK(t, c, "GET", "/api/drive/volumes/"+v+"/events/"+volCur, nil, nil).body, "/api vol events")

	// Session fork + child pull + refresh under /api.
	sel := iooNonEmptyStr(t, iooOK(t, c, "POST", "/api/auth/v4/sessions/forks", J{
		"ChildClientID": "iOSDrive", "Independent": 0,
	}, nil).body, "Selector", "/api fork push")
	iooOK(t, c, "GET", "/api/auth/v4/sessions/forks/"+sel, nil, nil)

	refRes := iooOK(t, c, "POST", "/api/auth/v4/refresh", J{
		"ResponseType": "token",
		"GrantType":    "refresh_token",
		"RefreshToken": refreshTok,
		"RedirectURI":  "http://protonmail.ch",
	}, nil).body
	c = c.as(c.uid, iooNonEmptyStr(t, refRes, "AccessToken", "/api refresh"))

	// Telemetry and push stubs under /api.
	iooOK(t, c, "POST", "/api/data/v1/stats/multiple", J{"EventInfo": []J{}}, nil)
	iooOK(t, c, "POST", "/api/data/v1/metrics", J{"Metrics": []J{}}, nil)
	iooOK(t, c, "POST", "/api/core/v4/devices", J{"DeviceToken": "tok", "Environment": 16, "PublicKey": "pk"}, nil)

	// Sign out under /api invalidates the session.
	iooOK(t, c, "DELETE", "/api/auth/v4", nil, nil)
	if after := iooDo(t, c, "GET", "/api/users", nil, nil); after.status != http.StatusUnauthorized {
		t.Errorf("GET /api/users after DELETE /api/auth/v4: status = %d, want 401", after.status)
	}
}
