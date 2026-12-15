package license

import (
	"crypto/ed25519"
	"errors"
	"strings"
	"testing"
	"time"
)

func sample() License {
	return License{ID: "lic-1", Customer: "Acme", Seats: 50, Storage: 1 << 40, Features: []string{"sso"},
		Issued: 1_700_000_000, Expires: 1_800_000_000, GraceDays: 30}
}

func TestSignParse(t *testing.T) {
	pub, priv, _ := GenerateKey()
	other, _, _ := GenerateKey()
	tok, err := Sign(sample(), priv)
	if err != nil {
		t.Fatal(err)
	}
	file := File(sample(), tok)
	if !strings.Contains(file, "# Customer: Acme") || !strings.Contains(file, "# Seats: 50") {
		t.Fatalf("file: %s", file)
	}
	// Wrapped by a mail client, with comments: still the same license.
	wrapped := file[:len(file)-40] + "\n  " + file[len(file)-40:]
	l, err := Parse(wrapped, []ed25519.PublicKey{other, pub})
	if err != nil || l.Seats != 50 || l.Customer != "Acme" || !l.Has("sso") || l.Has("scim") {
		t.Fatalf("parse: %+v %v", l, err)
	}
	if _, err := Parse(tok, []ed25519.PublicKey{other}); !errors.Is(err, ErrSignature) {
		t.Fatalf("an untrusted key: %v", err)
	}
	if _, err := Parse(tok, nil); !errors.Is(err, ErrSignature) {
		t.Fatalf("no keys: %v", err)
	}
	// Any change to the payload breaks the signature.
	parts := strings.Split(tok, ".")
	b := []byte(parts[1])
	b[10] ^= 1
	if _, err := Parse(parts[0]+"."+string(b)+"."+parts[2], []ed25519.PublicKey{pub}); err == nil {
		t.Fatal("a tampered license verified")
	}
	for _, bad := range []string{"", "VDL1.a", "VDL2." + parts[1] + "." + parts[2], "VDL1.!!.??"} {
		if _, err := Parse(bad, []ed25519.PublicKey{pub}); err == nil {
			t.Fatalf("%q verified", bad)
		}
	}
	bad := sample()
	bad.Seats = -1
	if _, err := Sign(bad, priv); err == nil {
		t.Fatal("signed negative seats")
	}
}

func TestState(t *testing.T) {
	l := sample()
	exp := time.Unix(l.Expires, 0)
	for _, c := range []struct {
		at   time.Time
		want State
	}{
		{exp.Add(-time.Hour), Active},
		{exp, Grace},
		{exp.Add(29 * 24 * time.Hour), Grace},
		{exp.Add(30 * 24 * time.Hour), ReadOnly},
	} {
		if got := l.State(c.at); got != c.want {
			t.Fatalf("at %v: %s, want %s", c.at, got, c.want)
		}
	}
	l.Expires = 0
	if l.State(time.Now().Add(100*365*24*time.Hour)) != Active || !l.GraceEnds().IsZero() {
		t.Fatal("a license without expiry expired")
	}
	if !(License{}).Has("anything") {
		t.Fatal("no feature list should grant everything")
	}
}

func TestKeys(t *testing.T) {
	pub, priv, _ := GenerateKey()
	keys, err := ParsePublicKeys(" " + FormatPublicKey(pub) + ", ")
	if err != nil || len(keys) != 1 || !keys[0].Equal(pub) {
		t.Fatalf("public: %v %v", keys, err)
	}
	if _, err := ParsePublicKeys("ed25519:AAAA"); err == nil {
		t.Fatal("short key accepted")
	}
	p, err := ParsePrivateKey(FormatPrivateKey(priv) + "\n")
	if err != nil || !p.Equal(priv) {
		t.Fatalf("private: %v", err)
	}
	if _, err := ParsePrivateKey("nope"); err == nil {
		t.Fatal("bad private key accepted")
	}
	keys, builtin, err := TrustedKeys(FormatPublicKey(pub))
	if err != nil || builtin || len(keys) != 1 {
		t.Fatalf("configured: %v %v %v", keys, builtin, err)
	}
	other, _, _ := GenerateKey()
	BuiltinKeys = FormatPublicKey(other)
	defer func() { BuiltinKeys = "" }()
	keys, builtin, err = TrustedKeys(FormatPublicKey(pub))
	if err != nil || !builtin || len(keys) != 1 || !keys[0].Equal(other) {
		t.Fatalf("built in: %v %v %v", keys, builtin, err)
	}
}

// The readable summary of a license file is checked against what is signed.
func TestParseRejectsEditedSummary(t *testing.T) {
	pub, priv, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	l := sample()
	tok, err := Sign(l, priv)
	if err != nil {
		t.Fatal(err)
	}
	file := File(l, tok)
	if _, err := Parse(file, []ed25519.PublicKey{pub}); err != nil {
		t.Fatalf("untouched file: %v", err)
	}
	if _, err := Parse(tok, []ed25519.PublicKey{pub}); err != nil {
		t.Fatalf("bare token: %v", err)
	}
	edited := strings.Replace(file, "# Seats: 50", "# Seats: 5000", 1)
	if _, err := Parse(edited, []ed25519.PublicKey{pub}); err == nil {
		t.Fatal("an edited summary was accepted")
	}
}
