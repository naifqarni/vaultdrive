package kt

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"os"
	"strings"
	"testing"
	"time"
)

// The server and the web build trust the same Google key, the one Google
// publishes (its DER's SHA-256 is in Google's documentation).
func TestGoogleCTLogListKey(t *testing.T) {
	k, err := ParseCTLogListKey(GoogleCTLogListKey)
	if err != nil {
		t.Fatal(err)
	}
	if k.N.BitLen() != 4096 {
		t.Fatalf("key size %d", k.N.BitLen())
	}
	b, _ := pem.Decode([]byte(GoogleCTLogListKey))
	if sum := sha256.Sum256(b.Bytes); hex.EncodeToString(sum[:]) != "f1d8b68e50210d8e73d9a3e97f571773c52d7f28c0b1a71beee81d8562e6fd85" {
		t.Fatalf("DER SHA-256 %x", sum)
	}
	mjs, err := os.ReadFile("../../web/scripts/key-transparency.mjs")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(mjs), "const googleLogListKey = `"+GoogleCTLogListKey+"`;") {
		t.Fatal("web/scripts/key-transparency.mjs has another Google CT log list key")
	}
	// The browser imports the same key as base64 DER (SPKI).
	if !strings.Contains(string(mjs), "googleLogListKey.replace(/-----[A-Z ]+-----|\\s/g, '')") {
		t.Fatal("web/scripts/key-transparency.mjs no longer derives the browser's key from googleLogListKey")
	}
}

func signedList(t *testing.T, k *rsa.PrivateKey, s string) ([]byte, []byte) {
	sum := sha256.Sum256([]byte(s))
	sig, err := rsa.SignPKCS1v15(rand.Reader, k, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return []byte(s), sig
}

func TestVerifyCTLogList(t *testing.T) {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKIXPublicKey(&k.PublicKey)
	pub, err := ParseCTLogListKey(string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})))
	if err != nil {
		t.Fatal(err)
	}
	const log = `{"log_id":"1219ENGn9XfCx+lf1wC/+YLJM1pl4dCzAXMXwMjFaXc=","key":"MFkw","state":{"usable":{}}}`
	good := `{"version":"96.3","log_list_timestamp":"2026-11-07T13:35:38Z","operators":[{"name":"Google","logs":[` + log + `],"tiled_logs":[]}]}`
	list, sig := signedList(t, k, good)
	info, err := VerifyCTLogList(pub, list, sig)
	if err != nil {
		t.Fatal(err)
	}
	if info.Version != "96.3" || !info.Timestamp.Equal(time.Date(2026, 11, 7, 13, 35, 38, 0, time.UTC)) ||
		!info.Expires().Equal(time.Date(2027, 1, 16, 13, 35, 38, 0, time.UTC)) {
		t.Fatalf("info %+v, expires %v", info, info.Expires())
	}
	// One changed byte breaks the signature.
	changed := append([]byte{}, list...)
	changed[len(changed)-3] = ' '
	if _, err := VerifyCTLogList(pub, changed, sig); err == nil {
		t.Error("changed list: verified")
	}
	for name, s := range map[string]string{
		"not JSON":         `nope`,
		"no timestamp":     `{"operators":[{"name":"G","logs":[],"tiled_logs":[]}]}`,
		"bad timestamp":    `{"log_list_timestamp":"yesterday","operators":[{"name":"G","logs":[],"tiled_logs":[]}]}`,
		"no operators":     `{"log_list_timestamp":"2026-11-07T13:35:38Z","operators":[]}`,
		"no tiled_logs":    `{"log_list_timestamp":"2026-11-07T13:35:38Z","operators":[{"name":"G","logs":[]}]}`,
		"no name":          `{"log_list_timestamp":"2026-11-07T13:35:38Z","operators":[{"logs":[],"tiled_logs":[]}]}`,
		"short log ID":     `{"log_list_timestamp":"2026-11-07T13:35:38Z","operators":[{"name":"G","logs":[{"log_id":"AA==","key":"MFkw"}],"tiled_logs":[]}]}`,
		"bad key":          `{"log_list_timestamp":"2026-11-07T13:35:38Z","operators":[{"name":"G","logs":[],"tiled_logs":[{"log_id":"1219ENGn9XfCx+lf1wC/+YLJM1pl4dCzAXMXwMjFaXc=","key":"<script>"}]}]}`,
		"state not object": `{"log_list_timestamp":"2026-11-07T13:35:38Z","operators":[{"name":"G","logs":[{"log_id":"1219ENGn9XfCx+lf1wC/+YLJM1pl4dCzAXMXwMjFaXc=","key":"MFkw","state":"usable"}],"tiled_logs":[]}]}`,
		"state null":       `{"log_list_timestamp":"2026-11-07T13:35:38Z","operators":[{"name":"G","logs":[{"log_id":"1219ENGn9XfCx+lf1wC/+YLJM1pl4dCzAXMXwMjFaXc=","key":"MFkw","state":null}],"tiled_logs":[]}]}`,
	} {
		l, sg := signedList(t, k, s)
		if _, err := VerifyCTLogList(pub, l, sg); err == nil {
			t.Errorf("%s: verified", name)
		}
	}
	if _, err := VerifyCTLogList(pub, list, nil); err == nil {
		t.Error("no signature: verified")
	}
}
