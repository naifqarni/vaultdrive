package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/backup"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// testPostgresURL makes a fresh schema in VAULTDRIVE_TEST_POSTGRES and
// returns a URL for it, or skips.
func testPostgresURL(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("VAULTDRIVE_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("VAULTDRIVE_TEST_POSTGRES is not set")
	}
	admin, err := store.OpenPostgres(dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("cmd_%d", time.Now().UnixNano())
	if _, err := admin.SystemQ("test").Exec(`CREATE SCHEMA ` + schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		admin.SystemQ("test").Exec(`DROP SCHEMA ` + schema + ` CASCADE`)
		admin.Close()
	})
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	return dsn + sep + "search_path=" + schema
}

func TestBackupVerifyRestoreCommands(t *testing.T) {
	data, out, set := t.TempDir(), filepath.Join(t.TempDir(), "backup"), filepath.Join(t.TempDir(), "set")
	srcDB, targetDB := testPostgresURL(t), testPostgresURL(t)
	// The server's secrets key signs the backups; the restore checks it.
	key, err := store.NewSecretsKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, store.SecretsKeyFile), []byte(key+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := openStore(data, srcDB)
	if err != nil {
		t.Fatal(err)
	}
	id, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.com", Password: []byte("password1"), MaxSpace: 1 << 30})
	if err != nil {
		t.Fatal(err)
	}
	// Keep the source open, as a running server would.
	defer st.Close()
	// A server that ran signed its audit log; restore reminds about the key.
	if _, err := st.SystemQ("test").Exec(`INSERT INTO audit_signing_key(id, key_id, public_key) VALUES(1, 'c56898960beb88c9', 'pk')`); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VAULTDRIVE_DB", srcDB)
	t.Setenv("VAULTDRIVE_BLOCKS", "")
	t.Setenv("VAULTDRIVE_CONFIG", "")

	if err := backupCmd([]string{"-data", data}); err == nil {
		t.Fatal("backup without -out or -dir succeeded")
	}
	if err := backupCmd([]string{"-data", data, "-out", out}); err != nil {
		t.Fatal(err)
	}
	// A second run into the same directory replaces the database.
	if err := backupCmd([]string{"-data", data, "-out", out}); err != nil {
		t.Fatal(err)
	}
	if err := verifyBackupCmd([]string{"-from", out, "-deep"}); err != nil {
		t.Fatal(err)
	}
	if err := backupCmd([]string{"-data", data, "-dir", set, "-keep", "2"}); err != nil {
		t.Fatal(err)
	}
	if snaps, err := backup.Snapshots(set); err != nil || len(snaps) != 1 {
		t.Fatalf("snapshots in set = %v, %v", snaps, err)
	}
	if err := verifyBackupCmd([]string{"-from", set}); err != nil {
		t.Fatal(err)
	}
	if err := verifyBackupCmd(nil); err == nil {
		t.Fatal("verify-backup without -from succeeded")
	}

	// Damage the copy: verify must notice.
	broken := filepath.Join(t.TempDir(), "broken")
	if err := backupCmd([]string{"-data", data, "-out", broken}); err != nil {
		t.Fatal(err)
	}
	f, _ := os.OpenFile(filepath.Join(broken, backup.DatabaseDir, "users.copy.gz"), os.O_WRONLY|os.O_APPEND, 0)
	f.Write([]byte("x"))
	f.Close()
	if err := verifyBackupCmd([]string{"-from", broken}); err == nil || !strings.Contains(err.Error(), "does not match its manifest") {
		t.Fatalf("verify of damaged backup = %v", err)
	}

	target := t.TempDir()
	if err := restoreCmd([]string{"-db", targetDB, "-data", target}); err == nil {
		t.Fatal("restore without -from succeeded")
	}
	// Without the secrets key the backup's signature cannot be checked.
	if err := restoreCmd([]string{"-db", targetDB, "-data", target, "-from", set}); err == nil || !strings.Contains(err.Error(), "secrets key") {
		t.Fatalf("restore without the secrets key = %v", err)
	}
	if err := os.WriteFile(filepath.Join(target, store.SecretsKeyFile), []byte(key+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := restoreCmd([]string{"-db", targetDB, "-data", target, "-from", set}); err != nil {
		t.Fatal(err)
	}
	if err := restoreCmd([]string{"-db", targetDB, "-data", target, "-from", out}); err == nil || !strings.Contains(err.Error(), "-replace") {
		t.Fatalf("restore over accounts = %v", err)
	}
	if err := restoreCmd([]string{"-db", targetDB, "-data", target, "-from", out, "-replace"}); err != nil {
		t.Fatal(err)
	}
	restored, err := store.OpenPostgres(targetDB)
	if err != nil {
		t.Fatal(err)
	}
	var n int
	err = restored.SystemQ("test").QueryRow("SELECT count(*) FROM users WHERE id = ?", id).Scan(&n)
	restored.Close()
	if err != nil || n != 1 {
		t.Fatalf("user after restore: n=%d err=%v", n, err)
	}
}
