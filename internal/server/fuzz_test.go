package server_test

// Fuzz tests for the HTTP surface that takes untrusted input. They assert
// only that the server never answers with a 5xx: malformed input must be
// turned away with a client error, never crash a handler or leak an
// internal error.
//
// `go test` runs the seed corpus below (and anything saved under
// testdata/fuzz). To search for new inputs, run one target at a time:
//
//	go test ./internal/server -run '^$' -fuzz '^FuzzJSONRoutes$' -fuzztime 60s

import (
	"bytes"
	"encoding/base64"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// jsonRoutes are routes that decode a JSON body. In the path, {v} is the
// user's volume, {l} its root folder and {x} an identifier taken from the
// fuzz input.
var jsonRoutes = []string{
	"POST /core/v4/auth/info",
	"POST /core/v4/keys/address",
	"PUT /core/v4/settings/locale",
	"PUT /core/v4/users/password",
	"POST /drive/blocks",
	"POST /drive/devices",
	"PUT /drive/devices/{x}",
	"PUT /drive/me/settings",
	"POST /drive/volumes",
	"POST /drive/search/extracted-data",
	"POST /drive/shares/{x}/urls",
	"PUT /drive/shares/{x}/urls/{x}",
	"POST /drive/v2/shares/{x}/invitations",
	"POST /drive/v2/volumes/{v}/folders",
	"POST /drive/v2/volumes/{v}/files",
	"POST /drive/v2/volumes/{v}/links",
	"POST /drive/v2/volumes/{v}/delete_multiple",
	"POST /drive/v2/volumes/{v}/trash_multiple",
	"PUT /drive/v2/volumes/{v}/trash/restore_multiple",
	"PUT /drive/v2/volumes/{v}/links/{l}/move",
	"PUT /drive/v2/volumes/{v}/links/{x}/rename",
	"POST /drive/v2/volumes/{v}/links/{l}/checkAvailableHashes",
	"POST /drive/volumes/{v}/links/fetch_metadata",
	"POST /drive/volumes/{v}/links/{x}/copy",
	"PUT /drive/volumes/{v}/links/move-multiple",
	"POST /drive/volumes/{v}/shares",
	"POST /drive/volumes/{v}/thumbnails",
	"POST /drive/v3/photos/volumes/{v}/albums",
	"GET /drive/v2/volumes/{v}/links/{x}",
	"GET /drive/v2/volumes/{v}/folders/{x}/children",
	"GET /drive/volumes/{x}/links/{x}/revisions/{x}",
	"GET /drive/urls/{x}",
}

// fuzzTimeout makes a request that hangs fail the fuzz target instead of
// stalling it.
func fuzzTimeout(f *testing.F) {
	old := http.DefaultClient.Timeout
	http.DefaultClient.Timeout = 20 * time.Second
	f.Cleanup(func() { http.DefaultClient.Timeout = old })
}

// fuzzSetup is setup for a fuzz target: a signed-in user with a volume. It
// does not record routes for the README coverage table, since a fuzz input
// that happens to succeed is not a contract test.
func fuzzSetup(f *testing.F) (*client, string, string) {
	c, st, srv := newServerWith(f, server.Config{})
	srv.OnSuccess = nil
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 64 << 20}); err != nil {
		f.Fatal(err)
	}
	if status, res := c.login("alice", "correct horse"); status != http.StatusOK {
		f.Fatalf("login: %v", res)
	}
	v, root := c.bootstrap()
	return c, v, root
}

func FuzzJSONRoutes(f *testing.F) {
	fuzzTimeout(f)
	c, v, root := fuzzSetup(f)
	seeds := []string{
		`{}`, `null`, `[]`, `"x"`, `0`, `{"Name":1}`, `{"LinkIDs":"x"}`, `{"LinkIDs":[1,{},null]}`,
		`{"ParentLinkID":"` + root + `","Name":"n","Hash":"h","NodeKey":"k","NodePassphrase":"p","NodePassphraseSignature":"s"}`,
		`{"BlockList":[{"Index":-1}],"VolumeID":"` + v + `"}`,
		`{"Name":"` + strings.Repeat("a", 70000) + `"}`,
		`{"a":` + strings.Repeat("[", 5000) + strings.Repeat("]", 5000) + `}`,
		"{\"Name\":\"\xff\xfe\"}",
	}
	for i := range jsonRoutes {
		for _, s := range seeds {
			f.Add(uint8(i), "../x", []byte(s))
		}
	}
	f.Fuzz(func(t *testing.T, route uint8, id string, body []byte) {
		method, path, _ := strings.Cut(jsonRoutes[int(route)%len(jsonRoutes)], " ")
		path = strings.NewReplacer("{v}", v, "{l}", root, "{x}", url.PathEscape(id)).Replace(path)
		if method == http.MethodGet {
			body = nil
		}
		c.t = t
		if status, _, raw := c.callRaw(method, path, body, nil); status >= 500 {
			t.Fatalf("%s %s %q: status %d %s", method, path, body, status, raw)
		}
	})
}

// FuzzAuth sends arbitrary SRP values to the login route.
func FuzzAuth(f *testing.F) {
	fuzzTimeout(f)
	c, st, srv := newServerWith(f, server.Config{AnonRateLimit: -1})
	srv.OnSuccess = nil
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("password alice"), MaxSpace: 1 << 20}); err != nil {
		f.Fatal(err)
	}
	b64 := base64.StdEncoding.EncodeToString
	f.Add("alice", b64(make([]byte, 256)), b64(make([]byte, 256)), true)
	f.Add("alice", b64([]byte{1}), b64([]byte{2}), true)
	f.Add("alice", "not base64", "", true)
	f.Add("nobody", "", "", false)
	f.Add("", b64(bytes.Repeat([]byte{0xff}, 256)), b64(bytes.Repeat([]byte{0xff}, 32)), false)
	f.Fuzz(func(t *testing.T, name, ephemeral, proof string, fresh bool) {
		c.t = t
		session := "unknown"
		if fresh {
			status, info := c.call("POST", "/core/v4/auth/info", J{"Username": name, "Intent": "Proton"})
			if status >= 500 {
				t.Fatalf("auth/info %q: %d", name, status)
			}
			session, _ = info["SRPSession"].(string)
		}
		status, res := c.call("POST", "/core/v4/auth", J{"Username": name, "SRPSession": session, "ClientEphemeral": ephemeral, "ClientProof": proof})
		if status >= 500 || status == http.StatusOK {
			t.Fatalf("auth %q %q %q: %d %v", name, ephemeral, proof, status, res)
		}
	})
}

// FuzzBlockUpload sends arbitrary multipart bodies to a block upload URL.
func FuzzBlockUpload(f *testing.F) {
	fuzzTimeout(f)
	c, v, root := fuzzSetup(f)
	linkID, revID, _ := c.draftFile(v, root, "fuzz.bin")
	up := c.ok("POST", "/drive/blocks", J{"AddressID": c.primaryAddressID(), "VolumeID": v, "LinkID": linkID, "RevisionID": revID,
		"BlockList": []J{{"Index": 1, "EncSignature": "sig", "Size": 4}}, "ThumbnailList": []J{}})
	item := up["UploadLinks"].([]any)[0].(J)
	blockURL, token := item["BareURL"].(string), item["Token"].(string)

	valid := &bytes.Buffer{}
	mw := multipart.NewWriter(valid)
	fw, _ := mw.CreateFormFile("Block", "blob")
	fw.Write([]byte("data"))
	mw.Close()
	f.Add(mw.Boundary(), valid.Bytes(), true)
	f.Add(mw.Boundary(), valid.Bytes()[:valid.Len()/2], true)
	f.Add("b", []byte("--b\r\nContent-Disposition: form-data; name=\"Other\"\r\n\r\nx\r\n--b--\r\n"), true)
	f.Add("", []byte("not multipart"), true)
	f.Add(mw.Boundary(), valid.Bytes(), false)
	f.Fuzz(func(t *testing.T, boundary string, body []byte, withToken bool) {
		if strings.ContainsAny(boundary, "\r\n\x00") {
			t.Skip("not a valid header value")
		}
		req, err := http.NewRequest("POST", blockURL, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "multipart/form-data; boundary="+boundary)
		if withToken {
			req.Header.Set("pm-storage-token", token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Skip("the client refused to send it:", err) // a header Go cannot send
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode >= 500 {
			t.Fatalf("block upload %q: %d %s", body, resp.StatusCode, raw)
		}
	})
}

// FuzzSmallUpload sends arbitrary multipart bodies to the small-file upload.
func FuzzSmallUpload(f *testing.F) {
	fuzzTimeout(f)
	c, v, root := fuzzSetup(f)
	path := "/drive/v2/volumes/" + v + "/files/small"
	valid := &bytes.Buffer{}
	mw := multipart.NewWriter(valid)
	fw, _ := mw.CreateFormFile("Metadata", "Metadata")
	fw.Write([]byte(`{"ParentLinkID":"` + root + `","Name":"n","NameHash":"h"}`))
	fw, _ = mw.CreateFormFile("ContentBlock", "ContentBlock")
	fw.Write([]byte("data"))
	mw.Close()
	f.Add(mw.Boundary(), valid.Bytes())
	f.Add(mw.Boundary(), valid.Bytes()[:valid.Len()-10])
	f.Add("b", []byte("--b\r\nContent-Disposition: form-data; name=\"Metadata\"\r\n\r\n{\"Name\":[]}\r\n--b--\r\n"))
	f.Add("b", []byte("--b\r\nContent-Disposition: form-data; name=\"ContentBlock\"\r\n\r\nxx\r\n--b--\r\n"))
	f.Fuzz(func(t *testing.T, boundary string, body []byte) {
		if strings.ContainsAny(boundary, "\r\n\x00") {
			t.Skip("not a valid header value")
		}
		c.t = t
		status, _, raw := c.callRaw("POST", path, body, map[string]string{"Content-Type": "multipart/form-data; boundary=" + boundary})
		if status >= 500 {
			t.Fatalf("small upload %q: %d %s", body, status, raw)
		}
	})
}
