package server_test

import (
	"encoding/base64"
	"testing"

	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

func lvEncrypt(t *testing.T, k *crypto.Key, text string) string {
	t.Helper()
	pub, err := k.ToPublic()
	if err != nil {
		t.Fatal(err)
	}
	kr, _ := crypto.NewKeyRing(pub)
	m, err := kr.Encrypt(crypto.NewPlainMessageFromString(text), nil)
	if err != nil {
		t.Fatal(err)
	}
	arm, _ := m.GetArmored()
	return arm
}

func lvSign(t *testing.T, k *crypto.Key, text string) string {
	t.Helper()
	kr, _ := crypto.NewKeyRing(k)
	sig, err := kr.SignDetached(crypto.NewPlainMessageFromString(text))
	if err != nil {
		t.Fatal(err)
	}
	arm, _ := sig.GetArmored()
	return arm
}

// lvSessionKey opens the key packets of an armored message with key.
func lvSessionKey(t *testing.T, armored string, key *crypto.Key) *crypto.SessionKey {
	t.Helper()
	msg, err := crypto.NewPGPMessageFromArmored(armored)
	if err != nil {
		t.Fatal(err)
	}
	split, _ := msg.SplitMessage()
	kr, _ := crypto.NewKeyRing(key)
	sk, err := kr.DecryptSessionKey(split.GetBinaryKeyPacket())
	if err != nil {
		t.Fatal(err)
	}
	return sk
}

// lvDecrypt opens an armored message with key.
func lvDecrypt(t *testing.T, armored string, key *crypto.Key) string {
	t.Helper()
	msg, err := crypto.NewPGPMessageFromArmored(armored)
	if err != nil {
		t.Fatal(err)
	}
	kr, _ := crypto.NewKeyRing(key)
	plain, err := kr.Decrypt(msg, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	return plain.GetString()
}

// lockedDrive is alice after a reset by email that locked her Drive, with
// her old keys reactivated and a new main volume.
type lockedDrive struct {
	c, bob                    *client
	st                        *store.Store
	addrID, newKeyID          string
	oldKey, newKey            *crypto.Key // address keys, unlocked
	oldVol, oldRoot, oldShare string
	oldRootPass               string
	docs, file                string
	device                    J // DeviceID, ShareID, LinkID
	photoVol, photoShare      string
	photo                     string
	newVol, newRoot           string
}

func newLockedDrive(t *testing.T) *lockedDrive {
	t.Helper()
	mails := make(fakeMailer, 16)
	c, st := newAliceWith(t, server.Config{Mailer: mails, Domain: "example.test", EmailReset: true})
	d := &lockedDrive{c: c, st: st, bob: cdNewUser(t, st, c.base, "bob")}
	anon := &client{t: t, base: c.base}
	oldUser := c.ok("GET", "/core/v4/users", nil)["User"].(J)["Keys"].([]any)[0].(J)
	oldSalt, _ := base64.StdEncoding.DecodeString(c.ok("GET", "/core/v4/keys/salts", nil)["KeySalts"].([]any)[0].(J)["KeySalt"].(string))
	addr := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)
	d.addrID = addr["ID"].(string)
	oldAddrKey := addr["Keys"].([]any)[0].(J)
	oldPub, err := crypto.NewKeyFromArmored(oldAddrKey["PrivateKey"].(string))
	if err != nil {
		t.Fatal(err)
	}

	// Her Drive before the reset: a volume whose passphrases are encrypted
	// to her address key, a folder, a file, a device, and photos.
	d.oldRootPass = lvEncrypt(t, oldPub, "root passphrase")
	vol := c.ok("POST", "/drive/volumes", J{
		"AddressID": d.addrID, "AddressKeyID": oldAddrKey["ID"],
		"ShareKey": "share-key", "SharePassphrase": lvEncrypt(t, oldPub, "share secret"), "SharePassphraseSignature": "share-sig",
		"FolderName": "root-name", "FolderKey": "root-key", "FolderPassphrase": d.oldRootPass,
		"FolderPassphraseSignature": "root-sig", "FolderHashKey": "root-hashkey",
	})["Volume"].(J)
	d.oldVol, d.oldShare, d.oldRoot = vol["ID"].(string), vol["Share"].(J)["ShareID"].(string), vol["Share"].(J)["LinkID"].(string)
	d.docs = c.folder(d.oldVol, d.oldRoot, "docs")
	status, res := c.uploadPhoto(d.oldVol, d.docs, "notes.txt", nil)
	if status != 200 {
		t.Fatalf("upload: %d %v", status, res)
	}
	d.file = res["LinkID"].(string)
	d.device = c.ok("POST", "/drive/devices", J{
		"Device": J{"Type": 1, "SyncState": 1},
		"Share":  J{"AddressID": d.addrID, "Key": "dev-key", "Passphrase": lvEncrypt(t, oldPub, "device secret"), "PassphraseSignature": "dev-sig"},
		"Link":   J{"Name": "dev-name", "NodeKey": "dev-nk", "NodePassphrase": "dev-np", "NodePassphraseSignature": "dev-nps", "NodeHashKey": "dev-hk"},
	})["Device"].(J)
	pv := c.ok("POST", "/drive/photos/volumes", J{
		"Share": J{"AddressID": d.addrID, "AddressKeyID": oldAddrKey["ID"],
			"Key": "photo-share-key", "Passphrase": lvEncrypt(t, oldPub, "photo secret"), "PassphraseSignature": "photo-share-sig"},
		"Link": J{"Name": "photo-root", "NodeKey": "pk", "NodePassphrase": "pp", "NodePassphraseSignature": "ps", "NodeHashKey": "phk"},
	})["Volume"].(J)
	d.photoVol, d.photoShare = pv["VolumeID"].(string), pv["Share"].(J)["ShareID"].(string)
	d.photo = c.photo(d.photoVol, pv["Share"].(J)["LinkID"].(string), "beach.jpg", 1700000000, "", nil)

	// The reset.
	resetReady(t, c, mails)
	anon.ok("POST", "/core/v4/reset", J{"Username": "alice", "Method": "email"})
	code := resetCode(t, mails)
	info := anon.ok("GET", "/core/v4/reset/alice/"+code, nil)
	body, _ := newResetKeys(t, anon, info, "new password")
	anon.ok("POST", "/core/v4/keys/reset", merge(body, J{"Username": "alice", "Token": code}))
	mails.next(t)
	if status, res := c.login("alice", "new password"); status != 200 {
		t.Fatalf("login: %v", res)
	}

	// The old user key comes back (as in TestReactivateOldKeysAfterReset).
	oldPass, _ := account.KeyPassphrase([]byte("correct horse"), oldSalt)
	oldUserKey, err := crypto.NewKeyFromArmored(oldUser["PrivateKey"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if oldUserKey, err = oldUserKey.Unlock(oldPass); err != nil {
		t.Fatal(err)
	}
	newSalt, _ := base64.StdEncoding.DecodeString(body["KeySalt"].(string))
	newPass, _ := account.KeyPassphrase([]byte("new password"), newSalt)
	relocked, err := oldUserKey.Lock(newPass)
	if err != nil {
		t.Fatal(err)
	}
	arm, _ := relocked.Armor()
	newUserKey, err := c.unlockUserKey("new password")
	if err != nil {
		t.Fatal(err)
	}
	kr, _ := crypto.NewKeyRing(newUserKey)
	if err := kr.AddKey(oldUserKey); err != nil {
		t.Fatal(err)
	}
	addr = c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)
	unlocked := unlockedAddressKeys(t, c, kr, d.addrID)
	var entries []sklEntry
	for _, k := range addr["Keys"].([]any) {
		kj := k.(J)
		primary := int(kj["Primary"].(float64))
		entries = append(entries, sklEntry{kj["PublicKey"].(string), primary, 3})
		if primary == 1 {
			d.newKeyID, d.newKey = kj["ID"].(string), unlocked[kj["ID"].(string)]
		}
	}
	d.oldKey = unlocked[oldAddrKey["ID"].(string)]
	skl := signedKeyListOf(t, entries, v3Key(t, d.newKey))
	c.ok("PUT", "/core/v4/users/unlock", c.proof("new password"))
	c.ok("PUT", "/core/v4/keys/user/"+oldUser["ID"].(string), J{"PrivateKey": arm,
		"AddressKeyFingerprints": []string{oldPub.GetFingerprint()}, "SignedKeyLists": J{d.addrID: skl}})

	// Drive makes a new main volume, as the web app does.
	d.newVol, d.newRoot = c.bootstrap()
	return d
}

// restoreBody is what the web app sends to restore alice's locked main
// volume: the old root folder's passphrase re-encrypted for the new root,
// and the device share's session key encrypted to the new address key.
func (d *lockedDrive) restoreBody(t *testing.T) J {
	t.Helper()
	devShare := d.c.ok("GET", "/drive/shares/"+d.device["ShareID"].(string), nil)
	sk := lvSessionKey(t, devShare["Passphrase"].(string), d.oldKey)
	newKR, _ := crypto.NewKeyRing(d.newKey)
	kp, err := newKR.EncryptSessionKey(sk)
	if err != nil {
		t.Fatal(err)
	}
	return J{
		"SignatureAddress": "alice@example.test",
		"AddressKeyID":     d.newKeyID,
		"MainShares": []J{{
			"LockedShareID":           d.oldShare,
			"Name":                    lvEncrypt(t, d.newKey, "Restored files"),
			"Hash":                    "hash:restored",
			"NodePassphrase":          lvEncrypt(t, d.newKey, "root passphrase"),
			"NodePassphraseSignature": lvSign(t, d.newKey, "root passphrase"),
		}},
		"Devices": []J{{
			"LockedShareID":       d.device["ShareID"],
			"ShareKeyPacket":      base64.StdEncoding.EncodeToString(kp),
			"PassphraseSignature": lvSign(t, d.newKey, "device secret"),
		}},
	}
}

func lvShareIDs(c *client, path string) []string {
	var out []string
	for _, s := range c.ok("GET", path, nil)["Shares"].([]any) {
		out = append(out, s.(J)["ShareID"].(string))
	}
	return out
}

// TestLockedVolumeListing covers what the web app reads to find and open a
// locked volume: GET drive/shares?ShowAll=1 lists its shares after the new
// ones with Locked, GET drive/shares/{id} gives the key packets and the root
// folder's passphrase, GET drive/volumes/{id} the State 3.
func TestLockedVolumeListing(t *testing.T) {
	d := newLockedDrive(t)
	c := d.c
	newShare := c.ok("GET", "/drive/volumes/"+d.newVol, nil)["Volume"].(J)["Share"].(J)["ShareID"].(string)

	// Without ShowAll (other clients), and in the volume list, only the
	// new volume: it is the main one.
	if got := lvShareIDs(c, "/drive/shares"); !same(got, newShare) {
		t.Fatalf("shares: %v", got)
	}
	if vols := c.ok("GET", "/drive/volumes", nil)["Volumes"].([]any); len(vols) != 1 || vols[0].(J)["ID"] != d.newVol {
		t.Fatalf("volumes: %v", vols)
	}
	if devs := c.ok("GET", "/drive/devices", nil)["Devices"].([]any); len(devs) != 0 {
		t.Fatalf("locked device listed: %v", devs)
	}
	all := lvShareIDs(c, "/drive/shares?ShowAll=1")
	if len(all) != 4 || all[0] != newShare || !lvHas(all, d.oldShare) || !lvHas(all, d.device["ShareID"].(string)) || !lvHas(all, d.photoShare) {
		t.Fatalf("ShowAll shares: %v", all)
	}
	if got := lvShareIDs(c, "/drive/shares?ShowAll=1&ShareType=1"); !same(got, newShare, d.oldShare) {
		t.Fatalf("main shares: %v", got)
	}

	// The new share is not locked; the old ones are, and open with the old key.
	if sh := c.ok("GET", "/drive/shares/"+newShare, nil); sh["Locked"] != false || len(sh["PossibleKeyPackets"].([]any)) != 0 || sh["RootLinkRecoveryPassphrase"] != nil {
		t.Fatalf("new share: %v", sh)
	}
	for id, secret := range map[string]string{d.oldShare: "share secret", d.device["ShareID"].(string): "device secret", d.photoShare: "photo secret"} {
		sh := c.ok("GET", "/drive/shares/"+id, nil)
		if sh["Locked"] != true || sh["State"] != 1.0 {
			t.Fatalf("locked share: %v", sh)
		}
		kps := sh["PossibleKeyPackets"].([]any)
		if len(kps) != 1 {
			t.Fatalf("PossibleKeyPackets: %v", kps)
		}
		kp, _ := base64.StdEncoding.DecodeString(kps[0].(J)["KeyPacket"].(string))
		kr, _ := crypto.NewKeyRing(d.oldKey)
		sk, err := kr.DecryptSessionKey(kp)
		if err != nil {
			t.Fatalf("old key opens the key packet: %v", err)
		}
		msg, _ := crypto.NewPGPMessageFromArmored(sh["Passphrase"].(string))
		split, _ := msg.SplitMessage()
		plain, err := sk.Decrypt(split.GetBinaryDataPacket())
		if err != nil || plain.GetString() != secret {
			t.Fatalf("share passphrase: %v %v", plain, err)
		}
	}
	if sh := c.ok("GET", "/drive/shares/"+d.oldShare, nil); sh["RootLinkRecoveryPassphrase"] != d.oldRootPass {
		t.Fatalf("RootLinkRecoveryPassphrase: %v", sh["RootLinkRecoveryPassphrase"])
	}
	if v := c.ok("GET", "/drive/volumes/"+d.oldVol, nil)["Volume"].(J); v["State"] != 3.0 || v["Type"] != 1.0 {
		t.Fatalf("locked volume: %v", v)
	}
	if v := c.ok("GET", "/drive/volumes/"+d.photoVol, nil)["Volume"].(J); v["State"] != 3.0 || v["Type"] != 2.0 {
		t.Fatalf("locked photos volume: %v", v)
	}
	// Nobody else sees any of it.
	cdExpectErr(d.bob, 422, 2501, "GET", "/drive/volumes/"+d.oldVol, nil)
	if got := lvShareIDs(d.bob, "/drive/shares?ShowAll=1"); len(got) != 0 {
		t.Fatalf("bob's shares: %v", got)
	}
}

// TestContractLockedVolumeRestore covers PUT /drive/volumes/{volumeID}/restore.
func TestContractLockedVolumeRestore(t *testing.T) {
	d := newLockedDrive(t)
	c := d.c
	body := d.restoreBody(t)
	path := "/drive/volumes/" + d.oldVol + "/restore"
	with := func(change func(J)) J {
		b := J{}
		for k, v := range body {
			b[k] = v
		}
		b["MainShares"] = []J{merge(J{}, body["MainShares"].([]J)[0])}
		b["Devices"] = []J{merge(J{}, body["Devices"].([]J)[0])}
		change(b)
		return b
	}

	// Not without the password.
	c.ok("PUT", "/core/v4/users/lock", nil)
	cdExpectErr(c, 403, 9101, "PUT", path, body)
	c.ok("PUT", "/core/v4/users/unlock", c.proof("new password"))
	d.bob.ok("PUT", "/core/v4/users/unlock", d.bob.proof("password bob"))
	// Refusals: no session, someone else, an unlocked or unknown volume.
	cdExpectErr(&client{t: t, base: c.base}, 401, 401, "PUT", path, body)
	cdExpectErr(d.bob, 422, 2501, "PUT", path, body)
	bv, _ := d.bob.bootstrap()
	cdExpectErr(d.bob, 422, 2000, "PUT", "/drive/volumes/"+bv+"/restore", body)
	cdExpectErr(c, 422, 2000, "PUT", "/drive/volumes/"+d.newVol+"/restore", body)
	cdExpectErr(c, 422, 2501, "PUT", "/drive/volumes/no-such-volume/restore", body)
	// Bad input.
	cdExpectErr(c, 422, 2001, "PUT", path, J{"SignatureAddress": "alice@example.test", "AddressKeyID": d.newKeyID})
	cdExpectErr(c, 422, 2001, "PUT", path, with(func(b J) { b["MainShares"].([]J)[0]["Name"] = "not a message" }))
	// Only the caller's own active address key, of the signature address.
	bobKey := d.bob.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["Keys"].([]any)[0].(J)["ID"]
	cdExpectErr(c, 422, 2001, "PUT", path, with(func(b J) { b["AddressKeyID"] = bobKey }))
	cdExpectErr(c, 422, 2001, "PUT", path, with(func(b J) { b["SignatureAddress"] = "bob@example.test" }))
	// Signatures and key packets must be the address key's.
	cdExpectErr(c, 422, 2001, "PUT", path, with(func(b J) {
		b["MainShares"].([]J)[0]["NodePassphraseSignature"] = lvSign(t, d.oldKey, "root passphrase")
	}))
	cdExpectErr(c, 422, 2001, "PUT", path, with(func(b J) {
		oldKR, _ := crypto.NewKeyRing(d.oldKey)
		kp, _ := oldKR.EncryptSessionKey(&crypto.SessionKey{Key: make([]byte, 32), Algo: "aes256"})
		b["Devices"].([]J)[0]["ShareKeyPacket"] = base64.StdEncoding.EncodeToString(kp)
	}))
	cdExpectErr(c, 422, 2001, "PUT", path, with(func(b J) { b["Devices"].([]J)[0]["ShareKeyPacket"] = "bm90IGEgcGFja2V0" }))
	// Every main and device share at once, each from this volume.
	cdExpectErr(c, 422, 2000, "PUT", path, with(func(b J) { delete(b, "Devices") }))
	cdExpectErr(c, 422, 2501, "PUT", path, with(func(b J) { b["Devices"].([]J)[0]["LockedShareID"] = d.oldShare }))
	cdExpectErr(c, 422, 2501, "PUT", path, with(func(b J) { b["Devices"].([]J)[0]["LockedShareID"] = d.photoShare }))
	// The name must be free in the new root.
	c.folder(d.newVol, d.newRoot, "restored")
	cdExpectErr(c, 422, 2500, "PUT", path, body)
	cdExpectErr(c, 422, 2001, "PUT", "/api"+path, with(func(b J) { b["MainShares"].([]J)[0]["Hash"] = "" }))

	// Nothing moved.
	var n int
	if err := d.st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM links WHERE volume_id=?`, d.oldVol).Scan(&n); err != nil || n != 4 {
		t.Fatalf("old volume's links: %d %v", n, err)
	}

	ok := with(func(b J) { b["MainShares"].([]J)[0]["Hash"] = "hash:restored-2" })
	c.ok("PUT", path, ok)

	// The old root is a folder in the new root, with everything in it.
	if kids := c.children(d.newVol, d.newRoot); !lvHas[any](kids, d.oldRoot) {
		t.Fatalf("new root: %v", kids)
	}
	l := c.links(d.newVol, d.oldRoot)[0].(J)["Link"].(J)
	if l["ParentLinkID"] != d.newRoot || l["NameHash"] != "hash:restored-2" || l["SignatureEmail"] != "alice@example.test" {
		t.Fatalf("restored folder: %v", l)
	}
	if kids := c.children(d.newVol, d.docs); !lvHas[any](kids, d.file) {
		t.Fatalf("docs: %v", kids)
	}
	// The file's content is still there.
	if v := c.ok("GET", "/drive/volumes/"+d.newVol, nil)["Volume"].(J); v["UsedSpace"].(float64) <= 0 {
		t.Fatalf("used space: %v", v)
	}
	// The device is back, opened by the new address key.
	devs := c.ok("GET", "/drive/devices", nil)["Devices"].([]any)
	if len(devs) != 1 || devs[0].(J)["Device"].(J)["VolumeID"] != d.newVol {
		t.Fatalf("devices: %v", devs)
	}
	dev := c.ok("GET", "/drive/shares/"+d.device["ShareID"].(string), nil)
	if dev["Locked"] != false || dev["VolumeID"] != d.newVol || dev["AddressKeyID"] != d.newKeyID ||
		lvDecrypt(t, dev["Passphrase"].(string), d.newKey) != "device secret" {
		t.Fatalf("device share: %v", dev)
	}
	// The locked volume and its main share are gone; the photos volume is
	// still locked.
	cdExpectErr(c, 422, 2501, "GET", "/drive/volumes/"+d.oldVol, nil)
	cdExpectErr(c, 422, 2501, "PUT", path, ok)
	if got := lvShareIDs(c, "/drive/shares?ShowAll=1"); lvHas(got, d.oldShare) || !lvHas(got, d.photoShare) {
		t.Fatalf("shares after the restore: %v", got)
	}
	if err := d.st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM volumes WHERE id=?`, d.oldVol).Scan(&n); err != nil || n != 0 {
		t.Fatalf("old volume: %d %v", n, err)
	}
	if err := d.st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM audit_events WHERE action='drive.locked_volume_restore'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("audit: %d %v", n, err)
	}

	// The photos volume: its share becomes a restored share of the new
	// photos volume, from which the app moves the photos.
	newPV, _ := c.photoVolume()
	photoPath := "/drive/volumes/" + d.photoVol + "/restore"
	ps := c.ok("GET", "/drive/shares/"+d.photoShare, nil)
	newKR, _ := crypto.NewKeyRing(d.newKey)
	kp, _ := newKR.EncryptSessionKey(lvSessionKey(t, ps["Passphrase"].(string), d.oldKey))
	photoBody := J{"SignatureAddress": "alice@example.test", "AddressKeyID": d.newKeyID, "PhotoShares": []J{{
		"LockedShareID": d.photoShare, "ShareKeyPacket": base64.StdEncoding.EncodeToString(kp), "PassphraseSignature": lvSign(t, d.newKey, "photo secret"),
	}}}
	cdExpectErr(c, 422, 2501, "PUT", photoPath, merge(photoBody, J{"MainShares": body["MainShares"]}))
	c.ok("PUT", photoPath, photoBody)
	ps = c.ok("GET", "/drive/shares/"+d.photoShare, nil)
	if ps["Locked"] != false || ps["State"] != 3.0 || ps["VolumeID"] != newPV || lvDecrypt(t, ps["Passphrase"].(string), d.newKey) != "photo secret" {
		t.Fatalf("restored photo share: %v", ps)
	}
	if ls := c.photoLinks(newPV, d.photo); ls[d.photo] == nil {
		t.Fatalf("photo not in the new photos volume: %v", ls)
	}
	// The new main and photo shares, the device, the restored photo share.
	if got := lvShareIDs(c, "/drive/shares?ShowAll=1"); len(got) != 4 || !lvHas(got, d.photoShare) {
		t.Fatalf("shares: %v", got)
	}
}

// TestContractLockedVolumeDelete covers PUT /drive/volumes/{volumeID}/delete_locked.
func TestContractLockedVolumeDelete(t *testing.T) {
	d := newLockedDrive(t)
	c := d.c
	path := "/drive/volumes/" + d.oldVol + "/delete_locked"
	c.ok("PUT", "/core/v4/users/lock", nil)
	cdExpectErr(c, 403, 9101, "PUT", path, nil)
	c.ok("PUT", "/core/v4/users/unlock", c.proof("new password"))
	cdExpectErr(&client{t: t, base: c.base}, 401, 401, "PUT", path, nil)
	cdExpectErr(d.bob, 422, 2501, "PUT", path, nil)
	cdExpectErr(c, 422, 2000, "PUT", "/drive/volumes/"+d.newVol+"/delete_locked", nil)
	cdExpectErr(c, 422, 2501, "PUT", "/drive/volumes/no-such-volume/delete_locked", nil)
	// A member of a share in the volume may not either.
	c.shareWith(d.oldVol, d.docs, d.bob, "bob@example.test", 22)
	cdExpectErr(d.bob, 422, 2011, "PUT", path, nil)

	c.ok("PUT", path, nil)
	cdExpectErr(c, 422, 2501, "GET", "/drive/volumes/"+d.oldVol, nil)
	cdExpectErr(c, 422, 2501, "PUT", path, nil)
	q := d.st.SystemQ("test")
	for _, check := range []string{
		`SELECT COUNT(*) FROM volumes WHERE id=?`, `SELECT COUNT(*) FROM links WHERE volume_id=?`,
		`SELECT COUNT(*) FROM shares WHERE volume_id=?`, `SELECT COUNT(*) FROM revisions WHERE volume_id=?`,
		`SELECT COUNT(*) FROM blocks WHERE volume_id=?`, `SELECT COUNT(*) FROM devices WHERE volume_id=?`,
		`SELECT COUNT(*) FROM members WHERE share_id IN (SELECT id FROM shares WHERE volume_id=?)`,
	} {
		var n int
		if err := q.QueryRow(check, d.oldVol).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%s: %d %v", check, n, err)
		}
	}
	// The new volume and the locked photos volume stay.
	c.ok("GET", "/drive/volumes/"+d.newVol, nil)
	if got := lvShareIDs(c, "/drive/shares?ShowAll=1"); len(got) != 2 || !lvHas(got, d.photoShare) {
		t.Fatalf("shares: %v", got)
	}
	c.ok("PUT", "/drive/volumes/"+d.photoVol+"/delete_locked", nil)
	var n int
	if err := q.QueryRow(`SELECT COUNT(*) FROM photos WHERE volume_id=?`, d.photoVol).Scan(&n); err != nil || n != 0 {
		t.Fatalf("photos: %d %v", n, err)
	}
	if err := q.QueryRow(`SELECT COUNT(*) FROM audit_events WHERE action='drive.locked_volume_delete'`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("audit: %d %v", n, err)
	}
}

func lvHas[T comparable](list []T, id T) bool {
	for _, x := range list {
		if x == id {
			return true
		}
	}
	return false
}
