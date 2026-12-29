package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// TestSecretsRotate: rotate puts a new key first in the key file and
// re-seals every value with it; status counts them; the older key stays in
// the file, so a backup sealed with it still opens.
func TestSecretsRotate(t *testing.T) {
	t.Setenv("VAULTDRIVE_SECRETS_KEY", "")
	t.Setenv("VAULTDRIVE_SECRETS_KEY_FILE", "")
	dir := t.TempDir()
	old, _, err := store.LoadSecretsKeys(store.SecretsKeySource{DataDir: dir}, true)
	if err != nil {
		t.Fatal(err)
	}
	db := testDB(t)
	st, err := openStore(dir, db)
	if err != nil {
		t.Fatal(err)
	}
	if st.SecretsKeys() == nil || st.SecretsKeys().CurrentID() != old.CurrentID() {
		t.Fatal("openStore did not load the key file")
	}
	before, err := st.Secret("storage-token-key")
	if err != nil {
		t.Fatal(err)
	}
	st.Close()

	var out bytes.Buffer
	if err := secretsCmd([]string{"rotate", "-data", dir}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "re-sealed 1 values") || strings.Contains(out.String(), "sealed with key "+old.CurrentID()) {
		t.Fatalf("rotate:\n%s", out.String())
	}
	st, err = openStore(dir, db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	keys := st.SecretsKeys()
	if ids := keys.IDs(); len(ids) != 2 || ids[1] != old.CurrentID() {
		t.Fatalf("keys after rotation: %v", ids)
	}
	if after, err := st.Secret("storage-token-key"); err != nil || !bytes.Equal(after, before) {
		t.Fatalf("the secret changed: %v", err)
	}
	out.Reset()
	if err := secretsCmd([]string{"status", "-data", dir}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "sealed with key "+keys.CurrentID()+": 1 values") {
		t.Fatalf("status:\n%s", out.String())
	}
	out.Reset()
	if err := secretsCmd([]string{"new-key"}, &out); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ParseSecretsKeys(out.String(), "new-key"); err != nil {
		t.Fatal(err)
	}
}

// TestFirstSecretsKey: a command on a database no server has used makes
// DATA/secrets.key, as serve's first start would, so "user add" before the
// first "serve" can seal the account's VRF key. A second data directory
// without that key is refused on the same database, and leaves no file.
func TestFirstSecretsKey(t *testing.T) {
	t.Setenv("VAULTDRIVE_SECRETS_KEY", "")
	t.Setenv("VAULTDRIVE_SECRETS_KEY_FILE", "")
	db := testDB(t)
	dir := t.TempDir()
	st, err := openStore(dir, db)
	if err != nil {
		t.Fatal(err)
	}
	if st.SecretsKeys() == nil {
		t.Fatal("no key on a database no server has used")
	}
	if _, err := st.Secret("vrf-key"); err != nil {
		t.Fatal(err)
	}
	st.Close()
	if _, err := os.Stat(filepath.Join(dir, store.SecretsKeyFile)); err != nil {
		t.Fatal(err)
	}
	if st, err = openStore(dir, db); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Secret("vrf-key"); err != nil {
		t.Fatalf("the key file made on first use does not open its value: %v", err)
	}
	st.Close()

	other := t.TempDir()
	if st, err := openStore(other, db); err != nil {
		t.Fatal(err)
	} else {
		if st.SecretsKeys() != nil {
			t.Fatal("a second key was made for a database that already has one")
		}
		st.Close()
	}
	if _, err := os.Stat(filepath.Join(other, store.SecretsKeyFile)); !os.IsNotExist(err) {
		t.Fatalf("a key file was left in the other directory: %v", err)
	}
}
