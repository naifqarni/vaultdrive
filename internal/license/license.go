// Package license reads and writes the signed license files that say how
// many seats, how much storage and which features a customer bought.
//
// A license is a JSON document signed with Ed25519 by whoever sells the
// server. The server checks the signature against public keys it trusts
// (BuiltinKeys, set when the binary is built, or the operator's configured
// keys for a build without them), so it needs no network to verify one: an
// air-gapped install verifies the same way as a hosted one.
//
// The file is text: optional comment lines starting with '#' that tell a
// person what is in it, then one token
//
//	VDL1.<base64url(payload)>.<base64url(signature)>
//
// where the signature is over "vaultdrive-license-v1\n" followed by the
// payload's bytes exactly as encoded. Whitespace inside the token is ignored,
// so a mail client that wraps it does no harm.
//
// A license names either one organization (Org, for a hosted server that
// sells to many organizations) or none (the whole server, for an on-premises
// customer). When it expires it goes on working for GraceDays, then the
// organizations it covers turn read-only: nobody loses access to their
// files, but nothing new can be added until it is renewed.
package license

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// BuiltinKeys are the public keys this binary trusts, comma-separated in
// the same form as FormatPublicKey. A release build sets it with
//
//	-ldflags "-X github.com/naifqarni/vaultdrive/internal/license.BuiltinKeys=KEY"
//
// When it is set, the operator cannot add keys of their own: only licenses
// from the vendor verify. When it is empty (a build from source), the
// operator's keys are used.
var BuiltinKeys = ""

const (
	prefix     = "VDL1"
	sigContext = "vaultdrive-license-v1\n"
	// DefaultGraceDays is how long an expired license keeps working when it
	// does not say.
	DefaultGraceDays = 30
	// maxToken bounds what Parse reads, well above any real license.
	maxToken = 64 << 10
)

// License is what a license grants.
type License struct {
	ID       string `json:"id"`
	Customer string `json:"customer"`
	// Org is the organization the license is for; empty for the whole server.
	Org string `json:"org,omitempty"`
	// Seats is how many users may hold an account; 0 for no limit.
	Seats int64 `json:"seats"`
	// Storage is how many bytes may be shared out among those users; 0 for
	// no limit.
	Storage int64 `json:"storage,omitempty"`
	// Features lists what the customer may use. Empty grants everything.
	Features []string `json:"features,omitempty"`
	// Issued and Expires are Unix times; Expires 0 never expires.
	Issued  int64 `json:"issued"`
	Expires int64 `json:"expires"`
	// GraceDays is how long the license keeps working after Expires.
	GraceDays int `json:"grace_days"`
}

// State is where a license stands at some moment.
type State string

const (
	Active   State = "active"    // everything works
	Grace    State = "grace"     // expired, still working, renew soon
	ReadOnly State = "read_only" // expired and out of grace: files can be read, not added
)

// State reports where the license stands at now.
func (l License) State(now time.Time) State {
	if l.Expires == 0 || now.Unix() < l.Expires {
		return Active
	}
	if now.Before(l.GraceEnds()) {
		return Grace
	}
	return ReadOnly
}

// GraceEnds is when an expired license turns read-only; zero when it never
// expires.
func (l License) GraceEnds() time.Time {
	if l.Expires == 0 {
		return time.Time{}
	}
	return time.Unix(l.Expires, 0).Add(time.Duration(l.GraceDays) * 24 * time.Hour)
}

// Has reports whether the license grants a feature. A license that lists no
// features grants all of them.
func (l License) Has(feature string) bool {
	return len(l.Features) == 0 || slices.Contains(l.Features, feature)
}

func (l License) validate() error {
	switch {
	case strings.TrimSpace(l.ID) == "" || strings.TrimSpace(l.Customer) == "":
		return errors.New("a license needs an ID and a customer")
	case l.Seats < 0 || l.Storage < 0 || l.GraceDays < 0:
		return errors.New("seats, storage and grace days cannot be negative")
	case l.Issued <= 0:
		return errors.New("a license needs an issue time")
	case l.Expires != 0 && l.Expires <= l.Issued:
		return errors.New("a license must expire after it is issued")
	}
	return nil
}

// Sign makes the license token for l.
func Sign(l License, key ed25519.PrivateKey) (string, error) {
	if err := l.validate(); err != nil {
		return "", err
	}
	payload, err := json.Marshal(l)
	if err != nil {
		return "", err
	}
	sig := ed25519.Sign(key, append([]byte(sigContext), payload...))
	enc := base64.RawURLEncoding
	return prefix + "." + enc.EncodeToString(payload) + "." + enc.EncodeToString(sig), nil
}

// File is the text of a license file: a readable summary as comments, then
// the token.
func File(l License, token string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# vaultdrive license %s\n# Customer: %s\n", l.ID, oneLine(l.Customer))
	if l.Org != "" {
		fmt.Fprintf(&b, "# Organization: %s\n", l.Org)
	} else {
		b.WriteString("# Organization: the whole server\n")
	}
	if l.Seats > 0 {
		fmt.Fprintf(&b, "# Seats: %d\n", l.Seats)
	} else {
		b.WriteString("# Seats: unlimited\n")
	}
	if l.Storage > 0 {
		fmt.Fprintf(&b, "# Storage: %d GiB\n", l.Storage>>30)
	}
	if len(l.Features) > 0 {
		fmt.Fprintf(&b, "# Features: %s\n", strings.Join(l.Features, ", "))
	}
	if l.Expires > 0 {
		fmt.Fprintf(&b, "# Expires: %s, then %d days of grace\n", time.Unix(l.Expires, 0).UTC().Format(time.DateOnly), l.GraceDays)
	} else {
		b.WriteString("# Expires: never\n")
	}
	b.WriteString(token)
	b.WriteString("\n")
	return b.String()
}

func oneLine(s string) string { return strings.NewReplacer("\r", " ", "\n", " ").Replace(s) }

// Token returns the token of a license file, dropping comments and
// whitespace.
func Token(file string) string {
	var b strings.Builder
	for _, line := range strings.Split(file, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		for _, r := range line {
			if r != ' ' && r != '\t' && r != '\r' {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}

// ErrSignature is returned for a license no trusted key signed.
var ErrSignature = errors.New("the license is not signed by a trusted key")

// Parse verifies a license file (or a bare token) against keys and returns
// what it grants. It does not check expiry: an expired license is still a
// license, in grace or read-only (State).
func Parse(file string, keys []ed25519.PublicKey) (License, error) {
	var l License
	if len(file) > maxToken {
		return l, errors.New("the license is too long")
	}
	parts := strings.Split(Token(file), ".")
	if len(parts) != 3 || parts[0] != prefix {
		return l, errors.New("this is not a vaultdrive license")
	}
	enc := base64.RawURLEncoding
	payload, err1 := enc.DecodeString(parts[1])
	sig, err2 := enc.DecodeString(parts[2])
	if err1 != nil || err2 != nil || len(sig) != ed25519.SignatureSize {
		return l, errors.New("the license is damaged")
	}
	msg := append([]byte(sigContext), payload...)
	ok := false
	for _, k := range keys {
		if len(k) == ed25519.PublicKeySize && ed25519.Verify(k, msg, sig) {
			ok = true
			break
		}
	}
	if !ok {
		return l, ErrSignature
	}
	dec := json.NewDecoder(bytes.NewReader(payload))
	if err := dec.Decode(&l); err != nil {
		return License{}, errors.New("the license is damaged")
	}
	if err := l.validate(); err != nil {
		return License{}, err
	}
	// The readable summary is not signed: a file that has one must carry
	// the one File writes for what is signed, so that nobody is shown
	// seats, storage or dates the license does not grant.
	if got := comments(file); got != "" && got != comments(File(l, "")) {
		return License{}, errors.New("the summary at the top of the license does not match the signed license")
	}
	return l, nil
}

// comments are the comment lines of a license file, trimmed, one per line.
func comments(file string) string {
	var b strings.Builder
	for _, line := range strings.Split(file, "\n") {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "#") {
			b.WriteString(line)
			b.WriteString("\n")
		}
	}
	return b.String()
}

// GenerateKey makes a new signing key pair.
func GenerateKey() (ed25519.PublicKey, ed25519.PrivateKey, error) {
	return ed25519.GenerateKey(rand.Reader)
}

// FormatPublicKey encodes a public key as "ed25519:" and its base64.
func FormatPublicKey(k ed25519.PublicKey) string {
	return "ed25519:" + base64.StdEncoding.EncodeToString(k)
}

// FormatPrivateKey encodes a private key's seed the same way.
func FormatPrivateKey(k ed25519.PrivateKey) string {
	return "ed25519-private:" + base64.StdEncoding.EncodeToString(k.Seed())
}

// ParsePublicKeys reads comma-separated public keys.
func ParsePublicKeys(s string) ([]ed25519.PublicKey, error) {
	var keys []ed25519.PublicKey
	for _, f := range strings.Split(s, ",") {
		if f = strings.TrimSpace(f); f == "" {
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(f, "ed25519:"))
		if err != nil || len(raw) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("%q is not an Ed25519 public key", f)
		}
		keys = append(keys, ed25519.PublicKey(raw))
	}
	return keys, nil
}

// ParsePrivateKey reads a private key written by FormatPrivateKey.
func ParsePrivateKey(s string) (ed25519.PrivateKey, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(strings.TrimSpace(s), "ed25519-private:"))
	if err != nil || len(raw) != ed25519.SeedSize {
		return nil, errors.New("not an Ed25519 private key")
	}
	return ed25519.NewKeyFromSeed(raw), nil
}

// TrustedKeys is the keys licenses are checked against: BuiltinKeys when the
// build has them, otherwise configured.
func TrustedKeys(configured string) (keys []ed25519.PublicKey, builtin bool, err error) {
	if strings.TrimSpace(BuiltinKeys) != "" {
		keys, err = ParsePublicKeys(BuiltinKeys)
		return keys, true, err
	}
	keys, err = ParsePublicKeys(configured)
	return keys, false, err
}
