package server

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/cryptocompat"
)

// TestSignedKeyListFromWebClient checks the list check against lists made by
// the web client's own crypto (testdata/skl_webclient.mjs: OpenPGP.js as
// @protontech/crypto calls it, text signature, trailing spaces stripped,
// context notation not critical): the fingerprints the server computes are
// the client's, and the signatures verify, including one by a v4 and a
// post-quantum v6 primary key together.
func TestSignedKeyListFromWebClient(t *testing.T) {
	raw, err := os.ReadFile("testdata/skl_webclient.json")
	if err != nil {
		t.Fatal(err)
	}
	var fx struct {
		V4   struct{ PublicKey, Data, Signature string }
		Both struct{ V4PublicKey, V6PublicKey, Data, Signature string }
	}
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	check := func(name, data, sig string, keys ...string) {
		t.Helper()
		items, err := parseSKLData(data)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(items) != len(keys) {
			t.Fatalf("%s: %d items", name, len(items))
		}
		for i, k := range keys {
			fp, sha, err := cryptocompat.KeyFingerprints(k)
			if err != nil {
				t.Fatal(err)
			}
			if items[i].Fingerprint != fp || !slices.Equal(items[i].SHA256Fingerprints, sha) {
				t.Fatalf("%s: key %d fingerprints: client %s %v, server %s %v", name, i, items[i].Fingerprint, items[i].SHA256Fingerprints, fp, sha)
			}
		}
		if err := cryptocompat.VerifyDetached(keys, []byte(data), []byte(sig), true, sklContext); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, k := range keys {
			if err := cryptocompat.VerifyDetached([]string{k}, []byte(data), []byte(sig), true, sklContext); err != nil {
				t.Fatalf("%s: signature by one key alone: %v", name, err)
			}
		}
		if err := cryptocompat.VerifyDetached(keys, []byte(data+" "), []byte(sig), true, sklContext); err == nil {
			t.Fatalf("%s: verified over other data", name)
		}
	}
	check("v4", fx.V4.Data, fx.V4.Signature, fx.V4.PublicKey)
	check("v4 and v6", fx.Both.Data, fx.Both.Signature, fx.Both.V4PublicKey, fx.Both.V6PublicKey)
}
