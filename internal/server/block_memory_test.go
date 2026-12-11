package server_test

import (
	"encoding/base64"
	"io"
	"mime/multipart"
	"net/http"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// Uploaded blocks are held in memory before they are stored, so only
// Config.MaxBlockBuffers of them are read at once: a further upload waits
// until one finishes, and then succeeds.
func TestBlockUploadsWaitForMemory(t *testing.T) {
	c, st := newServerCfg(t, server.Config{MaxBlockBuffers: 1})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	if status, res := c.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	v, root := c.bootstrap()
	vp := "/drive/v2/volumes/" + v
	ckp := randBytes(96)
	code := ckp[len(ckp)-32:]
	file := c.ok("POST", vp+"/files", J{"ParentLinkID": root, "Name": "enc:f", "Hash": "hash:f", "MIMEType": "text/plain",
		"NodeKey": "k", "NodePassphrase": "p", "NodePassphraseSignature": "s", "ContentKeyPacket": base64.StdEncoding.EncodeToString(ckp),
		"ContentKeyPacketSignature": "cks", "SignatureAddress": "alice@example.test"})["File"].(J)
	blocks := [][]byte{randBytes(70000), randBytes(5000)}
	list := []J{}
	for i, b := range blocks {
		list = append(list, J{"Index": i + 1, "EncSignature": "sig", "Verifier": J{"Token": xor32(code, b)}})
	}
	links := c.ok("POST", "/drive/blocks", J{"VolumeID": v, "LinkID": file["ID"], "RevisionID": file["RevisionID"],
		"BlockList": list, "ThumbnailList": []J{}})["UploadLinks"].([]any)

	// The first block arrives slowly: its body is sent in two parts.
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	first := links[0].(J)
	req, _ := http.NewRequest("POST", first["BareURL"].(string), pr)
	req.Header.Set("pm-storage-token", first["Token"].(string))
	req.Header.Set("Content-Type", mw.FormDataContentType())
	done1 := make(chan int, 1)
	go func() {
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			done1 <- 0
			return
		}
		resp.Body.Close()
		done1 <- resp.StatusCode
	}()
	fw, _ := mw.CreateFormFile("Block", "blob")
	if _, err := fw.Write(blocks[0][:1000]); err != nil { // returns once the server reads
		t.Fatal(err)
	}

	// The second waits while the first holds the only buffer.
	done2 := make(chan int, 1)
	second := links[1].(J)
	go func() {
		status, _ := c.storage("POST", second["BareURL"].(string), second["Token"].(string), blocks[1])
		done2 <- status
	}()
	select {
	case status := <-done2:
		t.Fatalf("second upload finished (%d) while the first held the only buffer", status)
	case <-time.After(300 * time.Millisecond):
	}

	fw.Write(blocks[0][1000:])
	mw.Close()
	pw.Close()
	if status := <-done1; status != 200 {
		t.Fatalf("first upload: %d", status)
	}
	if status := <-done2; status != 200 {
		t.Fatalf("second upload: %d", status)
	}
	c.ok("PUT", vp+"/files/"+file["ID"].(string)+"/revisions/"+file["RevisionID"].(string),
		J{"ManifestSignature": "m", "SignatureAddress": "alice@example.test", "XAttr": "x", "ChecksumVerified": true})
}
