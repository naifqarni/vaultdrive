package server_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/backup"
	"github.com/naifqarni/vaultdrive/internal/blobstore"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// TestBackupRestoreDecrypts is the restore drill (docs/backup-restore.md):
// a file is uploaded with real OpenPGP keys the way a client does it, the
// server is backed up while it runs, the backup is checked and restored on a
// fresh server, and there the owner signs in with their password and
// decrypts the file again, walking the whole key chain: password, user key,
// address key, share key, folder key, file key, content session key,
// blocks.
//
// In the backends CI job the source and the restored server run on Postgres
// and S3; every run also restores the same backup onto SQLite with blocks
// on disk, so a Postgres backup is shown to restore across backends.
func TestBackupRestoreDecrypts(t *testing.T) {
	ctx := context.Background()
	c, st, srv := newServerWith(t, server.Config{})
	const password = "correct horse battery"
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte(password), MaxSpace: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	if status, res := c.login("alice", password); status != 200 {
		t.Fatalf("login: %v", res)
	}
	addrKR, addr := unlockAddressKey(t, c, password)

	// Volume: share key and root folder key, each locked with a passphrase
	// encrypted to the key above it, as the web client builds them.
	shareKey, sharePass, shareKR := newLockedKey(t, "share")
	rootKey, rootPass, rootKR := newLockedKey(t, "root")
	vol := c.ok("POST", "/drive/volumes", J{
		"AddressID": addr["ID"], "AddressKeyID": addr["Keys"].([]any)[0].(J)["ID"],
		"ShareKey": shareKey, "SharePassphrase": encryptTo(t, addrKR, sharePass), "SharePassphraseSignature": signWith(t, addrKR, sharePass),
		"FolderName": "root-name", "FolderKey": rootKey, "FolderPassphrase": encryptTo(t, shareKR, rootPass),
		"FolderPassphraseSignature": signWith(t, addrKR, rootPass), "FolderHashKey": "root-hashkey",
	})["Volume"].(J)
	v := vol["ID"].(string)
	vp := "/drive/v2/volumes/" + v
	root := c.ok("GET", "/drive/v2/shares/my-files", nil)["Link"].(J)["Link"].(J)["LinkID"].(string)

	// A file of two blocks, encrypted with a session key that is itself
	// encrypted to the file's node key.
	nodeKey, nodePass, nodeKR := newLockedKey(t, "file")
	sk, err := crypto.GenerateSessionKey()
	if err != nil {
		t.Fatal(err)
	}
	ckp, err := nodeKR.EncryptSessionKey(sk)
	if err != nil {
		t.Fatal(err)
	}
	plain := [][]byte{bytes.Repeat([]byte("first block of the restore drill. "), 2000), []byte("second block")}
	file := c.ok("POST", vp+"/files", J{"ParentLinkID": root, "Name": "enc:report.txt", "Hash": "hash:report", "MIMEType": "text/plain",
		"NodeKey": nodeKey, "NodePassphrase": encryptTo(t, rootKR, nodePass), "NodePassphraseSignature": signWith(t, addrKR, nodePass),
		"ContentKeyPacket": base64.StdEncoding.EncodeToString(ckp), "ContentKeyPacketSignature": "cks", "SignatureAddress": "alice@example.test"})["File"].(J)
	linkID, revID := file["ID"].(string), file["RevisionID"].(string)
	code, _ := base64.StdEncoding.DecodeString(c.ok("GET", vp+"/links/"+linkID+"/revisions/"+revID+"/verification", nil)["VerificationCode"].(string))
	var enc [][]byte
	var list []J
	for i, p := range plain {
		data, err := sk.Encrypt(crypto.NewPlainMessage(p))
		if err != nil {
			t.Fatal(err)
		}
		enc = append(enc, data)
		list = append(list, J{"Index": i + 1, "EncSignature": "sig", "Verifier": J{"Token": xor32(code, data)}})
	}
	up := c.ok("POST", "/drive/blocks", J{"AddressID": addr["ID"], "VolumeID": v, "LinkID": linkID, "RevisionID": revID, "BlockList": list})
	for i, l := range up["UploadLinks"].([]any) {
		if status, body := c.storage("POST", l.(J)["BareURL"].(string), l.(J)["Token"].(string), enc[i]); status != 200 {
			t.Fatalf("upload block %d: %d %s", i+1, status, body)
		}
	}
	c.ok("PUT", vp+"/files/"+linkID+"/revisions/"+revID, J{"ManifestSignature": "manifest", "SignatureAddress": "alice@example.test", "XAttr": "xattr"})

	// Back up while the server runs, into a backup set, and check it.
	set := t.TempDir()
	snapDir, m, err := backup.RunSet(ctx, st, srv.Blocks(), backup.SetConfig{Dir: set})
	if err != nil {
		t.Fatal(err)
	}
	if m.BlockCount != 2 || m.Missing != 0 || m.Tables["users"] != 1 || m.Source != st.Dialect {
		t.Fatalf("manifest: %+v", m)
	}
	if rep, err := backup.Verify(ctx, snapDir, true); err != nil || rep.Blocks != 2 {
		t.Fatalf("verify: %+v, %v", rep, err)
	}
	if got, err := backup.Resolve(set); err != nil || got != snapDir {
		t.Fatalf("resolve set: %q, %v", got, err)
	}

	// Fresh servers: the same kind of backend as the source, and SQLite with
	// blocks on disk.
	sameDir := t.TempDir()
	sameStore := openTestStore(t, sameDir)
	sameCfg := testConfig(t, server.Config{DataDir: sameDir})
	sqliteDir := t.TempDir()
	sqliteStore, err := store.Open(sqliteDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqliteStore.Close() })
	sqliteCfg := server.Config{DataDir: sqliteDir}
	sqliteCfg.Blocks = mustDir(t, filepath.Join(sqliteDir, "blocks"))

	// The audit signing key is not in the backup: the operator brings it
	// (docs/backup-restore.md).
	key, err := os.ReadFile(srv.AuditKeyPath())
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{sameDir, sqliteDir} {
		if err := os.WriteFile(filepath.Join(dir, "audit-signing.key"), key, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, target := range []struct {
		name string
		st   *store.Store
		cfg  server.Config
	}{{"same backend", sameStore, sameCfg}, {"sqlite", sqliteStore, sqliteCfg}} {
		t.Run(target.name, func(t *testing.T) {
			rep, err := backup.Restore(ctx, set+"/snapshots/"+filepath.Base(snapDir), target.st, target.cfg.Blocks, backup.RestoreOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if rep.Blocks != 2 || len(rep.Missing) != 0 || rep.Tables["users"] != 1 {
				t.Fatalf("restore report: %+v", rep)
			}
			// A second restore over the restored data is refused.
			if _, err := backup.Restore(ctx, snapDir, target.st, target.cfg.Blocks, backup.RestoreOptions{}); err == nil {
				t.Fatal("restore over an account was allowed")
			}
			checkUsageCounters(t, target.st)
			// Nor is the secrets key: without it the restored server
			// refuses to start, rather than making a key of its own.
			if _, err := server.New(target.cfg, target.st); err == nil || !strings.Contains(err.Error(), "secrets key: ") || !strings.Contains(err.Error(), "is missing") {
				t.Fatalf("started without the secrets key: %v", err)
			}
			if _, err := os.Stat(filepath.Join(target.cfg.DataDir, store.SecretsKeyFile)); err == nil {
				t.Fatal("a refused start made a secrets key")
			}
			secretsKey, err := os.ReadFile(srv.SecretsKeyPath())
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(target.cfg.DataDir, store.SecretsKeyFile), secretsKey, 0o600); err != nil {
				t.Fatal(err)
			}
			rsrv, err := server.New(target.cfg, target.st)
			if err != nil {
				t.Fatal(err)
			}
			hs := httptest.NewServer(rsrv)
			defer hs.Close()

			// The session signed in before the backup still works: the
			// server's token keys came back with the data.
			old := &client{t: t, base: hs.URL, uid: c.uid, tok: c.tok}
			old.ok("GET", "/core/v4/users", nil)

			rc := &client{t: t, base: hs.URL}
			if status, res := rc.login("alice", password); status != 200 {
				t.Fatalf("login on the restored server: %v", res)
			}
			got := decryptFile(t, rc, password, linkID)
			if !bytes.Equal(got, bytes.Join(plain, nil)) {
				t.Fatalf("restored file decrypts to %d bytes, want %d", len(got), len(bytes.Join(plain, nil)))
			}
			// The restored server takes new uploads: identities and
			// counters continue past the restored rows.
			rc.folder(v, root, "after-restore")
		})
	}
}

// decryptFile signs in as the owner would and decrypts the file, starting
// from nothing but the password.
func decryptFile(t *testing.T, c *client, password, linkID string) []byte {
	t.Helper()
	addrKR, _ := unlockAddressKey(t, c, password)
	my := c.ok("GET", "/drive/v2/shares/my-files", nil)
	share := my["Share"].(J)
	v := my["Volume"].(J)["VolumeID"].(string)
	shareKR := unlockNodeKey(t, share["Key"].(string), share["Passphrase"].(string), addrKR)
	rootLink := my["Link"].(J)["Link"].(J)
	rootKR := unlockNodeKey(t, rootLink["NodeKey"].(string), rootLink["NodePassphrase"].(string), shareKR)
	f := c.links(v, linkID)[0].(J)
	nodeKR := unlockNodeKey(t, f["Link"].(J)["NodeKey"].(string), f["Link"].(J)["NodePassphrase"].(string), rootKR)
	ckp, err := base64.StdEncoding.DecodeString(f["File"].(J)["ContentKeyPacket"].(string))
	if err != nil {
		t.Fatal(err)
	}
	sk, err := nodeKR.DecryptSessionKey(ckp)
	if err != nil {
		t.Fatalf("decrypt content key: %v", err)
	}
	revID := f["File"].(J)["ActiveRevision"].(J)["RevisionID"].(string)
	rev := c.ok("GET", "/drive/v2/volumes/"+v+"/files/"+linkID+"/revisions/"+revID, nil)["Revision"].(J)
	var out []byte
	for _, b := range rev["Blocks"].([]any) {
		status, data := c.storage("GET", b.(J)["BareURL"].(string), b.(J)["Token"].(string), nil)
		if status != 200 {
			t.Fatalf("download block: %d", status)
		}
		msg, err := sk.Decrypt(data)
		if err != nil {
			t.Fatalf("decrypt block: %v", err)
		}
		out = append(out, msg.GetBinary()...)
	}
	return out
}

// unlockAddressKey unlocks the signed-in user's key with their password and
// then their first address key, as clients do.
func unlockAddressKey(t *testing.T, c *client, password string) (*crypto.KeyRing, J) {
	t.Helper()
	salt, _ := base64.StdEncoding.DecodeString(c.ok("GET", "/core/v4/keys/salts", nil)["KeySalts"].([]any)[0].(J)["KeySalt"].(string))
	keyPass, err := account.KeyPassphrase([]byte(password), salt)
	if err != nil {
		t.Fatal(err)
	}
	user := c.ok("GET", "/core/v4/users", nil)["User"].(J)
	userKey, err := crypto.NewKeyFromArmored(user["Keys"].([]any)[0].(J)["PrivateKey"].(string))
	if err != nil {
		t.Fatal(err)
	}
	unlocked, err := userKey.Unlock(keyPass)
	if err != nil {
		t.Fatalf("unlock user key: %v", err)
	}
	userKR, _ := crypto.NewKeyRing(unlocked)
	addr := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)
	ak := addr["Keys"].([]any)[0].(J)
	tokMsg, _ := crypto.NewPGPMessageFromArmored(ak["Token"].(string))
	token, err := userKR.Decrypt(tokMsg, nil, 0)
	if err != nil {
		t.Fatalf("decrypt address key token: %v", err)
	}
	addrKey, _ := crypto.NewKeyFromArmored(ak["PrivateKey"].(string))
	unlockedAddr, err := addrKey.Unlock(token.GetBinary())
	if err != nil {
		t.Fatalf("unlock address key: %v", err)
	}
	kr, _ := crypto.NewKeyRing(unlockedAddr)
	return kr, addr
}

// newLockedKey makes a key locked with a random passphrase, as a client makes
// share, folder and file keys, and returns it with the passphrase and the
// unlocked key ring.
func newLockedKey(t *testing.T, name string) (string, []byte, *crypto.KeyRing) {
	t.Helper()
	k, err := crypto.GenerateKey(name, name+"@example.test", "x25519", 0)
	if err != nil {
		t.Fatal(err)
	}
	pass := []byte(base64.StdEncoding.EncodeToString(randBytes(32)))
	locked, err := k.Lock(pass)
	if err != nil {
		t.Fatal(err)
	}
	armored, err := locked.Armor()
	if err != nil {
		t.Fatal(err)
	}
	kr, _ := crypto.NewKeyRing(k)
	return armored, pass, kr
}

func unlockNodeKey(t *testing.T, armoredKey, armoredPass string, parent *crypto.KeyRing) *crypto.KeyRing {
	t.Helper()
	msg, err := crypto.NewPGPMessageFromArmored(armoredPass)
	if err != nil {
		t.Fatal(err)
	}
	pass, err := parent.Decrypt(msg, nil, 0)
	if err != nil {
		t.Fatalf("decrypt passphrase: %v", err)
	}
	k, err := crypto.NewKeyFromArmored(armoredKey)
	if err != nil {
		t.Fatal(err)
	}
	unlocked, err := k.Unlock(pass.GetBinary())
	if err != nil {
		t.Fatalf("unlock key: %v", err)
	}
	kr, _ := crypto.NewKeyRing(unlocked)
	return kr
}

func encryptTo(t *testing.T, kr *crypto.KeyRing, data []byte) string {
	t.Helper()
	msg, err := kr.Encrypt(crypto.NewPlainMessage(data), nil)
	if err != nil {
		t.Fatal(err)
	}
	a, err := msg.GetArmored()
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func signWith(t *testing.T, kr *crypto.KeyRing, data []byte) string {
	t.Helper()
	sig, err := kr.SignDetached(crypto.NewPlainMessage(data))
	if err != nil {
		t.Fatal(err)
	}
	a, err := sig.GetArmored()
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func mustDir(t *testing.T, path string) *blobstore.Dir {
	t.Helper()
	d, err := blobstore.NewDir(path)
	if err != nil {
		t.Fatal(err)
	}
	return d
}
