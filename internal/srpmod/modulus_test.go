package srpmod

import (
	"strings"
	"testing"
)

// The web client (OpenPGP.js) rejects a clear-signed modulus whose armor
// "Hash:" header names a different algorithm than its signature. Found by
// running Proton's real Drive web client against the server.
func TestArmorHashHeaderMatchesSignature(t *testing.T) {
	name, err := SignatureHash(sig)
	if err != nil {
		t.Fatal(err)
	}
	if name != "SHA256" {
		t.Fatalf("signature hash is %s, expected SHA256", name)
	}
	var headers []string
	for _, line := range strings.Split(Signed, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(line, "Hash: ") {
			headers = append(headers, line)
		}
	}
	if len(headers) != 1 || headers[0] != "Hash: "+name {
		t.Fatalf("armor hash headers %q, want [%q]", headers, "Hash: "+name)
	}
}
