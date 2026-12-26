package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testKeys(t *testing.T, text string) *SecretsKeys {
	t.Helper()
	k, err := ParseSecretsKeys(text, "test")
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func newKey(t *testing.T) string {
	t.Helper()
	k, err := NewSecretsKey()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestSealOpen(t *testing.T) {
	st := &Store{}
	k1 := newKey(t)
	st.SetSecretsKeys(testKeys(t, k1))
	sealed, err := st.SealString(SealTOTP, "user-1", "JBSWY3DPEHPK3PXP")
	if err != nil {
		t.Fatal(err)
	}
	if !IsSealed(sealed) || strings.Contains(sealed, "JBSWY3DPEHPK3PXP") || SealedKeyID(sealed) != st.SecretsKeys().CurrentID() {
		t.Fatalf("sealed value %q", sealed)
	}
	if again, _ := st.SealString(SealTOTP, "user-1", "JBSWY3DPEHPK3PXP"); again == sealed {
		t.Fatal("two seals of one value are the same: the nonce is not fresh")
	}
	if got, err := st.OpenString(SealTOTP, "user-1", sealed); err != nil || got != "JBSWY3DPEHPK3PXP" {
		t.Fatalf("open: %q, %v", got, err)
	}
	// Bound to its row and purpose: a value copied elsewhere does not open.
	if _, err := st.OpenString(SealTOTP, "user-2", sealed); err == nil {
		t.Fatal("a value sealed for one row opened for another")
	}
	if _, err := st.OpenString(SealOperatorTOTP, "user-1", sealed); err == nil {
		t.Fatal("a value sealed for one purpose opened for another")
	}
	// Changed ciphertext is refused.
	b := []byte(sealed)
	b[len(b)-3] ^= 1
	if _, err := st.OpenString(SealTOTP, "user-1", string(b)); err == nil {
		t.Fatal("a changed value opened")
	}
	// A value in clear is refused, and empty stays empty.
	if got, err := st.OpenString(SealTOTP, "user-1", "PLAIN"); err == nil {
		t.Fatalf("plain opened: %q", got)
	}
	if got, err := st.SealString(SealTOTP, "user-1", ""); err != nil || got != "" {
		t.Fatalf("empty: %q, %v", got, err)
	}
	// After a rotation the older key still opens what it sealed; a keyring
	// without it says which key is missing.
	k2 := newKey(t)
	st.SetSecretsKeys(testKeys(t, k2+","+k1))
	if got, err := st.OpenString(SealTOTP, "user-1", sealed); err != nil || got != "JBSWY3DPEHPK3PXP" {
		t.Fatalf("open with the older key: %q, %v", got, err)
	}
	st.SetSecretsKeys(testKeys(t, k2))
	if _, err := st.OpenString(SealTOTP, "user-1", sealed); err == nil || !strings.Contains(err.Error(), SealedKeyID(sealed)) {
		t.Fatalf("missing key: %v", err)
	}
	st.SetSecretsKeys(nil)
	if _, err := st.SealString(SealTOTP, "user-1", "x"); err == nil {
		t.Fatal("sealed without a key")
	}
}

func TestParseSecretsKeys(t *testing.T) {
	k1, k2 := newKey(t), newKey(t)
	k := testKeys(t, "# comment\n"+k1+"\n\n"+k2+"\n")
	if ids := k.IDs(); len(ids) != 2 || ids[0] != k.CurrentID() {
		t.Fatalf("ids %v current %s", ids, k.CurrentID())
	}
	for _, bad := range []string{"", "# only a comment", "c2hvcnQ=", "not base64!"} {
		if _, err := ParseSecretsKeys(bad, "test"); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestLoadSecretsKeysMakesPrivateFile(t *testing.T) {
	dir := t.TempDir()
	src := SecretsKeySource{DataDir: dir}
	if _, _, err := LoadSecretsKeys(src, false); !errors.Is(err, ErrNoSecretsKey) {
		t.Fatalf("no file, no create: %v", err)
	}
	k, created, err := LoadSecretsKeys(src, true)
	if err != nil || !created {
		t.Fatalf("create: %v %v", created, err)
	}
	fi, err := os.Stat(filepath.Join(dir, SecretsKeyFile))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("key file: %v %v", fi, err)
	}
	again, created, err := LoadSecretsKeys(src, true)
	if err != nil || created || again.CurrentID() != k.CurrentID() {
		t.Fatalf("second load: %v %v", created, err)
	}
	running := &Store{}
	running.SetSecretsKeys(k)
	rotated, err := AddSecretsKeyToFile(filepath.Join(dir, SecretsKeyFile))
	if err != nil {
		t.Fatal(err)
	}
	// A running server reads the file again for a value sealed with the
	// new key (vaultdrive secrets rotate ran beside it).
	rotator := &Store{}
	rotator.SetSecretsKeys(rotated)
	sealed, _ := rotator.SealString(SealTOTP, "u", "seed")
	if got, err := running.OpenString(SealTOTP, "u", sealed); err != nil || got != "seed" {
		t.Fatalf("running server after rotation: %q %v", got, err)
	}
	if ids := rotated.IDs(); len(ids) != 2 || ids[1] != k.CurrentID() || ids[0] == k.CurrentID() {
		t.Fatalf("after adding a key: %v", ids)
	}
	if fi, _ := os.Stat(filepath.Join(dir, SecretsKeyFile)); fi.Mode().Perm() != 0o600 {
		t.Fatalf("rotated key file mode %v", fi.Mode().Perm())
	}
	if _, _, err := LoadSecretsKeys(SecretsKeySource{Env: newKey(t), File: "x"}, false); err == nil {
		t.Fatal("both the variable and the file accepted")
	}
	envKey := newKey(t)
	if k, _, err := LoadSecretsKeys(SecretsKeySource{Env: envKey, DataDir: dir}, true); err != nil || k.CurrentID() != testKeys(t, envKey).CurrentID() {
		t.Fatalf("from the variable: %v", err)
	}
}

// TestCheckSecretsInventory: values written sealed open, values in clear
// are refused when read and stop the start, values sealed with a key the
// keyring lacks stop it too, and rotation re-seals everything.
func TestCheckSecretsInventory(t *testing.T) {
	for name, st := range scopeTestStores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			q := st.SystemQ("test")
			k1 := newKey(t)
			st.SetSecretsKeys(testKeys(t, k1))
			meta, err := st.Secret("storage-token-key")
			if err != nil {
				t.Fatal(err)
			}
			totp, err := st.SealString(SealTOTP, "u1", "SEEDSEEDSEED")
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range []string{
				`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0)`,
				`INSERT INTO totp(user_id, secret) VALUES('u1', '` + totp + `')`,
				`INSERT INTO operators(id, name) VALUES('o2', 'op2')`,
			} {
				if _, err := q.Exec(s); err != nil {
					t.Fatalf("%s: %v", s, err)
				}
			}
			if err := st.CheckSecrets(ctx); err != nil {
				t.Fatalf("all sealed: %v", err)
			}
			var raw []byte
			q.QueryRow(`SELECT v FROM meta WHERE k='storage-token-key'`).Scan(&raw)
			if !IsSealed(string(raw)) {
				t.Fatal("a new server secret was stored in clear")
			}
			if got, err := st.OpenString(SealTOTP, "u1", totp); err != nil || got != "SEEDSEEDSEED" {
				t.Fatalf("totp: %q %v", got, err)
			}
			if got, err := st.Open(SealTOTP, "u1", ""); err != nil || got != nil {
				t.Fatalf("empty: %q %v", got, err)
			}

			// Written in clear by someone else: refused when read, and
			// the start fails naming where.
			if _, err := q.Exec(`INSERT INTO operators(id, name, totp_secret) VALUES('o1', 'op', 'OPSEEDOPSEED')`); err != nil {
				t.Fatal(err)
			}
			if _, err := st.OpenString(SealOperatorTOTP, "o1", "OPSEEDOPSEED"); err == nil {
				t.Fatal("a value in clear was opened")
			}
			if err := st.CheckSecrets(ctx); err == nil || !strings.Contains(err.Error(), "operators.totp_secret (1)") {
				t.Fatalf("clear value: %v", err)
			}
			if _, err := q.Exec(`DELETE FROM operators WHERE id='o1'`); err != nil {
				t.Fatal(err)
			}

			// Another key: refused, naming the key the database needs.
			st.SetSecretsKeys(testKeys(t, newKey(t)))
			if err := st.CheckSecrets(ctx); err == nil || !strings.Contains(err.Error(), testKeys(t, k1).CurrentID()) {
				t.Fatalf("wrong key: %v", err)
			}

			// Rotation: a new key first, the old one after it.
			k2 := newKey(t)
			st.SetSecretsKeys(testKeys(t, k2+","+k1))
			n, err := st.RotateSecrets(ctx)
			// The TOTP secret, the server secret and the key check row.
			if err != nil || n != 3 {
				t.Fatalf("rotated %d (%v), want 3", n, err)
			}
			counts, err := st.SecretsStatus(ctx)
			if err != nil || len(counts) != 1 || counts[testKeys(t, k2).CurrentID()] != 3 {
				t.Fatalf("status after rotation: %v %v", counts, err)
			}
			st.SetSecretsKeys(testKeys(t, k2))
			if got, err := st.Secret("storage-token-key"); err != nil || string(got) != string(meta) {
				t.Fatalf("after rotation without the old key: %v", err)
			}
		})
	}
}

// TestCheckSecretsOneKeyWins: two servers with different keys starting on
// one new database do not both start. The first leaves a key check row;
// the other refuses.
func TestCheckSecretsOneKeyWins(t *testing.T) {
	for name, st := range scopeTestStores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			a, b := testKeys(t, newKey(t)), testKeys(t, newKey(t))
			st.SetSecretsKeys(a)
			if err := st.CheckSecrets(ctx); err != nil {
				t.Fatal(err)
			}
			st.SetSecretsKeys(b)
			if err := st.CheckSecrets(ctx); err == nil || !strings.Contains(err.Error(), a.CurrentID()) {
				t.Fatalf("a second key started on the database: %v", err)
			}
		})
	}
}
