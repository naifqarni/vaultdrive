package server_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ProtonMail/go-srp"
	"github.com/fxamacker/cbor/v2"
)

// totpAt computes the TOTP code of a base32 secret for a 30-second step.
func totpAt(t *testing.T, secret string, step int64) string {
	t.Helper()
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	if err != nil {
		t.Fatal(err)
	}
	m := hmac.New(sha1.New, key)
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], uint64(step))
	m.Write(b[:])
	sum := m.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(sum[off:off+4])&0x7fffffff)%1000000)
}

// totpStep waits until at least five seconds remain in the current step,
// so codes for the previous, current and next step stay valid during the
// test, and returns the current step.
func totpStep() int64 {
	for time.Now().Unix()%30 > 25 {
		time.Sleep(500 * time.Millisecond)
	}
	return time.Now().Unix() / 30
}

func scopesOf(res J) []string {
	var out []string
	for _, s := range res["Scopes"].([]any) {
		out = append(out, s.(string))
	}
	return out
}

func hasScope(res J, s string) bool {
	for _, x := range scopesOf(res) {
		if x == s {
			return true
		}
	}
	return false
}

func enableTOTP(t *testing.T, c *client, step int64) (string, []string) {
	t.Helper()
	secret := c.ok("GET", "/core/v4/settings/2fa/totp/secret", nil)["Secret"].(string)
	res := c.ok("POST", "/core/v4/settings/2fa/totp", merge(c.proof("correct horse"), J{"TOTPConfirmation": totpAt(t, secret, step)}))
	var codes []string
	for _, x := range res["TwoFactorRecoveryCodes"].([]any) {
		codes = append(codes, x.(string))
	}
	return secret, codes
}

func TestTwoFactorTOTP(t *testing.T) {
	c, _ := newAlice(t)
	step := totpStep()
	if e := c.ok("GET", "/core/v4/settings", nil)["UserSettings"].(J)["2FA"].(J)["Enabled"]; e != 0.0 {
		t.Fatalf("2FA enabled at start: %v", e)
	}

	// Setup: a secret, then a confirmation code with the password.
	secret := c.ok("GET", "/core/v4/settings/2fa/totp/secret", nil)["Secret"].(string)
	if len(secret) != 32 {
		t.Fatalf("secret %q", secret)
	}
	c.refused("POST", "/core/v4/settings/2fa/totp", J{"TOTPConfirmation": totpAt(t, secret, step)}, 403, 9101)
	c.refused("POST", "/core/v4/settings/2fa/totp", merge(c.proof("correct horse"), J{"TOTPConfirmation": "000000"}), 422, 12060)
	res := c.ok("POST", "/core/v4/settings/2fa/totp", merge(c.proof("correct horse"), J{"TOTPConfirmation": totpAt(t, secret, step-1)}))
	codes := res["TwoFactorRecoveryCodes"].([]any)
	if len(codes) != 10 || res["UserSettings"].(J)["2FA"].(J)["Enabled"] != 1.0 {
		t.Fatalf("enable: %v", res)
	}
	c.refused("GET", "/core/v4/settings/2fa/totp/secret", nil, 422, 2500)

	// Sign-in now stops at the second factor.
	l := c.as("", "")
	status, login := l.login("alice", "correct horse")
	if status != 200 || login["2FA"].(J)["Enabled"] != 1.0 || login["2FA"].(J)["TOTP"] != 1.0 || !hasScope(login, "twofactor") || hasScope(login, "drive") {
		t.Fatalf("login with 2FA: %d %v", status, login)
	}
	l.refused("GET", "/core/v4/users", nil, 403, 9101)
	if s := l.ok("GET", "/auth/v4/scopes", nil); !hasScope(s, "twofactor") || len(scopesOf(s)) != 1 {
		t.Fatalf("scopes before 2FA: %v", s)
	}
	refreshed := l.ok("POST", "/auth/refresh", J{"UID": l.uid, "RefreshToken": login["RefreshToken"]})
	if !hasScope(refreshed, "twofactor") || hasScope(refreshed, "drive") {
		t.Fatalf("refresh before 2FA: %v", refreshed)
	}
	l.tok = refreshed["AccessToken"].(string)
	l.refused("POST", "/auth/v4/2fa", J{"TwoFactorCode": "123456"}, 422, 8002)
	if r := l.ok("POST", "/auth/v4/2fa", J{"TwoFactorCode": totpAt(t, secret, step)}); !hasScope(r, "drive") {
		t.Fatalf("2FA answer: %v", r)
	}
	l.ok("GET", "/core/v4/users", nil)
	// A full session may send the factor again; nothing changes.
	l.ok("POST", "/auth/v4/2fa", J{"TwoFactorCode": "anything"})

	// Each code works once.
	again := c.as("", "")
	again.login("alice", "correct horse")
	again.refused("POST", "/auth/v4/2fa", J{"TwoFactorCode": totpAt(t, secret, step)}, 422, 8002)

	// Re-authentication needs the code with the password for the
	// "password" scope, but not for the "locked" one.
	l.refused("PUT", "/core/v4/users/password", l.proof("correct horse"), 422, 8002)
	info := l.ok("POST", "/auth/v4/info", J{"Intent": "Proton"})
	if info["2FA"].(J)["Enabled"] != 1.0 {
		t.Fatalf("re-auth info: %v", info)
	}
	l.ok("PUT", "/core/v4/users/unlock", l.proof("correct horse"))
	if s := l.ok("GET", "/core/v4/auth/scopes", nil); hasScope(s, "password") || !hasScope(s, "locked") {
		t.Fatalf("scopes after unlock without code: %v", s)
	}
	l.refused("PUT", "/core/v4/settings/2fa/totp", nil, 403, 9101)
	l.ok("PUT", "/core/v4/users/password", merge(l.proof("correct horse"), J{"TwoFactorCode": totpAt(t, secret, step+1)}))
	if s := l.ok("GET", "/core/v4/auth/scopes", nil); !hasScope(s, "password") {
		t.Fatalf("scopes after unlock with code: %v", s)
	}

	// Recovery codes work once each.
	r1 := c.as("", "")
	r1.login("alice", "correct horse")
	r1.ok("POST", "/auth/v4/2fa", J{"TwoFactorCode": strings.ToUpper(codes[0].(string))})
	r2 := c.as("", "")
	r2.login("alice", "correct horse")
	r2.refused("POST", "/auth/v4/2fa", J{"TwoFactorCode": codes[0]}, 422, 8002)

	// Repeated wrong codes end the sign-in.
	for i := 0; i < 4; i++ {
		r2.refused("POST", "/auth/v4/2fa", J{"TwoFactorCode": "999999"}, 422, 8002)
	}
	r2.refused("GET", "/auth/v4/scopes", nil, 401, 401)

	// Switching the app off; sign-in is plain again.
	if e := l.ok("PUT", "/core/v4/settings/2fa/totp", nil)["UserSettings"].(J)["2FA"].(J)["Enabled"]; e != 0.0 {
		t.Fatalf("after disabling TOTP: %v", e)
	}
	plain := c.as("", "")
	if _, res := plain.login("alice", "correct horse"); !hasScope(res, "drive") || res["2FA"].(J)["Enabled"] != 0.0 {
		t.Fatalf("login after disabling: %v", res)
	}
	// Turning off everything works without any factor left, too.
	l.ok("PUT", "/core/v4/settings/2fa", nil)
}

// securityKey is a software FIDO2 authenticator with an ES256 key.
type securityKey struct {
	t     *testing.T
	key   *ecdsa.PrivateKey
	id    []byte
	count uint32
}

func newSecurityKey(t *testing.T) *securityKey {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 32)
	rand.Read(id)
	return &securityKey{t: t, key: k, id: id}
}

func intsToBytes(v any) []byte {
	var out []byte
	for _, x := range v.([]any) {
		out = append(out, byte(x.(float64)))
	}
	return out
}

func bytesToInts(b []byte) []int {
	out := make([]int, len(b))
	for i, v := range b {
		out[i] = int(v)
	}
	return out
}

func (k *securityKey) clientData(typ string, challenge []byte, origin string) []byte {
	b, _ := json.Marshal(map[string]any{"type": typ, "challenge": base64.RawURLEncoding.EncodeToString(challenge), "origin": origin})
	return b
}

// register answers the registration options of GET /core/v4/settings/2fa/register.
func (k *securityKey) register(opts J, origin string) J {
	pk := opts["RegistrationOptions"].(J)["publicKey"].(J)
	rp := pk["rp"].(J)["id"].(string)
	cd := k.clientData("webauthn.create", intsToBytes(pk["challenge"]), origin)
	rpHash := sha256.Sum256([]byte(rp))
	cose, _ := cbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: k.key.X.FillBytes(make([]byte, 32)), -3: k.key.Y.FillBytes(make([]byte, 32))})
	ad := append(rpHash[:], 0x41, 0, 0, 0, 0)
	ad = append(ad, make([]byte, 16)...)
	ad = append(ad, byte(len(k.id)>>8), byte(len(k.id)))
	ad = append(ad, k.id...)
	ad = append(ad, cose...)
	att, _ := cbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": ad})
	return J{
		"RegistrationOptions": opts["RegistrationOptions"],
		"ClientData":          base64.StdEncoding.EncodeToString(cd),
		"AttestationObject":   base64.StdEncoding.EncodeToString(att),
		"Transports":          []string{"usb"},
	}
}

// sign answers a FIDO2 object with AuthenticationOptions.
func (k *securityKey) sign(fido J, origin string) J {
	opts := fido["AuthenticationOptions"].(J)
	pk := opts["publicKey"].(J)
	cd := k.clientData("webauthn.get", intsToBytes(pk["challenge"]), origin)
	rpHash := sha256.Sum256([]byte(pk["rpId"].(string)))
	k.count++
	ad := append(rpHash[:], 0x01, byte(k.count>>24), byte(k.count>>16), byte(k.count>>8), byte(k.count))
	cdHash := sha256.Sum256(cd)
	h := sha256.Sum256(append(append([]byte{}, ad...), cdHash[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, k.key, h[:])
	if err != nil {
		k.t.Fatal(err)
	}
	return J{
		"AuthenticationOptions": opts,
		"ClientData":            base64.StdEncoding.EncodeToString(cd),
		"AuthenticatorData":     base64.StdEncoding.EncodeToString(ad),
		"Signature":             base64.StdEncoding.EncodeToString(sig),
		"CredentialID":          bytesToInts(k.id),
	}
}

func TestTwoFactorSecurityKey(t *testing.T) {
	c, _ := newAlice(t)
	origin := c.base
	key := newSecurityKey(t)

	opts := c.ok("GET", "/core/v4/settings/2fa/register?CrossPlatform=1", nil)
	pk := opts["RegistrationOptions"].(J)["publicKey"].(J)
	u, _ := url.Parse(c.base)
	if pk["rp"].(J)["id"] != u.Hostname() || len(pk["challenge"].([]any)) == 0 || pk["authenticatorSelection"].(J)["authenticatorAttachment"] != "cross-platform" {
		t.Fatalf("registration options: %v", opts)
	}
	reg := key.register(opts, origin)
	c.refused("POST", "/core/v4/settings/2fa/register", merge(reg, J{"Name": "Blue key"}), 403, 9101)
	// A refused request does not spend the challenge.
	res := c.ok("POST", "/core/v4/settings/2fa/register", merge(merge(reg, c.proof("correct horse")), J{"Name": "Blue key"}))
	tf := res["UserSettings"].(J)["2FA"].(J)
	keys := tf["RegisteredKeys"].([]any)
	if tf["Enabled"] != 2.0 || len(keys) != 1 || keys[0].(J)["Name"] != "Blue key" || keys[0].(J)["AttestationFormat"] != "none" {
		t.Fatalf("after register: %v", tf)
	}
	id := base64.RawURLEncoding.EncodeToString(key.id)
	if n := c.ok("PUT", "/core/v4/settings/2fa/"+id+"/rename", J{"Name": "Red key"})["UserSettings"].(J)["2FA"].(J)["RegisteredKeys"].([]any)[0].(J)["Name"]; n != "Red key" {
		t.Fatalf("rename: %v", n)
	}
	c.refused("PUT", "/core/v4/settings/2fa/nope/rename", J{"Name": "x"}, 422, 2501)

	// Sign-in with the key.
	l := c.as("", "")
	_, login := l.login("alice", "correct horse")
	fido := login["2FA"].(J)["FIDO2"].(J)
	if login["2FA"].(J)["Enabled"] != 2.0 || fido["AuthenticationOptions"] == nil || len(fido["RegisteredKeys"].([]any)) != 1 {
		t.Fatalf("login with key: %v", login)
	}
	answer := key.sign(fido, origin)
	wrongOrigin := key.sign(fido, "https://evil.example")
	l.refused("POST", "/auth/v4/2fa", J{"FIDO2": wrongOrigin}, 422, 8002)
	l.ok("POST", "/auth/v4/2fa", J{"FIDO2": answer})
	l.ok("GET", "/core/v4/users", nil)

	// A replayed answer fails on another sign-in.
	l2 := c.as("", "")
	l2.login("alice", "correct horse")
	l2.refused("POST", "/auth/v4/2fa", J{"FIDO2": answer}, 422, 8002)

	// Re-authentication with the key, then removal.
	info := l.ok("POST", "/auth/v4/info", J{"Intent": "Proton"})
	srpPart := l.proofFrom(info, "correct horse")
	l.ok("PUT", "/core/v4/users/password", merge(srpPart, J{"FIDO2": key.sign(info["2FA"].(J)["FIDO2"].(J), origin)}))
	if tf := l.ok("POST", "/core/v4/settings/2fa/"+id+"/remove", nil)["UserSettings"].(J)["2FA"].(J); tf["Enabled"] != 0.0 {
		t.Fatalf("after remove: %v", tf)
	}
	l.refused("POST", "/core/v4/settings/2fa/"+id+"/remove", nil, 422, 2501)
}

// proofFrom answers the re-authentication challenge in info.
func (c *client) proofFrom(info J, password string) J {
	c.t.Helper()
	auth, err := srp.NewAuth(4, "", []byte(password), info["Salt"].(string), info["Modulus"].(string), info["ServerEphemeral"].(string))
	if err != nil {
		c.t.Fatal(err)
	}
	p, err := auth.GenerateProofs(2048)
	if err != nil {
		c.t.Fatal(err)
	}
	return J{
		"SRPSession":      info["SRPSession"],
		"ClientEphemeral": base64.StdEncoding.EncodeToString(p.ClientEphemeral),
		"ClientProof":     base64.StdEncoding.EncodeToString(p.ClientProof),
	}
}
