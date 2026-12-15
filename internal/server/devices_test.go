package server_test

import (
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
)

func deviceBody(c *client, typ int) J {
	addr := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)
	return J{
		"Device": J{"Type": typ, "SyncState": 0},
		"Share": J{
			"AddressID": addr["ID"], "AddressKeyID": addr["Keys"].([]any)[0].(J)["ID"],
			"Key": "dev-share-key", "Passphrase": "dev-share-pass", "PassphraseSignature": "dev-share-sig",
		},
		"Link": J{
			"Name": "enc:laptop", "NodeKey": "dev-root-key", "NodePassphrase": "dev-root-pass",
			"NodePassphraseSignature": "dev-root-sig", "NodeHashKey": "dev-root-hashkey",
		},
	}
}

// expectErr checks that a call is refused with the given API code.
func (c *client) expectErr(method, path string, body any, code float64) {
	c.t.Helper()
	if status, res := c.call(method, path, body); status != 422 || res["Code"] != code {
		c.t.Fatalf("%s %s: want 422 with code %v, got %d %v", method, path, code, status, res)
	}
}

func TestDevices(t *testing.T) {
	c, st := newServer(t)
	for _, name := range []string{"alice", "bob"} {
		if _, err := account.Create(st, account.Params{Name: name, Email: name + "@example.test", Password: []byte("correct horse"), MaxSpace: 64 << 20}); err != nil {
			t.Fatal(err)
		}
	}
	if status, res := c.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	if status, _ := (&client{t: t, base: c.base}).call("GET", "/drive/devices", nil); status != 401 {
		t.Fatalf("unauthenticated list: status %d", status)
	}

	// A device needs a volume to live in.
	c.expectErr("POST", "/drive/devices", deviceBody(c, 1), 2501)
	v, root := c.bootstrap()
	for _, path := range []string{"/drive/devices", "/drive/v2/devices"} {
		if devs := c.ok("GET", path, nil)["Devices"].([]any); len(devs) != 0 {
			t.Fatalf("%s before creation: %v", path, devs)
		}
	}

	// POST /drive/devices: validation.
	bad := deviceBody(c, 4)
	c.expectErr("POST", "/drive/devices", bad, 2001)
	bad = deviceBody(c, 1)
	bad["Device"].(J)["SyncState"] = 2
	c.expectErr("POST", "/drive/devices", bad, 2001)
	bad = deviceBody(c, 1)
	bad["Share"].(J)["AddressID"] = "someone-else"
	c.expectErr("POST", "/drive/devices", bad, 2001)
	bad = deviceBody(c, 1)
	bad["Share"].(J)["AddressKeyID"] = "not-the-primary-key"
	c.expectErr("POST", "/drive/devices", bad, 2001)
	bad = deviceBody(c, 1)
	delete(bad["Link"].(J), "NodeHashKey")
	c.expectErr("POST", "/drive/devices", bad, 2001)
	bad = deviceBody(c, 1)
	bad["Device"].(J)["VolumeID"] = "another-volume"
	c.expectErr("POST", "/drive/devices", bad, 2501)

	// POST /drive/devices: success. The deprecated VolumeID may name the main volume.
	body := deviceBody(c, 1)
	body["Device"].(J)["VolumeID"] = v
	created := c.ok("POST", "/drive/devices", body)["Device"].(J)
	devID, shareID, linkID := created["DeviceID"].(string), created["ShareID"].(string), created["LinkID"].(string)
	if devID == "" || shareID == "" || linkID == "" || linkID == root {
		t.Fatalf("create: %v", created)
	}
	old := deviceBody(c, 3)
	old["Share"].(J)["Name"] = "old-style-name"
	old["Device"].(J)["SyncState"] = 1
	oldID := c.ok("POST", "/drive/devices", old)["Device"].(J)["DeviceID"].(string)

	// GET /drive/devices: newest first, with the share of each device.
	devs := c.ok("GET", "/drive/devices", nil)["Devices"].([]any)
	if len(devs) != 2 {
		t.Fatalf("list: %v", devs)
	}
	first, second := devs[0].(J), devs[1].(J)
	if d, s := first["Device"].(J), first["Share"].(J); d["DeviceID"] != oldID || d["Type"] != 3.0 || d["SyncState"] != 1.0 || s["Name"] != "old-style-name" {
		t.Fatalf("list, newest device: %v", first)
	}
	d, s := second["Device"].(J), second["Share"].(J)
	if d["DeviceID"] != devID || d["VolumeID"] != v || d["Type"] != 1.0 || d["SyncState"] != 0.0 || d["LastSyncTime"] != nil ||
		d["CreateTime"].(float64) <= 0 || d["ModifyTime"] != d["CreateTime"] || d["CreationTime"] != d["CreateTime"] ||
		s["ShareID"] != shareID || s["LinkID"] != linkID || s["Name"] != "" {
		t.Fatalf("list, first device: %v", second)
	}

	// GET /drive/v2/devices: the same devices in the flatter shape.
	devs2 := c.ok("GET", "/drive/v2/devices", nil)["Devices"].([]any)
	if len(devs2) != 2 {
		t.Fatalf("v2 list: %v", devs2)
	}
	if e := devs2[1].(J); e["ShareID"] != shareID || e["LinkID"] != linkID || e["Device"].(J)["DeviceID"] != devID ||
		e["Device"].(J)["Type"] != 1.0 || e["Device"].(J)["CreateTime"] != d["CreateTime"] || e["Device"].(J)["ModifyTime"] != d["ModifyTime"] {
		t.Fatalf("v2 list: %v", e)
	}

	// The device has its own share and root folder in the main volume.
	if sh := c.ok("GET", "/drive/shares/"+shareID, nil); sh["Type"] != 3.0 || sh["VolumeID"] != v || sh["LinkID"] != linkID ||
		sh["Key"] != "dev-share-key" || sh["Passphrase"] != "dev-share-pass" || sh["PassphraseSignature"] != "dev-share-sig" {
		t.Fatalf("device share: %v", sh)
	}
	rootLink := c.links(v, linkID)[0].(J)
	if l := rootLink["Link"].(J); l["ParentLinkID"] != nil || l["Type"] != 1.0 || l["State"] != 1.0 || l["Name"] != "enc:laptop" ||
		l["NodeKey"] != "dev-root-key" || rootLink["Folder"].(J)["NodeHashKey"] != "dev-root-hashkey" {
		t.Fatalf("device root: %v", rootLink)
	}
	if my := c.ok("GET", "/drive/v2/shares/my-files", nil); my["Link"].(J)["Link"].(J)["LinkID"] != root {
		t.Fatalf("my-files changed after device creation: %v", my)
	}

	// Files sync into the device root like into any folder, and a client
	// renames a device by renaming its root folder.
	sub := c.folder(v, linkID, "Documents")
	if kids := c.children(v, linkID); len(kids) != 1 || kids[0] != sub {
		t.Fatalf("device children: %v", kids)
	}
	if kids := c.children(v, root); len(kids) != 0 {
		t.Fatalf("device folder leaked into my files: %v", kids)
	}
	c.ok("PUT", "/drive/v2/volumes/"+v+"/links/"+linkID+"/rename", J{"Name": "enc:desktop", "NameSignatureEmail": "alice@example.test"})
	if l := c.links(v, linkID)[0].(J)["Link"].(J); l["Name"] != "enc:desktop" {
		t.Fatalf("renamed device root: %v", l)
	}
	res := c.ok("POST", "/drive/v2/volumes/"+v+"/trash_multiple", J{"LinkIDs": []string{linkID}})
	if r := res["Responses"].([]any)[0].(J)["Response"].(J); r["Code"] == 1000.0 {
		t.Fatal("a device root was trashed")
	}

	// PUT /drive/devices/{deviceID}.
	get := func(id string) (J, J) {
		t.Helper()
		for _, e := range c.ok("GET", "/drive/devices", nil)["Devices"].([]any) {
			if e.(J)["Device"].(J)["DeviceID"] == id {
				return e.(J)["Device"].(J), e.(J)["Share"].(J)
			}
		}
		t.Fatalf("device %s is not listed", id)
		return nil, nil
	}
	c.ok("PUT", "/drive/devices/"+devID, J{"Device": J{"SyncState": 1, "LastSyncTime": 1700000000}})
	if d, _ := get(devID); d["SyncState"] != 1.0 || d["LastSyncTime"] != 1700000000.0 {
		t.Fatalf("after sync update: %v", d)
	}
	c.ok("PUT", "/drive/devices/"+devID, J{"Device": J{"SyncState": 0}})
	if d, _ := get(devID); d["SyncState"] != 0.0 || d["LastSyncTime"] != 1700000000.0 {
		t.Fatalf("a partial update changed other fields: %v", d)
	}
	// What the web client sends to drop an old-style name.
	c.ok("PUT", "/drive/devices/"+oldID, J{"Share": J{"Name": ""}})
	if d, s := get(oldID); s["Name"] != "" || d["SyncState"] != 1.0 {
		t.Fatalf("after clearing the name: %v %v", d, s)
	}
	c.ok("PUT", "/drive/devices/"+oldID, nil)
	c.ok("PUT", "/drive/devices/"+oldID, J{"Device": nil, "Share": nil})
	c.expectErr("PUT", "/drive/devices/"+devID, J{"Device": J{"SyncState": 5}}, 2001)
	c.expectErr("PUT", "/drive/devices/"+devID, J{"Device": J{"LastSyncTime": -1}}, 2001)
	c.expectErr("PUT", "/drive/devices/missing", J{"Device": J{"SyncState": 1}}, 2501)

	// Another user sees and reaches none of it.
	bob := &client{t: t, base: c.base}
	if status, res := bob.login("bob", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	bob.bootstrap()
	for _, path := range []string{"/drive/devices", "/drive/v2/devices"} {
		if devs := bob.ok("GET", path, nil)["Devices"].([]any); len(devs) != 0 {
			t.Fatalf("bob sees alice's devices at %s: %v", path, devs)
		}
	}
	bob.expectErr("PUT", "/drive/devices/"+devID, J{"Device": J{"SyncState": 1}}, 2501)
	bob.expectErr("DELETE", "/drive/devices/"+devID, nil, 2501)
	bob.expectErr("GET", "/drive/shares/"+shareID, nil, 2501)
	if d, _ := get(devID); d["SyncState"] != 0.0 {
		t.Fatalf("bob changed alice's device: %v", d)
	}

	// DELETE /drive/devices/{deviceID} removes the device with its share and files.
	last := c.ok("GET", "/drive/volumes/"+v+"/events/latest", nil)["EventID"].(string)
	c.ok("DELETE", "/drive/devices/"+devID, nil)
	c.expectErr("DELETE", "/drive/devices/"+devID, nil, 2501)
	c.expectErr("PUT", "/drive/devices/"+devID, J{}, 2501)
	c.expectErr("GET", "/drive/shares/"+shareID, nil, 2501)
	if devs := c.ok("GET", "/drive/devices", nil)["Devices"].([]any); len(devs) != 1 || devs[0].(J)["Device"].(J)["DeviceID"] != oldID {
		t.Fatalf("list after delete: %v", devs)
	}
	if devs := c.ok("GET", "/drive/v2/devices", nil)["Devices"].([]any); len(devs) != 1 {
		t.Fatalf("v2 list after delete: %v", devs)
	}
	for _, id := range []string{linkID, sub} {
		var n int
		if err := st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM links WHERE id=?`, id).Scan(&n); err != nil || n != 0 {
			t.Fatalf("link %s survived the device: %d %v", id, n, err)
		}
	}
	evs := c.ok("GET", "/drive/v2/volumes/"+v+"/events/"+last, nil)["Events"].([]any)
	if len(evs) != 1 || evs[0].(J)["Link"].(J)["LinkID"] != linkID {
		t.Fatalf("events after device delete: %v", evs)
	}
	if my := c.ok("GET", "/drive/v2/shares/my-files", nil); my["Link"].(J)["Link"].(J)["LinkID"] != root {
		t.Fatalf("my-files after device delete: %v", my)
	}
}
