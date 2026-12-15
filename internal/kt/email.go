package kt

import (
	"encoding/hex"
	"errors"
	"strings"
)

// CanonicalEmail is the form of an address the clients put through the VRF:
// canonicalizeInternalEmail in packages/shared/lib/helpers/email.ts. The
// local part loses everything from its first "+" and every ".", "_" and
// "-", and both parts are lower-cased.
func CanonicalEmail(email string) string {
	at := strings.LastIndex(email, "@")
	local, domain, sep := email, "", ""
	if at >= 0 {
		local, domain, sep = email[:at], email[at+1:], "@"
	}
	if i := strings.Index(local, "+"); i >= 0 {
		local = local[:i]
	}
	local = strings.Map(func(r rune) rune {
		if r == '.' || r == '_' || r == '-' {
			return -1
		}
		return r
	}, local)
	return asciiLower(local) + sep + asciiLower(domain)
}

// asciiLower lower-cases A to Z only. Unicode case folding differs between
// Go and JavaScript (and maps some non-ASCII letters to ASCII ones, such as
// the Kelvin sign to k), and VRFInput refuses non-ASCII addresses anyway.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

// IdentityPrefix names a canonical address in the tree: the hex of the
// first 28 bytes of its VRF output, which every leaf path of it starts with.
func IdentityPrefix(vrfOutput []byte) string { return hex.EncodeToString(vrfOutput[:28]) }

// ErrNotASCII is VRFInput's error for an address that is not plain ASCII.
var ErrNotASCII = errors.New("kt: the address is not ASCII")

// VRFInput is the VRF input for an address: its canonical form as bytes.
// The client turns the string into bytes with binaryStringToUint8Array,
// which keeps one byte per character and so cannot tell some non-ASCII
// addresses apart; those are left out of key transparency rather than
// risk two addresses sharing an input.
func VRFInput(email string) ([]byte, error) {
	for i := 0; i < len(email); i++ {
		if email[i] >= 0x80 {
			return nil, ErrNotASCII
		}
	}
	return []byte(CanonicalEmail(email)), nil
}
