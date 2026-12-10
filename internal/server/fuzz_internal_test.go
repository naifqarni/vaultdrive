package server

// Fuzz tests for the parsers that read untrusted bytes directly. See
// fuzz_test.go for the HTTP-level targets and how to run them.

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

// FuzzCheckLengths decodes arbitrary JSON as a free-form body and as a typed
// one, then checks the length limits. It must never panic, and a string
// over the limit must never get through.
func FuzzCheckLengths(f *testing.F) {
	f.Add([]byte(`{"Name":"x"}`))
	f.Add([]byte(`{"a":[[[[[[[[[[[[[[[[[[[[[[[[[[[[[[[[[[["` + strings.Repeat("x", maxFieldLength+1) + `"]]]]]]]]]]]]]]]]]]]]]]]]]]]]]]]]]]}`))
	f.Add([]byte(`{"Content":"` + strings.Repeat("x", 100) + `"}`))
	f.Add([]byte(`[{"Name":null},{"XAttr":{"k":"v"}}]`))
	f.Fuzz(func(t *testing.T, body []byte) {
		var free any
		if json.Unmarshal(body, &free) == nil {
			if checkLengths(&free) == nil {
				assertShort(t, free, 0)
			}
		}
		var typed smallMeta
		if json.Unmarshal(body, &typed) == nil {
			_ = checkLengths(&typed)
		}
	})
}

// assertShort fails if a free-form body that passed checkLengths still
// holds a string longer than any limit allows.
func assertShort(t *testing.T, v any, depth int) {
	longest := maxFieldLength
	for _, l := range fieldLimits {
		longest = max(longest, l)
	}
	switch v := v.(type) {
	case string:
		if len(v) > longest {
			t.Fatalf("a %d-byte string at depth %d passed the length check", len(v), depth)
		}
	case []any:
		for _, e := range v {
			assertShort(t, e, depth+1)
		}
	case map[string]any:
		for _, e := range v {
			assertShort(t, e, depth+1)
		}
	}
}

func FuzzParseAuthData(f *testing.F) {
	f.Add(make([]byte, 37), false)
	ad := make([]byte, 37+18+4)
	ad[32] = fido2FlagAT
	ad[37+17] = 4
	f.Add(append(ad, 0xa1, 0x01, 0x02), true)
	f.Add([]byte{}, true)
	f.Fuzz(func(t *testing.T, b []byte, attested bool) {
		ad, ok := parseAuthData(b, attested)
		if ok && attested {
			if len(ad.credID) == 0 || len(ad.credID) > 1023 {
				t.Fatalf("accepted a credential ID of %d bytes", len(ad.credID))
			}
			_, _ = parseCOSEKey(ad.coseKey)
		}
	})
}

func FuzzParseCOSEKey(f *testing.F) {
	f.Add([]byte{0xa1, 0x01, 0x02})
	f.Add([]byte{0xa5, 0x01, 0x02, 0x03, 0x26, 0x20, 0x01, 0x21, 0x40, 0x22, 0x40}) // EC2 with empty coordinates
	f.Add([]byte{0xa4, 0x01, 0x01, 0x03, 0x27, 0x20, 0x06, 0x21, 0x40})             // OKP with an empty key
	f.Add([]byte{0xa3, 0x01, 0x03, 0x03, 0x39, 0x01, 0x00, 0x20, 0x40})             // RSA
	f.Add([]byte{0xff})
	f.Fuzz(func(t *testing.T, b []byte) {
		if k, err := parseCOSEKey(b); err == nil {
			_ = k.verify([]byte("data"), []byte("sig"))
		}
	})
}

func FuzzOriginAllowed(f *testing.F) {
	f.Add("https://drive.example.com", "example.com")
	f.Add("http://localhost:8080", "localhost")
	f.Add("https://evil-example.com", "example.com")
	f.Add("https://example.com.evil.net", "example.com")
	f.Add("https://user@example.com", "example.com")
	f.Fuzz(func(t *testing.T, origin, rp string) {
		if !originAllowed(origin, rp) || strings.HasPrefix(origin, "android:apk-key-hash:") {
			return
		}
		// An allowed web origin's host is the relying party or a subdomain.
		u, err := url.Parse(origin)
		if err != nil {
			t.Fatalf("unparsable origin %q allowed", origin)
		}
		if h := u.Hostname(); h != rp && !strings.HasSuffix(h, "."+rp) {
			t.Fatalf("origin %q (host %q) allowed for %q", origin, h, rp)
		}
	})
}

func FuzzStorageToken(f *testing.F) {
	s := &Server{secret: []byte("fuzz secret")}
	valid := s.storageToken(&ctx{uid: "session"}, "upload", "block")
	validRaw, _ := base64.RawURLEncoding.DecodeString(valid)
	f.Add("upload", "block", valid)
	f.Add("download", "block", valid)
	f.Add("upload", "other", valid)
	f.Add("upload", "block", "")
	f.Add("upload", "block", valid[:len(valid)-1]+"A")
	f.Fuzz(func(t *testing.T, op, blockID, token string) {
		uid, ok := s.verifyStorageToken(op, blockID, token)
		if !ok {
			return
		}
		if uid != "session" {
			t.Fatalf("token %q accepted for session %q", token, uid)
		}
		// Only the token minted for exactly this operation and block passes.
		raw, _ := base64.RawURLEncoding.DecodeString(token)
		if !bytes.Equal(raw, validRaw) || op != "upload" || blockID != "block" {
			t.Fatalf("token %q accepted for %q %q", token, op, blockID)
		}
	})
}
