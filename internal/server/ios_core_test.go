package server_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ProtonMail/go-srp"
	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

type iocResp struct {
	status int
	header http.Header
	body   J
	raw    []byte
}

// iocCall sends a request carrying the default headers ProtonCore iOS sets on
// every call (docs/inventory/apple/protoncore.md, section 0.3).
func iocCall(t *testing.T, base, method, path string, body any, headers map[string]string) iocResp {
	t.Helper()
	var rd io.Reader
	var rawReq []byte
	if body != nil {
		var err error
		rawReq, err = json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal %s %s: %v", method, path, err)
		}
		rd = bytes.NewReader(rawReq)
	}
	req, err := http.NewRequest(method, base+path, rd)
	if err != nil {
		t.Fatalf("new request %s %s: %v", method, path, err)
	}
	req.Header.Set("x-pm-appversion", "ios-drive@3.1.0+1")
	req.Header.Set("User-Agent", "ProtonDrive/3 (iOS 18.0; iPhone)")
	req.Header.Set("x-pm-locale", "en_US")
	req.Header.Set("Accept", "application/vnd.protonmail.v1+json")
	if rawReq != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s %s: %v", method, path, err)
	}
	out := J{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil || out == nil {
			out = J{}
		}
	}
	return iocResp{status: resp.StatusCode, header: resp.Header, body: out, raw: raw}
}

func iocAuthHeaders(uid, tok string) map[string]string {
	return map[string]string{
		"x-pm-uid":      uid,
		"Authorization": "Bearer " + tok,
	}
}

func iocWithHeaders(base, extra map[string]string) map[string]string {
	out := make(map[string]string, len(base)+len(extra))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func iocChallengePayload() J {
	return J{
		"drive-ios-v4-challenge-0": J{
			"Version":     "4",
			"AppLanguage": "en_US",
		},
	}
}

func iocSignedKeyList() J {
	return J{
		"Data":      `[{"Fingerprint":"0000000000000000000000000000000000000000","SHA256Fingerprints":["0000000000000000000000000000000000000000000000000000000000000000"],"Primary":1,"Flags":3}]`,
		"Signature": "-----BEGIN PGP SIGNATURE-----\nfake\n-----END PGP SIGNATURE-----",
	}
}

func iocCheckHeaders(t *testing.T, r iocResp) {
	t.Helper()
	dateHdr := r.header.Get("Date")
	if dateHdr == "" {
		t.Errorf("missing Date response header")
	} else if _, err := http.ParseTime(dateHdr); err != nil {
		t.Errorf("invalid Date response header %q: %v", dateHdr, err)
	}
	if v := r.header.Get("x-pm-drive-requirements"); v != "" {
		t.Errorf("must not send x-pm-drive-requirements header, got %q", v)
	}
	if v := r.header.Get("x-pm-drive-platform-requirements"); v != "" {
		t.Errorf("must not send x-pm-drive-platform-requirements header, got %q", v)
	}
}

// iocCheckEnvelope enforces ProtonCore's success envelope rules
// (docs/inventory/apple.md item 7; protoncore.md sections 0.2, 0.3, 0.4).
func iocCheckEnvelope(t *testing.T, r iocResp) {
	t.Helper()
	if r.status != http.StatusOK {
		t.Fatalf("HTTP status = %d, want 200 (body: %s)", r.status, r.raw)
	}
	if ct := r.header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	iocCheckHeaders(t, r)
	apiCode := iocRequireNumber(t, r.body, "Code")
	if apiCode != 1000 && apiCode != 1001 {
		t.Fatalf("Code = %v, want 1000 or 1001 (body: %s)", apiCode, r.raw)
	}
	if _, hasErr := r.body["Error"]; hasErr {
		t.Errorf("success response must not contain Error key (body: %s)", r.raw)
	}
}

func iocCheckExactCode1000(t *testing.T, r iocResp) {
	t.Helper()
	iocCheckEnvelope(t, r)
	if apiCode := iocRequireNumber(t, r.body, "Code"); apiCode != 1000 {
		t.Fatalf("Code = %v, want exact 1000 (body: %s)", apiCode, r.raw)
	}
}

func iocCheckErrorEnvelope(t *testing.T, r iocResp, wantStatus int, wantCode float64) {
	t.Helper()
	if r.status != wantStatus {
		t.Fatalf("HTTP status = %d, want %d (body: %s)", r.status, wantStatus, r.raw)
	}
	if ct := r.header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	iocCheckHeaders(t, r)
	if apiCode := iocRequireNumber(t, r.body, "Code"); apiCode != wantCode {
		t.Fatalf("Code = %v, want %v (body: %s)", apiCode, wantCode, r.raw)
	}
	iocRequireNonEmptyString(t, r.body, "Error")
}

func iocRequireString(t *testing.T, obj J, field string) string {
	t.Helper()
	v, ok := obj[field]
	if !ok {
		t.Fatalf("missing required string field %q in %v", field, obj)
	}
	s, ok := v.(string)
	if !ok {
		t.Fatalf("field %q has JSON type %T (%v), want string", field, v, v)
	}
	return s
}

func iocRequireNonEmptyString(t *testing.T, obj J, field string) string {
	t.Helper()
	s := iocRequireString(t, obj, field)
	if s == "" {
		t.Fatalf("field %q is empty string in %v", field, obj)
	}
	return s
}

func iocRequireNumber(t *testing.T, obj J, field string) float64 {
	t.Helper()
	v, ok := obj[field]
	if !ok {
		t.Fatalf("missing required number field %q in %v", field, obj)
	}
	n, ok := v.(float64)
	if !ok {
		t.Fatalf("field %q has JSON type %T (%v), want number", field, v, v)
	}
	return n
}

func iocRequireIntRange(t *testing.T, obj J, field string, lo, hi int64) int64 {
	t.Helper()
	n := iocRequireNumber(t, obj, field)
	if n != math.Trunc(n) {
		t.Fatalf("field %q = %v, want whole integer", field, n)
	}
	v := int64(n)
	if v < lo || v > hi {
		t.Fatalf("field %q = %d, want in [%d, %d]", field, v, lo, hi)
	}
	return v
}

func iocRequireBool(t *testing.T, obj J, field string) bool {
	t.Helper()
	v, ok := obj[field]
	if !ok {
		t.Fatalf("missing required bool field %q in %v", field, obj)
	}
	b, ok := v.(bool)
	if !ok {
		t.Fatalf("field %q has JSON type %T (%v), want bool", field, v, v)
	}
	return b
}

func iocRequireArray(t *testing.T, obj J, field string) []any {
	t.Helper()
	v, ok := obj[field]
	if !ok {
		t.Fatalf("missing required array field %q in %v", field, obj)
	}
	arr, ok := v.([]any)
	if !ok {
		t.Fatalf("field %q has JSON type %T (%v), want array", field, v, v)
	}
	return arr
}

func iocRequireStringArray(t *testing.T, obj J, field string) []string {
	t.Helper()
	arr := iocRequireArray(t, obj, field)
	out := make([]string, len(arr))
	for i, el := range arr {
		s, ok := el.(string)
		if !ok {
			t.Fatalf("field %q[%d] has JSON type %T (%v), want string", field, i, el, el)
		}
		out[i] = s
	}
	return out
}

func iocRequireObject(t *testing.T, obj J, field string) J {
	t.Helper()
	v, ok := obj[field]
	if !ok {
		t.Fatalf("missing required object field %q in %v", field, obj)
	}
	sub, ok := v.(J)
	if !ok {
		t.Fatalf("field %q has JSON type %T (%v), want object", field, v, v)
	}
	return sub
}

func iocRequireByteArray(t *testing.T, obj J, field string) []byte {
	t.Helper()
	arr := iocRequireArray(t, obj, field)
	if len(arr) == 0 {
		t.Fatalf("field %q is empty, want non-empty byte array", field)
	}
	out := make([]byte, len(arr))
	for i, el := range arr {
		n, ok := el.(float64)
		if !ok || n != math.Trunc(n) || n < 0 || n > 255 {
			t.Fatalf("field %q[%d] = %T(%v), want integer byte 0..255", field, i, el, el)
		}
		out[i] = byte(n)
	}
	return out
}

func iocRequireBase64(t *testing.T, obj J, field string, wantLen int) []byte {
	t.Helper()
	s := iocRequireNonEmptyString(t, obj, field)
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatalf("field %q = %q is not valid base64: %v", field, s, err)
	}
	if wantLen > 0 && len(b) != wantLen {
		t.Fatalf("field %q decoded length = %d, want %d", field, len(b), wantLen)
	}
	return b
}

func iocEqualJSON(t *testing.T, label string, a, b J) {
	t.Helper()
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("%s: JSON responses differ:\n  got:  %v\n  want: %v", label, a, b)
	}
}

func iocSameKeys(t *testing.T, label string, a, b J) {
	t.Helper()
	if len(a) != len(b) {
		t.Fatalf("%s: key count differs (%d vs %d): %v vs %v", label, len(a), len(b), a, b)
	}
	for k := range a {
		if _, ok := b[k]; !ok {
			t.Fatalf("%s: key %q missing in twin response (%v vs %v)", label, k, a, b)
		}
	}
}

func iocCheckKey(t *testing.T, k J, requireAddressFields bool) {
	t.Helper()
	iocRequireNonEmptyString(t, k, "ID")
	iocRequireNonEmptyString(t, k, "PrivateKey")
	iocRequireIntRange(t, k, "Version", 1, 10)
	iocRequireIntRange(t, k, "Primary", 0, 1)
	iocRequireIntRange(t, k, "Active", 0, 1)
	if requireAddressFields {
		iocRequireIntRange(t, k, "Flags", 0, 15)
		iocRequireNonEmptyString(t, k, "Token")
		iocRequireNonEmptyString(t, k, "Signature")
	}
}

// iocCheckUser asserts every required User field and JSON type from
// docs/inventory/apple/protoncore.md section 3 (GET /users).
func iocCheckUser(t *testing.T, u J) {
	t.Helper()
	iocRequireNonEmptyString(t, u, "ID")
	iocRequireNumber(t, u, "UsedSpace")
	iocRequireNonEmptyString(t, u, "Currency")
	iocRequireNumber(t, u, "Credit")
	if iocRequireNumber(t, u, "MaxSpace") <= 0 {
		t.Errorf("User.MaxSpace <= 0: %v", u["MaxSpace"])
	}
	if iocRequireNumber(t, u, "MaxUpload") <= 0 {
		t.Errorf("User.MaxUpload <= 0: %v", u["MaxUpload"])
	}
	iocRequireIntRange(t, u, "Role", 0, 2)
	iocRequireIntRange(t, u, "Private", 0, 1)
	iocRequireNumber(t, u, "Subscribed")
	iocRequireNumber(t, u, "Services")
	iocRequireNumber(t, u, "Delinquent")
	keys := iocRequireArray(t, u, "Keys")
	for i, el := range keys {
		k, ok := el.(J)
		if !ok {
			t.Fatalf("User.Keys[%d] has JSON type %T, want object", i, el)
		}
		iocCheckKey(t, k, false)
	}
	if _, ok := u["Name"]; ok {
		iocRequireString(t, u, "Name")
	}
	if _, ok := u["Email"]; ok {
		iocRequireString(t, u, "Email")
	}
	if _, ok := u["DisplayName"]; ok {
		iocRequireString(t, u, "DisplayName")
	}
	if _, ok := u["CreateTime"]; ok {
		iocRequireNumber(t, u, "CreateTime")
	}
	if _, ok := u["Flags"]; ok {
		flags := iocRequireObject(t, u, "Flags")
		iocRequireBool(t, flags, "sso")
		iocRequireBool(t, flags, "has-temporary-password")
		iocRequireBool(t, flags, "has-a-byoe-address")
	}
}

// iocCheckAddress asserts every required Address field and JSON type from
// docs/inventory/apple/protoncore.md section 3 (GET /addresses).
func iocCheckAddress(t *testing.T, a J) {
	t.Helper()
	iocRequireNonEmptyString(t, a, "ID")
	iocRequireNonEmptyString(t, a, "Email")
	iocRequireIntRange(t, a, "Send", 0, 1)
	iocRequireIntRange(t, a, "Receive", 0, 1)
	iocRequireIntRange(t, a, "Status", 0, 1)
	iocRequireIntRange(t, a, "Type", 1, 5)
	iocRequireNumber(t, a, "Order")
	if _, ok := a["HasKeys"]; ok {
		iocRequireIntRange(t, a, "HasKeys", 0, 1)
	}
	if _, ok := a["Keys"]; ok {
		keys := iocRequireArray(t, a, "Keys")
		for i, el := range keys {
			k, ok := el.(J)
			if !ok {
				t.Fatalf("Address.Keys[%d] has JSON type %T, want object", i, el)
			}
			iocCheckKey(t, k, true)
		}
	}
}

// iocCheckKeySalts asserts GET /keys/salts required fields and 16-byte KeySalt
// format (docs/inventory/apple/protoncore.md sections 1 and 3).
func iocCheckKeySalts(t *testing.T, body J) []any {
	t.Helper()
	salts := iocRequireArray(t, body, "KeySalts")
	for i, el := range salts {
		entry, ok := el.(J)
		if !ok {
			t.Fatalf("KeySalts[%d] has JSON type %T, want object", i, el)
		}
		iocRequireNonEmptyString(t, entry, "ID")
		if rawSalt, hasSalt := entry["KeySalt"]; hasSalt && rawSalt != nil {
			s := iocRequireString(t, entry, "KeySalt")
			if s != "" {
				iocRequireBase64(t, entry, "KeySalt", 16)
			}
		}
	}
	return salts
}

// iocCheckUserSettings asserts every required UserSettings field and JSON type
// decoded by ProtonCore SettingsEndpoint and Drive's PMEventsManager
// (docs/inventory/apple/protoncore.md section 3; apple/other.md).
func iocCheckUserSettings(t *testing.T, body J) J {
	t.Helper()
	us := iocRequireObject(t, body, "UserSettings")
	pw := iocRequireObject(t, us, "Password")
	iocRequireIntRange(t, pw, "Mode", 1, 2)

	tf := iocRequireObject(t, us, "2FA")
	iocRequireIntRange(t, tf, "Enabled", 0, 3)
	iocRequireNumber(t, tf, "Allowed")
	iocRequireArray(t, tf, "U2FKeys")
	regKeys := iocRequireArray(t, tf, "RegisteredKeys")
	for i, el := range regKeys {
		rk, ok := el.(J)
		if !ok {
			t.Fatalf("UserSettings.2FA.RegisteredKeys[%d] has JSON type %T, want object", i, el)
		}
		iocRequireNonEmptyString(t, rk, "AttestationFormat")
		iocRequireByteArray(t, rk, "CredentialID")
		iocRequireNonEmptyString(t, rk, "Name")
	}

	for _, numField := range []string{
		"News", "LogAuth", "Density", "ThemeType", "WeekStart",
		"DateFormat", "TimeFormat", "Welcome", "WelcomeFlag", "EarlyAccess",
		"Telemetry", "CrashReports", "DeviceRecovery", "TOTP",
	} {
		iocRequireNumber(t, us, numField)
	}
	iocRequireIntRange(t, us, "PasswordMode", 1, 2)
	iocRequireString(t, us, "Locale")
	iocRequireString(t, us, "InvoiceText")

	flags := iocRequireObject(t, us, "Flags")
	iocRequireNumber(t, flags, "Welcomed")
	iocRequireNumber(t, flags, "EdmOptOut")

	ref := iocRequireObject(t, us, "Referral")
	iocRequireString(t, ref, "Link")
	iocRequireBool(t, ref, "Eligible")
	return us
}

// iocCheckFeatureFlags checks GET /feature/v2/frontend Unleash response shape
// (docs/inventory/apple/protoncore.md section 6; apple/other.md).
func iocCheckFeatureFlags(t *testing.T, body J) {
	t.Helper()
	toggles := iocRequireArray(t, body, "toggles")
	for i, el := range toggles {
		tg, ok := el.(J)
		if !ok {
			t.Fatalf("toggles[%d] has JSON type %T, want object", i, el)
		}
		iocRequireNonEmptyString(t, tg, "name")
		iocRequireBool(t, tg, "enabled")
		iocRequireBool(t, tg, "impressionData")
		if v, hasVar := tg["variant"]; hasVar && v != nil {
			vr := iocRequireObject(t, tg, "variant")
			iocRequireString(t, vr, "name")
			iocRequireBool(t, vr, "enabled")
		}
	}
}

func iocUnauthSession(t *testing.T, base string) (uid, access, refresh string) {
	t.Helper()
	r := iocCall(t, base, "POST", "/auth/v4/sessions", J{"Payload": iocChallengePayload()}, nil)
	iocCheckEnvelope(t, r)
	uid = iocRequireNonEmptyString(t, r.body, "UID")
	access = iocRequireNonEmptyString(t, r.body, "AccessToken")
	refresh = iocRequireNonEmptyString(t, r.body, "RefreshToken")
	if tokType := iocRequireNonEmptyString(t, r.body, "TokenType"); tokType != "Bearer" {
		t.Fatalf("TokenType = %q, want Bearer", tokType)
	}
	if scopes := iocRequireStringArray(t, r.body, "Scopes"); len(scopes) != 0 {
		t.Fatalf("unauth Scopes = %v, want empty slice", scopes)
	}
	return uid, access, refresh
}

func iocVerifier(t *testing.T, base, modPath, password string, headers map[string]string) J {
	t.Helper()
	r := iocCall(t, base, "GET", modPath, nil, headers)
	iocCheckEnvelope(t, r)
	mod := iocRequireNonEmptyString(t, r.body, "Modulus")
	modID := iocRequireNonEmptyString(t, r.body, "ModulusID")
	salt := randBytes(10)
	auth, err := srp.NewAuthForVerifier([]byte(password), mod, salt)
	if err != nil {
		t.Fatalf("NewAuthForVerifier: %v", err)
	}
	ver, err := auth.GenerateVerifier(2048)
	if err != nil {
		t.Fatalf("GenerateVerifier: %v", err)
	}
	return J{
		"Version":   4,
		"ModulusID": modID,
		"Salt":      base64.StdEncoding.EncodeToString(salt),
		"Verifier":  base64.StdEncoding.EncodeToString(ver),
	}
}

func iocSRPLogin(t *testing.T, base, username, password string, unauthHdrs map[string]string) (iocResp, iocResp) {
	t.Helper()
	hdrs := iocWithHeaders(unauthHdrs, map[string]string{"X-Accept-ExtAcc": "true"})
	info := iocCall(t, base, "POST", "/core/v4/auth/info", J{"Username": username, "Intent": "Auto"}, hdrs)
	iocCheckEnvelope(t, info)
	clientEph, clientProof, expServerProof := authSRPProofs(t, info.body, username, password)
	auth := iocCall(t, base, "POST", "/auth/v4", J{
		"Username":        username,
		"ClientEphemeral": clientEph,
		"ClientProof":     clientProof,
		"SRPSession":      iocRequireNonEmptyString(t, info.body, "SRPSession"),
		"Payload":         iocChallengePayload(),
	}, hdrs)
	iocCheckEnvelope(t, auth)
	if got := iocRequireNonEmptyString(t, auth.body, "ServerProof"); got != expServerProof {
		t.Fatalf("ServerProof mismatch: got %q, want %q", got, expServerProof)
	}
	return info, auth
}

func iocReauthProof(t *testing.T, base, username, password string, authHdrs map[string]string) (J, string) {
	t.Helper()
	body := J{"Intent": "Proton"}
	if username != "" {
		body = J{"Username": username}
	}
	hdrs := iocWithHeaders(authHdrs, map[string]string{"X-Accept-ExtAcc": "true"})
	info := iocCall(t, base, "POST", "/core/v4/auth/info", body, hdrs)
	iocCheckEnvelope(t, info)
	clientEph, clientProof, expServerProof := authSRPProofs(t, info.body, username, password)
	return J{
		"SRPSession":      iocRequireNonEmptyString(t, info.body, "SRPSession"),
		"ClientEphemeral": clientEph,
		"ClientProof":     clientProof,
	}, expServerProof
}

func iocUnlockUserKey(t *testing.T, base, password string, hdrs map[string]string) (string, *crypto.Key) {
	t.Helper()
	saltsResp := iocCall(t, base, "GET", "/keys/salts", nil, hdrs)
	iocCheckEnvelope(t, saltsResp)
	salts := iocCheckKeySalts(t, saltsResp.body)
	if len(salts) == 0 {
		t.Fatal("GET /keys/salts returned no key salts")
	}
	firstSalt := salts[0].(J)
	keyID := iocRequireNonEmptyString(t, firstSalt, "ID")
	rawSalt := iocRequireBase64(t, firstSalt, "KeySalt", 16)
	pass, err := account.KeyPassphrase([]byte(password), rawSalt)
	if err != nil {
		t.Fatalf("KeyPassphrase: %v", err)
	}
	userResp := iocCall(t, base, "GET", "/users", nil, hdrs)
	iocCheckEnvelope(t, userResp)
	user := iocRequireObject(t, userResp.body, "User")
	keys := iocRequireArray(t, user, "Keys")
	for _, el := range keys {
		k := el.(J)
		if k["ID"] == keyID {
			parsed, err := crypto.NewKeyFromArmored(iocRequireNonEmptyString(t, k, "PrivateKey"))
			if err != nil {
				t.Fatalf("NewKeyFromArmored: %v", err)
			}
			unlocked, err := parsed.Unlock(pass)
			if err != nil {
				t.Fatalf("Unlock user key: %v", err)
			}
			return keyID, unlocked
		}
	}
	t.Fatalf("user key %q from /keys/salts not found in /users", keyID)
	return "", nil
}

// TestIOSCore_UnauthSessionBootstrap verifies POST /auth/v4/sessions (both the
// iOS challenge-payload form and the empty-body macOS form) and the app-start
// GET /feature/v2/frontend call carrying the unauthenticated session token.
// Docs: docs/inventory/apple/protoncore.md sections 0.2, 2 (app start, POST /auth/v4/sessions), 6.
func TestIOSCore_UnauthSessionBootstrap(t *testing.T) {
	c, _ := newServer(t)

	uid, access, refresh := iocUnauthSession(t, c.base)
	if refresh == "" {
		t.Fatal("empty unauth RefreshToken")
	}
	unauthHdrs := iocAuthHeaders(uid, access)

	// macOS sends no request body on POST /auth/v4/sessions.
	macResp := iocCall(t, c.base, "POST", "/auth/v4/sessions", nil, nil)
	iocCheckEnvelope(t, macResp)
	iocRequireNonEmptyString(t, macResp.body, "UID")
	iocRequireNonEmptyString(t, macResp.body, "AccessToken")
	iocRequireNonEmptyString(t, macResp.body, "RefreshToken")
	if tokType := iocRequireNonEmptyString(t, macResp.body, "TokenType"); tokType != "Bearer" {
		t.Fatalf("macOS TokenType = %q, want Bearer", tokType)
	}
	if scopes := iocRequireStringArray(t, macResp.body, "Scopes"); len(scopes) != 0 {
		t.Fatalf("macOS unauth Scopes = %v, want empty", scopes)
	}

	// Unauthenticated sessions must not access authenticated user routes.
	for _, path := range []string{"/users", "/core/v4/users"} {
		denied := iocCall(t, c.base, "GET", path, nil, unauthHdrs)
		if denied.status != http.StatusUnauthorized {
			t.Fatalf("GET %s with unauth session: status = %d, want 401", path, denied.status)
		}
	}

	// App start step 2: GET /feature/v2/frontend carries the unauth session.
	ff := iocCall(t, c.base, "GET", "/feature/v2/frontend", nil, unauthHdrs)
	iocCheckEnvelope(t, ff)
	iocCheckFeatureFlags(t, ff.body)
}

// TestIOSCore_ModulusAndAlias verifies that the unversioned GET /auth/modulus
// answers identically to GET /core/v4/auth/modulus, GET /auth/v4/modulus, and
// GET /api/auth/modulus, with required Modulus and ModulusID string fields.
// Docs: docs/inventory/apple.md items 1, 5, 6; docs/inventory/apple/protoncore.md sections 1, 3.
func TestIOSCore_ModulusAndAlias(t *testing.T) {
	c, _ := newServer(t)
	uid, access, _ := iocUnauthSession(t, c.base)
	unauthHdrs := iocAuthHeaders(uid, access)

	legacy := iocCall(t, c.base, "GET", "/auth/modulus", nil, unauthHdrs)
	iocCheckEnvelope(t, legacy)
	mod := iocRequireNonEmptyString(t, legacy.body, "Modulus")
	iocRequireNonEmptyString(t, legacy.body, "ModulusID")
	if !strings.HasPrefix(mod, "-----BEGIN PGP SIGNED MESSAGE-----") {
		t.Fatalf("Modulus is not PGP clear-signed: %q", mod)
	}

	// The returned modulus must be usable by go-srp for verifier generation.
	auth, err := srp.NewAuthForVerifier([]byte("check-modulus"), mod, randBytes(10))
	if err != nil {
		t.Fatalf("srp.NewAuthForVerifier rejected Modulus: %v", err)
	}
	if _, err := auth.GenerateVerifier(2048); err != nil {
		t.Fatalf("GenerateVerifier failed: %v", err)
	}

	for _, twinPath := range []string{"/core/v4/auth/modulus", "/auth/v4/modulus", "/api/auth/modulus"} {
		twin := iocCall(t, c.base, "GET", twinPath, nil, unauthHdrs)
		iocCheckEnvelope(t, twin)
		iocEqualJSON(t, "GET /auth/modulus vs GET "+twinPath, legacy.body, twin.body)
	}

	// Also works without any session headers.
	anon := iocCall(t, c.base, "GET", "/auth/modulus", nil, nil)
	iocCheckEnvelope(t, anon)
	iocEqualJSON(t, "GET /auth/modulus unauth vs anon", legacy.body, anon.body)
}

// TestIOSCore_AuthInfo verifies POST /core/v4/auth/info across all ProtonCore
// Intent variants (Auto, Proton, omitted, SSO) and authenticated re-auth
// (omitted Username returning 2FA metadata).
// Docs: docs/inventory/apple/protoncore.md section 2 (POST /core/v4/auth/info).
func TestIOSCore_AuthInfo(t *testing.T) {
	c, st := newServerCfg(t, server.Config{Domain: "drive.test"})
	if _, err := account.Create(st, account.Params{
		Name: "alice", Email: "alice@drive.test", Password: []byte("correct horse"), MaxSpace: 1 << 30,
	}); err != nil {
		t.Fatal(err)
	}

	uid, access, _ := iocUnauthSession(t, c.base)
	hdrs := iocWithHeaders(iocAuthHeaders(uid, access), map[string]string{"X-Accept-ExtAcc": "true"})

	checkInfoShape := func(t *testing.T, r iocResp) {
		t.Helper()
		iocCheckEnvelope(t, r)
		mod := iocRequireNonEmptyString(t, r.body, "Modulus")
		if !strings.HasPrefix(mod, "-----BEGIN PGP SIGNED MESSAGE-----") {
			t.Errorf("Modulus not PGP clear-signed")
		}
		iocRequireBase64(t, r.body, "ServerEphemeral", 0)
		iocRequireIntRange(t, r.body, "Version", 4, 4)
		iocRequireBase64(t, r.body, "Salt", 10)
		iocRequireNonEmptyString(t, r.body, "SRPSession")
	}

	for _, tc := range []struct {
		name string
		body J
	}{
		{"intent_auto", J{"Username": "alice", "Intent": "Auto"}},
		{"intent_proton", J{"Username": "alice", "Intent": "Proton"}},
		{"intent_omitted_macos", J{"Username": "alice"}},
		{"unknown_user_still_valid_shape", J{"Username": "no-such-user", "Intent": "Auto"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := iocCall(t, c.base, "POST", "/core/v4/auth/info", tc.body, hdrs)
			checkInfoShape(t, r)
		})
	}

	// Intent: "SSO" for a password-only account answers 8100 (switch to SRP).
	sso := iocCall(t, c.base, "POST", "/core/v4/auth/info", J{"Username": "alice@drive.test", "Intent": "SSO"}, hdrs)
	iocCheckErrorEnvelope(t, sso, http.StatusUnprocessableEntity, 8100)

	// Re-authentication: omitted Username with Bearer session includes 2FA.
	_, auth := iocSRPLogin(t, c.base, "alice", "correct horse", iocAuthHeaders(uid, access))
	authHdrs := iocWithHeaders(
		iocAuthHeaders(iocRequireNonEmptyString(t, auth.body, "UID"), iocRequireNonEmptyString(t, auth.body, "AccessToken")),
		map[string]string{"X-Accept-ExtAcc": "true"},
	)
	reauth := iocCall(t, c.base, "POST", "/core/v4/auth/info", J{"Intent": "Proton"}, authHdrs)
	checkInfoShape(t, reauth)
	tf := iocRequireObject(t, reauth.body, "2FA")
	iocRequireIntRange(t, tf, "Enabled", 0, 3)
}

// TestIOSCore_SRPAuth verifies POST /auth/v4 with an unauthenticated session,
// X-Accept-ExtAcc header, and iOS Payload challenge, asserting every required
// AuthRouteResponse field, JSON type, and byte-for-byte ServerProof match.
// Docs: docs/inventory/apple/protoncore.md sections 1, 2 (POST /auth/v4).
func TestIOSCore_SRPAuth(t *testing.T) {
	c, st := newServerCfg(t, server.Config{Domain: "drive.test"})
	if _, err := account.Create(st, account.Params{
		Name: "alice", Email: "alice@drive.test", Password: []byte("correct horse"), MaxSpace: 1 << 30,
	}); err != nil {
		t.Fatal(err)
	}

	gUID, gAccess, gRefresh := iocUnauthSession(t, c.base)
	hdrs := iocWithHeaders(iocAuthHeaders(gUID, gAccess), map[string]string{"X-Accept-ExtAcc": "true"})

	info := iocCall(t, c.base, "POST", "/core/v4/auth/info", J{"Username": "alice", "Intent": "Auto"}, hdrs)
	iocCheckEnvelope(t, info)
	clientEph, clientProof, expServerProof := authSRPProofs(t, info.body, "alice", "correct horse")

	auth := iocCall(t, c.base, "POST", "/auth/v4", J{
		"Username":        "alice",
		"ClientEphemeral": clientEph,
		"ClientProof":     clientProof,
		"SRPSession":      iocRequireNonEmptyString(t, info.body, "SRPSession"),
		"Payload":         iocChallengePayload(),
	}, hdrs)
	iocCheckEnvelope(t, auth)

	accessTok := iocRequireNonEmptyString(t, auth.body, "AccessToken")
	if accessTok == gAccess {
		t.Error("AccessToken was not rotated from unauthenticated session token")
	}
	if tokType := iocRequireNonEmptyString(t, auth.body, "TokenType"); tokType != "Bearer" {
		t.Errorf("TokenType = %q, want Bearer", tokType)
	}
	refreshTok := iocRequireNonEmptyString(t, auth.body, "RefreshToken")
	if refreshTok == gRefresh {
		t.Error("RefreshToken was not rotated from unauthenticated session token")
	}
	scopes := iocRequireStringArray(t, auth.body, "Scopes")
	if !slices.Contains(scopes, "drive") {
		t.Errorf("Scopes = %v, want drive scope", scopes)
	}
	if uid := iocRequireNonEmptyString(t, auth.body, "UID"); uid != gUID {
		t.Errorf("UID = %q, want upgraded guest UID %q", uid, gUID)
	}
	iocRequireNonEmptyString(t, auth.body, "UserID")
	iocRequireNonEmptyString(t, auth.body, "EventID")
	iocRequireIntRange(t, auth.body, "PasswordMode", 1, 2)
	tf := iocRequireObject(t, auth.body, "2FA")
	if enabled := iocRequireIntRange(t, tf, "Enabled", 0, 3); enabled != 0 {
		t.Errorf("2FA.Enabled = %d, want 0", enabled)
	}
	if sp := iocRequireNonEmptyString(t, auth.body, "ServerProof"); sp != expServerProof {
		t.Fatalf("ServerProof = %q, want %q", sp, expServerProof)
	}

	// Wrong password returns 422 / 8002 with an Error string.
	badInfo := iocCall(t, c.base, "POST", "/core/v4/auth/info", J{"Username": "alice", "Intent": "Auto"}, nil)
	iocCheckEnvelope(t, badInfo)
	badEph, badProof, _ := authSRPProofs(t, badInfo.body, "alice", "wrong password")
	badAuth := iocCall(t, c.base, "POST", "/auth/v4", J{
		"Username":        "alice",
		"ClientEphemeral": badEph,
		"ClientProof":     badProof,
		"SRPSession":      iocRequireNonEmptyString(t, badInfo.body, "SRPSession"),
		"Payload":         iocChallengePayload(),
	}, map[string]string{"X-Accept-ExtAcc": "true"})
	iocCheckErrorEnvelope(t, badAuth, http.StatusUnprocessableEntity, 8002)
}

// TestIOSCore_TwoFATOTP verifies the TOTP second-factor flow through
// POST /auth/v4 and POST /auth/v4/2fa, including required 2FA.Enabled bitmask
// and Scopes replacement.
// Docs: docs/inventory/apple/protoncore.md section 2 (POST /auth/v4, POST /auth/v4/2fa).
func TestIOSCore_TwoFATOTP(t *testing.T) {
	c, _ := newAlice(t)
	step := totpStep()
	secret, _ := enableTOTP(t, c, step-1)

	gUID, gTok, _ := iocUnauthSession(t, c.base)
	_, auth := iocSRPLogin(t, c.base, "alice", "correct horse", iocAuthHeaders(gUID, gTok))

	tf := iocRequireObject(t, auth.body, "2FA")
	if enabled := iocRequireIntRange(t, tf, "Enabled", 0, 3); enabled != 1 {
		t.Fatalf("2FA.Enabled = %d, want 1 (TOTP)", enabled)
	}
	preScopes := iocRequireStringArray(t, auth.body, "Scopes")
	if !slices.Contains(preScopes, "twofactor") || slices.Contains(preScopes, "drive") {
		t.Fatalf("pre-2FA Scopes = %v, want [twofactor]", preScopes)
	}

	sessHdrs := iocAuthHeaders(
		iocRequireNonEmptyString(t, auth.body, "UID"),
		iocRequireNonEmptyString(t, auth.body, "AccessToken"),
	)
	twoFA := iocCall(t, c.base, "POST", "/auth/v4/2fa", J{"TwoFactorCode": totpAt(t, secret, step)}, sessHdrs)
	iocCheckEnvelope(t, twoFA)
	postScopes := iocRequireStringArray(t, twoFA.body, "Scopes")
	if !slices.Contains(postScopes, "drive") || slices.Contains(postScopes, "twofactor") {
		t.Fatalf("post-2FA Scopes = %v, want full scopes including drive", postScopes)
	}

	userResp := iocCall(t, c.base, "GET", "/users", nil, sessHdrs)
	iocCheckEnvelope(t, userResp)
	iocCheckUser(t, iocRequireObject(t, userResp.body, "User"))
}

// TestIOSCore_TwoFAFIDO2 verifies the FIDO2 security-key second-factor shape on
// POST /auth/v4 (including byte-array Challenge and CredentialID for Swift Data
// .deferredToData), completion on POST /auth/v4/2fa, and RegisteredKeys on
// GET /core/v4/settings.
// Docs: docs/inventory/apple/protoncore.md sections 0.4, 2 (POST /auth/v4, POST /auth/v4/2fa), 3 (GET /core/v4/settings).
func TestIOSCore_TwoFAFIDO2(t *testing.T) {
	c, _ := newAlice(t)
	key := newSecurityKey(t)

	opts := c.ok("GET", "/core/v4/settings/2fa/register?CrossPlatform=1", nil)
	reg := key.register(opts, c.base)
	c.ok("POST", "/core/v4/settings/2fa/register", merge(merge(reg, c.proof("correct horse")), J{"Name": "YubiKey"}))

	gUID, gTok, _ := iocUnauthSession(t, c.base)
	_, auth := iocSRPLogin(t, c.base, "alice", "correct horse", iocAuthHeaders(gUID, gTok))

	tf := iocRequireObject(t, auth.body, "2FA")
	if enabled := iocRequireIntRange(t, tf, "Enabled", 0, 3); enabled != 2 {
		t.Fatalf("2FA.Enabled = %d, want 2 (FIDO2)", enabled)
	}
	fido := iocRequireObject(t, tf, "FIDO2")
	authOpts := iocRequireObject(t, fido, "AuthenticationOptions")
	pk := iocRequireObject(t, authOpts, "publicKey")
	if iocRequireNumber(t, pk, "timeout") <= 0 {
		t.Errorf("AuthenticationOptions.publicKey.timeout <= 0: %v", pk["timeout"])
	}
	iocRequireByteArray(t, pk, "challenge")
	iocRequireNonEmptyString(t, pk, "userVerification")
	iocRequireNonEmptyString(t, pk, "rpId")
	allowCreds := iocRequireArray(t, pk, "allowCredentials")
	if len(allowCreds) != 1 {
		t.Fatalf("allowCredentials len = %d, want 1", len(allowCreds))
	}
	cred, ok := allowCreds[0].(J)
	if !ok {
		t.Fatalf("allowCredentials[0] has type %T, want object", allowCreds[0])
	}
	iocRequireByteArray(t, cred, "id")
	if credType := iocRequireNonEmptyString(t, cred, "type"); credType != "public-key" {
		t.Errorf("allowCredentials[0].type = %q, want public-key", credType)
	}

	regKeys := iocRequireArray(t, fido, "RegisteredKeys")
	if len(regKeys) != 1 {
		t.Fatalf("FIDO2.RegisteredKeys len = %d, want 1", len(regKeys))
	}
	rk, ok := regKeys[0].(J)
	if !ok {
		t.Fatalf("FIDO2.RegisteredKeys[0] has type %T, want object", regKeys[0])
	}
	iocRequireNonEmptyString(t, rk, "AttestationFormat")
	iocRequireByteArray(t, rk, "CredentialID")
	if name := iocRequireNonEmptyString(t, rk, "Name"); name != "YubiKey" {
		t.Errorf("RegisteredKeys[0].Name = %q, want YubiKey", name)
	}

	sessHdrs := iocAuthHeaders(
		iocRequireNonEmptyString(t, auth.body, "UID"),
		iocRequireNonEmptyString(t, auth.body, "AccessToken"),
	)
	assertion := key.sign(fido, c.base)
	twoFA := iocCall(t, c.base, "POST", "/auth/v4/2fa", J{"FIDO2": assertion}, sessHdrs)
	iocCheckEnvelope(t, twoFA)
	postScopes := iocRequireStringArray(t, twoFA.body, "Scopes")
	if !slices.Contains(postScopes, "drive") {
		t.Fatalf("post-FIDO2 Scopes = %v, want drive", postScopes)
	}

	// Settings endpoint must expose the registered key with byte-array CredentialID.
	setResp := iocCall(t, c.base, "GET", "/core/v4/settings", nil, sessHdrs)
	iocCheckEnvelope(t, setResp)
	us := iocCheckUserSettings(t, setResp.body)
	setTF := iocRequireObject(t, us, "2FA")
	if enabled := iocRequireIntRange(t, setTF, "Enabled", 0, 3); enabled != 2 {
		t.Errorf("UserSettings.2FA.Enabled = %d, want 2", enabled)
	}
	if setKeys := iocRequireArray(t, setTF, "RegisteredKeys"); len(setKeys) != 1 {
		t.Fatalf("UserSettings.2FA.RegisteredKeys len = %d, want 1", len(setKeys))
	}
}

// TestIOSCore_Scopes verifies GET /auth/v4/scopes and GET /core/v4/auth/scopes
// return identical Scopes arrays both before and after 2FA completion.
// Docs: docs/inventory/apple/protoncore.md section 6 (Not present in ProtonCore); docs/server-behavior.md 3.6.
func TestIOSCore_Scopes(t *testing.T) {
	c, _ := newAlice(t)
	fullHdrs := iocAuthHeaders(c.uid, c.tok)

	s1 := iocCall(t, c.base, "GET", "/auth/v4/scopes", nil, fullHdrs)
	s2 := iocCall(t, c.base, "GET", "/core/v4/auth/scopes", nil, fullHdrs)
	iocCheckEnvelope(t, s1)
	iocCheckEnvelope(t, s2)
	iocEqualJSON(t, "GET /auth/v4/scopes vs GET /core/v4/auth/scopes", s1.body, s2.body)
	fullScopes := iocRequireStringArray(t, s1.body, "Scopes")
	for _, want := range []string{"full", "self", "drive"} {
		if !slices.Contains(fullScopes, want) {
			t.Errorf("Scopes = %v, missing %q", fullScopes, want)
		}
	}

	step := totpStep()
	secret, _ := enableTOTP(t, c, step-1)
	gUID, gTok, _ := iocUnauthSession(t, c.base)
	_, auth := iocSRPLogin(t, c.base, "alice", "correct horse", iocAuthHeaders(gUID, gTok))
	limHdrs := iocAuthHeaders(
		iocRequireNonEmptyString(t, auth.body, "UID"),
		iocRequireNonEmptyString(t, auth.body, "AccessToken"),
	)

	lim1 := iocCall(t, c.base, "GET", "/auth/v4/scopes", nil, limHdrs)
	lim2 := iocCall(t, c.base, "GET", "/core/v4/auth/scopes", nil, limHdrs)
	iocCheckEnvelope(t, lim1)
	iocCheckEnvelope(t, lim2)
	iocEqualJSON(t, "limited scopes alias parity", lim1.body, lim2.body)
	if got := iocRequireStringArray(t, lim1.body, "Scopes"); !reflect.DeepEqual(got, []string{"twofactor"}) {
		t.Fatalf("pre-2FA scopes = %v, want [twofactor]", got)
	}

	done := iocCall(t, c.base, "POST", "/auth/v4/2fa", J{"TwoFactorCode": totpAt(t, secret, step)}, limHdrs)
	iocCheckEnvelope(t, done)

	after := iocCall(t, c.base, "GET", "/auth/v4/scopes", nil, limHdrs)
	iocCheckEnvelope(t, after)
	if !slices.Contains(iocRequireStringArray(t, after.body, "Scopes"), "drive") {
		t.Fatalf("post-2FA scopes missing drive: %v", after.body)
	}
}

// TestIOSCore_UsersAlias verifies that GET /users (and GET /api/users) answers
// identically to GET /core/v4/users and satisfies every required User field and
// JSON type for Swift Codable decoding.
// Docs: docs/inventory/apple.md items 1, 6, 8; docs/inventory/apple/protoncore.md section 3 (GET /users).
func TestIOSCore_UsersAlias(t *testing.T) {
	c, _ := newAlice(t)
	hdrs := iocAuthHeaders(c.uid, c.tok)

	legacy := iocCall(t, c.base, "GET", "/users", nil, hdrs)
	core := iocCall(t, c.base, "GET", "/core/v4/users", nil, hdrs)
	prefixed := iocCall(t, c.base, "GET", "/api/users", nil, hdrs)
	iocCheckEnvelope(t, legacy)
	iocCheckEnvelope(t, core)
	iocCheckEnvelope(t, prefixed)

	iocEqualJSON(t, "GET /users vs GET /core/v4/users", legacy.body, core.body)
	iocEqualJSON(t, "GET /users vs GET /api/users", legacy.body, prefixed.body)

	user := iocRequireObject(t, legacy.body, "User")
	iocCheckUser(t, user)
	if len(iocRequireArray(t, user, "Keys")) == 0 {
		t.Fatal("User.Keys is empty for provisioned account")
	}

	// Unauthenticated failure parity.
	u1 := iocCall(t, c.base, "GET", "/users", nil, nil)
	u2 := iocCall(t, c.base, "GET", "/core/v4/users", nil, nil)
	iocCheckErrorEnvelope(t, u1, http.StatusUnauthorized, 401)
	iocCheckErrorEnvelope(t, u2, http.StatusUnauthorized, 401)
	iocEqualJSON(t, "unauth GET /users vs GET /core/v4/users", u1.body, u2.body)
}

// TestIOSCore_AddressesAlias verifies that GET /addresses answers identically
// to GET /core/v4/addresses and validates all required Address fields and Type
// enum values for both internal (Type 1) and external (Type 5) addresses.
// Docs: docs/inventory/apple.md items 6, 8; docs/inventory/apple/protoncore.md section 3 (GET /addresses).
func TestIOSCore_AddressesAlias(t *testing.T) {
	c, st := newServerCfg(t, server.Config{Domain: "drive.test"})
	if _, err := account.Create(st, account.Params{
		Name: "alice", Email: "alice@drive.test", Password: []byte("pw-alice-long"), MaxSpace: 1 << 30,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := account.Create(st, account.Params{
		Name: "ext@outside.test", Email: "ext@outside.test", Password: []byte("pw-ext-long"), MaxSpace: 1 << 30,
	}); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name     string
		login    string
		password string
		wantType int64
	}{
		{"internal_proton_domain", "alice", "pw-alice-long", 1},
		{"external_address", "ext@outside.test", "pw-ext-long", 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gUID, gTok, _ := iocUnauthSession(t, c.base)
			_, auth := iocSRPLogin(t, c.base, tc.login, tc.password, iocAuthHeaders(gUID, gTok))
			hdrs := iocAuthHeaders(
				iocRequireNonEmptyString(t, auth.body, "UID"),
				iocRequireNonEmptyString(t, auth.body, "AccessToken"),
			)

			legacy := iocCall(t, c.base, "GET", "/addresses", nil, hdrs)
			core := iocCall(t, c.base, "GET", "/core/v4/addresses", nil, hdrs)
			iocCheckEnvelope(t, legacy)
			iocCheckEnvelope(t, core)
			iocEqualJSON(t, "GET /addresses vs GET /core/v4/addresses", legacy.body, core.body)

			addrs := iocRequireArray(t, legacy.body, "Addresses")
			if len(addrs) != 1 {
				t.Fatalf("Addresses len = %d, want 1", len(addrs))
			}
			addr, ok := addrs[0].(J)
			if !ok {
				t.Fatalf("Addresses[0] has type %T, want object", addrs[0])
			}
			iocCheckAddress(t, addr)
			if gotType := iocRequireIntRange(t, addr, "Type", 1, 5); gotType != tc.wantType {
				t.Errorf("Address.Type = %d, want %d", gotType, tc.wantType)
			}
		})
	}
}

// TestIOSCore_KeySaltsAlias verifies that GET /keys/salts answers identically
// to GET /core/v4/keys/salts, returning a 16-byte base64 KeySalt keyed by the
// primary user key ID.
// Docs: docs/inventory/apple.md item 6; docs/inventory/apple/protoncore.md sections 1, 3 (GET /keys/salts).
func TestIOSCore_KeySaltsAlias(t *testing.T) {
	c, _ := newAlice(t)
	hdrs := iocAuthHeaders(c.uid, c.tok)

	legacy := iocCall(t, c.base, "GET", "/keys/salts", nil, hdrs)
	core := iocCall(t, c.base, "GET", "/core/v4/keys/salts", nil, hdrs)
	iocCheckEnvelope(t, legacy)
	iocCheckEnvelope(t, core)
	iocEqualJSON(t, "GET /keys/salts vs GET /core/v4/keys/salts", legacy.body, core.body)

	salts := iocCheckKeySalts(t, legacy.body)
	if len(salts) != 1 {
		t.Fatalf("KeySalts len = %d, want 1", len(salts))
	}
	user := iocRequireObject(t, iocCall(t, c.base, "GET", "/users", nil, hdrs).body, "User")
	userKeyID := iocRequireNonEmptyString(t, iocRequireArray(t, user, "Keys")[0].(J), "ID")
	if saltID := iocRequireNonEmptyString(t, salts[0].(J), "ID"); saltID != userKeyID {
		t.Errorf("KeySalts[0].ID = %q, want user key ID %q", saltID, userKeyID)
	}
}

// TestIOSCore_Settings verifies GET /core/v4/settings (and /api/core/v4/settings)
// returns every field required by ProtonCore SettingsEndpoint and Drive's
// PMEventsManager UserSettings with exact JSON types (bool vs number vs string).
// Docs: docs/inventory/apple.md items 1, 8; docs/inventory/apple/protoncore.md section 3; apple/other.md.
func TestIOSCore_Settings(t *testing.T) {
	c, _ := newAlice(t)
	hdrs := iocAuthHeaders(c.uid, c.tok)

	direct := iocCall(t, c.base, "GET", "/core/v4/settings", nil, hdrs)
	prefixed := iocCall(t, c.base, "GET", "/api/core/v4/settings", nil, hdrs)
	iocCheckEnvelope(t, direct)
	iocCheckEnvelope(t, prefixed)
	iocEqualJSON(t, "GET /core/v4/settings vs /api prefix", direct.body, prefixed.body)
	iocCheckUserSettings(t, direct.body)
}

// TestIOSCore_LoginSequenceInOrder replays the complete ProtonCore iOS app-start
// and SRP login sequence in exact call order under the /api prefix used by
// Environment.custom, including client-side key unlocking, file-provider child
// session forking, child refresh, and logout.
// Docs: docs/inventory/apple.md item 1; docs/inventory/apple/protoncore.md sections 1, 2 (Call order: SRP login).
func TestIOSCore_LoginSequenceInOrder(t *testing.T) {
	c, st := newServerCfg(t, server.Config{Domain: "drive.test"})
	if _, err := account.Create(st, account.Params{
		Name: "alice", Email: "alice@drive.test", Password: []byte("correct horse"), MaxSpace: 1 << 30,
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Unauth session bootstrap (app start).
	unauthResp := iocCall(t, c.base, "POST", "/api/auth/v4/sessions", J{"Payload": iocChallengePayload()}, nil)
	iocCheckEnvelope(t, unauthResp)
	unauthHdrs := iocAuthHeaders(
		iocRequireNonEmptyString(t, unauthResp.body, "UID"),
		iocRequireNonEmptyString(t, unauthResp.body, "AccessToken"),
	)

	// 2. Unauthenticated feature flags fetch.
	ffUnauth := iocCall(t, c.base, "GET", "/api/feature/v2/frontend", nil, unauthHdrs)
	iocCheckEnvelope(t, ffUnauth)
	iocCheckFeatureFlags(t, ffUnauth.body)

	// 3. SRP auth info.
	loginHdrs := iocWithHeaders(unauthHdrs, map[string]string{"X-Accept-ExtAcc": "true"})
	infoResp := iocCall(t, c.base, "POST", "/api/core/v4/auth/info", J{"Username": "alice", "Intent": "Auto"}, loginHdrs)
	iocCheckEnvelope(t, infoResp)
	clientEph, clientProof, expServerProof := authSRPProofs(t, infoResp.body, "alice", "correct horse")

	// 4. SRP authentication.
	authResp := iocCall(t, c.base, "POST", "/api/auth/v4", J{
		"Username":        "alice",
		"ClientEphemeral": clientEph,
		"ClientProof":     clientProof,
		"SRPSession":      iocRequireNonEmptyString(t, infoResp.body, "SRPSession"),
		"Payload":         iocChallengePayload(),
	}, loginHdrs)
	iocCheckEnvelope(t, authResp)
	if got := iocRequireNonEmptyString(t, authResp.body, "ServerProof"); got != expServerProof {
		t.Fatalf("ServerProof = %q, want %q", got, expServerProof)
	}
	parentUID := iocRequireNonEmptyString(t, authResp.body, "UID")
	parentTok := iocRequireNonEmptyString(t, authResp.body, "AccessToken")
	parentUserID := iocRequireNonEmptyString(t, authResp.body, "UserID")
	parentHdrs := iocAuthHeaders(parentUID, parentTok)

	// 5. GET /users (unversioned under /api).
	userResp := iocCall(t, c.base, "GET", "/api/users", nil, parentHdrs)
	iocCheckEnvelope(t, userResp)
	user := iocRequireObject(t, userResp.body, "User")
	iocCheckUser(t, user)
	userKeyObj := iocRequireArray(t, user, "Keys")[0].(J)

	// 6. GET /feature/v2/frontend (authenticated user flags).
	ffAuth := iocCall(t, c.base, "GET", "/api/feature/v2/frontend", nil, parentHdrs)
	iocCheckEnvelope(t, ffAuth)
	iocCheckFeatureFlags(t, ffAuth.body)

	// 7. GET /addresses (unversioned under /api).
	addrResp := iocCall(t, c.base, "GET", "/api/addresses", nil, parentHdrs)
	iocCheckEnvelope(t, addrResp)
	addrs := iocRequireArray(t, addrResp.body, "Addresses")
	if len(addrs) != 1 {
		t.Fatalf("Addresses len = %d, want 1", len(addrs))
	}
	addr := addrs[0].(J)
	iocCheckAddress(t, addr)
	addrKeyObj := iocRequireArray(t, addr, "Keys")[0].(J)

	// 8. GET /keys/salts and derive the key passphrase to unlock user & address keys.
	saltsResp := iocCall(t, c.base, "GET", "/api/keys/salts", nil, parentHdrs)
	iocCheckEnvelope(t, saltsResp)
	salts := iocCheckKeySalts(t, saltsResp.body)
	rawSalt := iocRequireBase64(t, salts[0].(J), "KeySalt", 16)
	keyPass, err := account.KeyPassphrase([]byte("correct horse"), rawSalt)
	if err != nil {
		t.Fatalf("KeyPassphrase: %v", err)
	}
	userKey, err := crypto.NewKeyFromArmored(iocRequireNonEmptyString(t, userKeyObj, "PrivateKey"))
	if err != nil {
		t.Fatalf("NewKeyFromArmored(user): %v", err)
	}
	unlockedUserKey, err := userKey.Unlock(keyPass)
	if err != nil {
		t.Fatalf("Unlock user key: %v", err)
	}
	userKR, err := crypto.NewKeyRing(unlockedUserKey)
	if err != nil {
		t.Fatalf("NewKeyRing: %v", err)
	}
	encTok, err := crypto.NewPGPMessageFromArmored(iocRequireNonEmptyString(t, addrKeyObj, "Token"))
	if err != nil {
		t.Fatalf("NewPGPMessageFromArmored(token): %v", err)
	}
	addrPass, err := userKR.Decrypt(encTok, nil, 0)
	if err != nil {
		t.Fatalf("Decrypt address key token: %v", err)
	}
	tokSig, err := crypto.NewPGPSignatureFromArmored(iocRequireNonEmptyString(t, addrKeyObj, "Signature"))
	if err != nil {
		t.Fatalf("NewPGPSignatureFromArmored: %v", err)
	}
	if err := userKR.VerifyDetached(addrPass, tokSig, 0); err != nil {
		t.Fatalf("VerifyDetached(address key token): %v", err)
	}
	addrKey, err := crypto.NewKeyFromArmored(iocRequireNonEmptyString(t, addrKeyObj, "PrivateKey"))
	if err != nil {
		t.Fatalf("NewKeyFromArmored(address): %v", err)
	}
	if _, err := addrKey.Unlock(addrPass.GetBinary()); err != nil {
		t.Fatalf("Unlock address key: %v", err)
	}

	// 9. GET /core/v4/settings (GeneralSettings.bootstrap).
	setResp := iocCall(t, c.base, "GET", "/api/core/v4/settings", nil, parentHdrs)
	iocCheckEnvelope(t, setResp)
	iocCheckUserSettings(t, setResp.body)

	// 10. File Provider child-session fork -> fetch -> immediate refresh.
	forkResp := iocCall(t, c.base, "POST", "/api/auth/v4/sessions/forks", J{
		"ChildClientID": "iOSDrive",
		"Independent":   0,
	}, parentHdrs)
	iocCheckEnvelope(t, forkResp)
	selector := iocRequireNonEmptyString(t, forkResp.body, "Selector")

	childResp := iocCall(t, c.base, "GET", "/api/auth/v4/sessions/forks/"+selector, nil, parentHdrs)
	iocCheckEnvelope(t, childResp)
	childUID := iocRequireNonEmptyString(t, childResp.body, "UID")
	childAccess := iocRequireNonEmptyString(t, childResp.body, "AccessToken")
	childRefresh := iocRequireNonEmptyString(t, childResp.body, "RefreshToken")
	if gotUserID := iocRequireNonEmptyString(t, childResp.body, "UserID"); gotUserID != parentUserID {
		t.Errorf("child UserID = %q, want %q", gotUserID, parentUserID)
	}
	if !slices.Contains(iocRequireStringArray(t, childResp.body, "Scopes"), "drive") {
		t.Errorf("child Scopes missing drive: %v", childResp.body["Scopes"])
	}

	childRefResp := iocCall(t, c.base, "POST", "/api/auth/v4/refresh", J{
		"ResponseType": "token",
		"GrantType":    "refresh_token",
		"RefreshToken": childRefresh,
		"RedirectURI":  "http://protonmail.ch",
	}, iocAuthHeaders(childUID, childAccess))
	iocCheckEnvelope(t, childRefResp)
	childHdrs := iocAuthHeaders(childUID, iocRequireNonEmptyString(t, childRefResp.body, "AccessToken"))
	iocCheckEnvelope(t, iocCall(t, c.base, "GET", "/api/users", nil, childHdrs))

	// 11. Logout parent ends both parent and dependent child sessions.
	iocCheckEnvelope(t, iocCall(t, c.base, "DELETE", "/api/auth/v4", nil, parentHdrs))
	if r := iocCall(t, c.base, "GET", "/api/users", nil, parentHdrs); r.status != http.StatusUnauthorized {
		t.Errorf("parent after logout: status = %d, want 401", r.status)
	}
	if r := iocCall(t, c.base, "GET", "/api/users", nil, childHdrs); r.status != http.StatusUnauthorized {
		t.Errorf("dependent child after parent logout: status = %d, want 401", r.status)
	}
}

// TestIOSCore_TokenRefreshAndLogout verifies ProtonCore's exact POST /auth/v4/refresh
// request body (UID only in x-pm-uid header, ResponseType/GrantType/RefreshToken/RedirectURI),
// required RefreshResponse fields, 400/422 failure on bad refresh token, and DELETE /auth/v4.
// Docs: docs/inventory/apple/protoncore.md sections 0.5, 2 (POST /auth/v4/refresh, DELETE /auth/v4).
func TestIOSCore_TokenRefreshAndLogout(t *testing.T) {
	c, st := newServer(t)
	if _, err := account.Create(st, account.Params{
		Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 30,
	}); err != nil {
		t.Fatal(err)
	}

	// Unauthenticated session refresh with UID only in x-pm-uid header.
	gUID, gAccess, gRefresh := iocUnauthSession(t, c.base)
	gRefResp := iocCall(t, c.base, "POST", "/auth/v4/refresh", J{
		"ResponseType": "token",
		"GrantType":    "refresh_token",
		"RefreshToken": gRefresh,
		"RedirectURI":  "http://protonmail.ch",
	}, iocAuthHeaders(gUID, gAccess))
	iocCheckEnvelope(t, gRefResp)
	gAccess2 := iocRequireNonEmptyString(t, gRefResp.body, "AccessToken")
	if gAccess2 == gAccess {
		t.Error("guest refresh did not rotate AccessToken")
	}
	if tokType := iocRequireNonEmptyString(t, gRefResp.body, "TokenType"); tokType != "Bearer" {
		t.Errorf("guest refresh TokenType = %q, want Bearer", tokType)
	}
	iocRequireNonEmptyString(t, gRefResp.body, "RefreshToken")
	if scopes := iocRequireStringArray(t, gRefResp.body, "Scopes"); len(scopes) != 0 {
		t.Errorf("guest refresh Scopes = %v, want empty", scopes)
	}

	// Authenticated session refresh.
	_, auth := iocSRPLogin(t, c.base, "alice", "correct horse", iocAuthHeaders(gUID, gAccess2))
	uid := iocRequireNonEmptyString(t, auth.body, "UID")
	access1 := iocRequireNonEmptyString(t, auth.body, "AccessToken")
	refresh1 := iocRequireNonEmptyString(t, auth.body, "RefreshToken")

	refResp := iocCall(t, c.base, "POST", "/auth/v4/refresh", J{
		"ResponseType": "token",
		"GrantType":    "refresh_token",
		"RefreshToken": refresh1,
		"RedirectURI":  "http://protonmail.ch",
	}, iocAuthHeaders(uid, access1))
	iocCheckEnvelope(t, refResp)
	access2 := iocRequireNonEmptyString(t, refResp.body, "AccessToken")
	refresh2 := iocRequireNonEmptyString(t, refResp.body, "RefreshToken")
	if access2 == access1 || refresh2 == refresh1 {
		t.Error("auth refresh did not rotate both AccessToken and RefreshToken")
	}
	if tokType := iocRequireNonEmptyString(t, refResp.body, "TokenType"); tokType != "Bearer" {
		t.Errorf("TokenType = %q, want Bearer", tokType)
	}
	if !slices.Contains(iocRequireStringArray(t, refResp.body, "Scopes"), "drive") {
		t.Errorf("refreshed Scopes missing drive: %v", refResp.body["Scopes"])
	}

	// Bad refresh token must answer 400 or 422 so ProtonCore invalidates the session.
	badRef := iocCall(t, c.base, "POST", "/auth/v4/refresh", J{
		"ResponseType": "token",
		"GrantType":    "refresh_token",
		"RefreshToken": "definitely-invalid-token",
		"RedirectURI":  "http://protonmail.ch",
	}, iocAuthHeaders(uid, access2))
	if badRef.status != http.StatusBadRequest && badRef.status != http.StatusUnprocessableEntity {
		t.Fatalf("bad refresh HTTP status = %d, want 400 or 422 (body: %s)", badRef.status, badRef.raw)
	}
	iocRequireNumber(t, badRef.body, "Code")
	iocRequireNonEmptyString(t, badRef.body, "Error")

	// DELETE /auth/v4 logs out cleanly and ends access.
	rotatedHdrs := iocAuthHeaders(uid, access2)
	logout := iocCall(t, c.base, "DELETE", "/auth/v4", nil, rotatedHdrs)
	iocCheckEnvelope(t, logout)
	if after := iocCall(t, c.base, "GET", "/users", nil, rotatedHdrs); after.status != http.StatusUnauthorized {
		t.Fatalf("GET /users after DELETE /auth/v4: status = %d, want 401", after.status)
	}
}

// TestIOSCore_SessionForkChildAndWeb verifies the three Drive uses of
// POST /auth/v4/sessions/forks and GET /auth/v4/sessions/forks/{selector}:
// File Provider child session (parent Bearer pull + refresh), web hand-off
// with base64 Payload echoed verbatim, and independent account-deletion fork
// surviving parent logout.
// Docs: docs/inventory/apple/protoncore.md section 2 (POST /auth/v4/sessions/forks, GET /auth/v4/sessions/forks/{selector}).
func TestIOSCore_SessionForkChildAndWeb(t *testing.T) {
	c, _ := newAlice(t)
	parentHdrs := iocAuthHeaders(c.uid, c.tok)
	parentUserID := iocRequireNonEmptyString(t, iocRequireObject(t, iocCall(t, c.base, "GET", "/users", nil, parentHdrs).body, "User"), "ID")

	// 1. File Provider child session (Independent: 0, no Payload, pulled with parent Bearer).
	fpFork := iocCall(t, c.base, "POST", "/auth/v4/sessions/forks", J{
		"ChildClientID": "iOSDrive",
		"Independent":   0,
	}, parentHdrs)
	iocCheckEnvelope(t, fpFork)
	fpSelector := iocRequireNonEmptyString(t, fpFork.body, "Selector")

	fpPull := iocCall(t, c.base, "GET", "/auth/v4/sessions/forks/"+fpSelector, nil, parentHdrs)
	iocCheckEnvelope(t, fpPull)
	fpUID := iocRequireNonEmptyString(t, fpPull.body, "UID")
	fpAccess := iocRequireNonEmptyString(t, fpPull.body, "AccessToken")
	fpRefresh := iocRequireNonEmptyString(t, fpPull.body, "RefreshToken")
	if gotUID := iocRequireNonEmptyString(t, fpPull.body, "UserID"); gotUID != parentUserID {
		t.Errorf("child UserID = %q, want %q", gotUID, parentUserID)
	}
	if !slices.Contains(iocRequireStringArray(t, fpPull.body, "Scopes"), "drive") {
		t.Errorf("child Scopes missing drive: %v", fpPull.body["Scopes"])
	}

	// Selector is single-use.
	replay := iocCall(t, c.base, "GET", "/auth/v4/sessions/forks/"+fpSelector, nil, parentHdrs)
	iocCheckErrorEnvelope(t, replay, http.StatusUnprocessableEntity, 2501)

	// ProtonCore immediately refreshes the child session.
	fpRef := iocCall(t, c.base, "POST", "/auth/v4/refresh", J{
		"ResponseType": "token",
		"GrantType":    "refresh_token",
		"RefreshToken": fpRefresh,
		"RedirectURI":  "http://protonmail.ch",
	}, iocAuthHeaders(fpUID, fpAccess))
	iocCheckEnvelope(t, fpRef)
	fpHdrs := iocAuthHeaders(fpUID, iocRequireNonEmptyString(t, fpRef.body, "AccessToken"))
	iocCheckEnvelope(t, iocCall(t, c.base, "GET", "/users", nil, fpHdrs))

	// 2. Web hand-off (web-docs) echoes encrypted base64 Payload verbatim.
	webPayload := base64.StdEncoding.EncodeToString([]byte(`{"type":"default","keyPassword":"passphrase-bytes"}`))
	webFork := iocCall(t, c.base, "POST", "/auth/v4/sessions/forks", J{
		"ChildClientID": "web-docs",
		"Independent":   0,
		"Payload":       webPayload,
	}, parentHdrs)
	iocCheckEnvelope(t, webFork)
	webSel := iocRequireNonEmptyString(t, webFork.body, "Selector")

	webPull := iocCall(t, c.base, "GET", "/auth/v4/sessions/forks/"+webSel, nil, nil)
	iocCheckEnvelope(t, webPull)
	if gotPayload := iocRequireString(t, webPull.body, "Payload"); gotPayload != webPayload {
		t.Errorf("Payload = %q, want %q", gotPayload, webPayload)
	}

	// 3. Independent fork (WebAccountLite, Independent: 1) outlives parent logout.
	indFork := iocCall(t, c.base, "POST", "/auth/v4/sessions/forks", J{
		"ChildClientID": "WebAccountLite",
		"Independent":   1,
	}, parentHdrs)
	iocCheckEnvelope(t, indFork)
	indPull := iocCall(t, c.base, "GET", "/auth/v4/sessions/forks/"+iocRequireNonEmptyString(t, indFork.body, "Selector"), nil, nil)
	iocCheckEnvelope(t, indPull)
	indHdrs := iocAuthHeaders(
		iocRequireNonEmptyString(t, indPull.body, "UID"),
		iocRequireNonEmptyString(t, indPull.body, "AccessToken"),
	)

	iocCheckEnvelope(t, iocCall(t, c.base, "DELETE", "/auth/v4", nil, parentHdrs))
	if r := iocCall(t, c.base, "GET", "/users", nil, fpHdrs); r.status != http.StatusUnauthorized {
		t.Errorf("dependent fork survived parent logout: status = %d", r.status)
	}
	iocCheckEnvelope(t, iocCall(t, c.base, "GET", "/users", nil, indHdrs))
}

// TestIOSCore_SessionForkQR verifies QR device-to-device sign-in
// (ForkSessionRequest initiateFork / pushFork / pullFork) with all required
// response fields and types.
// Docs: docs/inventory/apple/protoncore.md section 2 (POST/GET /auth/v4/sessions/forks QR flow).
func TestIOSCore_SessionForkQR(t *testing.T) {
	c, _ := newAlice(t)
	parentHdrs := iocAuthHeaders(c.uid, c.tok)
	parentUserID := iocRequireNonEmptyString(t, iocRequireObject(t, iocCall(t, c.base, "GET", "/users", nil, parentHdrs).body, "User"), "ID")

	// New device acquires an unauthenticated session and initiates the QR fork.
	gUID, gTok, _ := iocUnauthSession(t, c.base)
	unauthHdrs := iocAuthHeaders(gUID, gTok)

	initResp := iocCall(t, c.base, "GET", "/auth/v4/sessions/forks", nil, unauthHdrs)
	iocCheckEnvelope(t, initResp)
	selector := iocRequireNonEmptyString(t, initResp.body, "Selector")
	userCode := iocRequireNonEmptyString(t, initResp.body, "UserCode")

	// Pulling before approval returns a pending error (422 / 9300).
	pending := iocCall(t, c.base, "GET", "/auth/v4/sessions/forks/"+selector, nil, unauthHdrs)
	iocCheckErrorEnvelope(t, pending, http.StatusUnprocessableEntity, 9300)

	// Signed-in device pushes the fork using UserCode + Payload.
	qrPayload := base64.StdEncoding.EncodeToString([]byte("encrypted-qr-key-payload"))
	pushResp := iocCall(t, c.base, "POST", "/auth/v4/sessions/forks", J{
		"ChildClientID": "iOSDrive",
		"Independent":   1,
		"UserCode":      userCode,
		"Payload":       qrPayload,
	}, parentHdrs)
	iocCheckEnvelope(t, pushResp)
	if pushedSel := iocRequireNonEmptyString(t, pushResp.body, "Selector"); pushedSel != selector {
		t.Errorf("pushed Selector = %q, want %q", pushedSel, selector)
	}

	// New device pulls the completed fork and checks all documented fields.
	pullResp := iocCall(t, c.base, "GET", "/auth/v4/sessions/forks/"+selector, nil, unauthHdrs)
	iocCheckEnvelope(t, pullResp)
	if gotPayload := iocRequireString(t, pullResp.body, "Payload"); gotPayload != qrPayload {
		t.Errorf("Payload = %q, want %q", gotPayload, qrPayload)
	}
	newUID := iocRequireNonEmptyString(t, pullResp.body, "UID")
	newAccess := iocRequireNonEmptyString(t, pullResp.body, "AccessToken")
	iocRequireNonEmptyString(t, pullResp.body, "RefreshToken")
	if iocRequireNumber(t, pullResp.body, "ExpiresIn") <= 0 {
		t.Errorf("ExpiresIn <= 0: %v", pullResp.body["ExpiresIn"])
	}
	if tokType := iocRequireNonEmptyString(t, pullResp.body, "TokenType"); tokType != "Bearer" {
		t.Errorf("TokenType = %q, want Bearer", tokType)
	}
	iocRequireNonEmptyString(t, pullResp.body, "Scope")
	if !slices.Contains(iocRequireStringArray(t, pullResp.body, "Scopes"), "drive") {
		t.Errorf("Scopes missing drive: %v", pullResp.body["Scopes"])
	}
	if gotUserID := iocRequireNonEmptyString(t, pullResp.body, "UserID"); gotUserID != parentUserID {
		t.Errorf("UserID = %q, want %q", gotUserID, parentUserID)
	}

	iocCheckEnvelope(t, iocCall(t, c.base, "GET", "/users", nil, iocAuthHeaders(newUID, newAccess)))
}

// TestIOSCore_UsersAvailableAliases verifies that GET /users/available (both
// ?Name= and ?ParseDomain=1&Name=) and GET /users/availableExternal answer
// identically to their /core/v4 twins across available, taken, invalid, and
// signup-disabled cases.
// Docs: docs/inventory/apple.md item 6; docs/inventory/apple/protoncore.md section 4.
func TestIOSCore_UsersAvailableAliases(t *testing.T) {
	c, st := newServerCfg(t, server.Config{AllowSignup: true, Domain: "drive.test"})
	if _, err := account.Create(st, account.Params{
		Name: "alice", Email: "alice@drive.test", Password: []byte("pw-long-enough"), MaxSpace: 1 << 30,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := account.Create(st, account.Params{
		Name: "ext@outside.test", Email: "ext@outside.test", Password: []byte("pw-long-enough"), MaxSpace: 1 << 30,
	}); err != nil {
		t.Fatal(err)
	}
	gUID, gTok, _ := iocUnauthSession(t, c.base)
	unauthHdrs := iocAuthHeaders(gUID, gTok)

	for _, tc := range []struct {
		name       string
		legacyPath string
		corePath   string
		wantStatus int
		wantCode   float64
	}{
		{"name_available", "/users/available?Name=fresh", "/core/v4/users/available?Name=fresh", http.StatusOK, 1000},
		{"name_taken", "/users/available?Name=alice", "/core/v4/users/available?Name=alice", http.StatusConflict, 12106},
		{"parse_domain_available", "/users/available?ParseDomain=1&Name=fresh%40drive.test", "/core/v4/users/available?ParseDomain=1&Name=fresh%40drive.test", http.StatusOK, 1000},
		{"parse_domain_taken", "/users/available?ParseDomain=1&Name=alice%40drive.test", "/core/v4/users/available?ParseDomain=1&Name=alice%40drive.test", http.StatusConflict, 12106},
		{"parse_domain_wrong_domain", "/users/available?ParseDomain=1&Name=fresh%40other.test", "/core/v4/users/available?ParseDomain=1&Name=fresh%40other.test", http.StatusUnprocessableEntity, 2001},
		{"external_available", "/users/availableExternal?Name=new%40outside.test", "/core/v4/users/availableExternal?Name=new%40outside.test", http.StatusOK, 1000},
		{"external_taken", "/users/availableExternal?Name=ext%40outside.test", "/core/v4/users/availableExternal?Name=ext%40outside.test", http.StatusConflict, 12107},
		{"external_invalid", "/users/availableExternal?Name=notanemail", "/core/v4/users/availableExternal?Name=notanemail", http.StatusUnprocessableEntity, 2001},
	} {
		t.Run(tc.name, func(t *testing.T) {
			legacy := iocCall(t, c.base, "GET", tc.legacyPath, nil, unauthHdrs)
			core := iocCall(t, c.base, "GET", tc.corePath, nil, unauthHdrs)
			if tc.wantStatus == http.StatusOK {
				iocCheckEnvelope(t, legacy)
				iocCheckEnvelope(t, core)
			} else {
				iocCheckErrorEnvelope(t, legacy, tc.wantStatus, tc.wantCode)
				iocCheckErrorEnvelope(t, core, tc.wantStatus, tc.wantCode)
			}
			iocEqualJSON(t, tc.legacyPath+" vs "+tc.corePath, legacy.body, core.body)
		})
	}

	// Signup disabled: both unversioned and /core/v4 twins must answer 422 / 12087.
	closed, _ := newServerCfg(t, server.Config{AllowSignup: false, Domain: "drive.test"})
	for _, pair := range [][2]string{
		{"/users/available?Name=fresh", "/core/v4/users/available?Name=fresh"},
		{"/users/availableExternal?Name=fresh%40outside.test", "/core/v4/users/availableExternal?Name=fresh%40outside.test"},
	} {
		r1 := iocCall(t, closed.base, "GET", pair[0], nil, nil)
		r2 := iocCall(t, closed.base, "GET", pair[1], nil, nil)
		iocCheckErrorEnvelope(t, r1, http.StatusUnprocessableEntity, 12087)
		iocCheckErrorEnvelope(t, r2, http.StatusUnprocessableEntity, 12087)
		iocEqualJSON(t, "signup disabled "+pair[0], r1.body, r2.body)
	}
}

// TestIOSCore_SignupCodeAndCheckAliases verifies POST /users/code vs
// POST /core/v4/users/code and PUT /users/check vs PUT /core/v4/users/check,
// including ProtonCore's documented error codes 2500 (email already used) and
// 12087 (invalid verification code).
// Docs: docs/inventory/apple.md item 6; docs/inventory/apple/protoncore.md sections 0.5, 4.
func TestIOSCore_SignupCodeAndCheckAliases(t *testing.T) {
	t.Run("without_mailer", func(t *testing.T) {
		c, st := newServerCfg(t, server.Config{AllowSignup: true, Domain: "drive.test"})
		if _, err := account.Create(st, account.Params{
			Name: "taken@mail.test", Email: "taken@mail.test", Password: []byte("pw-long-enough"), MaxSpace: 1 << 30,
		}); err != nil {
			t.Fatal(err)
		}
		gUID, gTok, _ := iocUnauthSession(t, c.base)
		unauthHdrs := iocAuthHeaders(gUID, gTok)

		codeBody := J{"Type": "email", "Destination": J{"Address": "fresh@mail.test"}}
		cLegacy := iocCall(t, c.base, "POST", "/users/code", codeBody, unauthHdrs)
		cCore := iocCall(t, c.base, "POST", "/core/v4/users/code", codeBody, unauthHdrs)
		iocCheckEnvelope(t, cLegacy)
		iocCheckEnvelope(t, cCore)
		iocEqualJSON(t, "POST /users/code vs /core/v4/users/code", cLegacy.body, cCore.body)

		checkBody := J{"Token": "fresh@mail.test:123456", "TokenType": "email", "Type": 2}
		kLegacy := iocCall(t, c.base, "PUT", "/users/check", checkBody, unauthHdrs)
		kCore := iocCall(t, c.base, "PUT", "/core/v4/users/check", checkBody, unauthHdrs)
		iocCheckEnvelope(t, kLegacy)
		iocCheckEnvelope(t, kCore)
		iocEqualJSON(t, "PUT /users/check vs /core/v4/users/check", kLegacy.body, kCore.body)

		takenBody := J{"Token": "taken@mail.test:123456", "TokenType": "email", "Type": 2}
		tLegacy := iocCall(t, c.base, "PUT", "/users/check", takenBody, unauthHdrs)
		tCore := iocCall(t, c.base, "PUT", "/core/v4/users/check", takenBody, unauthHdrs)
		iocCheckErrorEnvelope(t, tLegacy, http.StatusUnprocessableEntity, 2500)
		iocCheckErrorEnvelope(t, tCore, http.StatusUnprocessableEntity, 2500)
		iocEqualJSON(t, "taken PUT /users/check vs /core/v4/users/check", tLegacy.body, tCore.body)
	})

	t.Run("with_mailer", func(t *testing.T) {
		mails := make(fakeMailer, 8)
		c, _ := newServerCfg(t, server.Config{AllowSignup: true, Domain: "drive.test", Mailer: mails, BrandName: "Vault"})
		gUID, gTok, _ := iocUnauthSession(t, c.base)
		unauthHdrs := iocAuthHeaders(gUID, gTok)

		cLegacy := iocCall(t, c.base, "POST", "/users/code", J{"Type": "email", "Destination": J{"Address": "ios-verify@mail.test"}}, unauthHdrs)
		iocCheckEnvelope(t, cLegacy)
		legacyCode := sixDigits.FindString(mails.next(t).subject)
		if legacyCode == "" {
			t.Fatal("no 6-digit code mailed by POST /users/code")
		}

		cCore := iocCall(t, c.base, "POST", "/core/v4/users/code", J{"Type": "email", "Destination": J{"Address": "core-verify@mail.test"}}, unauthHdrs)
		iocCheckEnvelope(t, cCore)
		coreCode := sixDigits.FindString(mails.next(t).subject)
		if coreCode == "" {
			t.Fatal("no 6-digit code mailed by POST /core/v4/users/code")
		}
		iocEqualJSON(t, "mailed POST /users/code vs /core/v4/users/code", cLegacy.body, cCore.body)

		// Valid codes check cleanly on both paths (Type: 2 as ProtonCore sends).
		okLegacy := iocCall(t, c.base, "PUT", "/users/check", J{"Token": "ios-verify@mail.test:" + legacyCode, "TokenType": "email", "Type": 2}, unauthHdrs)
		okCore := iocCall(t, c.base, "PUT", "/core/v4/users/check", J{"Token": "core-verify@mail.test:" + coreCode, "TokenType": "email", "Type": 2}, unauthHdrs)
		iocCheckEnvelope(t, okLegacy)
		iocCheckEnvelope(t, okCore)
		iocEqualJSON(t, "valid PUT /users/check vs /core/v4/users/check", okLegacy.body, okCore.body)

		// Invalid code: assert parity between aliases AND ProtonCore's documented
		// error code 12087 (protoncore.md sections 0.5 and 4).
		wrongLegacy := "000000"
		if legacyCode == wrongLegacy {
			wrongLegacy = "111111"
		}
		wrongCore := "000000"
		if coreCode == wrongCore {
			wrongCore = "111111"
		}
		badLegacy := iocCall(t, c.base, "PUT", "/users/check", J{"Token": "ios-verify@mail.test:" + wrongLegacy, "TokenType": "email", "Type": 2}, unauthHdrs)
		badCore := iocCall(t, c.base, "PUT", "/core/v4/users/check", J{"Token": "core-verify@mail.test:" + wrongCore, "TokenType": "email", "Type": 2}, unauthHdrs)
		if badLegacy.status != badCore.status {
			t.Errorf("invalid check HTTP status differs: /users/check=%d vs /core/v4/users/check=%d", badLegacy.status, badCore.status)
		}
		iocEqualJSON(t, "invalid PUT /users/check vs /core/v4/users/check", badLegacy.body, badCore.body)
		iocCheckErrorEnvelope(t, badLegacy, http.StatusUnprocessableEntity, 12087)
		iocCheckErrorEnvelope(t, badCore, http.StatusUnprocessableEntity, 12087)
	})
}

// TestIOSCore_CreateUserAliases verifies POST /v4/users vs POST /core/v4/users
// and POST /users/external vs POST /core/v4/users/external, including iOS
// Payload challenges, human-verification email headers, duplicate errors, and
// signup-disabled refusal.
// Docs: docs/inventory/apple.md item 6; docs/inventory/apple/protoncore.md sections 0.5, 4.
func TestIOSCore_CreateUserAliases(t *testing.T) {
	t.Run("internal_and_external_no_mailer", func(t *testing.T) {
		c, _ := newServerCfg(t, server.Config{AllowSignup: true, Domain: "drive.test"})
		gUID, gTok, _ := iocUnauthSession(t, c.base)
		unauthHdrs := iocAuthHeaders(gUID, gTok)

		// Internal signup: POST /v4/users vs POST /core/v4/users.
		rLegacy := iocCall(t, c.base, "POST", "/v4/users", J{
			"Username": "iosuser",
			"Domain":   "drive.test",
			"Auth":     iocVerifier(t, c.base, "/auth/modulus", "pw-ios", unauthHdrs),
			"Payload":  iocChallengePayload(),
		}, unauthHdrs)
		rCore := iocCall(t, c.base, "POST", "/core/v4/users", J{
			"Username": "coreuser",
			"Domain":   "drive.test",
			"Auth":     iocVerifier(t, c.base, "/core/v4/auth/modulus", "pw-core", unauthHdrs),
			"Payload":  iocChallengePayload(),
		}, unauthHdrs)
		iocCheckEnvelope(t, rLegacy)
		iocCheckEnvelope(t, rCore)
		iocSameKeys(t, "POST /v4/users vs /core/v4/users", rLegacy.body, rCore.body)
		uLegacy := iocRequireObject(t, rLegacy.body, "User")
		uCore := iocRequireObject(t, rCore.body, "User")
		iocCheckUser(t, uLegacy)
		iocCheckUser(t, uCore)
		iocSameKeys(t, "POST /v4/users User vs /core/v4/users User", uLegacy, uCore)

		// Duplicate username parity.
		dupLegacy := iocCall(t, c.base, "POST", "/v4/users", J{
			"Username": "iosuser",
			"Auth":     iocVerifier(t, c.base, "/auth/modulus", "pw2", unauthHdrs),
		}, unauthHdrs)
		dupCore := iocCall(t, c.base, "POST", "/core/v4/users", J{
			"Username": "iosuser",
			"Auth":     iocVerifier(t, c.base, "/core/v4/auth/modulus", "pw2", unauthHdrs),
		}, unauthHdrs)
		iocCheckErrorEnvelope(t, dupLegacy, http.StatusConflict, 12106)
		iocCheckErrorEnvelope(t, dupCore, http.StatusConflict, 12106)
		iocEqualJSON(t, "duplicate POST /v4/users vs /core/v4/users", dupLegacy.body, dupCore.body)

		// External signup: POST /users/external vs POST /core/v4/users/external.
		extLegacy := iocCall(t, c.base, "POST", "/users/external", J{
			"Email":   "ext-ios@mail.test",
			"Auth":    iocVerifier(t, c.base, "/auth/modulus", "pw-ext-long", unauthHdrs),
			"Payload": iocChallengePayload(),
		}, unauthHdrs)
		extCore := iocCall(t, c.base, "POST", "/core/v4/users/external", J{
			"Email":   "ext-core@mail.test",
			"Auth":    iocVerifier(t, c.base, "/core/v4/auth/modulus", "pw-ext-long", unauthHdrs),
			"Payload": iocChallengePayload(),
		}, unauthHdrs)
		iocCheckEnvelope(t, extLegacy)
		iocCheckEnvelope(t, extCore)
		iocSameKeys(t, "POST /users/external vs /core/v4/users/external", extLegacy.body, extCore.body)
		iocCheckUser(t, iocRequireObject(t, extLegacy.body, "User"))
		iocCheckUser(t, iocRequireObject(t, extCore.body, "User"))

		// Duplicate external email parity.
		dupExt1 := iocCall(t, c.base, "POST", "/users/external", J{
			"Email": "ext-ios@mail.test",
			"Auth":  iocVerifier(t, c.base, "/auth/modulus", "pw-ext2", unauthHdrs),
		}, unauthHdrs)
		dupExt2 := iocCall(t, c.base, "POST", "/core/v4/users/external", J{
			"Email": "ext-ios@mail.test",
			"Auth":  iocVerifier(t, c.base, "/core/v4/auth/modulus", "pw-ext2", unauthHdrs),
		}, unauthHdrs)
		iocCheckErrorEnvelope(t, dupExt1, http.StatusConflict, 12106)
		iocCheckErrorEnvelope(t, dupExt2, http.StatusConflict, 12106)
		iocEqualJSON(t, "duplicate POST /users/external vs /core/v4/users/external", dupExt1.body, dupExt2.body)

		// Both newly created accounts can log in via SRP.
		iocSRPLogin(t, c.base, "iosuser", "pw-ios", nil)
		iocSRPLogin(t, c.base, "ext-ios@mail.test", "pw-ext-long", nil)
	})

	t.Run("external_with_hv_headers", func(t *testing.T) {
		mails := make(fakeMailer, 8)
		c, _ := newServerCfg(t, server.Config{AllowSignup: true, Domain: "drive.test", Mailer: mails, BrandName: "Vault"})
		gUID, gTok, _ := iocUnauthSession(t, c.base)
		unauthHdrs := iocAuthHeaders(gUID, gTok)

		// Without HV headers: both paths answer 9001 with Details.HumanVerificationMethods/Token.
		hv1 := iocCall(t, c.base, "POST", "/users/external", J{
			"Email": "hv1@mail.test", "Auth": iocVerifier(t, c.base, "/auth/modulus", "pw", unauthHdrs),
		}, unauthHdrs)
		hv2 := iocCall(t, c.base, "POST", "/core/v4/users/external", J{
			"Email": "hv2@mail.test", "Auth": iocVerifier(t, c.base, "/core/v4/auth/modulus", "pw", unauthHdrs),
		}, unauthHdrs)
		for _, r := range []iocResp{hv1, hv2} {
			iocCheckErrorEnvelope(t, r, http.StatusUnprocessableEntity, 9001)
			details := iocRequireObject(t, r.body, "Details")
			iocRequireNonEmptyString(t, details, "HumanVerificationToken")
			if methods := iocRequireStringArray(t, details, "HumanVerificationMethods"); !slices.Contains(methods, "email") {
				t.Fatalf("HumanVerificationMethods = %v, want email", methods)
			}
		}

		// Request codes and complete signup via HV headers.
		iocCheckEnvelope(t, iocCall(t, c.base, "POST", "/users/code", J{"Type": "email", "Destination": J{"Address": "hv1@mail.test"}}, unauthHdrs))
		code1 := sixDigits.FindString(mails.next(t).subject)
		iocCheckEnvelope(t, iocCall(t, c.base, "POST", "/core/v4/users/code", J{"Type": "email", "Destination": J{"Address": "hv2@mail.test"}}, unauthHdrs))
		code2 := sixDigits.FindString(mails.next(t).subject)

		ok1 := iocCall(t, c.base, "POST", "/users/external", J{
			"Email":   "hv1@mail.test",
			"Auth":    iocVerifier(t, c.base, "/auth/modulus", "pw", unauthHdrs),
			"Payload": iocChallengePayload(),
		}, iocWithHeaders(unauthHdrs, map[string]string{
			"x-pm-human-verification-token-type": "email",
			"x-pm-human-verification-token":      "hv1@mail.test:" + code1,
		}))
		ok2 := iocCall(t, c.base, "POST", "/core/v4/users/external", J{
			"Email":   "hv2@mail.test",
			"Auth":    iocVerifier(t, c.base, "/core/v4/auth/modulus", "pw", unauthHdrs),
			"Payload": iocChallengePayload(),
		}, iocWithHeaders(unauthHdrs, map[string]string{
			"x-pm-human-verification-token-type": "email",
			"x-pm-human-verification-token":      "hv2@mail.test:" + code2,
		}))
		iocCheckEnvelope(t, ok1)
		iocCheckEnvelope(t, ok2)
		iocSameKeys(t, "HV external signup parity", ok1.body, ok2.body)
	})

	t.Run("signup_disabled", func(t *testing.T) {
		closed, _ := newServerCfg(t, server.Config{AllowSignup: false, Domain: "drive.test"})
		authObj := iocVerifier(t, closed.base, "/auth/modulus", "pw", nil)
		for _, tc := range []struct {
			legacy, core string
			body         J
		}{
			{"/v4/users", "/core/v4/users", J{"Username": "eve", "Auth": authObj}},
			{"/users/external", "/core/v4/users/external", J{"Email": "eve@mail.test", "Auth": authObj}},
		} {
			r1 := iocCall(t, closed.base, "POST", tc.legacy, tc.body, nil)
			r2 := iocCall(t, closed.base, "POST", tc.core, tc.body, nil)
			iocCheckErrorEnvelope(t, r1, http.StatusUnprocessableEntity, 12087)
			iocCheckErrorEnvelope(t, r2, http.StatusUnprocessableEntity, 12087)
			iocEqualJSON(t, "disabled "+tc.legacy+" vs "+tc.core, r1.body, r2.body)
		}
	})
}

// TestIOSCore_KeysSetupAndAddressAliases verifies POST /keys/setup vs
// POST /core/v4/keys/setup and POST /keys/address vs POST /core/v4/keys/address
// (both initial address-key migration without password proof and secondary key
// creation with inline SRP proof), checking SignedKeyList and Auth fields.
// Docs: docs/inventory/apple.md item 6; docs/inventory/apple/protoncore.md section 3 (POST /keys/setup, POST /keys/address).
func TestIOSCore_KeysSetupAndAddressAliases(t *testing.T) {
	c, _ := newServerCfg(t, server.Config{AllowSignup: true, Domain: "drive.test"})

	createAndLogin := func(username, password string) (map[string]string, string, string) {
		t.Helper()
		gUID, gTok, _ := iocUnauthSession(t, c.base)
		unauthHdrs := iocAuthHeaders(gUID, gTok)
		iocCheckEnvelope(t, iocCall(t, c.base, "POST", "/v4/users", J{
			"Username": username,
			"Domain":   "drive.test",
			"Auth":     iocVerifier(t, c.base, "/auth/modulus", password, unauthHdrs),
		}, unauthHdrs))
		_, auth := iocSRPLogin(t, c.base, username, password, unauthHdrs)
		hdrs := iocAuthHeaders(
			iocRequireNonEmptyString(t, auth.body, "UID"),
			iocRequireNonEmptyString(t, auth.body, "AccessToken"),
		)
		addrs := iocRequireArray(t, iocCall(t, c.base, "GET", "/addresses", nil, hdrs).body, "Addresses")
		addr := addrs[0].(J)
		return hdrs, iocRequireNonEmptyString(t, addr, "ID"), iocRequireNonEmptyString(t, addr, "Email")
	}

	// Part 1: POST /keys/setup vs POST /core/v4/keys/setup with full iOS payload.
	h1, addr1, email1 := createAndLogin("ioskeys", "pw-setup")
	h2, addr2, email2 := createAndLogin("corekeys", "pw-setup")

	buildSetupBody := func(addrID, email, modPath string, hdrs map[string]string) J {
		keys, _ := clientKeys(t, "pw-setup", addrID, email)
		aks := keys["AddressKeys"].([]J)
		aks[0]["SignedKeyList"] = iocSignedKeyList()
		keys["Auth"] = iocVerifier(t, c.base, modPath, "pw-setup", hdrs)
		return keys
	}

	body1 := buildSetupBody(addr1, email1, "/auth/modulus", h1)
	body2 := buildSetupBody(addr2, email2, "/core/v4/auth/modulus", h2)
	s1 := iocCall(t, c.base, "POST", "/keys/setup", body1, h1)
	s2 := iocCall(t, c.base, "POST", "/core/v4/keys/setup", body2, h2)
	iocCheckEnvelope(t, s1)
	iocCheckEnvelope(t, s2)
	iocSameKeys(t, "POST /keys/setup vs /core/v4/keys/setup", s1.body, s2.body)
	iocCheckUser(t, iocRequireObject(t, s1.body, "User"))
	iocCheckUser(t, iocRequireObject(t, s2.body, "User"))

	// Repeating setup when keys already exist answers 422 / 2500 on both.
	rep1 := iocCall(t, c.base, "POST", "/keys/setup", body1, h1)
	rep2 := iocCall(t, c.base, "POST", "/core/v4/keys/setup", body2, h2)
	iocCheckErrorEnvelope(t, rep1, http.StatusUnprocessableEntity, 2500)
	iocCheckErrorEnvelope(t, rep2, http.StatusUnprocessableEntity, 2500)
	iocEqualJSON(t, "repeat POST /keys/setup vs /core/v4/keys/setup", rep1.body, rep2.body)

	// Part 2: POST /keys/address vs POST /core/v4/keys/address.
	// First address key (migration of an address with 0 keys) needs no password proof.
	setupUserKeyOnly := func(username, setupPath string) (map[string]string, string, string, *crypto.KeyRing) {
		t.Helper()
		hdrs, addrID, email := createAndLogin(username, "pw-addr")
		rawSalt := randBytes(16)
		pass, err := account.KeyPassphrase([]byte("pw-addr"), rawSalt)
		if err != nil {
			t.Fatal(err)
		}
		userKey, userArm := lockedKey(t, email, pass)
		userKR, err := crypto.NewKeyRing(userKey)
		if err != nil {
			t.Fatal(err)
		}
		iocCheckEnvelope(t, iocCall(t, c.base, "POST", setupPath, J{
			"PrimaryKey":  userArm,
			"KeySalt":     base64.StdEncoding.EncodeToString(rawSalt),
			"AddressKeys": []J{},
			"Auth":        iocVerifier(t, c.base, "/auth/modulus", "pw-addr", hdrs),
		}, hdrs))
		return hdrs, addrID, email, userKR
	}

	ah1, aID1, aEmail1, kr1 := setupUserKeyOnly("iosaddr", "/keys/setup")
	ah2, aID2, aEmail2, kr2 := setupUserKeyOnly("coreaddr", "/core/v4/keys/setup")

	ak1 := merge(addressKey(t, kr1, aID1, aEmail1, 1), J{"SignedKeyList": iocSignedKeyList()})
	ak2 := merge(addressKey(t, kr2, aID2, aEmail2, 1), J{"SignedKeyList": iocSignedKeyList()})
	k1 := iocCall(t, c.base, "POST", "/keys/address", ak1, ah1)
	k2 := iocCall(t, c.base, "POST", "/core/v4/keys/address", ak2, ah2)
	iocCheckEnvelope(t, k1)
	iocCheckEnvelope(t, k2)
	iocSameKeys(t, "first POST /keys/address vs /core/v4/keys/address", k1.body, k2.body)
	keyObj1 := iocRequireObject(t, k1.body, "Key")
	keyObj2 := iocRequireObject(t, k2.body, "Key")
	iocCheckKey(t, keyObj1, true)
	iocCheckKey(t, keyObj2, true)
	iocSameKeys(t, "POST /keys/address Key object parity", keyObj1, keyObj2)
	if iocRequireIntRange(t, keyObj1, "Primary", 0, 1) != 1 {
		t.Errorf("first address key Primary = %v, want 1", keyObj1["Primary"])
	}

	// Second address key requires password proof on both paths.
	ak1b := merge(addressKey(t, kr1, aID1, aEmail1, 1), J{"SignedKeyList": iocSignedKeyList()})
	ak2b := merge(addressKey(t, kr2, aID2, aEmail2, 1), J{"SignedKeyList": iocSignedKeyList()})
	noProof1 := iocCall(t, c.base, "POST", "/keys/address", ak1b, ah1)
	noProof2 := iocCall(t, c.base, "POST", "/core/v4/keys/address", ak2b, ah2)
	iocCheckErrorEnvelope(t, noProof1, http.StatusForbidden, 9101)
	iocCheckErrorEnvelope(t, noProof2, http.StatusForbidden, 9101)
	iocEqualJSON(t, "unproven second POST /keys/address vs /core/v4/keys/address", noProof1.body, noProof2.body)

	p1, _ := iocReauthProof(t, c.base, "", "pw-addr", ah1)
	p2, _ := iocReauthProof(t, c.base, "", "pw-addr", ah2)
	ok1b := iocCall(t, c.base, "POST", "/keys/address", merge(ak1b, p1), ah1)
	ok2b := iocCall(t, c.base, "POST", "/core/v4/keys/address", merge(ak2b, p2), ah2)
	iocCheckEnvelope(t, ok1b)
	iocCheckEnvelope(t, ok2b)
	iocCheckKey(t, iocRequireObject(t, ok1b.body, "Key"), true)
	iocCheckKey(t, iocRequireObject(t, ok2b.body, "Key"), true)
	iocSameKeys(t, "proven second POST /keys/address vs /core/v4/keys/address", ok1b.body, ok2b.body)
}

// TestIOSCore_KeysPrivateAlias verifies PUT /keys/private vs
// PUT /core/v4/keys/private, including both the v1 Keys and UserKeys request
// fields, inline SRP proof, exact Code == 1000 requirement, and key re-locking.
// Docs: docs/inventory/apple.md item 6; docs/inventory/apple/protoncore.md section 6 (PUT /keys/private).
func TestIOSCore_KeysPrivateAlias(t *testing.T) {
	c, st := newServerCfg(t, server.Config{Domain: "drive.test"})
	for _, u := range []string{"alice1", "alice2"} {
		if _, err := account.Create(st, account.Params{
			Name: u, Email: u + "@drive.test", Password: []byte("first password"), MaxSpace: 1 << 30,
		}); err != nil {
			t.Fatal(err)
		}
	}

	_, auth1 := iocSRPLogin(t, c.base, "alice1", "first password", nil)
	_, auth2 := iocSRPLogin(t, c.base, "alice2", "first password", nil)
	h1 := iocAuthHeaders(iocRequireNonEmptyString(t, auth1.body, "UID"), iocRequireNonEmptyString(t, auth1.body, "AccessToken"))
	h2 := iocAuthHeaders(iocRequireNonEmptyString(t, auth2.body, "UID"), iocRequireNonEmptyString(t, auth2.body, "AccessToken"))

	kid1, uk1 := iocUnlockUserKey(t, c.base, "first password", h1)
	kid2, uk2 := iocUnlockUserKey(t, c.base, "first password", h2)
	arm1, salt1 := relock(t, uk1, "second password")
	arm2, salt2 := relock(t, uk2, "second password")

	// Legacy path uses v1 Keys field; /core/v4 uses UserKeys.
	req1 := J{
		"KeySalt": salt1,
		"Keys":    []J{{"ID": kid1, "PrivateKey": arm1}},
		"Auth":    iocVerifier(t, c.base, "/auth/modulus", "second password", h1),
	}
	req2 := J{
		"KeySalt":  salt2,
		"UserKeys": []J{{"ID": kid2, "PrivateKey": arm2}},
		"Auth":     iocVerifier(t, c.base, "/core/v4/auth/modulus", "second password", h2),
	}

	// Without proof: both answer 403 / 9101.
	np1 := iocCall(t, c.base, "PUT", "/keys/private", req1, h1)
	np2 := iocCall(t, c.base, "PUT", "/core/v4/keys/private", req2, h2)
	iocCheckErrorEnvelope(t, np1, http.StatusForbidden, 9101)
	iocCheckErrorEnvelope(t, np2, http.StatusForbidden, 9101)
	iocEqualJSON(t, "unproven PUT /keys/private vs /core/v4/keys/private", np1.body, np2.body)

	// Wrong password proof: both answer 422 / 8002.
	wp1, _ := iocReauthProof(t, c.base, "", "wrong password", h1)
	wp2, _ := iocReauthProof(t, c.base, "", "wrong password", h2)
	bad1 := iocCall(t, c.base, "PUT", "/keys/private", merge(req1, wp1), h1)
	bad2 := iocCall(t, c.base, "PUT", "/core/v4/keys/private", merge(req2, wp2), h2)
	iocCheckErrorEnvelope(t, bad1, http.StatusUnprocessableEntity, 8002)
	iocCheckErrorEnvelope(t, bad2, http.StatusUnprocessableEntity, 8002)
	iocEqualJSON(t, "wrong-proof PUT /keys/private vs /core/v4/keys/private", bad1.body, bad2.body)

	// Valid inline proof: Code must be exact 1000, ServerProof must match.
	p1, exp1 := iocReauthProof(t, c.base, "", "first password", h1)
	p2, exp2 := iocReauthProof(t, c.base, "", "first password", h2)
	ok1 := iocCall(t, c.base, "PUT", "/keys/private", merge(req1, p1), h1)
	ok2 := iocCall(t, c.base, "PUT", "/core/v4/keys/private", merge(req2, p2), h2)
	iocCheckExactCode1000(t, ok1)
	iocCheckExactCode1000(t, ok2)
	if sp := iocRequireNonEmptyString(t, ok1.body, "ServerProof"); sp != exp1 {
		t.Errorf("PUT /keys/private ServerProof = %q, want %q", sp, exp1)
	}
	if sp := iocRequireNonEmptyString(t, ok2.body, "ServerProof"); sp != exp2 {
		t.Errorf("PUT /core/v4/keys/private ServerProof = %q, want %q", sp, exp2)
	}
	iocSameKeys(t, "PUT /keys/private vs /core/v4/keys/private", ok1.body, ok2.body)

	// PUT /keys/private also accepts UserKeys (v2 field) and updates both login and key unlock.
	arm1b, salt1b := relock(t, uk1, "third password")
	p1b, exp1b := iocReauthProof(t, c.base, "", "second password", h1)
	ok1b := iocCall(t, c.base, "PUT", "/keys/private", merge(J{
		"KeySalt":  salt1b,
		"UserKeys": []J{{"ID": kid1, "PrivateKey": arm1b}},
		"Auth":     iocVerifier(t, c.base, "/auth/modulus", "third password", h1),
	}, p1b), h1)
	iocCheckExactCode1000(t, ok1b)
	if sp := iocRequireNonEmptyString(t, ok1b.body, "ServerProof"); sp != exp1b {
		t.Errorf("PUT /keys/private (UserKeys) ServerProof = %q, want %q", sp, exp1b)
	}

	_, newAuth := iocSRPLogin(t, c.base, "alice1", "third password", nil)
	newH1 := iocAuthHeaders(iocRequireNonEmptyString(t, newAuth.body, "UID"), iocRequireNonEmptyString(t, newAuth.body, "AccessToken"))
	iocUnlockUserKey(t, c.base, "third password", newH1)
	iocSRPLogin(t, c.base, "alice2", "second password", nil)
}

// TestIOSCore_SettingsPasswordAlias verifies PUT /settings/password vs
// PUT /core/v4/settings/password: missing-proof 403/9101, wrong-proof 422/8002,
// valid inline proof returning exact Code == 1000 and ServerProof, login switch
// to the new password, and untouched KeySalt.
// Docs: docs/inventory/apple.md item 6; docs/inventory/apple/protoncore.md section 6 (PUT /settings/password).
func TestIOSCore_SettingsPasswordAlias(t *testing.T) {
	c, st := newServerCfg(t, server.Config{Domain: "drive.test"})
	for _, u := range []string{"bob1", "bob2"} {
		if _, err := account.Create(st, account.Params{
			Name: u, Email: u + "@drive.test", Password: []byte("first password"), MaxSpace: 1 << 30,
		}); err != nil {
			t.Fatal(err)
		}
	}

	_, auth1 := iocSRPLogin(t, c.base, "bob1", "first password", nil)
	_, auth2 := iocSRPLogin(t, c.base, "bob2", "first password", nil)
	h1 := iocAuthHeaders(iocRequireNonEmptyString(t, auth1.body, "UID"), iocRequireNonEmptyString(t, auth1.body, "AccessToken"))
	h2 := iocAuthHeaders(iocRequireNonEmptyString(t, auth2.body, "UID"), iocRequireNonEmptyString(t, auth2.body, "AccessToken"))

	origSalt := iocRequireNonEmptyString(t, iocCheckKeySalts(t, iocCall(t, c.base, "GET", "/keys/salts", nil, h1).body)[0].(J), "KeySalt")

	v1 := J{"Auth": iocVerifier(t, c.base, "/auth/modulus", "second password", h1)}
	v2 := J{"Auth": iocVerifier(t, c.base, "/core/v4/auth/modulus", "second password", h2)}

	// Without proof: 403 / 9101 parity.
	np1 := iocCall(t, c.base, "PUT", "/settings/password", v1, h1)
	np2 := iocCall(t, c.base, "PUT", "/core/v4/settings/password", v2, h2)
	iocCheckErrorEnvelope(t, np1, http.StatusForbidden, 9101)
	iocCheckErrorEnvelope(t, np2, http.StatusForbidden, 9101)
	iocEqualJSON(t, "unproven PUT /settings/password vs /core/v4/settings/password", np1.body, np2.body)

	// Wrong password proof: 422 / 8002 parity.
	wp1, _ := iocReauthProof(t, c.base, "", "wrong password", h1)
	wp2, _ := iocReauthProof(t, c.base, "", "wrong password", h2)
	bad1 := iocCall(t, c.base, "PUT", "/settings/password", merge(v1, wp1), h1)
	bad2 := iocCall(t, c.base, "PUT", "/core/v4/settings/password", merge(v2, wp2), h2)
	iocCheckErrorEnvelope(t, bad1, http.StatusUnprocessableEntity, 8002)
	iocCheckErrorEnvelope(t, bad2, http.StatusUnprocessableEntity, 8002)
	iocEqualJSON(t, "wrong-proof PUT /settings/password vs /core/v4/settings/password", bad1.body, bad2.body)

	// Valid inline proof: Code must be exact 1000 and ServerProof must match.
	p1, exp1 := iocReauthProof(t, c.base, "", "first password", h1)
	p2, exp2 := iocReauthProof(t, c.base, "", "first password", h2)
	ok1 := iocCall(t, c.base, "PUT", "/settings/password", merge(v1, p1), h1)
	ok2 := iocCall(t, c.base, "PUT", "/core/v4/settings/password", merge(v2, p2), h2)
	iocCheckExactCode1000(t, ok1)
	iocCheckExactCode1000(t, ok2)
	if sp := iocRequireNonEmptyString(t, ok1.body, "ServerProof"); sp != exp1 {
		t.Errorf("PUT /settings/password ServerProof = %q, want %q", sp, exp1)
	}
	if sp := iocRequireNonEmptyString(t, ok2.body, "ServerProof"); sp != exp2 {
		t.Errorf("PUT /core/v4/settings/password ServerProof = %q, want %q", sp, exp2)
	}
	iocSameKeys(t, "PUT /settings/password vs /core/v4/settings/password", ok1.body, ok2.body)

	// New password logs in; key salt stayed untouched (login-only password change).
	_, newAuth1 := iocSRPLogin(t, c.base, "bob1", "second password", nil)
	iocSRPLogin(t, c.base, "bob2", "second password", nil)
	newH1 := iocAuthHeaders(iocRequireNonEmptyString(t, newAuth1.body, "UID"), iocRequireNonEmptyString(t, newAuth1.body, "AccessToken"))
	afterSalt := iocRequireNonEmptyString(t, iocCheckKeySalts(t, iocCall(t, c.base, "GET", "/keys/salts", nil, newH1).body)[0].(J), "KeySalt")
	if afterSalt != origSalt {
		t.Errorf("KeySalt changed on login-password update: got %q, want %q", afterSalt, origSalt)
	}
}

// TestIOSCore_AccountBootstrapAux verifies the remaining ProtonCore iOS account
// bootstrap, telemetry, push, reachability, StoreKit UUID, deletion precheck,
// and session-recovery abort endpoints.
// Docs: docs/inventory/apple/protoncore.md sections 4, 5 (GET /auth/v4/sessions/uuid), 6; apple/other.md.
func TestIOSCore_AccountBootstrapAux(t *testing.T) {
	c, st := newServerCfg(t, server.Config{AllowSignup: true, Domain: "drive.test"})
	if _, err := account.Create(st, account.Params{
		Name: "alice", Email: "alice@drive.test", Password: []byte("correct horse"), MaxSpace: 1 << 30,
	}); err != nil {
		t.Fatal(err)
	}

	gUID, gTok, _ := iocUnauthSession(t, c.base)
	unauthHdrs := iocAuthHeaders(gUID, gTok)

	// GET /core/v4/domains/available?Type=signup and ?Type=login.
	for _, q := range []string{"signup", "login"} {
		domResp := iocCall(t, c.base, "GET", "/core/v4/domains/available?Type="+q, nil, unauthHdrs)
		iocCheckEnvelope(t, domResp)
		domains := iocRequireStringArray(t, domResp.body, "Domains")
		if !slices.Contains(domains, "drive.test") {
			t.Errorf("GET /core/v4/domains/available?Type=%s: Domains = %v, want drive.test", q, domains)
		}
	}

	// GET /auth/v4/password-policies.
	polResp := iocCall(t, c.base, "GET", "/auth/v4/password-policies", nil, unauthHdrs)
	iocCheckEnvelope(t, polResp)
	iocRequireArray(t, polResp.body, "PasswordPolicies")

	// POST /core/v4/validate/email and /phone.
	iocCheckEnvelope(t, iocCall(t, c.base, "POST", "/core/v4/validate/email", J{"Email": "ok@mail.test"}, unauthHdrs))
	badEmail := iocCall(t, c.base, "POST", "/core/v4/validate/email", J{"Email": "not-an-email"}, unauthHdrs)
	iocCheckErrorEnvelope(t, badEmail, http.StatusUnprocessableEntity, 2001)
	iocCheckEnvelope(t, iocCall(t, c.base, "POST", "/core/v4/validate/phone", J{"Phone": "+14155550100"}, unauthHdrs))

	// HEAD /core/v4/tests/ping (reachability probe).
	ping := iocCall(t, c.base, "HEAD", "/core/v4/tests/ping", nil, unauthHdrs)
	if ping.status != http.StatusOK {
		t.Fatalf("HEAD /core/v4/tests/ping: status = %d, want 200", ping.status)
	}
	iocCheckHeaders(t, ping)

	// POST /data/v1/metrics (with x-msg-priority: 6) and POST /data/v1/stats.
	metricsResp := iocCall(t, c.base, "POST", "/data/v1/metrics", J{
		"Metrics": []J{{
			"Name":      "ios_core_login_total",
			"Version":   1,
			"Timestamp": time.Now().Unix(),
			"Data":      J{"Value": 1, "Labels": J{"status": "success"}},
		}},
	}, iocWithHeaders(unauthHdrs, map[string]string{"x-msg-priority": "6"}))
	iocCheckEnvelope(t, metricsResp)

	statsResp := iocCall(t, c.base, "POST", "/data/v1/stats", J{
		"MeasurementGroup": "drive.ios.signup",
		"Event":            "signup.screen.view",
		"Values":           J{"duration": 1.5},
		"Dimensions":       J{"flow": "external"},
	}, unauthHdrs)
	iocCheckEnvelope(t, statsResp)

	// Authenticated bootstrap / account-management routes.
	_, auth := iocSRPLogin(t, c.base, "alice", "correct horse", unauthHdrs)
	authUID := iocRequireNonEmptyString(t, auth.body, "UID")
	authHdrs := iocAuthHeaders(authUID, iocRequireNonEmptyString(t, auth.body, "AccessToken"))

	// GET /auth/v4/sessions/uuid (stable UUIDv4 for StoreKit appAccountToken).
	uuidRE := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	u1 := iocCall(t, c.base, "GET", "/auth/v4/sessions/uuid", nil, authHdrs)
	iocCheckEnvelope(t, u1)
	gotUUID := iocRequireNonEmptyString(t, u1.body, "UUID")
	if !uuidRE.MatchString(gotUUID) {
		t.Errorf("UUID = %q, want UUIDv4", gotUUID)
	}
	u2 := iocCall(t, c.base, "GET", "/auth/v4/sessions/uuid", nil, authHdrs)
	iocCheckEnvelope(t, u2)
	if iocRequireNonEmptyString(t, u2.body, "UUID") != gotUUID {
		t.Error("GET /auth/v4/sessions/uuid did not return a stable UUID")
	}

	// POST /core/v4/devices (APNs push registration).
	devResp := iocCall(t, c.base, "POST", "/core/v4/devices", J{
		"DeviceToken": "deadbeef",
		"Environment": 6,
		"PublicKey":   "-----BEGIN PGP PUBLIC KEY BLOCK-----\nfake\n-----END PGP PUBLIC KEY BLOCK-----",
	}, authHdrs)
	iocCheckEnvelope(t, devResp)

	// GET /core/v4/users/delete: an account outside any organization may
	// delete itself (the app then opens the lite app's delete page).
	iocCheckEnvelope(t, iocCall(t, c.base, "GET", "/core/v4/users/delete", nil, authHdrs))

	// POST /account/v1/recovery/session/abort (PasswordVerifier proof + 8002 on wrong password).
	iocCheckEnvelope(t, iocCall(t, c.base, "POST", "/account/v1/recovery/session", nil, authHdrs))
	userInGrace := iocRequireObject(t, iocCall(t, c.base, "GET", "/users", nil, authHdrs).body, "User")
	rec := iocRequireObject(t, userInGrace, "AccountRecovery")
	if iocRequireIntRange(t, rec, "State", 0, 4) != 1 {
		t.Fatalf("AccountRecovery.State = %v, want 1 (grace)", rec["State"])
	}
	iocRequireNumber(t, rec, "StartTime")
	iocRequireNumber(t, rec, "EndTime")
	if iocRequireNonEmptyString(t, rec, "UID") != authUID {
		t.Errorf("AccountRecovery.UID = %v, want %q", rec["UID"], authUID)
	}

	wrongProof, _ := iocReauthProof(t, c.base, "alice", "wrong password", authHdrs)
	badAbort := iocCall(t, c.base, "POST", "/account/v1/recovery/session/abort", wrongProof, authHdrs)
	iocCheckErrorEnvelope(t, badAbort, http.StatusUnprocessableEntity, 8002)

	goodProof, expProof := iocReauthProof(t, c.base, "alice", "correct horse", authHdrs)
	okAbort := iocCall(t, c.base, "POST", "/account/v1/recovery/session/abort", goodProof, authHdrs)
	iocCheckEnvelope(t, okAbort)
	if sp := iocRequireNonEmptyString(t, okAbort.body, "ServerProof"); sp != expProof {
		t.Errorf("abort ServerProof = %q, want %q", sp, expProof)
	}
	userAfter := iocRequireObject(t, iocCall(t, c.base, "GET", "/users", nil, authHdrs).body, "User")
	recAfter := iocRequireObject(t, userAfter, "AccountRecovery")
	if iocRequireIntRange(t, recAfter, "State", 0, 4) != 2 {
		t.Errorf("AccountRecovery.State after abort = %v, want 2 (cancelled)", recAfter["State"])
	}
	if iocRequireIntRange(t, recAfter, "Reason", 0, 2) != 1 {
		t.Errorf("AccountRecovery.Reason after abort = %v, want 1", recAfter["Reason"])
	}
}
