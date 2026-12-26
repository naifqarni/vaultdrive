package store

import (
	"bytes"
	"context"
	"errors"
	"fmt"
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
	// Plain values (rows from before sealing) read as they are, and empty
	// stays empty.
	if got, err := st.OpenString(SealTOTP, "user-1", "PLAIN"); err != nil || got != "PLAIN" {
		t.Fatalf("plain: %q, %v", got, err)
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

// TestSealSecretsInventory seals plain rows of every listed column in
// place, refuses values sealed with a key it lacks, and rotates.
func TestSealSecretsInventory(t *testing.T) {
	for name, st := range scopeTestStores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			q := st.SystemQ("test")
			// Rows as an older server left them: in clear.
			if _, err := st.Secret("storage-token-key"); err != nil {
				t.Fatal(err)
			}
			for _, s := range []string{
				`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0)`,
				`INSERT INTO totp(user_id, secret, pending) VALUES('u1', 'SEEDSEEDSEED', 'PENDINGPENDING')`,
				`INSERT INTO operators(id, name, totp_secret) VALUES('o1', 'op', 'OPSEEDOPSEED')`,
				`INSERT INTO operators(id, name) VALUES('o2', 'op2')`,
				`INSERT INTO organizations(id, name, created) VALUES('org1', 'Acme', 0)`,
				`INSERT INTO sso_providers(org_id, domain, issuer, client_id, client_secret, created) VALUES('org1', 'acme.test', 'https://idp', 'c', 'CLIENTSECRET', 0)`,
			} {
				if _, err := q.Exec(s); err != nil {
					t.Fatalf("%s: %v", s, err)
				}
			}
			plainMeta, err := st.Secret("storage-token-key")
			if err != nil {
				t.Fatal(err)
			}
			if sealed, _, err := st.HasSealedSecrets(ctx); err != nil || sealed {
				t.Fatalf("sealed before sealing: %v %v", sealed, err)
			}
			k1 := newKey(t)
			st.SetSecretsKeys(testKeys(t, k1))
			n, err := st.SealSecrets(ctx)
			if err != nil || n != 5 {
				t.Fatalf("sealed %d values (%v), want 5", n, err)
			}
			if n, err := st.SealSecrets(ctx); err != nil || n != 0 {
				t.Fatalf("second run sealed %d (%v)", n, err)
			}
			var secret, pending, op, op2, client string
			var meta []byte
			q.QueryRow(`SELECT secret, pending FROM totp WHERE user_id='u1'`).Scan(&secret, &pending)
			q.QueryRow(`SELECT totp_secret FROM operators WHERE id='o1'`).Scan(&op)
			q.QueryRow(`SELECT totp_secret FROM operators WHERE id='o2'`).Scan(&op2)
			q.QueryRow(`SELECT client_secret FROM sso_providers WHERE org_id='org1'`).Scan(&client)
			q.QueryRow(`SELECT v FROM meta WHERE k='storage-token-key'`).Scan(&meta)
			for _, v := range []string{secret, pending, op, client, string(meta)} {
				if !IsSealed(v) {
					t.Fatalf("value left in clear: %q", v)
				}
			}
			if op2 != "" {
				t.Fatalf("an empty value was sealed: %q", op2)
			}
			if got, err := st.OpenString(SealTOTP, "u1", secret); err != nil || got != "SEEDSEEDSEED" {
				t.Fatalf("totp: %q %v", got, err)
			}
			if got, err := st.OpenString(SealSSOClientSecret, "org1", client); err != nil || got != "CLIENTSECRET" {
				t.Fatalf("client secret: %q %v", got, err)
			}
			if got, err := st.Secret("storage-token-key"); err != nil || string(got) != string(plainMeta) {
				t.Fatalf("server secret changed when sealed: %v", err)
			}
			// SQL copies within a row keep working (confirming TOTP).
			if _, err := q.Exec(`UPDATE totp SET secret=pending, pending=NULL WHERE user_id='u1'`); err != nil {
				t.Fatal(err)
			}
			q.QueryRow(`SELECT secret FROM totp WHERE user_id='u1'`).Scan(&secret)
			if got, err := st.OpenString(SealTOTP, "u1", secret); err != nil || got != "PENDINGPENDING" {
				t.Fatalf("copied totp: %q %v", got, err)
			}
			// A new secret is sealed when made.
			fresh, err := st.Secret("new-key")
			if err != nil {
				t.Fatal(err)
			}
			q.QueryRow(`SELECT v FROM meta WHERE k='new-key'`).Scan(&meta)
			if !IsSealed(string(meta)) {
				t.Fatal("a new server secret was stored in clear")
			}

			// Another key: refused, naming the key the database needs.
			st.SetSecretsKeys(testKeys(t, newKey(t)))
			if _, err := st.SealSecrets(ctx); err == nil || !strings.Contains(err.Error(), testKeys(t, k1).CurrentID()) {
				t.Fatalf("wrong key: %v", err)
			}

			// Rotation: a new key first, the old one after it.
			k2 := newKey(t)
			st.SetSecretsKeys(testKeys(t, k2+","+k1))
			n, err = st.RotateSecrets(ctx)
			// The five, the new server secret and the key check row.
			if err != nil || n != 6 {
				t.Fatalf("rotated %d (%v), want 6", n, err)
			}
			counts, err := st.SecretsStatus(ctx)
			if err != nil || len(counts) != 1 || counts[testKeys(t, k2).CurrentID()] != 6 {
				t.Fatalf("status after rotation: %v %v", counts, err)
			}
			st.SetSecretsKeys(testKeys(t, k2))
			if got, err := st.Secret("new-key"); err != nil || string(got) != string(fresh) {
				t.Fatalf("after rotation without the old key: %v", err)
			}
		})
	}
}

// TestSealSecretsOneKeyWins: two servers with different keys starting on
// one database still in clear do not each seal part of it. The first to
// seal leaves a key check row; the other refuses before it writes a value.
func TestSealSecretsOneKeyWins(t *testing.T) {
	for name, st := range scopeTestStores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			q := st.SystemQ("test")
			if _, err := q.Exec(`INSERT INTO operators(id, name, totp_secret) VALUES('o1', 'op', 'OPSEEDOPSEED')`); err != nil {
				t.Fatal(err)
			}
			a, b := testKeys(t, newKey(t)), testKeys(t, newKey(t))
			// A has made its key check but not sealed the row yet (it
			// is still starting): B arrives with its own key.
			st.SetSecretsKeys(a)
			if err := st.checkSecretsKey(ctx, a); err != nil {
				t.Fatal(err)
			}
			st.SetSecretsKeys(b)
			if _, err := st.SealSecrets(ctx); err == nil || !strings.Contains(err.Error(), a.CurrentID()) {
				t.Fatalf("a second key sealed the database: %v", err)
			}
			var op string
			q.QueryRow(`SELECT totp_secret FROM operators WHERE id='o1'`).Scan(&op)
			if IsSealed(op) {
				t.Fatalf("the refused key sealed a value: %q", op)
			}
			st.SetSecretsKeys(a)
			if n, err := st.SealSecrets(ctx); err != nil || n != 1 {
				t.Fatalf("the first key: %d %v", n, err)
			}
		})
	}
}

// TestScrubFreedSpace: after sealing, the old values are gone from the
// SQLite file, not only from its rows.
func TestScrubFreedSpace(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	q := st.SystemQ("test")
	const users = 200
	seed := func(i int) []byte { return []byte(fmt.Sprintf("SEEDSEEDSEED%04d", i)) }
	for i := range users {
		if _, err := q.Exec(`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES(?,?,'','','',0,0)`, fmt.Sprint("u", i), fmt.Sprint("u", i)); err != nil {
			t.Fatal(err)
		}
		if _, err := q.Exec(`INSERT INTO totp(user_id, secret) VALUES(?, ?)`, fmt.Sprint("u", i), string(seed(i))); err != nil {
			t.Fatal(err)
		}
	}
	st.DB.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	ctx := context.Background()
	st.SetSecretsKeys(testKeys(t, newKey(t)))
	if n, err := st.SealSecrets(ctx); err != nil || n != users {
		t.Fatalf("sealed %d: %v", n, err)
	}
	if err := st.ScrubFreedSpace(ctx); err != nil {
		t.Fatal(err)
	}
	st.Close()
	for _, f := range []string{"drive.db", "drive.db-wal"} {
		b, _ := os.ReadFile(filepath.Join(dir, f))
		for i := range users {
			if bytes.Contains(b, seed(i)) {
				t.Fatalf("%s still holds seed %d in clear", f, i)
			}
		}
	}
}
