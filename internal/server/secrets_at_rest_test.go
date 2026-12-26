package server_test

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// TestSecretsSealedAtRest: the server's own keys and a user's TOTP seed are
// sealed in the database with the key file, so a copy of the database alone
// gives neither; rows an older server left in clear are sealed when the
// server starts; and a server without the key refuses to start rather than
// making a key of its own (docs/backup-restore.md).
func TestSecretsSealedAtRest(t *testing.T) {
	c, st, srv := newServerWith(t, server.Config{})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	if status, res := c.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	step := totpStep()
	secret, _ := enableTOTP(t, c, step)

	fi, err := os.Stat(srv.SecretsKeyPath())
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("key file: %v %v", fi, err)
	}
	q := st.SystemQ("test")
	var stored string
	if err := q.QueryRow(`SELECT secret FROM totp`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if !store.IsSealed(stored) || strings.Contains(stored, secret) {
		t.Fatalf("TOTP seed stored as %q", stored)
	}
	rows, err := q.Query(`SELECT k, v FROM meta`)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for rows.Next() {
		var k string
		var v []byte
		rows.Scan(&k, &v)
		if !store.IsSealed(string(v)) {
			t.Errorf("server secret %s stored in clear", k)
		}
		n++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	if n < 3 {
		t.Fatalf("only %d server secrets", n)
	}

	// Sign-in with the seed works through the sealed value.
	l := c.as("", "")
	if status, res := l.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	if r := l.ok("POST", "/auth/v4/2fa", J{"TwoFactorCode": totpAt(t, secret, step+1)}); !hasScope(r, "drive") {
		t.Fatalf("2FA: %v", r)
	}

	// A row in clear, written into the database by someone else: the next
	// start refuses, naming where, and starts once it is gone.
	if _, err := q.Exec(`INSERT INTO operators(id, name, totp_secret) VALUES('o1', 'op', 'JBSWY3DPEHPK3PXP')`); err != nil {
		t.Fatal(err)
	}
	cfg := testConfig(t, server.Config{DataDir: filepath.Dir(srv.SecretsKeyPath())})
	st.SetSecretsKeys(nil)
	if _, err := server.New(cfg, st); err == nil || !strings.Contains(err.Error(), "operators.totp_secret (1)") {
		t.Fatalf("started with a secret in clear: %v", err)
	}
	if _, err := q.Exec(`DELETE FROM operators WHERE id='o1'`); err != nil {
		t.Fatal(err)
	}
	st.SetSecretsKeys(nil)
	if _, err := server.New(cfg, st); err != nil {
		t.Fatal(err)
	}

	// Another data directory without the key file: refused, and no key made.
	// (Each start loads the key afresh, as each process does.)
	other := t.TempDir()
	st.SetSecretsKeys(nil)
	if _, err := server.New(testConfig(t, server.Config{DataDir: other}), st); err == nil || !strings.Contains(err.Error(), "secrets key: "+filepath.Join(other, store.SecretsKeyFile)+" is missing") {
		t.Fatalf("started without the key: %v", err)
	}
	if _, err := os.Stat(filepath.Join(other, store.SecretsKeyFile)); err == nil {
		t.Fatal("a refused start made a key file")
	}
	// A wrong key: refused, naming the key the database needs.
	wrong, _ := store.NewSecretsKey()
	st.SetSecretsKeys(nil)
	if _, err := server.New(testConfig(t, server.Config{DataDir: other, SecretsKey: wrong}), st); err == nil || !strings.Contains(err.Error(), "does not have") {
		t.Fatalf("started with another key: %v", err)
	}
	// The key given in the environment instead of the file works.
	key, err := os.ReadFile(srv.SecretsKeyPath())
	if err != nil {
		t.Fatal(err)
	}
	var envKey string
	for _, line := range strings.Split(string(key), "\n") {
		if line != "" && !strings.HasPrefix(line, "#") {
			envKey = line
		}
	}
	if err := os.WriteFile(filepath.Join(other, "audit-signing.key"), mustRead(t, srv.AuditKeyPath()), 0o600); err != nil {
		t.Fatal(err)
	}
	st.SetSecretsKeys(nil)
	rsrv, err := server.New(testConfig(t, server.Config{DataDir: other, SecretsKey: envKey}), st)
	if err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewServer(rsrv)
	defer hs.Close()
	// The session's token keys opened: the old session still works.
	(&client{t: t, base: hs.URL, uid: c.uid, tok: c.tok}).ok("GET", "/core/v4/users", nil)
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
