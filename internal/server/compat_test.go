package server_test

import (
	"crypto/rand"
	"encoding/base64"
	"regexp"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// TestCompatAccountPaths drives the unversioned account paths of the Apple
// apps through sign-up, key setup and a password change, and the small
// platform-only account routes.
func TestCompatAccountPaths(t *testing.T) {
	c, _ := newServerCfg(t, server.Config{AllowSignup: true, Domain: "drive.test"})
	guest := c.ok("POST", "/auth/v4/sessions", nil)
	g := c.as(guest["UID"].(string), guest["AccessToken"].(string))

	if m := g.ok("GET", "/auth/modulus", nil); m["Modulus"] == "" || m["ModulusID"] == "" {
		t.Fatalf("modulus: %v", m)
	}
	g.ok("GET", "/users/available?Name=bob", nil)
	g.ok("POST", "/users/code", J{"Type": "email", "Destination": J{"Address": "dave@mail.test"}})
	g.ok("PUT", "/users/check", J{"Token": "dave@mail.test:123456", "TokenType": "email", "Type": 2})
	g.ok("POST", "/v4/users", J{"Username": "bob", "Type": 1, "Auth": verifierFor(t, c, "first password")})
	g.refused("GET", "/users/available?Name=bob", nil, 409, 12106)
	g.ok("GET", "/users/availableExternal?Name=dave@mail.test", nil)
	g.ok("POST", "/users/external", J{"Email": "dave@mail.test", "Type": 1, "Auth": verifierFor(t, c, "dave password")})
	g.refused("PUT", "/users/check", J{"Token": "dave@mail.test:123456", "TokenType": "email", "Type": 2}, 422, 2500)

	if status, res := c.login("bob", "first password"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	addr := c.ok("POST", "/core/v4/addresses/setup", J{"Domain": "drive.test", "DisplayName": "Bob"})["Address"].(J)
	keys, userKR := clientKeys(t, "first password", addr["ID"].(string), "bob@drive.test")
	c.ok("POST", "/keys/setup", keys)
	user := c.ok("GET", "/users", nil)["User"].(J)
	if user["Name"] != "bob" || len(user["Keys"].([]any)) != 1 {
		t.Fatalf("user: %v", user)
	}
	if a := c.ok("GET", "/addresses", nil)["Addresses"].([]any); len(a) != 1 || a[0].(J)["Email"] != "bob@drive.test" {
		t.Fatalf("addresses: %v", a)
	}
	if s := c.ok("GET", "/keys/salts", nil)["KeySalts"].([]any); len(s) != 1 {
		t.Fatalf("salts: %v", s)
	}
	if k := c.ok("POST", "/keys/address", addressKey(t, userKR, addr["ID"].(string), "bob@drive.test", 1))["Key"].(J); k["Primary"] != float64(1) {
		t.Fatalf("address key: %v", k)
	}

	// Key password change, then login password change, each proven inline.
	userKeyID := user["Keys"].([]any)[0].(J)["ID"].(string)
	newSalt := make([]byte, 16)
	rand.Read(newSalt)
	newPass, _ := account.KeyPassphrase([]byte("second password"), newSalt)
	unlocked, _ := c.unlockUserKey("first password")
	relocked, _ := unlocked.Lock(newPass)
	relockedArm, _ := relocked.Armor()
	c.ok("PUT", "/keys/private", merge(J{
		"KeySalt": base64.StdEncoding.EncodeToString(newSalt), "UserKeys": []J{{"ID": userKeyID, "PrivateKey": relockedArm}},
		"Auth": verifierFor(t, c, "second password"),
	}, c.proof("first password")))
	c.refused("PUT", "/settings/password", J{"Auth": verifierFor(t, c, "x")}, 403, 9101)
	c.ok("PUT", "/settings/password", merge(J{"Auth": verifierFor(t, c, "third password")}, c.proof("second password")))
	if status, _ := c.login("bob", "third password"); status != 200 {
		t.Fatal("login after the password change on the legacy path")
	}

	// Platform-only account routes.
	if status, _ := c.call("HEAD", "/core/v4/tests/ping", nil); status != 200 {
		t.Fatalf("HEAD ping: %d", status)
	}
	if f := c.ok("GET", "/core/v4/features/RatingIOSDrive", nil)["Feature"].(J); f["Value"] != false {
		t.Fatalf("rating flag: %v", f)
	}
	c.ok("PUT", "/core/v4/features/RatingIOSDrive/value", J{"Value": false})
	if skl := c.ok("GET", "/core/v4/keys/signedkeylist?Email=bob@drive.test&EpochID=1", nil); skl["SignedKeyList"] == nil {
		t.Fatalf("signed key list: %v", skl)
	}
	u1 := c.ok("GET", "/auth/v4/sessions/uuid", nil)["UUID"].(string)
	if !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`).MatchString(u1) {
		t.Fatalf("uuid: %s", u1)
	}
	if u2 := c.ok("GET", "/auth/v4/sessions/uuid", nil)["UUID"]; u2 != u1 {
		t.Fatal("uuid is not stable")
	}
	c.ok("POST", "/core/v4/devices", J{"DeviceToken": "abc", "Environment": 6, "PublicKey": "pk"})
	c.ok("DELETE", "/core/v4/pushes/some-push", nil)
	c.ok("POST", "/data/v1/stats", J{"MeasurementGroup": "g", "Event": "e", "Values": J{}, "Dimensions": J{}})
	c.ok("POST", "/core/v4/reports/tls", J{"Hostname": "x"})
	c.ok("POST", "/core/v4/reports/sentry/api/42/envelope", J{})
}

// TestCompatShareRoutes drives the share-scoped write routes and the batch
// move of the older native clients.
func TestCompatShareRoutes(t *testing.T) {
	c, v, root := setup(t)
	shareID := c.ok("GET", "/drive/v2/shares/my-files", nil)["Share"].(J)["ShareID"].(string)
	sp := "/drive/shares/" + shareID
	start := c.ok("GET", sp+"/events/latest", nil)["EventID"].(string)

	// Create and rename with the older SignatureAddress field.
	a := c.ok("POST", sp+"/folders", J{
		"ParentLinkID": root, "NodeKey": "k", "NodeHashKey": "hk", "NodePassphrase": "p", "NodePassphraseSignature": "s",
		"SignatureAddress": "alice@example.test", "Name": "enc:a", "Hash": "hash:a",
	})["Folder"].(J)["ID"].(string)
	if l := c.links(v, a)[0].(J)["Link"].(J); l["SignatureEmail"] != "alice@example.test" {
		t.Fatalf("created folder: %v", l)
	}
	c.ok("PUT", sp+"/links/"+a+"/rename", J{"Name": "enc:a2", "Hash": "hash:a2", "OriginalHash": "hash:a", "SignatureAddress": "alice@example.test", "MIMEType": "Folder"})
	if l := c.links(v, a)[0].(J)["Link"].(J); l["Name"] != "enc:a2" || l["NameSignatureEmail"] != "alice@example.test" {
		t.Fatalf("renamed folder: %v", l)
	}

	// Per-share events carry whole links.
	ev := c.ok("GET", sp+"/events/"+start, nil)
	events := ev["Events"].([]any)
	if len(events) != 2 || events[0].(J)["Link"].(J)["LinkID"] != a || ev["More"] != float64(0) {
		t.Fatalf("share events: %v", ev)
	}

	// Batch move: two folders move, a folder into itself fails alone.
	b, d, x := c.folder(v, root, "b"), c.folder(v, root, "d"), c.folder(v, root, "x")
	mv := c.ok("PUT", "/drive/volumes/"+v+"/links/move-multiple", J{
		"ParentLinkID": x, "NameSignatureEmail": "alice@example.test",
		"Links": []J{
			{"LinkID": b, "Name": "enc:b", "NodePassphrase": "p2", "Hash": "hash:b", "OriginalHash": "hash:b"},
			{"LinkID": d, "Name": "enc:d", "NodePassphrase": "p2", "Hash": "hash:d", "OriginalHash": "hash:d"},
			{"LinkID": x, "Name": "enc:x", "NodePassphrase": "p2", "Hash": "hash:x", "OriginalHash": "hash:x"},
		},
	})
	res := responses(mv)
	if res[b]["Code"] != float64(1000) || res[d]["Code"] != float64(1000) || res[x]["Code"] == float64(1000) {
		t.Fatalf("move-multiple: %v", mv)
	}
	if got := c.children(v, x); len(got) != 2 {
		t.Fatalf("children after batch move: %v", got)
	}

	// Trash through the share: trash, list, restore, trash, delete, empty.
	c.ok("POST", sp+"/folders/"+x+"/trash_multiple", J{"LinkIDs": []string{b, d}})
	tr := c.ok("GET", sp+"/trash?Page=0&PageSize=50", nil)
	if links := tr["Links"].([]any); len(links) != 2 || links[0].(J)["State"] != float64(2) || tr["Parents"].(J)[x] == nil {
		t.Fatalf("share trash: %v", tr)
	}
	c.ok("PUT", sp+"/trash/restore_multiple", J{"LinkIDs": []string{b}})
	if got := c.children(v, x); len(got) != 1 {
		t.Fatalf("children after restore: %v", got)
	}
	if r := responses(c.ok("POST", sp+"/trash/delete_multiple", J{"LinkIDs": []string{d}}))[d]; r["Code"] != float64(1000) {
		t.Fatalf("delete from trash: %v", r)
	}
	c.ok("POST", sp+"/folders/"+x+"/trash_multiple", J{"LinkIDs": []string{b}})
	c.ok("DELETE", sp+"/trash", nil)
	if tr := c.ok("GET", sp+"/trash", nil)["Links"].([]any); len(tr) != 0 {
		t.Fatalf("trash after emptying: %v", tr)
	}

	// Upload, revise, restore and drop revisions through the share.
	ckp := randBytes(96)
	code := ckp[len(ckp)-32:]
	file := c.ok("POST", sp+"/files", J{"ParentLinkID": root, "Name": "enc:f", "Hash": "hash:f", "MIMEType": "text/plain",
		"NodeKey": "k", "NodePassphrase": "p", "NodePassphraseSignature": "s", "ContentKeyPacket": base64.StdEncoding.EncodeToString(ckp),
		"ContentKeyPacketSignature": "cks", "SignatureAddress": "alice@example.test"})["File"].(J)
	linkID, rev1 := file["ID"].(string), file["RevisionID"].(string)
	if ver := c.ok("GET", sp+"/links/"+linkID+"/revisions/"+rev1+"/verification", nil); ver["VerificationCode"] != base64.StdEncoding.EncodeToString(code) {
		t.Fatalf("verification: %v", ver)
	}
	upload := func(rev string) {
		t.Helper()
		data := randBytes(1000)
		addrID := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"]
		up := c.ok("POST", "/drive/blocks", J{"AddressID": addrID, "VolumeID": v, "LinkID": linkID, "RevisionID": rev,
			"BlockList": []J{{"Index": 1, "EncSignature": "sig", "Verifier": J{"Token": xor32(code, data)}}}})
		l := up["UploadLinks"].([]any)[0].(J)
		if status, body := c.storage("POST", l["BareURL"].(string), l["Token"].(string), data); status != 200 {
			t.Fatalf("block upload: %d %s", status, body)
		}
		c.ok("PUT", sp+"/files/"+linkID+"/revisions/"+rev, J{"ManifestSignature": "m", "SignatureAddress": "alice@example.test", "ChecksumVerified": true})
	}
	upload(rev1)
	rev2 := c.ok("POST", sp+"/files/"+linkID+"/revisions", J{"CurrentRevisionID": rev1})["Revision"].(J)["ID"].(string)
	upload(rev2)
	if revs := c.ok("GET", sp+"/files/"+linkID+"/revisions", nil)["Revisions"].([]any); len(revs) != 2 {
		t.Fatalf("revisions: %v", revs)
	}
	c.ok("POST", sp+"/files/"+linkID+"/revisions/"+rev1+"/restore", nil)
	if f := c.links(v, linkID)[0].(J)["File"].(J)["ActiveRevision"].(J); f["RevisionID"] != rev1 {
		t.Fatalf("active revision after restore: %v", f)
	}
	c.ok("DELETE", sp+"/files/"+linkID+"/revisions/"+rev2, nil)
	if revs := c.ok("GET", sp+"/files/"+linkID+"/revisions", nil)["Revisions"].([]any); len(revs) != 1 {
		t.Fatalf("revisions after delete: %v", revs)
	}

	// A share the caller cannot see is reported as missing.
	if status, _ := c.call("GET", "/drive/shares/no-such-share/trash", nil); status != 422 {
		t.Fatalf("unknown share: %d", status)
	}
}
