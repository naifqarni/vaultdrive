package server_test

import (
	"os"
	"testing"

	"github.com/ProtonMail/gopenpgp/v2/crypto"
)

// TestMain dates the keys the tests generate a minute back. A key made in
// the same second it is first used could otherwise count as not yet valid
// ("no valid encryption keys"), which made TestMultiUser fail about one run
// in thirty.
func TestMain(m *testing.M) {
	crypto.SetKeyGenerationOffset(-60)
	os.Exit(m.Run())
}
