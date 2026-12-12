package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/backup"
	"github.com/naifqarni/vaultdrive/internal/store"
)

func TestBackupVerifyRestoreCommands(t *testing.T) {
	data, out, set := t.TempDir(), filepath.Join(t.TempDir(), "backup"), filepath.Join(t.TempDir(), "set")
	st, err := openStore(data, "")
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
	if _, err := st.DB.Exec(`INSERT INTO audit_signing_key(id, key_id, public_key) VALUES(1, 'c56898960beb88c9', 'pk')`); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VAULTDRIVE_DB", "")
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
	f, _ := os.OpenFile(filepath.Join(broken, backup.DBName), os.O_WRONLY|os.O_APPEND, 0)
	f.Write([]byte("x"))
	f.Close()
	if err := verifyBackupCmd([]string{"-from", broken}); err == nil || !strings.Contains(err.Error(), "does not match its manifest") {
		t.Fatalf("verify of damaged backup = %v", err)
	}

	target := t.TempDir()
	if err := restoreCmd([]string{"-data", target}); err == nil {
		t.Fatal("restore without -from succeeded")
	}
	if err := restoreCmd([]string{"-data", target, "-from", set}); err != nil {
		t.Fatal(err)
	}
	if err := restoreCmd([]string{"-data", target, "-from", out}); err == nil || !strings.Contains(err.Error(), "-replace") {
		t.Fatalf("restore over accounts = %v", err)
	}
	if err := restoreCmd([]string{"-data", target, "-from", out, "-replace"}); err != nil {
		t.Fatal(err)
	}
	restored, err := store.Open(target)
	if err != nil {
		t.Fatal(err)
	}
	var n int
	err = restored.DB.QueryRow("SELECT count(*) FROM users WHERE id = ?", id).Scan(&n)
	restored.Close()
	if err != nil || n != 1 {
		t.Fatalf("user after restore: n=%d err=%v", n, err)
	}
}
