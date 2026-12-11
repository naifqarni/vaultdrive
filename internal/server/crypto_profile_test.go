package server_test

import (
	"encoding/base64"
	"testing"

	"github.com/ProtonMail/go-crypto/openpgp/packet"
	pgpv2 "github.com/ProtonMail/go-crypto/openpgp/v2"
	pgp3 "github.com/ProtonMail/gopenpgp/v3/crypto"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// cnsaKey generates a key of the CNSA profile (docs/crypto-cnsa.md): v6, an
// ML-DSA-87 + ECDSA P-521 primary key and an ML-KEM-1024 + ECDH P-521 subkey.
func cnsaKey(t *testing.T, email string) *pgp3.Key {
	t.Helper()
	e, err := pgpv2.NewEntity(email, "", email, &packet.Config{V6Keys: true, Algorithm: packet.PubKeyAlgoMldsa87P521})
	if err != nil {
		t.Fatal(err)
	}
	k, err := pgp3.NewKeyFromEntity(e)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func profileOf(t *testing.T, j J) (string, string) {
	t.Helper()
	p, _ := j["Profile"].(string)
	s, _ := j["Source"].(string)
	return p, s
}

// TestCryptoProfile covers GET and PUT /core/v4/crypto/profile, and that the
// sign-in upgrade takes the first key of the account's current profile, and
// only that, without the password.
func TestCryptoProfile(t *testing.T) {
	c, st := newAlice(t)
	const email = "alice@example.test"
	const password = "correct horse"

	// Anyone may read the server's default.
	anon := c.as("", "")
	if p, s := profileOf(t, anon.ok("GET", "/core/v4/crypto/profile", nil)); p != server.CryptoProfileStandard || s != "server" {
		t.Fatalf("anonymous: %s from %s", p, s)
	}
	got := c.ok("GET", "/core/v4/crypto/profile", nil)
	if p, s := profileOf(t, got); p != "standard" || s != "server" || got["SigningAlgorithm"] != float64(30) || got["EncryptionAlgorithm"] != float64(35) {
		t.Fatalf("signed in: %v", got)
	}

	// An organization administrator picks CNSA for the organization.
	c.refused("PUT", "/core/v4/crypto/profile", J{"Profile": "rsa"}, 422, 2001)
	got = c.ok("PUT", "/core/v4/crypto/profile", J{"Profile": "cnsa"})
	if p, s := profileOf(t, got); p != "cnsa" || s != "organization" || got["SigningAlgorithm"] != float64(42) || got["EncryptionAlgorithm"] != float64(38) {
		t.Fatalf("after PUT: %v", got)
	}
	if p, _ := profileOf(t, c.ok("GET", "/core/v4/crypto/profile", nil)); p != "cnsa" {
		t.Fatalf("GET after PUT: %s", p)
	}

	// The sign-in upgrade, under CNSA.
	salts := c.ok("GET", "/core/v4/keys/salts", nil)["KeySalts"].([]any)
	keySalt, _ := base64.StdEncoding.DecodeString(salts[0].(J)["KeySalt"].(string))
	keyPass, err := account.KeyPassphrase([]byte(password), keySalt)
	if err != nil {
		t.Fatal(err)
	}
	addrID := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"].(string)
	c.ok("PUT", "/core/v4/settings/flags", J{"SupportPgpV6Keys": 1})
	if status, res := c.login("alice", password); status != 200 {
		t.Fatalf("login: %v", res)
	}
	// A key of the other profile needs the password.
	c.refused("POST", "/core/v4/keys/user", J{"Primary": 1, "PrivateKey": lockPQ(t, pqKey(t, email), keyPass)}, 403, 9101)
	cnsaUser := cnsaKey(t, email)
	c.ok("POST", "/core/v4/keys/user", J{"Primary": 1, "PrivateKey": lockPQ(t, cnsaUser, keyPass)})
	c.refused("POST", "/core/v4/keys/user", J{"Primary": 1, "PrivateKey": lockPQ(t, cnsaKey(t, email), keyPass)}, 403, 9101)
	addrKey := pqAddressKey(t, cnsaUser, addrID, email, 1)
	addrKey["PrivateKey"] = lockPQ(t, cnsaKey(t, email), []byte("token"))
	c.ok("POST", "/core/v4/keys/address", addrKey)
	keys := c.ok("GET", "/core/v4/addresses/"+addrID, nil)["Address"].(J)["Keys"].([]any)
	first, err := pgp3.NewKeyFromArmored(keys[0].(J)["PublicKey"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if first.GetEntity().PrimaryKey.PubKeyAlgo != packet.PubKeyAlgoMldsa87P521 {
		t.Fatalf("primary address key algorithm %d", first.GetEntity().PrimaryKey.PubKeyAlgo)
	}

	// Switching back: the first standard key is taken in the window too.
	if p, s := profileOf(t, c.ok("PUT", "/core/v4/crypto/profile", J{"Profile": ""})); p != "standard" || s != "server" {
		t.Fatalf("reset: %s from %s", p, s)
	}
	c.ok("POST", "/core/v4/keys/user", J{"Primary": 1, "PrivateKey": lockPQ(t, pqKey(t, email), keyPass)})
	c.refused("POST", "/core/v4/keys/user", J{"Primary": 1, "PrivateKey": lockPQ(t, pqKey(t, email), keyPass)}, 403, 9101)

	// Only administrators choose.
	if _, err := st.DB.Exec(`UPDATE org_members SET role=1`); err != nil {
		t.Fatal(err)
	}
	c.refused("PUT", "/core/v4/crypto/profile", J{"Profile": "cnsa"}, 403, 2011)
}

// TestCryptoProfileServerDefault: VAULTDRIVE_CRYPTO_PROFILE=cnsa makes CNSA
// the default for everyone without a choice of their own.
func TestCryptoProfileServerDefault(t *testing.T) {
	c, st := newAliceWith(t, server.Config{CryptoProfile: server.CryptoProfileCNSA})
	for _, cl := range []*client{c, c.as("", "")} {
		got := cl.ok("GET", "/core/v4/crypto/profile", nil)
		if p, s := profileOf(t, got); p != "cnsa" || s != "server" || got["ServerProfile"] != "cnsa" {
			t.Fatalf("%v", got)
		}
	}
	// The server's profile is a floor: an organization cannot choose a
	// weaker one, and a weaker choice stored earlier no longer counts.
	c.refused("PUT", "/core/v4/crypto/profile", J{"Profile": "standard"}, 422, 2011)
	if p, s := profileOf(t, c.ok("PUT", "/core/v4/crypto/profile", J{"Profile": "cnsa"})); p != "cnsa" || s != "organization" {
		t.Fatalf("org choice: %s from %s", p, s)
	}
	if _, err := st.DB.Exec(`UPDATE organizations SET crypto_profile='standard'`); err != nil {
		t.Fatal(err)
	}
	if p, s := profileOf(t, c.ok("GET", "/core/v4/crypto/profile", nil)); p != "cnsa" || s != "server" {
		t.Fatalf("stored weaker choice: %s from %s", p, s)
	}
}
