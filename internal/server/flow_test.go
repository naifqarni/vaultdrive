package server_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ProtonMail/go-srp"
	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

type J = map[string]any

var recordMu sync.Mutex

type client struct {
	t        testing.TB
	base     string
	uid, tok string
	// xff, when set, is sent as X-Forwarded-For, as a proxy in front would.
	xff string
	// host, when set, is sent as the Host header (custom domains).
	host string
	// locale, when set, is sent as x-pm-locale, the apps' language.
	locale string
	// ver, when set, is sent as x-pm-appversion, and ua as User-Agent.
	ver, ua string
}

// call sends a JSON request and returns the HTTP status and decoded body.
func (c *client) call(method, path string, body any) (int, J) {
	c.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, c.base+path, rd)
	req.Header.Set("Content-Type", "application/json")
	if c.host != "" {
		req.Host = c.host
	}
	if c.xff != "" {
		req.Header.Set("X-Forwarded-For", c.xff)
	}
	if c.locale != "" {
		req.Header.Set("x-pm-locale", c.locale)
	}
	if c.ver != "" {
		req.Header.Set("x-pm-appversion", c.ver)
	}
	if c.ua != "" {
		req.Header.Set("User-Agent", c.ua)
	}
	if c.uid != "" {
		req.Header.Set("x-pm-uid", c.uid)
		req.Header.Set("Authorization", "Bearer "+c.tok)
	}
	if m, ok := body.(J); ok {
		if tok, ok := m["SSOResponseToken"].(string); ok && tok != "" {
			ssoBrowserSend(req, tok) // the browser that signed in at the provider
		}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	out := J{}
	json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// ok is call, failing the test unless the result code is a success code.
func (c *client) ok(method, path string, body any) J {
	c.t.Helper()
	status, out := c.call(method, path, body)
	if code, _ := out["Code"].(float64); status != 200 || (code != 1000 && code != 1001) {
		c.t.Fatalf("%s %s: status %d body %v", method, path, status, out)
	}
	return out
}

func newServer(t testing.TB) (*client, *store.Store) {
	c, st, _ := newServerWith(t, server.Config{})
	return c, st
}

// newServerWith starts a server with cfg, filling in a fresh data directory.
func newServerWith(t testing.TB, cfg server.Config) (*client, *store.Store, *server.Server) {
	dir := t.TempDir()
	st := openTestStore(t, dir)
	// Run every transaction function twice (the first time rolled back) to
	// prove it is safe to retry, as Postgres serialization failures need.
	st.ReplayTx = os.Getenv("VAULTDRIVE_TEST_TX_REPLAY") != ""
	// Every test also checks that the used-space counters kept by triggers
	// (migration 0006) match the blocks, whatever the test did.
	t.Cleanup(func() { checkUsageCounters(t, st) })
	cfg.DataDir = dir
	srv, err := server.New(testConfig(t, cfg), st)
	if err != nil {
		t.Fatal(err)
	}
	if path := os.Getenv("VAULTDRIVE_RECORD_ROUTES"); path != "" {
		srv.OnSuccess = func(pattern string) {
			recordMu.Lock()
			defer recordMu.Unlock()
			f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
			if err == nil {
				f.WriteString(pattern + "\n")
				f.Close()
			}
		}
	}
	var h http.Handler = srv
	if os.Getenv("VAULTDRIVE_TEST_ONE_CONN") != "" {
		// Find handlers that hold a database connection while asking for
		// another (a query inside a rows loop or a transaction): with one
		// connection they block, and the watchdog panics with every
		// goroutine's stack after a few seconds.
		st.DB.SetMaxOpenConns(1)
		h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path := r.Method + " " + r.URL.Path
			timer := time.AfterFunc(5*time.Second, func() { panic("handler holds two database connections: " + path) })
			defer timer.Stop()
			srv.ServeHTTP(w, r)
		})
	}
	hs := httptest.NewServer(h)
	t.Cleanup(hs.Close)
	startOfficeSync(t, srv)
	return &client{t: t, base: hs.URL}, st, srv
}

// startOfficeSync runs the office rooms' listener for the test, and waits
// until it listens.
func startOfficeSync(t testing.TB, srv *server.Server) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { srv.RunOfficeSync(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	for start := time.Now(); !srv.OfficeListening(); time.Sleep(5 * time.Millisecond) {
		if time.Since(start) > 10*time.Second {
			t.Fatal("the office rooms' listener did not start")
		}
	}
}

func checkUsageCounters(t testing.TB, st *store.Store) {
	rows, err := st.SystemQ("test").Query(`SELECT v.id, COALESCE(u.bytes,0),
		(SELECT COALESCE(SUM(size),0) FROM blocks b WHERE b.volume_id=v.id AND b.uploaded=1)
		FROM volumes v LEFT JOIN volume_usage u ON u.volume_id=v.id`)
	if err != nil {
		return // the test closed the database
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var counted, actual int64
		if err := rows.Scan(&id, &counted, &actual); err != nil {
			return
		}
		if counted != actual {
			t.Errorf("volume %s: used-space counter %d, blocks hold %d", id, counted, actual)
		}
	}
	_ = rows.Err() // an error here means the test closed the database
}

func (c *client) login(name, password string) (int, J) {
	c.t.Helper()
	info := c.ok("POST", "/core/v4/auth/info", J{"Username": name, "Intent": "Proton"})
	auth, err := srp.NewAuth(int(info["Version"].(float64)), name, []byte(password), info["Salt"].(string), info["Modulus"].(string), info["ServerEphemeral"].(string))
	if err != nil {
		c.t.Fatal(err)
	}
	proofs, err := auth.GenerateProofs(2048)
	if err != nil {
		c.t.Fatal(err)
	}
	status, res := c.call("POST", "/core/v4/auth", J{
		"Username": name, "SRPSession": info["SRPSession"],
		"ClientEphemeral": base64.StdEncoding.EncodeToString(proofs.ClientEphemeral),
		"ClientProof":     base64.StdEncoding.EncodeToString(proofs.ClientProof),
	})
	if status == 200 {
		if res["ServerProof"] != base64.StdEncoding.EncodeToString(proofs.ExpectedServerProof) {
			c.t.Fatal("server proof mismatch")
		}
		c.uid, c.tok = res["UID"].(string), res["AccessToken"].(string)
	}
	return status, res
}

func TestLoginAndKeys(t *testing.T) {
	c, st := newServer(t)
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	if status, _ := c.login("alice", "wrong password"); status == 200 {
		t.Fatal("login with a wrong password succeeded")
	}
	if status, _ := c.login("nobody", "whatever"); status == 200 {
		t.Fatal("login of an unknown user succeeded")
	}
	if status, _ := c.call("GET", "/core/v4/users", nil); status != 401 {
		t.Fatalf("unauthenticated request: status %d", status)
	}
	status, loginRes := c.login("alice@example.test", "correct horse")
	if status != 200 {
		t.Fatalf("login failed: %v", loginRes)
	}

	// The keys must unlock the way a client unlocks them.
	salts := c.ok("GET", "/core/v4/keys/salts", nil)["KeySalts"].([]any)
	salt, _ := base64.StdEncoding.DecodeString(salts[0].(J)["KeySalt"].(string))
	keyPass, err := account.KeyPassphrase([]byte("correct horse"), salt)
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
	encToken, _ := crypto.NewPGPMessageFromArmored(ak["Token"].(string))
	token, err := userKR.Decrypt(encToken, nil, 0)
	if err != nil {
		t.Fatalf("decrypt address key token: %v", err)
	}
	sig, _ := crypto.NewPGPSignatureFromArmored(ak["Signature"].(string))
	if err := userKR.VerifyDetached(token, sig, 0); err != nil {
		t.Fatalf("verify token signature: %v", err)
	}
	addrKey, _ := crypto.NewKeyFromArmored(ak["PrivateKey"].(string))
	if _, err := addrKey.Unlock(token.GetBinary()); err != nil {
		t.Fatalf("unlock address key: %v", err)
	}
	pub := c.ok("GET", "/core/v4/keys/all?Email=alice@example.test", nil)
	if len(pub["Address"].(J)["Keys"].([]any)) != 1 {
		t.Fatal("public key lookup failed")
	}

	// Refresh rotates the tokens; the old access token stops working.
	old := *c
	if status, _ := c.call("POST", "/auth/v4/refresh", J{"UID": c.uid, "RefreshToken": "wrong"}); status == 200 {
		t.Fatal("refresh with a wrong token succeeded")
	}
	ref := c.ok("POST", "/auth/v4/refresh", J{"UID": c.uid, "RefreshToken": loginRes["RefreshToken"], "GrantType": "refresh_token"})
	c.tok = ref["AccessToken"].(string)
	c.ok("GET", "/core/v4/users", nil)
	if _, err := st.SystemQ("test").Exec(`UPDATE sessions SET rotated_at=rotated_at-3600 WHERE uid=?`, c.uid); err != nil {
		t.Fatal(err)
	}
	if status, _ := old.call("GET", "/core/v4/users", nil); status != 401 {
		t.Fatal("old access token still works after refresh")
	}
	c.ok("GET", "/core/v4/settings", nil)
	c.ok("GET", "/auth/v4/scopes", nil)
	c.ok("GET", "/feature/v2/frontend", nil)
	c.ok("GET", "/core/v4/auth/modulus", nil)
	c.ok("GET", "/core/v5/events/"+c.ok("GET", "/core/v4/events/latest", nil)["EventID"].(string), nil)
	c.ok("DELETE", "/core/v4/auth", nil)
	if status, _ := c.call("GET", "/core/v4/users", nil); status != 401 {
		t.Fatal("session still works after logout")
	}
}

// The server stores client ciphertext without reading it, so the drive tests
// use placeholder strings where a client would send OpenPGP data.
func (c *client) bootstrap() (volumeID, rootID string) {
	c.t.Helper()
	if status, res := c.call("GET", "/drive/v2/shares/my-files", nil); status != 422 || res["Code"].(float64) != 2501 {
		c.t.Fatalf("my-files before volume creation: %d %v", status, res)
	}
	addr := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)
	vol := c.ok("POST", "/drive/volumes", J{
		"AddressID": addr["ID"], "AddressKeyID": addr["Keys"].([]any)[0].(J)["ID"],
		"ShareKey": "share-key", "SharePassphrase": "share-pass", "SharePassphraseSignature": "share-sig",
		"FolderName": "root-name", "FolderKey": "root-key", "FolderPassphrase": "root-pass",
		"FolderPassphraseSignature": "root-sig", "FolderHashKey": "root-hashkey",
	})["Volume"].(J)
	my := c.ok("GET", "/drive/v2/shares/my-files", nil)
	if my["Volume"].(J)["VolumeID"] != vol["ID"] || my["Share"].(J)["Key"] != "share-key" || my["Link"].(J)["Folder"].(J)["NodeHashKey"] != "root-hashkey" {
		c.t.Fatalf("my-files: %v", my)
	}
	return vol["ID"].(string), my["Link"].(J)["Link"].(J)["LinkID"].(string)
}

func (c *client) folder(v, parent, name string) string {
	c.t.Helper()
	return c.ok("POST", "/drive/v2/volumes/"+v+"/folders", J{
		"ParentLinkID": parent, "NodeKey": "k", "NodeHashKey": "hk", "NodePassphrase": "p", "NodePassphraseSignature": "s",
		"SignatureEmail": "alice@example.test", "Name": "enc:" + name, "Hash": "hash:" + name,
	})["Folder"].(J)["ID"].(string)
}

func (c *client) children(v, id string) []any {
	c.t.Helper()
	return c.ok("GET", "/drive/v2/volumes/"+v+"/folders/"+id+"/children", nil)["LinkIDs"].([]any)
}

func (c *client) links(v string, ids ...string) []any {
	c.t.Helper()
	return c.ok("POST", "/drive/v2/volumes/"+v+"/links", J{"LinkIDs": ids})["Links"].([]any)
}

// storage sends or fetches block data with a storage token.
func (c *client) storage(method, url, token string, data []byte) (int, []byte) {
	c.t.Helper()
	var body io.Reader
	ctype := ""
	if data != nil {
		buf := &bytes.Buffer{}
		mw := multipart.NewWriter(buf)
		fw, _ := mw.CreateFormFile("Block", "blob")
		fw.Write(data)
		mw.Close()
		body, ctype = buf, mw.FormDataContentType()
	}
	req, _ := http.NewRequest(method, url, body)
	req.Header.Set("pm-storage-token", token)
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

func xor32(code, block []byte) string {
	out := make([]byte, 32)
	for i := range out {
		out[i] = code[i]
		if i < len(block) {
			out[i] ^= block[i]
		}
	}
	return base64.StdEncoding.EncodeToString(out)
}

func randBytes(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}

func setup(t testing.TB) (*client, string, string) {
	c, st := newServer(t)
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	if status, res := c.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	v, root := c.bootstrap()
	return c, v, root
}

func TestFoldersTrashAndEvents(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v
	start := c.ok("GET", "/drive/volumes/"+v+"/events/latest", nil)["EventID"].(string)

	a, b := c.folder(v, root, "a"), c.folder(v, root, "b")
	if status, res := c.call("POST", vp+"/folders", J{"ParentLinkID": root, "NodeKey": "k", "NodeHashKey": "hk", "NodePassphrase": "p",
		"NodePassphraseSignature": "s", "Name": "enc:a", "Hash": "hash:a"}); status != 422 || res["Code"].(float64) != 2500 ||
		res["Details"].(J)["ConflictLinkID"] != a {
		t.Fatalf("duplicate name: %d %v", status, res)
	}
	if got := c.children(v, root); len(got) != 2 {
		t.Fatalf("children: %v", got)
	}
	hashes := c.ok("POST", vp+"/links/"+root+"/checkAvailableHashes", J{"Hashes": []string{"hash:a", "hash:new"}, "ClientUID": nil})
	if av := hashes["AvailableHashes"].([]any); len(av) != 1 || av[0] != "hash:new" {
		t.Fatalf("available hashes: %v", hashes)
	}

	// Rename needs the current hash; move rejects cycles.
	if status, _ := c.call("PUT", vp+"/links/"+a+"/rename", J{"Name": "enc:a2", "Hash": "hash:a2", "OriginalHash": "stale"}); status != 422 {
		t.Fatal("rename with a stale hash succeeded")
	}
	c.ok("PUT", vp+"/links/"+a+"/rename", J{"Name": "enc:a2", "Hash": "hash:a2", "OriginalHash": "hash:a", "NameSignatureEmail": "alice@example.test"})
	move := J{"ParentLinkID": a, "NodePassphrase": "p2", "Name": "enc:b", "Hash": "hash:b", "OriginalHash": "hash:b"}
	c.ok("PUT", vp+"/links/"+b+"/move", move)
	if status, _ := c.call("PUT", vp+"/links/"+a+"/move", J{"ParentLinkID": b, "NodePassphrase": "p", "Name": "n", "Hash": "h", "OriginalHash": "hash:a2"}); status != 422 {
		t.Fatal("moving a folder into its own child succeeded")
	}
	l := c.links(v, b, "unknown")
	if len(l) != 1 || l[0].(J)["Link"].(J)["ParentLinkID"] != a || l[0].(J)["Link"].(J)["NodePassphrase"] != "p2" {
		t.Fatalf("links after move: %v", l)
	}
	if size := c.ok("GET", "/drive/volumes/"+v+"/folders/"+a+"/calculate-descendents-size", nil); size["DescendentsCount"].(float64) != 1 {
		t.Fatalf("folder size: %v", size)
	}

	// Trash, restore, delete.
	ids := J{"LinkIDs": []string{a}}
	c.ok("POST", vp+"/trash_multiple", ids)
	if len(c.children(v, root)) != 0 {
		t.Fatal("trashed folder is still listed")
	}
	trash := c.ok("GET", "/drive/volumes/"+v+"/trash?Page=0", nil)["Trash"].([]any)
	if len(trash) != 1 || trash[0].(J)["LinkIDs"].([]any)[0] != a {
		t.Fatalf("trash: %v", trash)
	}
	if st := c.links(v, a)[0].(J)["Link"].(J); st["State"].(float64) != 2 || st["TrashTime"] == nil {
		t.Fatalf("trashed link: %v", st)
	}
	c.ok("PUT", vp+"/trash/restore_multiple", ids)
	if len(c.children(v, root)) != 1 {
		t.Fatal("restore failed")
	}
	res := c.ok("POST", vp+"/trash/delete_multiple", ids)
	if res["Responses"].([]any)[0].(J)["Response"].(J)["Code"].(float64) == 1000 {
		t.Fatal("deleting an item that is not in the trash succeeded")
	}
	c.ok("POST", vp+"/trash_multiple", ids)
	c.ok("POST", vp+"/trash/delete_multiple", ids)
	if len(c.links(v, a, b)) != 0 {
		t.Fatal("deleted folder or its child still exists")
	}
	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{c.folder(v, root, "c")}})
	c.ok("DELETE", "/drive/volumes/"+v+"/trash", nil)
	if len(c.ok("GET", "/drive/volumes/"+v+"/trash", nil)["Trash"].([]any)) != 0 {
		t.Fatal("trash is not empty")
	}

	ev := c.ok("GET", vp+"/events/"+start, nil)
	events := ev["Events"].([]any)
	if len(events) < 8 || ev["Refresh"] != false || events[0].(J)["EventType"].(float64) != 1 {
		t.Fatalf("events: %v", ev)
	}
	if again := c.ok("GET", vp+"/events/"+ev["EventID"].(string), nil); len(again["Events"].([]any)) != 0 {
		t.Fatal("events were delivered twice")
	}
	v1 := c.ok("GET", "/drive/volumes/"+v+"/events/"+start, nil)
	if ev1 := v1["Events"].([]any); len(ev1) != len(events) || v1["More"].(float64) != 0 || ev1[0].(J)["Link"].(J)["LinkID"] != a || ev1[0].(J)["EventType"].(float64) != 0 {
		t.Fatalf("v1 events: %v", v1)
	}
	if far := c.ok("GET", vp+"/events/999999", nil); far["Refresh"] != true {
		t.Fatal("unknown event position did not ask for a refresh")
	}

	c.ok("GET", "/drive/volumes", nil)
	c.ok("GET", "/drive/volumes/"+v, nil)
	shares := c.ok("GET", "/drive/shares", nil)["Shares"].([]any)
	if sh := c.ok("GET", "/drive/shares/"+shares[0].(J)["ShareID"].(string), nil); sh["LinkID"] != root || sh["Type"].(float64) != 1 {
		t.Fatalf("share: %v", sh)
	}
}

func TestUploadDownload(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v
	ckp := randBytes(96)
	code := ckp[len(ckp)-32:]
	draft := J{"ParentLinkID": root, "Name": "enc:file", "Hash": "hash:file", "MIMEType": "text/plain", "ClientUID": "client-1",
		"NodeKey": "k", "NodePassphrase": "p", "NodePassphraseSignature": "s", "ContentKeyPacket": base64.StdEncoding.EncodeToString(ckp),
		"ContentKeyPacketSignature": "cks", "SignatureAddress": "alice@example.test"}
	file := c.ok("POST", vp+"/files", draft)["File"].(J)
	linkID, revID := file["ID"].(string), file["RevisionID"].(string)

	// A second draft with the same name conflicts and names the first one.
	if status, res := c.call("POST", vp+"/files", draft); status != 422 || res["Details"].(J)["ConflictDraftRevisionID"] != revID ||
		res["Details"].(J)["ConflictDraftClientUID"] != "client-1" {
		t.Fatalf("draft conflict: %d %v", status, res)
	}
	if len(c.children(v, root)) != 0 {
		t.Fatal("draft is listed as a child")
	}
	ver := c.ok("GET", vp+"/links/"+linkID+"/revisions/"+revID+"/verification", nil)
	if ver["VerificationCode"] != base64.StdEncoding.EncodeToString(code) {
		t.Fatal("verification code mismatch")
	}

	blocks := [][]byte{randBytes(70000), randBytes(1234)}
	thumb := randBytes(500)
	list := []J{}
	for i, b := range blocks {
		list = append(list, J{"Index": i + 1, "EncSignature": "sig", "Verifier": J{"Token": xor32(code, b)}})
	}
	addr := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"]
	up := c.ok("POST", "/drive/blocks", J{"AddressID": addr, "VolumeID": v, "LinkID": linkID, "RevisionID": revID,
		"BlockList": list, "ThumbnailList": []J{{"Type": 1}}})
	links := up["UploadLinks"].([]any)

	commit := J{"ManifestSignature": "manifest", "SignatureAddress": "alice@example.test", "XAttr": "xattr", "ChecksumVerified": true}
	if status, _ := c.call("PUT", vp+"/files/"+linkID+"/revisions/"+revID, commit); status != 422 {
		t.Fatal("commit before the blocks were uploaded succeeded")
	}
	first := links[0].(J)
	if status, _ := c.storage("POST", first["BareURL"].(string), "bad-token", blocks[0]); status != 404 {
		t.Fatal("upload with a bad token succeeded")
	}
	if status, body := c.storage("POST", first["BareURL"].(string), first["Token"].(string), randBytes(100)); status != 422 || !strings.Contains(string(body), "200501") {
		t.Fatalf("upload of a block that fails verification: %d %s", status, body)
	}
	for i, l := range links {
		if status, body := c.storage("POST", l.(J)["BareURL"].(string), l.(J)["Token"].(string), blocks[i]); status != 200 {
			t.Fatalf("upload block %d: %d %s", i+1, status, body)
		}
	}
	// Re-sending a block that already arrived (a retry) must succeed.
	if status, body := c.storage("POST", first["BareURL"].(string), first["Token"].(string), blocks[0]); status != 200 {
		t.Fatalf("re-upload of block 1: %d %s", status, body)
	}
	tl := up["ThumbnailLinks"].([]any)[0].(J)
	if status, _ := c.storage("POST", tl["BareURL"].(string), tl["Token"].(string), thumb); status != 200 {
		t.Fatal("thumbnail upload failed")
	}
	c.ok("PUT", vp+"/files/"+linkID+"/revisions/"+revID, commit)

	// The file is now active and carries the revision.
	if got := c.children(v, root); len(got) != 1 || got[0] != linkID {
		t.Fatalf("children: %v", got)
	}
	f := c.links(v, linkID)[0].(J)
	active := f["File"].(J)["ActiveRevision"].(J)
	wantSize := float64(len(blocks[0]) + len(blocks[1]) + len(thumb))
	if f["Link"].(J)["State"].(float64) != 1 || active["RevisionID"] != revID || active["EncryptedSize"].(float64) != wantSize ||
		active["XAttr"] != "xattr" || f["File"].(J)["MediaType"] != "text/plain" || len(active["Thumbnails"].([]any)) != 1 {
		t.Fatalf("file link: %v", f)
	}
	ev1 := c.ok("GET", "/drive/volumes/"+v+"/events/0", nil)["Events"].([]any)
	if last := ev1[len(ev1)-1].(J); last["EventType"].(float64) != 1 || last["Link"].(J)["LinkID"] != linkID || last["Link"].(J)["FileProperties"].(J)["ActiveRevision"] == nil {
		t.Fatalf("v1 create event: %v", last)
	}
	if u := c.ok("GET", "/core/v4/users", nil)["User"].(J); u["UsedSpace"].(float64) != wantSize {
		t.Fatalf("used space: %v", u["UsedSpace"])
	}

	// Download: paged block list with hashes, then the data.
	rev := c.ok("GET", vp+"/files/"+linkID+"/revisions/"+revID+"?PageSize=1&FromBlockIndex=2", nil)["Revision"].(J)
	got := rev["Blocks"].([]any)
	sum := sha256.Sum256(blocks[1])
	if len(got) != 1 || got[0].(J)["Index"].(float64) != 2 || got[0].(J)["Hash"] != base64.StdEncoding.EncodeToString(sum[:]) || rev["ManifestSignature"] != "manifest" {
		t.Fatalf("revision: %v", rev)
	}
	status, data := c.storage("GET", got[0].(J)["BareURL"].(string), got[0].(J)["Token"].(string), nil)
	if status != 200 || !bytes.Equal(data, blocks[1]) {
		t.Fatal("downloaded block differs")
	}
	if status, _ := c.storage("GET", got[0].(J)["BareURL"].(string), first["Token"].(string), nil); status != 404 {
		t.Fatal("download with an upload token succeeded")
	}
	if nb := c.ok("GET", vp+"/files/"+linkID+"/revisions/"+revID+"?NoBlockUrls=true", nil)["Revision"].(J)["Blocks"].([]any); len(nb) != 2 || nb[0].(J)["BareURL"] != nil {
		t.Fatalf("NoBlockUrls: %v", nb)
	}
	th := c.ok("POST", "/drive/volumes/"+v+"/thumbnails", J{"ThumbnailIDs": []any{active["Thumbnails"].([]any)[0].(J)["ThumbnailID"], "nope"}})
	t0 := th["Thumbnails"].([]any)[0].(J)
	if _, data := c.storage("GET", t0["BareURL"].(string), t0["Token"].(string), nil); !bytes.Equal(data, thumb) || len(th["Errors"].([]any)) != 1 {
		t.Fatal("thumbnail download failed")
	}

	// A new revision replaces the content; the old one can be restored and deleted.
	rev2 := c.ok("POST", vp+"/files/"+linkID+"/revisions", J{"CurrentRevisionID": revID, "ClientUID": "client-1"})["Revision"].(J)["ID"].(string)
	if status, _ := c.call("POST", vp+"/files/"+linkID+"/revisions", J{"CurrentRevisionID": revID}); status != 422 {
		t.Fatal("a second draft revision was allowed")
	}
	c.ok("PUT", vp+"/files/"+linkID+"/revisions/"+rev2, commit) // an empty file is valid
	revs := c.ok("GET", vp+"/files/"+linkID+"/revisions", nil)["Revisions"].([]any)
	if len(revs) != 2 || c.links(v, linkID)[0].(J)["File"].(J)["ActiveRevision"].(J)["RevisionID"] != rev2 {
		t.Fatalf("revisions: %v", revs)
	}
	c.ok("POST", vp+"/files/"+linkID+"/revisions/"+revID+"/restore", nil)
	if status, _ := c.call("DELETE", vp+"/files/"+linkID+"/revisions/"+revID, nil); status != 422 {
		t.Fatal("deleting the active revision succeeded")
	}
	c.ok("DELETE", vp+"/files/"+linkID+"/revisions/"+rev2, nil)

	// Unfinished uploads are removed with delete_multiple.
	draft["Hash"], draft["Name"] = "hash:other", "enc:other"
	d := c.ok("POST", vp+"/files", draft)["File"].(J)["ID"].(string)
	c.ok("POST", vp+"/delete_multiple", J{"LinkIDs": []string{d}})
	if len(c.links(v, d)) != 0 {
		t.Fatal("draft was not deleted")
	}

	// Deleting the file frees the space.
	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{linkID}})
	c.ok("POST", vp+"/trash/delete_multiple", J{"LinkIDs": []string{linkID}})
	if u := c.ok("GET", "/core/v4/users", nil)["User"].(J); u["UsedSpace"].(float64) != 0 {
		t.Fatalf("used space after delete: %v", u["UsedSpace"])
	}
}

func (c *client) small(path string, meta J, parts map[string][]byte) (int, J) {
	c.t.Helper()
	buf := &bytes.Buffer{}
	mw := multipart.NewWriter(buf)
	fw, _ := mw.CreateFormFile("Metadata", "Metadata")
	json.NewEncoder(fw).Encode(meta)
	for name, data := range parts {
		fw, _ := mw.CreateFormFile(name, name)
		fw.Write(data)
	}
	mw.Close()
	req, _ := http.NewRequest("POST", c.base+path, buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("x-pm-uid", c.uid)
	req.Header.Set("Authorization", "Bearer "+c.tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	out := J{}
	json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestSmallUploadAndQuota(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v
	ckp := randBytes(64)
	block := randBytes(2000)
	meta := J{"ParentLinkID": root, "Name": "enc:s", "NameHash": "hash:s", "NodePassphrase": "p", "NodePassphraseSignature": "s",
		"SignatureEmail": "alice@example.test", "NodeKey": "k", "MIMEType": "image/png", "ContentKeyPacket": base64.StdEncoding.EncodeToString(ckp),
		"ContentKeyPacketSignature": "cks", "ManifestSignature": "m", "ContentBlockEncSignature": "es",
		"ContentBlockVerificationToken": xor32(ckp[32:], block), "XAttr": "x", "ChecksumVerified": true}
	status, res := c.small(vp+"/files/small", meta, map[string][]byte{"ContentBlock": block, "ThumbnailBlockType_1": randBytes(300)})
	if status != 200 {
		t.Fatalf("small upload: %d %v", status, res)
	}
	linkID, revID := res["LinkID"].(string), res["RevisionID"].(string)
	f := c.links(v, linkID)[0].(J)["File"].(J)
	if f["ActiveRevision"].(J)["EncryptedSize"].(float64) != 2300 {
		t.Fatalf("small file: %v", f)
	}
	rev := c.ok("GET", vp+"/files/"+linkID+"/revisions/"+revID, nil)["Revision"].(J)["Blocks"].([]any)[0].(J)
	if _, data := c.storage("GET", rev["BareURL"].(string), rev["Token"].(string), nil); !bytes.Equal(data, block) {
		t.Fatal("small file content differs")
	}
	if status, res := c.small(vp+"/files/small", meta, map[string][]byte{"ContentBlock": block}); status != 422 || res["Code"].(float64) != 2500 {
		t.Fatalf("small upload with a taken name: %d %v", status, res)
	}

	block2 := randBytes(10)
	status, res = c.small(vp+"/files/"+linkID+"/revisions/small", J{"CurrentRevisionID": revID, "SignatureEmail": "alice@example.test",
		"ManifestSignature": "m2", "ContentBlockVerificationToken": xor32(ckp[32:], block2), "XAttr": "x2"}, map[string][]byte{"ContentBlock": block2})
	if status != 200 || res["RevisionID"] == revID {
		t.Fatalf("small revision: %d %v", status, res)
	}

	// The account has a 64 MiB quota; the upload that crosses it is refused.
	ckpBig := randBytes(64)
	big := c.ok("POST", vp+"/files", J{"ParentLinkID": root, "Name": "enc:big", "Hash": "hash:big", "MIMEType": "x/y", "NodeKey": "k",
		"NodePassphrase": "p", "NodePassphraseSignature": "s", "ContentKeyPacket": base64.StdEncoding.EncodeToString(ckpBig)})["File"].(J)
	var list []J
	for i := 1; i <= 17; i++ {
		list = append(list, J{"Index": i})
	}
	up := c.ok("POST", "/drive/blocks", J{"VolumeID": v, "LinkID": big["ID"], "RevisionID": big["RevisionID"], "BlockList": list, "ThumbnailList": []J{}})
	data := make([]byte, 4<<20)
	var last int
	var body []byte
	for _, l := range up["UploadLinks"].([]any) {
		last, body = c.storage("POST", l.(J)["BareURL"].(string), l.(J)["Token"].(string), data)
		if last != 200 {
			break
		}
	}
	if last != 422 || !strings.Contains(string(body), "200002") {
		t.Fatalf("quota was not enforced: %d %s", last, body)
	}
}
