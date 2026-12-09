package cryptocompat

import (
	"testing"

	"github.com/naifqarni/endtoenddrive/internal/account"
)

// TestAccountKeyPassphraseMatchesClient checks the server's own key
// passphrase derivation (used when it provisions accounts) against the value
// Proton's client derives from the same password and salt. If these differ,
// a provisioned user cannot unlock their keys after logging in.
func TestAccountKeyPassphraseMatchesClient(t *testing.T) {
	for _, k := range loadVectors(t).SRP.KeyPasswords {
		got, err := account.KeyPassphrase([]byte(k.Password), mustB64(t, k.Salt))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != k.KeyPassword {
			t.Errorf("%q: server derives %q, client derives %q", k.Password, got, k.KeyPassword)
		}
	}
}
